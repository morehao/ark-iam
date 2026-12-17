// Package urlsafe 承载「自定义页面地址」（application_client 的 login_page_url /
// no_app_access_page_url / logged_out_page_url）的纯 URL 校验能力。
//
// 边界：
//   - 只做 URL 结构 / 同源 / 协议 / loopback 判定，不碰 DB、不读应用 config、不 import gin；
//   - 「dev 环境是否放行 http」由调用方以 allowHTTP 参数注入（pkg 层不得依赖 apps/* 的 config）；
//   - 写路径（platformadmin svcapplicationclient）与运行期（auth 侧页面解析）共用这一份规则。
package urlsafe

import (
	"net"
	"net/url"
	"strings"
)

// PageURLMaxLen 自定义页面地址最大长度（与 model 列 varchar(2048) 对齐）。
const PageURLMaxLen = 2048

// ValidatePageURL 校验一个「自定义页面地址」（login_page_url / no_app_access_page_url /
// logged_out_page_url 同款规则）的写路径值。
//
// 规则：
//   - 空串合法 = 清空配置（关闭自定义，回落该页面的默认行为）；
//   - TrimSpace 后 ≤ 2048；必须是绝对 URL（必须有 hostname）；
//   - 无 userinfo、无 query、无 fragment —— **含空分隔符**（`?` / `#` 后面为空串也算）；
//   - 协议：https 永远允许；http 仅在 allowHTTP（dev 环境）或 loopback host 时允许；
//   - origin 必须等于 redirectURIs 中某条已登记 HTTPS（或经同一 scheme 判定放行的）回调地址的
//     origin —— 只用 redirect_uris 作信任来源：**不含 allowed_origins**（它只是 CORS 白名单语义），
//     **也不得用 post_logout_redirect_uris 当授权依据**。
//
// redirectURIs 传「本次写入后」的最终列表（Update 用请求里的全量替换值）。
// allowHTTP 由调用方按部署环境注入（如 platformadmin 的 Server.Env==dev 或空）。
func ValidatePageURL(raw string, redirectURIs []string, allowHTTP bool) bool {
	if raw == "" {
		return true
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	if len(raw) > PageURLMaxLen {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if !SchemeAllowed(u.Scheme, u.Hostname(), allowHTTP) {
		return false
	}
	if u.Hostname() == "" || u.User != nil || HasQueryOrFragment(raw, u) {
		return false
	}
	for _, r := range redirectURIs {
		ru, err := url.Parse(strings.TrimSpace(r))
		if err != nil || !SchemeAllowed(ru.Scheme, ru.Hostname(), allowHTTP) || ru.Hostname() == "" {
			continue
		}
		if SameOrigin(u, ru) {
			return true
		}
	}
	return false
}

// HasQueryOrFragment 报告原始 URL 是否带 query 或 fragment —— 覆盖空分隔符：
// `https://x/p?` / `https://x/p#` 下 url.URL 的 RawQuery / Fragment 都是空串，只看这两个字段
// 会漏判；ForceQuery 能判裸 `?`，但 `#` 后为空串、`?#`、`?a=1#` 这类组合仍要回看原始文本。
func HasQueryOrFragment(raw string, u *url.URL) bool {
	if u != nil {
		if u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
			return true
		}
	}
	return strings.ContainsAny(raw, "?#")
}

// SchemeAllowed 判断「自定义页面地址 / 可匹配的 redirect_uris」的协议是否放行：
// https 永远允许；http 仅在 allowHTTP（dev 环境）或 loopback hostname 时允许。
// 生产只收 https。loopback 例外：gateway 聚合部署下 svcapplicationclient 拿不到
// platformadmin 的 config.Conf（Server.Env），而本地 e2e / 本机联调只有 http://localhost:*；
// loopback 上的 http 不构成公网可被利用的信任面（还须与已登记 redirect_uris 同源）。
func SchemeAllowed(scheme, hostname string, allowHTTP bool) bool {
	if strings.EqualFold(scheme, "https") {
		return true
	}
	if !strings.EqualFold(scheme, "http") {
		return false
	}
	return allowHTTP || IsLoopbackHostname(hostname)
}

// IsLoopbackHostname 判断 hostname 是否 loopback：精确的 localhost + net.ParseIP(host).IsLoopback()
// （127.0.0.0/8 与 ::1；带方括号的 IPv6 也认）。
//
// 旧实现用 strings.HasPrefix(h, "127.") 会把 "127.example.com" 这类域名当成 loopback
// （前缀骗术），故改为 IP 解析后判 IsLoopback。
func IsLoopbackHostname(hostname string) bool {
	h := strings.ToLower(strings.Trim(hostname, "[]"))
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// SameOrigin 按 scheme + host + 有效端口比较两个 URL 是否同源（默认端口归一）。
func SameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && sameHostPort(a, b)
}

func sameHostPort(a, b *url.URL) bool {
	return strings.EqualFold(a.Hostname(), b.Hostname()) && EffectivePort(a) == EffectivePort(b)
}

// EffectivePort 返回 URL 的有效端口；未显式给出时按 scheme 归一到默认端口。
func EffectivePort(u *url.URL) string {
	if u == nil {
		return ""
	}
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
