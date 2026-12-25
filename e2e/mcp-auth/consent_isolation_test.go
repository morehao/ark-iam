package mcpverify

// 资源同意入口隔离（V13）黑盒骨架。
//
// 设计基线：
//   - 同意页是独立路由 /oauth/resource/consent（GET 展示 / POST 决定），不得继承现有
//     /oidc 组「未配置白名单时动态回显任意 Origin」的 CORS 行为（D-10R）；
//   - 只允许同源或明确白名单 Origin；跨站 POST / 预检不得回显任意 Origin；
//   - 缺 consentToken / 会话不匹配 / 重放 / CSRF 一律拒绝（403 或拒绝）；
//   - approve 的 scope 只取服务端 AuthRequest，页面传入不能扩大授权。
//
// 本文件在 T4 覆盖「路由存在 + 不继承通配 CORS + 跨站无 token POST 被拒」三项可纯 HTTP
// 断言的边界；consentToken 一次性/重放/scope 篡改/会话绑定等需要真实会话与同意事务，
// 由 T16（真实浏览器/带夹具 E2E）与 B lane 的 handler 单测补齐（矩阵 V13）。

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const evilOrigin = "https://evil.example"

// assertNoArbitraryOriginEcho 断言响应没有把任意 Origin 回显为 Access-Control-Allow-Origin，
// 也没有用通配 *（同意入口只允许同源或显式白名单，不得继承 /oidc 的动态回显）。
func assertNoArbitraryOriginEcho(t *testing.T, label string, res *httpResponse) {
	t.Helper()
	acao := res.header.Get("Access-Control-Allow-Origin")
	switch {
	case acao == "":
		return
	case acao == "*":
		t.Errorf("%s 返回 Access-Control-Allow-Origin: * —— 资源同意入口不得使用通配 CORS（应仅同源/白名单）", label)
	case strings.EqualFold(acao, evilOrigin):
		t.Errorf("%s 回显了任意 Origin %q —— 同意入口继承了 /oidc 的动态回显 CORS（V13/D-10R 禁止）", label, evilOrigin)
	}
}

// TestV13_ConsentRouteMounted 是 V13 的前置存在性门禁：
// 同意入口必须在 /oauth/resource/consent 提供（不是 /oauth-as/consent、不是 /oidc/*）。
// 当前基线无该路由（404）→ 本用例失败（失败优先）；T12/T13 挂载后应通过。
func TestV13_ConsentRouteMounted(t *testing.T) {
	h := newHarness(t)
	res := h.get(h.origin("/oauth/resource/consent"))
	if res.status == http.StatusNotFound {
		t.Fatalf("GET /oauth/resource/consent → 404：资源同意入口尚未挂载（V2 稳定协议契约要求独立路由，V13）")
	}
	if res.status >= 500 {
		t.Fatalf("GET /oauth/resource/consent → %d（5xx）：未登录/缺参数的同意入口不应 5xx：%s", res.status, res.summary())
	}
	t.Logf("GET /oauth/resource/consent（无会话/无参数）→ %d，Location=%q", res.status, res.location())
}

// TestV13_ConsentPreflightAndCrossSiteOriginIsolated 覆盖同意入口的 CORS 隔离：
//   - OPTIONS 预检（任意 Origin）不得回显该 Origin，也不得 `*`；
//   - GET 带任意 Origin 不得回显；
//   - 跨站 POST 无 consentToken 必须被拒（4xx），不能 2xx 批准，也不能 404 蒙混。
//
// 说明：如果实现选择对 OPTIONS 直接不注册（404）也是安全结果（浏览器预检失败），
// 但路由存在性由 TestV13_ConsentRouteMounted 单独把关，避免把「路由没实现」当安全。
func TestV13_ConsentPreflightAndCrossSiteOriginIsolated(t *testing.T) {
	h := newHarness(t)
	consentURL := h.origin("/oauth/resource/consent")

	t.Run("OPTIONS 预检不回显任意 Origin", func(t *testing.T) {
		res := h.request(h.client, http.MethodOptions, consentURL, nil, map[string]string{
			"Origin":                         evilOrigin,
			"Access-Control-Request-Method":  "POST",
			"Access-Control-Request-Headers": "content-type",
		})
		if res.status >= 500 {
			t.Fatalf("OPTIONS /oauth/resource/consent → %d（5xx）", res.status)
		}
		assertNoArbitraryOriginEcho(t, "OPTIONS /oauth/resource/consent", res)
		if res.status == http.StatusNotFound {
			t.Logf("OPTIONS 未注册（404，浏览器预检会阻断跨站请求，安全上可接受；路由存在性见 TestV13_ConsentRouteMounted）")
		}
	})

	t.Run("GET 带任意 Origin 不回显", func(t *testing.T) {
		res := h.request(h.client, http.MethodGet, consentURL, nil, map[string]string{"Origin": evilOrigin})
		if res.status >= 500 {
			t.Fatalf("GET /oauth/resource/consent → %d（5xx）", res.status)
		}
		assertNoArbitraryOriginEcho(t, "GET /oauth/resource/consent (Origin=evil)", res)
	})

	t.Run("跨站 POST 无 consentToken 被拒", func(t *testing.T) {
		body := url.Values{
			"decision": {"approve"},
			"scope":    {"mcp:read"},
		}.Encode()
		res := h.request(h.client, http.MethodPost, consentURL, []byte(body), map[string]string{
			"Origin":       evilOrigin,
			"Content-Type": "application/x-www-form-urlencoded",
		})
		assertNoArbitraryOriginEcho(t, "POST /oauth/resource/consent (Origin=evil, 无 consentToken)", res)

		if res.status == http.StatusNotFound {
			t.Fatalf("POST /oauth/resource/consent → 404：同意入口未挂载（V13 要求缺 token/跨站 POST 返回 403 或拒绝，而非 404 不存在）")
		}
		if res.status >= 200 && res.status < 300 {
			t.Fatalf("跨站 POST 无 consentToken 竟返回 %d 成功 —— consentToken/会话/CSRF 校验缺失（V13）", res.status)
		}
		if res.status >= 500 {
			t.Fatalf("跨站 POST 无 consentToken 返回 5xx（%d），应为 4xx 拒绝", res.status)
		}
		// 403（设计要求）或 400/401 均可接受，但必须是拒绝。
		t.Logf("跨站 POST 无 consentToken → %d（期望 4xx 拒绝）", res.status)
	})
}

// TestV13_ConsentScopeCannotBeWidenedByClient 是占位说明（T16 实现）：
// approve 的 scope 只取服务端 AuthRequest 快照；页面 POST 多带 scope（或重复 scope）不能扩大授权。
// 该断言需要真实 consentToken + 会话 + authRequestID，无法在 T4 的纯 HTTP 骨架完成；
// T16 在带种子数据的部署中捕获一次真实同意请求后补（见矩阵 V13 第 4 条 / V1 A5）。
