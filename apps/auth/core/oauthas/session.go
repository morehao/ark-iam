package oauthas

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/sso"
)

// 登录会话解析相关的哨兵错误。
var (
	// ErrNoLoginSession 表示当前浏览器请求没有有效的 SSO 登录会话。
	ErrNoLoginSession = errors.New("oauthas: no valid SSO login session")
	// ErrTenantSelectionRequired 表示登录人属于多个租户，需要服务端选定的使用租户
	// （由 T12/T13 注入的 TenantSelector / SessionResolver 提供），不能由客户端参数决定。
	ErrTenantSelectionRequired = errors.New("oauthas: tenant selection required")
	// ErrNoTenantMembership 表示登录人在目标租户没有有效成员身份。
	ErrNoTenantMembership = errors.New("oauthas: no active tenant membership")
)

// LoginSession 是服务端可信的登录上下文：已验证的 SSO 会话 + 服务端选定的使用租户与成员。
//
// TenantID 是「使用租户」（写 grant / token 的租户作用域），不是资源归属租户；
// 绝不从 authorize/token 的客户端参数推导。
type LoginSession struct {
	SessionID      string
	PersonID       string
	TenantID       string
	TenantMemberID string
	AuthTime       *time.Time
	AMR            []string
}

// SessionResolver 解析浏览器请求的登录会话（SSO cookie + 服务端租户选择）。
type SessionResolver interface {
	Resolve(ctx context.Context, r *http.Request) (*LoginSession, error)
}

// TenantSelector 选择当前登录会话的使用租户（服务端事实）。
type TenantSelector interface {
	SelectTenant(ctx context.Context, personID, sessionID string) (tenantID string, err error)
}

// TenantSelectorFunc 让函数适配 TenantSelector。
type TenantSelectorFunc func(ctx context.Context, personID, sessionID string) (string, error)

// SelectTenant 实现 TenantSelector。
func (f TenantSelectorFunc) SelectTenant(ctx context.Context, personID, sessionID string) (string, error) {
	return f(ctx, personID, sessionID)
}

// SingleMembershipTenantSelector 是默认的服务端租户选择器：登录人只有一个有效成员租户时
// 自动选定该租户；零个/多个租户时 fail-closed（ErrNoTenantMembership /
// ErrTenantSelectionRequired）。多租户真实登录态需要 T12/T13 注入「已选租户」来源。
type SingleMembershipTenantSelector struct{}

// SelectTenant 实现 TenantSelector。
func (SingleMembershipTenantSelector) SelectTenant(ctx context.Context, personID, _ string) (string, error) {
	tenants, err := activeMemberTenants(ctx, personID)
	if err != nil {
		return "", err
	}
	switch len(tenants) {
	case 0:
		return "", ErrNoTenantMembership
	case 1:
		return tenants[0], nil
	default:
		return "", ErrTenantSelectionRequired
	}
}

// activeMemberTenants 查询登录人多租户下的有效成员租户 id（去重、排序）。
func activeMemberTenants(ctx context.Context, personID string) ([]string, error) {
	if personID == "" {
		return nil, ErrNoLoginSession
	}
	list, err := dao.NewUserDao().GetListByCond(dbclient.CrossTenantContext(ctx), &dao.UserCond{
		PersonID: personID,
		UserType: model.UserTypeMember,
		Status:   model.UserStatusActive,
	})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for i := range list {
		tid := list[i].TenantID
		if tid == "" {
			continue
		}
		if _, ok := seen[tid]; ok {
			continue
		}
		seen[tid] = struct{}{}
		out = append(out, tid)
	}
	return out, nil
}

// SSOSessionResolver 是默认的 SessionResolver：
//  1. 读取并校验既有 pkg/sso 会话 cookie（iam_sso_session）→ personID；
//  2. 校验会话 issuer（若会话记录了 issuer，必须等于平台 issuer）；
//  3. 通过 TenantSelector 取服务端选定的使用租户，并解析该租户下有效成员行（iam_user.id）。
type SSOSessionResolver struct {
	Issuer         string
	TenantSelector TenantSelector
	// Store 可注入 SSO 会话存储（测试 / 装配）；nil 时使用 sso.NewSSOSessionStore()。
	Store sso.SSOSessionStore
}

// NewSSOSessionResolver 构造默认 SSO 会话解析器。
func NewSSOSessionResolver(issuer string, selector TenantSelector) *SSOSessionResolver {
	if selector == nil {
		selector = SingleMembershipTenantSelector{}
	}
	return &SSOSessionResolver{Issuer: issuer, TenantSelector: selector}
}

// Resolve 实现 SessionResolver。
func (r *SSOSessionResolver) Resolve(ctx context.Context, req *http.Request) (*LoginSession, error) {
	if req == nil {
		return nil, ErrNoLoginSession
	}
	cookie, err := req.Cookie(sso.SessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil, ErrNoLoginSession
	}
	store := r.Store
	if store == nil {
		store = sso.NewSSOSessionStore()
	}
	personID, err := store.ValidateSession(ctx, cookie.Value)
	if err != nil || personID == "" {
		return nil, ErrNoLoginSession
	}
	if r.Issuer != "" {
		if issuer := store.SessionIssuer(ctx, cookie.Value); issuer != "" && issuer != r.Issuer {
			return nil, ErrNoLoginSession
		}
	}
	selector := r.TenantSelector
	if selector == nil {
		selector = SingleMembershipTenantSelector{}
	}
	tenantID, err := selector.SelectTenant(ctx, personID, cookie.Value)
	if err != nil {
		return nil, err
	}
	if tenantID == "" {
		return nil, ErrTenantSelectionRequired
	}
	member, err := findActiveMember(ctx, personID, tenantID)
	if err != nil {
		return nil, err
	}
	authTime := store.SessionAuthTime(ctx, cookie.Value)
	amr := store.SessionAMR(ctx, cookie.Value)
	sess := &LoginSession{
		SessionID:      cookie.Value,
		PersonID:       personID,
		TenantID:       tenantID,
		TenantMemberID: member.ID,
		AMR:            amr,
	}
	if !authTime.IsZero() {
		t := authTime.UTC()
		sess.AuthTime = &t
	}
	return sess, nil
}

// findActiveMember 查询 (tenant, person) 的有效租户成员行（iam_user）。
func findActiveMember(ctx context.Context, personID, tenantID string) (*model.UserEntity, error) {
	if personID == "" || tenantID == "" {
		return nil, ErrNoTenantMembership
	}
	member, err := dao.NewUserDao().GetByCond(dbclient.ExplicitTenantContext(ctx, tenantID), &dao.UserCond{
		TenantID: tenantID,
		PersonID: personID,
		UserType: model.UserTypeMember,
		Status:   model.UserStatusActive,
	})
	if err != nil {
		return nil, err
	}
	if member == nil {
		return nil, ErrNoTenantMembership
	}
	return member, nil
}
