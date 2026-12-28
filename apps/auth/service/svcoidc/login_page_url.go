package svcoidc

import (
	"context"
	"net/url"

	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/morehao/golib/glog"

	"github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/pkg/oidcpage"
)

// ResolveLoginPageURL 返回 authRequest 对应的自定义登录页跳转地址（已带 authRequestID）。
// 无自定义配置 / 任一校验不通过 → ""，调用方回落 loginPageURL(ctx)（统一登录页）。
//
// 校验链（设计稿 C2 / D2 / D8 / D11）：
//  1. authRequestID → AuthRequest（Redis 票据）——读不到/过期 → 回落；
//  2. authReq.Issuer 必须 == 请求 issuer（hostresolve 写 oidcctx，与 loginPageURL 同源）
//     —— AuthRequestByID 不校验 issuer，这一步是分流前新增的 issuer 绑定校验；
//  3. clientID → 共用解析 oidcpage.Resolve（issuer+code+status=enable 查 client、builtin /
//     空字段 / URL 结构 / 与现存 redirect_uris 同源 / 跨源 corsAllowOrigins 白名单 → 回落）；
//  4. 返回 url + ?authRequestID=…。
//
// 任何失败都只 log + 返回 ""：不把 /oidc/sso-login 打进 500，也不阻断登录（统一页仍可用）。
func (svc *oidcAuthSvc) ResolveLoginPageURL(ctx context.Context, authRequestID string) string {
	clientID, reqIssuer, ok := svc.authRequestClientID(ctx, authRequestID, "ResolveLoginPageURL")
	if !ok {
		return ""
	}
	raw := oidcpage.Resolve(ctx, svc.db, reqIssuer, clientID, oidcpage.PageKindLoginPage, svc.pageURLPolicy())
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		// oidcpage.Resolve 已校验过 url.Parse，这里仅是防御性兜底。
		return ""
	}
	q := u.Query()
	q.Set("authRequestID", authRequestID)
	u.RawQuery = q.Encode()
	return u.String()
}

// ResolveNoAppAccessPageURL 返回 authRequest 对应的「无应用准入 403 页」自定义地址。
// 无自定义配置 / 任一校验不通过 → ""，调用方保持原 HTTP 403 + noAppAccessHTML。
//
// 与 ResolveLoginPageURL 同款校验链（AuthRequest → issuer 绑定 → clientID → oidcpage.Resolve），
// 但返回的地址**不带任何参数**：接入方另行按固定展示契约拼接 ?error=no_app_access（见 ctroidc）。
func (svc *oidcAuthSvc) ResolveNoAppAccessPageURL(ctx context.Context, authRequestID string) string {
	clientID, reqIssuer, ok := svc.authRequestClientID(ctx, authRequestID, "ResolveNoAppAccessPageURL")
	if !ok {
		return ""
	}
	return oidcpage.Resolve(ctx, svc.db, reqIssuer, clientID, oidcpage.PageKindNoAppAccessPage, svc.pageURLPolicy())
}

// authRequestClientID 读 AuthRequest 并绑定「票据 issuer == 请求可信 issuer」，返回 clientID
// 与 reqIssuer。任何一步不通过 → ok=false（调用方回落对应默认页）。
//   - 请求 issuer：oidcctx（hostresolve 写）优先；单 issuer 部署回落 provider.issuer / configIssuer()；
//   - 票据 issuer 必须非空且严格等于请求 issuer（D8 issuer 绑定）；
//   - clientID 由 clientIDFromAuthRequest 从票据取（非 op.AuthRequest 类型 → 空 → 失败）。
func (svc *oidcAuthSvc) authRequestClientID(ctx context.Context, authRequestID, opName string) (clientID, reqIssuer string, ok bool) {
	if authRequestID == "" {
		return "", "", false
	}
	reqIssuer = oidcpage.TrustedIssuer(ctx, svc.staticIssuer())
	if reqIssuer == "" {
		return "", "", false
	}
	if svc.provider == nil || svc.provider.Storage == nil {
		return "", "", false
	}
	authReq, err := svc.provider.Storage.AuthRequestByID(ctx, authRequestID)
	if err != nil {
		glog.Warnf(ctx, "[oidcAuthSvc.%s] AuthRequestByID fail, authRequestID:%s, err:%v", opName, authRequestID, err)
		return "", "", false
	}
	ar, ok := authReq.(*oidcop.AuthRequest)
	if !ok || ar.Issuer == "" || ar.Issuer != reqIssuer {
		glog.Warnf(ctx, "[oidcAuthSvc.%s] auth request issuer mismatch, authRequestID:%s, want:%s, got:%q",
			opName, authRequestID, reqIssuer, arIssuer(authReq))
		return "", "", false
	}
	clientID = clientIDFromAuthRequest(authReq)
	if clientID == "" {
		return "", "", false
	}
	return clientID, reqIssuer, true
}

// authRequestIssuerBound 校验授权票据固化的 issuer 与本次请求的可信 issuer 一致。
//
// AuthRequestByID 按 id 全局读取、不校验 issuer；若允许把 A Host/issuer 的票据提交到
// B Host 的 /oidc/login 或 /oidc/login-config，策略会按 B issuer 求值（解析不到应用/租户 →
// 回落全部允许），从而绕过登录方式门禁。生产环境所有票据由 OP 在 authorize 时固化非空
// issuer（op.IssuerFromContext）；票据 issuer 为空仅见于历史/单 issuer 测试夹具，此时不施加
// 绑定（兼容既有行为），非空时必须严格等于可信请求 issuer（oidcctx 优先，单 issuer 回落静态
// issuer）。不匹配时调用方按无效票据返回 OIDCSessionNotFound。
func (svc *oidcAuthSvc) authRequestIssuerBound(ctx context.Context, authReq op.AuthRequest) bool {
	ar, ok := authReq.(*oidcop.AuthRequest)
	if !ok || ar.Issuer == "" {
		return true
	}
	reqIssuer := oidcpage.TrustedIssuer(ctx, svc.staticIssuer())
	return reqIssuer != "" && ar.Issuer == reqIssuer
}

// staticIssuer 是单 issuer 部署（无 oidcctx）时请求 issuer 的回落来源：
// provider 的静态 issuer 优先，其次配置的 oidc.issuer（config 可能为 nil）。
func (svc *oidcAuthSvc) staticIssuer() string {
	if svc.provider != nil && svc.provider.issuer != "" {
		return svc.provider.issuer
	}
	return configIssuer()
}

// pageURLPolicy 把部署级信任参数（oidc.corsAllowOrigins / dev allowHTTP 口径）注入共用解析。
func (svc *oidcAuthSvc) pageURLPolicy() oidcpage.Policy {
	policy := oidcpage.Policy{}
	if config.Conf == nil {
		return policy
	}
	policy.CORSAllowOrigins = config.Conf.OIDC.CORSAllowOrigins
	policy.AllowHTTP = config.Conf.Server.Env == "dev" || config.Conf.Server.Env == ""
	return policy
}

func arIssuer(authReq interface{}) string {
	if ar, ok := authReq.(*oidcop.AuthRequest); ok {
		return ar.Issuer
	}
	return ""
}

// configIssuer 返回配置的静态 issuer（单 issuer 部署的回落来源；config 可能为 nil）。
func configIssuer() string {
	if config.Conf == nil {
		return ""
	}
	return config.Conf.OIDC.Issuer
}
