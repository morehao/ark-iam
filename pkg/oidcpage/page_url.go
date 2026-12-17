// Package oidcpage 承载 OP 侧「按 application_client 查自定义页面地址」的共用解析。
//
// 三类自定义页面地址（application_client 的三个列）共用同一条运行期校验链：
//
//	可信 issuer + clientID
//	  → dbclient.CrossTenantContext 按 {Code: clientID, Issuer: issuer, Status: enable} 查 application_client
//	  → client 不存在 / 停用 / builtin / 字段空 → ""
//	  → URL 结构复查（长度、协议、userinfo、query / fragment、hostname）
//	  → origin 仍属该 client 当前登记的 redirect_uris
//	  → 跨源（origin != issuer origin）必须命中 oidc.corsAllowOrigins
//
// 为什么在 pkg：apps/auth/service/svcoidc（登录页 / 403 页）与 apps/auth/core/oidcop
// （登出落地页）都要用，而 core/oidcop 禁止反向 import svcoidc → 下沉到两处都能依赖的
// 公共层。本包只做「按可信 issuer + clientID 查字段 + 运行期校验」：不读 AuthRequest、
// 不拼 query、不做 HTTP 响应；不 import gin、不读 apps 的 config（部署级参数由调用方经
// Policy 注入）。
package oidcpage

import (
	"context"
	"net/url"
	"strings"

	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/urlsafe"
)

// PageKind 标识「三类自定义页面地址」中的哪一类（对应 application_client 的一个列）。
type PageKind string

const (
	// PageKindLoginPage 交互式登录页：application_client.login_page_url。
	PageKindLoginPage PageKind = "login_page_url"
	// PageKindNoAppAccessPage 无应用准入 403 页：application_client.no_app_access_page_url。
	PageKindNoAppAccessPage PageKind = "no_app_access_page_url"
	// PageKindLoggedOutPage 登出落地页：application_client.logged_out_page_url。
	PageKindLoggedOutPage PageKind = "logged_out_page_url"
)

// Policy 是运行期解析依赖的部署级信任参数（pkg 不读 apps/auth/config → 调用方注入）。
type Policy struct {
	// CORSAllowOrigins = oidc.corsAllowOrigins：跨源页面地址必须精确命中这个白名单。
	CORSAllowOrigins []string
	// AllowHTTP 是否放行非 loopback 的 http 页面地址（dev 环境口径，与写路径同款）。
	AllowHTTP bool
}

// TrustedIssuer 取本次请求的可信 issuer：优先 ctx 里的 oidcctx（入口 hostresolve
// 中间件写入，多 issuer 每 Host 各自）；未命中（单 issuer 部署 / 未挂 Host 解析）回落
// 调用方给的 staticIssuer。都为空 → ""（fail-closed，调用方不得继续解析）。
func TrustedIssuer(ctx context.Context, staticIssuer string) string {
	if v, ok := oidcctx.IssuerFromContext(ctx); ok && v != "" {
		return v
	}
	return staticIssuer
}

// Resolve 按「已可信 issuer + clientID」解析 kind 对应的自定义页面地址。
//
// 返回的是**已验证**的页面 URL 原文（已 TrimSpace），**未附加任何 query**；任一校验
// 不通过 → ""。调用方负责在 "" 时回落该页面的默认行为，非空时再按各页自己的契约拼参数
// （例如登录页拼 ?authRequestID=、403 页拼 ?error=no_app_access）。
//
// 校验链（verdict §4「运行期」口径，三页统一）：
//  1. issuer / clientID 为空 → "";
//  2. CrossTenantContext 按 {Code, Issuer, Status=enable} 查 application_client —— err → ""；
//     不存在 / 停用 → ""（停用由 Status 条件天然过滤）；
//  3. builtin → ""（写路径已拒写，这里是运行期兜底）；字段空 → ""；
//  4. URL 结构复查：TrimSpace 后 ≤2048、https（dev / loopback http 例外）、有 hostname、
//     无 userinfo、无 query / fragment（含空分隔符 ? #）；
//  5. **运行期复查** origin 仍属该 client 当前登记的 redirect_uris（改 / 删 redirect origin
//     后，已配的页面地址立即失去信任）；
//  6. 跨源（origin != issuer origin）必须精确命中 CORSAllowOrigins，否则 ""（fail-closed）。
//
// db 为 nil 时回落全局 iam 库（dao.WithDBGetter(nil) 的既定回退）。
func Resolve(ctx context.Context, db gormdao.DBGetter, issuer, clientID string, kind PageKind, policy Policy) string {
	if issuer == "" || clientID == "" {
		return ""
	}
	clientEntity, err := dao.NewApplicationClientDao(dao.WithDBGetter(db)).GetByCond(
		dbclient.CrossTenantContext(ctx),
		&dao.ApplicationClientCond{Code: clientID, Issuer: issuer, Status: model.ApplicationClientStatusEnable},
	)
	if err != nil {
		glog.Warnf(ctx, "[oidcpage.Resolve] application_client GetByCond fail, kind:%s, clientID:%s, err:%v", kind, clientID, err)
		return ""
	}
	if clientEntity == nil || clientEntity.ID == "" {
		return ""
	}
	if clientEntity.Source.IsBuiltin() {
		return ""
	}
	raw := kind.fieldValue(clientEntity)
	if raw == "" {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !urlsafe.ValidatePageURL(raw, clientEntity.RedirectURIs.Strings(), policy.AllowHTTP) {
		glog.Warnf(ctx, "[oidcpage.Resolve] invalid page url in db (structure / redirect_uris origin), kind:%s, clientID:%s",
			kind, clientID)
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		glog.Warnf(ctx, "[oidcpage.Resolve] invalid page url in db, kind:%s, clientID:%s, err:%v", kind, clientID, err)
		return ""
	}
	if !CORSAllowed(u, issuer, policy.CORSAllowOrigins) {
		glog.Warnf(ctx, "[oidcpage.Resolve] cross-origin page not in oidc.corsAllowOrigins, kind:%s, clientID:%s, origin:%s",
			kind, clientID, OriginOf(u))
		return ""
	}
	return raw
}

// fieldValue 取 kind 对应的 application_client 列值（未配置 → ""）。
func (k PageKind) fieldValue(c *model.ApplicationClientEntity) string {
	if c == nil {
		return ""
	}
	switch k {
	case PageKindLoginPage:
		return c.LoginPageURL
	case PageKindNoAppAccessPage:
		return c.NoAppAccessPageURL
	case PageKindLoggedOutPage:
		return c.LoggedOutPageURL
	default:
		return ""
	}
}

// CORSAllowed 判断一个已通过结构校验的页面地址是否可以据此跳转：
//   - 与 issuer 同源（scheme + host + 有效端口）：同源请求无需 CORS，放行；
//   - 否则视为跨源：该 origin 必须显式列入 oidc.corsAllowOrigins（精确 origin 比较）。
//
// 不接受「白名单为空 → 动态回显任意 Origin」的旧兜底（公网多租户不安全）。
func CORSAllowed(pageURL *url.URL, issuer string, corsAllowOrigins []string) bool {
	if pageURL == nil || pageURL.Hostname() == "" {
		return false
	}
	if iss, err := url.Parse(issuer); err == nil && urlsafe.SameOrigin(pageURL, iss) {
		return true
	}
	for _, raw := range corsAllowOrigins {
		allow, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || allow.Hostname() == "" {
			continue
		}
		if urlsafe.SameOrigin(pageURL, allow) {
			return true
		}
	}
	return false
}

// OriginOf 返回 URL 的规整 origin（scheme://host:effectivePort，小写），仅用于日志。
func OriginOf(u *url.URL) string {
	if u == nil {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname()) + ":" + urlsafe.EffectivePort(u)
}
