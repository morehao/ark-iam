package oidcop

import (
	"context"
	"net/url"

	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/pkg/oidcpage"
)

// PathLoggedOut 是 OP 的 DefaultLogoutRedirectURI（默认登出回跳路径）：登出完成后回跳到这里，
// 由 ctroidc.LoggedOut 统一 302 到登录页。
//
// 共享协议常量：svcoidc 装配 op.Config 的 DefaultLogoutRedirectURI 与 oidcop 判定
// 「OP 返回的 RedirectURI 是否属默认登出路径」必须用同一份（禁止两处各写一个字面量）。
const PathLoggedOut = "/oidc/logged-out"

// loggedOutPagePolicy 把部署级信任参数（oidc.corsAllowOrigins / dev allowHTTP 口径）注入
// 共用解析（与 svcoidc.pageURLPolicy 同口径）。oidcop 不能反向 import svcoidc，故在本包
// 照同一份 config 口径构造。
func loggedOutPagePolicy() oidcpage.Policy {
	policy := oidcpage.Policy{}
	if config.Conf == nil {
		return policy
	}
	policy.CORSAllowOrigins = config.Conf.OIDC.CORSAllowOrigins
	policy.AllowHTTP = config.Conf.Server.Env == "dev" || config.Conf.Server.Env == ""
	return policy
}

// loggedOutPageTrustedIssuer 取本次请求的可信 issuer（多 issuer 每 Host 各自）：
//   - oidcctx（hostresolve 写入 request ctx）优先；
//   - 单 issuer 部署回落 OP 写进请求 ctx 的 issuer（op.IssuerFromRequest = oidcctx 或静态
//     issuer，见 svcoidc.customIssuerFromRequest）；再兜底 config 的 oidc.issuer。
//
// 都为空 → ""（fail-closed，调用方不得继续解析）。
func loggedOutPageTrustedIssuer(ctx context.Context) string {
	staticIssuer := op.IssuerFromContext(ctx)
	if staticIssuer == "" && config.Conf != nil {
		staticIssuer = config.Conf.OIDC.Issuer
	}
	return oidcpage.TrustedIssuer(ctx, staticIssuer)
}

// isDefaultLoggedOutRedirectURI 判断 OP 返回的 RedirectURI 是否属于默认登出路径
// （PathLoggedOut，允许带 OP 合并进来的 state query）。
//
// 不能直接比较字符串：zitadel 的 ValidateEndSessionRequest 会把请求里的 state 合并进
// RedirectURI（变成 /oidc/logged-out?state=abc）。这里按 URL 结构比较：只接受相对路径
// 恰好等于 PathLoggedOut（无 scheme / host / fragment），query 只允许 state。
func isDefaultLoggedOutRedirectURI(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "" || u.Host != "" || u.Fragment != "" {
		return false
	}
	if u.Path != PathLoggedOut {
		return false
	}
	for k := range u.Query() {
		if k != "state" {
			return false
		}
	}
	return true
}

// finalLogoutRedirectURI 在 TerminateSessionFromRequest 完成全部撤销 / 通知逻辑之后，
// 决定最终 302 目标：默认登出路径 ∧ 可信 client ∧ logged_out_page_url 有效 → 自定义落地页
// （不透传 state）；其它一切情况 → 原 RedirectURI（OP 校验过的显式回调或默认 /oidc/logged-out）。
//
// 信任规则（verdict §1.1 / §1.2 / §1.3）：
//   - 「是否显式提供了 post_logout_redirect_uri」由请求元数据 ExplicitPostLogoutRedirectKey 判定
//     （不能比对 RedirectURI：state 会被合并）；显式 → 永远优先，直接用 OP 的 RedirectURI
//     （保留协议 state），不走自定义落地页；
//   - 只认 OP 验签过的 id_token_hint 的 azp（== Session.ClientID 且非空）——裸 client_id 不行；
//   - 只替换默认登出路径：OP 返回的 RedirectURI 必须属 PathLoggedOut（可带 state query）；
//   - issuer 用请求可信 issuer，并核对 token 的 iss；
//   - logged_out_page_url 走 oidcpage.Resolve 的全套运行期校验（停用 / builtin / URL 结构 /
//     与现存 redirect_uris 同源 / 跨源须命中 corsAllowOrigins）；任一失败 → 原 RedirectURI。
//   - 自定义默认落地不透传 state（只返回已验证的页面 URL 原文）。
func finalLogoutRedirectURI(ctx context.Context, endSessionRequest *op.EndSessionRequest) string {
	if endSessionRequest == nil {
		return ""
	}
	fallback := endSessionRequest.RedirectURI

	// 显式 post_logout_redirect_uri：OP 已校验过白名单 → 协议回调永远优先，保留其 state。
	if explicit, _ := ctx.Value(ExplicitPostLogoutRedirectKey).(bool); explicit {
		return fallback
	}
	// 只有「默认登出路径」才允许被自定义落地页替换。
	if !isDefaultLoggedOutRedirectURI(fallback) {
		return fallback
	}
	// 可信 client 只来自 OP 验签过的 id_token_hint 的 azp（禁止裸 client_id）。
	if endSessionRequest.IDTokenHintClaims == nil {
		return fallback
	}
	azp := endSessionRequest.IDTokenHintClaims.GetAuthorizedParty()
	if azp == "" || azp != endSessionRequest.ClientID {
		return fallback
	}
	issuer := loggedOutPageTrustedIssuer(ctx)
	if issuer == "" {
		return fallback
	}
	if endSessionRequest.IDTokenHintClaims.Issuer != issuer {
		return fallback
	}
	pageURL := oidcpage.Resolve(ctx, nil, issuer, azp, oidcpage.PageKindLoggedOutPage, loggedOutPagePolicy())
	if pageURL == "" {
		return fallback
	}
	return pageURL
}
