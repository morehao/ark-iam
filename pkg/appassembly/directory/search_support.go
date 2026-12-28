package directory

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	pkgconfig "github.com/morehao/ark-iam/pkg/config"

	"github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// 本文件是目录在线搜索的服务层：权限收集（递归遍历整棵条件树与展开项）、
// 游标签发/校验、联系方式检索限流、以及把已校验条件交给 pkg/dao 的编排。
//
// 设计基线 §5.1 / §7.1 / §7.2。

// SearchOperator 是入口从验签身份写入的操作人与可信授权能力（不可从 JSON 绑定）。
type SearchOperator struct {
	UserID   string   // 验签身份 user_id（审计主体）
	ClientID string   // 验签身份 client_id
	Scopes   []string // 令牌有效权限（已验签）
}

// SearchSettings 是目录搜索的服务端配置（来自 pkgconfig.Directory + 派生的游标密钥）。
type SearchSettings struct {
	AllowedAppIDs []string
	CursorSecret  []byte
	// ContactLookupPerMinute 是含联系方式（email/phone）搜索的限流：每(租户, 客户端)每分钟
	// 的叶子计费上限。0 用默认 600。
	ContactLookupPerMinute int
}

// SearchError 是目录搜索的服务级错误（controller 据此映射 HTTP 状态与统一错误信封）。
type SearchError struct {
	Status     int
	Reason     directory.SearchErrorCode // 400 细分 reason（可为空）
	Msg        string
	RetryAfter time.Duration
}

func (e *SearchError) Error() string { return e.Msg }

func searchBadRequest(reason directory.SearchErrorCode, msg string) *SearchError {
	return &SearchError{Status: 400, Reason: reason, Msg: msg}
}

func searchForbidden(msg string) *SearchError {
	return &SearchError{Status: 403, Msg: msg}
}

func searchTooMany(retryAfter time.Duration) *SearchError {
	return &SearchError{Status: 429, Msg: "too many contact lookups", RetryAfter: retryAfter}
}

// ---------------------------------------------------------------------------
// 权限收集（递归遍历整棵条件树与展开项，无短路、无静默删条件）
// ---------------------------------------------------------------------------

type scopeSet map[string]struct{}

func newScopeSet() scopeSet { return scopeSet{} }

func (s scopeSet) add(scopes ...string) {
	for _, sc := range scopes {
		s[sc] = struct{}{}
	}
}

// check 断言 need ⊆ granted，否则返回 403。
func (s scopeSet) check(granted []string) error {
	set := make(map[string]struct{}, len(granted))
	for _, g := range granted {
		set[g] = struct{}{}
	}
	for need := range s {
		if _, ok := set[need]; !ok {
			return searchForbidden("missing required scope: " + need)
		}
	}
	return nil
}

func collectMemberScopes(req *directory.MemberSearchReq) scopeSet {
	s := newScopeSet()
	s.add(directory.ScopeMembersSearch)
	walkMemberFilter(req.Filter, s)
	for _, e := range req.Expand {
		switch e {
		case directory.MemberExpandDepartments:
			s.add(directory.ScopeDepartmentsRead)
		case directory.MemberExpandRoles:
			s.add(directory.ScopeRolesRead)
		}
	}
	return s
}

func walkMemberFilter(f *directory.MemberFilter, s scopeSet) {
	if f == nil {
		return
	}
	for i := range f.And {
		walkMemberFilter(&f.And[i], s)
	}
	for i := range f.Or {
		walkMemberFilter(&f.Or[i], s)
	}
	if f.Not != nil {
		walkMemberFilter(f.Not, s)
	}
	if f.Email != nil || f.Phone != nil {
		s.add(directory.ScopeContactsLookup)
	}
	if f.Department != nil {
		s.add(directory.ScopeDepartmentsRead)
	}
	if f.Role != nil {
		s.add(directory.ScopeRolesRead)
	}
}

func collectDepartmentScopes(req *directory.DepartmentSearchReq) scopeSet {
	s := newScopeSet()
	s.add(directory.ScopeDepartmentsRead)
	for _, e := range req.Expand {
		if e == directory.DepartmentExpandParent {
			s.add(directory.ScopeDepartmentsRead)
		}
	}
	return s
}

func collectRoleScopes(req *directory.RoleSearchReq) scopeSet {
	s := newScopeSet()
	s.add(directory.ScopeRolesRead)
	return s
}

func collectDepartmentMembershipScopes(req *directory.DepartmentMembershipSearchReq) scopeSet {
	s := newScopeSet()
	s.add(directory.ScopeMembersSearch)
	s.add(directory.ScopeDepartmentsRead)
	return s
}

func collectRoleAssignmentScopes(req *directory.RoleAssignmentSearchReq) scopeSet {
	s := newScopeSet()
	s.add(directory.ScopeMembersSearch)
	s.add(directory.ScopeRolesRead)
	return s
}

// contactLeafCount 统计 filter 树中 email/phone 叶子的数量（用于按叶子计费限流）。
func contactLeafCount(f *directory.MemberFilter) int {
	if f == nil {
		return 0
	}
	n := 0
	for i := range f.And {
		n += contactLeafCount(&f.And[i])
	}
	for i := range f.Or {
		n += contactLeafCount(&f.Or[i])
	}
	if f.Not != nil {
		n += contactLeafCount(f.Not)
	}
	if f.Email != nil || f.Phone != nil {
		n++
	}
	return n
}

// ---------------------------------------------------------------------------
// 游标：HMAC-SHA256 保护的不可伪造令牌（绑定资源/租户/主体/条件/排序/展开/可见范围版本）
// ---------------------------------------------------------------------------

const searchCursorTTL = 15 * time.Minute

type searchCursor struct {
	Bind string `json:"b"`           // 绑定的指纹
	ID   string `json:"i"`           // 上一页最后一条的（主键 / 绑定记录主键）
	Name string `json:"n,omitempty"` // name 排序时上一页最后一条的 name
	Exp  int64  `json:"x"`           // 过期时间（Unix 秒）
}

// searchBinding 计算游标绑定指纹。
func searchBinding(resource, tenantID, subject string, filter, sort, expand any) string {
	payload, _ := json.Marshal(struct {
		R  string `json:"r"`
		T  string `json:"t"`
		S  string `json:"s"`
		F  any    `json:"f"`
		So any    `json:"so"`
		E  any    `json:"e"`
		V  string `json:"v"`
	}{resource, tenantID, subject, filter, sort, expand, dao.DirectoryVisibleScopeVersion})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func cursorSubject(op SearchOperator) string { return op.ClientID + "|" + op.UserID }

func encodeSearchCursor(secret []byte, c searchCursor) (string, error) {
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func decodeSearchCursor(secret []byte, token string) (*searchCursor, error) {
	if len(secret) == 0 || token == "" {
		return nil, errors.New("cursor unavailable")
	}
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return nil, errors.New("malformed cursor")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("malformed cursor")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("malformed cursor")
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, errors.New("bad cursor signature")
	}
	var c searchCursor
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, errors.New("malformed cursor")
	}
	if c.Exp <= time.Now().Unix() {
		return nil, errors.New("cursor expired")
	}
	return &c, nil
}

// newNextCursor 依据绑定指纹与最后一行生成下一页游标（token 为空表示无更多）。
func newNextCursor(secret []byte, bind, id, name string) (string, error) {
	return encodeSearchCursor(secret, searchCursor{
		Bind: bind, ID: id, Name: name,
		Exp: time.Now().Add(searchCursorTTL).Unix(),
	})
}

// ---------------------------------------------------------------------------
// 联系方式检索限流（每(租户,客户端)按叶子数量计费，固定窗口 1 分钟）
// ---------------------------------------------------------------------------

type contactRateLimiter struct {
	mu      sync.Mutex
	perMin  int
	buckets map[string]*contactBucket
	window  time.Duration
}

type contactBucket struct {
	start time.Time
	count int
}

func newContactRateLimiter(perMin int) *contactRateLimiter {
	if perMin <= 0 {
		perMin = 600
	}
	return &contactRateLimiter{perMin: perMin, buckets: map[string]*contactBucket{}, window: time.Minute}
}

// allow 尝试消费 cost 个叶子；超限返回 (false, retryAfter)。
func (l *contactRateLimiter) allow(key string, cost int, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok || now.Sub(b.start) >= l.window {
		b = &contactBucket{start: now}
		l.buckets[key] = b
	}
	if b.count+cost > l.perMin {
		return false, l.window - now.Sub(b.start)
	}
	b.count += cost
	return true, 0
}

// checkContactRate 对含联系方式的成员搜索按 (租户,客户端,叶子数) 计费限流。
func (s *directorySvc) checkContactRate(ctx context.Context, op SearchOperator, req *directory.MemberSearchReq) error {
	n := contactLeafCount(req.Filter)
	if n == 0 {
		return nil
	}
	tenant := dbclient.TenantIDFromContext(ctx)
	key := tenant + "|" + op.ClientID
	ok, retryAfter := s.contactLimiter.allow(key, n, time.Now())
	if !ok {
		return searchTooMany(retryAfter)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 小工具
// ---------------------------------------------------------------------------

func pageLimit(limit int) int {
	if limit == 0 {
		return directory.DefaultPageLimit
	}
	return limit
}

func asMemberStatus(s model.UserStatus) directory.MemberStatus {
	switch s {
	case model.UserStatusActive:
		return directory.MemberStatusActive
	case model.UserStatusSuspended:
		return directory.MemberStatusSuspended
	default:
		return directory.MemberStatus(string(s))
	}
}

func asMemberUserType(t model.UserType) directory.MemberUserType {
	switch t {
	case model.UserTypeMember:
		return directory.MemberUserTypeMember
	case model.UserTypeMachine:
		return directory.MemberUserTypeMachine
	default:
		return directory.MemberUserType(string(t))
	}
}

func asDepartmentRelation(r model.DeptUserRelationType) directory.DepartmentRelationType {
	switch r {
	case model.DeptUserRelationPrimary:
		return directory.DepartmentRelationPrimary
	case model.DeptUserRelationSecondary:
		return directory.DepartmentRelationSecondary
	case model.DeptUserRelationLeader:
		return directory.DepartmentRelationLeader
	default:
		return directory.DepartmentRelationType(string(r))
	}
}

func memberSummaryOfRow(r dao.DirectoryMemberRow) directory.MemberSummary {
	return directory.MemberSummary{
		UserID:   r.ID,
		Name:     r.Name,
		Avatar:   r.Avatar,
		Status:   asMemberStatus(r.Status),
		UserType: asMemberUserType(r.UserType),
	}
}

func memberSummaryFromRow(r dao.DirectoryMemberRow) *directory.MemberSummary {
	m := memberSummaryOfRow(r)
	return &m
}

func roleSummaryFromRow(r dao.DirectoryRoleRow) *directory.RoleSummary {
	return &directory.RoleSummary{RoleID: r.ID, AppID: r.AppID, Code: r.Code, Name: r.Name}
}

func departmentSummaryFromRow(r dao.DirectoryDepartmentRow) *directory.DepartmentSummary {
	return &directory.DepartmentSummary{DepartmentID: r.ID, ParentID: r.ParentID, Name: r.Name}
}

// paramErr 把 contract 层严格解码的 *directory.SearchError 转成服务级 SearchError。
func paramErr(err error) error {
	var se *directory.SearchError
	if errors.As(err, &se) {
		return searchBadRequest(se.Code, se.Msg)
	}
	return searchBadRequest(directory.SearchErrorInvalidFilter, err.Error())
}

// containsExpand 判断 expand 列表是否含某值。
func containsExpand[T ~string](list []T, want T) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func pageSizeOrErr(limit int) (int, error) {
	if limit < 0 {
		return 0, searchBadRequest(directory.SearchErrorInvalidFilter, "invalid page limit")
	}
	return pageLimit(limit), nil
}

var _ = fmt.Sprintf

// SearchSettingsFromConfig 从全局配置推导目录搜索设置（授权应用集合 / 游标密钥 / 限流）。
//
// 游标密钥优先 `directory.cursorSecret`；未配时由 `oidc.encryptionKey` 经 sha256 派生
// （同一部署各副本一致）。都没有时返回 nil 密钥（带游标的请求将 invalid_cursor）。
func SearchSettingsFromConfig(conf *pkgconfig.Config) SearchSettings {
	var s SearchSettings
	if conf == nil {
		return s
	}
	s.AllowedAppIDs = append([]string(nil), conf.Directory.AllowedAppIDs...)
	s.ContactLookupPerMinute = conf.Directory.ContactLookupPerMinute
	switch {
	case conf.Directory.CursorSecret != "":
		s.CursorSecret = []byte(conf.Directory.CursorSecret)
	case conf.OIDC.EncryptionKey != "":
		sum := sha256.Sum256([]byte("ark-iam/directory-cursor:" + conf.OIDC.EncryptionKey))
		s.CursorSecret = sum[:]
	}
	return s
}
