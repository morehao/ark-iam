package svcoidc

import (
	"context"
	"net/url"
	"strings"

	"github.com/morehao/golib/glog"

	"github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
)

// ResolveLoginPageURL 返回 authRequest 对应的自定义登录页跳转地址（已带 authRequestID）。
// 无自定义配置 / 任一校验不通过 → ""，调用方回落 loginPageURL(ctx)（统一登录页）。
//
// 校验链（设计稿 C2 / D2 / D8 / D11）：
//  1. authRequestID → AuthRequest（Redis 票据）——读不到/过期 → 回落；
//  2. authReq.Issuer 必须 == 请求 issuer（hostresolve 写 oidcctx，与 loginPageURL 同源）
//     —— AuthRequestByID 不校验 issuer，这一步是分流前新增的 issuer 绑定校验；
//  3. clientID → application_client 行（按 issuer + code + status=enable；跨租户显式上下文）；
//  4. builtin → 回落（写路径已拒写，这里是运行期兜底）；
//  5. login_page_url 为空 → 回落；
//  6. 跨源时该 origin 必须显式命中 oidc.corsAllowOrigins → 否则回落（fail-closed）；
//  7. 返回 url + ?authRequestID=…。
//
// 任何失败都只 log + 返回 ""：不把 /oidc/sso-login 打进 500，也不阻断登录（统一页仍可用）。
func (svc *oidcAuthSvc) ResolveLoginPageURL(ctx context.Context, authRequestID string) string {
	if authRequestID == "" {
		return ""
	}
	reqIssuer, ok := oidcctx.IssuerFromContext(ctx)
	if !ok || reqIssuer == "" {
		// 单 issuer 部署（未挂 Host 解析中间件，如独立 auth）没有 oidcctx：
		// 回落静态 issuer（与 provider 的 customIssuerFromRequest / loginPageURL 口径一致）。
		if svc.provider != nil {
			reqIssuer = svc.provider.issuer
		}
		if reqIssuer == "" {
			reqIssuer = configIssuer()
		}
		if reqIssuer == "" {
			return ""
		}
	}
	if svc.provider == nil || svc.provider.Storage == nil {
		return ""
	}
	authReq, err := svc.provider.Storage.AuthRequestByID(ctx, authRequestID)
	if err != nil {
		glog.Warnf(ctx, "[oidcAuthSvc.ResolveLoginPageURL] AuthRequestByID fail, authRequestID:%s, err:%v", authRequestID, err)
		return ""
	}
	ar, ok := authReq.(*oidcop.AuthRequest)
	if !ok || ar.Issuer == "" || ar.Issuer != reqIssuer {
		glog.Warnf(ctx, "[oidcAuthSvc.ResolveLoginPageURL] auth request issuer mismatch, authRequestID:%s, want:%s, got:%q",
			authRequestID, reqIssuer, arIssuer(authReq))
		return ""
	}
	clientID := clientIDFromAuthRequest(authReq)
	if clientID == "" {
		return ""
	}
	clientEntity, err := dao.NewApplicationClientDao(dao.WithDBGetter(svc.db)).GetByCond(
		dbclient.CrossTenantContext(ctx),
		&dao.ApplicationClientCond{Code: clientID, Issuer: reqIssuer, Status: model.ApplicationClientStatusEnable},
	)
	if err != nil {
		glog.Warnf(ctx, "[oidcAuthSvc.ResolveLoginPageURL] application_client GetByCond fail, clientID:%s, err:%v", clientID, err)
		return ""
	}
	if clientEntity == nil || clientEntity.ID == "" {
		return ""
	}
	if clientEntity.Source.IsBuiltin() {
		return ""
	}
	if clientEntity.LoginPageURL == "" {
		return ""
	}
	u, err := url.Parse(clientEntity.LoginPageURL)
	if err != nil {
		glog.Warnf(ctx, "[oidcAuthSvc.ResolveLoginPageURL] invalid login_page_url in db, clientID:%s, err:%v", clientID, err)
		return ""
	}
	if !loginPageURLCORSAllowed(u, reqIssuer) {
		glog.Warnf(ctx, "[oidcAuthSvc.ResolveLoginPageURL] cross-origin login page not in oidc.corsAllowOrigins, clientID:%s, origin:%s",
			clientID, urlOrigin(u))
		return ""
	}
	q := u.Query()
	q.Set("authRequestID", authRequestID)
	u.RawQuery = q.Encode()
	return u.String()
}

func arIssuer(authReq interface{}) string {
	if ar, ok := authReq.(*oidcop.AuthRequest); ok {
		return ar.Issuer
	}
	return ""
}

// loginPageURLCORSAllowed 判断自定义登录页地址是否可以据此跳转：
//   - 与 issuer 同源（scheme+host+port）：同源请求无需 CORS，放行；
//   - 否则视为跨源：该 origin 必须显式列入 oidc.corsAllowOrigins（精确 origin 比较）。
//
// 不再接受「白名单为空 → 带凭证动态回显任意 Origin」的旧兜底（公网多租户不安全）。
func loginPageURLCORSAllowed(pageURL *url.URL, issuer string) bool {
	if pageURL == nil || pageURL.Hostname() == "" {
		return false
	}
	if iss, err := url.Parse(issuer); err == nil && sameURLOrigin(pageURL, iss) {
		return true
	}
	if config.Conf == nil {
		return false
	}
	for _, raw := range config.Conf.OIDC.CORSAllowOrigins {
		allow, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || allow.Hostname() == "" {
			continue
		}
		if sameURLOrigin(pageURL, allow) {
			return true
		}
	}
	return false
}

// sameURLOrigin 按 scheme + host + 有效端口比较两个 URL 是否同源（默认端口归一）。
func sameURLOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		urlEffectivePort(a) == urlEffectivePort(b)
}

func urlEffectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	}
	return ""
}

func urlOrigin(u *url.URL) string {
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname()) + ":" + urlEffectivePort(u)
}

// configIssuer 返回配置的静态 issuer（单 issuer 部署的回落来源；config 可能为 nil）。
func configIssuer() string {
	if config.Conf == nil {
		return ""
	}
	return config.Conf.OIDC.Issuer
}
