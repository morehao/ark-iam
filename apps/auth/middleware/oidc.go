package middleware

import (
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	pkgmiddleware "github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/biz/gcontext/gincontext"
)

// gin 上下文暂存键：OIDC hint 先经 c.Set 暂存在 gin 上下文（handler 链内可见），
// 再由 CarryOIDCHints 在进入 op.Provider（http.Handler）前统一搬运到 request context。
const (
	ginKeyTenantHint   = "iamTenantHint"
	ginKeyResourceHint = "iamResourceHint"
)

// TenantHint 读取 authorize 请求的 tenant query 参数并暂存到 gin 上下文，
// 供 op.Storage.CreateAuthRequest 经 req.Context() 读取（见 CarryOIDCHints）。
func TenantHint() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if t := ctx.Query("tenant"); t != "" {
			ctx.Set(ginKeyTenantHint, t)
		}
		ctx.Next()
	}
}

// ResourceHint 读取 token 端点的 RFC 8707 resource 参数并暂存到 gin 上下文，
// 供 op.Storage 决定 access token 的 aud（见 CarryOIDCHints）。
//
// 服务账号 P0 起按原始 PostForm["resource"] 值切片校验（不再用 PostForm("resource")
// 折叠多值）：恰好一个非空值才写入 ctx；去首尾空白后 ≤255 字符。不合法时不写 ctx，
// 由 token 端点分发器/ServiceAccountTokenHandler 自己按原始值重新判定
// （handler 不信任本中间件的结果）。
func ResourceHint() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		req := ctx.Request
		if req != nil {
			if req.PostForm == nil {
				_ = req.ParseForm()
			}
			if values, ok := req.PostForm["resource"]; ok && len(values) == 1 {
				v := strings.TrimSpace(values[0])
				if v != "" && utf8.RuneCountInString(v) <= 255 {
					ctx.Set(ginKeyResourceHint, v)
				}
			}
		}
		ctx.Next()
	}
}

// CarryOIDCHints 把 gin 上下文中暂存的 OIDC hint 搬运到 request context。
// http.Handler（zitadel op.Provider）只能看到 *http.Request 的 context，
// gin.Context 不会跨过该边界，因此必须在透传前完成这次搬运；
// 这是全仓库唯一修改 c.Request 的地方，其余中间件一律只读。
func CarryOIDCHints(ctx *gin.Context) {
	if t := ctx.GetString(ginKeyTenantHint); t != "" {
		gincontext.WithRequestValue(ctx, oidcop.TenantHintKey, t)
	}
	if r := ctx.GetString(ginKeyResourceHint); r != "" {
		gincontext.WithRequestValue(ctx, oidcop.ResourceHintKey, r)
	}
}

// OIDCSilentAuth 组装 /authorize 的静默登录中间件（L1）：
// prompt=none 静默登录失败跳回 redirect_uri 前，校验其确为该 client 注册的回调地址，
// 杜绝利用未注册 redirect_uri 构造开放重定向。
//
// RFC 9207：该错误 302 由中间件短路、不经过 provider，必须按请求 issuer 补 iss
// （oidcctx 的 Host issuer 优先，未命中回落静态平台 issuer），与 provider 的授权响应一致。
func OIDCSilentAuth(provider *svcoidc.OIDCProvider, ssoSessionCookieName string) gin.HandlerFunc {
	ssoStore := sso.NewSSOSessionStore()
	staticIssuer := ""
	if provider != nil {
		staticIssuer = provider.Issuer()
	}
	return pkgmiddleware.SilentSSORequired(ssoSessionCookieName,
		pkgmiddleware.WithSessionValidator(func(ctx *gin.Context, sessionID string) error {
			_, err := ssoStore.ValidateSession(ctx, sessionID)
			return err
		}),
		pkgmiddleware.WithRedirectURIVerifier(provider.RedirectURIVerifier()),
		pkgmiddleware.WithAuthorizationResponseIssuer(func(ctx *gin.Context) string {
			return silentAuthResponseIssuer(ctx, staticIssuer)
		}),
	)
}

// silentAuthResponseIssuer 解析 prompt=none 错误授权响应的 RFC 9207 iss：
// 请求上下文中的 Host issuer（hostresolve 写入 pkg/oidcctx）优先；未命中回落静态平台 issuer。
func silentAuthResponseIssuer(ctx *gin.Context, staticIssuer string) string {
	if v, ok := oidcctx.IssuerFromContext(ctx.Request.Context()); ok && v != "" {
		return v
	}
	return staticIssuer
}
