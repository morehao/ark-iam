package appassembly

import (
	"context"

	"github.com/gin-gonic/gin"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/oidckit"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/biz/gmiddleware/ginmiddleware"
	"github.com/morehao/golib/glog"
)

// authMiddlewareForGroup 构造某个内置控制台应用（platform/tenant）版本组的鉴权中间件：
// OIDCAuth（验签 + iss/aud 收紧 + 可选 SSO 会话活性校验）+ RequireAppAccess（应用准入门禁）。
//
// 与现网三 app 的中间件装配逐段等价，配置来源为完整 pkgconfig.Config。
func (a *App) authMiddlewareForGroup(conf *pkgconfig.Config, audience string) []gin.HandlerFunc {
	issuer := ""
	if conf != nil {
		issuer = conf.OIDC.Issuer
	}
	// 解环接线：在本装配层 new 出 sdk/rp 的 Verifier 实现并注入 pkg 中间件
	// （pkg 只认 contract.Verifier 接口，不再 import sdk）。
	verifier := a.newVerifier(a.keySource, issuer, []string{audience})
	opts := []middleware.AuthOption{
		middleware.WithOIDCKeySource(a.keySource),
		middleware.WithVerifier(verifier),
		// 多 issuer 关键：按请求 issuer 动态构造验签器（用该 issuer 的公钥验证其签发的 token）。
		// 只注入静态 verifier 时，WithRequestIssuerAudience 解析出的 D issuer 拿不到 builder，
		// 会回退到"平台 issuer 静态验签器"校验 D token → bad issuer → D 域 /v1/* 全 401。
		middleware.WithVerifierBuilder(a.newVerifier),
	}
	if issuer != "" {
		opts = append(opts, middleware.WithOIDCIssuer(issuer))
	}
	opts = append(opts, middleware.WithOIDCAudiences(audience))
	// 多 issuer：按请求解析 issuer/audience（Host binding 决定）；未命中回退静态配置（W2/W4）。
	opts = append(opts, middleware.WithRequestIssuerAudience(func(c *gin.Context) (string, []string, bool) {
		if rr, ok := resolveFromContext(c); ok && rr != nil && rr.Issuer != "" {
			aud := audience
			// 只有 D 域（kind=tenant）binding 的 audience 是该域专属 client（tenant_console），必须采用。
			// 平台类 binding 的 audience 仍用本组固化的 audience：:4001/:4002 的 binding 各自 client
			// 与组 audience 一致，而 dev 代理 changeOrigin 会把 Host 改写成 issuer 域（:8100）→ 该
			// binding 的 audience 恒 platform_admin_web，租户组若照搬会把 tenant_admin_web 令牌判成
			// bad audience（租户控制台登录后 /v1/tenant/* 401 死循环）。
			if rr.Kind == model.ConsoleBindingKindTenant && rr.Audience != "" {
				aud = rr.Audience
			}
			return rr.Issuer, []string{aud}, true
		}
		return "", nil, false
	}))
	if conf != nil && conf.OIDC.EnableSSOSessionValidation {
		ssoStore := sso.NewSSOSessionStore()
		centralIssuer := ""
		if conf != nil {
			centralIssuer = conf.OIDC.Issuer
		}
		opts = append(opts, middleware.WithOIDCSSOValidation(func(ctx context.Context, personID, sessionID string, isMachineToken bool) bool {
			return validateSSOSession(ctx, ssoStore, personID, sessionID, isMachineToken, centralIssuer)
		}))
	}
	return []gin.HandlerFunc{
		middleware.OIDCAuth(opts...),
		middleware.RequireAppAccess(),
	}
}

// validateSSOSession 决定一次已验签请求是否仍有有效的 SSO 中心会话（按请求生效的撤销点）。
//
//   - 机器凭证：不依赖浏览器会话，直接放行；
//   - 未配置认证 Redis（dbclient.RedisCli == nil）：无法校验，放行（由 access token 短 TTL 兜底）；
//   - Redis 已配置但查询出错：fail-closed（返回 false）——否则已撤销的会话会继续用满令牌 TTL。
func validateSSOSession(ctx context.Context, store sso.SSOSessionStore, personID, sessionID string, isMachineToken bool, centralIssuer string) bool {
	if isMachineToken {
		return true
	}
	if dbclient.RedisCli == nil {
		return true
	}
	// D 租户（issuer 非中央）fail-closed：无 sid 不回退 person 级校验（DG-SESSION-1）。
	reqIss, _ := oidcctx.IssuerFromContext(ctx)
	requireSID := false
	if reqIss != "" && reqIss != centralIssuer {
		requireSID = true
	}
	active, err := sso.ValidateTokenSession(ctx, store, personID, sessionID, requireSID, reqIss)
	if err != nil {
		glog.Warnf(ctx, "[pkg/appassembly] sso session validate fail, fail-closed, personID:%s, err:%v", personID, err)
		return false
	}
	return active
}

// registerBackChannelLogout 挂载 back-channel logout 接收端（/oidc/bc-logout/{platform|tenant}）。
func (a *App) registerBackChannelLogout(rg *gin.RouterGroup, conf *pkgconfig.Config, path, clientID string) {
	if conf == nil || a.keySource == nil {
		return
	}
	g := rg.Group("/oidc")
	g.Use(ginmiddleware.CORS())
	oidckit.RegisterReceiverRoutes(g, path, a.keySource, conf.OIDC.Issuer, clientID, nil)
}
