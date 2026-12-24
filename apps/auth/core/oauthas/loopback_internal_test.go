package oauthas

import (
	"testing"

	o "authelia.com/provider/oauth2"
)

// TestV7_MatchRedirectURILoopbackRules 直接覆盖资源 profile 的 redirect 匹配器：
//   - 仅公共客户端 + 严格 IP literal loopback（127.0.0.1 / [::1]）允许端口变化；
//   - scheme / host / path 必须精确匹配，path 不做前缀；
//   - localhost / 其它 127/8 / 公网 http / https 错端口 / 通配符 / userinfo / fragment 拒绝；
//   - 机密客户端仍只允许精确匹配（loopback 不得替代客户端认证）。
func TestV7_MatchRedirectURILoopbackRules(t *testing.T) {
	pub := func(redirects ...string) *resourceClient {
		return &resourceClient{DefaultClient: &o.DefaultClient{ID: "pub", Public: true, RedirectURIs: redirects}}
	}
	conf := func(redirects ...string) *resourceClient {
		return &resourceClient{DefaultClient: &o.DefaultClient{ID: "conf", Public: false, RedirectURIs: redirects}}
	}

	cases := []struct {
		name      string
		client    *resourceClient
		requested string
		want      bool
	}{
		{"ipv4 dynamic port allowed", pub("http://127.0.0.1:9999/cb"), "http://127.0.0.1:43210/cb", true},
		{"ipv4 same port allowed", pub("http://127.0.0.1:9999/cb"), "http://127.0.0.1:9999/cb", true},
		{"ipv4 no port registered", pub("http://127.0.0.1/cb"), "http://127.0.0.1:43210/cb", true},
		{"ipv6 dynamic port allowed", pub("http://[::1]:9999/cb"), "http://[::1]:43210/cb", true},
		{"https exact allowed", pub("https://client.example.org/callback"), "https://client.example.org/callback", true},

		{"localhost dynamic port denied", pub("http://localhost:9999/cb"), "http://localhost:43210/cb", false},
		{"localhost exact denied (not IP literal)", pub("http://localhost:9999/cb"), "http://localhost:9999/cb", false},
		{"other 127/8 denied", pub("http://127.0.0.2:9999/cb"), "http://127.0.0.2:43210/cb", false},
		{"127.0.0.1 to 127.0.0.2 denied", pub("http://127.0.0.1:9999/cb"), "http://127.0.0.2:9999/cb", false},
		{"public http denied even exact", pub("http://evil.example.com/cb"), "http://evil.example.com/cb", false},
		{"https changed port denied", pub("https://127.0.0.1:9999/cb"), "https://127.0.0.1:43210/cb", false},
		{"http to https denied", pub("http://127.0.0.1:9999/cb"), "https://127.0.0.1:9999/cb", false},
		{"path prefix denied", pub("http://127.0.0.1:9999/cb"), "http://127.0.0.1:43210/cb/extra", false},
		{"path suffix denied", pub("http://127.0.0.1:9999/cb"), "http://127.0.0.1:43210/cbx", false},
		{"path case sensitive", pub("http://127.0.0.1:9999/cb"), "http://127.0.0.1:43210/CB", false},
		{"query mismatch denied", pub("http://127.0.0.1:9999/cb"), "http://127.0.0.1:43210/cb?x=1", false},
		{"unregistered host denied", pub("http://127.0.0.1:9999/cb"), "http://evil.example.com:9999/cb", false},
		{"userinfo denied", pub("http://127.0.0.1:9999/cb"), "http://user@127.0.0.1:9999/cb", false},
		{"fragment denied", pub("http://127.0.0.1:9999/cb"), "http://127.0.0.1:9999/cb#frag", false},
		{"wildcard denied", pub("https://*.example.org/cb"), "https://a.example.org/cb", false},
		{"empty redirect denied", pub("http://127.0.0.1:9999/cb"), "", false},

		{"confidential exact allowed", conf("http://127.0.0.1:9999/cb"), "http://127.0.0.1:9999/cb", true},
		{"confidential dynamic port denied", conf("http://127.0.0.1:9999/cb"), "http://127.0.0.1:43210/cb", false},
		{"confidential https exact allowed", conf("https://client.example.org/cb"), "https://client.example.org/cb", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, ok := matchRedirectURI(tc.client, tc.requested)
			if ok != tc.want {
				t.Fatalf("matchRedirectURI(%q) = (%v, %v), want ok=%v", tc.requested, u, ok, tc.want)
			}
		})
	}
}
