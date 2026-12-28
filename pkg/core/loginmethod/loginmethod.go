// Package loginmethod 是「登录方式（标识类型 × 凭证方式）」策略的单一事实源：
//   - 标识格式 → 登录标识类型（ClassifyIdentifier，登录分流与门禁共用，保证判定不漂移）；
//   - 登录方式为组合方式 LoginMethod（当前仅密码组合 username_password / email_password /
//     phone_password；后续验证码 email_otp / phone_otp 作为独立方式加入）；
//   - 应用级策略（iam_application.allow_{username,email,phone}_password_login）；
//   - D 租户级策略（iam_tenant.allow_{username,email,phone}_password_login，按请求 issuer 命中的 dedicated 租户）；
//   - 两层策略的生效口径：交集（各自都是限制层，任何一层都不能扩大另一层的允许范围）。
//
// 登录入口（/oidc/login）与登录页前置查询（/oidc/login-config）都必须经由本包求值，
// 禁止在任一调用点另写一套字段解析或交集逻辑。本包只依赖 pkg/{core/application,dao,model}，
// 不引用具体 app。
package loginmethod

import (
	"context"
	"strings"

	"github.com/morehao/ark-iam/pkg/core/application"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
)

// Policy 是一次请求的登录方式策略求值结果。
type Policy struct {
	// Allowed 应用级与 D 租户级允许登录方式的交集（固定顺序）；空集合表示不允许任何登录方式。
	Allowed model.LoginMethodList
	// Application 本次登录客户端绑定的应用；未找到（client 不存在/未绑定应用）时为 nil，
	// 此时应用层不施加限制（只有显式策略才限制；保持无绑定场景的既有行为）。
	Application *model.ApplicationEntity
	// Tenant 本次请求 issuer 命中的 dedicated（D）租户；中央/共享 issuer 或未命中时为 nil。
	Tenant *model.TenantEntity
}

// ApplicationResolver 解析本次登录客户端所属的应用（由调用方注入，用于预注册 client 之外的
// 客户端形态，如 auth 域的 CIMD URL 客户端经绑定关系解析到应用）。
// 返回 (nil, nil) 表示解析不到应用（可预期边界，该层不施加限制）；仅系统错误返回 error。
type ApplicationResolver func(ctx context.Context, issuer, clientID string) (*model.ApplicationEntity, error)

// ClassifyIdentifier 按登录标识格式判定其登录标识类型（LoginIdentifierType）。
// 规则必须与登录查询分流完全一致（原 resolvePersonLogin 的格式判定）：
//   - 含 @ → email
//   - 长度 ≥ 11 且以 1 开头 → phone
//   - 其余非空 → username
//   - 空串 → ""（由登录链路按 AuthIdentifierRequiredError 处理）
//
// 凭证方式由登录端点/流程决定（如 /oidc/login 恒为 password），再经 model.LoginMethodFor
// 组合为完整登录方式：同一标识类型（如 email）的密码与验证码方式是两套独立开关。
func ClassifyIdentifier(identifier string) model.LoginIdentifierType {
	identifier = strings.TrimSpace(identifier)
	switch {
	case identifier == "":
		return ""
	case strings.Contains(identifier, "@"):
		return model.LoginIdentifierEmail
	case len(identifier) >= 11 && strings.HasPrefix(identifier, "1"):
		return model.LoginIdentifierPhone
	default:
		return model.LoginIdentifierUsername
	}
}

// Resolve 计算本次登录请求的生效登录方式。
//
// issuer 为请求 issuer（多 issuer 部署由 Host 解析结果提供）；clientID 为本次授权请求的 client_id：
//  1. 应用级：按 (issuer, client_id) 解析应用，取 application.AllowedLoginMethods；
//  2. D 租户级：issuer 非空时按 issuer 命中 dedicated 租户，取 tenant.AllowedLoginMethods；
//  3. 生效集合 = 全部支持方式 ∩ 应用级 ∩ D 租户级。
//
// 未解析到应用/租户属于可预期边界（不报错、不限制）；仅数据库等系统错误向上返回。
func Resolve(ctx context.Context, db gormdao.DBGetter, issuer, clientID string) (*Policy, error) {
	return ResolveWithApplicationResolver(ctx, db, issuer, clientID, nil)
}

// ResolveWithApplicationResolver 同 Resolve，但允许调用方注入应用解析器（appResolver 为 nil
// 时回落 application.GetByClientIDWithDB）。预注册客户端之外的形态（如 CIMD URL 客户端）由
// auth 域结合自身协议存储解析绑定应用后传入，保证「按应用配置的登录方式」对其同样生效。
func ResolveWithApplicationResolver(ctx context.Context, db gormdao.DBGetter, issuer, clientID string, appResolver ApplicationResolver) (*Policy, error) {
	policy := &Policy{Allowed: model.AllLoginMethods()}

	var (
		appEntity *model.ApplicationEntity
		err       error
	)
	if appResolver != nil {
		appEntity, err = appResolver(ctx, issuer, clientID)
	} else {
		appEntity, err = application.GetByClientIDWithDB(db, ctx, issuer, clientID)
	}
	if err != nil {
		return nil, err
	}
	policy.Application = appEntity
	if appEntity != nil {
		policy.Allowed = policy.Allowed.Intersect(appEntity.AllowedLoginMethods())
	}

	if issuer != "" {
		tenantEntity, tErr := resolveDedicatedTenantByIssuer(ctx, db, issuer)
		if tErr != nil {
			return nil, tErr
		}
		policy.Tenant = tenantEntity
		if tenantEntity != nil {
			policy.Allowed = policy.Allowed.Intersect(tenantEntity.AllowedLoginMethods())
		}
	}
	return policy, nil
}

// resolveDedicatedTenantByIssuer 按派生缓存 issuer 命中 D 租户。
// iam_tenant 是全局表（无 tenant_id 列），这里显式声明跨租户作用域，避免依赖"ctx 恰好无作用域"。
// 共享/平台租户 issuer 为空，不会命中；D 租户 issuer 变更/清空由域名动作同事务维护。
func resolveDedicatedTenantByIssuer(ctx context.Context, db gormdao.DBGetter, issuer string) (*model.TenantEntity, error) {
	var opts []dao.DaoOption
	if db != nil {
		opts = append(opts, dao.WithDBGetter(db))
	}
	tenantEntity, err := dao.NewTenantDao(opts...).GetByCond(dbclient.CrossTenantContext(ctx), &dao.TenantCond{
		Issuer:        issuer,
		IsolationMode: model.TenantIsolationDedicated,
	})
	if err != nil {
		glog.Errorf(ctx, "[loginmethod.resolveDedicatedTenantByIssuer] dao tenant GetByCond fail, err:%v, issuer:%s", err, issuer)
		return nil, err
	}
	if tenantEntity == nil || tenantEntity.ID == "" {
		return nil, nil
	}
	return tenantEntity, nil
}
