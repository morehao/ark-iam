package ctroidc

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/dbaccess/gormdao"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/dto/dtooidc"
	"github.com/morehao/ark-iam/apps/auth/middleware"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/oidckit"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/biz/gcontext/gincontext"
)

// loginPageURL 返回当前请求应跳转的登录页地址（多 issuer）：
//   - **中央（静态）issuer**：登录门户是独立部署的 login-web，地址取 oidc.frontendLoginURL
//     （本地 dev 的 issuer 是 http://localhost:8100/oidc，而 login-web 在 :4000 —— 不能按 issuer 派生）；
//   - **D 租户（t 请求 Host 解析出的动态 issuer）**：登录门户随该域托管 → 派生 `{issuerOrigin}/login`；
//     login-web 的凭证提交到「自身所在域」的 /oidc/login，其 base 来自自身域 /config.json（issuer=自身域），
//     因此登录页必须与请求 issuer 同域，否则登录在中央域完成、回调 issuer 变中央，按 (issuer, code)
//     反查 D 的 client 会 client not found。见 configuration-reference §8.5；
//   - 未命中（无 issuer 上下文 / 单 issuer / 未启用 Host 绑定）→ 回落 oidc.frontendLoginURL。
func loginPageURL(ctx *gin.Context) string {
	if v, ok := oidcctx.IssuerFromContext(ctx.Request.Context()); ok && v != "" {
		if config.Conf != nil && sameIssuerString(v, config.Conf.OIDC.Issuer) && config.Conf.OIDC.FrontendLoginURL != "" {
			return config.Conf.OIDC.FrontendLoginURL
		}
		if u, err := url.Parse(v); err == nil && u.Scheme != "" && u.Host != "" {
			return u.Scheme + "://" + u.Host + "/login"
		}
	}
	return config.Conf.OIDC.FrontendLoginURL
}

// sameIssuerString 比较两个 issuer 是否同一（忽略尾斜杠差异）。
func sameIssuerString(a, b string) bool {
	return a != "" && b != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

// loginPageURLFor 返回「带 authRequestID 去登录页」的最终跳转地址：
//   - 该 client 配了自定义登录页且校验通过 → 用 ResolveLoginPageURL 的返回值（已带 authRequestID）；
//   - 否则回落统一登录页 loginPageURL(ctx) + ?authRequestID=。
//
// 只在两个「需重新认证」分支（无 Cookie / 静默续登失败）调用；
// authRequestID 为空的入口不走这里（无票据可解析 client，仍用 loginPageURL(ctx)）。
func (ctr *OIDCCtr) loginPageURLFor(ctx *gin.Context, authRequestID string) string {
	if u := ctr.oidcAuthSvc.ResolveLoginPageURL(ctx.Request.Context(), authRequestID); u != "" {
		return u
	}
	return loginPageURL(ctx) + "?authRequestID=" + url.QueryEscape(authRequestID)
}

type OIDCCtr struct {
	provider    *svcoidc.OIDCProvider
	oidcAuthSvc svcoidc.OIDCAuthSvc
	publicKey   *rsa.PublicKey
	// keySource 是本 OP 全部已发布公钥的进程内来源（含过渡期旧 key）：
	// auth 自身作为 RP 校验业务 token 时直接用它，零网络调用且自动跟随多 key 轮换。
	keySource contract.KeySource
}

// NewOIDCCtr 自装配 OIDC OP：provider（签名/加密密钥、协议态 storage）、
// back-channel logout 发送器、OIDC 鉴权服务与签名公钥缓存。
// 装配失败（如非 dev 环境密钥缺失）直接 panic，与旧 app 装配层行为一致。
func NewOIDCCtr(db gormdao.DBGetter) (*OIDCCtr, func()) {
	provider, err := svcoidc.SetupOIDCProviderWithDB(db)
	if err != nil {
		panic(fmt.Sprintf("[ctroidc.NewOIDCCtr] SetupOIDCProvider fail, err:%v", err))
	}
	stop, err := provider.StartLogoutWorker(context.Background())
	if err != nil {
		panic(fmt.Sprintf("[ctroidc.NewOIDCCtr] StartLogoutWorker fail, err:%v", err))
	}
	return newOIDCCtr(db, provider), stop
}

// NewOIDCCtrWithProvider 测试专用：注入轻量/空 provider，跳过真实装配（密钥、worker）。
func NewOIDCCtrWithProvider(db gormdao.DBGetter, provider *svcoidc.OIDCProvider) *OIDCCtr {
	return newOIDCCtr(db, provider)
}

func newOIDCCtr(db gormdao.DBGetter, provider *svcoidc.OIDCProvider) *OIDCCtr {
	ctr := &OIDCCtr{provider: provider, oidcAuthSvc: svcoidc.NewOIDCAuthSvc(db, provider)}
	if pub, err := provider.PublicKey(); err == nil {
		ctr.publicKey = pub
	}
	if provider != nil && provider.Storage != nil {
		if keys := provider.Storage.PublishedKeys(); len(keys) > 0 {
			ctr.keySource = oidckit.NewKeysFromSet(keys)
		}
	}
	return ctr
}

// KeySource 返回本 OP 已发布公钥的进程内来源（供鉴权中间件按 kid 取键）。
// 未装配成功（测试注入空 provider）时返回 nil，调用方应 fail-closed。
//
// 返回 contract.KeySource（纯数据接口）；具体验签器（contract.Verifier）由装配层
// （pkg/appassembly）用 sdk/rp 实现构造并注入，本包不 import sdk。
func (ctr *OIDCCtr) KeySource() contract.KeySource {
	if ctr == nil {
		return nil
	}
	return ctr.keySource
}

// PublicKey 返回 OP 签名公钥，供业务路由鉴权中间件校验本 OP 签发的 token。
// 未装配成功（测试注入空 provider）时返回 nil。
func (ctr *OIDCCtr) PublicKey() *rsa.PublicKey {
	if ctr == nil {
		return nil
	}
	return ctr.publicKey
}

// Provider 返回底层 OP provider，供路由层装配 OIDC 中间件使用。
func (ctr *OIDCCtr) Provider() *svcoidc.OIDCProvider {
	return ctr.provider
}

func (ctr *OIDCCtr) Login(ctx *gin.Context) {
	var req dtooidc.OIDCLoginReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.oidcAuthSvc.CompleteLogin(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}

	setSSOSessionCookie(ctx, res.SessionID)

	gincontext.Success(ctx, res)
}

func (ctr *OIDCCtr) SelectTenant(ctx *gin.Context) {
	var req dtooidc.OIDCSelectTenantReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.oidcAuthSvc.SelectTenant(ctx.Request.Context(), identity.OperatorFromGin(ctx), req.AuthRequestID, req.TenantID)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	setSSOSessionCookie(ctx, res.SessionID)
	gincontext.Success(ctx, res)
}

// ChangePassword 首次登录强制改密（临时密码）。
// @Tags OIDC
// @Summary 首次登录修改密码
// @Description 持临时密码（person.password_status = must_change）的自然人在登录被拦截后调用：校验当前密码与强度，
// @Description 设置新密码并清除强制改密标记，同时撤销该自然人既有会话；之后需重新登录。
// @accept application/json
// @Produce application/json
// @Param req body dtooidc.OIDCChangePasswordReq true "首次登录修改密码"
// @Success 200 {object} gincontext.DtoRender{data=string}
// @Router /oidc/login/changePassword [post]
func (ctr *OIDCCtr) ChangePassword(ctx *gin.Context) {
	var req dtooidc.OIDCChangePasswordReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.oidcAuthSvc.ChangePassword(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, "密码修改成功")
}

func (ctr *OIDCCtr) RegisterPerson(ctx *gin.Context) {
	var req dtooidc.RegisterPersonReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.oidcAuthSvc.RegisterPerson(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

func (ctr *OIDCCtr) CreateTenant(ctx *gin.Context) {
	var req dtooidc.CreateTenantReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.oidcAuthSvc.CreateTenant(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// LoginConfig 登录页前置策略查询：由 authRequestID 反查应用的生效登录方式与是否允许自助注册/建租户。
// @Tags OIDC
// @Summary 登录页前置策略查询
// @accept application/json
// @Produce application/json
// @Param req body dtooidc.OIDCLoginConfigReq true "登录页策略查询请求"
// @Success 200 {object} gincontext.DtoRender{data=dtooidc.OIDCLoginConfigResp}
// @Router /oidc/login-config [post]
func (ctr *OIDCCtr) LoginConfig(ctx *gin.Context) {
	var req dtooidc.OIDCLoginConfigReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.oidcAuthSvc.LoginConfig(ctx.Request.Context(), req.AuthRequestID)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// setSSOSessionCookie 写 SSO 会话 cookie，Secure/SameSite 由配置决定（L2）：
// 生产（HTTPS）应 cookieSecure=true；跨站场景 sameSite=none 且必须配合 Secure。
func setSSOSessionCookie(ctx *gin.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	ttl := 86400
	domain := ""
	secure := false
	sameSite := sso.DefaultSameSite
	if config.Conf != nil {
		ttl = config.Conf.OIDC.SessionTTL
		domain = config.Conf.OIDC.SSOCookieDomain()
		secure = config.Conf.OIDC.CookieSecure
		sameSite = config.Conf.OIDC.CookieSameSiteMode()
	}
	if ttl <= 0 {
		ttl = 86400
	}
	sso.SetSessionCookie(ctx, sso.SessionCookieName, sessionID, ttl, domain, secure, sameSite)
}

// noAppAccessErrorCode 是「无应用准入提示页」的固定展示契约（403 自定义页 302 时
// 追加的唯一参数 ?error=no_app_access）。常量，不从请求参数复制；接入方只能用于展示，
// 禁止据此作权限判断。见 verdict §2。
const noAppAccessErrorCode = "no_app_access"

// noAppAccessHTML 无应用准入提示页（静默登录被拒时渲染，HTTP 403）。
// 纯静态文案：不回显 client_id / authRequestID 等参数，避免反射型注入。
const noAppAccessHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>无访问权限</title>
<style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;
background:#f5f6f8;color:#1f2329;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif}
.card{max-width:440px;padding:40px 36px;background:#fff;border-radius:12px;box-shadow:0 4px 16px rgba(0,0,0,.06);text-align:center}
h1{margin:0 0 12px;font-size:20px}
p{margin:0;font-size:14px;line-height:1.7;color:#646a73}
</style>
</head>
<body>
<div class="card">
<h1>你暂无该应用的访问权限</h1>
<p>你所在的租户未向你授予此应用的准入权限，请联系所在租户的管理员分配后再试。</p>
</div>
</body>
</html>`

func (ctr *OIDCCtr) SSOLogin(ctx *gin.Context) {
	authRequestID := ctx.Query("authRequestID")
	if authRequestID == "" {
		ctx.Redirect(302, loginPageURL(ctx))
		return
	}

	sessionID, err := ctx.Cookie(sso.SessionCookieName)
	if err != nil {
		frontendURL := ctr.loginPageURLFor(ctx, authRequestID)
		ctx.Redirect(302, frontendURL)
		return
	}

	continueURL, err := ctr.oidcAuthSvc.CompleteLoginBySession(ctx.Request.Context(), identity.OperatorFromGin(ctx), authRequestID, sessionID)
	if err != nil {
		// 无应用准入（本次客户端应用下没有任何有准入的租户）：直接渲染提示页。
		// 不能走下面「清 cookie 回登录页」的分支——重新登录仍会得到同一结论，会形成登录死循环（AC-5）。
		if errors.Is(err, svcoidc.ErrSilentLoginNoAppAccess) {
			// 该 client 配了「无应用准入提示页」且运行期校验通过 → 302 到自定义页，
			// 固定追加展示契约 ?error=no_app_access（常量，不从请求参数复制；不传任何
			// authRequestID / client_id / state 等）；Referrer-Policy 防原始
			// /oidc/sso-login?authRequestID= 经 Referer 泄露。
			// 未配置 / 校验不过 → 原 HTTP 403 + noAppAccessHTML（逐字节不变）。
			if u := ctr.oidcAuthSvc.ResolveNoAppAccessPageURL(ctx.Request.Context(), authRequestID); u != "" {
				target, parseErr := url.Parse(u)
				if parseErr == nil {
					q := target.Query()
					q.Set("error", noAppAccessErrorCode)
					target.RawQuery = q.Encode()
					ctx.Header("Referrer-Policy", "no-referrer")
					ctx.Redirect(http.StatusFound, target.String())
					return
				}
			}
			ctx.Header("Content-Type", "text/html; charset=utf-8")
			ctx.String(http.StatusForbidden, noAppAccessHTML)
			return
		}
		domain := ""
		secure := false
		sameSite := sso.DefaultSameSite
		if config.Conf != nil {
			domain = config.Conf.OIDC.SSOCookieDomain()
			secure = config.Conf.OIDC.CookieSecure
			sameSite = config.Conf.OIDC.CookieSameSiteMode()
		}
		sso.ClearSessionCookie(ctx, sso.SessionCookieName, domain, secure, sameSite)
		frontendURL := ctr.loginPageURLFor(ctx, authRequestID)
		ctx.Redirect(302, frontendURL)
		return
	}

	ctx.Redirect(302, continueURL)
}

// ProviderHandler 返回 OIDC 协议端点（.well-known/openid-configuration、authorize、
// token、userinfo 等）的透传处理器，将请求原样转发给 zitadel op.Provider。
// 透传前先把 gin 上下文中暂存的 OIDC hint 搬运到 request context——
// 这是值跨过 gin → http.Handler 边界的唯一通道（见 middleware.CarryOIDCHints）。
// provider 未初始化（如单元测试中的空 provider）时返回 200 占位处理器保持兼容。
//
// 前缀剥离：provider（zitadel op）以自身路由根为基准（/keys、/authorize、
// /.well-known/openid-configuration 等），因此需要剥离请求路径中到 "/oidc" 为止的前缀。
// 内嵌场景下 IAM 可能挂在任意前缀下（如 /iam），此时真实路径是 /iam/oidc/keys，
// 不能再用硬编码的 "/oidc" 剥离（否则 provider 收到 /iam/oidc/keys → 404）。
// 这里按请求路径动态定位 "/oidc" 段并剥离其之前（含）的部分，兼容空前缀（/oidc）
// 与任意前缀（/iam/oidc、/x/y/oidc）。
func (ctr *OIDCCtr) ProviderHandler() gin.HandlerFunc {
	if ctr.provider != nil && ctr.provider.Provider != nil {
		provider := ctr.provider.Provider
		return func(ctx *gin.Context) {
			middleware.CarryOIDCHints(ctx)
			stripOIDCPrefix(provider).ServeHTTP(ctx.Writer, ctx.Request)
		}
	}
	return func(ctx *gin.Context) {
		ctx.Status(http.StatusOK)
	}
}

// stripOIDCPrefix 依据请求路径中 "/oidc" 段的位置返回剥离了挂载前缀的处理器。
//
// 例：/oidc/keys → /keys；/iam/oidc/authorize → /authorize；
// /iam/oidc/.well-known/openid-configuration → /.well-known/openid-configuration。
// 若路径中不含 "/oidc"（异常情况），回退为不剥离，交由 provider 自行处理。
func stripOIDCPrefix(provider http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := oidcStripPrefix(r.URL.Path)
		if prefix != "" {
			http.StripPrefix(prefix, provider).ServeHTTP(w, r)
			return
		}
		provider.ServeHTTP(w, r)
	})
}

// oidcStripPrefix 从请求路径中解析出到 "/oidc" 为止（含）的前缀。
//
// 返回空前缀表示未命中（调用方据此不剥离）。取最后一次出现的 "/oidc" 边界，
// 以兼容挂载前缀本身可能包含相似片段的情况。
func oidcStripPrefix(path string) string {
	idx := strings.LastIndex(path, "/oidc")
	if idx < 0 {
		return ""
	}
	end := idx + len("/oidc")
	// 仅当 "/oidc" 后紧跟 "/" 或已到结尾时才算作协议段边界，避免误伤 "/oidcxx"。
	if end != len(path) && path[end] != '/' {
		return ""
	}
	return path[:end]
}

// EndSession 处理 RP-Initiated Logout（/oidc/end_session）：
// 先清除 SSO 中心会话 cookie（L2），再交给 provider 完成协议侧登出。
// 无 id_token_hint 时，把 SSO cookie 会话 ID 放入 request context，
// 供 storage 回退按会话确定撤销目标（H15）。
//
// 另外记录「本次是否显式提供了 post_logout_redirect_uri」的请求元数据（query 或 POST form
// 任一，口径与 OP 的 ParseEndSessionRequest 一致）：OP 会把 state 合并进默认 RedirectURI
// （/oidc/logged-out?state=abc），不能靠比对 RedirectURI 区分「默认 vs 显式」。
// 该元数据只用于限制「自定义登出落地页」的替换，绝不当目标地址 / 身份来源。
func (ctr *OIDCCtr) EndSession(ctx *gin.Context) {
	if sessionID, err := ctx.Cookie(sso.SessionCookieName); err == nil && sessionID != "" {
		gincontext.WithRequestValue(ctx, oidcop.SSOSessionHintKey, sessionID)
	}
	if endSessionHasExplicitPostLogoutRedirectURI(ctx.Request) {
		gincontext.WithRequestValue(ctx, oidcop.ExplicitPostLogoutRedirectKey, true)
	}
	clearSSOCookie(ctx)
	ctr.ProviderHandler()(ctx)
}

// endSessionHasExplicitPostLogoutRedirectURI 判断 end_session 请求是否显式提供了
// post_logout_redirect_uri：query 或 POST form 任一给出非空值即 true。
//
// r.ParseForm 与 OP（zitadel op.ParseEndSessionRequest）的解析口径一致：把 query 与
// urlencoded body 合并进 r.Form（幂等，provider 之后再 ParseForm 不受影响）。值为空串
// 等于 OP 的「未提供」（会走默认登出路径），故只认非空值。
func endSessionHasExplicitPostLogoutRedirectURI(r *http.Request) bool {
	if r == nil {
		return false
	}
	if err := r.ParseForm(); err != nil {
		// 解析失败时 OP 的 ParseEndSessionRequest 也会报错返回，不会走到 storage。
		return false
	}
	return r.Form.Get("post_logout_redirect_uri") != ""
}

// LoggedOut 处理登出完成回跳（DefaultLogoutRedirectURI=/oidc/logged-out）：
// 清除 SSO cookie 后跳回前端登录页。
func (ctr *OIDCCtr) LoggedOut(ctx *gin.Context) {
	clearSSOCookie(ctx)
	ctx.Redirect(302, loginPageURL(ctx))
}

// clearSSOCookie 依据配置清除 SSO 会话 cookie（Secure/SameSite 与写入时一致，L2）。
func clearSSOCookie(ctx *gin.Context) {
	domain := ""
	secure := false
	sameSite := sso.DefaultSameSite
	if config.Conf != nil {
		domain = config.Conf.OIDC.SSOCookieDomain()
		secure = config.Conf.OIDC.CookieSecure
		sameSite = config.Conf.OIDC.CookieSameSiteMode()
	}
	sso.ClearSessionCookie(ctx, sso.SessionCookieName, domain, secure, sameSite)
}
