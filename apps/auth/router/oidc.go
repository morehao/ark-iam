package router

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	authconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroidc"
	"github.com/morehao/ark-iam/apps/auth/core/oauthissuer"
	"github.com/morehao/ark-iam/apps/auth/middleware"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/biz/gmiddleware/ginmiddleware"
	"github.com/morehao/golib/glog"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

// oidcCORS 返回 /oidc/* 协议端点的 CORS 中间件。
//
// /oidc/* 会读写 SSO 会话 cookie（iam_sso_session），跨站拓扑（cookieSameSite=none）
// 下浏览器必须跨源携带该 cookie。golib v1.36.2 起 CORS 默认不再下发
// Access-Control-Allow-Credentials（修掉了旧默认 Allow-Origin:* + Credentials:true 的
// 非法组合），因此这里显式开启凭证：配置了白名单则回显白名单内 Origin，否则动态回显
// 请求 Origin（allowCredentials 分支下不会再用通配 *）。
func oidcCORS() gin.HandlerFunc {
	opts := []ginmiddleware.CorsOption{ginmiddleware.WithAllowCredentials(true)}
	if authconfig.Conf != nil && len(authconfig.Conf.OIDC.CORSAllowOrigins) > 0 {
		opts = append(opts, ginmiddleware.WithAddAllowOrigins(authconfig.Conf.OIDC.CORSAllowOrigins...))
	}
	return ginmiddleware.CORS(opts...)
}

// InitOIDC 注册全部 /oidc 协议路由。provider 的装配（签名密钥、logout worker 等）
// 由 ctroidc.NewOIDCCtr 自装配（router.RegisterRouter 内调用），这里只做路由注册。
// /oidc 为标准协议专用前缀（R3），不走业务路由规范，直接挂在 engine 上。
func InitOIDC(engine *gin.RouterGroup, ctr *ctroidc.OIDCCtr) {
	InitOIDCWithOptions(engine, ctr, IssuerOptions{})
}

// InitOIDCWithOptions 同 InitOIDC，并接受单 issuer 门面的可选接入项（T13 资源 profile 路由）。
// 平台 issuer 的既有 OIDC Discovery 与新增 RFC 8414 元数据同源于 oauthissuer.Snapshot；
// 自定义域 Host 的发现/协议行为仍走既有 provider handler；IssuerOptions 零值 = 当前行为不变。
func InitOIDCWithOptions(engine *gin.RouterGroup, ctr *ctroidc.OIDCCtr, opts IssuerOptions) {
	provider := ctr.Provider()
	// OIDC 协议端点（discovery/authorize/token/userinfo 等）为透传路由，统一复用该处理器
	oidcHandler := ctr.ProviderHandler()
	// 服务账号 client_credentials 的独立处理器：token 端点入口分发器按 grant_type 全量接管，
	// 其它 grant 原样交回 zitadel provider（设计 §关键逻辑「token 端点的执行边界」）。
	// 共享 resource 准入（oauthas.AdmitForServiceAccount）在此装配点注入：oauthas import
	// middleware（RequestContext），middleware 不能 import oauthas（import cycle）。
	serviceAccountTokenHandler := middleware.NewServiceAccountTokenHandler(provider)
	serviceAccountTokenHandler.SetServiceAccountAdmission(serviceAccountAdmission)

	// 平台 issuer 统一元数据快照：服务 /oidc/.well-known/openid-configuration（平台 Host）
	// 与新增 RFC 8414 路由。自定义域 request issuer 不匹配时继续走既有 provider discovery。
	// D 专用实例（dedicatedD=true 或 pinnedTenant 非空）不得构建/使用平台快照（T11 R10）：
	// 它回退既有 provider discovery（不声明 CIMD）、不注册 RFC8414、不调用资源 profile 路由。
	platformEligible := platformFacadeEligible(opts.DedicatedD, opts.PinnedTenant)
	var snapshot *oauthissuer.Snapshot
	if platformEligible {
		var snapErr error
		snapshot, snapErr = newPlatformMetadataSnapshot(provider)
		if snapErr != nil {
			glog.Errorf(context.Background(), "[router.InitOIDC] build platform metadata snapshot fail, err:%v", snapErr)
		}
	}
	platformIssuer := ""
	if platformEligible {
		if snapshot != nil {
			platformIssuer = snapshot.Issuer()
		} else if provider != nil {
			platformIssuer = strings.TrimRight(provider.Issuer(), "/")
		}
	}

	// T13 资源 profile 接入点：只在平台 issuer 请求上、进旧 OIDC handler 之前调用；
	// 未接线（nil）或返回 false 时原样回落既有 OIDC handler。
	tokenHandler := dispatchProfileOrOIDC(provider, platformIssuer, opts.ProfileRoutes.Token, oidcHandler)
	revokeHandler := dispatchProfileOrOIDC(provider, platformIssuer, opts.ProfileRoutes.Revoke, oidcHandler)
	introspectHandler := dispatchProfileOrOIDC(provider, platformIssuer, opts.ProfileRoutes.Introspect, oidcHandler)

	oidcGroup := engine.Group("/oidc")
	oidcGroup.Use(oidcCORS())
	// 跨源自定义登录页的 CORS 预检：/oidc 的登录端点是 POST-only，Gin 对 OPTIONS 没有匹配路由 →
	// 落到 NoRoute、**group 级的 oidcCORS() 不执行** → preflight 没有 ACAO 会被浏览器拦。
	// 给这 6 个登录相关 POST 端点各补一条 OPTIONS 路由，让 CORS 中间件处理 preflight（204 abort）。
	// （/oidc/authorize 是 GET、/oidc/oauth/token 等是 Any，本来就走同一中间件。）
	for _, p := range []string{
		"/login", "/login/selectTenant", "/login/changePassword",
		"/registerPerson", "/createTenant", "/login-config",
	} {
		oidcGroup.OPTIONS(p, func(ctx *gin.Context) { ctx.Status(http.StatusNoContent) })
	}
	// 登录端点按 IP 频率限流（防暴力破解/CC，golib ratelimit；Redis 不可用时 fail-open）
	oidcGroup.POST("/login", middleware.LoginRateLimit(), ctr.Login)
	oidcGroup.POST("/login/selectTenant", ctr.SelectTenant)
	// 首次登录强制改密（临时密码）：授权票据已绑定 subject，改密后需重新登录
	oidcGroup.POST("/login/changePassword", ctr.ChangePassword)
	oidcGroup.POST("/registerPerson", ctr.RegisterPerson)
	oidcGroup.POST("/createTenant", ctr.CreateTenant)
	// login-config 为登录页前置策略查询（如是否允许自助注册/建租户），仅读协议态与应用策略
	oidcGroup.POST("/login-config", ctr.LoginConfig)
	oidcGroup.GET("/sso-login", ctr.SSOLogin)
	oidcGroup.GET("/logged-out", ctr.LoggedOut)
	// 平台 Host：统一快照（与 RFC 8414 逐字节一致）；自定义域 Host：既有 provider discovery。
	oidcGroup.GET(oidc.DiscoveryEndpoint, platformDiscoveryHandler(provider, snapshot, oidcHandler))
	// L1：prompt=none 静默登录失败跳回 redirect_uri 前，校验其确为该 client 注册的回调地址
	// authorize 为 GET-only（OIDC Core §3.1.2.1）
	// T13 资源 profile 路由排在 OIDCSilentAuth 之前（先路由、再验证；命中的请求由 profile 自行处理
	// prompt=none 等语义），未命中则原样进入既有静默校验与 provider handler。
	oidcGroup.GET("/authorize", middleware.TenantHint(),
		profileRouteMiddleware(provider, platformIssuer, opts.ProfileRoutes.Authorize),
		middleware.OIDCSilentAuth(provider, sso.SessionCookieName), oidcHandler)
	oidcGroup.Any("/authorize/callback", oidcHandler)
	// L3：token 端点读取 RFC 8707 resource 参数，供 storage 决定 access token 的 aud。
	// 服务账号 P0：grant_type=client_credentials 全部交给 ServiceAccountTokenHandler（无论是否带
	// resource，固定不进入资源 profile）；其它 grant 先尝试资源 profile 接入点，再交回 provider
	// （不得只凭未验证的 client_id 把部分请求放回标准 handler）。
	oidcGroup.Any("/oauth/token", middleware.ResourceHint(), func(ctx *gin.Context) {
		if ctx.Request.FormValue("grant_type") == string(oidc.GrantTypeClientCredentials) {
			serviceAccountTokenHandler.Handle(ctx)
			return
		}
		tokenHandler(ctx)
	})
	oidcGroup.Any("/oauth/introspect", introspectHandler)
	oidcGroup.Any("/userinfo", oidcHandler)
	oidcGroup.Any("/revoke", revokeHandler)
	oidcGroup.Any("/end_session", ctr.EndSession)
	oidcGroup.Any("/keys", oidcHandler)
	oidcGroup.Any("/healthz", oidcHandler)
	oidcGroup.Any("/ready", oidcHandler)

	// RFC 8414 元数据：只在平台 issuer 上提供（自定义域 request issuer 返回 404）。
	// 路径按 RFC 8414 §3 = /.well-known/oauth-authorization-server + issuer.path；与 OIDC Discovery
	// 共用同一份快照字节。自定义域 Host 请求进入同一路由时因 issuer 不匹配而 404。
	if snapshot != nil {
		rfc8414Path, err := oauthissuer.AuthorizationServerMetadataPath(snapshot.Issuer())
		if err != nil {
			glog.Errorf(context.Background(), "[router.InitOIDC] derive RFC 8414 metadata path fail, issuer:%s, err:%v", snapshot.Issuer(), err)
		} else {
			registerAbsoluteGET(engine, rfc8414Path, platformRFC8414Handler(provider, snapshot))
		}
	}
}
