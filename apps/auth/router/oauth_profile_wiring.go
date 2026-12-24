package router

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	authconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroidc"
	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
	authmiddleware "github.com/morehao/ark-iam/apps/auth/middleware"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

// buildResourceProfileWiring 在装配根构造 T13 资源 profile 适配器与路由接入点：
//
//   - 仅「非 D 专用实例」（dedicatedD=false 且 pinnedTenant 为空）才构造 adapter；D 专用实例
//     返回 (nil, ProfileRoutes{})，不构建平台快照/不挂 consent/不调用资源 profile 路由（T11 R10）。
//   - 平台实例即使 resourceProfileEnabled=false 也构造 disabled adapter：带 resource 的
//     authorize 请求交给 adapter 返回 404 拒绝（不回落旧 OIDC 登录页），旧 OIDC 请求走原路径。
//   - adapter 复用既有 OIDC 的 issuer 与 active 签名 key/kid（同一 /oidc/keys），启用时缺
//     Redis / 签名密钥等配置错误直接 panic（与 ctroidc.NewOIDCCtr 装配失败语义一致，fail-closed）。
//   - CIMD 使用 T7 共享 oauthclient 默认装配（公网 HTTPS + 信任域 + SSRF 防护 + DB 缓存）。
func buildResourceProfileWiring(ctr *ctroidc.OIDCCtr, db gormdao.DBGetter, opts Options) (*oauthas.Adapter, ProfileRoutes) {
	if ctr == nil || ctr.Provider() == nil || ctr.Provider().Provider == nil {
		return nil, ProfileRoutes{}
	}
	if !platformFacadeEligible(opts.DedicatedD, opts.PinnedTenant) {
		return nil, ProfileRoutes{}
	}
	conf := authconfig.Conf
	if conf == nil {
		return nil, ProfileRoutes{}
	}

	adapterCfg := oauthas.Config{
		Enabled:               conf.OIDC.ResourceProfileEnabled,
		Issuer:                ctr.Provider().Issuer(),
		ConsentAllowedOrigins: consentAllowedOrigins(conf.OIDC.ResourceConsentAllowedOrigins, conf.OIDC.FrontendLoginURL),
	}
	// T15：浏览器同意页在 login-web 的 /login/consent（JSON API 仍为 /oauth/resource/consent）。
	// authorize 的 302 必须指向页面而非 JSON API：ConsentURL = FrontendLoginURL（默认
	// http://localhost:4000/login）去尾斜杠 + /consent；FrontendLoginURL 为空时留空，
	// 沿用 T7 默认派生的 API URL（仅非浏览器/测试）。
	if loginURL := strings.TrimRight(strings.TrimSpace(conf.OIDC.FrontendLoginURL), "/"); loginURL != "" {
		adapterCfg.ConsentURL = loginURL + "/consent"
	}
	if adapterCfg.Enabled {
		// 复用既有 OIDC active 签名 key 与 kid：资源 access token 与旧 OIDC 共享同一 issuer
		// 与 JWKS（/oidc/keys），不另发第二套发布路径。
		key, keyID, err := ctr.Provider().SigningKey(context.Background())
		if err != nil {
			panic(fmt.Sprintf("[router] resource profile: load OIDC active signing key fail: %v", err))
		}
		adapterCfg.SigningKey = key
		adapterCfg.SigningKeyID = keyID
	}
	if db != nil {
		if handle := db(context.Background()); handle != nil {
			adapterCfg.DB = handle
		}
	}
	if dbclient.RedisCli != nil {
		adapterCfg.Redis = dbclient.RedisCli
	}
	adapter, err := oauthas.NewAdapter(adapterCfg)
	if err != nil {
		panic(fmt.Sprintf("[router] resource profile adapter init fail: %v", err))
	}
	return adapter, newResourceProfileRoutes(adapter)
}

// consentAllowedOrigins 返回同意入口的跨源 Origin 白名单：config 的
// ResourceConsentAllowedOrigins ∪ FrontendLoginURL 的 origin（去重，统一为 scheme://host 小写）。
//
// T15：dev 代理（login-web 4000 → backend）常配置 changeOrigin: true，浏览器带的是 login-web 的
// Origin（http://localhost:4000），与后端请求 Host 不同源。同意页由 FrontendLoginURL 托管，
// 因此把它的 origin 自动并入白名单，dev/生产同源页面均可 POST；仍不放开任意 Origin。
func consentAllowedOrigins(configured []string, frontendLoginURL string) []string {
	out := make([]string, 0, len(configured)+1)
	seen := make(map[string]struct{}, len(configured)+1)
	add := func(raw string) {
		origin := strings.TrimRight(strings.TrimSpace(raw), "/")
		if origin == "" {
			return
		}
		u, err := url.Parse(origin)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return
		}
		origin = strings.ToLower(u.Scheme + "://" + u.Host)
		if _, dup := seen[origin]; dup {
			return
		}
		seen[origin] = struct{}{}
		out = append(out, origin)
	}
	for _, raw := range configured {
		add(raw)
	}
	add(frontendLoginURL)
	return out
}

// newResourceProfileRoutes 把 oauthas.Adapter 的 handler 包装为单 issuer 门面的 ProfileRoutes：
// 先按请求判别 profile（resource 参数 / 凭证 lookup），命中才调用 adapter handler 并返回 true
// （已处理，含拒绝）；未命中返回 false 走旧 OIDC。命中后绝不 fallback 到旧 OIDC。
func newResourceProfileRoutes(adapter *oauthas.Adapter) ProfileRoutes {
	if adapter == nil {
		return ProfileRoutes{}
	}
	r := &resourceProfileRoutes{adapter: adapter}
	return ProfileRoutes{
		Authorize:  r.authorize,
		Token:      r.token,
		Revoke:     r.tokenRoute(adapter.Revoke),
		Introspect: r.tokenRoute(adapter.Introspect),
	}
}

type resourceProfileRoutes struct {
	adapter *oauthas.Adapter
}

// authorize：平台请求只要带 resource 查询参数（任何合法性——空/重复/多值/与 openid 同用），
// 就整体交给资源 profile 处理（adapter 负责直接 302 error+state+iss，或拒绝参数）；不带
// resource 的请求返回 false，继续既有 OIDC authorize（不触碰旧流）。
func (r *resourceProfileRoutes) authorize(ctx *gin.Context) bool {
	if _, hasResource := ctx.Request.URL.Query()["resource"]; !hasResource {
		return false
	}
	r.adapter.Authorize(ctx)
	return true
}

// token：client_credentials 由 oidc.go 在进入本函数之前固定交给旧服务账号处理器；这里只处理
// authorization_code / refresh_token。按凭证（code / refresh_token）先做 LookupCredentialProfile：
// 命中 resource_delegated → adapter.Token 并返回 true（失败也不 fallback）；
// 未命中（旧 OIDC 凭证或未知凭证）→ 返回 false 走旧 OIDC handler。
func (r *resourceProfileRoutes) token(ctx *gin.Context) bool {
	var credential string
	switch ctx.Request.FormValue("grant_type") {
	case string(oidc.GrantTypeCode):
		credential = ctx.Request.FormValue("code")
	case string(oidc.GrantTypeRefreshToken):
		credential = ctx.Request.FormValue("refresh_token")
	default:
		return false
	}
	if !r.isResourceCredential(ctx, credential) {
		return false
	}
	r.adapter.Token(ctx)
	return true
}

// tokenRoute 按 token（revoke / introspect 表单 token 参数）定位 profile：命中 resource_delegated
// 则交由 adapter（含已撤销/已删除 access token 的未验签 token_profile 路由），否则走旧 OIDC。
func (r *resourceProfileRoutes) tokenRoute(handler func(*gin.Context)) ProfileRouteHandler {
	return func(ctx *gin.Context) bool {
		token := ctx.Request.FormValue("token")
		if !r.isResourceCredential(ctx, token) {
			return false
		}
		handler(ctx)
		return true
	}
}

// isResourceCredential 在验证凭证之前按 DB 协议态（含已消费/已撤销行）定位 profile；
// 仅 resource_delegated 命中。adapter 必须已启用（disabled 时 LookupCredentialProfile
// 按 T7 契约一律 legacy，不路由资源 profile）。
func (r *resourceProfileRoutes) isResourceCredential(ctx *gin.Context, credential string) bool {
	if credential == "" {
		return false
	}
	profile, ok := r.adapter.LookupCredentialProfile(authmiddleware.RequestContext(ctx), credential)
	return ok && profile == contract.TokenProfileResourceDelegated
}
