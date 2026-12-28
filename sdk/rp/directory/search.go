package directory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/morehao/ark-iam/contract/directory"
)

// 搜索与定位（设计 §6）：
//   - 默认**无缓存、无 stale、无自动重试**，不写入旧成员缓存；
//   - 只读 POST（D5 已确认）；
//   - HTTP 成功后按条数判定 MemberByEmail/Phone：0 → ErrNotFound，1 → 摘要，多条 → ErrAmbiguous；
//     绝不把 403 或路由 404 当成成员不存在；
//   - 错误消息不拼原始输入或响应正文。

// 搜索相关错误（与旧 GET 的错误集分开）。
var (
	// ErrAmbiguous 表示联系方式的精确定位命中多条（不猜测）。
	ErrAmbiguous = errors.New("directory: ambiguous match")
	// ErrInvalidFilter 表示 400 invalid_filter。
	ErrInvalidFilter = errors.New("directory: invalid filter")
	// ErrQueryTooComplex 表示 400 query_too_complex。
	ErrQueryTooComplex = errors.New("directory: query too complex")
	// ErrInvalidCursor 表示 400 invalid_cursor。
	ErrInvalidCursor = errors.New("directory: invalid cursor")
	// ErrExpandLimit 表示 400 expand_limit。
	ErrExpandLimit = errors.New("directory: expand limit exceeded")
	// ErrTooManyRequests 表示 429（限流）。可用 errors.As 取 *RateLimitError 拿 Retry-After。
	ErrTooManyRequests = errors.New("directory: too many requests")
	// ErrSearchUnsupported 表示搜索端点不存在（路由 404，通常是服务端未上线）。
	ErrSearchUnsupported = errors.New("directory: search endpoint unavailable")
)

// RateLimitError 是 429 的带 Retry-After 的具体错误（Unwrap → ErrTooManyRequests）。
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string { return "directory: too many requests" }
func (e *RateLimitError) Unwrap() error { return ErrTooManyRequests }

// 搜索响应信封（成功时 {code:0, data: {list, page}}）。
type searchEnvelope struct {
	Code      int             `json:"code"`
	RequestID string          `json:"requestID"`
	Msg       string          `json:"msg"`
	Data      json.RawMessage `json:"data"`
}

type searchErrorEnvelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data *struct {
		Reason string `json:"reason"`
	} `json:"data"`
}

// SearchMembers 调用 POST /v1/rp/directory/members/search。
func (c *Client) SearchMembers(ctx context.Context, req *directory.MemberSearchReq) (*directory.MemberSearchResp, error) {
	if req == nil {
		req = &directory.MemberSearchReq{}
	}
	var out directory.MemberSearchResp
	if err := c.postSearch(ctx, "/directory/members/search", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchDepartments 调用 POST /v1/rp/directory/departments/search。
func (c *Client) SearchDepartments(ctx context.Context, req *directory.DepartmentSearchReq) (*directory.DepartmentSearchResp, error) {
	if req == nil {
		req = &directory.DepartmentSearchReq{}
	}
	var out directory.DepartmentSearchResp
	if err := c.postSearch(ctx, "/directory/departments/search", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchRoles 调用 POST /v1/rp/directory/roles/search。
func (c *Client) SearchRoles(ctx context.Context, req *directory.RoleSearchReq) (*directory.RoleSearchResp, error) {
	if req == nil {
		req = &directory.RoleSearchReq{}
	}
	var out directory.RoleSearchResp
	if err := c.postSearch(ctx, "/directory/roles/search", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchDepartmentMemberships 调用 POST /v1/rp/directory/department-memberships/search。
func (c *Client) SearchDepartmentMemberships(ctx context.Context, req *directory.DepartmentMembershipSearchReq) (*directory.DepartmentMembershipSearchResp, error) {
	if req == nil {
		req = &directory.DepartmentMembershipSearchReq{}
	}
	var out directory.DepartmentMembershipSearchResp
	if err := c.postSearch(ctx, "/directory/department-memberships/search", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchRoleAssignments 调用 POST /v1/rp/directory/role-assignments/search。
func (c *Client) SearchRoleAssignments(ctx context.Context, req *directory.RoleAssignmentSearchReq) (*directory.RoleAssignmentSearchResp, error) {
	if req == nil {
		req = &directory.RoleAssignmentSearchReq{}
	}
	var out directory.RoleAssignmentSearchResp
	if err := c.postSearch(ctx, "/directory/role-assignments/search", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MemberByPhone 通过手机号精确定位成员：调用 SearchMembers 一次并设 limit=2。
//
// 0 条 → ErrNotFound；1 条 → 摘要；≥2 条 → ErrAmbiguous。
// 仅在 HTTP 成功后判断条数：401/403/404(路由) 等会原样返回对应错误，绝不当作未找到。
func (c *Client) MemberByPhone(ctx context.Context, phone string) (*directory.MemberSummary, error) {
	req := &directory.MemberSearchReq{
		Filter: memberfilterPhoneEquals(phone),
		Page:   directory.PageRequest{Limit: 2},
	}
	return c.memberByContact(ctx, req)
}

// MemberByEmail 通过邮箱精确定位成员（同 MemberByPhone 语义）。
func (c *Client) MemberByEmail(ctx context.Context, email string) (*directory.MemberSummary, error) {
	req := &directory.MemberSearchReq{
		Filter: memberfilterEmailEquals(email),
		Page:   directory.PageRequest{Limit: 2},
	}
	return c.memberByContact(ctx, req)
}

func (c *Client) memberByContact(ctx context.Context, req *directory.MemberSearchReq) (*directory.MemberSummary, error) {
	resp, err := c.SearchMembers(ctx, req)
	if err != nil {
		return nil, err
	}
	switch len(resp.List) {
	case 0:
		return nil, ErrNotFound
	case 1:
		m := resp.List[0]
		return &m, nil
	default:
		return nil, ErrAmbiguous
	}
}

// memberfilterPhoneEquals / memberfilterEmailEquals 构造单叶过滤节点。
// （避免在 SDK 主包 import memberfilter 子包造成循环：子包只依赖 contract，
//
//	主包这里直接构造等价节点。）
func memberfilterPhoneEquals(phone string) *directory.MemberFilter {
	return &directory.MemberFilter{Phone: &directory.EqFilter{Eq: phone}}
}

func memberfilterEmailEquals(email string) *directory.MemberFilter {
	return &directory.MemberFilter{Email: &directory.EqFilter{Eq: email}}
}

// postSearch 发起一次只读 POST 搜索（不缓存、不重试、不 stale）。
func (c *Client) postSearch(ctx context.Context, path string, in any, out any) error {
	payload, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("directory: encode search request: %w", err)
	}
	token, err := c.cfg.Tokens.Token(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		trimsRightSlash(c.cfg.BaseURL)+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("directory: build search request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	switch {
	case resp.StatusCode == http.StatusOK:
		var env searchEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			return fmt.Errorf("directory: decode search response: %w", err)
		}
		if len(env.Data) > 0 {
			if err := json.Unmarshal(env.Data, out); err != nil {
				return fmt.Errorf("directory: decode search data: %w", err)
			}
		}
		return nil
	case resp.StatusCode == http.StatusBadRequest:
		return classifySearchBadRequest(body)
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusForbidden:
		return ErrForbidden
	case resp.StatusCode == http.StatusNotFound:
		return ErrSearchUnsupported
	case resp.StatusCode == http.StatusTooManyRequests:
		return rateLimitError(resp.Header.Get("Retry-After"))
	case resp.StatusCode >= 500:
		return fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	default:
		return fmt.Errorf("directory: unexpected search status %d", resp.StatusCode)
	}
}

func trimsRightSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func classifySearchBadRequest(body []byte) error {
	var env searchErrorEnvelope
	if err := json.Unmarshal(body, &env); err == nil && env.Data != nil {
		switch env.Data.Reason {
		case "invalid_filter":
			return ErrInvalidFilter
		case "query_too_complex":
			return ErrQueryTooComplex
		case "invalid_cursor":
			return ErrInvalidCursor
		case "expand_limit":
			return ErrExpandLimit
		}
	}
	return ErrInvalidFilter
}

func rateLimitError(retryAfterHeader string) error {
	var ra time.Duration
	if secs, err := strconv.Atoi(retryAfterHeader); err == nil && secs > 0 {
		ra = time.Duration(secs) * time.Second
	}
	return &RateLimitError{RetryAfter: ra}
}

// 目录搜索 wire 类型仍以 contract/directory 为唯一事实源；SDK 主包用类型别名暴露。
type (
	MemberSearchReq                = directory.MemberSearchReq
	MemberSearchResp               = directory.MemberSearchResp
	MemberSummary                  = directory.MemberSummary
	MemberDepartmentSummary        = directory.MemberDepartmentSummary
	RoleSummary                    = directory.RoleSummary
	DepartmentSearchReq            = directory.DepartmentSearchReq
	DepartmentSearchResp           = directory.DepartmentSearchResp
	DepartmentSummary              = directory.DepartmentSummary
	RoleSearchReq                  = directory.RoleSearchReq
	RoleSearchResp                 = directory.RoleSearchResp
	DepartmentMembershipSearchReq  = directory.DepartmentMembershipSearchReq
	DepartmentMembershipSearchResp = directory.DepartmentMembershipSearchResp
	DepartmentMembershipSummary    = directory.DepartmentMembershipSummary
	RoleAssignmentSearchReq        = directory.RoleAssignmentSearchReq
	RoleAssignmentSearchResp       = directory.RoleAssignmentSearchResp
	RoleAssignmentSummary          = directory.RoleAssignmentSummary
	PageRequest                    = directory.PageRequest
	PageResponse                   = directory.PageResponse
	SortSpec                       = directory.SortSpec
	MemberFilter                   = directory.MemberFilter
	NameFilter                     = directory.NameFilter
	EqFilter                       = directory.EqFilter
	MemberDepartmentFilter         = directory.MemberDepartmentFilter
	MemberRoleFilter               = directory.MemberRoleFilter
	MemberStatus                   = directory.MemberStatus
	MemberUserType                 = directory.MemberUserType
	DepartmentRelationType         = directory.DepartmentRelationType
	DepartmentScope                = directory.DepartmentScope
	NameMatchMethod                = directory.NameMatchMethod
	SortDirection                  = directory.SortDirection
	MemberExpand                   = directory.MemberExpand
	DepartmentExpand               = directory.DepartmentExpand
	DepartmentMembershipExpand     = directory.DepartmentMembershipExpand
	RoleAssignmentExpand           = directory.RoleAssignmentExpand
)
