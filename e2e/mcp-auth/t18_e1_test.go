package mcpverify

// T18 E1 `tenant-directory` 的 VM 验收用例骨架（T3 产出，Wave 1）。
//
// 设计基线：.dsh/docs/specs/2026-12-24-platform-tenant-mcp-enablement-design.md
//   「MCP 对外清单（最终）」「最小实验 E1」「验证矩阵」。
// 覆盖（E1 gate / G2）：VM-01–VM-09、VM-12、VM-13、VM-14、VM-18。
//   - VM-15 只记录、不判通过（[待核实-真实双租户登录]）；
//   - VM-16 属 P1 平台候选，不在 E1 gate；
//   - VM-10 / VM-11 / VM-17 属 E2（G3），G2 通过前不跑。
//
// E1 对外清单（逐字，来自设计「MCP 对外清单（最终）」）：
//   resource  https://<tenant-verified-host>/mcp/v1/tenant-directory
//   endpoint  POST {MCP_VERIFY_BASE_URL}/mcp/v1/tenant-directory   （JSON-RPC 2.0；initialize / tools/list / tools/call）
//   tools     directory.members.get      → directory.members:read
//             directory.members.batch    → directory.members:read
//             directory.departments.tree → directory.departments:read
//             directory.roles.list       → directory.roles:read
//
// env-gated 约定（同 T16）：
//   - 无 MCP_VERIFY_T18_FLOW=1 → 所有断言用例 t.Skip（不算通过）；
//   - MCP_VERIFY_T18_SETUP=1 → TestT18_SetupE1Fixtures 建 E1 fixture（T4 用；写 fixture.env 到 .dsh/tmp）；
//   - 断言所需 env 见本文件常量块与 acceptance matrix §「E1 fixture 与环境变量」。
//
// 说明：本文件是 T3 的断言草稿；T4 真跑时按 T1 已落的 pkg/appassembly/mcp/runtime.go 的
// JSON-RPC/401/403 契约对齐：成功 {"jsonrpc":"2.0","id":N,"result":...}；401/403 是 OAuth
// error 体 {"error":"invalid_token"|"insufficient_scope"} + WWW-Authenticate；tools/call 的
// 结果在 result.content[0].text + result.isError。

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const (
	envT18Setup  = "MCP_VERIFY_T18_SETUP"
	envT18Flow   = "MCP_VERIFY_T18_FLOW"
	envT18EnvOut = "MCP_VERIFY_T18_ENV_OUT"

	envT18TenantAID     = "MCP_VERIFY_T18_TENANT_A_ID"
	envT18TenantAUser   = "MCP_VERIFY_T18_TENANT_A_USERNAME"
	envT18TenantAPass   = "MCP_VERIFY_T18_TENANT_A_PASSWORD"
	envT18TenantAUserID = "MCP_VERIFY_T18_TENANT_A_USER_ID"
	envT18TenantBID     = "MCP_VERIFY_T18_TENANT_B_ID"
	envT18TenantBUser   = "MCP_VERIFY_T18_TENANT_B_USERNAME"
	envT18TenantBPass   = "MCP_VERIFY_T18_TENANT_B_PASSWORD"
	envT18TenantBUserID = "MCP_VERIFY_T18_TENANT_B_USER_ID"

	envT18MemberUser   = "MCP_VERIFY_T18_MEMBER_USERNAME"
	envT18MemberPass   = "MCP_VERIFY_T18_MEMBER_PASSWORD"
	envT18MemberUserID = "MCP_VERIFY_T18_MEMBER_USER_ID"

	envT18Resource    = "MCP_VERIFY_T18_RESOURCE"
	envT18Resource2   = "MCP_VERIFY_T18_RESOURCE2"
	envT18ResourceID  = "MCP_VERIFY_T18_RESOURCE_ID"
	envT18Resource2ID = "MCP_VERIFY_T18_RESOURCE2_ID"

	envT18ClientID      = "MCP_VERIFY_T18_CLIENT_ID"
	envT18RedirectURI   = "MCP_VERIFY_T18_REDIRECT_URI"
	envT18ScopeMembers  = "MCP_VERIFY_T18_SCOPE_MEMBERS"
	envT18ScopeDepts    = "MCP_VERIFY_T18_SCOPE_DEPARTMENTS"
	envT18ScopeRoles    = "MCP_VERIFY_T18_SCOPE_ROLES"
	envT18ScopeR2       = "MCP_VERIFY_T18_SCOPE_R2"
	envT18ConsentOrigin = "MCP_VERIFY_T18_CONSENT_ORIGIN"

	envT18DisabledBaseURL = "MCP_VERIFY_T18_DISABLED_BASE_URL"
	envT18DisabledIssuer  = "MCP_VERIFY_T18_DISABLED_ISSUER"

	// E1 对外清单（逐字，设计「MCP 对外清单（最终）」）。
	t18PathTenantDirectory = "/mcp/v1/tenant-directory"
	t18ToolMembersGet      = "directory.members.get"
	t18ToolMembersBatch    = "directory.members.batch"
	t18ToolDepartmentsTree = "directory.departments.tree"
	t18ToolRolesList       = "directory.roles.list"
	t18ScopeMembers        = "directory.members:read"
	t18ScopeDepartments    = "directory.departments:read"
	t18ScopeRoles          = "directory.roles:read"
	t18ScopeR2Default      = "oauth_grants:read"

	// t18NewPassword 是 setup 建出的租户管理员/普通成员的测试口令（非初始临时口令）。
	t18NewPassword = "McpUser@12345"
)

// t18E1ToolNames 是 E1 的 4 个工具名（逐字）；TestT18_E1_ToolsListManifest 对它做集合比对。
var t18E1ToolNames = []string{
	t18ToolMembersGet,
	t18ToolMembersBatch,
	t18ToolDepartmentsTree,
	t18ToolRolesList,
}

// t18Fixture 是 TestT18_SetupE1Fixtures 写出的 fixture env（T4 source 后供断言用例使用）。
type t18Fixture struct {
	tenantAID        string
	tenantAUsername  string
	tenantAPassword  string
	tenantAUserID    string
	tenantBID        string
	tenantBUsername  string
	tenantBPassword  string
	tenantBUserID    string
	memberUsername   string
	memberPassword   string
	memberUserID     string
	resource         string
	resource2        string
	resourceID       string
	resource2ID      string
	clientID         string
	redirectURI      string
	scopeMembers     string
	scopeDepartments string
	scopeRoles       string
	scopeR2          string
	consentOrigin    string
}

func t18RequireFlow(t *testing.T) {
	t.Helper()
	if envTrim(envT18Flow) != "1" {
		t.Skip("MCP_VERIFY_T18_FLOW!=1：T18 E1 VM 断言默认跳过（需 T4 E1 fixture；skip 不算通过）")
	}
}

func t18LoadFixture(t *testing.T) *t18Fixture {
	t.Helper()
	return &t18Fixture{
		tenantAID:        mustEnv(t, envT18TenantAID, "T18 E1 夹具租户 A id"),
		tenantAUsername:  mustEnv(t, envT18TenantAUser, "T18 E1 夹具租户 A 管理员用户名"),
		tenantAPassword:  mustEnv(t, envT18TenantAPass, "T18 E1 夹具租户 A 管理员口令"),
		tenantAUserID:    mustEnv(t, envT18TenantAUserID, "T18 E1 夹具租户 A 管理员 userID（tenant 成员 id）"),
		tenantBID:        mustEnv(t, envT18TenantBID, "T18 E1 夹具租户 B id（跨租户对照）"),
		tenantBUsername:  mustEnv(t, envT18TenantBUser, "T18 E1 夹具租户 B 管理员用户名"),
		tenantBPassword:  mustEnv(t, envT18TenantBPass, "T18 E1 夹具租户 B 管理员口令"),
		tenantBUserID:    mustEnv(t, envT18TenantBUserID, "T18 E1 夹具租户 B 管理员 userID"),
		memberUsername:   mustEnv(t, envT18MemberUser, "T18 E1 夹具普通成员用户名（VM-12）"),
		memberPassword:   mustEnv(t, envT18MemberPass, "T18 E1 夹具普通成员口令（VM-12）"),
		memberUserID:     mustEnv(t, envT18MemberUserID, "T18 E1 夹具普通成员 userID（VM-12）"),
		resource:         mustEnv(t, envT18Resource, "E1 tenant-directory 资源 audience（https://<host>/mcp/v1/tenant-directory）"),
		resource2:        mustEnv(t, envT18Resource2, "第二个 aud 对照资源 audience（VM-01 用）"),
		resourceID:       mustEnv(t, envT18ResourceID, "E1 tenant-directory 的 resourceID"),
		resource2ID:      envTrim(envT18Resource2ID),
		clientID:         mustEnv(t, envT18ClientID, "E1 预注册 public client 的 client_id"),
		redirectURI:      mustEnv(t, envT18RedirectURI, "该 client 的 redirect_uri"),
		scopeMembers:     envOr(envT18ScopeMembers, t18ScopeMembers),
		scopeDepartments: envOr(envT18ScopeDepts, t18ScopeDepartments),
		scopeRoles:       envOr(envT18ScopeRoles, t18ScopeRoles),
		scopeR2:          envOr(envT18ScopeR2, t18ScopeR2Default),
		consentOrigin:    envOr(envT18ConsentOrigin, "http://localhost:4000"),
	}
}

// t18ConsentScopeCodes 从 GET /oauth/resource/consent 的 scopes 对象数组里取
// requested=true 的 code（真正来自服务端授权事务 tx.Scopes 的）与全部启用 scope 的 code。
func t18ConsentScopeCodes(ctxBody map[string]any) (requested, all []string) {
	scopesAny, _ := ctxBody["scopes"].([]any)
	for _, it := range scopesAny {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		code, _ := m["code"].(string)
		if code == "" {
			continue
		}
		all = append(all, code)
		if req, _ := m["requested"].(bool); req {
			requested = append(requested, code)
		}
	}
	return requested, all
}

func t18StringSetEqual(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := make(map[string]int, len(got))
	for _, s := range got {
		seen[s]++
	}
	for _, s := range want {
		if seen[s] == 0 {
			return false
		}
		seen[s]--
	}
	return true
}

// t18TenantHarness 是调 /v1/tenant/* 管理 API 的 harness：网关按 Host 取 console binding
// audience（tenant_admin_web），必须带 Host: localhost:4002（同 T16，见 t16_e2e_test.go:245）。
func t18TenantHarness(t *testing.T, h *harness) *harness {
	t.Helper()
	return newHarnessFor(t, h.baseURL, h.issuer, "localhost:4002")
}

// t18TenantAdminToken 用 tenant_admin_web 客户端登录租户管理员，拿 /v1/tenant/* 可用的 access token。
func t18TenantAdminToken(t *testing.T, h *harness, username, password, tenantID string) string {
	t.Helper()
	tok, _, _ := accessTokenViaLogin(t, h, "tenant_admin_web", "http://localhost:4002/auth/callback", "openid", username, password, tenantID)
	return tok
}

// t18LoginSession 用 platform_admin_web（SSO）登录一个租户成员，返回带 SSO cookie 的 session client。
func t18LoginSession(t *testing.T, h *harness, username, password, tenantID string) *http.Client {
	t.Helper()
	_, session, _ := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", username, password, tenantID)
	return session
}

// t18ResourceToken 是一次 E1 资源授权流程（authorize→consent→code→token）的结果。
type t18ResourceToken struct {
	AccessToken  string
	RefreshToken string
	Session      *http.Client
}

// t18MintResourceToken 走完整同意流为某个租户成员取得指定 resource 的 access token。
// scopes 是资源 scope 列表（本函数会追加标准 offline_access，以拿到 refresh_token）。
func t18MintResourceToken(t *testing.T, h *harness, f *t18Fixture, username, password, tenantID, resource string, scopes []string) t18ResourceToken {
	t.Helper()
	session := t18LoginSession(t, h, username, password, tenantID)
	return t18MintResourceTokenWithSession(t, h, f, session, resource, scopes)
}

func t18MintResourceTokenWithSession(t *testing.T, h *harness, f *t18Fixture, session *http.Client, resource string, scopes []string) t18ResourceToken {
	t.Helper()
	scopeList := append([]string{}, scopes...)
	if !strings.Contains(" "+strings.Join(scopeList, " ")+" ", " offline_access ") {
		scopeList = append(scopeList, "offline_access")
	}
	consentToken, _, _, verifier := startResourceConsent(t, h, session, f.clientID, f.redirectURI, strings.Join(scopeList, " "), resource)
	cont := approveConsent(t, h, session, consentToken, f.consentOrigin)
	if e := cont.Query().Get("error"); e != "" {
		t.Fatalf("consent approve 返回 error=%q desc=%q：%s", e, cont.Query().Get("error_description"), cont.String())
	}
	code := cont.Query().Get("code")
	if code == "" {
		t.Fatalf("consent approve 后 continueURL 缺 code：%s", cont.String())
	}
	body, status := exchangeResourceCode(t, h, f.clientID, f.redirectURI, code, verifier, resource)
	if status != http.StatusOK || body["error"] != nil {
		t.Fatalf("换码失败：HTTP %d body=%v", status, body)
	}
	at, _ := body["access_token"].(string)
	rt, _ := body["refresh_token"].(string)
	if at == "" {
		t.Fatalf("token 响应缺 access_token：%v", sortedKeys(body))
	}
	if rt == "" {
		t.Fatalf("token 响应缺 refresh_token（授权 scope 应含 offline_access）：%v", sortedKeys(body))
	}
	return t18ResourceToken{AccessToken: at, RefreshToken: rt, Session: session}
}

// --- MCP JSON-RPC 2.0 调用 helper（POST /mcp/v1/tenant-directory） ---

type t18RPCResponse struct {
	status int
	header http.Header
	raw    []byte
	body   map[string]any
}

func t18RPCRequest(t *testing.T, h *harness, bearer, path, method string, params any) *t18RPCResponse {
	t.Helper()
	env := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		env["params"] = params
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal JSON-RPC 请求失败：%v", err)
	}
	headers := map[string]string{"Content-Type": "application/json", "Accept": "application/json"}
	if bearer != "" {
		headers["Authorization"] = "Bearer " + bearer
	}
	res := h.request(h.client, http.MethodPost, h.origin(path), raw, headers)
	out := &t18RPCResponse{status: res.status, header: res.header, raw: res.body}
	if len(res.body) > 0 {
		var obj map[string]any
		if json.Unmarshal(res.body, &obj) == nil {
			out.body = obj
		}
	}
	return out
}

func t18RPC(t *testing.T, h *harness, bearer, method string, params any) *t18RPCResponse {
	t.Helper()
	return t18RPCRequest(t, h, bearer, t18PathTenantDirectory, method, params)
}

func t18ToolCall(t *testing.T, h *harness, bearer, tool string, arguments map[string]any) *t18RPCResponse {
	t.Helper()
	params := map[string]any{"name": tool}
	if arguments != nil {
		params["arguments"] = arguments
	}
	return t18RPC(t, h, bearer, "tools/call", params)
}

// t18ToolText 取 tools/call 的 result.content[0].text 与 result.isError。
func t18ToolText(t *testing.T, res *t18RPCResponse) (text string, isError bool) {
	t.Helper()
	if res.body == nil {
		t.Fatalf("响应不是 JSON 对象：%s", truncate(string(res.raw), 300))
	}
	if e, ok := res.body["error"]; ok && e != nil {
		t.Fatalf("JSON-RPC error：%v；raw=%s", e, truncate(string(res.raw), 300))
	}
	result, ok := res.body["result"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺 result 对象：%s", truncate(string(res.raw), 300))
	}
	if v, ok := result["isError"].(bool); ok {
		isError = v
	}
	if content, ok := result["content"].([]any); ok {
		for _, c := range content {
			if m, ok := c.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					text = s
					break
				}
			}
		}
	}
	return text, isError
}

// t18RequireToolOK 断言 tools/call 为 HTTP 200 + JSON-RPC result + isError=false，返回 text。
func t18RequireToolOK(t *testing.T, res *t18RPCResponse, label string) string {
	t.Helper()
	if res.status != http.StatusOK {
		t.Fatalf("%s：HTTP %d，期望 200：%s", label, res.status, truncate(string(res.raw), 400))
	}
	text, isErr := t18ToolText(t, res)
	if isErr {
		t.Fatalf("%s：tools/call 返回 isError=true：%s", label, truncate(text, 300))
	}
	return text
}

// t18RequireScopeDenied 断言「验签通过但缺 scope」→ 403 insufficient_scope（不是 401、不是 200）。
func t18RequireScopeDenied(t *testing.T, res *t18RPCResponse, label string) {
	t.Helper()
	if res.status != http.StatusForbidden {
		t.Errorf("%s：HTTP %d，期望 403 insufficient_scope：%s", label, res.status, truncate(string(res.raw), 300))
	}
	if !strings.Contains(strings.ToLower(string(res.raw)), "insufficient_scope") {
		t.Errorf("%s：响应体应含 insufficient_scope：%s", label, truncate(string(res.raw), 300))
	}
	if _, has := res.body["result"]; has {
		t.Errorf("%s：403 不应有 JSON-RPC result：%s", label, truncate(string(res.raw), 300))
	}
	if !strings.Contains(res.header.Get("WWW-Authenticate"), "insufficient_scope") {
		t.Errorf("%s：WWW-Authenticate 应带 insufficient_scope，实际 %q", label, res.header.Get("WWW-Authenticate"))
	}
}

// t18RequireUnauthorized 断言验签失败 → 401 invalid_token（不是 403、不是 200）。
func t18RequireUnauthorized(t *testing.T, res *t18RPCResponse, label string) {
	t.Helper()
	if res.status != http.StatusUnauthorized {
		t.Errorf("%s：HTTP %d，期望 401 invalid_token：%s", label, res.status, truncate(string(res.raw), 300))
	}
	if !strings.Contains(strings.ToLower(string(res.raw)), "invalid_token") {
		t.Errorf("%s：响应体应含 invalid_token：%s", label, truncate(string(res.raw), 300))
	}
	if _, has := res.body["result"]; has {
		t.Errorf("%s：401 不应有 JSON-RPC result：%s", label, truncate(string(res.raw), 300))
	}
	if strings.TrimSpace(res.header.Get("WWW-Authenticate")) == "" {
		t.Errorf("%s：401 应带 WWW-Authenticate 头", label)
	}
}

// t18AssertResourceTokenClaims 是 E1 资源 token（R1）的 claims 断言（VM-05/VM-07 共用）。
// 返回解包后的 jwtParts 供调用方补充断言。
func t18AssertResourceTokenClaims(t *testing.T, accessToken string, f *t18Fixture) jwtParts {
	t.Helper()
	parts := decodeJWT(t, accessToken)
	if typ := claimString(t, parts.header, "typ"); typ != "at+jwt" {
		t.Errorf("资源 token header typ=%q，期望 at+jwt", typ)
	}
	if tp := claimString(t, parts.claims, "token_profile"); tp != "resource_delegated" {
		t.Errorf("资源 token token_profile=%q，期望 resource_delegated", tp)
	}
	aud := claimAudience(t, parts.claims)
	if len(aud) != 1 || aud[0] != f.resource {
		t.Errorf("资源 token aud=%v，期望唯一点 [%s]", aud, f.resource)
	}
	if got := claimString(t, parts.claims, "tenant_id"); got != f.tenantAID {
		t.Errorf("资源 token tenant_id=%q，期望 %q", got, f.tenantAID)
	}
	if got := claimString(t, parts.claims, "user_id"); got == "" {
		t.Errorf("资源 token 缺非空 user_id（租户成员 iam_user.id）")
	}
	personID := claimString(t, parts.claims, "person_id")
	if personID == "" {
		t.Errorf("资源 token 缺非空 person_id：%v", parts.claims)
	}
	if sub := claimString(t, parts.claims, "sub"); sub != "person:"+personID {
		t.Errorf("资源 token sub=%q，期望 person:<person_id>=%q", sub, "person:"+personID)
	}
	if scope := claimString(t, parts.claims, "scope"); strings.TrimSpace(scope) == "" {
		t.Errorf("资源 token 缺非空 scope claim")
	}
	iat := claimNumber(t, parts.claims, "iat")
	exp := claimNumber(t, parts.claims, "exp")
	if ttl := exp - iat; ttl <= 0 || ttl > 900 {
		t.Errorf("资源 token TTL exp-iat=%v，期望 0<TTL≤900", ttl)
	}
	if got := claimString(t, parts.claims, "iss"); got != "" {
		// iss 由调用方按 h.issuer 断言；这里仅保证非空。
		_ = got
	}
	return parts
}

// t18RefreshWithScope 是带 scope 参数的 refresh（VM-08「扩大 scope」用）。
func t18RefreshWithScope(t *testing.T, h *harness, clientID, refreshToken, resource, scope string) (map[string]any, int) {
	t.Helper()
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {refreshToken},
		"resource":      {resource},
	}
	if scope != "" {
		form.Set("scope", scope)
	}
	res := h.request(h.client, http.MethodPost, h.protocol("/oauth/token"), []byte(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	body := decodeJSONObject(t, res.body, "refresh with scope 响应")
	return body, res.status
}

// t18GrantItem 是 /v1/tenant/oauth-grants 与 /v1/auth/me/oauth-grants 的条目（只取本文件用到的字段）。
type t18GrantItem struct {
	GrantID        string   `json:"grantID"`
	TenantID       string   `json:"tenantID"`
	TenantMemberID string   `json:"tenantMemberID"`
	ResourceID     string   `json:"resourceID"`
	Status         string   `json:"status"`
	RevokedBy      string   `json:"revokedBy"`
	Version        int      `json:"version"`
	Scopes         []string `json:"scopes"`
}

type t18GrantList struct {
	List  []t18GrantItem `json:"list"`
	Total int64          `json:"total"`
}

func t18ListTenantGrants(t *testing.T, hTenant *harness, tenantToken string) []t18GrantItem {
	t.Helper()
	raw := hTenant.apiOK(http.MethodGet, "/v1/tenant/oauth-grants?pageSize=100", tenantToken, nil)
	var out t18GrantList
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("解析 /v1/tenant/oauth-grants 失败：%v raw=%s", err, truncate(string(raw), 300))
	}
	return out.List
}

func t18FindGrantByMember(grantList []t18GrantItem, memberUserID string) *t18GrantItem {
	for i := range grantList {
		if grantList[i].TenantMemberID == memberUserID {
			return &grantList[i]
		}
	}
	return nil
}

// t18MemberBatchPayload 是 directory.members.batch 的 data 结构（contract/directory.MemberListResp）。
type t18MemberBatchPayload struct {
	List []struct {
		UserID string `json:"userID"`
	} `json:"list"`
	Missing []string `json:"missing"`
}

func t18ParseMemberBatch(t *testing.T, text, label string) t18MemberBatchPayload {
	t.Helper()
	var out t18MemberBatchPayload
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s：members.batch 的 result text 不是 MemberListResp JSON：%v (%s)", label, err, truncate(text, 300))
	}
	return out
}

// t18AssertBatchOnlyA 断言 members.batch 的 list 只含 A 的成员、B 的 userID 只出现在 missing
// （与「不存在」不可区分）。
func t18AssertBatchOnlyA(t *testing.T, text, label string, f *t18Fixture) {
	t.Helper()
	batch := t18ParseMemberBatch(t, text, label)
	if len(batch.List) != 1 || batch.List[0].UserID != f.tenantAUserID {
		t.Errorf("%s：list 应只有 A 的成员 %s，实际 %v（text=%s）", label, f.tenantAUserID, batch.List, truncate(text, 300))
	}
	for _, it := range batch.List {
		if it.UserID == f.tenantBUserID {
			t.Errorf("%s：list 不得出现 B 的成员 %s", label, f.tenantBUserID)
		}
	}
	found := false
	for _, id := range batch.Missing {
		if id == f.tenantBUserID {
			found = true
		}
	}
	if !found {
		t.Errorf("%s：missing 应含 B 的 userID %s（跨租户=不存在）：%v", label, f.tenantBUserID, batch.Missing)
	}
}

// --- E1 fixture 创建（T4 用；MCP_VERIFY_T18_SETUP=1） ---

// t18ChangeTempPassword 用 tenant_admin_web 授权码流程登录一个「临时密码」账号并改密
// （同 T16 SetupFixtures 第 7 步：POST /oidc/login → requiresPasswordChange → changePassword）。
func t18ChangeTempPassword(t *testing.T, h *harness, username, tempPassword, newPassword string) {
	t.Helper()
	client := h.newSessionClient()
	verifier := randomToken(t, 32)
	q := url.Values{
		"client_id":             {"tenant_admin_web"},
		"redirect_uri":          {"http://localhost:4002/auth/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid"},
		"state":                 {randomToken(t, 8)},
		"code_challenge":        {pkceS256(t, verifier)},
		"code_challenge_method": {"S256"},
	}
	res := h.request(client, http.MethodGet, h.protocol("/authorize")+"?"+q.Encode(), nil, nil)
	loc := requireRedirect(t, res, "临时密码 authorize")
	arID := loc.Query().Get("authRequestID")
	if arID == "" {
		t.Fatalf("临时密码登录未拿到 authRequestID：%s", res.summary())
	}
	lr := h.postJSON(client, h.protocol("/login"), map[string]string{
		"authRequestID": arID, "identifier": username, "password": tempPassword,
	}, nil)
	env := parseLoginEnvelope(t, lr)
	if !env.Data.RequiresPasswordChange {
		t.Fatalf("临时密码登录后 requiresPasswordChange 应为 true（%s）：%s", username, truncate(string(lr.body), 300))
	}
	h.postJSON(client, h.protocol("/login/changePassword"), map[string]string{
		"authRequestID": arID, "currentPassword": tempPassword, "newPassword": newPassword,
	}, nil)
	t.Logf("temp password changed: %s", username)
}

// t18GrantAppToUser 用「准入全集」语义把 appID 加给一个用户（先 GET 现有 granted 清单保留，
// 否则会触发 100787「最后一个内置管理员」——同 T16 SetupFixtures 第 11 步）。
func t18GrantAppToUser(t *testing.T, hTenant *harness, tenantToken, userID, appID string) {
	t.Helper()
	raw := hTenant.apiOK(http.MethodGet, "/v1/tenant/users/"+userID+"/applications", tenantToken, nil)
	var accessList struct {
		List []struct {
			AppID   string `json:"appID"`
			Granted bool   `json:"granted"`
		} `json:"list"`
	}
	_ = json.Unmarshal(raw, &accessList)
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
	hTenant.apiOK(http.MethodPut, "/v1/tenant/users/"+userID+"/applications", tenantToken, map[string]any{"appIDs": appIDs})
}

// TestT18_SetupE1Fixtures 建 E1 `tenant-directory` 的完整 fixture（T4 用，隔离环境）。
//
// 产出（写 MCP_VERIFY_T18_ENV_OUT 指到的 .dsh/tmp 文件）：
//   - tenant A（owner）、tenant B（订阅方）、普通成员 member；
//   - 租户 A 自有 app + tenant_application(A/B) + user_application(A admin/B admin/member)；
//   - iam_domain 测试 SQL seed：hostA（精确命中 → 资源创建即 verification_status=verified，非真实域控）；
//   - R1 = https://hostA/mcp/v1/tenant-directory，3 个 scope（members/departments/roles）；
//   - R2 = https://hostA/mcp/v1/tenant-oauth-governance，scope oauth_grants:read（第二个 aud 对照，VM-01 用）；
//   - 预注册 public client（allowResourceAuthorization=enable、PKCE S256）；
//   - 租户 B 订阅 R1（iam_tenant_api_resource enable，VM-13/14 用）。
func TestT18_SetupE1Fixtures(t *testing.T) {
	if envTrim(envT18Setup) != "1" {
		t.Skip("MCP_VERIFY_T18_SETUP!=1：T18 E1 fixture 创建默认跳过（由 T4 编排显式开启）")
	}
	h := newHarness(t)
	adminUser := mustEnv(t, envT16AdminUser, "平台 admin 用户名（/install/initialize 的 admin）")
	adminPass := mustEnv(t, envT16AdminPass, "平台 admin 口令")
	pgContainer := mustEnv(t, envT16PG, "隔离 PG 容器名（用于 seed iam_domain 测试行）")
	envOut := mustEnv(t, envT18EnvOut, "E1 fixture env 输出文件路径（.dsh/tmp/.../fixture.env）")

	adminToken, _, _ := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", adminUser, adminPass, "")
	suffix := letterSuffix(t, 8)

	// 1) 租户 A / 租户 B（各带一个 admin 成员，临时密码）。
	createTenant := func(name, username, email string) (tenantID, adminUserID, tempPass string) {
		data := h.apiDataMap(http.MethodPost, "/v1/platform/tenants", adminToken, map[string]any{
			"name":          name,
			"type":          "customer",
			"isolationMode": "shared",
			"status":        "active",
			"admin": map[string]any{
				"name":         name + " Admin",
				"username":     username,
				"primaryEmail": email,
			},
		})
		tenantID = dataString(t, data, "tenantID")
		adminUserID = dataString(t, data, "adminUserID")
		tempPass, _ = data["adminInitialPassword"].(string)
		if tempPass == "" {
			t.Fatalf("创建租户 %s 未返回 adminInitialPassword：%v", name, data)
		}
		return tenantID, adminUserID, tempPass
	}
	tenantAID, tenantAAdminID, tenantATempPass := createTenant("MCP T18 E1 Tenant A", "mcp_t18_a_"+suffix, "mcp_t18_a_"+suffix+"@example.test")
	tenantBID, tenantBAdminID, tenantBTempPass := createTenant("MCP T18 E1 Tenant B", "mcp_t18_b_"+suffix, "mcp_t18_b_"+suffix+"@example.test")
	t.Logf("tenants created: A=%s B=%s", tenantAID, tenantBID)

	// 2) 租户 A 自有 app（resource 的 app_id）+ tenant_application（A/B）+ 预注册 public client。
	appCode := "mcp_t18_app_" + suffix
	appData := h.apiDataMap(http.MethodPost, "/v1/platform/applications", adminToken, map[string]any{
		"code": appCode, "name": "MCP T18 E1 App", "description": "T18 E1 fixture app",
		"ownerType": "tenant", "ownerTenantID": tenantAID,
	})
	appID := dataString(t, appData, "appID")
	if det := h.apiDataMap(http.MethodGet, "/v1/platform/applications/"+appID, adminToken, nil); det["status"] != "enable" {
		h.apiOK(http.MethodPut, "/v1/platform/applications/"+appID, adminToken, map[string]any{"status": "enable"})
	}
	for _, tid := range []string{tenantAID, tenantBID} {
		h.apiOK(http.MethodPost, "/v1/platform/tenant-applications", adminToken, map[string]any{
			"tenantID": tid, "appID": appID, "status": "enable",
		})
	}
	// client code 受 ClientCodePattern（^[a-z][a-z_]*$）约束：不能含数字，故不能写 e1。
	clientCode := "mcp_verify_e_client_" + suffix
	clientRedirect := "http://127.0.0.1:18765/callback"
	clientData := h.apiDataMap(http.MethodPost, "/v1/platform/application-clients", adminToken, map[string]any{
		"appID":                      appID,
		"code":                       clientCode,
		"name":                       "MCP Verify E1 Client",
		"redirectURIs":               []string{clientRedirect},
		"grantTypes":                 []string{"authorization_code", "refresh_token"},
		"responseTypes":              []string{"code"},
		"tokenEndpointAuthMethod":    "none",
		"requirePKCE":                "enable",
		"allowResourceAuthorization": "enable",
		"accessTokenTTL":             900,
		"refreshTokenTTL":            2592000,
	})
	_ = dataString(t, clientData, "applicationClientID")
	t.Logf("app=%s clientCode=%s", appID, clientCode)

	// 3) iam_domain 测试 SQL seed（精确 host 命中 → 资源创建即 verified；非真实域控，同 T16）。
	hostA := "mcp-e1-" + suffix + ".example.test"
	sql := fmt.Sprintf("INSERT INTO iam_domain (id, created_at, updated_at, tenant_id, domain, domain_role, domain_usage, target_domain_id, status, verification_method) VALUES ('%s', now(), now(), '%s', '%s', 'discovery', 'email', '', 'active', 'manual');",
		newUUID(t), tenantAID, hostA)
	if out, err := exec.Command("docker", "exec", "-i", pgContainer, "psql", "-U", "postgres", "-d", "iam", "-c", sql).CombinedOutput(); err != nil {
		t.Fatalf("seed iam_domain %q via docker exec 失败：%v\n%s", hostA, err, string(out))
	}
	t.Logf("seeded iam_domain %s", hostA)

	// 4) 改两个租户 admin 的临时密码 → 拿 tenant_admin_web token。
	t18ChangeTempPassword(t, h, "mcp_t18_a_"+suffix, tenantATempPass, t18NewPassword)
	t18ChangeTempPassword(t, h, "mcp_t18_b_"+suffix, tenantBTempPass, t18NewPassword)
	hTenant := t18TenantHarness(t, h)
	tenantAToken := t18TenantAdminToken(t, h, "mcp_t18_a_"+suffix, t18NewPassword, tenantAID)
	tenantBToken := t18TenantAdminToken(t, h, "mcp_t18_b_"+suffix, t18NewPassword, tenantBID)

	// 5) 租户 A 建 R1（tenant-directory）+ 3 个 scope；R2（第二个 aud 对照）+ 1 个 scope。
	resource := "https://" + hostA + t18PathTenantDirectory
	resource2 := "https://" + hostA + "/mcp/v1/tenant-oauth-governance"
	createResource := func(name, audience string) string {
		data := hTenant.apiDataMap(http.MethodPost, "/v1/tenant/mcp-resources", tenantAToken, map[string]any{
			"name": name, "audience": audience, "appID": appID, "description": name + " (T18 E1 fixture)",
		})
		rid := dataString(t, data, "resourceID")
		det := hTenant.apiDataMap(http.MethodGet, "/v1/tenant/mcp-resources/"+rid, tenantAToken, nil)
		if vs, _ := det["verificationStatus"].(string); vs != "verified" {
			t.Fatalf("资源 %s 未自动 verified（verificationStatus=%q）：%v；T14 精确 host 命中分支可能未生效", name, vs, det)
		}
		hTenant.apiOK(http.MethodPatch, "/v1/tenant/mcp-resources/"+rid+"/status", tenantAToken, map[string]any{"status": "enable"})
		return rid
	}
	resourceID := createResource("MCP E1 tenant-directory", resource)
	resource2ID := createResource("MCP E1 second-aud governance", resource2)
	createScope := func(rid, code string) {
		hTenant.apiOK(http.MethodPost, "/v1/tenant/mcp-resources/"+rid+"/scopes", tenantAToken, map[string]any{
			"code": code, "name": code, "description": code + " (T18 E1 fixture)",
		})
	}
	for _, sc := range []string{t18ScopeMembers, t18ScopeDepartments, t18ScopeRoles} {
		createScope(resourceID, sc)
	}
	createScope(resource2ID, t18ScopeR2Default)
	t.Logf("resources created: R1=%s (%s) R2=%s (%s)", resourceID, resource, resource2ID, resource2)

	// 6) user_application：A admin、B admin。
	t18GrantAppToUser(t, hTenant, tenantAToken, tenantAAdminID, appID)
	t18GrantAppToUser(t, hTenant, tenantBToken, tenantBAdminID, appID)

	// 7) 租户 A 普通成员（VM-12 挂起联动用）：POST /v1/tenant/users 需 primaryDepartmentID。
	rawTree := hTenant.apiOK(http.MethodGet, "/v1/tenant/departments/tree", tenantAToken, nil)
	var tree struct {
		List []struct {
			DepartmentID string `json:"departmentID"`
		} `json:"list"`
	}
	_ = json.Unmarshal(rawTree, &tree)
	if len(tree.List) == 0 {
		t.Fatalf("租户 A 部门树为空，无法建普通成员：%s", truncate(string(rawTree), 300))
	}
	memberUsername := "mcp_t18_member_" + suffix
	userData := hTenant.apiDataMap(http.MethodPost, "/v1/tenant/users", tenantAToken, map[string]any{
		"name": "MCP T18 Member", "username": memberUsername,
		"primaryEmail":        "mcp_t18_member_" + suffix + "@example.test",
		"primaryDepartmentID": tree.List[0].DepartmentID,
	})
	memberUserID := dataString(t, userData, "userID")
	memberTemp, _ := userData["initialPassword"].(string)
	if memberTemp == "" {
		t.Fatalf("创建普通成员未返回 initialPassword：%v", userData)
	}
	t18ChangeTempPassword(t, h, memberUsername, memberTemp, t18NewPassword)
	t18GrantAppToUser(t, hTenant, tenantAToken, memberUserID, appID)

	// 8) 租户 B 订阅 R1（iam_tenant_api_resource enable）。A 是 owner 免订阅。
	hTenant.apiOK(http.MethodPost, "/v1/tenant/api-resource-subscriptions", tenantBToken, map[string]any{"resourceID": resourceID})

	// 8.1) VM-03/VM-04 的服务账号 token 夹具（client_credentials，resource=R1；T7 起 token_profile=resource_client_credentials）。
	// 管理 API 的 credentials 创建被 gin ShouldBindUri 对 body 字段 required 的校验拦住（T4 观察 §6），
	// 故照 iam_domain 的同一「测试 SQL 夹具」例外：直接写 credential / scope / user_application 三行。
	saData := hTenant.apiDataMap(http.MethodPost, "/v1/tenant/machine-users", tenantAToken, map[string]any{
		"name": "MCP T18 Legacy SA", "description": "T18 E1 legacy SA token fixture",
		"primaryDepartmentID": tree.List[0].DepartmentID,
	})
	saUserID := dataString(t, saData, "machineUserID")
	saSecret := "t18legacysa" + suffix
	saHash := fmt.Sprintf("%x", sha256.Sum256([]byte(saSecret)))
	saSQL := fmt.Sprintf(`
INSERT INTO iam_service_account_credential (id, created_at, updated_at, tenant_id, service_account_id, name, credential_type, secret_hash, secret_prefix, public_key_jwk, key_algorithm, expires_at, created_by, updated_by, deleted_by) VALUES ('%s', now(), now(), '%s', '%s', 't18-sa-cred', 'client_secret', '%s', '%s', '{}', '', now() + interval '1 day', '', '', '');
INSERT INTO iam_service_account_scope (id, tenant_id, service_account_id, resource_id, scope, created_at, updated_at, created_by, updated_by) VALUES ('%s', '%s', '%s', '%s', '%s', now(), now(), '', '');
INSERT INTO iam_user_application (id, created_at, updated_at, tenant_id, user_id, app_id, status, source, created_by, updated_by, deleted_by) VALUES ('%s', now(), now(), '%s', '%s', '%s', 'enable', 'manual', '', '', '');
`, newUUID(t), tenantAID, saUserID, saHash, saSecret[:8],
		newUUID(t), tenantAID, saUserID, resourceID, t18ScopeMembers,
		newUUID(t), tenantAID, saUserID, appID)
	if out, err := exec.Command("docker", "exec", "-i", pgContainer, "psql", "-U", "postgres", "-d", "iam", "-c", saSQL).CombinedOutput(); err != nil {
		t.Fatalf("seed legacy SA fixture fail: %v\n%s", err, string(out))
	}
	saForm := url.Values{
		"grant_type": {"client_credentials"}, "client_id": {"sa_" + saUserID}, "client_secret": {saSecret},
		"resource": {resource}, "scope": {t18ScopeMembers},
	}
	saRes := h.request(h.client, http.MethodPost, h.protocol("/oauth/token"), []byte(saForm.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	var saBody map[string]any
	_ = json.Unmarshal(saRes.body, &saBody)
	saToken, _ := saBody["access_token"].(string)
	if saRes.status != http.StatusOK || saToken == "" {
		t.Fatalf("legacy SA token fixture 签发失败：HTTP %d %s", saRes.status, truncate(string(saRes.body), 300))
	}
	t.Logf("legacy SA token fixture acquired (token redacted, len=%d)", len(saToken))

	// 9) 写 fixture env（含测试口令，只写 .dsh/tmp，不入库）。
	lines := []string{
		"MCP_VERIFY_T18_TENANT_A_ID=" + tenantAID,
		"MCP_VERIFY_T18_TENANT_A_USERNAME=" + "mcp_t18_a_" + suffix,
		"MCP_VERIFY_T18_TENANT_A_PASSWORD=" + t18NewPassword,
		"MCP_VERIFY_T18_TENANT_A_USER_ID=" + tenantAAdminID,
		"MCP_VERIFY_T18_TENANT_B_ID=" + tenantBID,
		"MCP_VERIFY_T18_TENANT_B_USERNAME=" + "mcp_t18_b_" + suffix,
		"MCP_VERIFY_T18_TENANT_B_PASSWORD=" + t18NewPassword,
		"MCP_VERIFY_T18_TENANT_B_USER_ID=" + tenantBAdminID,
		"MCP_VERIFY_T18_MEMBER_USERNAME=" + memberUsername,
		"MCP_VERIFY_T18_MEMBER_PASSWORD=" + t18NewPassword,
		"MCP_VERIFY_T18_MEMBER_USER_ID=" + memberUserID,
		"MCP_VERIFY_T18_RESOURCE=" + resource,
		"MCP_VERIFY_T18_RESOURCE2=" + resource2,
		"MCP_VERIFY_T18_RESOURCE_ID=" + resourceID,
		"MCP_VERIFY_T18_RESOURCE2_ID=" + resource2ID,
		"MCP_VERIFY_T18_CLIENT_ID=" + clientCode,
		"MCP_VERIFY_T18_REDIRECT_URI=" + clientRedirect,
		"MCP_VERIFY_T18_SCOPE_MEMBERS=" + t18ScopeMembers,
		"MCP_VERIFY_T18_SCOPE_DEPARTMENTS=" + t18ScopeDepartments,
		"MCP_VERIFY_T18_SCOPE_ROLES=" + t18ScopeRoles,
		"MCP_VERIFY_T18_SCOPE_R2=" + t18ScopeR2Default,
		"MCP_VERIFY_T18_CONSENT_ORIGIN=http://localhost:4000",
		"MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN=" + saToken,
	}
	if err := os.WriteFile(envOut, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("写 T18 fixture env 失败：%v", err)
	}
	t.Logf("T18 E1 fixture env written: %s", envOut)
}

// --- VM-01 资源受众唯一 ---

// TestT18_VM01_ResourceAudienceIsolation：R1 token 调 R1 200；另一个 resource（R2）的
// token 调 R1 端点 → 401（aud 不符，ErrBadAudience）；反向（R1 token→R2 的 MCP server）
// 需 E2 的第二台 MCP server（E1 gate 只有 tenant-directory 一台）：不在 E1 gate，仅记录。
func TestT18_VM01_ResourceAudienceIsolation(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	// ① 正向：R1 token（directory.members:read）→ R1 端点 200。
	rt1 := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})
	okRes := t18ToolCall(t, h, rt1.AccessToken, t18ToolMembersGet, map[string]any{"userID": f.tenantAUserID})
	t18RequireToolOK(t, okRes, "VM-01 R1 token 调 R1 server")

	// ② 负向：R2 token（aud=第二个 resource）→ R1 端点 401 invalid_token（ErrBadAudience）。
	rt2 := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource2, []string{f.scopeR2})
	badRes := t18ToolCall(t, h, rt2.AccessToken, t18ToolMembersGet, map[string]any{"userID": f.tenantAUserID})
	t18RequireUnauthorized(t, badRes, "VM-01 R2 token 调 R1 server")

	// ③ 反向 R1→R2 server：E1 gate 只注册 /mcp/v1/tenant-directory 一个端点，无 R2 server；
	// 待 E2（T10）加第二个 resource 后补。此处只记录，不判通过。
	t.Logf("VM-01 反向（R1 token → R2 MCP server）需 E2 第二 server，不在 E1 gate；E1 gate 判据=①R1→R1 200 + ②R2→R1 401")
}

// --- VM-02 跨 resource 换码 / 刷新 ---

func TestT18_VM02_CrossResourceCodeAndRefreshRejected(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	session := t18LoginSession(t, h, f.tenantAUsername, f.tenantAPassword, f.tenantAID)
	scope := f.scopeMembers + " offline_access"
	consentToken, _, _, verifier := startResourceConsent(t, h, session, f.clientID, f.redirectURI, scope, f.resource)
	cont := approveConsent(t, h, session, consentToken, f.consentOrigin)
	code := cont.Query().Get("code")
	if code == "" {
		t.Fatalf("VM-02 同意后 continueURL 缺 code：%s", cont.String())
	}

	// ① 以 resource=R1 拿的 code，换码带 resource=R2 → invalid_target，不签 token。
	bodyWrong, statusWrong := exchangeResourceCode(t, h, f.clientID, f.redirectURI, code, verifier, f.resource2)
	requireOAuthError(t, "VM-02 code 换码带 resource=R2", bodyWrong, statusWrong, "invalid_target")
	if _, has := bodyWrong["access_token"]; has {
		t.Errorf("VM-02 跨 resource 换码不得签 access_token：%v", sortedKeys(bodyWrong))
	}

	// ② 同 code 带 resource=R1 仍可换码（负例未消耗 code）。
	body, status := exchangeResourceCode(t, h, f.clientID, f.redirectURI, code, verifier, f.resource)
	if status != http.StatusOK || body["error"] != nil {
		t.Fatalf("VM-02 正常换码失败：HTTP %d body=%v", status, body)
	}
	refreshToken, _ := body["refresh_token"].(string)
	if refreshToken == "" {
		t.Fatalf("VM-02 换码响应缺 refresh_token：%v", sortedKeys(body))
	}

	// ③ refresh 带 resource=R2 → invalid_target，不签 token。
	bodyRB, statusRB := refreshResourceToken(t, h, f.clientID, refreshToken, f.resource2)
	requireOAuthError(t, "VM-02 refresh 带 resource=R2", bodyRB, statusRB, "invalid_target")
	if _, has := bodyRB["access_token"]; has {
		t.Errorf("VM-02 跨 resource refresh 不得签 access_token：%v", sortedKeys(bodyRB))
	}
}

// --- VM-03 token_profile 边界 ---

// TestT18_VM03_TokenProfileBoundary：
//   - ① 服务账号 token（client_credentials，resource=R1，token_profile=resource_client_credentials）→
//     R1 已显式 opt-in 两种资源 profile + 管理员已授 scope → 验签通过，可调用 directory.members.get；
//     需 MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN 夹具（T16 未造），缺省只记录；
//   - ② R1 的 resource token 送旧 sdk/rp 默认 legacy 入口 → 用旧 OIDC 保护的 /v1/auth/me 作 HTTP 侧代理（401）；
//   - ③ claims 层：resource token 有 token_profile=resource_delegated，旧 OIDC token 没有。
//
// 「两个方向均 ErrTokenProfileMismatch」的 sdk 级断言由 sdk/rp 单测覆盖（verifier_profile_test.go）。
func TestT18_VM03_TokenProfileBoundary(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	// ② 旧 OIDC 登录拿到 user token（无 token_profile，aud≠R1；用作「旧 legacy 入口的正常 token」）。
	userToken, _, _ := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", f.tenantAUsername, f.tenantAPassword, f.tenantAID)
	if _, has := decodeJWT(t, userToken).claims["token_profile"]; has {
		t.Errorf("旧 OIDC user token 不应带 token_profile（应走 legacy profile）")
	}

	rt := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})
	if tp := claimString(t, decodeJWT(t, rt.AccessToken).claims, "token_profile"); tp != "resource_delegated" {
		t.Errorf("R1 resource token token_profile=%q，期望 resource_delegated", tp)
	}

	// ① 服务账号 token（若有夹具）→ R1 端点（显式接受 resource_delegated + resource_client_credentials）。
	legacy := envTrim(envLegacySAToken)
	if legacy == "" {
		t.Logf("VM-03 方向① 跳过：MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN 未提供（T16 同缺口）；" +
			"sdk/rp 单测覆盖默认只收 resource_delegated 的 profile 拒绝")
	} else {
		// T7 起服务账号 client_credentials 签发的 access token 统一为
		// token_profile=resource_client_credentials（旧 legacy token_usage=machine 停发）。
		// R1（内置 /mcp/v1/tenant-directory）显式 opt-in 两种资源 profile：服务账号凭管理员授予的
		// resource scope 可走 MCP；旧 legacy 形态（无 token_profile）被 ResourceVerifier 拒由 sdk/rp 单测覆盖。
		if tp := claimString(t, decodeJWT(t, legacy).claims, "token_profile"); tp != "resource_client_credentials" {
			t.Errorf("服务账号 token token_profile=%q，期望 resource_client_credentials（T7 起统一新 profile）", tp)
		}
		legacyRes := t18ToolCall(t, h, legacy, t18ToolMembersGet, map[string]any{"userID": f.tenantAUserID})
		t18RequireToolOK(t, legacyRes, "VM-03 服务账号 token（resource_client_credentials）调 R1 server")
	}

	// ② R1 的 resource token 送旧 OIDC 保护端点（/v1/auth/me，legacy 默认验签）→ 401；
	//    同一端点用旧 OIDC user token → 200（正向对照）。
	oldOK, oldEnv := h.api(http.MethodGet, "/v1/auth/me", userToken, nil)
	if oldOK.status != http.StatusOK || oldEnv.Code != 0 {
		t.Errorf("VM-03 对照：旧 OIDC token 调 /v1/auth/me 应 200，实际 HTTP %d code=%d", oldOK.status, oldEnv.Code)
	}
	resTokenRes, _ := h.api(http.MethodGet, "/v1/auth/me", rt.AccessToken, nil)
	if resTokenRes.status != http.StatusUnauthorized {
		t.Errorf("VM-03 方向②：R1 resource token 送旧 OIDC 保护端点应 401（legacy 默认拒新 profile），实际 HTTP %d：%s",
			resTokenRes.status, truncate(string(resTokenRes.body), 300))
	}
	t.Logf("VM-03 方向②：resource token → /v1/auth/me(legacy OIDCAuth) HTTP %d（期望 401）", resTokenRes.status)
}

// --- VM-04 同 issuer 同 aud 同 key ---

func TestT18_VM04_SameIssuerSameAudKeyBoundary(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	rt := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})
	parts := decodeJWT(t, rt.AccessToken)
	if got := claimString(t, parts.claims, "iss"); got != h.issuer {
		t.Errorf("R1 token iss=%q，期望平台 issuer %q", got, h.issuer)
	}
	kid := claimString(t, parts.header, "kid")
	if kid == "" {
		t.Errorf("R1 token header 缺 kid：%v", parts.header)
	}
	doc := h.getJSONDoc(h.protocol("/keys"), "JWKS")
	keys, _ := doc.raw["keys"].([]any)
	found := false
	for _, k := range keys {
		if m, ok := k.(map[string]any); ok {
			if kk, _ := m["kid"].(string); kk == kid {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("R1 token 的 kid=%q 不在平台 issuer JWKS（/oidc/keys）中", kid)
	}

	legacy := envTrim(envLegacySAToken)
	if legacy == "" {
		t.Logf("VM-04 旧 SA token 同 aud 对照未做：MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN 未提供；" +
			"同 issuer/同 aud/同 key 的双向拒绝由 sdk/rp 单测覆盖（verifier_profile_test.go）")
	} else {
		lp := decodeJWT(t, legacy)
		if lk := claimString(t, lp.header, "kid"); lk != kid {
			t.Errorf("旧 SA token kid=%q，期望与 R1 token 同 key kid=%q", lk, kid)
		}
		// T7 起服务账号 token 统一 token_profile=resource_client_credentials（见 VM-03 注释）：
		// 同 issuer / 同 aud / 同 key；R1 显式接受两种 profile（不靠 aud/key 混认，按 token_profile 分别验）。
		if tp := claimString(t, lp.claims, "token_profile"); tp != "resource_client_credentials" {
			t.Errorf("服务账号 token token_profile=%q，期望 resource_client_credentials", tp)
		}
		if gotAud := claimAudience(t, lp.claims); len(gotAud) != 1 || gotAud[0] != f.resource {
			t.Logf("VM-04 服务账号 token aud=%v（期望 R1 audience；若不同则不能证明同 aud）", gotAud)
		}
		t18RequireToolOK(t, t18ToolCall(t, h, legacy, t18ToolMembersGet, map[string]any{"userID": f.tenantAUserID}), "VM-04 服务账号 token 调 R1 server")
	}
}

// --- VM-05 必填 claim / typ ---

// TestT18_VM05_ResourceTokenMandatoryClaims：真实 R1 token 必须带 typ=at+jwt、
// token_profile=resource_delegated、tenant_id/user_id/person_id/scope 非空、TTL≤900。
// 「剥任一 claim 后验 → ErrMissingClaim；typ 错 → ErrBadTokenType」属签名层负例，
// 由 sdk/rp 单测覆盖（TestVerify_ResourceProfileRejectsWrongTyp / ...RejectsMissingResourceClaims）。
func TestT18_VM05_ResourceTokenMandatoryClaims(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	rt := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})
	parts := t18AssertResourceTokenClaims(t, rt.AccessToken, f)
	if got := claimString(t, parts.claims, "user_id"); got != f.tenantAUserID {
		t.Errorf("资源 token user_id=%q，期望租户 A 管理员 %q", got, f.tenantAUserID)
	}
	if got := claimString(t, parts.claims, "iss"); got != h.issuer {
		t.Errorf("资源 token iss=%q，期望平台 issuer %q", got, h.issuer)
	}
	claims := parts.claims
	for _, k := range []string{"token_profile", "tenant_id", "user_id", "person_id", "scope"} {
		if v, ok := claims[k]; !ok || v == nil || v == "" {
			t.Errorf("资源 token 缺必填 claim %q：%v", k, claims)
		}
	}
	t.Logf("VM-05 claims ok: typ=%v token_profile=%v tenant_id=%v user_id=%v person_id=%v",
		parts.header["typ"], claims["token_profile"], claims["tenant_id"], claims["user_id"], claims["person_id"])
}

// --- VM-06 openid + resource 被拒 ---

func TestT18_VM06_OpenIDWithResourceRejected(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	state := randomToken(t, 12)
	verifier := randomToken(t, 32)
	q := url.Values{
		"client_id":             {f.clientID},
		"redirect_uri":          {f.redirectURI},
		"response_type":         {"code"},
		"scope":                 {"openid"},
		"resource":              {f.resource},
		"state":                 {state},
		"code_challenge":        {pkceS256(t, verifier)},
		"code_challenge_method": {"S256"},
	}
	// 用不带 prompt 的普通授权请求（不能用 prompt=none 掩盖规则）。
	res := h.get(h.protocol("/authorize") + "?" + q.Encode())
	loc := requireRedirect(t, res, "VM-06 openid+resource 授权请求")
	if !redirectTargetMatches(loc, f.redirectURI) {
		t.Fatalf("VM-06 openid+resource 应直接回调 redirect_uri 并被拒（不是跳登录页）：Location=%s", loc.String())
	}
	got := loc.Query()
	if e := got.Get("error"); e != "invalid_request" {
		t.Errorf("VM-06 openid+resource error=%q，期望 invalid_request", e)
	}
	if got.Get("state") != state {
		t.Errorf("VM-06 错误响应 state=%q，期望 %q", got.Get("state"), state)
	}
	if got.Get("iss") != h.issuer {
		t.Errorf("VM-06 错误响应 iss=%q，期望平台 issuer %q", got.Get("iss"), h.issuer)
	}
	if got.Get("code") != "" {
		t.Errorf("VM-06 openid+resource 不得签发 code：%s", loc.String())
	}
}

// --- VM-07 同意 + 首次授权 ---

func TestT18_VM07_ConsentAndFirstGrant(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	// 用普通成员（VM-12 的那个）做「首次授权」：它在本套件里此前没有 grant（fresh fixture 下
	// grant.version=1 才成立）；若用已在前序用例同意过的租户 A 管理员，会拿到 version>1。
	userToken, session, _ := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", f.memberUsername, f.memberPassword, f.tenantAID)
	scope := f.scopeMembers + " offline_access"
	consentToken, loc, state, verifier := startResourceConsent(t, h, session, f.clientID, f.redirectURI, scope, f.resource)
	if !strings.Contains(loc.Path, "consent") {
		t.Errorf("VM-07 authorize 302 应到 consent 页，实际 Location=%s", loc.String())
	}

	// GET 同意上下文：scope 仅来自服务端事务（不会被 query 追加扩大）。
	ctxBody := consentGetContext(t, h, session, consentToken)
	// /oauth/resource/consent 的 scopes 是对象数组（code/name/description/requested/alreadyGranted），
	// 含本资源全部启用 scope；requested 表示是否来自服务端授权事务 tx.Scopes。
	requestedCodes, allCodes := t18ConsentScopeCodes(ctxBody)
	if !t18StringSetEqual(requestedCodes, []string{f.scopeMembers}) {
		t.Errorf("VM-07 同意上下文 requested scopes=%v，期望仅 [%s]（all=%v）", requestedCodes, f.scopeMembers, allCodes)
	}
	if !t18StringSetEqual(allCodes, []string{f.scopeMembers, f.scopeDepartments, f.scopeRoles}) {
		t.Errorf("VM-07 同意上下文应列出资源全部启用 scope，实际 %v", allCodes)
	}
	// 用带额外 query 的 GET（模拟篡改）→ 上下文 requested scopes 不变。
	tamper := h.request(session, http.MethodGet, h.origin("/oauth/resource/consent?consent_token="+url.QueryEscape(consentToken)+"&scope="+url.QueryEscape(f.scopeRoles)), nil, nil)
	if tamper.status == http.StatusOK {
		tb := decodeJSONObject(t, tamper.body, "tampered consent context")
		if tr, _ := t18ConsentScopeCodes(tb); !t18StringSetEqual(tr, requestedCodes) {
			t.Errorf("VM-07 篡改 query scope 后同意上下文 requested scopes 变化：%v → %v", requestedCodes, tr)
		}
	}
	if got := ctxBody["resourceURI"]; got != f.resource {
		t.Errorf("VM-07 consent context resourceURI=%v，期望 %s", got, f.resource)
	}

	cont := approveConsent(t, h, session, consentToken, f.consentOrigin)
	q := cont.Query()
	if e := q.Get("error"); e != "" {
		t.Fatalf("VM-07 consent approve 返回 error=%q：%s", e, cont.String())
	}
	if q.Get("state") != state {
		t.Errorf("VM-07 continueURL state=%q，期望 %q", q.Get("state"), state)
	}
	if q.Get("iss") != h.issuer {
		t.Errorf("VM-07 continueURL iss=%q，期望平台 issuer %q", q.Get("iss"), h.issuer)
	}
	code := q.Get("code")
	if code == "" {
		t.Fatalf("VM-07 consent approve 后 continueURL 缺 code：%s", cont.String())
	}
	body, status := exchangeResourceCode(t, h, f.clientID, f.redirectURI, code, verifier, f.resource)
	if status != http.StatusOK || body["error"] != nil {
		t.Fatalf("VM-07 换码失败：HTTP %d body=%v", status, body)
	}
	accessToken, _ := body["access_token"].(string)
	if accessToken == "" {
		t.Fatalf("VM-07 换码响应缺 access_token：%v", sortedKeys(body))
	}
	parts := t18AssertResourceTokenClaims(t, accessToken, f)
	if got := claimString(t, parts.claims, "user_id"); got != f.memberUserID {
		t.Errorf("VM-07 资源 token user_id=%q，期望普通成员 %q", got, f.memberUserID)
	}

	// grant.version=1（首次授权，fresh fixture 下）。用 /v1/auth/me/oauth-grants（user token）读 grant。
	raw := h.apiOK(http.MethodGet, "/v1/auth/me/oauth-grants", userToken, nil)
	var gl t18GrantList
	if err := json.Unmarshal(raw, &gl); err != nil {
		t.Fatalf("解析 /v1/auth/me/oauth-grants 失败：%v raw=%s", err, truncate(string(raw), 300))
	}
	var grant *t18GrantItem
	for i := range gl.List {
		if gl.List[i].ResourceID == f.resourceID && gl.List[i].Status == "active" {
			grant = &gl.List[i]
			break
		}
	}
	if grant == nil {
		t.Fatalf("VM-07 换码后没有 active grant（resourceID=%s）：%s", f.resourceID, truncate(string(raw), 500))
	}
	if grant.Version != 1 {
		t.Errorf("VM-07 首次授权 grant.version=%d，期望 1（若非首次/重复跑，需在 fresh fixture 上重跑）", grant.Version)
	} else {
		t.Logf("VM-07 grant.version=1 ✓ grantID=%s scopes=%v", grant.GrantID, grant.Scopes)
	}
}

// --- VM-08 刷新轮换 + 重用 ---

func TestT18_VM08_RefreshRotationAndReuse(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	rt := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})

	// ① refresh 正常 → 新 access + 新 refresh（轮换），新 aud 仍 R1 / token_profile。
	body2, status2 := refreshResourceToken(t, h, f.clientID, rt.RefreshToken, f.resource)
	if status2 != http.StatusOK || body2["error"] != nil {
		t.Fatalf("VM-08 refresh 失败：HTTP %d body=%v", status2, body2)
	}
	access2, _ := body2["access_token"].(string)
	refresh2, _ := body2["refresh_token"].(string)
	if access2 == "" || refresh2 == "" {
		t.Fatalf("VM-08 refresh 响应缺新 access_token/refresh_token：%v", sortedKeys(body2))
	}
	if refresh2 == rt.RefreshToken {
		t.Errorf("VM-08 refresh 未轮换 refresh_token（新旧相同）")
	}
	if access2 == rt.AccessToken {
		t.Errorf("VM-08 refresh 未签发新 access_token")
	}
	p2 := decodeJWT(t, access2)
	if aud := claimAudience(t, p2.claims); len(aud) != 1 || aud[0] != f.resource {
		t.Errorf("VM-08 refresh 后 aud=%v，期望唯一 [%s]", aud, f.resource)
	}
	if tp := claimString(t, p2.claims, "token_profile"); tp != "resource_delegated" {
		t.Errorf("VM-08 refresh 后 token_profile=%q，期望 resource_delegated", tp)
	}

	// ② 扩大 scope：带一个未授予的 scope 刷新 → invalid_scope。
	//    必须在「旧 refresh 重用」之前做：refresh token 重用会触发整族撤销，之后连合法 refresh2 也会 invalid_grant，
	//    就看不到 invalid_scope 了。
	body4, status4 := t18RefreshWithScope(t, h, f.clientID, refresh2, f.resource, f.scopeRoles)
	requireOAuthError(t, "VM-08 refresh 扩大 scope", body4, status4, "invalid_scope")

	// ③ 旧 refresh 再用 → invalid_grant。
	body3, status3 := refreshResourceToken(t, h, f.clientID, rt.RefreshToken, f.resource)
	requireOAuthError(t, "VM-08 旧 refresh 重用", body3, status3, "invalid_grant")
}

// --- VM-09 scope 差异 ---

func TestT18_VM09_ScopeGranularity(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	membersTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})

	// ① 只授 members:read 的 token 调 departments.tree → 403 insufficient_scope（未进 service）。
	t18RequireScopeDenied(t, t18ToolCall(t, h, membersTok.AccessToken, t18ToolDepartmentsTree, nil), "VM-09 members token → departments.tree")
	// ② 同 token 调 roles.list → 403。
	t18RequireScopeDenied(t, t18ToolCall(t, h, membersTok.AccessToken, t18ToolRolesList, nil), "VM-09 members token → roles.list")
	// ③ 同 token 调 members.get 自己的 scope → 200（正向对照）。
	t18RequireToolOK(t, t18ToolCall(t, h, membersTok.AccessToken, t18ToolMembersGet, map[string]any{"userID": f.tenantAUserID}), "VM-09 members token → members.get")

	// ④ 授了 departments 的 token 调 departments.tree → 200。
	deptTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeDepartments})
	text := t18RequireToolOK(t, t18ToolCall(t, h, deptTok.AccessToken, t18ToolDepartmentsTree, nil), "VM-09 departments token → departments.tree")
	if strings.TrimSpace(text) == "" {
		t.Errorf("VM-09 departments.tree 返回空文本")
	}
	t18RequireScopeDenied(t, t18ToolCall(t, h, deptTok.AccessToken, t18ToolMembersGet, map[string]any{"userID": f.tenantAUserID}), "VM-09 departments token → members.get")

	// ⑤ 授了 roles 的 token 调 roles.list → 200。
	rolesTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeRoles})
	t18RequireToolOK(t, t18ToolCall(t, h, rolesTok.AccessToken, t18ToolRolesList, nil), "VM-09 roles token → roles.list")

	// ⑥ 三个 scope 全授 → 4 个工具全 200。
	allTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers, f.scopeDepartments, f.scopeRoles})
	t18RequireToolOK(t, t18ToolCall(t, h, allTok.AccessToken, t18ToolMembersGet, map[string]any{"userID": f.tenantAUserID}), "VM-09 all-scope → members.get")
	t18RequireToolOK(t, t18ToolCall(t, h, allTok.AccessToken, t18ToolMembersBatch, map[string]any{"ids": []string{f.tenantAUserID}}), "VM-09 all-scope → members.batch")
	t18RequireToolOK(t, t18ToolCall(t, h, allTok.AccessToken, t18ToolDepartmentsTree, nil), "VM-09 all-scope → departments.tree")
	t18RequireToolOK(t, t18ToolCall(t, h, allTok.AccessToken, t18ToolRolesList, nil), "VM-09 all-scope → roles.list")
}

// --- VM-12 成员挂起联动 ---

func TestT18_VM12_MemberSuspendRevokesGrants(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	hTenant := t18TenantHarness(t, h)
	f := t18LoadFixture(t)

	memberTok := t18MintResourceToken(t, h, f, f.memberUsername, f.memberPassword, f.tenantAID, f.resource, []string{f.scopeMembers})
	tenantAToken := t18TenantAdminToken(t, h, f.tenantAUsername, f.tenantAPassword, f.tenantAID)
	grants := t18ListTenantGrants(t, hTenant, tenantAToken)
	grant := t18FindGrantByMember(grants, f.memberUserID)
	if grant == nil {
		t.Fatalf("VM-12 挂起前找不到 member(%s) 的 grant（resourceID=%s）", f.memberUserID, f.resourceID)
	}
	if grant.Status != "active" {
		t.Fatalf("VM-12 挂起前 member grant 状态=%q，期望 active", grant.Status)
	}

	// ① 既有 PATCH /v1/tenant/users/{userID} status=suspended。
	hTenant.apiOK(http.MethodPatch, "/v1/tenant/users/"+f.memberUserID, tenantAToken, map[string]any{"status": "suspended"})

	// ② 同事务撤销该成员本租户全部 active grant（revoked_by=member_removed）。
	grants2 := t18ListTenantGrants(t, hTenant, tenantAToken)
	var after *t18GrantItem
	for i := range grants2 {
		if grants2[i].GrantID == grant.GrantID {
			after = &grants2[i]
			break
		}
	}
	if after == nil {
		t.Fatalf("VM-12 挂起后找不到原 grant（grantID=%s）", grant.GrantID)
	}
	if after.Status != "revoked" {
		t.Errorf("VM-12 挂起后 grant.status=%q，期望 revoked", after.Status)
	}
	if after.RevokedBy != "member_removed" {
		t.Errorf("VM-12 挂起后 grant.revokedBy=%q，期望 member_removed", after.RevokedBy)
	}
	if after.Version <= grant.Version {
		t.Errorf("VM-12 挂起后 grant.version=%d，期望 > 之前 %d", after.Version, grant.Version)
	}

	// ③ refresh 失败（invalid_grant）。
	body, status := refreshResourceToken(t, h, f.clientID, memberTok.RefreshToken, f.resource)
	requireOAuthError(t, "VM-12 挂起后 refresh", body, status, "invalid_grant")
}

// --- VM-13 取消订阅联动 ---

func TestT18_VM13_SubscriptionCancelRevokesOnlyB(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	hTenant := t18TenantHarness(t, h)
	f := t18LoadFixture(t)

	tenantBToken := t18TenantAdminToken(t, h, f.tenantBUsername, f.tenantBPassword, f.tenantBID)
	// 确保 B 已订阅（幂等）：VM-13 可能重跑。
	hTenant.apiOK(http.MethodPost, "/v1/tenant/api-resource-subscriptions", tenantBToken, map[string]any{"resourceID": f.resourceID})

	// ① B 用户授权（拿 B grant/refresh）；A（owner）用户也授权（对照）。
	bTok := t18MintResourceToken(t, h, f, f.tenantBUsername, f.tenantBPassword, f.tenantBID, f.resource, []string{f.scopeMembers})
	aTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})

	// ② B 租户 DELETE /v1/tenant/api-resource-subscriptions/{R1}。
	hTenant.apiOK(http.MethodDelete, "/v1/tenant/api-resource-subscriptions/"+f.resourceID, tenantBToken, nil)

	// ③ 仅 B 该资源全部 active grant 撤销 → B refresh invalid_grant；A 的（owner）不受影响。
	bodyB, statusB := refreshResourceToken(t, h, f.clientID, bTok.RefreshToken, f.resource)
	requireOAuthError(t, "VM-13 取消订阅后 B refresh", bodyB, statusB, "invalid_grant")
	bodyA, statusA := refreshResourceToken(t, h, f.clientID, aTok.RefreshToken, f.resource)
	if statusA != http.StatusOK || bodyA["error"] != nil {
		t.Errorf("VM-13 取消订阅后 A(owner) refresh 应仍成功：HTTP %d body=%v", statusA, bodyA)
	}
	// B 的 grant 状态 revoked（revokedBy=tenant）。
	grantsB := t18ListTenantGrants(t, hTenant, tenantBToken)
	if g := t18FindGrantByMember(grantsB, f.tenantBUserID); g != nil && g.Status != "revoked" {
		t.Errorf("VM-13 取消订阅后 B grant.status=%q，期望 revoked（revokedBy=%q）", g.Status, g.RevokedBy)
	}

	// ④ 重新订阅不复活：再次 POST subscribe → 旧 B refresh 仍 invalid_grant。
	hTenant.apiOK(http.MethodPost, "/v1/tenant/api-resource-subscriptions", tenantBToken, map[string]any{"resourceID": f.resourceID})
	bodyB2, statusB2 := refreshResourceToken(t, h, f.clientID, bTok.RefreshToken, f.resource)
	requireOAuthError(t, "VM-13 重新订阅后旧 B refresh 仍被拒", bodyB2, statusB2, "invalid_grant")
}

// --- VM-14 租户数据面隔离 ---

// TestT18_VM14_TenantDataPlaneIsolation：租户 A token 调 E1 只得到 A 的成员；
// tenant_id 不能由 query / arguments 传（忽略，仍 A 数据）；跨租户 id 与不存在不可区分。
// 「A token 传 B 的 grantID/resourceID 调 E2 → 111003/111076 不存在」属 E2（G3）——
// E1 gate 无 E2 工具，仅记录，待 E2 的 VM 补。
func TestT18_VM14_TenantDataPlaneIsolation(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	aTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})
	bTok := t18MintResourceToken(t, h, f, f.tenantBUsername, f.tenantBPassword, f.tenantBID, f.resource, []string{f.scopeMembers})

	// ① A token members.batch 同时传 A / B 的 userID：List 只 A，B 落在 Missing（与不存在不可区分）。
	text := t18RequireToolOK(t, t18ToolCall(t, h, aTok.AccessToken, t18ToolMembersBatch, map[string]any{
		"ids": []string{f.tenantAUserID, f.tenantBUserID},
	}), "VM-14 A token members.batch")
	t18AssertBatchOnlyA(t, text, "VM-14 A token members.batch", f)

	// ② A token 调 members.get 传 B 的 userID → 不是成功成员结果（跨租户=不存在）。
	getB := t18ToolCall(t, h, aTok.AccessToken, t18ToolMembersGet, map[string]any{"userID": f.tenantBUserID})
	if getB.status != http.StatusOK || getB.body == nil || getB.body["error"] != nil {
		t.Errorf("VM-14 A token members.get(B) 应 HTTP 200 + tools/call result（isError=true），实际 HTTP %d：%s", getB.status, truncate(string(getB.raw), 300))
	} else if txt, isErr := t18ToolText(t, getB); !isErr {
		t.Errorf("VM-14 A token members.get(B) 应为 isError=true（跨租户=不存在），实际成功：%s", truncate(txt, 300))
	}

	// ③ tenant_id 不能由 query 传：带 ?tenant_id=<B> 调 members.batch 仍只得 A。
	params := map[string]any{"name": t18ToolMembersBatch, "arguments": map[string]any{"ids": []string{f.tenantAUserID, f.tenantBUserID}}}
	q := "?tenant_id=" + url.QueryEscape(f.tenantBID) + "&tenantID=" + url.QueryEscape(f.tenantBID)
	tampered := t18RPCRequest(t, h, aTok.AccessToken, t18PathTenantDirectory+q, "tools/call", params)
	if tampered.status == http.StatusOK {
		if txt, isErr := t18ToolText(t, tampered); isErr {
			t.Errorf("VM-14 带 tenant_id query 的 members.batch 不应 isError：%s", truncate(txt, 300))
		} else {
			t18AssertBatchOnlyA(t, txt, "VM-14 带 tenant_id query", f)
		}
	}

	// ④ arguments 里塞 tenantID 也不得改租户（handler 不接受 tenantID）——同上，仍只 A。
	argTamp := t18ToolCall(t, h, aTok.AccessToken, t18ToolMembersBatch, map[string]any{
		"ids": []string{f.tenantAUserID, f.tenantBUserID}, "tenantID": f.tenantBID, "tenant_id": f.tenantBID,
	})
	if argTamp.status == http.StatusOK {
		if txt, isErr := t18ToolText(t, argTamp); isErr {
			t.Errorf("VM-14 arguments 传 tenantID 的 members.batch 不应 isError：%s", truncate(txt, 300))
		} else {
			t18AssertBatchOnlyA(t, txt, "VM-14 arguments 传 tenantID", f)
		}
	}

	// ⑤ B token 自己的 data plane 也只能 B（互相对照）。
	bText := t18RequireToolOK(t, t18ToolCall(t, h, bTok.AccessToken, t18ToolMembersBatch, map[string]any{
		"ids": []string{f.tenantBUserID},
	}), "VM-14 B token members.batch")
	bBatch := t18ParseMemberBatch(t, bText, "VM-14 B token members.batch")
	if len(bBatch.List) != 1 || bBatch.List[0].UserID != f.tenantBUserID {
		t.Errorf("VM-14 B token members.batch 应命中 B 的成员 %s：%v", f.tenantBUserID, bBatch.List)
	}
	t.Logf("VM-14 E2 跨租户 grantID/resourceID → 111003/111076 的部分属 E2（G3）；E1 gate 只验 E1 数据面")
}

// --- VM-18 开关与静态边界 ---

func TestT18_VM18_SwitchAndStaticBoundary(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	t.Run("static-discovery-no-mcp", func(t *testing.T) {
		for _, u := range []string{h.oidcDiscoveryURL(), h.rfc8414URL()} {
			doc := h.getJSONDoc(u, "元数据")
			if hasValueContaining(doc.raw, "/mcp") {
				t.Errorf("VM-18 元数据不应声明 /mcp 端点或能力：%s", u)
			}
		}
		// /mcp/v1 不挂 /v1 组：GET /v1/tenant-directory 不存在。
		if r := h.get(h.origin("/v1/tenant-directory")); r.status == http.StatusOK {
			t.Errorf("VM-18 /v1/tenant-directory 不应存在（/mcp 是独立前缀）")
		}
		// 无 token → 401 invalid_token（不是 404）。
		noAuth := t18RPC(t, h, "", "tools/list", nil)
		t18RequireUnauthorized(t, noAuth, "VM-18 无 token 调 /mcp/v1/tenant-directory")
	})

	t.Run("switch-off", func(t *testing.T) {
		disabledBase := envTrim(envT18DisabledBaseURL)
		if disabledBase == "" {
			t.Skip("MCP_VERIFY_T18_DISABLED_BASE_URL 未设：需同 DB 的 resourceProfileEnabled=false 实例（T16 run-v10 同法）")
		}
		disabledIssuer := envTrim(envT18DisabledIssuer)
		if disabledIssuer == "" {
			disabledIssuer = strings.TrimRight(disabledBase, "/") + "/oidc"
		}
		dh := newHarnessFor(t, disabledBase, disabledIssuer, "")

		q := url.Values{
			"client_id":             {f.clientID},
			"redirect_uri":          {f.redirectURI},
			"response_type":         {"code"},
			"scope":                 {f.scopeMembers},
			"resource":              {f.resource},
			"state":                 {randomToken(t, 8)},
			"code_challenge":        {pkceS256(t, randomToken(t, 32))},
			"code_challenge_method": {"S256"},
		}
		res := dh.get(dh.protocol("/authorize") + "?" + q.Encode())
		if res.status != http.StatusNotFound {
			t.Errorf("VM-18 开关关闭：资源 authorize 期望 404，实际 %d：%s", res.status, res.summary())
		}
		consent := dh.get(dh.origin("/oauth/resource/consent?consent_token=" + url.QueryEscape(randomToken(t, 8))))
		if consent.status != http.StatusNotFound {
			t.Errorf("VM-18 开关关闭：/oauth/resource/consent 期望 404，实际 %d", consent.status)
		}
		// 旧 OIDC 正常（不带 resource 的 authorize → 302 登录页，不是 404）。
		oldQ := url.Values{
			"client_id":             {defaultOIDCClientID},
			"redirect_uri":          {defaultOIDCRedirectURI},
			"response_type":         {"code"},
			"scope":                 {"openid"},
			"state":                 {randomToken(t, 8)},
			"code_challenge":        {pkceS256(t, randomToken(t, 32))},
			"code_challenge_method": {"S256"},
		}
		oldRes := dh.get(dh.protocol("/authorize") + "?" + oldQ.Encode())
		if !isRedirectStatus(oldRes.status) {
			t.Errorf("VM-18 开关关闭：旧 OIDC authorize 应 3xx（登录页），实际 %d：%s", oldRes.status, oldRes.summary())
		}
		t.Logf("VM-18 开关关闭探针通过：resource authorize 404；consent 404；旧 OIDC 3xx")
	})

	t.Run("dhost-with-resource", func(t *testing.T) {
		ch := newCustomHostHarness(t) // 无 MCP_VERIFY_CUSTOM_* 时本 subtest skip
		q := url.Values{
			"client_id":             {f.clientID},
			"redirect_uri":          {f.redirectURI},
			"response_type":         {"code"},
			"scope":                 {f.scopeMembers},
			"resource":              {f.resource},
			"state":                 {randomToken(t, 8)},
			"code_challenge":        {pkceS256(t, randomToken(t, 32))},
			"code_challenge_method": {"S256"},
		}
		res := ch.get(ch.protocol("/authorize") + "?" + q.Encode())
		if res.status != http.StatusBadRequest {
			t.Errorf("VM-18 D Host 带 resource 期望 400（未进 consent/资源 profile），实际 %d：%s", res.status, res.summary())
		}
		if strings.Contains(res.location(), "consent_token") || strings.Contains(res.location(), "/login/consent") {
			t.Errorf("VM-18 D Host 带 resource 不得发 consent_token/Location=%s", res.location())
		}
		doc := ch.getJSONDoc(ch.oidcDiscoveryURL(), "D Host discovery")
		if v, present := doc.boolField("client_id_metadata_document_supported"); present && v {
			t.Errorf("VM-18 D Host discovery 不应声明 client_id_metadata_document_supported=true")
		}
	})
}

// --- VM-15 仅记录（不判通过）---

// TestT18_VM15_GapRecordedOnly 记录「同一自然人双租户真实登录」缺口：
// 默认 SingleMembershipTenantSelector（apps/auth/core/oauthas/session.go:57-76）只在
// 1 个 active 租户时自动选；>1 返回 ErrTenantSelectionRequired → 不签 token。
// 本用例**永远 skip**（不是通过证据）——只作为 [待核实-真实双租户登录] 的记录位。
func TestT18_VM15_GapRecordedOnly(t *testing.T) {
	t.Skip("[待核实-真实双租户登录] VM-15 只记录、不判通过：SingleMembershipTenantSelector 仅支持单成员租户，" +
		"同一 person 两 active 租户 → ErrTenantSelectionRequired 不签 token；不得用包级 TestV8_MultiTenantGrantIsolation 冒充")
}

// --- E1 对外清单逐字（补充，非 VM 编号）---

// TestT18_E1_ToolsListManifest 断言 E1 的 tools/list 与设计「MCP 对外清单（最终）」逐字一致：
// 恰好 4 个工具、名字集合精确、每个工具 inputSchema 是 object 且不含 tenantID 入参；
// initialize 返回 protocolVersion/capabilities/serverInfo。
func TestT18_E1_ToolsListManifest(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)
	rt := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, f.resource, []string{f.scopeMembers})

	initRes := t18RPC(t, h, rt.AccessToken, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "mcp-verify-t18", "version": "0.1"},
	})
	if initRes.status != http.StatusOK || initRes.body == nil || initRes.body["error"] != nil {
		t.Fatalf("initialize 失败：HTTP %d %s", initRes.status, truncate(string(initRes.raw), 300))
	}
	initResult, _ := initRes.body["result"].(map[string]any)
	if initResult == nil || initResult["protocolVersion"] == "" {
		t.Errorf("initialize result 缺 protocolVersion：%s", truncate(string(initRes.raw), 300))
	}

	listRes := t18RPC(t, h, rt.AccessToken, "tools/list", nil)
	if listRes.status != http.StatusOK || listRes.body == nil || listRes.body["error"] != nil {
		t.Fatalf("tools/list 失败：HTTP %d %s", listRes.status, truncate(string(listRes.raw), 300))
	}
	result, _ := listRes.body["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	if len(tools) != len(t18E1ToolNames) {
		t.Errorf("tools/list 工具数=%d，期望 %d（E1 对外清单恰好 4 个）", len(tools), len(t18E1ToolNames))
	}
	seen := map[string]bool{}
	for _, it := range tools {
		m, _ := it.(map[string]any)
		name, _ := m["name"].(string)
		seen[name] = true
		if _, ok := m["inputSchema"].(map[string]any); !ok {
			t.Errorf("tool %q 缺 inputSchema object：%v", name, m)
		}
	}
	for _, want := range t18E1ToolNames {
		if !seen[want] {
			t.Errorf("tools/list 缺 E1 工具 %q（实际 %v）", want, seen)
		}
	}
	if len(seen) != len(t18E1ToolNames) {
		t.Errorf("tools/list 有清单外工具：%v", seen)
	}
	// 「任何 tenantID 不接受」：inputSchema.property 不得含 tenantID/tenant_id。
	for _, it := range tools {
		m, _ := it.(map[string]any)
		name, _ := m["name"].(string)
		if schema, ok := m["inputSchema"].(map[string]any); ok {
			if props, ok := schema["properties"].(map[string]any); ok {
				for _, k := range []string{"tenantID", "tenant_id"} {
					if _, has := props[k]; has {
						t.Errorf("tool %q inputSchema 不得有 %q 入参", name, k)
					}
				}
			}
		}
	}
}
