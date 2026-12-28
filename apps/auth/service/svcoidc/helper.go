package svcoidc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/pkg/core/application"
	"github.com/morehao/ark-iam/pkg/core/loginmethod"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objauth"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/glog"
)

// sessionAuditContext 将已解析的租户写入 context，供 CreateSession 落库 session 审计时读取 tenant_id。
func sessionAuditContext(ctx context.Context, tenantID string) context.Context {
	ctx = context.WithValue(ctx, sso.ContextKeyTenantID, tenantID)
	if iss := requestIssuer(ctx); iss != "" {
		ctx = context.WithValue(ctx, sso.ContextKeyIssuer, iss)
	}
	return ctx
}

func clientIDFromAuthRequest(authReq op.AuthRequest) string {
	if ar, ok := authReq.(*oidcop.AuthRequest); ok {
		return ar.GetClientID()
	}
	return ""
}

// appAccessEnforced 应用准入门禁是否开启（来源为持久化存储的开关，**默认关闭**）。
// 关闭时所有准入读取点直接放行，行为等价于门禁上线前（AC-13）；写入路径不受开关影响。
func (svc *oidcAuthSvc) appAccessEnforced() bool {
	return svc.provider != nil && svc.provider.Storage != nil && svc.provider.Storage.AppAccessEnforced()
}

// canUseClientApp 判定「该成员能否进入本次登录客户端所属的应用」，与令牌签发门禁共用
// pkg/core/application 的同一份判定式（订阅启用 ∧ 应用启用 ∧ 准入启用）。
// fail-closed：client_id 为空、客户端未绑定应用、应用行缺失一律 false；
// 查询失败如实上抛（系统错误不伪装成"无权限"）。
func (svc *oidcAuthSvc) canUseClientApp(ctx context.Context, clientID string, option objauth.TenantOption) (bool, error) {
	if !svc.appAccessEnforced() {
		return true, nil
	}
	if svc.provider == nil || svc.provider.Storage == nil {
		glog.Warnf(ctx, "[oidcAuthSvc.canUseClientApp] provider unavailable, deny, clientID:%s", clientID)
		return false, nil
	}
	// 与令牌签发门禁 resolveClientAppID 共用同一解析口径：预注册 client 按 code 查绑定应用；
	// CIMD URL client 经 iam_oauth_cimd_policy 找到绑定 client 取其 app_id（无 policy/停用 → 失败）。
	appID, err := svc.provider.Storage.ResolveClientAppID(ctx, clientID)
	if err != nil {
		glog.Errorf(ctx, "[oidcAuthSvc.canUseClientApp] resolve client app fail, clientID:%s, err:%v", clientID, err)
		return false, err
	}
	if appID == "" {
		glog.Warnf(ctx, "[oidcAuthSvc.canUseClientApp] client has no bound application, deny, clientID:%s", clientID)
		return false, nil
	}
	usable, err := application.CheckUsable(ctx, option.TenantID, option.UserID, appID)
	if err != nil {
		glog.Errorf(ctx, "[oidcAuthSvc.canUseClientApp] check app access fail, clientID:%s, tenantID:%s, userID:%s, appID:%s, err:%v",
			clientID, option.TenantID, option.UserID, appID, err)
		return false, err
	}
	return usable, nil
}

// safeAuditClientID 把可能超过 iam_audit_log.client_id varchar(64) 的 client_id（CIMD URL）
// 收敛成可落库的稳定标识；完整 URL 由调用方保留在 Detail 中供审计追溯。
// 预注册 client（≤64）原样返回，不改变既有审计值。
func safeAuditClientID(clientID string) string {
	if len(clientID) <= 64 {
		return clientID
	}
	sum := sha256.Sum256([]byte(clientID))
	return "cimd:" + hex.EncodeToString(sum[:])[:32]
}

// filterTenantsByClientApp 只保留「该成员在本客户端所属应用下已被准入」的租户选项，
// 使用户不会在多租户选择里选中一个必然失败的租户。开关关闭时原样返回（不查库）。
func (svc *oidcAuthSvc) filterTenantsByClientApp(ctx context.Context, clientID string, tenants []objauth.TenantOption) ([]objauth.TenantOption, error) {
	if !svc.appAccessEnforced() {
		return tenants, nil
	}
	usableTenants := make([]objauth.TenantOption, 0, len(tenants))
	for _, option := range tenants {
		usable, err := svc.canUseClientApp(ctx, clientID, option)
		if err != nil {
			return nil, err
		}
		if usable {
			usableTenants = append(usableTenants, option)
		}
	}
	return usableTenants, nil
}

// appAllowsPersonCreateTenant 仅判定应用策略层面是否允许 person 注册/建租户（不看 person 租户数）。
// 供 RegisterPerson/CreateTenant 作为"注册入口是否开放"的门禁。
// client_id → 应用的解析与应用策略读取统一在 pkg/core/application，
// 与通道 B 的 AllowJoinByInvite 共用同一份实现（禁止各写一套）。
func (svc *oidcAuthSvc) appAllowsPersonCreateTenant(ctx context.Context, clientID string) bool {
	appEntity, err := application.GetByClientIDWithDB(svc.db, ctx, requestIssuer(ctx), clientID)
	if err != nil {
		return false
	}
	return application.AllowsPersonCreateTenant(appEntity)
}

// resolveAllowPersonCreateTenant reports whether the app backing the oauth client
// allows a zero-tenant person to self-create a tenant. Person with >=1 tenant => false.
func (svc *oidcAuthSvc) resolveAllowPersonCreateTenant(ctx context.Context, clientID string, tenantCount int) bool {
	if clientID == "" || tenantCount > 0 {
		return false
	}
	return svc.appAllowsPersonCreateTenant(ctx, clientID)
}

// requestIssuer 取本请求 issuer：优先入口 Host 解析写入 pkg/oidcctx 的请求 issuer
// （/oidc/login、/oidc/login-config 等自定义处理器不经 OP 的 IssuerInterceptor，只有
// oidcctx 能拿到 D 租户 Host 的 issuer）；未命中（单 issuer/单元测试）回落 OP 请求上下文。
// P0 多 issuer：client/应用解析按 (issuer, code)，不用全局 code。
func requestIssuer(ctx context.Context) string {
	if issuer, ok := oidcctx.IssuerFromContext(ctx); ok && issuer != "" {
		return issuer
	}
	return op.IssuerFromContext(ctx)
}

// resolveLoginPolicy 计算本次登录请求的生效登录方式：应用级（按 issuer + client_id 解析）
// 与 D 租户级（按请求 issuer 命中 dedicated 租户）取交集。登录门禁与 login-config 共用此入口。
func (svc *oidcAuthSvc) resolveLoginPolicy(ctx context.Context, clientID string) (*loginmethod.Policy, error) {
	return loginmethod.ResolveWithApplicationResolver(ctx, svc.db, requestIssuer(ctx), clientID, svc.resolveLoginApplication)
}

// resolveLoginApplication 解析登录方式应用级策略所属的应用：
//  1. 预注册客户端：按 (issuer, code) 查 application_client → application（既有口径）；
//  2. CIMD URL 客户端（client_id 为 HTTPS URL）：经协议存储的 ResolveClientAppID 解析
//     iam_oauth_cimd_policy → 绑定 application_client → app_id，再读应用。
//     否则 CIMD 客户端会因没有 application_client.code 行而漏掉应用级登录方式限制。
//
// 未解析到应用返回 (nil, nil)（该层不施加限制）；绑定失效/查询失败返回 error 由上层 fail-closed。
func (svc *oidcAuthSvc) resolveLoginApplication(ctx context.Context, issuer, clientID string) (*model.ApplicationEntity, error) {
	appEntity, err := application.GetByClientIDWithDB(svc.db, ctx, issuer, clientID)
	if err != nil || appEntity != nil {
		return appEntity, err
	}
	if clientID == "" || !oauthclient.IsCIMDClientID(clientID) || svc.provider == nil || svc.provider.Storage == nil {
		return nil, nil
	}
	lookupCtx := ctx
	if issuer != "" {
		// 自定义 /oidc/login* 处理器不经 OP IssuerInterceptor，ResolveClientAppID 依赖 op 请求上下文
		// 的 issuer 判定 CIMD 仅平台 issuer 可用；这里用本次请求 issuer 补齐。
		lookupCtx = op.ContextWithIssuer(ctx, issuer)
	}
	appID, err := svc.provider.Storage.ResolveClientAppID(lookupCtx, clientID)
	if err != nil {
		glog.Errorf(ctx, "[oidcAuthSvc.resolveLoginApplication] resolve CIMD client app fail, err:%v, clientID:%s", err, clientID)
		return nil, err
	}
	if appID == "" {
		return nil, nil
	}
	var opts []dao.DaoOption
	if svc.db != nil {
		opts = append(opts, dao.WithDBGetter(svc.db))
	}
	appEntity, err = dao.NewApplicationDao(opts...).GetByID(ctx, appID)
	if err != nil {
		glog.Errorf(ctx, "[oidcAuthSvc.resolveLoginApplication] dao application GetByID fail, err:%v, appID:%s", err, appID)
		return nil, err
	}
	if appEntity == nil || appEntity.ID == "" {
		return nil, nil
	}
	return appEntity, nil
}
