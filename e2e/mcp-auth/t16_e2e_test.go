package mcpverify

// T16 真实 gateway 端到端：夹具创建 + 资源授权全链路（authorize → consent → token → refresh → revoke）。
//
// 两个 env-gated 测试（默认 skip；由 .dsh/tmp/mcp-verify-t16 的编排脚本显式打开）：
//   - TestT16_SetupFixtures（MCP_VERIFY_T16_SETUP=1）：经平台/租户管理 API 创建
//     单租户 admin + 租户自有 app + 预注册 public client + 资源 A/B + scope + 应用准入，
//     并经 docker exec SQL seed 两个 `iam_domain`（用于 T14 精确 audience host 自动 verified）。
//     产出 env 文件（MCP_VERIFY_T16_ENV_OUT），供后续测试 source。
//   - TestT16_ResourceProfileEndToEnd（MCP_VERIFY_T16_FLOW=1）：真实登录拿 SSO cookie →
//     authorize(resource=A) → 302 consent_token → GET 上下文 → POST approve → code+iss →
//     /oidc/oauth/token 换码 → claims → refresh → 旧 refresh/撤销 → A→B 拒绝 → 重新同意。
//
// 依赖 gateway config：oidc.resourceProfileEnabled=true、默认 FrontendLoginURL（consent 302 到
// {frontendLoginURL}/consent?consent_token=...）。不写生产实现、不放宽既有断言。

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const (
	envT16Setup       = "MCP_VERIFY_T16_SETUP"
	envT16Flow        = "MCP_VERIFY_T16_FLOW"
	envT16AdminUser   = "MCP_VERIFY_T16_ADMIN_USERNAME"
	envT16AdminPass   = "MCP_VERIFY_T16_ADMIN_PASSWORD"
	envT16PG          = "MCP_VERIFY_T16_PG_CONTAINER"
	envT16EnvOut      = "MCP_VERIFY_T16_ENV_OUT"
	envT16TenantUser  = "MCP_VERIFY_T16_TENANT_USERNAME"
	envT16TenantPass  = "MCP_VERIFY_T16_TENANT_PASSWORD"
	envT16TenantID    = "MCP_VERIFY_T16_TENANT_ID"
	envT16ConsentOrig = "MCP_VERIFY_T16_CONSENT_ORIGIN"

	t16NewPassword = "McpUser@12345"
)

// letterSuffix 生成仅小写字母的随机后缀：client code 受 ClientCodePattern（^[a-z][a-z_]*$）
// 约束不能含数字；同时让重复执行 setup 时 app code / audience / client code 不冲突。
func letterSuffix(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand: %v", err)
	}
	out := make([]byte, n)
	for i := range b {
		out[i] = 'a' + b[i]%26
	}
	return string(out)
}

func newUUID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// apiEnvelope 是 gincontext 业务信封（HTTP 200 + code；失败 code != 0）。
type apiEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (h *harness) api(method, path, bearer string, payload any) (*httpResponse, apiEnvelope) {
	h.t.Helper()
	var raw []byte
	if payload != nil {
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			h.t.Fatalf("marshal %s %s: %v", method, path, err)
		}
	}
	headers := map[string]string{"Accept": "application/json"}
	if bearer != "" {
		headers["Authorization"] = "Bearer " + bearer
	}
	if payload != nil {
		headers["Content-Type"] = "application/json"
	}
	res := h.request(h.client, method, h.origin(path), raw, headers)
	var env apiEnvelope
	if len(res.body) > 0 {
		_ = json.Unmarshal(res.body, &env)
	}
	return res, env
}

func (h *harness) apiOK(method, path, bearer string, payload any) json.RawMessage {
	h.t.Helper()
	res, env := h.api(method, path, bearer, payload)
	if res.status != http.StatusOK {
		h.t.Fatalf("%s %s: HTTP %d（期望 200）body=%s", method, path, res.status, truncate(string(res.body), 600))
	}
	if env.Code != 0 {
		h.t.Fatalf("%s %s: 业务失败 code=%d msg=%q body=%s", method, path, env.Code, env.Msg, truncate(string(res.body), 600))
	}
	return env.Data
}

func (h *harness) apiDataMap(method, path, bearer string, payload any) map[string]any {
	h.t.Helper()
	raw := h.apiOK(method, path, bearer, payload)
	var m map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil {
			h.t.Fatalf("%s %s: data 不是 JSON 对象：%v raw=%s", method, path, err, truncate(string(raw), 300))
		}
	}
	return m
}

func dataString(t *testing.T, m map[string]any, key string) string {
	t.Helper()
	v, _ := m[key].(string)
	if v == "" {
		t.Fatalf("响应 data 缺少非空 %q：%v", key, m)
	}
	return v
}

// loginAndAuthorizeSession 走旧 OIDC 授权码 + PKCE 登录流程（也用于给资源 profile 建立 SSO 会话）。
// 返回：持有 SSO cookie 的 client、最终 redirect_uri URL（含 code/state）、PKCE verifier。
func loginAndAuthorizeSession(t *testing.T, h *harness, clientID, redirectURI, scope, username, password, tenantID string) (*http.Client, *url.URL, string) {
	t.Helper()
	client := h.newSessionClient()
	verifier := randomToken(t, 32)
	state := randomToken(t, 12)
	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {scope},
		"state":                 {state},
		"code_challenge":        {pkceS256(t, verifier)},
		"code_challenge_method": {"S256"},
	}
	res := h.request(client, http.MethodGet, h.protocol("/authorize")+"?"+q.Encode(), nil, nil)
	loc := requireRedirect(t, res, "GET /oidc/authorize")
	if redirectTargetMatches(loc, redirectURI) {
		return client, loc, verifier
	}
	authRequestID := loc.Query().Get("authRequestID")
	if authRequestID == "" {
		t.Fatalf("authorize 没有跳登录页（Location 缺 authRequestID）：%s", res.summary())
	}
	lr := h.postJSON(client, h.protocol("/login"), map[string]string{
		"authRequestID": authRequestID,
		"identifier":    username,
		"password":      password,
	}, nil)
	env := parseLoginEnvelope(t, lr)
	if env.Data.RequiresPasswordChange {
		t.Fatalf("账号 %q 仍处于首次登录强制改密状态", username)
	}
	if env.Data.RequiresTenantSelection {
		tid := tenantID
		if tid == "" && len(env.Data.Tenants) > 0 {
			tid = env.Data.Tenants[0].TenantID
		}
		if tid == "" {
			t.Fatalf("登录要求选租户但没有租户/未提供 MCP_VERIFY_T16_TENANT_ID：%s", truncate(string(lr.body), 400))
		}
		sr := h.postJSON(client, h.protocol("/login/selectTenant"), map[string]string{
			"authRequestID": authRequestID,
			"tenantID":      tid,
		}, nil)
		env = parseLoginEnvelope(t, sr)
	}
	cur := env.Data.ContinueURL
	if cur == "" {
		t.Fatalf("登录响应缺少 continueURL：%s", truncate(string(lr.body), 400))
	}
	for hop := 0; hop < 6; hop++ {
		u, err := url.Parse(cur)
		if err != nil {
			t.Fatalf("continueURL 非法（%q）：%v", cur, err)
		}
		if !u.IsAbs() {
			base, _ := url.Parse(h.baseURL)
			cur = base.ResolveReference(u).String()
		}
		r := h.request(client, http.MethodGet, cur, nil, nil)
		if !isRedirectStatus(r.status) {
			t.Fatalf("登录后的授权回调不是重定向（hop=%d, url=%s）：%s", hop, cur, r.summary())
		}
		next := requireRedirect(t, r, "登录后的授权回调")
		if redirectTargetMatches(next, redirectURI) {
			return client, next, verifier
		}
		if strings.Contains(next.Path, "/login") || strings.Contains(next.Path, "/sso-login") {
			t.Fatalf("登录态未建立：授权回调又跳回登录路径 %q", next.String())
		}
		cur = next.String()
	}
	t.Fatalf("登录后的重定向链未回到 redirect_uri %q", redirectURI)
	return nil, nil, verifier
}

func accessTokenViaLogin(t *testing.T, h *harness, clientID, redirectURI, scope, username, password, tenantID string) (string, *http.Client, *url.URL) {
	t.Helper()
	client, final, verifier := loginAndAuthorizeSession(t, h, clientID, redirectURI, scope, username, password, tenantID)
	q := final.Query()
	if e := q.Get("error"); e != "" {
		t.Fatalf("登录授权失败：error=%q desc=%q Location=%s", e, q.Get("error_description"), final.String())
	}
	code := q.Get("code")
	if code == "" {
		t.Fatalf("登录授权回调缺 code：%s", final.String())
	}
	body := exchangeAuthorizationCode(t, h, clientID, redirectURI, code, verifier)
	tok, _ := body["access_token"].(string)
	if tok == "" {
		t.Fatalf("换码响应缺 access_token：%v", sortedKeys(tokenBodyAsMap(body)))
	}
	return tok, client, final
}

func tokenBodyAsMap(m map[string]any) map[string]any { return m }

// TestT16_SetupFixtures 创建 T16 所需的最小夹具（单租户用户；A2 的多租户登录缺口另记 [待核实]）。
//
// 产出 env（写 MCP_VERIFY_T16_ENV_OUT）：租户/用户/凭据、app、client、资源 A/B、scope、ID。
func TestT16_SetupFixtures(t *testing.T) {
	if envTrim(envT16Setup) != "1" {
		t.Skip("MCP_VERIFY_T16_SETUP!=1：夹具创建默认跳过（由 T16 编排脚本显式开启）")
	}
	h := newHarness(t)
	// /v1/tenant/* 路由组的 aud 收紧是 tenant_admin_web；网关 hostresolve 按 Host 取 binding 的
	// audience，因此租户管理 API 必须用 Host=localhost:4002（install 为租户控制台 seed 的绑定，
	// 见 iam_console_binding），否则同一 token 会被 "bad audience" 401。
	hTenant := newHarnessFor(t, h.baseURL, h.issuer, "localhost:4002")
	adminUser := mustEnv(t, envT16AdminUser, "平台 admin 用户名（/install/initialize 时的 admin）")
	adminPass := mustEnv(t, envT16AdminPass, "平台 admin 口令")
	pgContainer := mustEnv(t, envT16PG, "隔离 PG 容器名（用于 seed iam_domain 测试行）")
	envOut := mustEnv(t, envT16EnvOut, "夹具 env 输出文件路径（如 .dsh/tmp/mcp-verify-t16/fixture.env）")

	// 1) 平台 admin token（platform_admin_web）
	adminToken, _, _ := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", adminUser, adminPass, "")
	t.Logf("platform admin token acquired")

	// 2) 创建租户 A（单租户 admin 用户 mcp_t16_user，临时密码）
	tenantName := "MCP T16 Tenant A"
	suffix := letterSuffix(t, 8)
	tenantUser := "mcp_t16_user_" + suffix
	tenantEmail := "mcp_t16_" + suffix + "@example.test"
	appCode := "mcp_t16_app_" + suffix
	clientCode := "mcp_verify_client_" + suffix
	hostA := "mcp-a-" + suffix + ".example.test"
	hostB := "mcp-b-" + suffix + ".example.test"
	tenantData := h.apiDataMap(http.MethodPost, "/v1/platform/tenants", adminToken, map[string]any{
		"name":          tenantName,
		"type":          "customer",
		"isolationMode": "shared",
		"status":        "active",
		"admin": map[string]any{
			"name":         "MCP T16 User",
			"username":     tenantUser,
			"primaryEmail": tenantEmail,
		},
	})
	tenantID := dataString(t, tenantData, "tenantID")
	adminUserID := dataString(t, tenantData, "adminUserID")
	tempPass, _ := tenantData["adminInitialPassword"].(string)
	if tempPass == "" {
		t.Fatalf("创建租户未返回 adminInitialPassword（delivered=true 走投递通道时无法在此夹具继续）：%v", tenantData)
	}
	t.Logf("tenant created: tenantID=%s adminUserID=%s", tenantID, adminUserID)

	// 3) 租户自有应用（绑定资源的 app）
	appData := h.apiDataMap(http.MethodPost, "/v1/platform/applications", adminToken, map[string]any{
		"code":          appCode,
		"name":          "MCP T16 App",
		"description":   "T16 fixture app",
		"ownerType":     "tenant",
		"ownerTenantID": tenantID,
	})
	appID := dataString(t, appData, "appID")
	t.Logf("app created: appID=%s", appID)
	// 确认应用成为 enable（创建默认应为 enable；如不是则显式启用）
	if det := h.apiDataMap(http.MethodGet, "/v1/platform/applications/"+appID, adminToken, nil); det["status"] != "enable" {
		h.apiOK(http.MethodPut, "/v1/platform/applications/"+appID, adminToken, map[string]any{"status": "enable"})
		t.Logf("app status was %v → enabled", det["status"])
	}

	// 4) 租户应用订阅（iam_tenant_application：CheckUsable 的订阅上界）
	h.apiOK(http.MethodPost, "/v1/platform/tenant-applications", adminToken, map[string]any{
		"tenantID": tenantID,
		"appID":    appID,
		"status":   "enable",
	})
	t.Logf("tenant_application subscribed")

	// 5) 预注册 public client（S256、loopback redirect、allowResourceAuthorization=enable）
	clientRedirect := "http://127.0.0.1:18765/callback"
	clientData := h.apiDataMap(http.MethodPost, "/v1/platform/application-clients", adminToken, map[string]any{
		"appID":                      appID,
		"code":                       clientCode,
		"name":                       "MCP Verify Client",
		"redirectURIs":               []string{clientRedirect},
		"grantTypes":                 []string{"authorization_code", "refresh_token"},
		"responseTypes":              []string{"code"},
		"tokenEndpointAuthMethod":    "none",
		"requirePKCE":                "enable",
		"allowResourceAuthorization": "enable",
		"accessTokenTTL":             900,
		"refreshTokenTTL":            2592000,
	})
	clientRowID := dataString(t, clientData, "applicationClientID")
	t.Logf("client created: applicationClientID=%s code=%s", clientRowID, clientCode)

	// 6) T14：给租户 A seed 两个精确域名（iam_domain active）→ audience host 命中后自动 verified。
	//    这是测试夹具（真实域名控制权验证不在本地环境范围）；等价于 T14 精确 host 命中分支。
	seedDomain := func(host string) {
		sql := fmt.Sprintf("INSERT INTO iam_domain (id, created_at, updated_at, tenant_id, domain, domain_role, domain_usage, target_domain_id, status, verification_method) VALUES ('%s', now(), now(), '%s', '%s', 'discovery', 'email', '', 'active', 'manual');",
			newUUID(t), tenantID, host)
		cmd := exec.Command("docker", "exec", "-i", pgContainer, "psql", "-U", "postgres", "-d", "iam", "-c", sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("seed iam_domain %q via docker exec 失败：%v\n%s", host, err, string(out))
		}
	}
	seedDomain(hostA)
	seedDomain(hostB)
	t.Logf("seeded iam_domain rows (%s, %s) for T14 exact-host verification", hostA, hostB)

	// 7) 改租户 admin 的临时密码（POST /oidc/login → requiresPasswordChange → changePassword）
	changeClient := h.newSessionClient()
	cv := randomToken(t, 32)
	authReq := url.Values{
		"client_id":             {"tenant_admin_web"},
		"redirect_uri":          {"http://localhost:4002/auth/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid"},
		"state":                 {randomToken(t, 8)},
		"code_challenge":        {pkceS256(t, cv)},
		"code_challenge_method": {"S256"},
	}
	res := h.request(changeClient, http.MethodGet, h.protocol("/authorize")+"?"+authReq.Encode(), nil, nil)
	loc := requireRedirect(t, res, "temp-password authorize")
	arID := loc.Query().Get("authRequestID")
	if arID == "" {
		t.Fatalf("temp-password 登录未拿到 authRequestID：%s", res.summary())
	}
	lr := h.postJSON(changeClient, h.protocol("/login"), map[string]string{
		"authRequestID": arID, "identifier": tenantUser, "password": tempPass,
	}, nil)
	lenv := parseLoginEnvelope(t, lr)
	if !lenv.Data.RequiresPasswordChange {
		t.Fatalf("临时密码登录后 requiresPasswordChange 应为 true：%s", truncate(string(lr.body), 300))
	}
	h.postJSON(changeClient, h.protocol("/login/changePassword"), map[string]string{
		"authRequestID": arID, "currentPassword": tempPass, "newPassword": t16NewPassword,
	}, nil)
	// changePassword 的业务失败会返回 HTTP 200 + code!=0，这里再用正常登录验证是否改密成功。
	_ = h.apiDataMap // keep helper referenced
	t.Logf("tenant admin password changed")

	// 8) 用新密码登录拿 tenant admin access token（aud=tenant_admin_web，供 /v1/tenant/* 管理 API）
	tenantToken, _, _ := accessTokenViaLogin(t, h, "tenant_admin_web", "http://localhost:4002/auth/callback", "openid", tenantUser, t16NewPassword, tenantID)
	t.Logf("tenant admin token acquired (aud=tenant_admin_web)")

	// 9) 租户 A 管理员建资源 A/B（audience 精确命中已 seed 域名 → T14 自动 verified）
	createResource := func(name, audience string) string {
		data := hTenant.apiDataMap(http.MethodPost, "/v1/tenant/mcp-resources", tenantToken, map[string]any{
			"name":        name,
			"audience":    audience,
			"appID":       appID,
			"description": name + " (T16 fixture)",
		})
		rid := dataString(t, data, "resourceID")
		det := hTenant.apiDataMap(http.MethodGet, "/v1/tenant/mcp-resources/"+rid, tenantToken, nil)
		vs, _ := det["verificationStatus"].(string)
		if vs != "verified" {
			t.Fatalf("资源 %s 未自动 verified（verificationStatus=%q）：%v；T14 精确 host 命中分支可能未生效", name, vs, det)
		}
		// create 初始 disable → 显式启用
		hTenant.apiOK(http.MethodPatch, "/v1/tenant/mcp-resources/"+rid+"/status", tenantToken, map[string]any{"status": "enable"})
		return rid
	}
	resourceA := "https://" + hostA + "/mcp"
	resourceB := "https://" + hostB + "/mcp"
	resourceIDA := createResource("MCP Resource A", resourceA)
	resourceIDB := createResource("MCP Resource B", resourceB)
	t.Logf("resources created: A=%s (%s) B=%s (%s)", resourceIDA, resourceA, resourceIDB, resourceB)

	// 10) scope：A: mcp:read + mcp:write；B: mcp:read
	createScope := func(resourceID, code, name string) {
		hTenant.apiOK(http.MethodPost, "/v1/tenant/mcp-resources/"+resourceID+"/scopes", tenantToken, map[string]any{
			"code": code, "name": name, "description": name + " (T16 fixture)",
		})
	}
	createScope(resourceIDA, "mcp:read", "Read resource")
	createScope(resourceIDA, "mcp:write", "Write resource")
	createScope(resourceIDB, "mcp:read", "Read resource")
	t.Logf("scopes created")

	// 11) 用户应用准入（iam_user_application，CheckUsable 第三段）：给租户 admin 成员 appID 准入。
	//     PUT 的 appIDs 是「准入全集」；必须保留管理员既有的内置控制台准入，否则会触发
	//     「撤销最后一个内置管理员」保护（100787）。先读现有清单，把 Granted 的 app 全带上再加 appID。
	listRaw := hTenant.apiOK(http.MethodGet, "/v1/tenant/users/"+adminUserID+"/applications", tenantToken, nil)
	var accessList struct {
		List []struct {
			AppID   string `json:"appID"`
			Granted bool   `json:"granted"`
		} `json:"list"`
	}
	_ = json.Unmarshal(listRaw, &accessList)
	appIDs := make([]string, 0, len(accessList.List)+1)
	have := false
	for _, it := range accessList.List {
		if it.Granted {
			appIDs = append(appIDs, it.AppID)
			if it.AppID == appID {
				have = true
			}
		}
	}
	if !have {
		appIDs = append(appIDs, appID)
	}
	hTenant.apiOK(http.MethodPut, "/v1/tenant/users/"+adminUserID+"/applications", tenantToken, map[string]any{
		"appIDs": appIDs,
	})
	t.Logf("user_application granted: userID=%s appID=%s (appIDs=%v)", adminUserID, appID, appIDs)

	// 12) 写 env 文件（供后续 flow/full-suite；含测试口令，只写 .dsh/tmp）
	envContent := strings.Join([]string{
		"MCP_VERIFY_T16_TENANT_ID=" + tenantID,
		"MCP_VERIFY_T16_TENANT_USERNAME=" + tenantUser,
		"MCP_VERIFY_T16_TENANT_PASSWORD=" + t16NewPassword,
		"MCP_VERIFY_T16_ADMIN_USER_ID=" + adminUserID,
		"MCP_VERIFY_T16_APP_ID=" + appID,
		"MCP_VERIFY_T16_CLIENT_ROW_ID=" + clientRowID,
		"MCP_VERIFY_RESOURCE=" + resourceA,
		"MCP_VERIFY_RESOURCE_B=" + resourceB,
		"MCP_VERIFY_RESOURCE_SCOPE=mcp:read",
		"MCP_VERIFY_RESOURCE_CLIENT_ID=" + clientCode,
		"MCP_VERIFY_RESOURCE_REDIRECT_URI=" + clientRedirect,
	}, "\n") + "\n"
	if err := os.WriteFile(envOut, []byte(envContent), 0o600); err != nil {
		t.Fatalf("写 fixture env 失败：%v", err)
	}
	t.Logf("fixture env written: %s", envOut)
}

// --- 资源 profile 流程辅助 ---

func startResourceConsent(t *testing.T, h *harness, session *http.Client, clientID, redirectURI, scope, resource string) (consentToken string, redirect *url.URL, state, verifier string) {
	t.Helper()
	verifier = randomToken(t, 32)
	state = randomToken(t, 12)
	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {scope},
		"resource":              {resource},
		"state":                 {state},
		"code_challenge":        {pkceS256(t, verifier)},
		"code_challenge_method": {"S256"},
	}
	res := h.request(session, http.MethodGet, h.protocol("/authorize")+"?"+q.Encode(), nil, nil)
	loc := requireRedirect(t, res, "资源 profile authorize（应 302 到 consent 页面）")
	if redirectTargetMatches(loc, redirectURI) {
		t.Fatalf("资源 authorize 直接回调到 redirect_uri（未进 consent）：%s", loc.String())
	}
	token := loc.Query().Get("consent_token")
	if token == "" {
		t.Fatalf("资源 authorize 302 缺少 consent_token：Location=%s（期望 {frontendLoginURL}/login/consent?consent_token=...）", loc.String())
	}
	t.Logf("resource authorize → consent page: %s?consent_token=<redacted>", loc.Scheme+"://"+loc.Host+loc.Path)
	return token, loc, state, verifier
}

func consentGetContext(t *testing.T, h *harness, session *http.Client, consentToken string) map[string]any {
	t.Helper()
	res := h.request(session, http.MethodGet, h.origin("/oauth/resource/consent?consent_token="+url.QueryEscape(consentToken)), nil, nil)
	if res.status != http.StatusOK {
		t.Fatalf("GET /oauth/resource/consent 期望 200，实际 %d：%s", res.status, res.summary())
	}
	body := decodeJSONObject(t, res.body, "consent context")
	if e, ok := body["error"]; ok {
		t.Fatalf("consent context 返回 error=%v：%s", e, truncate(string(res.body), 400))
	}
	return body
}

func approveConsent(t *testing.T, h *harness, session *http.Client, consentToken, origin string) *url.URL {
	t.Helper()
	headers := map[string]string{"Origin": origin}
	payload := map[string]any{"consentToken": consentToken, "decision": "approve"}
	res := h.postJSON(session, h.origin("/oauth/resource/consent"), payload, headers)
	if res.status != http.StatusOK {
		t.Fatalf("POST /oauth/resource/consent approve 期望 200，实际 %d：%s", res.status, res.summary())
	}
	body := decodeJSONObject(t, res.body, "consent approve 响应")
	if e, ok := body["error"]; ok {
		t.Fatalf("consent approve 失败 error=%v desc=%v", e, body["error_description"])
	}
	cont, _ := body["continueURL"].(string)
	if cont == "" {
		t.Fatalf("consent approve 响应缺 continueURL：%v", body)
	}
	u, err := url.Parse(cont)
	if err != nil {
		t.Fatalf("continueURL 非法（%q）：%v", cont, err)
	}
	return u
}

func exchangeResourceCode(t *testing.T, h *harness, clientID, redirectURI, code, verifier, resource string) (map[string]any, int) {
	t.Helper()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
		"resource":      {resource},
	}
	res := h.request(h.client, http.MethodPost, h.protocol("/oauth/token"), []byte(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	body := decodeJSONObject(t, res.body, "resource token 响应")
	return body, res.status
}

func refreshResourceToken(t *testing.T, h *harness, clientID, refreshToken, resource string) (map[string]any, int) {
	t.Helper()
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {refreshToken},
		"resource":      {resource},
	}
	res := h.request(h.client, http.MethodPost, h.protocol("/oauth/token"), []byte(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	body := decodeJSONObject(t, res.body, "refresh token 响应")
	return body, res.status
}

func requireOAuthError(t *testing.T, label string, body map[string]any, status int, wantErr string) {
	t.Helper()
	got, _ := body["error"].(string)
	if got == "" {
		t.Fatalf("%s 期望 error=%q，实际 HTTP %d 无 error：%v", label, wantErr, status, body)
	}
	if wantErr != "" && got != wantErr {
		t.Fatalf("%s error=%q，期望 %q（HTTP %d）：%v", label, got, wantErr, status, body)
	}
	t.Logf("%s → error=%s（HTTP %d）", label, got, status)
}

// TestT16_ResourceProfileEndToEnd 真实端到端：登录 → authorize(resource) → consent → token → refresh →
// 撤销（个人中心 grant 撤销）→ 重新同意；并验证 A→B 拒绝（code 与 refresh）。断言与 T4/T11 骨架一致，不放宽。
func TestT16_ResourceProfileEndToEnd(t *testing.T) {
	if envTrim(envT16Flow) != "1" {
		t.Skip("MCP_VERIFY_T16_FLOW!=1：资源 profile 端到端默认跳过（由 T16 编排脚本显式开启）")
	}
	h := newHarness(t)
	username := mustEnv(t, envT16TenantUser, "T16 夹具的租户 admin 用户名（写 fixture.env）")
	password := mustEnv(t, envT16TenantPass, "T16 夹具的租户 admin 口令（写 fixture.env）")
	tenantID := mustEnv(t, envT16TenantID, "T16 夹具的租户 id")
	resourceA := mustEnv(t, envResource, "资源 A 规范 URI")
	resourceB := mustEnv(t, "MCP_VERIFY_RESOURCE_B", "资源 B 规范 URI（A→B 负例）")
	clientID := mustEnv(t, envResourceClientID, "预注册 public client 的 client_id")
	redirectURI := mustEnv(t, envResourceRedirect, "该 client 登记的 redirect_uri")
	scope := envOr(envResourceScope, "mcp:read")
	consentOrigin := envOr(envT16ConsentOrig, "http://localhost:4000")
	// 刷新令牌需要标准 offline_access（资源 scope 目录之外的标准例外，见 oauthas.admission）；
	// 仅请求 mcp:read 时 token 响应只发 access_token。
	authScope := scope
	if !strings.Contains(" "+authScope+" ", " offline_access ") {
		authScope += " offline_access"
	}

	// 1) 真实登录（旧 OIDC）+ SSO cookie client + 用户 access token（用于 /v1/auth/me/oauth-grants）
	userToken, session, final := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", username, password, tenantID)
	_ = final
	t.Logf("SSO login ok (tenant admin %s); user access token acquired", username)

	// 2) 资源 authorize → 302 consent_page?consent_token=...
	consentToken, _, state, verifier := startResourceConsent(t, h, session, clientID, redirectURI, authScope, resourceA)

	// 3) GET 同意上下文（JSON API；不消费 token）
	ctxBody := consentGetContext(t, h, session, consentToken)
	if got := ctxBody["resourceURI"]; got != resourceA {
		t.Errorf("consent context resourceURI = %v，期望 %s", got, resourceA)
	}
	if got := ctxBody["consentToken"]; got != consentToken {
		t.Errorf("consent context consentToken 与 query 不一致")
	}
	if got := ctxBody["personID"]; got == "" || got == nil {
		t.Errorf("consent context 缺 personID")
	}
	scopesAny, _ := ctxBody["scopes"].([]any)
	if len(scopesAny) == 0 {
		t.Errorf("consent context scopes 为空")
	}
	t.Logf("consent context: client=%v resource=%v scopes=%d mode=%v", ctxBody["clientID"], ctxBody["resourceURI"], len(scopesAny), ctxBody["mode"])

	// 4) POST approve → continueURL（code + state + iss）
	cont := approveConsent(t, h, session, consentToken, consentOrigin)
	q := cont.Query()
	if q.Get("error") != "" {
		t.Fatalf("consent approve 后 continueURL 带 error=%q desc=%q：%s", q.Get("error"), q.Get("error_description"), cont.String())
	}
	if got := q.Get("iss"); got != h.issuer {
		t.Errorf("资源授权响应 iss = %q，期望平台 issuer %q", got, h.issuer)
	}
	if got := q.Get("state"); got != state {
		t.Errorf("资源授权响应 state = %q，期望 %q", got, state)
	}
	code := q.Get("code")
	if code == "" {
		t.Fatalf("同意后 continueURL 缺 code：%s", cont.String())
	}

	// 5) A→B 负例（code 换码带 resource=B）：期望 invalid_target，且不签发 token
	bodyWrong, statusWrong := exchangeResourceCode(t, h, clientID, redirectURI, code, verifier, resourceB)
	requireOAuthError(t, "A→B code 换码", bodyWrong, statusWrong, "invalid_target")

	// 6) 正常换码（resource=A）
	body, status := exchangeResourceCode(t, h, clientID, redirectURI, code, verifier, resourceA)
	if status != http.StatusOK || body["error"] != nil {
		t.Fatalf("授权码换资源 token 失败：HTTP %d body=%v", status, body)
	}
	accessToken, _ := body["access_token"].(string)
	refreshToken, _ := body["refresh_token"].(string)
	if accessToken == "" || refreshToken == "" {
		t.Fatalf("token 响应缺 access_token/refresh_token：%v", sortedKeys(body))
	}
	if _, hasID := body["id_token"]; hasID {
		t.Errorf("资源 profile 不应返回 id_token（同请求多受众本期不支持）：%v", sortedKeys(body))
	}
	t.Logf("resource token issued: token_type=%v expires_in=%v", body["token_type"], body["expires_in"])
	if out := envTrim("MCP_VERIFY_T16_FLOW_ENV_OUT"); out != "" {
		// 只写 .dsh/tmp 的夹具 env：供 TestV3_*/TestV4_* claims 用例读取（这些用例只解包 claims，不要求 token 仍在线）。
		content := "MCP_VERIFY_RESOURCE_ACCESS_TOKEN=" + accessToken + "\n" +
			"MCP_VERIFY_RESOURCE_REFRESH_TOKEN=" + refreshToken + "\n" +
			"MCP_VERIFY_RESOURCE=" + resourceA + "\n"
		if err := os.WriteFile(out, []byte(content), 0o600); err != nil {
			t.Fatalf("写 flow env 失败：%v", err)
		}
	}

	// 7) claims：typ=at+jwt / token_profile / aud 唯一 A / iss / tenant/user / scope / TTL≤900
	parts := decodeJWT(t, accessToken)
	if typ := claimString(t, parts.header, "typ"); typ != "at+jwt" {
		t.Errorf("资源 token header typ=%q，期望 at+jwt", typ)
	}
	if tp := claimString(t, parts.claims, "token_profile"); tp != "resource_delegated" {
		t.Errorf("资源 token token_profile=%q，期望 resource_delegated", tp)
	}
	aud := claimAudience(t, parts.claims)
	if len(aud) != 1 || aud[0] != resourceA {
		t.Errorf("资源 token aud=%v，期望唯一点 [%s]", aud, resourceA)
	}
	if got := claimString(t, parts.claims, "iss"); got != h.issuer {
		t.Errorf("资源 token iss=%q，期望 %q", got, h.issuer)
	}
	if got := claimString(t, parts.claims, "tenant_id"); got != tenantID {
		t.Errorf("资源 token tenant_id=%q，期望夹具租户 %q", got, tenantID)
	}
	if got := claimString(t, parts.claims, "user_id"); got == "" {
		t.Errorf("资源 token 缺非空 user_id（租户成员）")
	}
	if got := claimString(t, parts.claims, "scope"); !strings.Contains(" "+got+" ", " "+scope+" ") {
		t.Errorf("资源 token scope=%q，未包含请求的 %q", got, scope)
	}
	iat := claimNumber(t, parts.claims, "iat")
	exp := claimNumber(t, parts.claims, "exp")
	if ttl := exp - iat; ttl <= 0 || ttl > 900 {
		t.Errorf("资源 token TTL exp-iat=%v，期望 0<TTL≤900", ttl)
	}
	if exp <= float64(time.Now().Unix()) {
		t.Errorf("资源 token 已过期 exp=%v", exp)
	}

	// 8) refresh：先试 resource=B（错误资源）→ invalid_target；再正常 refresh → 轮换
	bodyRB, statusRB := refreshResourceToken(t, h, clientID, refreshToken, resourceB)
	requireOAuthError(t, "refresh 带 resource=B", bodyRB, statusRB, "invalid_target")

	body2, status2 := refreshResourceToken(t, h, clientID, refreshToken, resourceA)
	if status2 != http.StatusOK || body2["error"] != nil {
		t.Fatalf("refresh 失败：HTTP %d body=%v", status2, body2)
	}
	access2, _ := body2["access_token"].(string)
	refresh2, _ := body2["refresh_token"].(string)
	if access2 == "" || refresh2 == "" {
		t.Fatalf("refresh 响应缺新 access_token/refresh_token：%v", sortedKeys(body2))
	}
	if refresh2 == refreshToken {
		t.Errorf("refresh 未轮换 refresh_token（新旧相同）")
	}
	if access2 == accessToken {
		t.Errorf("refresh 未签发新 access_token")
	}
	parts2 := decodeJWT(t, access2)
	if len(claimAudience(t, parts2.claims)) != 1 || claimAudience(t, parts2.claims)[0] != resourceA {
		t.Errorf("refresh 后 aud=%v，期望唯一 [%s]", claimAudience(t, parts2.claims), resourceA)
	}
	if got := claimString(t, parts2.claims, "token_profile"); got != "resource_delegated" {
		t.Errorf("refresh 后 token_profile=%q，期望 resource_delegated", got)
	}
	t.Logf("refresh rotated ok (new access + refresh)")

	// 9) 用户授权管理：GET /v1/auth/me/oauth-grants 找到 grant → 撤销
	listRes, listEnv := h.api(http.MethodGet, "/v1/auth/me/oauth-grants", userToken, nil)
	if listRes.status != http.StatusOK || listEnv.Code != 0 {
		t.Fatalf("GET /v1/auth/me/oauth-grants 失败：HTTP %d body=%s", listRes.status, truncate(string(listRes.body), 500))
	}
	var grantID string
	var listData struct {
		List []struct {
			GrantID    string `json:"grantID"`
			ResourceID string `json:"resourceID"`
			Status     string `json:"status"`
			Version    int    `json:"version"`
		} `json:"list"`
		Total int `json:"total"`
	}
	_ = json.Unmarshal(listEnv.Data, &listData)
	for _, g := range listData.List {
		if g.Status == "active" && grantID == "" {
			grantID = g.GrantID
			t.Logf("my grant: grantID=%s resourceID=%s version=%d", g.GrantID, g.ResourceID, g.Version)
		}
	}
	if grantID == "" {
		t.Fatalf("我的授权列表中没有 active grant：data=%s", truncate(string(listEnv.Data), 400))
	}

	revokeData := h.apiDataMap(http.MethodPost, "/v1/auth/me/oauth-grants/"+grantID+"/revoke", userToken, nil)
	t.Logf("grant revoked via /v1/auth/me/oauth-grants/{id}/revoke: %v", revokeData)

	// 10) 撤销后：当前 refresh 立即失败（invalid_grant）
	body3, status3 := refreshResourceToken(t, h, clientID, refresh2, resourceA)
	requireOAuthError(t, "撤销后 refresh", body3, status3, "invalid_grant")

	// 11) 撤销后再次 authorize：必须重新进同意页（不是直接给 code）
	consentToken2, _, _, verifier2 := startResourceConsent(t, h, session, clientID, redirectURI, authScope, resourceA)
	ctx2 := consentGetContext(t, h, session, consentToken2)
	if got := ctx2["mode"]; got != "first" && got != "expand" {
		// 已撤销 grant 重新同意：实现可能按 first（无 active grant）或 expand 处理；两者都接受但必须要求同意页
		t.Logf("re-consent mode=%v", got)
	}
	cont2 := approveConsent(t, h, session, consentToken2, consentOrigin)
	code2 := cont2.Query().Get("code")
	if code2 == "" {
		t.Fatalf("重新同意后 continueURL 缺 code：%s", cont2.String())
	}
	body4, status4 := exchangeResourceCode(t, h, clientID, redirectURI, code2, verifier2, resourceA)
	if status4 != http.StatusOK || body4["error"] != nil {
		t.Fatalf("重新同意后换码失败：HTTP %d body=%v", status4, body4)
	}
	t.Logf("re-consent + code exchange ok after revoke")
}

// TestT16_ConsentTokenIsolationDeep 覆盖 V13 深水（真实 gateway，非 handler 单测）：
//   - 跨站 Origin（https://evil.example）POST 被 403 拒绝，且 consentToken 未被消费（GET 仍可读）；
//   - 同一 consentToken 二次 POST（重放）→ 403 invalid_consent_token；
//   - 无会话 client 持有效 consentToken POST → 403（会话绑定生效）。
//
// 需要 T16 fixture env + 已启用 resource profile 的 gateway。
func TestT16_ConsentTokenIsolationDeep(t *testing.T) {
	if envTrim(envT16Flow) != "1" {
		t.Skip("MCP_VERIFY_T16_FLOW!=1：V13 深水默认跳过（由 T16 编排脚本显式开启）")
	}
	h := newHarness(t)
	username := mustEnv(t, envT16TenantUser, "T16 夹具租户 admin 用户名")
	password := mustEnv(t, envT16TenantPass, "T16 夹具租户 admin 口令")
	tenantID := mustEnv(t, envT16TenantID, "T16 租户 id")
	resourceB := mustEnv(t, "MCP_VERIFY_RESOURCE_B", "资源 B 规范 URI（本用例用未授权过的 B 起始）")
	clientID := mustEnv(t, envResourceClientID, "预注册 public client")
	redirectURI := mustEnv(t, envResourceRedirect, "client 的 redirect_uri")
	scope := envOr(envResourceScope, "mcp:read") + " offline_access"
	consentOrigin := envOr(envT16ConsentOrig, "http://localhost:4000")

	_, session, _ := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", username, password, tenantID)

	// 1) 拿 consentToken；跨站 Origin 提交必须 403，且 token 未被消费
	tok, _, _, _ := startResourceConsent(t, h, session, clientID, redirectURI, scope, resourceB)
	payload := map[string]any{"consentToken": tok, "decision": "approve"}
	res := h.postJSON(session, h.origin("/oauth/resource/consent"), payload, map[string]string{"Origin": "https://evil.example"})
	if res.status != http.StatusForbidden {
		t.Fatalf("跨站 Origin POST 期望 403，实际 %d：%s", res.status, truncate(string(res.body), 400))
	}
	t.Logf("cross-site Origin POST → 403（拒绝）")
	if ctx := consentGetContext(t, h, session, tok); ctx["consentToken"] != tok {
		t.Errorf("跨站 Origin 被拒后 consentToken 不应被消费；GET 返回 consentToken=%v", ctx["consentToken"])
	}

	// 2) 同源 Origin 正常 approve → 200 + continueURL
	cont := approveConsent(t, h, session, tok, consentOrigin)
	if cont.Query().Get("error") != "" {
		t.Fatalf("正常 approve 后 continueURL 带 error=%q：%s", cont.Query().Get("error"), cont.String())
	}
	if cont.Query().Get("code") == "" {
		t.Fatalf("正常 approve 后 continueURL 缺 code：%s", cont.String())
	}
	t.Logf("same-origin approve → code issued")

	// 3) 重放同一 consentToken → 403 invalid_consent_token
	replay := h.postJSON(session, h.origin("/oauth/resource/consent"), payload, map[string]string{"Origin": consentOrigin})
	if replay.status != http.StatusForbidden {
		t.Fatalf("consentToken 重放期望 403，实际 %d：%s", replay.status, truncate(string(replay.body), 400))
	}
	rb := decodeJSONObject(t, replay.body, "consent replay 响应")
	if e, _ := rb["error"].(string); e != "invalid_consent_token" {
		t.Errorf("consentToken 重放 error=%q，期望 invalid_consent_token", e)
	}
	t.Logf("consentToken replay → 403 error=invalid_consent_token")

	// 4) 新 consentToken（资源 B 已有 active grant，expend mode），用无会话 client 提交 → 403
	tok2, _, _, _ := startResourceConsent(t, h, session, clientID, redirectURI, scope, resourceB)
	anon := h.newSessionClient()
	anonRes := h.postJSON(anon, h.origin("/oauth/resource/consent"), map[string]any{"consentToken": tok2, "decision": "approve"}, map[string]string{"Origin": consentOrigin})
	if anonRes.status != http.StatusForbidden {
		t.Fatalf("无会话 client 持有效 consentToken POST 期望 403，实际 %d：%s", anonRes.status, truncate(string(anonRes.body), 400))
	}
	ab := decodeJSONObject(t, anonRes.body, "consent 无会话响应")
	t.Logf("no-session consent POST → 403 error=%v（会话绑定生效）", ab["error"])
}
