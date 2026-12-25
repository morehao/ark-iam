package mcpverify

// T19 E2（Write-side）E2E：tenant-oauth-governance + tenant-mcp-resource-admin。
//
// 覆盖：VM-10（scope 收缩）、VM-11（MCP 撤销）、VM-17（非 admin 100838）。
// 另：E2 对象级边界（跨租户 111003/111076）、读/写 scope 分离、tools/list 对外清单、
// mcp_resources.set_status 停用撤销（E2 步骤 4）作为补充。
//
// 依赖 T18 E1 fixture（MCP_VERIFY_T18_* env 由 TestT18_SetupE1Fixtures 写入）。T19 的 setup
// 在其基础上追加：tenant-oauth-governance 的 2 个 scope、tenant-mcp-resource-admin 资源
// 及 2 个 scope、B 订阅；T19 专用普通成员（VM-17）；introspection 用的机密客户端。
//
// env-gated（同 T18）：
//   - MCP_VERIFY_T19_SETUP=1 → TestT19_SetupE2Fixtures
//   - MCP_VERIFY_T19_FLOW=1  → 断言用例
//   - 承 T18 的 MCP_VERIFY_BASE_URL / MCP_VERIFY_ISSUER 与 MCP_VERIFY_T18_* env。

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
	envT19Setup  = "MCP_VERIFY_T19_SETUP"
	envT19Flow   = "MCP_VERIFY_T19_FLOW"
	envT19EnvOut = "MCP_VERIFY_T19_ENV_OUT"

	envT19GovResourceID    = "MCP_VERIFY_T19_GOV_RESOURCE_ID"
	envT19AdminResourceID  = "MCP_VERIFY_T19_ADMIN_RESOURCE_ID"
	envT19GovAudience      = "MCP_VERIFY_T19_GOV_AUDIENCE"
	envT19AdminAudience    = "MCP_VERIFY_T19_ADMIN_AUDIENCE"
	envT19MemberUsername   = "MCP_VERIFY_T19_MEMBER_USERNAME"
	envT19MemberPassword   = "MCP_VERIFY_T19_MEMBER_PASSWORD"
	envT19MemberUserID     = "MCP_VERIFY_T19_MEMBER_USER_ID"
	envT19ScopeExperiment  = "MCP_VERIFY_T19_SCOPE_EXPERIMENT"
	envT19IntrospectClient = "MCP_VERIFY_T19_INTROSPECT_CLIENT_ID"
	envT19IntrospectSecret = "MCP_VERIFY_T19_INTROSPECT_SECRET"

	t19PathGovernance    = "/mcp/v1/tenant-oauth-governance"
	t19PathResourceAdmin = "/mcp/v1/tenant-mcp-resource-admin"

	// tenant-oauth-governance（4 tools / 2 scope）
	t19ToolGrantsList             = "oauth_grants.list"
	t19ToolGrantsGet              = "oauth_grants.get"
	t19ToolGrantsRevoke           = "oauth_grants.revoke"
	t19ToolGrantsRevokeByResource = "oauth_grants.revoke_by_resource"
	t19ScopeGrantsRead            = "oauth_grants:read"
	t19ScopeGrantsRevoke          = "oauth_grants:revoke"

	// tenant-mcp-resource-admin（7 tools / 2 scope）
	t19ToolResourcesList        = "mcp_resources.list"
	t19ToolResourcesGet         = "mcp_resources.get"
	t19ToolResourcesListScopes  = "mcp_resources.list_scopes"
	t19ToolResourcesSetStatus   = "mcp_resources.set_status"
	t19ToolResourcesCreateScope = "mcp_resources.create_scope"
	t19ToolResourcesUpdateScope = "mcp_resources.update_scope"
	t19ToolResourcesDeleteScope = "mcp_resources.delete_scope"
	t19ScopeResourcesRead       = "mcp_resources:read"
	t19ScopeResourcesManage     = "mcp_resources:manage"

	t19ExperimentScopeDefault = "t19.experiment:read"
)

type t19Fixture struct {
	govResourceID      string
	adminResourceID    string
	govAudience        string
	adminAudience      string
	memberUsername     string
	memberPassword     string
	memberUserID       string
	scopeExperiment    string
	introspectClientID string
	introspectSecret   string
}

func t19RequireFlow(t *testing.T) {
	t.Helper()
	if envTrim(envT19Flow) != "1" {
		t.Skip("MCP_VERIFY_T19_FLOW!=1：T19 E2 断言默认跳过（需 T19 E2 fixture；skip 不算通过）")
	}
}

func t19LoadFixture(t *testing.T) *t19Fixture {
	t.Helper()
	return &t19Fixture{
		govResourceID:      mustEnv(t, envT19GovResourceID, "E2 tenant-oauth-governance resourceID（T19 setup 写）"),
		adminResourceID:    mustEnv(t, envT19AdminResourceID, "E2 tenant-mcp-resource-admin resourceID"),
		govAudience:        mustEnv(t, envT19GovAudience, "E2 tenant-oauth-governance audience"),
		adminAudience:      mustEnv(t, envT19AdminAudience, "E2 tenant-mcp-resource-admin audience"),
		memberUsername:     mustEnv(t, envT19MemberUsername, "T19 专用普通成员用户名（VM-17）"),
		memberPassword:     mustEnv(t, envT19MemberPassword, "T19 专用普通成员口令"),
		memberUserID:       mustEnv(t, envT19MemberUserID, "T19 专用普通成员 userID"),
		scopeExperiment:    envOr(envT19ScopeExperiment, t19ExperimentScopeDefault),
		introspectClientID: mustEnv(t, envT19IntrospectClient, "introspection 机密客户端 client_id"),
		introspectSecret:   mustEnv(t, envT19IntrospectSecret, "introspection 机密客户端 client_secret"),
	}
}

// --- 小工具 ---

type t19ScopeItem struct {
	ScopeID string `json:"scopeID"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Status  string `json:"status"`
}

func t19ListScopes(t *testing.T, hTenant *harness, token, resourceID string) []t19ScopeItem {
	t.Helper()
	raw := hTenant.apiOK(http.MethodGet, "/v1/tenant/mcp-resources/"+resourceID+"/scopes", token, nil)
	var out struct {
		List  []t19ScopeItem `json:"list"`
		Total int64          `json:"total"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("解析 scopes list 失败：%v raw=%s", err, truncate(string(raw), 300))
	}
	return out.List
}

func t19FindResourceIDByAudience(t *testing.T, hTenant *harness, token, audience string) string {
	t.Helper()
	raw := hTenant.apiOK(http.MethodGet, "/v1/tenant/mcp-resources?pageSize=100", token, nil)
	var out struct {
		List []struct {
			ResourceID string `json:"resourceID"`
			Audience   string `json:"audience"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return ""
	}
	for _, it := range out.List {
		if it.Audience == audience {
			return it.ResourceID
		}
	}
	return ""
}

func t19FindScopeByCode(scopes []t19ScopeItem, code string) *t19ScopeItem {
	for i := range scopes {
		if scopes[i].Code == code {
			return &scopes[i]
		}
	}
	return nil
}

func t19EnsureScope(t *testing.T, hTenant *harness, token, resourceID, code string) {
	t.Helper()
	if sc := t19FindScopeByCode(t19ListScopes(t, hTenant, token, resourceID), code); sc != nil {
		return
	}
	hTenant.apiOK(http.MethodPost, "/v1/tenant/mcp-resources/"+resourceID+"/scopes", token, map[string]any{
		"code": code, "name": code, "description": code + " (T19 E2 fixture)",
	})
}

func t19ToolCall(t *testing.T, h *harness, bearer, path, tool string, arguments map[string]any) *t18RPCResponse {
	t.Helper()
	params := map[string]any{"name": tool}
	if arguments != nil {
		params["arguments"] = arguments
	}
	return t18RPCRequest(t, h, bearer, path, "tools/call", params)
}

// t19RequireToolErrorContains 断言 tools/call 为 HTTP 200 + JSON-RPC result + isError=true，
// 且 text 含指定子串（如 100838 / 111003 / 111076）。
func t19RequireToolErrorContains(t *testing.T, res *t18RPCResponse, label, substr string) string {
	t.Helper()
	if res.status != http.StatusOK {
		t.Fatalf("%s：HTTP %d 期望 200（JSON-RPC tools/call result）：%s", label, res.status, truncate(string(res.raw), 300))
	}
	text, isErr := t18ToolText(t, res)
	if !isErr {
		t.Errorf("%s：期望 tools/call isError=true，实际成功 text=%s", label, truncate(text, 300))
	}
	if !strings.Contains(text, substr) {
		t.Errorf("%s：期望错误文本含 %q，实际 %q", label, substr, truncate(text, 300))
	}
	return text
}

func t19ParseJSONText(t *testing.T, text, label string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s：工具 result text 不是 JSON 对象：%v (%s)", label, err, truncate(text, 300))
	}
	return out
}

func t19HasString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func t19GrantIDs(list []t18GrantItem) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, g := range list {
		out[g.GrantID] = true
	}
	return out
}

// t19FindNewGrant 返回 after 里不在 before 中的 active grant（按 resourceID 过滤）。
func t19FindNewGrant(before, after []t18GrantItem, resourceID string) *t18GrantItem {
	old := t19GrantIDs(before)
	for i := range after {
		g := &after[i]
		if g.ResourceID == resourceID && g.Status == "active" && !old[g.GrantID] {
			return g
		}
	}
	return nil
}

func t19FindGrantByID(list []t18GrantItem, grantID string) *t18GrantItem {
	for i := range list {
		if list[i].GrantID == grantID {
			return &list[i]
		}
	}
	return nil
}

func t19Introspect(t *testing.T, h *harness, f *t19Fixture, token string) map[string]any {
	t.Helper()
	form := url.Values{
		"token":         {token},
		"client_id":     {f.introspectClientID},
		"client_secret": {f.introspectSecret},
	}
	res := h.request(h.client, http.MethodPost, h.protocol("/oauth/introspect"), []byte(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	if res.status != http.StatusOK {
		t.Fatalf("introspect HTTP %d：%s", res.status, truncate(string(res.body), 300))
	}
	return decodeJSONObject(t, res.body, "introspect 响应")
}

// --- T19 E2 fixture（在 T18 E1 fixture 之上追加） ---

// TestT19_SetupE2Fixtures：依赖 TestT18_SetupE1Fixtures 已跑并 source 其 fixture.env。
// 追加：tenant-oauth-governance 的 oauth_grants:revoke scope、tenant-mcp-resource-admin
// 资源（2 scope）、B 对两资源订阅、T19 普通成员（VM-17）、introspection 机密客户端。
func TestT19_SetupE2Fixtures(t *testing.T) {
	if envTrim(envT19Setup) != "1" {
		t.Skip("MCP_VERIFY_T19_SETUP!=1：T19 E2 fixture 创建默认跳过（由 T9 编排显式开启）")
	}
	h := newHarness(t)
	hTenant := t18TenantHarness(t, h)
	f := t18LoadFixture(t)
	envOut := mustEnv(t, envT19EnvOut, "T19 E2 fixture env 输出文件路径（.dsh/tmp/.../t19-fixture.env）")
	adminUser := mustEnv(t, envT16AdminUser, "平台 admin 用户名")
	adminPass := mustEnv(t, envT16AdminPass, "平台 admin 口令")

	adminToken, _, _ := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", adminUser, adminPass, "")
	tenantAToken := t18TenantAdminToken(t, h, f.tenantAUsername, f.tenantAPassword, f.tenantAID)
	tenantBToken := t18TenantAdminToken(t, h, f.tenantBUsername, f.tenantBPassword, f.tenantBID)

	// 1) appID 从已有 R1/R2 资源 detail 取（T18 fixture.env 未写 appID）。
	rdet := hTenant.apiDataMap(http.MethodGet, "/v1/tenant/mcp-resources/"+f.resource2ID, tenantAToken, nil)
	appID := dataString(t, rdet, "appID")
	t.Logf("appID=%s", appID)

	// 2) tenant-oauth-governance = T18 的 R2（audience 已对）；补 oauth_grants:revoke scope。
	if det := hTenant.apiDataMap(http.MethodGet, "/v1/tenant/mcp-resources/"+f.resource2ID, tenantAToken, nil); det["status"] != "enable" {
		t.Fatalf("tenant-oauth-governance（T18 R2）未处于 enable：%v", det["status"])
	}
	t19EnsureScope(t, hTenant, tenantAToken, f.resource2ID, t19ScopeGrantsRead)
	t19EnsureScope(t, hTenant, tenantAToken, f.resource2ID, t19ScopeGrantsRevoke)

	// 3) 新建 tenant-mcp-resource-admin 资源（同 host）并建 2 scope。
	u, err := url.Parse(f.resource)
	if err != nil || u.Host == "" {
		t.Fatalf("T18 RESOURCE 不是合法 URL：%v", err)
	}
	adminAudience := u.Scheme + "://" + u.Host + t19PathResourceAdmin
	adminResourceID := t19FindResourceIDByAudience(t, hTenant, tenantAToken, adminAudience)
	if adminResourceID == "" {
		admData := hTenant.apiDataMap(http.MethodPost, "/v1/tenant/mcp-resources", tenantAToken, map[string]any{
			"name": "MCP E2 tenant-mcp-resource-admin", "audience": adminAudience, "appID": appID,
			"description": "T19 E2 tenant-mcp-resource-admin fixture",
		})
		adminResourceID = dataString(t, admData, "resourceID")
	}
	admd := hTenant.apiDataMap(http.MethodGet, "/v1/tenant/mcp-resources/"+adminResourceID, tenantAToken, nil)
	if vs, _ := admd["verificationStatus"].(string); vs != "verified" {
		t.Fatalf("tenant-mcp-resource-admin 未自动 verified（实际 %q）：%v", vs, admd)
	}
	hTenant.apiOK(http.MethodPatch, "/v1/tenant/mcp-resources/"+adminResourceID+"/status", tenantAToken, map[string]any{"status": "enable"})
	t19EnsureScope(t, hTenant, tenantAToken, adminResourceID, t19ScopeResourcesRead)
	t19EnsureScope(t, hTenant, tenantAToken, adminResourceID, t19ScopeResourcesManage)

	// 4) 租户 B 订阅两个 E2 资源（跨租户对照 / 111003 用）。
	for _, rid := range []string{f.resource2ID, adminResourceID} {
		hTenant.apiOK(http.MethodPost, "/v1/tenant/api-resource-subscriptions", tenantBToken, map[string]any{"resourceID": rid})
	}

	// 5) T19 专用普通成员（T18 member 在 T18 VM-12 会被 suspend，不能复用）：无 admin 角色。
	rawTree := hTenant.apiOK(http.MethodGet, "/v1/tenant/departments/tree", tenantAToken, nil)
	var tree struct {
		List []struct {
			DepartmentID string `json:"departmentID"`
		} `json:"list"`
	}
	_ = json.Unmarshal(rawTree, &tree)
	if len(tree.List) == 0 {
		t.Fatalf("租户 A 部门树为空：%s", truncate(string(rawTree), 300))
	}
	memberUsername := "mcp_t19_member_" + letterSuffix(t, 8)
	userData := hTenant.apiDataMap(http.MethodPost, "/v1/tenant/users", tenantAToken, map[string]any{
		"name": "MCP T19 Member", "username": memberUsername,
		"primaryEmail":        memberUsername + "@example.test",
		"primaryDepartmentID": tree.List[0].DepartmentID,
	})
	memberUserID := dataString(t, userData, "userID")
	memberTemp, _ := userData["initialPassword"].(string)
	if memberTemp == "" {
		t.Fatalf("创建 T19 普通成员未返回 initialPassword：%v", userData)
	}
	t18ChangeTempPassword(t, h, memberUsername, memberTemp, t18NewPassword)
	t18GrantAppToUser(t, hTenant, tenantAToken, memberUserID, appID)
	t.Logf("T19 member: userID=%s username=%s", memberUserID, memberUsername)

	// 6) introspection 用机密客户端（client_secret_post）：public client 不能调 introspect。
	// client code 受 ClientCodePattern（^[a-z][a-z_]*$）约束：不能含数字。
	confCode := "mcp_conf_client_" + letterSuffix(t, 8)
	conf := h.apiDataMap(http.MethodPost, "/v1/platform/application-clients", adminToken, map[string]any{
		"appID": appID, "code": confCode, "name": "MCP T19 Introspect Client",
		"redirectURIs": []string{"http://127.0.0.1:18766/callback"},
		"grantTypes":   []string{"authorization_code", "refresh_token"}, "responseTypes": []string{"code"},
		"tokenEndpointAuthMethod": "client_secret_post", "requirePKCE": "enable",
		"allowResourceAuthorization": "enable", "accessTokenTTL": 900, "refreshTokenTTL": 2592000,
	})
	confRowID := dataString(t, conf, "applicationClientID")
	// 创建 secret 的 platform API 以 platform admin 的租户上下文校验 client 归属（该 client 属 tenant A）
	// 会报 100815「OAuth客户端不存在」；照 iam_domain 同款测试 SQL 夹具直接写 secret 行（sha256 hex）。
	introspectSecret := "t19confsecret" + letterSuffix(t, 8)
	confSecretHash := fmt.Sprintf("%x", sha256.Sum256([]byte(introspectSecret)))
	secSQL := fmt.Sprintf("INSERT INTO iam_application_client_secret (id, created_at, updated_at, application_client_id, name, value_hash, value_prefix, created_by, updated_by, deleted_by) VALUES ('%s', now(), now(), '%s', 't19 introspect secret', '%s', '%s', '', '', '');",
		newUUID(t), confRowID, confSecretHash, introspectSecret[:8])
	if out, err := exec.Command("docker", "exec", "-i", "mcp-t18-pg", "psql", "-U", "postgres", "-d", "iam", "-c", secSQL).CombinedOutput(); err != nil {
		t.Fatalf("seed application_client_secret SQL 失败：%v\n%s", err, string(out))
	}

	lines := []string{
		"MCP_VERIFY_T19_GOV_RESOURCE_ID=" + f.resource2ID,
		"MCP_VERIFY_T19_ADMIN_RESOURCE_ID=" + adminResourceID,
		"MCP_VERIFY_T19_GOV_AUDIENCE=" + f.resource2,
		"MCP_VERIFY_T19_ADMIN_AUDIENCE=" + adminAudience,
		"MCP_VERIFY_T19_MEMBER_USERNAME=" + memberUsername,
		"MCP_VERIFY_T19_MEMBER_PASSWORD=" + t18NewPassword,
		"MCP_VERIFY_T19_MEMBER_USER_ID=" + memberUserID,
		"MCP_VERIFY_T19_SCOPE_EXPERIMENT=" + t19ExperimentScopeDefault,
		"MCP_VERIFY_T19_INTROSPECT_CLIENT_ID=" + confCode,
		"MCP_VERIFY_T19_INTROSPECT_SECRET=" + introspectSecret,
	}
	if err := os.WriteFile(envOut, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("写 T19 fixture env 失败：%v", err)
	}
	t.Logf("T19 E2 fixture env written: %s", envOut)
}

// --- E2 对外清单（tools/list） ---

var t19GovToolNames = []string{t19ToolGrantsList, t19ToolGrantsGet, t19ToolGrantsRevoke, t19ToolGrantsRevokeByResource}

var t19AdminToolNames = []string{
	t19ToolResourcesList, t19ToolResourcesGet, t19ToolResourcesListScopes,
	t19ToolResourcesSetStatus, t19ToolResourcesCreateScope, t19ToolResourcesUpdateScope, t19ToolResourcesDeleteScope,
}

func t19ToolNamesFromList(t *testing.T, res *t18RPCResponse, label string) []string {
	t.Helper()
	if res.status != http.StatusOK || res.body == nil || res.body["error"] != nil {
		t.Fatalf("%s tools/list 失败：HTTP %d %s", label, res.status, truncate(string(res.raw), 300))
	}
	result, _ := res.body["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	names := make([]string, 0, len(tools))
	for _, it := range tools {
		m, _ := it.(map[string]any)
		name, _ := m["name"].(string)
		names = append(names, name)
		if _, ok := m["inputSchema"].(map[string]any); !ok {
			t.Errorf("%s tool %q 缺 inputSchema object：%v", label, name, m)
		}
	}
	return names
}

func t19StringSetEqual(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	m := make(map[string]int, len(got))
	for _, s := range got {
		m[s]++
	}
	for _, s := range want {
		if m[s] == 0 {
			return false
		}
		m[s]--
	}
	return true
}

// TestT19_E2_ToolsListManifest：两个 E2 resource 的 tools/list 与设计对外清单逐字一致
// （tenant-oauth-governance 4 个 / tenant-mcp-resource-admin 7 个）。
func TestT19_E2_ToolsListManifest(t *testing.T) {
	t19RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)
	g := t19LoadFixture(t)

	govTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRead})
	govRes := t18RPCRequest(t, h, govTok.AccessToken, t19PathGovernance, "tools/list", nil)
	if names := t19ToolNamesFromList(t, govRes, "tenant-oauth-governance"); !t19StringSetEqual(names, t19GovToolNames) {
		t.Errorf("tenant-oauth-governance tools/list=%v，期望 %v", names, t19GovToolNames)
	}

	adminTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.adminAudience, []string{t19ScopeResourcesRead})
	adminRes := t18RPCRequest(t, h, adminTok.AccessToken, t19PathResourceAdmin, "tools/list", nil)
	if names := t19ToolNamesFromList(t, adminRes, "tenant-mcp-resource-admin"); !t19StringSetEqual(names, t19AdminToolNames) {
		t.Errorf("tenant-mcp-resource-admin tools/list=%v，期望 %v", names, t19AdminToolNames)
	}
}

// --- VM-10 scope 收缩 ---

// TestT19_VM10_ScopeShrinkViaMcp：
//
//	mcp_resources:manage 的 token → mcp_resources.create_scope 建实验 scope → 同意一个含该
//	scope 的 grant → mcp_resources.update_scope(status=disable) 停用实验 scope
//	→ 该 grant version+1、scopes 不再含该 code、旧 refresh invalid_grant；
//	重新同意时 consent 上下文不再出现该 scope。
func TestT19_VM10_ScopeShrinkViaMcp(t *testing.T) {
	t19RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)
	g := t19LoadFixture(t)
	hTenant := t18TenantHarness(t, h)
	tenantAToken := t18TenantAdminToken(t, h, f.tenantAUsername, f.tenantAPassword, f.tenantAID)

	manageTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.adminAudience, []string{t19ScopeResourcesManage})

	// 1) 用 E2 mcp_resources.create_scope 建实验 scope（tenant-oauth-governance 上）。
	createRes := t19ToolCall(t, h, manageTok.AccessToken, t19PathResourceAdmin, t19ToolResourcesCreateScope, map[string]any{
		"resourceID": g.govResourceID, "code": g.scopeExperiment,
		"name": "T19 experiment scope", "description": "VM-10 scope shrink experiment",
	})
	createText := t18RequireToolOK(t, createRes, "VM-10 mcp_resources.create_scope")
	createObj := t19ParseJSONText(t, createText, "VM-10 create_scope")
	scopeID, _ := createObj["scopeID"].(string)
	if scopeID == "" {
		t.Fatalf("VM-10 create_scope 未返回 scopeID：%s", truncate(createText, 300))
	}
	t.Logf("VM-10 experiment scope: code=%s scopeID=%s", g.scopeExperiment, scopeID)

	// 2) 同意一个含实验 scope 的 grant（oauth_grants:read + experiment）。
	// 该租户 A admin 对 gov 资源的 grant 是 (issuer,tenant,person,client,resource) 唯一一行：
	// 前序用例可能已建过它（如 ToolsListManifest 的 read token）→ 不能用「新 grant 差集」，
	// 要在 after 列表里按「scopes 含实验 scope」定位同一行。
	expTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience,
		[]string{t19ScopeGrantsRead, g.scopeExperiment})
	after := t18ListTenantGrants(t, hTenant, tenantAToken)
	var grant *t18GrantItem
	for i := range after {
		if after[i].ResourceID == g.govResourceID && after[i].Status == "active" && t19HasString(after[i].Scopes, g.scopeExperiment) {
			grant = &after[i]
			break
		}
	}
	if grant == nil {
		t.Fatalf("VM-10 未找到含实验 scope 的 active grant（resourceID=%s）", g.govResourceID)
	}
	verBefore := grant.Version

	// 3) 用 mcp_resources:manage 调 mcp_resources.update_scope(status=disable)。
	updRes := t19ToolCall(t, h, manageTok.AccessToken, t19PathResourceAdmin, t19ToolResourcesUpdateScope, map[string]any{
		"resourceID": g.govResourceID, "scopeID": scopeID, "status": "disable",
	})
	updText := t18RequireToolOK(t, updRes, "VM-10 mcp_resources.update_scope(disable)")
	if strings.TrimSpace(updText) != "null" {
		t.Errorf("VM-10 update_scope 成功结果文本=%q，期望 \"null\"", truncate(updText, 120))
	}

	// 4) 该 grant：version+1、scopes 不再含该 code。
	after2 := t18ListTenantGrants(t, hTenant, tenantAToken)
	g2 := t19FindGrantByID(after2, grant.GrantID)
	if g2 == nil {
		t.Fatalf("VM-10 停用 scope 后找不到原 grant（%s）", grant.GrantID)
	}
	if g2.Version != verBefore+1 {
		t.Errorf("VM-10 停用 scope 后 grant.version=%d，期望 %d（+1）", g2.Version, verBefore+1)
	}
	if t19HasString(g2.Scopes, g.scopeExperiment) {
		t.Errorf("VM-10 停用 scope 后 grant.scopes 仍含 %q：%v", g.scopeExperiment, g2.Scopes)
	}

	// 5) 该 grant 旧 refresh → invalid_grant。
	body, status := refreshResourceToken(t, h, f.clientID, expTok.RefreshToken, g.govAudience)
	requireOAuthError(t, "VM-10 停用 scope 后 refresh", body, status, "invalid_grant")

	// 6) 重新同意：consent 上下文不再出现该 scope（scope 已 disable，列表只剩启用 scope）。
	consentToken, _, _, _ := startResourceConsent(t, h, expTok.Session, f.clientID, f.redirectURI, t19ScopeGrantsRead+" offline_access", g.govAudience)
	ctxBody := consentGetContext(t, h, expTok.Session, consentToken)
	requested, all := t18ConsentScopeCodes(ctxBody)
	if t19HasString(all, g.scopeExperiment) {
		t.Errorf("VM-10 停用后 consent 上下文仍出现 %q：%v", g.scopeExperiment, all)
	}
	if t19HasString(requested, g.scopeExperiment) {
		t.Errorf("VM-10 停用后 consent requested 含 %q：%v", g.scopeExperiment, requested)
	}

	// 7) 补：list_scopes 应显示该 scope status=disable（管理读视图）。
	readTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.adminAudience, []string{t19ScopeResourcesRead})
	lsRes := t19ToolCall(t, h, readTok.AccessToken, t19PathResourceAdmin, t19ToolResourcesListScopes, map[string]any{"resourceID": g.govResourceID})
	lsText := t18RequireToolOK(t, lsRes, "VM-10 mcp_resources.list_scopes")
	var ls struct {
		List []t19ScopeItem `json:"list"`
	}
	if err := json.Unmarshal([]byte(lsText), &ls); err == nil {
		if sc := t19FindScopeByCode(ls.List, g.scopeExperiment); sc != nil && sc.Status != "disable" {
			t.Errorf("VM-10 list_scopes 中实验 scope status=%q，期望 disable", sc.Status)
		}
	} else {
		t.Logf("VM-10 list_scopes result 解析跳过：%v", err)
	}
}

// --- VM-11 通过 MCP 撤销 ---

// TestT19_VM11_RevokeViaMcp：oauth_grants:read 读列表/详情 → 用 oauth_grants:revoke 的
// grant 调 oauth_grants.revoke(grantID=G_target) → 目标 grant 撤销、旧 refresh invalid_grant、
// introspect active=false、再次授权需重新同意。
func TestT19_VM11_RevokeViaMcp(t *testing.T) {
	t19RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)
	g := t19LoadFixture(t)
	hTenant := t18TenantHarness(t, h)
	tenantAToken := t18TenantAdminToken(t, h, f.tenantAUsername, f.tenantAPassword, f.tenantAID)

	// 0) 读 grant 列表（只读 scope）。
	readTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRead})

	// 目标 grant：tenant A admin 对 gov 的 grant 唯一一行（前序用例已经建过 → 按 active 定位，不按差集）。
	grants0 := t18ListTenantGrants(t, hTenant, tenantAToken)
	var target *t18GrantItem
	for i := range grants0 {
		if grants0[i].ResourceID == g.govResourceID && grants0[i].Status == "active" && grants0[i].TenantMemberID == f.tenantAUserID {
			target = &grants0[i]
			break
		}
	}
	if target == nil {
		t.Fatalf("VM-11 未找到 tenantA admin 的 gov active grant（resourceID=%s）", g.govResourceID)
	}
	targetTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRead})
	if cur := t19FindGrantByID(t18ListTenantGrants(t, hTenant, tenantAToken), target.GrantID); cur == nil || cur.Status != "active" {
		t.Fatalf("VM-11 目标 grant 在 mint 后不是 active：%+v", cur)
	}

	// 1) oauth_grants.list 能看到目标 grant。
	listText := t18RequireToolOK(t, t19ToolCall(t, h, readTok.AccessToken, t19PathGovernance, t19ToolGrantsList, map[string]any{
		"resourceID": g.govResourceID, "pageSize": 100,
	}), "VM-11 oauth_grants.list")
	if !strings.Contains(listText, target.GrantID) {
		t.Errorf("VM-11 oauth_grants.list 未列出目标 grant %s：%s", target.GrantID, truncate(listText, 300))
	}

	// 2) oauth_grants.get 返回详情（含 requestIDs）。
	getText := t18RequireToolOK(t, t19ToolCall(t, h, readTok.AccessToken, t19PathGovernance, t19ToolGrantsGet, map[string]any{
		"grantID": target.GrantID,
	}), "VM-11 oauth_grants.get")
	getObj := t19ParseJSONText(t, getText, "VM-11 oauth_grants.get")
	if got, _ := getObj["grantID"].(string); got != target.GrantID {
		t.Errorf("VM-11 oauth_grants.get grantID=%q，期望 %q", got, target.GrantID)
	}
	if _, has := getObj["requestIDs"]; !has {
		t.Errorf("VM-11 oauth_grants.get 缺 requestIDs：%s", truncate(getText, 300))
	}

	// 3) 用 oauth_grants:revoke 的 grant 调 oauth_grants.revoke(grantID)。
	revokeTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRevoke})
	revText := t18RequireToolOK(t, t19ToolCall(t, h, revokeTok.AccessToken, t19PathGovernance, t19ToolGrantsRevoke, map[string]any{
		"grantID": target.GrantID,
	}), "VM-11 oauth_grants.revoke")
	revObj := t19ParseJSONText(t, revText, "VM-11 oauth_grants.revoke")
	if n := t19NumberInt(revObj["revokedGrants"]); n < 1 {
		t.Errorf("VM-11 oauth_grants.revoke revokedGrants=%v，期望 ≥1：%s", revObj["revokedGrants"], truncate(revText, 300))
	}

	// 4) 目标 grant 已撤销。
	after2 := t18ListTenantGrants(t, hTenant, tenantAToken)
	if got := t19FindGrantByID(after2, target.GrantID); got == nil || got.Status == "active" {
		t.Errorf("VM-11 revoke 后目标 grant 仍 active 或丢失：%+v", got)
	}

	// 5) 旧 refresh → invalid_grant。
	body, status := refreshResourceToken(t, h, f.clientID, targetTok.RefreshToken, g.govAudience)
	requireOAuthError(t, "VM-11 revoke 后旧 refresh", body, status, "invalid_grant")

	// 6) introspect 旧 access token → active=false（机密客户端 client_secret_post）。
	intro := t19Introspect(t, h, g, targetTok.AccessToken)
	if active, ok := intro["active"].(bool); !ok || active {
		t.Errorf("VM-11 revoke 后 introspect active=%v（期望 false）：%v", intro["active"], intro)
	}

	// 7) 再次 authorize：必须重新进同意页（不能直接给 code）。
	ct2, _, _, _ := startResourceConsent(t, h, targetTok.Session, f.clientID, f.redirectURI, t19ScopeGrantsRead+" offline_access", g.govAudience)
	if ct2 == "" {
		t.Errorf("VM-11 revoke 后重新 authorize 没有再进 consent")
	}
}

// --- VM-17 服务层二级鉴权不被绕过 ---

func TestT19_VM17_NonAdminGets100838(t *testing.T) {
	t19RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)
	g := t19LoadFixture(t)

	// 租户 A 普通成员（非 admin_type=admin）拿 E2 token（scope 足够）。
	memberTok := t18MintResourceToken(t, h, f, g.memberUsername, g.memberPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRead})
	parts := decodeJWT(t, memberTok.AccessToken)
	if got := claimString(t, parts.claims, "user_id"); got != g.memberUserID {
		t.Fatalf("VM-17 member token user_id=%q，期望 T19 普通成员 %q", got, g.memberUserID)
	}
	// VM-17：调 oauth_grants.list → service 既有 100838（不是 200 成功、不是 scope 错）。
	res := t19ToolCall(t, h, memberTok.AccessToken, t19PathGovernance, t19ToolGrantsList, map[string]any{})
	text := t19RequireToolErrorContains(t, res, "VM-17 普通成员调 oauth_grants.list", "100838")
	if strings.Contains(text, "insufficient_scope") {
		t.Errorf("VM-17 不应是 scope 错，实际：%s", truncate(text, 300))
	}
	if strings.Contains(text, "\"list\"") {
		t.Errorf("VM-17 不应返回列表成功体：%s", truncate(text, 300))
	}

	// 对照：同租户 admin 的 read token 调同一工具成功。
	adminRead := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRead})
	t18RequireToolOK(t, t19ToolCall(t, h, adminRead.AccessToken, t19PathGovernance, t19ToolGrantsList, map[string]any{}), "VM-17 对照 admin oauth_grants.list")
}

func t19NumberInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case int:
		return x
	}
	return 0
}

// --- E2 读/写 scope 分离 ---

func TestT19_E2_ReadWriteScopeSeparation(t *testing.T) {
	t19RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)
	g := t19LoadFixture(t)

	govRead := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRead})
	// 只读 token 调写工具 → 403 insufficient_scope（runtime 先判，不进 service）。
	t18RequireScopeDenied(t, t19ToolCall(t, h, govRead.AccessToken, t19PathGovernance, t19ToolGrantsRevoke, map[string]any{"grantID": "dummy"}), "T19 只读 token → oauth_grants.revoke")
	t18RequireScopeDenied(t, t19ToolCall(t, h, govRead.AccessToken, t19PathGovernance, t19ToolGrantsRevokeByResource, map[string]any{"resourceID": g.govResourceID}), "T19 只读 token → oauth_grants.revoke_by_resource")

	adminRead := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.adminAudience, []string{t19ScopeResourcesRead})
	t18RequireScopeDenied(t, t19ToolCall(t, h, adminRead.AccessToken, t19PathResourceAdmin, t19ToolResourcesUpdateScope, map[string]any{"resourceID": g.govResourceID, "scopeID": "dummy", "status": "disable"}), "T19 只读 token → mcp_resources.update_scope")
	t18RequireScopeDenied(t, t19ToolCall(t, h, adminRead.AccessToken, t19PathResourceAdmin, t19ToolResourcesSetStatus, map[string]any{"resourceID": g.adminResourceID, "status": "disable"}), "T19 只读 token → mcp_resources.set_status")

	// 反向：只有写 scope 的 token 调读工具 → 403。
	govRevokeOnly := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRevoke})
	t18RequireScopeDenied(t, t19ToolCall(t, h, govRevokeOnly.AccessToken, t19PathGovernance, t19ToolGrantsList, map[string]any{}), "T19 写-only token → oauth_grants.list")
	adminManageOnly := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.adminAudience, []string{t19ScopeResourcesManage})
	t18RequireScopeDenied(t, t19ToolCall(t, h, adminManageOnly.AccessToken, t19PathResourceAdmin, t19ToolResourcesList, map[string]any{}), "T19 写-only token → mcp_resources.list")
}

// --- E2 对象级边界：跨租户 111003 / 111076 ---

func TestT19_E2_ObjectBoundary(t *testing.T) {
	t19RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)
	g := t19LoadFixture(t)
	hTenant := t18TenantHarness(t, h)

	tenantBToken := t18TenantAdminToken(t, h, f.tenantBUsername, f.tenantBPassword, f.tenantBID)

	// 建一个租户 B 的 grant（用于跨租户 grantID 111003）。
	bGovTok := t18MintResourceToken(t, h, f, f.tenantBUsername, f.tenantBPassword, f.tenantBID, g.govAudience, []string{t19ScopeGrantsRead})
	bGrants := t18ListTenantGrants(t, hTenant, tenantBToken)
	var bGrant *t18GrantItem
	for i := range bGrants {
		if bGrants[i].ResourceID == g.govResourceID && bGrants[i].Status == "active" && bGrants[i].TenantMemberID == f.tenantBUserID {
			bGrant = &bGrants[i]
			break
		}
	}
	if bGrant == nil {
		t.Fatalf("T19 对象边界：未找到 B 的 gov grant")
	}

	// A admin token（read+revoke）传 B 的 grantID → 111003（按不存在）。
	aGovAdmin := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.govAudience, []string{t19ScopeGrantsRead, t19ScopeGrantsRevoke})
	t19RequireToolErrorContains(t, t19ToolCall(t, h, aGovAdmin.AccessToken, t19PathGovernance, t19ToolGrantsGet, map[string]any{"grantID": bGrant.GrantID}), "T19 跨租户 grant get", "111003")
	t19RequireToolErrorContains(t, t19ToolCall(t, h, aGovAdmin.AccessToken, t19PathGovernance, t19ToolGrantsRevoke, map[string]any{"grantID": bGrant.GrantID}), "T19 跨租户 grant revoke", "111003")
	// B 的 grant 应仍 active（A 的跨租户 revoke 被拒）。
	if after := t19FindGrantByID(t18ListTenantGrants(t, hTenant, tenantBToken), bGrant.GrantID); after == nil || after.Status != "active" {
		t.Errorf("T19 跨租户 revoke 不应产生效果：%+v", after)
	}
	_ = bGovTok

	// 跨租户 resourceID → 111076：B token 调 A 的 admin 资源 / gov 资源（需要 B 的读 scope token）。
	bAdminRead := t18MintResourceToken(t, h, f, f.tenantBUsername, f.tenantBPassword, f.tenantBID, g.adminAudience, []string{t19ScopeResourcesRead})
	t19RequireToolErrorContains(t, t19ToolCall(t, h, bAdminRead.AccessToken, t19PathResourceAdmin, t19ToolResourcesGet, map[string]any{"resourceID": g.adminResourceID}), "T19 B token 调 A admin 资源", "111076")
	bAdminManage := t18MintResourceToken(t, h, f, f.tenantBUsername, f.tenantBPassword, f.tenantBID, g.adminAudience, []string{t19ScopeResourcesManage})
	t19RequireToolErrorContains(t, t19ToolCall(t, h, bAdminManage.AccessToken, t19PathResourceAdmin, t19ToolResourcesSetStatus, map[string]any{"resourceID": g.adminResourceID, "status": "disable"}), "T19 B token set_status A 资源", "111076")
	t19RequireToolErrorContains(t, t19ToolCall(t, h, bAdminManage.AccessToken, t19PathResourceAdmin, t19ToolResourcesUpdateScope, map[string]any{"resourceID": g.adminResourceID, "scopeID": "dummy", "status": "disable"}), "T19 B token update_scope A 资源", "111076")
}

// --- 补充：mcp_resources.set_status disable 撤销该资源全部 active grant；enable 不复活 ---

func TestT19_E2_SetStatusDisableRevokes(t *testing.T) {
	t19RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)
	g := t19LoadFixture(t)
	hTenant := t18TenantHarness(t, h)
	tenantAToken := t18TenantAdminToken(t, h, f.tenantAUsername, f.tenantAPassword, f.tenantAID)

	manageTok := t18MintResourceToken(t, h, f, f.tenantAUsername, f.tenantAPassword, f.tenantAID, g.adminAudience, []string{t19ScopeResourcesManage})
	// 确认现有该资源 active grants 至少包含 manage grant 本身。
	before := t18ListTenantGrants(t, hTenant, tenantAToken)
	activeBefore := 0
	var anyGrant *t18GrantItem
	for i := range before {
		if before[i].ResourceID == g.adminResourceID && before[i].Status == "active" {
			activeBefore++
			if anyGrant == nil {
				anyGrant = &before[i]
			}
		}
	}
	if activeBefore == 0 || anyGrant == nil {
		t.Fatalf("T19 set_status：admin 资源没有 active grant，无法验证")
	}

	// 用 manage token 调 set_status(disable) → 成功文本 null。
	stRes := t19ToolCall(t, h, manageTok.AccessToken, t19PathResourceAdmin, t19ToolResourcesSetStatus, map[string]any{
		"resourceID": g.adminResourceID, "status": "disable",
	})
	stText := t18RequireToolOK(t, stRes, "T19 mcp_resources.set_status(disable)")
	if strings.TrimSpace(stText) != "null" {
		t.Errorf("T19 set_status 成功结果文本=%q，期望 \"null\"", truncate(stText, 120))
	}

	after := t18ListTenantGrants(t, hTenant, tenantAToken)
	activeAfter := 0
	for i := range after {
		if after[i].ResourceID == g.adminResourceID && after[i].Status == "active" {
			activeAfter++
		}
	}
	if activeAfter != 0 {
		t.Errorf("T19 set_status(disable) 后 admin 资源仍有 %d 个 active grant", activeAfter)
	}
	if got := t19FindGrantByID(after, anyGrant.GrantID); got == nil || got.Status == "active" {
		t.Errorf("T19 set_status(disable) 后原 grant 未撤销：%+v", got)
	}

	// HTTP 重新 enable：不复活旧 grant。
	hTenant.apiOK(http.MethodPatch, "/v1/tenant/mcp-resources/"+g.adminResourceID+"/status", tenantAToken, map[string]any{"status": "enable"})
	afterRe := t18ListTenantGrants(t, hTenant, tenantAToken)
	activeAfterRe := 0
	for i := range afterRe {
		if afterRe[i].ResourceID == g.adminResourceID && afterRe[i].Status == "active" {
			activeAfterRe++
		}
	}
	if activeAfterRe != 0 {
		t.Errorf("T19 set_status 重新 enable 后旧 grant 复活了（active=%d）", activeAfterRe)
	}
}
