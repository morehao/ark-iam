package urlsafe

import (
	"net/url"
	"strings"
	"testing"
)

func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return u
}

// TestValidatePageURL 表驱动覆盖写路径校验的 URL 结构规则：
// 空串合法；https 绝对 URL；无 userinfo / query / fragment（含空分隔符）；≤2048；
// origin 必须等于某条已登记 redirect_uris 的 origin。
func TestValidatePageURL(t *testing.T) {
	redirects := []string{"https://app.example.com/callback", "https://other.example.com/cb"}
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "空串=清空配置", raw: "", want: true},
		{name: "同源合法", raw: "https://app.example.com/login", want: true},
		{name: "同源合法-大小写与默认端口归一", raw: "https://APP.example.com:443/login", want: true},
		{name: "同源合法-另一条 redirect", raw: "https://other.example.com/x/y", want: true},
		{name: "同源合法-前后空白 Trim 后可用", raw: "  https://app.example.com/login  ", want: true},
		{name: "http 不行（非 dev、非 loopback）", raw: "http://app.example.com/login", want: false},
		{name: "别的 origin", raw: "https://evil.example.com/login", want: false},
		{name: "端口不同", raw: "https://app.example.com:8443/login", want: false},
		{name: "带 query", raw: "https://app.example.com/login?next=/", want: false},
		{name: "带 fragment", raw: "https://app.example.com/login#frag", want: false},
		{name: "空 query 分隔符 ?", raw: "https://app.example.com/login?", want: false},
		{name: "空 fragment 分隔符 #", raw: "https://app.example.com/login#", want: false},
		{name: "空 query + 空 fragment", raw: "https://app.example.com/login?#", want: false},
		{name: "带 userinfo", raw: "https://user:pass@app.example.com/login", want: false},
		{name: "相对路径", raw: "/login", want: false},
		{name: "后缀骗术域名", raw: "https://app.example.com.evil.com/login", want: false},
		{name: "超长", raw: "https://app.example.com/" + strings.Repeat("a", 2048), want: false},
	}
	for _, c := range cases {
		if got := ValidatePageURL(c.raw, redirects, false); got != c.want {
			t.Errorf("%s: ValidatePageURL(%q) = %v, want %v", c.name, c.raw, got, c.want)
		}
	}

	// 只把 redirect 绑成 http 则不能构成 https 登录页的信任来源（非 dev）。
	if ValidatePageURL("https://dev.example.com/login", []string{"http://dev.example.com/callback"}, false) {
		t.Error("http redirect_uri 的 origin 不应成为登录页信任来源")
	}
}

// TestValidatePageURLAllowHTTP dev 环境放行 http 由 allowHTTP 参数注入（pkg 层不读 app config）。
func TestValidatePageURLAllowHTTP(t *testing.T) {
	redirects := []string{"http://localhost:4099/callback"}
	if !ValidatePageURL("http://localhost:4099/login", redirects, true) {
		t.Fatal("dev 环境应允许 http 页面地址（与 http redirect_uris 同源）")
	}
	if ValidatePageURL("http://localhost:4099:8443/login", redirects, true) {
		t.Fatal("端口不同仍应被拒")
	}
	// 非 dev 的非 loopback http 必须被拒。
	if ValidatePageURL("http://app.example.com/login", []string{"http://app.example.com/callback"}, false) {
		t.Fatal("非 dev 环境非 loopback 的 http 必须被拒")
	}
	// dev 环境也是：同源才行。
	if ValidatePageURL("http://app.example.com/login", []string{"http://other.example.com/callback"}, true) {
		t.Fatal("dev 环境也必须与已登记 redirect_uris 同源")
	}
}

// TestValidatePageURLLoopbackHTTPAlwaysAllowed 即使非 dev（allowHTTP=false），loopback http 也放行。
func TestValidatePageURLLoopbackHTTPAlwaysAllowed(t *testing.T) {
	if !ValidatePageURL("http://localhost:4099/login", []string{"http://localhost:4099/callback"}, false) {
		t.Fatal("loopback http 应被允许（与同源 http redirect_uris 匹配）")
	}
	if !ValidatePageURL("http://127.0.0.1:4099/login", []string{"http://127.0.0.1:4099/callback"}, false) {
		t.Fatal("127.0.0.1 loopback http 应被允许")
	}
	if !ValidatePageURL("http://[::1]:4099/login", []string{"http://[::1]:4099/callback"}, false) {
		t.Fatal("::1 loopback http 应被允许")
	}
	if ValidatePageURL("http://app.example.com/login", []string{"http://app.example.com/callback"}, false) {
		t.Fatal("非 loopback 的 http 仍必须被拒（即使 redirect_uris 有 http 同源）")
	}
}

// TestIsLoopbackHostname 精确 loopback 判定：localhost + net.ParseIP().IsLoopback()。
// 旧前缀匹配会把 127.example.com 误判为 loopback。
func TestIsLoopbackHostname(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"localhost", true},
		{"LOCALHOST", true},
		{"127.0.0.1", true},
		{"127.8.8.8", true},
		{"::1", true},
		{"[::1]", true},
		{"127.example.com", false},
		{"127.0.0.1.evil.com", false},
		{"localhost.evil.com", false},
		{"app.example.com", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsLoopbackHostname(c.host); got != c.want {
			t.Errorf("IsLoopbackHostname(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

// TestHasQueryOrFragment 空分隔符也要被判为带 query/fragment。
func TestHasQueryOrFragment(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"https://app.example.com/login", false},
		{"https://app.example.com/login?", true},
		{"https://app.example.com/login#", true},
		{"https://app.example.com/login?#", true},
		{"https://app.example.com/login?next=/", true},
		{"https://app.example.com/login#frag", true},
	}
	for _, c := range cases {
		u := mustParse(t, c.raw)
		if got := HasQueryOrFragment(c.raw, u); got != c.want {
			t.Errorf("HasQueryOrFragment(%q) = %v, want %v", c.raw, got, c.want)
		}
	}
}

// TestSameOrigin 同源比较：scheme + host + 有效端口（默认端口归一），host 大小写不敏感。
func TestSameOrigin(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://app.example.com/x", "https://APP.example.com:443/y", true},
		{"https://app.example.com/x", "http://app.example.com/x", false},
		{"https://app.example.com/x", "https://app.example.com:8443/x", false},
		{"https://app.example.com/x", "https://other.example.com/x", false},
	}
	for _, c := range cases {
		a := mustParse(t, c.a)
		b := mustParse(t, c.b)
		if got := SameOrigin(a, b); got != c.want {
			t.Errorf("SameOrigin(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
