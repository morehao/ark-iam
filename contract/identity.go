package contract

import (
	"context"
	"errors"
)

// Identity 是校验通过的令牌身份（框架无关，纯数据）。
//
// 字段口径（见设计文档「分层与接入点」）：
//   - PersonID：sub=person:<id> 解析出的自然人 ID；机器令牌为空
//   - TenantID：claim tenant_id，租户作用域与审计隔离键
//   - UserID：claim user_id = user.id，**审计主键**（与 IAM 自身 created_by 口径一致）
//   - ClientID：aud 命中的本应用 client_id
//   - IsMachine：由已验证的 TokenProfile == TokenProfileResourceClientCredentials 推导
//     （token_usage 不再是判据）
//   - SessionID：sid，用于按会话作废与 back-channel 登出匹配
//   - Scopes：标准 scope 声明（空格分隔），用于目录 API 等 M2M 权限判定
//   - Groups：服务账号在 resource.app_id 下的角色 code 去重集合（仅 app-bound 资源）
//   - TokenProfile：令牌 profile；旧令牌无 token_profile claim 时为 legacy，
//     MCP 用户委托令牌为 resource_delegated，服务账号 client_credentials 令牌为
//     resource_client_credentials（必须由显式资源入口校验）
type Identity struct {
	PersonID     string
	TenantID     string
	UserID       string
	ClientID     string
	IsMachine    bool
	SessionID    string
	Scopes       []string
	Groups       []string
	TokenProfile TokenProfile
}

// HasScope 报告该身份是否携带指定 scope。
func (i *Identity) HasScope(scope string) bool {
	if i == nil {
		return false
	}
	for _, s := range i.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// HasGroup 报告该身份是否携带指定 group（服务账号在 resource.app_id 下的角色 code）。
func (i *Identity) HasGroup(group string) bool {
	if i == nil {
		return false
	}
	for _, g := range i.Groups {
		if g == group {
			return true
		}
	}
	return false
}

// RequireScopeAndGroup 同时校验该身份具备指定 scope 与 group（授权判定，不是认证）。
//
// 返回 nil 表示两者都具备。缺 scope 时 errors.Is(err, ErrMissingScope) 成立；
// 缺 group 时 errors.Is(err, ErrMissingGroup) 成立；两者都缺时两个判断都成立
// （errors.Join）。调用方（RP）应把任何非 nil 错误映射为 403。
func (i *Identity) RequireScopeAndGroup(scope, group string) error {
	missingScope := !i.HasScope(scope)
	missingGroup := !i.HasGroup(group)
	if !missingScope && !missingGroup {
		return nil
	}
	if missingScope && missingGroup {
		return errors.Join(ErrMissingScope, ErrMissingGroup)
	}
	if missingScope {
		return ErrMissingScope
	}
	return ErrMissingGroup
}

// identityContextKey 是身份在 context 中的私有键类型。
type identityContextKey struct{}

// WithIdentity 把已验证身份放入 context（消费者侧中间件使用）。
func WithIdentity(ctx context.Context, identity *Identity) context.Context {
	if ctx == nil || identity == nil {
		return ctx
	}
	return context.WithValue(ctx, identityContextKey{}, identity)
}

// IdentityFrom 从 context 取回已验证身份；未注入时返回 nil。
func IdentityFrom(ctx context.Context) *Identity {
	if ctx == nil {
		return nil
	}
	identity, _ := ctx.Value(identityContextKey{}).(*Identity)
	return identity
}
