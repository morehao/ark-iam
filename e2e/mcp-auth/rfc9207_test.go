package mcpverify

// RFC 9207 授权响应 iss 黑盒断言（V11/V14 的响应部分，同时回归 V2 旧 OIDC 成功流）。
//
// 设计基线：平台 issuer 启用 AuthorizationResponseIssParameterSupported 后，
// 「成功」与「错误」两类授权响应都必须带 iss=平台 issuer（两个 profile 都要；
// 资源 profile 的响应用例在 T16 用完整同意流程补，本文件用环境变量先行占位）。
//
// 关键点：旧实现里 prompt=none 无会话时由 apps/auth/middleware 的 SilentSSORequired
// 直接写 302（error=login_required），根本不经过 zitadel provider；只在 provider 里开
// v3.56.0 开关不会给这条错误响应补 iss —— 本文件显式覆盖这条错误路径。
//
// 依赖：有效 client + 已登记 redirect_uri（默认取本地 e2e 内置客户端 platform_admin_web /
// http://localhost:4001/auth/callback，可用 env 覆盖）；成功流另需可登录的账号
// （MCP_VERIFY_USERNAME / MCP_VERIFY_PASSWORD）。

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func isRedirectStatus(status int) bool {
	switch status {
	case http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect, http.StatusMovedPermanently:
		return true
	default:
		return false
	}
}

func redirectTargetMatches(loc *url.URL, redirectURI string) bool {
	want, err := url.Parse(redirectURI)
	if err != nil {
		return false
	}
	return loc.Scheme == want.Scheme && loc.Host == want.Host && loc.Path == want.Path
}

func defaultAuthorizeClient(t *testing.T) (clientID, redirectURI string) {
	t.Helper()
	clientID = envOr(envOIDCClientID, defaultOIDCClientID)
	redirectURI = envOr(envOIDCRedirectURI, defaultOIDCRedirectURI)
	if _, err := url.ParseRequestURI(redirectURI); err != nil {
		t.Fatalf("MCP_VERIFY_OIDC_REDIRECT_URI=%q 不是合法 URL：%v", redirectURI, err)
	}
	return clientID, redirectURI
}

// TestV14_RFC9207_ErrorResponseCarriesIss 覆盖 V14/V11 错误响应：
//  1. prompt=none 且无 SSO 会话 → 现有 SilentAuth 中间件短路（error=login_required）；
//  2. prompt="none login" 非法组合 → provider 校验错误（error=invalid_request）。
//
// 两条都是 RFC 9207 定义下的授权错误响应，声明 authorization_response_iss_parameter_supported
// 后都必须带 iss（且 state 原样保留、错误码正确）。实现前基线两条都缺 iss → 失败优先。
func TestV14_RFC9207_ErrorResponseCarriesIss(t *testing.T) {
	h := newHarness(t)
	clientID, redirectURI := defaultAuthorizeClient(t)

	cases := []struct {
		name      string
		prompt    string
		wantError string
	}{
		{name: "prompt=none 无会话（SilentAuth 中间件短路）", prompt: "none", wantError: "login_required"},
		{name: "prompt 非法组合（provider 校验错误）", prompt: "none login", wantError: "invalid_request"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := randomToken(t, 12)
			q := url.Values{
				"client_id":             {clientID},
				"redirect_uri":          {redirectURI},
				"response_type":         {"code"},
				"scope":                 {"openid"},
				"state":                 {state},
				"prompt":                {tc.prompt},
				"code_challenge":        {pkceS256(t, randomToken(t, 32))},
				"code_challenge_method": {"S256"},
			}
			res := h.get(h.protocol("/authorize") + "?" + q.Encode())
			loc := requireRedirect(t, res, "错误授权请求")

			if !redirectTargetMatches(loc, redirectURI) {
				t.Fatalf("错误响应未回调到已登记的 redirect_uri %q，实际 Location=%q（是否因 client/redirect_uri 与环境不匹配被拒？可设置 MCP_VERIFY_OIDC_CLIENT_ID / MCP_VERIFY_OIDC_REDIRECT_URI）", redirectURI, loc.String())
			}
			got := loc.Query()
			if got.Get("error") != tc.wantError {
				t.Errorf("error = %q，期望 %q（Location=%s）", got.Get("error"), tc.wantError, loc.String())
			}
			if got.Get("state") != state {
				t.Errorf("state = %q，期望原样回传 %q", got.Get("state"), state)
			}
			iss := got.Get("iss")
			if iss == "" {
				t.Errorf("错误授权响应缺少 RFC 9207 iss 参数（Location=%s）；声明了 authorization_response_iss_parameter_supported 后所有授权响应都必须带 iss=平台 issuer", loc.String())
			} else if iss != h.issuer {
				t.Errorf("错误授权响应的 iss = %q，期望平台 issuer %q", iss, h.issuer)
			}
		})
	}
}

// TestV11_RFC9207_ResourceProfileErrorResponseCarriesIss 是资源 profile 错误响应的占位用例：
// 需要「已 opt-in allow_resource_authorization 的客户端 + 已登记 resource」。
// 没有夹具时明确 skip（不算通过证据）；设置环境变量后按错误响应语义断言，解除 skip 即可用于 T16。
//
// 环境变量：MCP_VERIFY_RESOURCE_CLIENT_ID / MCP_VERIFY_RESOURCE_REDIRECT_URI / MCP_VERIFY_RESOURCE
// 可选：MCP_VERIFY_RESOURCE_SCOPE（默认由环境给定 scope；不给定则只带 resource 参数由服务端判定）。
func TestV11_RFC9207_ResourceProfileErrorResponseCarriesIss(t *testing.T) {
	h := newHarness(t)
	resource := mustEnv(t, envResource, "需要已登记的 MCP 资源规范 URI（T8 资源目录 + T16 夹具）")
	clientID := mustEnv(t, envResourceClientID, "需要已启用 allow_resource_authorization 的预注册客户端（T8/T12 夹具）")
	redirectURI := mustEnv(t, envResourceRedirect, "需要该资源 profile 客户端登记的 redirect_uri（T12/T16 夹具）")

	state := randomToken(t, 12)
	q := url.Values{
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"response_type": {"code"},
		"resource":      {resource},
		"state":         {state},
		// 非法 prompt 组合：不依赖登录会话，稳定触发授权错误重定向。
		"prompt":                {"none login"},
		"code_challenge":        {pkceS256(t, randomToken(t, 32))},
		"code_challenge_method": {"S256"},
	}
	if scope := envTrim(envResourceScope); scope != "" {
		q.Set("scope", scope)
	}
	res := h.get(h.protocol("/authorize") + "?" + q.Encode())
	loc := requireRedirect(t, res, "资源 profile 错误授权请求")

	if !redirectTargetMatches(loc, redirectURI) {
		t.Fatalf("资源 profile 错误响应未回调到 redirect_uri %q，实际 Location=%q", redirectURI, loc.String())
	}
	got := loc.Query()
	if got.Get("error") == "" {
		t.Errorf("资源 profile 错误响应没有 error 参数（Location=%s）", loc.String())
	}
	if got.Get("state") != state {
		t.Errorf("资源 profile 错误响应 state = %q，期望 %q", got.Get("state"), state)
	}
	if got.Get("iss") != h.issuer {
		t.Errorf("资源 profile 错误响应 iss = %q，期望平台 issuer %q（V11：两个 profile 的授权响应都带 iss）", got.Get("iss"), h.issuer)
	}
}

type loginEnvelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		ContinueURL             string `json:"continueURL"`
		RequiresTenantSelection bool   `json:"requiresTenantSelection"`
		RequiresPasswordChange  bool   `json:"requiresPasswordChange"`
		Tenants                 []struct {
			TenantID string `json:"tenantID"`
			Name     string `json:"name"`
		} `json:"tenants"`
	} `json:"data"`
}

func parseLoginEnvelope(t *testing.T, res *httpResponse) loginEnvelope {
	t.Helper()
	if res.status != http.StatusOK {
		t.Fatalf("POST /oidc/login 期望 HTTP 200（业务信封），实际 %d：%s", res.status, res.summary())
	}
	var env loginEnvelope
	if err := json.Unmarshal(res.body, &env); err != nil {
		t.Fatalf("登录响应不是合法业务信封：%v; body=%s", err, truncate(string(res.body), 300))
	}
	if env.Code != 0 {
		t.Fatalf("登录失败：code=%d msg=%q body=%s", env.Code, env.Msg, truncate(string(res.body), 300))
	}
	return env
}

// loginAndAuthorizeWithCode 走完旧 OIDC 的「authorize → 登录（必要时选租户）→ 回调」流程，
// 返回携带 code（或 error）的最终 redirect_uri URL、PKCE verifier 与 state。
// 仅用于平台 issuer；调用方需先确认账号环境变量存在。
func loginAndAuthorizeWithCode(t *testing.T, h *harness, clientID, redirectURI, scope string) (final *url.URL, verifier, state string) {
	t.Helper()
	username := envTrim(envUsername)
	password := envTrim(envPassword)

	client := h.newSessionClient()
	verifier = randomToken(t, 32)
	state = randomToken(t, 12)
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
		// 新 cookie jar 理论上不会带会话；若直接回调说明环境复用了某会话，仍可继续后续断言。
		return loc, verifier, state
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
		t.Fatalf("测试账号 %q 处于首次登录强制改密状态；请换一个已激活的普通账号（MCP_VERIFY_USERNAME）", username)
	}

	tenantID := envTrim(envTenantID)
	if env.Data.RequiresTenantSelection {
		if tenantID == "" && len(env.Data.Tenants) > 0 {
			tenantID = env.Data.Tenants[0].TenantID
		}
		if tenantID == "" {
			t.Fatalf("登录要求选择租户，但没有可选租户且未设置 MCP_VERIFY_TENANT_ID：%s", truncate(string(lr.body), 400))
		}
		sr := h.postJSON(client, h.protocol("/login/selectTenant"), map[string]string{
			"authRequestID": authRequestID,
			"tenantID":      tenantID,
		}, nil)
		env = parseLoginEnvelope(t, sr)
		// selectTenant 可能把 continueURL 回写在 data 中；若没有则沿用（通常都会有）。
		if env.Data.ContinueURL == "" {
			t.Fatalf("选择租户后响应缺少 continueURL：%s", truncate(string(sr.body), 400))
		}
	}

	continueURL := env.Data.ContinueURL
	if continueURL == "" {
		t.Fatalf("登录响应缺少 continueURL：%s", truncate(string(lr.body), 400))
	}

	// 跟随服务端返回的 continueURL（/oidc/authorize/callback 或 /oidc/sso-login），直到
	// 回调到客户端 redirect_uri。不跟随到登录门户，出现即说明登录态没有建立成功。
	cur := continueURL
	for hop := 0; hop < 6; hop++ {
		u, err := url.Parse(cur)
		if err != nil {
			t.Fatalf("continueURL 不是合法 URL（%q）：%v", cur, err)
		}
		if !u.IsAbs() {
			base, err := url.Parse(h.baseURL)
			if err != nil {
				t.Fatalf("MCP_VERIFY_BASE_URL 非法：%v", err)
			}
			cur = base.ResolveReference(u).String()
		}
		r := h.request(client, http.MethodGet, cur, nil, nil)
		if !isRedirectStatus(r.status) {
			t.Fatalf("登录后的授权回调没有产生重定向（hop=%d, url=%s）：%s", hop, cur, r.summary())
		}
		next := requireRedirect(t, r, "登录后的授权回调")
		if redirectTargetMatches(next, redirectURI) {
			return next, verifier, state
		}
		if strings.Contains(next.Path, "/login") || strings.Contains(next.Path, "/sso-login") {
			t.Fatalf("登录态未建立：授权回调又跳回登录路径 %q", next.String())
		}
		cur = next.String()
	}
	t.Fatalf("登录后的重定向链超过 6 跳仍未回到 redirect_uri %q", redirectURI)
	return nil, verifier, state
}

func exchangeAuthorizationCode(t *testing.T, h *harness, clientID, redirectURI, code, verifier string) map[string]any {
	t.Helper()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}
	res := h.request(h.client, http.MethodPost, h.protocol("/oauth/token"), []byte(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	if res.status != http.StatusOK {
		t.Fatalf("授权码换令牌期望 200，实际 %d：%s", res.status, res.summary())
	}
	body := decodeJSONObject(t, res.body, "token 响应")
	if errCode, ok := body["error"]; ok {
		t.Fatalf("授权码换令牌失败：error=%v error_description=%v body=%s", errCode, body["error_description"], truncate(string(res.body), 400))
	}
	return body
}

// TestV14_RFC9207_SuccessResponseCarriesIss 覆盖 V14/V11 成功响应 + V2 旧 OIDC 流回归：
// 真实走完登录 → authorize 回调，断言 code/state/iss；再换码，断言 ID Token 的 iss/aud
// 仍是旧语义（aud 包含 client_id，iss=平台 issuer；不因单 issuer 改造改变旧令牌）。
//
// 需要可登录账号：MCP_VERIFY_USERNAME / MCP_VERIFY_PASSWORD（否则 skip）。
func TestV14_RFC9207_SuccessResponseCarriesIss(t *testing.T) {
	h := newHarness(t)
	clientID, redirectURI := defaultAuthorizeClient(t)
	if envTrim(envUsername) == "" || envTrim(envPassword) == "" {
		t.Skipf("需要 MCP_VERIFY_USERNAME / MCP_VERIFY_PASSWORD（一个已初始化、可登录的普通用户）才能走成功授权流；未设置前本用例 skip，不算通过证据")
	}

	final, verifier, state := loginAndAuthorizeWithCode(t, h, clientID, redirectURI, "openid")
	q := final.Query()
	if errCode := q.Get("error"); errCode != "" {
		t.Fatalf("成功授权流返回 error=%q（%s），Location=%s", errCode, q.Get("error_description"), final.String())
	}
	code := q.Get("code")
	if code == "" {
		t.Fatalf("授权成功回调缺少 code：Location=%s", final.String())
	}
	if q.Get("state") != state {
		t.Errorf("成功授权响应 state = %q，期望 %q", q.Get("state"), state)
	}
	if q.Get("iss") != h.issuer {
		t.Errorf("成功授权响应 iss = %q，期望平台 issuer %q（RFC 9207；Location=%s）", q.Get("iss"), h.issuer, final.String())
	}

	// 旧 OIDC 流回归：code 仍可在 /oidc/oauth/token 换出 ID Token，iss/aud 语义不变。
	tokenBody := exchangeAuthorizationCode(t, h, clientID, redirectURI, code, verifier)
	accessToken, _ := tokenBody["access_token"].(string)
	if accessToken == "" {
		t.Errorf("token 响应缺少 access_token：%v", sortedKeys(tokenBody))
	}
	idToken, _ := tokenBody["id_token"].(string)
	if idToken == "" {
		t.Fatalf("scope=openid 的授权码换码响应缺少 id_token：%v", sortedKeys(tokenBody))
	}
	parts := decodeJWT(t, idToken)
	if got := claimString(t, parts.claims, "iss"); got != h.issuer {
		t.Errorf("ID Token iss = %q，期望平台 issuer %q（V2：旧 OIDC 令牌 iss 不变）", got, h.issuer)
	}
	aud := claimAudience(t, parts.claims)
	foundClient := false
	for _, a := range aud {
		if a == clientID {
			foundClient = true
		}
	}
	if !foundClient {
		t.Errorf("ID Token aud = %v，必须包含 client_id %q（V2 G2：ID Token aud 仍是客户端，不被资源受众改造）", aud, clientID)
	}
	if sub := claimString(t, parts.claims, "sub"); sub == "" {
		t.Errorf("ID Token 缺少 sub：%v", parts.claims)
	}
	if _, ok := tokenBody["refresh_token"]; !ok {
		t.Logf("note: scope=openid 未返回 refresh_token（未请求 offline_access），跳过刷新断言")
	}
}
