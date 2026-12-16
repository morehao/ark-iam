package svcapplicationclient

import (
	"net/url"
	"strings"

	appconfig "github.com/morehao/ark-iam/apps/platformadmin/config"
)

// loginPageURLMaxLen 自定义登录页地址最大长度（与 model 列 varchar(2048) 对齐）。
const loginPageURLMaxLen = 2048

// validateLoginPageURL 校验 application_client.login_page_url 的写路径值。
//
// 规则（设计稿 D3 / C2）：
//   - 空串合法 = 清空配置，回落统一登录页；
//   - ≤2048；必须是 https 绝对 URL；无 userinfo / fragment / query；
//   - origin 必须等于该 client 某条已登记的 HTTPS redirect_uris 的 origin；
//     **不含 allowed_origins** —— 它只是 CORS 白名单语义（且 /oidc/* 实际用的是全局
//     oidc.corsAllowOrigins），不能当登录信任授权。
//
// redirectURIs 传「本次写入后」的最终列表（Update 用请求里的全量替换值）。
func validateLoginPageURL(raw string, redirectURIs []string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > loginPageURLMaxLen {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if !loginPageURLSchemeAllowed(u.Scheme, u.Hostname()) {
		return false
	}
	if u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return false
	}
	for _, r := range redirectURIs {
		ru, err := url.Parse(r)
		if err != nil || !loginPageURLSchemeAllowed(ru.Scheme, ru.Hostname()) || ru.Hostname() == "" {
			continue
		}
		if sameURLOrigin(u, ru) {
			return true
		}
	}
	return false
}

// sameURLOrigin 按 scheme + host + 有效端口比较两个 URL 是否同源（默认端口归一）。
func sameURLOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && sameURLHostPort(a, b)
}

func sameURLHostPort(a, b *url.URL) bool {
	return strings.EqualFold(a.Hostname(), b.Hostname()) && urlEffectivePort(a) == urlEffectivePort(b)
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

// loginPageURLAllowHTTP 报告当前是否为允许 http 登录页地址的环境（dev）。
// 与 pkg/config 对 oidc.consoles.* 的 allowHTTP 判定同口径：Server.Env 为 dev 或为空。
func loginPageURLAllowHTTP() bool {
	if appconfig.Conf == nil {
		return false
	}
	return appconfig.Conf.Server.Env == "dev" || appconfig.Conf.Server.Env == ""
}

// loginPageURLSchemeAllowed 登录页地址与可匹配的 redirect_uris：https 永远允许；
// http 仅在 dev 环境（Server.Env=dev/空）**或 loopback host**（localhost / 127.x / ::1）允许。
// 生产只收 https。加 loopback 例外的原因：gateway 聚合部署下 svcapplicationclient 拿不到
// platformadmin 的 config.Conf（Server.Env），而本地 e2e / 本机联调只有 http://localhost:*；
// loopback 上的 http 不构成公网可被利用的信任面（还须与已登记 redirect_uris 同源）。
func loginPageURLSchemeAllowed(scheme, hostname string) bool {
	if strings.EqualFold(scheme, "https") {
		return true
	}
	if !strings.EqualFold(scheme, "http") {
		return false
	}
	return loginPageURLAllowHTTP() || isLoopbackHostname(hostname)
}

// isLoopbackHostname 判断 hostname 是否 loopback（localhost / 127.0.0.0/8 / ::1，带方括号也认）。
func isLoopbackHostname(hostname string) bool {
	h := strings.ToLower(strings.Trim(hostname, "[]"))
	if h == "localhost" || h == "::1" {
		return true
	}
	if strings.HasPrefix(h, "127.") {
		return true
	}
	return false
}
