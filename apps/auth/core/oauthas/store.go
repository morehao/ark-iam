package oauthas

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	o "authelia.com/provider/oauth2"
	h "authelia.com/provider/oauth2/handler/oauth2"
	"authelia.com/provider/oauth2/handler/pkce"
	"authelia.com/provider/oauth2/storage"
	"authelia.com/provider/oauth2/token/jwt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// formGrantVersionKey 是 payload.form 中记录「签发时 grant.version」的保留键。
// 与 T8 在 OAuthRequesterPayload 上新增的 GrantVersion 字段（JSON tag 同名）保持同一 key；
// 本包通过 setPayloadGrantVersion/getPayloadGrantVersion 兼容两种落地形态。
const formGrantVersionKey = "__ark_grant_version"

const pkceUsedKeyPrefix = "oauthas:pkce_used:"

// dbStore 是 Authelia oauth2 的 DB 存储适配：协议状态表 iam_oauth_auth_code /
// iam_oauth_access_token / iam_oauth_refresh_token 独占写，并在换码/刷新事务内
// 锁定 iam_oauth_grant 行、核对 status=active 与 version 快照、重跑实时准入。
type dbStore struct {
	a *Adapter
}

var (
	_ o.Storage                = (*dbStore)(nil)
	_ h.CoreStorage            = (*dbStore)(nil)
	_ h.TokenRevocationStorage = (*dbStore)(nil)
	_ pkce.Storage             = (*dbStore)(nil)
	_ storage.Transactional    = (*dbStore)(nil)
)

func newDBStore(a *Adapter) *dbStore { return &dbStore{a: a} }

// ---------- 事务上下文 ----------

type txContextKey struct{}

type txState struct {
	tx   *gorm.DB
	refs int
	done bool
}

func txStateFrom(ctx context.Context) *txState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(txContextKey{}).(*txState)
	return st
}

// BeginTX 开启（或加入）协议状态事务。Authelia 会在换码 / 刷新 / 重用撤销等写路径
// 调用 MaybeBeginTx；若调用方已在外层开启事务（嵌套 refs），内层 Commit 只减引用，
// Rollback 立即回滚整棵树，由最外层 Commit/Rollback 定稿。
func (s *dbStore) BeginTX(ctx context.Context) (context.Context, error) {
	if st := txStateFrom(ctx); st != nil && !st.done {
		st.refs++
		return ctx, nil
	}
	base := s.a.baseDB(ctx)
	if base == nil {
		return nil, errors.New("oauthas: database is not configured")
	}
	tx := base.Begin()
	if tx.Error != nil {
		return nil, tx.Error
	}
	st := &txState{tx: tx, refs: 1}
	return context.WithValue(ctx, txContextKey{}, st), nil
}

// Commit 提交事务（嵌套时仅减引用，最外层才真正 Commit）。
func (s *dbStore) Commit(ctx context.Context) error {
	st := txStateFrom(ctx)
	if st == nil || st.done {
		return nil
	}
	if st.refs > 1 {
		st.refs--
		return nil
	}
	st.done = true
	return st.tx.Commit().Error
}

// Rollback 回滚整个事务（幂等）。
func (s *dbStore) Rollback(ctx context.Context) error {
	st := txStateFrom(ctx)
	if st == nil || st.done {
		return nil
	}
	st.done = true
	return st.tx.Rollback().Error
}

func (s *dbStore) db(ctx context.Context) *gorm.DB {
	if st := txStateFrom(ctx); st != nil && !st.done {
		return st.tx.WithContext(ctx)
	}
	return s.a.baseDB(ctx)
}

func (s *dbStore) daoOpts() []dao.DaoOption {
	return []dao.DaoOption{dao.WithDBGetter(s.db)}
}

// ---------- ClientManager ----------

// GetClient 实现 oauth2.ClientGetter（ClientManager 的一部分）：按 client_id 解析并校验
// 资源 profile 客户端（预注册 / CIMD）。
func (s *dbStore) GetClient(ctx context.Context, id string) (o.Client, error) {
	return s.a.resolveClient(ctx, id)
}

// ClientAssertionJWTValid 本资源 profile 不支持 private_key_jwt / client_secret_jwt
// 断言（本期非目标）；没有已登记的 JTI，视为未知。
func (s *dbStore) ClientAssertionJWTValid(_ context.Context, _, _ string) error { return nil }

// SetClientAssertionJWT 无断言登记（同上），保持空实现。
func (s *dbStore) SetClientAssertionJWT(_ context.Context, _, _ string, _ time.Time) error {
	return nil
}

// CreateClient 动态注册（DCR）不在本期范围：显式 ErrNotFound，不静默创建。
func (s *dbStore) CreateClient(_ context.Context, _ o.Client) error { return o.ErrNotFound }

// UpdateClient 动态客户端配置不在本期范围。
func (s *dbStore) UpdateClient(_ context.Context, _ string, _ o.Client) error { return o.ErrNotFound }

// DeleteClient 动态客户端删除不在本期范围。
func (s *dbStore) DeleteClient(_ context.Context, _ string) error { return o.ErrNotFound }

// ---------- 通用工具 ----------

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func formToPayload(v url.Values) model.OAuthRequesterFormParamList {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(model.OAuthRequesterFormParamList, 0, len(keys))
	for _, k := range keys {
		vals := append([]string(nil), v[k]...)
		out = append(out, model.OAuthRequesterFormParam{Name: k, Values: vals})
	}
	return out
}

func payloadToForm(l model.OAuthRequesterFormParamList) url.Values {
	out := url.Values{}
	for _, f := range l {
		if f.Name == "" {
			continue
		}
		out[f.Name] = append([]string(nil), f.Values...)
	}
	return out
}

// setPayloadGrantVersion 写入签发时 grant.version 快照：
//   - 若 T8 的强类型字段 GrantVersion 已合入（反射可见），写入该字段（JSON tag 同名）；
//   - 同时在 payload.form 保留键写一份，供未合入时读取与跨版本兼容。
func setPayloadGrantVersion(p *model.OAuthRequesterPayload, v int) {
	if p == nil || v <= 0 {
		return
	}
	rv := reflect.ValueOf(p).Elem().FieldByName("GrantVersion")
	if rv.IsValid() && rv.CanSet() && rv.Kind() == reflect.Int {
		rv.SetInt(int64(v))
	}
	form := payloadToForm(p.Form)
	form.Set(formGrantVersionKey, strconv.Itoa(v))
	p.Form = formToPayload(form)
}

func getPayloadGrantVersion(p *model.OAuthRequesterPayload) int {
	if p == nil {
		return 0
	}
	rv := reflect.ValueOf(p).Elem().FieldByName("GrantVersion")
	if rv.IsValid() && rv.Kind() == reflect.Int {
		if n := int(rv.Int()); n > 0 {
			return n
		}
	}
	for _, f := range p.Form {
		if f.Name != formGrantVersionKey || len(f.Values) == 0 {
			continue
		}
		if n, err := strconv.Atoi(f.Values[0]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func sessionToPayload(sess o.Session) model.OAuthRequesterSessionPayload {
	var out model.OAuthRequesterSessionPayload
	if sess == nil {
		return out
	}
	out.Subject = sess.GetSubject()
	out.Username = sess.GetUsername()
	if js, ok := sess.(*h.JWTSession); ok && js != nil && js.JWTClaims != nil {
		out.Subject = js.Subject
		out.Username = js.Username
		extra := js.JWTClaims.Extra
		if v, ok := extra[contract.ClaimTenantID].(string); ok {
			out.TenantID = v
		}
		if v, ok := extra[contract.ClaimUserID].(string); ok {
			out.TenantMemberID = v
		}
		if v, ok := extra[contract.ClaimPersonID].(string); ok {
			out.PersonID = v
		}
		if out.PersonID == "" {
			if pid, ok := contract.ParsePersonSubject(out.Subject); ok {
				out.PersonID = pid
			}
		}
		switch v := extra["auth_time"].(type) {
		case int64:
			if v > 0 {
				t := time.Unix(v, 0).UTC()
				out.AuthTime = &t
			}
		case float64:
			if v > 0 {
				t := time.Unix(int64(v), 0).UTC()
				out.AuthTime = &t
			}
		}
		if amr, ok := extra["amr"].([]string); ok && len(amr) > 0 {
			out.AMR = append(model.AuthMethodList(nil), amr...)
		}
	}
	return out
}

func hydrateSession(p *model.OAuthRequesterPayload, expiry time.Time, tokenType o.TokenType) *h.JWTSession {
	extra := map[string]any{}
	if p.Session.TenantID != "" {
		extra[contract.ClaimTenantID] = p.Session.TenantID
	}
	if p.Session.TenantMemberID != "" {
		extra[contract.ClaimUserID] = p.Session.TenantMemberID
	}
	if p.Session.PersonID != "" {
		extra[contract.ClaimPersonID] = p.Session.PersonID
	}
	// resource_delegated 令牌必须携带 token_profile（contract 常量，禁止裸字面量）。
	extra[contract.ClaimTokenProfile] = contract.TokenProfileResourceDelegated
	if p.Session.AuthTime != nil {
		extra["auth_time"] = p.Session.AuthTime.Unix()
	}
	if len(p.Session.AMR) > 0 {
		extra["amr"] = append([]string(nil), p.Session.AMR...)
	}
	subject := p.Session.Subject
	if subject == "" && p.Session.PersonID != "" {
		subject = contract.BuildPersonSubject(p.Session.PersonID)
	}
	sess := &h.JWTSession{
		Subject:  subject,
		Username: p.Session.Username,
		JWTClaims: &jwt.JWTClaims{
			Subject: subject,
			Extra:   extra,
		},
	}
	if !expiry.IsZero() {
		sess.SetExpiresAt(tokenType, expiry)
	}
	return sess
}

// payloadFromRequester 把 Authelia Requester 序列化为 OAuthRequesterPayload 白名单字段。
func payloadFromRequester(req o.Requester, grantVersion int) model.OAuthRequesterPayload {
	p := model.OAuthRequesterPayload{}
	if req == nil {
		return p
	}
	p.ID = req.GetID()
	if at := req.GetRequestedAt(); !at.IsZero() {
		t := at.UTC()
		p.RequestedAt = &t
	}
	p.RequestedScopes = append(model.ScopeList(nil), req.GetRequestedScopes()...)
	p.GrantedScopes = append(model.ScopeList(nil), req.GetGrantedScopes()...)
	p.RequestedAudience = append(model.ScopeList(nil), req.GetRequestedAudience()...)
	p.GrantedAudience = append(model.ScopeList(nil), req.GetGrantedAudience()...)
	p.RequestedResource = append(model.ScopeList(nil), req.GetRequestedResource()...)
	p.GrantedResource = append(model.ScopeList(nil), req.GetGrantedResource()...)
	p.Form = formToPayload(req.GetRequestForm())
	p.Session = sessionToPayload(req.GetSession())
	setPayloadGrantVersion(&p, grantVersion)
	return p
}

func requesterFromPayload(p *model.OAuthRequesterPayload, client o.Client, expiry time.Time, tokenType o.TokenType) *o.Request {
	r := o.NewRequest()
	r.ID = p.ID
	if p.RequestedAt != nil && !p.RequestedAt.IsZero() {
		r.RequestedAt = p.RequestedAt.UTC()
	}
	r.Client = client
	r.RequestedScope = append(o.Arguments(nil), p.RequestedScopes...)
	r.GrantedScope = append(o.Arguments(nil), p.GrantedScopes...)
	r.RequestedAudience = append(o.Arguments(nil), p.RequestedAudience...)
	r.GrantedAudience = append(o.Arguments(nil), p.GrantedAudience...)
	r.RequestedResource = append(o.Arguments(nil), p.RequestedResource...)
	r.GrantedResource = append(o.Arguments(nil), p.GrantedResource...)
	r.Form = payloadToForm(p.Form)
	r.Session = hydrateSession(p, expiry, tokenType)
	return r
}

// ---------- grant 定位 / 行锁 / 快照核对 ----------

func (s *dbStore) grantRequestByRequestID(ctx context.Context, requestID string) (*model.OAuthGrantRequestEntity, error) {
	if requestID == "" {
		return nil, nil
	}
	return dao.NewOAuthGrantRequestDao(s.daoOpts()...).
		GetByCond(dbclient.CrossTenantContext(ctx), &dao.OAuthGrantRequestCond{RequestID: requestID})
}

func (s *dbStore) grantByID(ctx context.Context, id string) (*model.OAuthGrantEntity, error) {
	if id == "" {
		return nil, nil
	}
	return dao.NewOAuthGrantDao(s.daoOpts()...).GetByID(dbclient.CrossTenantContext(ctx), id)
}

func (s *dbStore) grantByRequestID(ctx context.Context, requestID string) (*model.OAuthGrantEntity, error) {
	gr, err := s.grantRequestByRequestID(ctx, requestID)
	if err != nil {
		return nil, err
	}
	if gr == nil {
		return nil, nil
	}
	return s.grantByID(ctx, gr.GrantID)
}

// lockGrantByID 在事务内对 grant 行加行锁（PostgreSQL SELECT ... FOR UPDATE；
// SQLite 不支持该语法，仅验证业务语义，不用于并发断言）。
func (s *dbStore) lockGrantByID(ctx context.Context, id string) (*model.OAuthGrantEntity, error) {
	if id == "" {
		return nil, nil
	}
	db := s.db(dbclient.CrossTenantContext(ctx))
	q := db.Model(&model.OAuthGrantEntity{}).Where("id = ?", id)
	if db.Dialector != nil && db.Dialector.Name() != "sqlite" {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var g model.OAuthGrantEntity
	if err := q.Take(&g).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &g, nil
}

// ensureGrantRequest 幂等写入 iam_oauth_grant_request(request_id → grant_id)。
// 第一次换码（或新同意签发授权码后的关联）写入；刷新轮换沿用同一 request_id。
func (s *dbStore) ensureGrantRequest(ctx context.Context, grant *model.OAuthGrantEntity, requestID string) error {
	if grant == nil || requestID == "" || grant.ID == "" {
		return errors.New("oauthas: cannot link grant request without grant/request id")
	}
	cctx := dbclient.CrossTenantContext(ctx)
	existing, err := s.grantRequestByRequestID(cctx, requestID)
	if err != nil {
		return err
	}
	if existing != nil {
		if existing.GrantID != grant.ID {
			return errors.New("oauthas: request_id already linked to another grant")
		}
		return nil
	}
	row := &model.OAuthGrantRequestEntity{
		GrantID:   grant.ID,
		RequestID: requestID,
		TenantID:  grant.TenantID,
	}
	// 并发下可能撞 request_id 唯一索引：ON CONFLICT DO NOTHING 幂等；仍要求既有行指向同一 grant。
	db := s.db(dbclient.ExplicitTenantContext(ctx, grant.TenantID))
	if db == nil {
		return errors.New("oauthas: database is not configured")
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; err != nil {
		return err
	}
	return nil
}

// validateGrantInFlow 在换码 / 刷新时核对授权真相：
//   - grant 存在、status=active、version 等于签发时快照（0 视为无效，fail-closed）；
//   - 行关键字段与协议态一致（tenant/person/client/resource）；
//   - 实时准入通过（成员 / 租户 / 订阅 / 应用准入 / 资源 / scope）。
//
// 返回的错误语义：
//   - 授权已失效 / 版本不一致：o.ErrInactiveToken（refresh 路径按重用处理并撤族）；
//   - 准入策略拒绝：ErrAdmissionDenied / ErrResourceUnavailable / ErrScopeNotAllowed；
//   - 存储错误：原样返回（调用方不得当作失效而误撤族之外的动作）。
func (s *dbStore) validateGrantInFlow(ctx context.Context, grant *model.OAuthGrantEntity, snapshotVersion int,
	scopes []string, request *o.Request) error {
	if grant == nil {
		return o.ErrInactiveToken
	}
	if grant.Status != model.OAuthGrantStatusActive || snapshotVersion <= 0 || grant.Version != snapshotVersion {
		return o.ErrInactiveToken
	}
	if request != nil {
		payload := sessionToPayload(request.GetSession())
		clientID := ""
		if request.GetClient() != nil {
			clientID = request.GetClient().GetID()
		}
		if grant.TenantID != payload.TenantID || grant.PersonID != payload.PersonID ||
			grant.TenantMemberID != payload.TenantMemberID || grant.ClientID != clientID {
			return o.ErrInactiveToken
		}
		if len(request.GetGrantedResource()) > 0 {
			aud := request.GetGrantedResource()[0]
			res, rErr := s.a.loadResourceByID(ctx, grant.ResourceID)
			if rErr != nil {
				return rErr
			}
			if res == nil || res.Audience != aud {
				return o.ErrInactiveToken
			}
		}
	}
	if _, err := s.a.validateAdmission(ctx, admissionInput{
		TenantID:       grant.TenantID,
		PersonID:       grant.PersonID,
		TenantMemberID: grant.TenantMemberID,
		ResourceID:     grant.ResourceID,
		Scopes:         scopes,
	}); err != nil {
		return err
	}
	return nil
}

// ---------- AuthorizeCodeStorage ----------

// CreateAuthorizeCodeSession 持久化授权码状态（不存原文：code_hash = sha256(code signature)）。
func (s *dbStore) CreateAuthorizeCodeSession(ctx context.Context, code string, request o.Requester) error {
	if request == nil || request.GetID() == "" {
		return errors.New("oauthas: authorize request has no id")
	}
	requestID := request.GetID()
	grant, err := s.grantByRequestID(ctx, requestID)
	if err != nil {
		return err
	}
	if grant == nil {
		return errors.New("oauthas: grant request mapping missing before issuing authorize code")
	}
	if err := s.ensureGrantRequest(ctx, grant, requestID); err != nil {
		return err
	}
	version := grant.Version
	if v := grantVersionFromContext(ctx); v > 0 {
		version = v
	}
	payload := payloadFromRequester(request, version)

	// 授权码有效期：优先 session 上由 Authelia 设置的 AuthorizeCode 过期时间。
	expiresAt := request.GetSession().GetExpiresAt(o.AuthorizeCode)
	if expiresAt.IsZero() {
		expiresAt = s.a.now().UTC().Add(s.a.codeTTL)
	}

	clientID := ""
	if c := request.GetClient(); c != nil {
		clientID = c.GetID()
	}
	aud := ""
	if res := request.GetGrantedResource(); len(res) > 0 {
		aud = res[0]
	}
	res, err := s.a.loadResourceByAudience(dbclient.CrossTenantContext(ctx), aud)
	if err != nil {
		return err
	}
	if res == nil || res.ID != grant.ResourceID {
		return o.ErrInvalidTarget
	}

	row := &model.OAuthAuthCodeEntity{
		CodeHash:   sha256Hex(code),
		RequestID:  requestID,
		Issuer:     s.a.issuer,
		ClientID:   clientID,
		ResourceID: grant.ResourceID,
		PersonID:   grant.PersonID,
		TenantID:   grant.TenantID,
		Payload:    payload,
		Active:     model.OAuthAuthCodeActiveFlagEnable,
		ExpiresAt:  expiresAt.UTC(),
	}
	return dao.NewOAuthAuthCodeDao(s.daoOpts()...).Insert(dbclient.ExplicitTenantContext(ctx, grant.TenantID), row)
}

// GetAuthorizeCodeSession 读取授权码状态。
//   - 不存在 / 已过期 → ErrNotFound（invalid_grant）；
//   - 已消费 → 返回 requester + ErrInvalidatedAuthorizeCode（触发重用撤族）；
//   - 授权已撤销 / 版本不一致 → ErrNotFound（invalid_grant，不再签发）。
func (s *dbStore) GetAuthorizeCodeSession(ctx context.Context, code string, _ o.Session) (o.Requester, error) {
	row, err := dao.NewOAuthAuthCodeDao(s.daoOpts()...).GetByCodeHash(ctx, sha256Hex(code))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, o.ErrNotFound
	}
	if !row.ExpiresAt.After(s.a.now().UTC()) {
		return nil, o.ErrNotFound
	}
	client, err := s.a.clientForHydration(ctx, row.ClientID)
	if err != nil {
		return nil, fmt.Errorf("oauthas: hydrate authorize code client: %w", err)
	}
	requester := requesterFromPayload(&row.Payload, client, row.ExpiresAt, o.AuthorizeCode)
	requester.ID = row.RequestID
	if row.Active != model.OAuthAuthCodeActiveFlagEnable {
		return requester, o.ErrInvalidatedAuthorizeCode
	}

	// 读取阶段先做一次轻量 grant 核对（不在事务内）；真正加锁与准入在 Invalidate 事务内重做。
	grant, gErr := s.grantByRequestID(ctx, row.RequestID)
	if gErr != nil {
		return nil, gErr
	}
	if grant == nil || grant.Status != model.OAuthGrantStatusActive ||
		grant.Version != getPayloadGrantVersion(&row.Payload) ||
		grant.TenantID != row.TenantID || grant.PersonID != row.PersonID ||
		grant.ResourceID != row.ResourceID || grant.ClientID != row.ClientID {
		return nil, o.ErrNotFound
	}
	return requester, nil
}

// InvalidateAuthorizeCodeSession 在换码事务内消费授权码：锁定 grant 行、核对
// status/version 快照并重跑实时准入，全部通过后才把 active 置为 disable。
// 任一失败返回 ErrInvalidatedAuthorizeCode，由 Authelia 映射为 invalid_grant 并回滚。
func (s *dbStore) InvalidateAuthorizeCodeSession(ctx context.Context, code string) error {
	if txStateFrom(ctx) == nil {
		return errors.New("oauthas: InvalidateAuthorizeCodeSession requires a transaction")
	}
	codeHash := sha256Hex(code)
	row, err := dao.NewOAuthAuthCodeDao(s.daoOpts()...).GetByCodeHash(ctx, codeHash)
	if err != nil {
		return err
	}
	if row == nil {
		return o.ErrNotFound
	}
	if row.Active != model.OAuthAuthCodeActiveFlagEnable {
		return o.ErrInvalidatedAuthorizeCode
	}
	grant, err := s.lockGrantByRequestID(ctx, row.RequestID)
	if err != nil {
		return err
	}
	snapshot := getPayloadGrantVersion(&row.Payload)
	scopes := append([]string(nil), row.Payload.GrantedScopes...)
	if len(scopes) == 0 {
		scopes = append([]string(nil), row.Payload.RequestedScopes...)
	}
	if err := s.validateGrantInFlow(ctx, grant, snapshot, scopes, nil); err != nil {
		if errors.Is(err, o.ErrInactiveToken) || errors.Is(err, ErrAdmissionDenied) ||
			errors.Is(err, ErrResourceUnavailable) || errors.Is(err, ErrScopeNotAllowed) {
			return o.ErrInvalidatedAuthorizeCode
		}
		return err
	}
	// ensure the code actually belongs to the locked grant
	if grant.TenantID != row.TenantID || grant.PersonID != row.PersonID ||
		grant.ResourceID != row.ResourceID || grant.ClientID != row.ClientID {
		return o.ErrInvalidatedAuthorizeCode
	}
	affected, err := dao.NewOAuthAuthCodeDao(s.daoOpts()...).InvalidateByCodeHash(ctx, codeHash)
	if err != nil {
		return err
	}
	if !affected {
		return o.ErrInvalidatedAuthorizeCode
	}
	return nil
}

func (s *dbStore) lockGrantByRequestID(ctx context.Context, requestID string) (*model.OAuthGrantEntity, error) {
	gr, err := s.grantRequestByRequestID(ctx, requestID)
	if err != nil {
		return nil, err
	}
	if gr == nil {
		return nil, nil
	}
	return s.lockGrantByID(ctx, gr.GrantID)
}

// ---------- AccessTokenStorage ----------

// CreateAccessTokenSession 写入 access token 存根：signature 列存 JWT 签名段的 SHA-256
// 摘要（不存原文；RS256 签名段 342 字符，超出列宽且无必要存原文）。
func (s *dbStore) CreateAccessTokenSession(ctx context.Context, signature string, request o.Requester) error {
	if request == nil || request.GetID() == "" {
		return errors.New("oauthas: access request has no id")
	}
	requestID := request.GetID()
	grant, err := s.grantByRequestID(ctx, requestID)
	if err != nil {
		return err
	}
	if grant == nil {
		return errors.New("oauthas: grant mapping missing when creating access token")
	}
	if err := s.ensureGrantRequest(ctx, grant, requestID); err != nil {
		return err
	}
	version := grant.Version
	if v := grantVersionFromContext(ctx); v > 0 {
		version = v
	}
	payload := payloadFromRequester(request, version)
	expiresAt := request.GetSession().GetExpiresAt(o.AccessToken)
	if expiresAt.IsZero() {
		expiresAt = s.a.now().UTC().Add(s.a.accessTTL)
	}
	clientID := grant.ClientID
	if c := request.GetClient(); c != nil && c.GetID() != "" {
		clientID = c.GetID()
	}
	row := &model.OAuthAccessTokenEntity{
		Signature:  sha256Hex(signature),
		RequestID:  requestID,
		GrantID:    grant.ID,
		Issuer:     s.a.issuer,
		ClientID:   clientID,
		ResourceID: grant.ResourceID,
		TenantID:   grant.TenantID,
		PersonID:   grant.PersonID,
		UserID:     grant.TenantMemberID,
		Payload:    payload,
		ExpiresAt:  expiresAt.UTC(),
	}
	return dao.NewOAuthAccessTokenDao(s.daoOpts()...).Insert(dbclient.ExplicitTenantContext(ctx, grant.TenantID), row)
}

// GetAccessTokenSession 读取 access token 存根（内省 / 撤销用）。
func (s *dbStore) GetAccessTokenSession(ctx context.Context, signature string, _ o.Session) (o.Requester, error) {
	row, err := dao.NewOAuthAccessTokenDao(s.daoOpts()...).GetBySignature(ctx, sha256Hex(signature))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, o.ErrNotFound
	}
	client, err := s.a.clientForHydration(ctx, row.ClientID)
	if err != nil {
		return nil, fmt.Errorf("oauthas: hydrate access token client: %w", err)
	}
	req := requesterFromPayload(&row.Payload, client, row.ExpiresAt, o.AccessToken)
	req.ID = row.RequestID
	return req, nil
}

// DeleteAccessTokenSession 物理删除单条 access token 存根（RFC 7009）。
func (s *dbStore) DeleteAccessTokenSession(ctx context.Context, signature string) error {
	_, err := dao.NewOAuthAccessTokenDao(s.daoOpts()...).DeleteBySignature(ctx, sha256Hex(signature))
	return err
}

// ---------- RefreshTokenStorage ----------

// CreateRefreshTokenSession 写入刷新令牌行（token_hash = sha256(refresh signature)）。
// 刷新轮换沿用同一 request_id（刷新族 id）。
func (s *dbStore) CreateRefreshTokenSession(ctx context.Context, signature, accessSignature string, request o.Requester) error {
	if request == nil || request.GetID() == "" {
		return errors.New("oauthas: refresh request has no id")
	}
	requestID := request.GetID()
	grant, err := s.grantByRequestID(ctx, requestID)
	if err != nil {
		return err
	}
	if grant == nil {
		return errors.New("oauthas: grant mapping missing when creating refresh token")
	}
	if err := s.ensureGrantRequest(ctx, grant, requestID); err != nil {
		return err
	}
	version := grant.Version
	if v := grantVersionFromContext(ctx); v > 0 {
		version = v
	}
	payload := payloadFromRequester(request, version)
	expiresAt := request.GetSession().GetExpiresAt(o.RefreshToken)
	if expiresAt.IsZero() {
		expiresAt = s.a.now().UTC().Add(s.a.refreshTTL)
	}
	row := &model.OAuthRefreshTokenEntity{
		TokenHash:       sha256Hex(signature),
		RequestID:       requestID,
		GrantID:         grant.ID,
		AccessSignature: sha256Hex(accessSignature),
		Active:          model.OAuthRefreshTokenActiveFlagEnable,
		Payload:         payload,
		ExpiresAt:       expiresAt.UTC(),
	}
	return dao.NewOAuthRefreshTokenDao(s.daoOpts()...).Insert(dbclient.CrossTenantContext(ctx), row)
}

// GetRefreshTokenSession 读取刷新令牌：
//   - 不存在 → ErrNotFound；
//   - 已停用 / 授权已撤销 / version 不一致 / 实时准入失败 → requester + ErrInactiveToken
//     （Authelia 视为重用并撤销整个刷新族，最终 invalid_grant）；
//   - 已过期但未停用 → requester（session 带过期时间），由 ValidateRefreshToken 返回
//     invalid_grant；
//   - 事务内读取时对 grant 行加锁（refresh 轮换与撤销互斥）。
func (s *dbStore) GetRefreshTokenSession(ctx context.Context, signature string, _ o.Session) (o.Requester, error) {
	row, err := dao.NewOAuthRefreshTokenDao(s.daoOpts()...).GetByTokenHash(ctx, sha256Hex(signature))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, o.ErrNotFound
	}
	var grant *model.OAuthGrantEntity
	if txStateFrom(ctx) != nil {
		grant, err = s.lockGrantByID(ctx, row.GrantID)
	} else {
		grant, err = s.grantByID(ctx, row.GrantID)
	}
	if err != nil {
		return nil, err
	}
	clientID := ""
	if grant != nil {
		clientID = grant.ClientID
	}
	if clientID == "" {
		return nil, o.ErrNotFound
	}
	client, err := s.a.clientForHydration(ctx, clientID)
	if err != nil {
		return nil, fmt.Errorf("oauthas: hydrate refresh token client: %w", err)
	}
	req := requesterFromPayload(&row.Payload, client, row.ExpiresAt, o.RefreshToken)
	req.ID = row.RequestID

	if row.Active != model.OAuthRefreshTokenActiveFlagEnable {
		return req, o.ErrInactiveToken
	}
	if grant == nil || grant.ID != row.GrantID || grant.TenantID == "" {
		return req, o.ErrInactiveToken
	}
	scopes := append([]string(nil), row.Payload.GrantedScopes...)
	if len(scopes) == 0 {
		scopes = append([]string(nil), row.Payload.RequestedScopes...)
	}
	if err := s.validateGrantInFlow(ctx, grant, getPayloadGrantVersion(&row.Payload), scopes, req); err != nil {
		switch {
		case errors.Is(err, o.ErrInactiveToken), errors.Is(err, ErrAdmissionDenied),
			errors.Is(err, ErrResourceUnavailable), errors.Is(err, ErrScopeNotAllowed):
			return req, o.ErrInactiveToken
		default:
			return nil, err
		}
	}
	return req, nil
}

// UpdateRefreshTokenSession 更新刷新令牌 payload（不轮换场景；保持 active 与同批 access 绑定）。
func (s *dbStore) UpdateRefreshTokenSession(ctx context.Context, signature string, request o.Requester) error {
	d := dao.NewOAuthRefreshTokenDao(s.daoOpts()...)
	row, err := d.GetByTokenHash(ctx, sha256Hex(signature))
	if err != nil {
		return err
	}
	if row == nil {
		return o.ErrNotFound
	}
	payload := payloadFromRequester(request, getPayloadGrantVersion(&row.Payload))
	row.Payload = payload
	return dao.UpdateFields(dbclient.CrossTenantContext(ctx), d.Dao, row.ID, row, "payload", "updated_at")
}

// DeleteRefreshTokenSession 物理删除刷新令牌行（删除不存在的行不报错）。
func (s *dbStore) DeleteRefreshTokenSession(ctx context.Context, signature string) error {
	_, err := dao.NewOAuthRefreshTokenDao(s.daoOpts()...).DeleteByTokenHash(ctx, sha256Hex(signature))
	return err
}

// RotateRefreshToken 在换码事务内轮换刷新令牌：
//   - 锁 grant 行，核对 status=active / version 快照 / 实时准入；
//   - 把当前 refresh 置 active=disable；删除同 requestID 的旧 access token 存根；
//   - 任何不满足 → ErrInactiveToken（Authelia 映射 invalid_grant 并撤族）。
func (s *dbStore) RotateRefreshToken(ctx context.Context, requestID string, signature string) error {
	row, err := dao.NewOAuthRefreshTokenDao(s.daoOpts()...).GetByTokenHash(ctx, sha256Hex(signature))
	if err != nil {
		return err
	}
	if row == nil {
		return o.ErrNotFound
	}
	if row.RequestID != requestID {
		return o.ErrNotFound
	}
	if row.Active != model.OAuthRefreshTokenActiveFlagEnable {
		return o.ErrInactiveToken
	}
	grant, err := s.lockGrantByID(ctx, row.GrantID)
	if err != nil {
		return err
	}
	clientID := ""
	if grant != nil {
		clientID = grant.ClientID
	}
	var req *o.Request
	if clientID != "" {
		if client, cErr := s.a.clientForHydration(ctx, clientID); cErr == nil {
			req = requesterFromPayload(&row.Payload, client, row.ExpiresAt, o.RefreshToken)
			req.ID = row.RequestID
		}
	}
	scopes := append([]string(nil), row.Payload.GrantedScopes...)
	if len(scopes) == 0 {
		scopes = append([]string(nil), row.Payload.RequestedScopes...)
	}
	if err := s.validateGrantInFlow(ctx, grant, getPayloadGrantVersion(&row.Payload), scopes, req); err != nil {
		switch {
		case errors.Is(err, o.ErrInactiveToken), errors.Is(err, ErrAdmissionDenied),
			errors.Is(err, ErrResourceUnavailable), errors.Is(err, ErrScopeNotAllowed):
			return o.ErrInactiveToken
		default:
			return err
		}
	}
	if grant == nil || grant.ID != row.GrantID {
		return o.ErrInactiveToken
	}
	affected, err := dao.NewOAuthRefreshTokenDao(s.daoOpts()...).DisableByTokenHash(ctx, sha256Hex(signature))
	if err != nil {
		return err
	}
	if !affected {
		return o.ErrInactiveToken
	}
	// 同 requestID 的旧 access token 立即失效（在线撤销 / 内省 inactive）。
	if err := s.RevokeAccessToken(ctx, requestID); err != nil {
		return err
	}
	return nil
}

// RevokeRefreshToken 撤销某刷新族（requestID）下全部刷新令牌（active=disable）。
func (s *dbStore) RevokeRefreshToken(ctx context.Context, requestID string) error {
	_, err := dao.NewOAuthRefreshTokenDao(s.daoOpts()...).DisableByRequestID(ctx, requestID)
	return err
}

// RevokeAccessToken 删除某刷新族（requestID）下全部 access token 存根。
func (s *dbStore) RevokeAccessToken(ctx context.Context, requestID string) error {
	_, err := dao.NewOAuthAccessTokenDao(s.daoOpts()...).DeleteByRequestID(ctx, requestID)
	return err
}

// ---------- PKCE Storage ----------

// GetPKCERequestSession 复用授权码行中保存的授权请求表单（redirect_uri / code_challenge /
// code_challenge_method 等）作为 PKCE 校验上下文。
func (s *dbStore) GetPKCERequestSession(ctx context.Context, signature string, _ o.Session) (o.Requester, error) {
	row, err := dao.NewOAuthAuthCodeDao(s.daoOpts()...).GetByCodeHash(ctx, sha256Hex(signature))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, o.ErrNotFound
	}
	if !row.ExpiresAt.After(s.a.now().UTC()) {
		return nil, o.ErrNotFound
	}
	client, err := s.a.clientForHydration(ctx, row.ClientID)
	if err != nil {
		return nil, fmt.Errorf("oauthas: hydrate PKCE client: %w", err)
	}
	req := requesterFromPayload(&row.Payload, client, row.ExpiresAt, o.AuthorizeCode)
	req.ID = row.RequestID
	return req, nil
}

// CreatePKCERequestSession 把 PKCE 参数合并进授权码行的 payload.form（不覆盖已存的
// redirect_uri / scope，避免破坏授权码绑定校验与重放检测）。
func (s *dbStore) CreatePKCERequestSession(ctx context.Context, signature string, request o.Requester) error {
	d := dao.NewOAuthAuthCodeDao(s.daoOpts()...)
	row, err := d.GetByCodeHash(ctx, sha256Hex(signature))
	if err != nil {
		return err
	}
	if row == nil {
		return o.ErrNotFound
	}
	form := payloadToForm(row.Payload.Form)
	for k, vals := range request.GetRequestForm() {
		if k == "code_challenge" || k == "code_challenge_method" {
			form[k] = append([]string(nil), vals...)
		}
	}
	row.Payload.Form = formToPayload(form)
	return dao.UpdateFields(dbclient.CrossTenantContext(ctx), d.Dao, row.ID, row, "payload")
}

// DeletePKCERequestSession 不删除授权码行：重放检测仍需要授权码行上的表单（code_challenge
// / code_challenge_method / redirect_uri）。PKCE 上下文随授权码行 TTL 过期。
func (s *dbStore) DeletePKCERequestSession(_ context.Context, _ string) error { return nil }

// SetPKCEChallengeUsed 记录某客户端已使用过的 code_challenge（至 expiresAt），复用即拒。
// 使用共享 Redis（多副本一致）；Redis 不可用时 fail-closed（返回错误）。
func (s *dbStore) SetPKCEChallengeUsed(ctx context.Context, clientID, challenge string, expiresAt time.Time) error {
	rc := s.a.redis
	if rc == nil {
		return errors.New("oauthas: redis unavailable for PKCE challenge replay detection")
	}
	ttl := expiresAt.Sub(s.a.now().UTC())
	if ttl <= 0 {
		ttl = s.a.codeTTL
	}
	key := pkceUsedKeyPrefix + sha256Hex(clientID) + ":" + sha256Hex(challenge)
	ok, err := rc.SetNX(ctx, key, "1", ttl).Result()
	if err != nil {
		return err
	}
	if !ok {
		return o.ErrPKCEChallengeReused
	}
	return nil
}

// ---------- Adapter 侧：凭证 profile 路由 / grant 协议态撤销 ----------

// LookupCredentialProfile 在验证凭证之前根据 DB 中的协议状态定位唯一 profile：
// 按 code hash / refresh hash / access signature 摘要依次查三张资源 profile 状态表。
// 命中即返回 (resource_delegated, true)；未命中返回 (legacy, false)（旧 OIDC 继续走既有适配器）。
// 已消费 / 已撤销的行仍然命中（按其所属 profile 路由，交给对应适配器返回 invalid_grant，不 fallback）。
func (a *Adapter) LookupCredentialProfile(ctx context.Context, credential string) (contract.TokenProfile, bool) {
	if a == nil || !a.enabled || credential == "" {
		return contract.TokenProfileLegacy, false
	}
	cctx := dbclient.CrossTenantContext(ctx)
	opts := a.store.daoOpts()

	// access token：JWT 签名段摘要（AccessTokenSignature 对非 JWT 形态返回空串）。
	if sig := a.jwtProfileCore.AccessTokenSignature(ctx, credential); sig != "" {
		if row, err := dao.NewOAuthAccessTokenDao(opts...).GetBySignature(cctx, sha256Hex(sig)); err == nil && row != nil {
			return contract.TokenProfileResourceDelegated, true
		}
	}
	// authorization code：HMAC signature 段摘要。
	if sig := a.hmacStrategy.AuthorizeCodeSignature(ctx, credential); sig != "" {
		if row, err := dao.NewOAuthAuthCodeDao(opts...).GetByCodeHash(cctx, sha256Hex(sig)); err == nil && row != nil {
			return contract.TokenProfileResourceDelegated, true
		}
	}
	// refresh token：HMAC signature 段摘要。
	if sig := a.hmacStrategy.RefreshTokenSignature(ctx, credential); sig != "" {
		if row, err := dao.NewOAuthRefreshTokenDao(opts...).GetByTokenHash(cctx, sha256Hex(sig)); err == nil && row != nil {
			return contract.TokenProfileResourceDelegated, true
		}
	}
	// access token 行已被撤销 / 轮换删除后（内省、重复撤销），DB 无法命中；
	// 此时用 JWT 未验签 payload 的 token_profile 作路由判别（仅路由，验签仍由适配器完成）。
	// 这避免把已撤销的资源令牌误送旧 OIDC 适配器（其内省会得到错误而非 active:false）。
	if profile, ok := unverifiedJWTProfile(credential); ok {
		return profile, true
	}
	return contract.TokenProfileLegacy, false
}

// unverifiedJWTProfile 仅读取 JWT payload 的 token_profile claim 用于路由判别；
// 不验证签名、不用于任何授权判断。只有显式 resource_delegated 才命中。
func unverifiedJWTProfile(raw string) (contract.TokenProfile, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	var claims struct {
		TokenProfile contract.TokenProfile `json:"token_profile"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", false
	}
	if claims.TokenProfile == contract.TokenProfileResourceDelegated {
		return claims.TokenProfile, true
	}
	return "", false
}

// RevokeGrantTokens 在调用方事务之外撤销某 grant 的全部协议态：刷新族全部 disable、
// access token 存根全部删除。供 T12/T14 在撤销 grant 后调用（或使用 WithDB 版本
// 与 grant 状态更新放在同一事务里）。
func (a *Adapter) RevokeGrantTokens(ctx context.Context, grantID string) error {
	if a == nil || !a.enabled {
		return nil
	}
	return a.revokeGrantTokens(ctx, a.store.daoOpts(), grantID)
}

// RevokeGrantTokensWithDB 与 RevokeGrantTokens 相同，但绑定调用方提供的 *gorm.DB
// （通常是 grant 状态更新所在的事务），保证「grant revoked + 刷新族失效」原子。
func (a *Adapter) RevokeGrantTokensWithDB(ctx context.Context, db *gorm.DB, grantID string) error {
	if a == nil || !a.enabled {
		return nil
	}
	if db == nil {
		return errors.New("oauthas: nil db for RevokeGrantTokensWithDB")
	}
	opts := []dao.DaoOption{dao.WithDBGetter(func(c context.Context) *gorm.DB { return db.WithContext(c) })}
	return a.revokeGrantTokens(ctx, opts, grantID)
}

func (a *Adapter) revokeGrantTokens(ctx context.Context, opts []dao.DaoOption, grantID string) error {
	if grantID == "" {
		return errors.New("oauthas: grantID is required")
	}
	cctx := dbclient.CrossTenantContext(ctx)
	if _, err := dao.NewOAuthRefreshTokenDao(opts...).DisableByGrantID(cctx, grantID); err != nil {
		return err
	}
	accessDao := dao.NewOAuthAccessTokenDao(opts...)
	if err := accessDao.DB(cctx).Where("grant_id = ?", grantID).Delete(&model.OAuthAccessTokenEntity{}).Error; err != nil {
		return err
	}
	return nil
}

// grantVersionCtx 将 consent 批准后的 grant.version 快照带入 NewAuthorizeResponse，
// 防止「同意提交」到「授权码落库」之间被另一个并发同意/撤销改动版本。
type grantVersionContextKey struct{}

func withGrantVersion(ctx context.Context, version int) context.Context {
	return context.WithValue(ctx, grantVersionContextKey{}, version)
}

func grantVersionFromContext(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	if v, ok := ctx.Value(grantVersionContextKey{}).(int); ok {
		return v
	}
	return 0
}
