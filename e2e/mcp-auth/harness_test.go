package mcpverify

// 共享黑盒测试夹具：只用标准库（net/http + encoding/json），不 import 任何
// ark-iam 生产包，因此既不依赖尚未实现的 issuer 门面/资源适配器，也不会因为
// 生产代码编译状态阻塞本模块的编译。
//
// 运行方式：设置 MCP_VERIFY_BASE_URL 指向一个已启动的 gateway/auth 实例；
// 未设置时所有 HTTP 用例 t.Skip（见 README.md 的环境变量表）。
// 本模块在实现完成前用于「失败优先」：连到基线实现时，断言应红而不是被跳过。

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	envBaseURL          = "MCP_VERIFY_BASE_URL"
	envIssuer           = "MCP_VERIFY_ISSUER"
	envUsername         = "MCP_VERIFY_USERNAME"
	envPassword         = "MCP_VERIFY_PASSWORD"
	envOIDCClientID     = "MCP_VERIFY_OIDC_CLIENT_ID"
	envOIDCRedirectURI  = "MCP_VERIFY_OIDC_REDIRECT_URI"
	envTenantID         = "MCP_VERIFY_TENANT_ID"
	envCustomAddr       = "MCP_VERIFY_CUSTOM_ADDR"
	envCustomHost       = "MCP_VERIFY_CUSTOM_HOST"
	envCustomIssuer     = "MCP_VERIFY_CUSTOM_ISSUER"
	envResource         = "MCP_VERIFY_RESOURCE"
	envResourceClientID = "MCP_VERIFY_RESOURCE_CLIENT_ID"
	envResourceRedirect = "MCP_VERIFY_RESOURCE_REDIRECT_URI"
	envResourceScope    = "MCP_VERIFY_RESOURCE_SCOPE"
	envResourceToken    = "MCP_VERIFY_RESOURCE_ACCESS_TOKEN"
	envLegacySAToken    = "MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN"
)

const (
	defaultOIDCClientID    = "platform_admin_web"
	defaultOIDCRedirectURI = "http://localhost:4001/auth/callback"
)

// harness 表示「对某一个部署入口发 HTTP 请求」的视角：
//   - baseURL 是传输层地址（本机/容器可达，如 http://127.0.0.1:8201）；
//   - issuer 是逻辑 issuer（可能是自定义域 https://login.acme.test/oidc，本机不可解析）；
//   - hostHeader 非空时覆盖请求 Host（用于按 Host 解析 issuer 的自定义域场景）。
//
// 协议路径一律从 issuer 的路径派生（issuer 为 https://host/iam/oidc 时，
// 授权端点 = baseURL + /iam/oidc/authorize），不假设根路径挂载。
type harness struct {
	t          *testing.T
	baseURL    string
	issuer     string
	issuerPath string
	hostHeader string
	client     *http.Client
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	base := strings.TrimRight(strings.TrimSpace(os.Getenv(envBaseURL)), "/")
	if base == "" {
		t.Skipf("%s 未设置：先启动 gateway/auth 实例，再指向它运行（如 MCP_VERIFY_BASE_URL=http://localhost:8100）；详见 e2e/mcp-auth/README.md", envBaseURL)
	}
	issuer := strings.TrimRight(strings.TrimSpace(os.Getenv(envIssuer)), "/")
	if issuer == "" {
		issuer = base + "/oidc"
	}
	return newHarnessFor(t, base, issuer, "")
}

func newCustomHostHarness(t *testing.T) *harness {
	t.Helper()
	host := strings.TrimSpace(os.Getenv(envCustomHost))
	if host == "" {
		t.Skipf("%s 未设置：需要按 Host 解析自定义域 issuer 的部署（如 e2e/dualhost/run.sh 起出的 D 专用实例），并设置 MCP_VERIFY_CUSTOM_HOST=login.acme.test:8201 + MCP_VERIFY_CUSTOM_ADDR=http://127.0.0.1:8201", envCustomHost)
	}
	addr := strings.TrimRight(strings.TrimSpace(os.Getenv(envCustomAddr)), "/")
	if addr == "" {
		t.Skipf("%s 未设置：自定义域 issuer 通常无法直接解析到测试机，需要给出本机可达的传输地址（如 http://127.0.0.1:8201），Host 头由 %s 单独指定", envCustomAddr, envCustomHost)
	}
	issuer := strings.TrimRight(strings.TrimSpace(os.Getenv(envCustomIssuer)), "/")
	if issuer == "" {
		scheme := "http"
		if strings.HasPrefix(addr, "https://") {
			scheme = "https"
		}
		issuer = scheme + "://" + host + "/oidc"
	}
	return newHarnessFor(t, addr, issuer, host)
}

func newHarnessFor(t *testing.T, base, issuer, hostHeader string) *harness {
	t.Helper()
	bu, err := url.Parse(base)
	if err != nil || bu.Scheme == "" || bu.Host == "" {
		t.Fatalf("MCP_VERIFY_BASE_URL=%q 不是合法绝对 URL：%v", base, err)
	}
	if p := strings.Trim(bu.Path, "/"); p != "" {
		t.Fatalf("MCP_VERIFY_BASE_URL 只接受 scheme://host[:port]（不带路径）：%q；若应用挂在子路径（如 /iam），请把前缀写进 MCP_VERIFY_ISSUER（如 http://host/iam/oidc），BASE_URL 仍写 origin", base)
	}
	iu, err := url.Parse(issuer)
	if err != nil || iu.Scheme == "" || iu.Host == "" {
		t.Fatalf("issuer %q 不是合法绝对 URL：%v", issuer, err)
	}
	path := strings.TrimRight(iu.Path, "/")
	if path == "" {
		t.Fatalf("issuer %q 必须带路径（本仓契约为 .../oidc）；若被挂载在子路径上（如 /iam/oidc），用 MCP_VERIFY_ISSUER 指定完整 issuer", issuer)
	}
	return &harness{
		t:          t,
		baseURL:    base,
		issuer:     issuer,
		issuerPath: path,
		hostHeader: hostHeader,
		client: &http.Client{
			Timeout: 20 * time.Second,
			// 黑盒断言要检查 302 的 Location（iss / code / error），不跟随跳转。
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (h *harness) newSessionClient() *http.Client {
	h.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		h.t.Fatalf("初始化 cookie jar 失败：%v", err)
	}
	return &http.Client{
		Jar:     jar,
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// --- URL 构造 ---

// origin 返回传输地址 + 根相对路径（如 /oauth-as /oauth/resource/consent）。
func (h *harness) origin(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return h.baseURL + path
}

// protocol 返回 issuer 路径下的协议端点（如 /authorize、/oauth/token、/keys）。
func (h *harness) protocol(suffix string) string {
	if !strings.HasPrefix(suffix, "/") {
		suffix = "/" + suffix
	}
	return h.baseURL + h.issuerPath + suffix
}

// oidcDiscoveryURL 是 OIDC Discovery：{issuer}/.well-known/openid-configuration。
func (h *harness) oidcDiscoveryURL() string {
	return h.protocol("/.well-known/openid-configuration")
}

// rfc8414URL 是 RFC 8414 元数据：/.well-known/oauth-authorization-server{issuer-path}。
func (h *harness) rfc8414URL() string {
	return h.origin("/.well-known/oauth-authorization-server" + h.issuerPath)
}

// --- HTTP ---

type httpResponse struct {
	status int
	header http.Header
	body   []byte
	url    string
}

func (r *httpResponse) location() string { return r.header.Get("Location") }

func (r *httpResponse) summary() string {
	return fmt.Sprintf("GET %s → %d; Location=%q; body=%s", r.url, r.status, r.location(), truncate(string(r.body), 300))
}

func (h *harness) request(client *http.Client, method, rawURL string, body []byte, headers map[string]string) *httpResponse {
	h.t.Helper()
	req, err := http.NewRequest(method, rawURL, bytes.NewReader(body))
	if err != nil {
		h.t.Fatalf("构造请求失败 %s %s: %v", method, rawURL, err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if h.hostHeader != "" {
		req.Host = h.hostHeader
	}
	resp, err := client.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s 请求失败：%v（服务未启动或 MCP_VERIFY_BASE_URL 不可达）", method, rawURL, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		h.t.Fatalf("读取 %s 响应失败：%v", rawURL, err)
	}
	return &httpResponse{status: resp.StatusCode, header: resp.Header.Clone(), body: raw, url: rawURL}
}

func (h *harness) get(rawURL string) *httpResponse {
	h.t.Helper()
	return h.request(h.client, http.MethodGet, rawURL, nil, nil)
}

func (h *harness) postJSON(client *http.Client, rawURL string, payload any, headers map[string]string) *httpResponse {
	h.t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		h.t.Fatalf("序列化 JSON 请求失败：%v", err)
	}
	if headers == nil {
		headers = map[string]string{}
	}
	headers["Content-Type"] = "application/json"
	return h.request(client, http.MethodPost, rawURL, body, headers)
}

func decodeJSONObject(t *testing.T, raw []byte, what string) map[string]any {
	t.Helper()
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		t.Fatalf("%s 不是合法 JSON 对象：%v; body=%s", what, err, truncate(string(raw), 300))
	}
	return obj
}

func (h *harness) getJSONDoc(rawURL, what string) discoveryDoc {
	h.t.Helper()
	res := h.get(rawURL)
	if res.status != http.StatusOK {
		h.t.Fatalf("%s 应返回 200，实际 %d：%s", what, res.status, res.summary())
	}
	return discoveryDoc{raw: decodeJSONObject(h.t, res.body, what)}
}

// --- discovery 文档读取 ---

type discoveryDoc struct {
	raw map[string]any
}

func (d discoveryDoc) has(key string) bool {
	_, ok := d.raw[key]
	return ok
}

func (d discoveryDoc) str(key string) string {
	v, ok := d.raw[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

func (d discoveryDoc) boolField(key string) (value bool, present bool) {
	v, ok := d.raw[key]
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	if !ok {
		return false, true
	}
	return b, true
}

func (d discoveryDoc) stringList(key string) []string {
	v, ok := d.raw[key]
	if !ok {
		return nil
	}
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// diffJSON 返回两个 JSON 对象之间字段级差异（用于两份 discovery 必须同源的断言）。
func diffJSON(a, b map[string]any) []string {
	seen := map[string]bool{}
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range b {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var diffs []string
	for _, k := range keys {
		av, aok := a[k]
		bv, bok := b[k]
		switch {
		case !aok:
			diffs = append(diffs, fmt.Sprintf("字段 %q 只出现在第二份文档：%v", k, bv))
		case !bok:
			diffs = append(diffs, fmt.Sprintf("字段 %q 只出现在第一份文档：%v", k, av))
		case !reflect.DeepEqual(av, bv):
			diffs = append(diffs, fmt.Sprintf("字段 %q 不一致：oidc=%v rfc8414=%v", k, av, bv))
		}
	}
	return diffs
}

// --- 断言辅助 ---

func requireEqual(t *testing.T, label, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q，期望 %q", label, got, want)
	}
}

func requireContains(t *testing.T, label string, list []string, want ...string) {
	t.Helper()
	set := map[string]bool{}
	for _, s := range list {
		set[s] = true
	}
	for _, w := range want {
		if !set[w] {
			t.Errorf("%s 缺少 %q；实际 %v", label, w, list)
		}
	}
}

func requireRedirect(t *testing.T, res *httpResponse, what string) *url.URL {
	t.Helper()
	switch res.status {
	case http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		t.Fatalf("%s 期望 3xx 重定向，实际 %d：%s", what, res.status, res.summary())
	}
	loc := res.location()
	if loc == "" {
		t.Fatalf("%s 返回 %d 但没有 Location：%s", what, res.status, res.summary())
	}
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("%s 的 Location 不是合法 URL（%q）：%v", what, loc, err)
	}
	if !u.IsAbs() {
		base, err := url.Parse(res.url)
		if err == nil {
			u = base.ResolveReference(u)
		}
	}
	return u
}

// --- JWT（只解包，不验签；验签策略断言属 sdk/rp Owner D 的 Go 单测） ---

type jwtParts struct {
	header       map[string]any
	claims       map[string]any
	signingInput string
	signature    string
}

func decodeJWT(t *testing.T, raw string) jwtParts {
	t.Helper()
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		t.Fatalf("不是紧凑 JWS（三段）：%q", truncate(raw, 80))
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("JWT header base64url 解码失败：%v", err)
	}
	claimsRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("JWT claims base64url 解码失败：%v", err)
	}
	return jwtParts{
		header:       decodeJSONObject(t, hdrRaw, "JWT header"),
		claims:       decodeJSONObject(t, claimsRaw, "JWT claims"),
		signingInput: parts[0] + "." + parts[1],
		signature:    parts[2],
	}
}

func claimString(t *testing.T, claims map[string]any, key string) string {
	t.Helper()
	v, ok := claims[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("claim %q 应为字符串，实际 %T %v", key, v, v)
	}
	return s
}

func claimAudience(t *testing.T, claims map[string]any) []string {
	t.Helper()
	v, ok := claims["aud"]
	if !ok {
		return nil
	}
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			s, ok := item.(string)
			if !ok {
				t.Fatalf("aud 数组元素应为字符串：%v", item)
			}
			out = append(out, s)
		}
		return out
	default:
		t.Fatalf("aud 应为字符串或字符串数组，实际 %T %v", v, v)
		return nil
	}
}

func claimNumber(t *testing.T, claims map[string]any, key string) float64 {
	t.Helper()
	v, ok := claims[key]
	if !ok {
		t.Fatalf("claims 缺少 %q：%v", key, claims)
	}
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			t.Fatalf("claim %q 不是数字：%v", key, err)
		}
		return f
	case float64:
		return x
	default:
		t.Fatalf("claim %q 应为数字，实际 %T %v", key, v, v)
		return 0
	}
}

// --- 其它 ---

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envTrim(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func mustEnv(t *testing.T, key, hint string) string {
	t.Helper()
	v := envTrim(key)
	if v == "" {
		t.Skipf("%s 未设置：%s", key, hint)
	}
	return v
}

func mustEnvOrSkip(t *testing.T, keys []string, hint string) map[string]string {
	t.Helper()
	out := make(map[string]string, len(keys))
	var missing []string
	for _, k := range keys {
		if v := envTrim(k); v != "" {
			out[k] = v
		} else {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		t.Skipf("缺少环境变量 %s：%s", strings.Join(missing, ", "), hint)
	}
	return out
}

func randomToken(t *testing.T, nBytes int) string {
	t.Helper()
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("读取随机数失败：%v", err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceS256(t *testing.T, verifier string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// containsFold 用于「不会出现平台 issuer」这类子串检查。
func containsFold(s, sub string) bool {
	if sub == "" {
		return false
	}
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// hasValueContaining 查找任意字符串值/嵌套值里是否包含 substr（用于检查元数据没有泄漏旧路径）。
func hasValueContaining(v any, sub string) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, sub)
	case []any:
		for _, item := range x {
			if hasValueContaining(item, sub) {
				return true
			}
		}
	case map[string]any:
		for _, item := range x {
			if hasValueContaining(item, sub) {
				return true
			}
		}
	}
	return false
}
