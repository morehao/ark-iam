package mcpverify

// T20「MCP 机器身份（服务账号 OAuth Client Credentials）」验收用例骨架（T6 产出，Wave 1）。
//
// 设计基线：.dsh/docs/specs/2026-12-24-mcp-auth-machine-identity-final-design.md
//   §1「resource_client_credentials 令牌契约」、§2「资源准入矩阵（共用 ResourceAdmission）」、
//   §4「验收（最低）」、§5「运行时调用链」。
// 执行计划：.dsh/docs/plans/2026-12-24-mcp-auth-machine-identity-plan.md
//   §4 验收矩阵 M1–M12、§2 T6（本文件）/ T12（真跑回填）。
// 验收矩阵草稿：.dsh/docs/plans/2026-12-24-mcp-auth-machine-identity-acceptance-matrix.md
//
// 本文件是 **Wave 1 的骨架**：只提供「断言草稿 + env-gated 入口」，不含实现期硬编码的
// 期望值（claim 名单/错误文案以设计与 T1 冻结签名为准）。**不改** t16/t17/t18/t19。
//
// env-gated 约定（同 T18 / T19）：
//   - 不设 MCP_VERIFY_T20_FLOW=1 时，所有断言用例 t.Skip（skip 不算通过）；
//   - 不设 MCP_VERIFY_T20_SETUP=1 时，fixture 创建用例 t.Skip（由 T12 编排显式开启）；
//   - 与 T18/T19 一致：base/issuer 走共享 harness 的 MCP_VERIFY_BASE_URL / MCP_VERIFY_ISSUER。
//
// 静态门禁（无需任何 env，必须 exit 0）：
//   cd e2e/mcp-auth && go vet ./... && go test -run TestT20 -count=1 ./...
//
// 覆盖矩阵（用例 → M ID，详见验收矩阵）：
//   TestT20_M01_TokenProfileContract        → M1（契约常量 / IsValid 的包级单测由 A 承担，此处为黑盒旁证占位）
//   TestT20_M02_ClientCredentialsTokenShape → M2（client_credentials 签发新 profile 的 claim 形状）
//   TestT20_M03_ResourceVerifierProfileSet  → M3（ResourceVerifier 显式接受 profile 集合 / 默认拒绝）
//   TestT20_M04_McpAdmissionMatrix          → M4（MCP admission 矩阵正负）
//   TestT20_M05_DelegatedBaselineRegression → M5（delegated 基线回归 + legacy 服务账号 token 拒）
//   TestT20_M06_McpRuntimeAcceptedProfiles  → M6（/mcp/v1 runtime 的 accepted 位）
//   TestT20_M07_TokenUsageRetired           → M7（token_usage 不再作为判据）
//   TestT20_M08_MetadataClientCredentials   → M8（metadata 能力 + ServiceAccountTokenHandler 唯一接管）
//   TestT20_M09_NegativeMatrix              → M9（负向：缺订阅/未 verified/停用/未授/撤销…）
//   TestT20_M10_FrontendReadFields          → M10（前端字段；本模块只做只读 API 回显旁证）
//   TestT20_M11_WithTokenProfilesCallers    → M11（sdk/rp.Verifier 既有调用方 WithTokenProfiles 迁移）
//   TestT20_M12_DocsFactSync                → M12（docs 事实同步；非 Go 用例，由 T13 证据表承担）
//
// 说明：T6 只落骨架，T12 才按实测改断言/回填结果；当前所有用例在无 env 时 SKIP。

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

// --- T20 env（T12 编排时注入；只放 .dsh/tmp，不入库） ---

const (
	envT20Setup  = "MCP_VERIFY_T20_SETUP"
	envT20Flow   = "MCP_VERIFY_T20_FLOW"
	envT20EnvOut = "MCP_VERIFY_T20_ENV_OUT"

	// 平台/租户夹具（复用 T16/T18 的 platform admin；tenant A admin 来自 T18 fixture）。
	envT20TenantAID       = "MCP_VERIFY_T20_TENANT_A_ID"
	envT20TenantAUsername = "MCP_VERIFY_T20_TENANT_A_USERNAME"
	envT20TenantAPassword = "MCP_VERIFY_T20_TENANT_A_PASSWORD"
	envT20TenantAUserID   = "MCP_VERIFY_T20_TENANT_A_USER_ID"

	// 服务账号 fixture（T20 setup 建）。
	envT20SAUserID = "MCP_VERIFY_T20_SA_USER_ID" // iam_user.id（sub=sa:<id>，client_id=sa_<id>）
	envT20SAClient = "MCP_VERIFY_T20_SA_CLIENT_ID"
	envT20SASecret = "MCP_VERIFY_T20_SA_CLIENT_SECRET"
	envT20SACredID = "MCP_VERIFY_T20_SA_CREDENTIAL_ID"

	// 资源 fixture：一个 opt-in 的 MCP resource（声明 accepted 两 profile）+ scope。
	envT20ResourceID   = "MCP_VERIFY_T20_RESOURCE_ID"
	envT20Resource     = "MCP_VERIFY_T20_RESOURCE"
	envT20ScopeGranted = "MCP_VERIFY_T20_SCOPE_GRANTED"
	envT20ScopeUnused  = "MCP_VERIFY_T20_SCOPE_UNUSED" // 未授给 SA（负向用）
	envT20McpPath      = "MCP_VERIFY_T20_MCP_PATH"     // e.g. /mcp/v1/t20-machine-identity
)

// t20TokenEndpointPath 是平台 issuer 的 OAuth 令牌端点相对路径（复用既有 /oidc 挂载）。
const t20TokenEndpointSuffix = "/oauth/token"

// t20Fixture 是 TestT20_SetupFixtures 写出的 fixture env（与 T18/T19 同风格）。
type t20Fixture struct {
	tenantAID       string
	tenantAUsername string
	tenantAPassword string
	tenantAUserID   string
	saUserID        string
	saClientID      string
	saSecret        string
	saCredentialID  string
	resourceID      string
	resource        string
	scopeGranted    string
	scopeUnused     string
	mcpPath         string
}

// ---------------------------------------------------------------------------
// env gate / fixture 读取
// ---------------------------------------------------------------------------

func t20RequireFlow(t *testing.T) {
	t.Helper()
	if envTrim(envT20Flow) != "1" {
		t.Skip("MCP_VERIFY_T20_FLOW!=1：T20 机器身份断言默认跳过（需 T20 fixture；skip 不算通过）")
	}
}

func t20RequireSetup(t *testing.T) {
	t.Helper()
	if envTrim(envT20Setup) != "1" {
		t.Skip("MCP_VERIFY_T20_SETUP!=1：T20 机器身份 fixture 创建默认跳过（由 T12 编排显式开启）")
	}
}

func t20LoadFixture(t *testing.T) *t20Fixture {
	t.Helper()
	return &t20Fixture{
		tenantAID:       mustEnv(t, envT20TenantAID, "T20 租户 A 的 tenant_id"),
		tenantAUsername: mustEnv(t, envT20TenantAUsername, "T20 租户 A admin 用户名"),
		tenantAPassword: mustEnv(t, envT20TenantAPassword, "T20 租户 A admin 口令"),
		tenantAUserID:   mustEnv(t, envT20TenantAUserID, "T20 租户 A admin 的成员 userID（M06 工具调用）"),
		saUserID:        mustEnv(t, envT20SAUserID, "T20 服务账号 iam_user.id（sub=sa:<id>）"),
		saClientID:      envOr(envT20SAClient, "sa_"+envTrim(envT20SAUserID)),
		saSecret:        mustEnv(t, envT20SASecret, "T20 服务账号 client_secret（client_secret_post）"),
		saCredentialID:  envOr(envT20SACredID, ""),
		resourceID:      mustEnv(t, envT20ResourceID, "T20 MCP 资源 resourceID"),
		resource:        mustEnv(t, envT20Resource, "T20 MCP 资源 audience（RFC 8707 resource）"),
		scopeGranted:    mustEnv(t, envT20ScopeGranted, "T20 已授给服务账号的 resource scope"),
		scopeUnused:     envOr(envT20ScopeUnused, "t20.unused:read"),
		mcpPath:         envOr(envT20McpPath, "/mcp/v1/t20-machine-identity"),
	}
}

// ---------------------------------------------------------------------------
// T20 黑盒小工具（只依赖标准库；避免与 t16–t19 的 helper 重名）
// ---------------------------------------------------------------------------

// t20ClientCredentials 发一次 grant_type=client_credentials 的 token 请求
// （client_secret_post 形式；private_key_jwt 变体由 T12 补）。
// 返回解码后的 JSON body 与 HTTP 状态码（错误响应 body 只有 error / error_description）。
func t20ClientCredentials(t *testing.T, h *harness, f *t20Fixture, resource, scope string) (map[string]any, int) {
	t.Helper()
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {f.saClientID},
		"client_secret": {f.saSecret},
	}
	if resource != "" {
		form.Set("resource", resource)
	}
	if scope != "" {
		form.Set("scope", scope)
	}
	res := h.request(h.client, http.MethodPost, h.protocol(t20TokenEndpointSuffix), []byte(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	var body map[string]any
	if len(res.body) > 0 {
		_ = json.Unmarshal(res.body, &body)
	}
	return body, res.status
}

// t20RequireTokenOK 断言 client_credentials 200 且拿到 access_token；返回 access_token。
func t20RequireTokenOK(t *testing.T, body map[string]any, status int, label string) string {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("%s：HTTP %d，期望 200；body=%v", label, status, truncateJSON(body))
	}
	if e, _ := body["error"].(string); e != "" {
		t.Fatalf("%s：期望成功，实际 error=%q", label, e)
	}
	at, _ := body["access_token"].(string)
	if at == "" {
		t.Fatalf("%s：响应缺 access_token：%v", label, sortedKeys(body))
	}
	if _, has := body["refresh_token"]; has {
		t.Fatalf("%s：client_credentials 响应不得含 refresh_token（设计 D9）：%v", label, sortedKeys(body))
	}
	if tt, _ := body["token_type"].(string); tt != "Bearer" {
		t.Errorf("%s：token_type=%q，期望 Bearer", label, tt)
	}
	return at
}

// t20RequireOAuthError 断言 token 端点的 OAuth 错误响应（不套业务信封）。
func t20RequireOAuthError(t *testing.T, body map[string]any, status int, label string, wantStatus int, wantError string) {
	t.Helper()
	if status != wantStatus {
		t.Errorf("%s：HTTP %d，期望 %d；body=%v", label, status, wantStatus, truncateJSON(body))
	}
	if got, _ := body["error"].(string); got != wantError {
		t.Errorf("%s：error=%q，期望 %q", label, got, wantError)
	}
	if _, has := body["access_token"]; has {
		t.Errorf("%s：失败响应不得含 access_token", label)
	}
}

func truncateJSON(m map[string]any) string {
	raw, err := json.Marshal(m)
	if err != nil {
		return "<unmarshalable>"
	}
	return truncate(string(raw), 400)
}

// ---------------------------------------------------------------------------
// T20 fixture 创建（T12 编排用；无 MCP_VERIFY_T20_SETUP=1 → skip）
// ---------------------------------------------------------------------------

// TestT20_SetupFixtures 创建 T20 机器身份验收夹具：
//   - 一个 MCP resource（resource_kind=mcp、verified、enable）与至少两个 scope；
//   - 一个服务账号（iam_user.user_type=machine）+ 一个 client_secret 凭据；
//   - iam_service_account_scope 授权（scopeGranted）；scopeUnused 不授（负向用）；
//   - `iam_user_application`（app bound 准入）所需的 user_application 行；
//   - 可选：一个显式声明 AcceptedTokenProfiles 的 /mcp/v1 resource（M6，由 T9 的 fixture 路径建）。
//
// 说明：T6 只落骨架，T12 真跑时按实现补全 body（当前 setup 未实现 → 显式 skip）。
func TestT20_SetupFixtures(t *testing.T) {
	t20RequireSetup(t)
	h := newHarness(t)
	// 复用 T18 fixture 的租户 A 与 R1（MCP resource，verified/enable/app-bound，3 个 scope 已建）。
	tenantAID := mustEnv(t, envT18TenantAID, "T18 fixture：租户 A id")
	tenantAUsername := mustEnv(t, envT18TenantAUser, "T18 fixture：租户 A admin 用户名")
	tenantAPassword := mustEnv(t, envT18TenantAPass, "T18 fixture：租户 A admin 口令")
	tenantAUserID := mustEnv(t, envT18TenantAUserID, "T18 fixture：租户 A admin 的成员 userID")
	resource := mustEnv(t, envT18Resource, "T18 fixture：R1 audience")
	resourceID := mustEnv(t, envT18ResourceID, "T18 fixture：R1 resourceID")
	scopeGranted := mustEnv(t, envT18ScopeMembers, "T18 fixture：R1 的 members scope（授给 SA）")
	scopeUnused := mustEnv(t, envT18ScopeRoles, "T18 fixture：R1 的 roles scope（不授给 SA，负向用）")
	pgContainer := mustEnv(t, envT16PG, "隔离 PG 容器名（service account credential/scope SQL 夹具用）")
	envOut := mustEnv(t, envT20EnvOut, "T20 fixture env 输出文件路径（.dsh/tmp/.../t20-fixture.env）")

	hTenant := t18TenantHarness(t, h)
	tenantToken := t18TenantAdminToken(t, h, tenantAUsername, tenantAPassword, tenantAID)

	// 1) 部门树首个节点（创建 machine user 需 primaryDepartmentID）。
	rawTree := hTenant.apiOK(http.MethodGet, "/v1/tenant/departments/tree", tenantToken, nil)
	var tree struct {
		List []struct {
			DepartmentID string `json:"departmentID"`
		} `json:"list"`
	}
	if err := json.Unmarshal(rawTree, &tree); err != nil || len(tree.List) == 0 {
		t.Fatalf("租户 A 部门树为空/不可解析：err=%v raw=%s", err, truncate(string(rawTree), 300))
	}

	// 2) 服务账号（iam_user.user_type=machine；client_id=sa_<iam_user.id>）。
	saData := hTenant.apiDataMap(http.MethodPost, "/v1/tenant/machine-users", tenantToken, map[string]any{
		"name": "MCP T20 Machine Identity SA", "description": "T20 machine identity e2e fixture",
		"primaryDepartmentID": tree.List[0].DepartmentID,
	})
	saUserID := dataString(t, saData, "machineUserID")
	saClientID := "sa_" + saUserID
	t.Logf("T20 service account created: %s", saUserID)

	// 3) 凭据 + iam_service_account_scope 授权 + iam_user_application（app 准入）。
	//    管理 API 的 credentials 创建被 gin ShouldBindUri 对 body required 的校验拦住（T18 已记录的
	//    同一测试 SQL 夹具例外），故照 T18 的 SQL seed。
	appOut, appErr := exec.Command("docker", "exec", "-i", pgContainer, "psql", "-U", "postgres", "-d", "iam",
		"-t", "-A", "-c", fmt.Sprintf("SELECT app_id FROM iam_api_resource WHERE id = '%s';", resourceID)).CombinedOutput()
	if appErr != nil {
		t.Fatalf("查 R1 的 app_id 失败：%v\n%s", appErr, string(appOut))
	}
	appID := strings.TrimSpace(string(appOut))
	if appID == "" {
		t.Fatalf("R1(%s) 的 app_id 为空；T20 需要 app-bound MCP resource（app 准入）", resourceID)
	}

	saSecret := "t20sa" + letterSuffix(t, 12)
	credID := newUUID(t)
	saHash := fmt.Sprintf("%x", sha256.Sum256([]byte(saSecret)))
	saSQL := fmt.Sprintf(`
INSERT INTO iam_service_account_credential (id, created_at, updated_at, tenant_id, service_account_id, name, credential_type, secret_hash, secret_prefix, public_key_jwk, key_algorithm, expires_at, created_by, updated_by, deleted_by) VALUES ('%s', now(), now(), '%s', '%s', 't20-sa-cred', 'client_secret', '%s', '%s', '{}', '', now() + interval '1 day', '', '', '');
INSERT INTO iam_service_account_scope (id, tenant_id, service_account_id, resource_id, scope, created_at, updated_at, created_by, updated_by) VALUES ('%s', '%s', '%s', '%s', '%s', now(), now(), '', '');
INSERT INTO iam_user_application (id, created_at, updated_at, tenant_id, user_id, app_id, status, source, created_by, updated_by, deleted_by) VALUES ('%s', now(), now(), '%s', '%s', '%s', 'enable', 'manual', '', '', '');
`, credID, tenantAID, saUserID, saHash, saSecret[:8],
		newUUID(t), tenantAID, saUserID, resourceID, scopeGranted,
		newUUID(t), tenantAID, saUserID, appID)
	if out, err := exec.Command("docker", "exec", "-i", pgContainer, "psql", "-U", "postgres", "-d", "iam", "-c", saSQL).CombinedOutput(); err != nil {
		t.Fatalf("seed T20 SA fixture fail: %v\n%s", err, string(out))
	}

	// 4) 最小正例确认（client_secret_post 换 token 200）。
	form := url.Values{
		"grant_type": {"client_credentials"}, "client_id": {saClientID}, "client_secret": {saSecret},
		"resource": {resource}, "scope": {scopeGranted},
	}
	saRes := h.request(h.client, http.MethodPost, h.protocol(t20TokenEndpointSuffix), []byte(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	if saRes.status != http.StatusOK {
		t.Fatalf("T20 SA token 正例失败：HTTP %d %s", saRes.status, truncate(string(saRes.body), 400))
	}

	// 5) 写 T20 fixture env（含测试 secret，只写 .dsh/tmp，不入库）。
	lines := []string{
		"MCP_VERIFY_T20_TENANT_A_ID=" + tenantAID,
		"MCP_VERIFY_T20_TENANT_A_USERNAME=" + tenantAUsername,
		"MCP_VERIFY_T20_TENANT_A_PASSWORD=" + tenantAPassword,
		"MCP_VERIFY_T20_TENANT_A_USER_ID=" + tenantAUserID,
		"MCP_VERIFY_T20_SA_USER_ID=" + saUserID,
		"MCP_VERIFY_T20_SA_CLIENT_ID=" + saClientID,
		"MCP_VERIFY_T20_SA_CLIENT_SECRET=" + saSecret,
		"MCP_VERIFY_T20_SA_CREDENTIAL_ID=" + credID,
		"MCP_VERIFY_T20_RESOURCE_ID=" + resourceID,
		"MCP_VERIFY_T20_RESOURCE=" + resource,
		"MCP_VERIFY_T20_SCOPE_GRANTED=" + scopeGranted,
		"MCP_VERIFY_T20_SCOPE_UNUSED=" + scopeUnused,
		"MCP_VERIFY_T20_MCP_PATH=/mcp/v1/tenant-directory",
	}
	if err := os.WriteFile(envOut, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("写 T20 fixture env 失败：%v", err)
	}
	t.Logf("T20 fixture env written: %s", envOut)
}

// ---------------------------------------------------------------------------
// M1 — TokenProfileResourceClientCredentials 契约（黑盒旁证占位）
// ---------------------------------------------------------------------------

// TestT20_M01_TokenProfileContract：
//
// M1 是 contract 的编译期契约（TokenProfileResourceClientCredentials 存在、IsValid 为 true、
// EffectiveTokenProfile / 空值语义不变）→ 权威证据是 contract 包单测（A 的 T1），
// e2e 模块不 import 生产包，故这里只保留黑盒旁证位：新 profile 名字面量在签发 token 里出现
// （由 M2 的 claim 断言兜底）。无 env 时 skip。
func TestT20_M01_TokenProfileContract(t *testing.T) {
	t20RequireFlow(t)
	t.Skip("M1 契约权威证据在 contract 包单测（T1 / A）；e2e 侧由 TestT20_M02 的 token_profile claim 旁证")
}

// ---------------------------------------------------------------------------
// M2 — client_credentials 签发 resource_client_credentials profile 的 claim 形状
// ---------------------------------------------------------------------------

// TestT20_M02_ClientCredentialsTokenShape：
//
// 判据（设计 §1.2 / §4）：
//   - header typ=at+jwt、alg=RS256、kid 在 /oidc/keys JWKS；
//   - claims：token_profile=resource_client_credentials；iss=平台 issuer；aud 唯一=资源 URI；
//     sub=sa:<iam_user.id>；client_id=sa_<id>；tenant_id=服务账号归属租户；user_id=iam_user.id；
//     scope 非空且⊆已授；exp-iat ≤ 900（默认 900）；jti 唯一；
//   - 不写 token_usage、不写 person_id（出现即拒）；
//   - 响应无 refresh_token。
func TestT20_M02_ClientCredentialsTokenShape(t *testing.T) {
	t20RequireFlow(t)
	h := newHarness(t)
	f := t20LoadFixture(t)

	body, status := t20ClientCredentials(t, h, f, f.resource, f.scopeGranted)
	accessToken := t20RequireTokenOK(t, body, status, "M02 client_credentials")

	parts := decodeJWT(t, accessToken)
	if typ := claimString(t, parts.header, "typ"); typ != "at+jwt" {
		t.Errorf("M02 header typ=%q，期望 at+jwt", typ)
	}
	if alg := claimString(t, parts.header, "alg"); alg != "RS256" {
		t.Errorf("M02 header alg=%q，期望 RS256", alg)
	}
	if tp := claimString(t, parts.claims, "token_profile"); tp != "resource_client_credentials" {
		t.Errorf("M02 token_profile=%q，期望 resource_client_credentials", tp)
	}
	if iss := claimString(t, parts.claims, "iss"); iss != h.issuer {
		t.Errorf("M02 iss=%q，期望平台 issuer %q", iss, h.issuer)
	}
	aud := claimAudience(t, parts.claims)
	if len(aud) != 1 || aud[0] != f.resource {
		t.Errorf("M02 aud=%v，期望唯一点 [%s]", aud, f.resource)
	}
	if sub := claimString(t, parts.claims, "sub"); sub != "sa:"+f.saUserID {
		t.Errorf("M02 sub=%q，期望 sa:<id>=%q", sub, "sa:"+f.saUserID)
	}
	if cid := claimString(t, parts.claims, "client_id"); cid != f.saClientID {
		t.Errorf("M02 client_id=%q，期望 %q", cid, f.saClientID)
	}
	if tid := claimString(t, parts.claims, "tenant_id"); tid != f.tenantAID {
		t.Errorf("M02 tenant_id=%q，期望 %q", tid, f.tenantAID)
	}
	if uid := claimString(t, parts.claims, "user_id"); uid != f.saUserID {
		t.Errorf("M02 user_id=%q，期望 %q", uid, f.saUserID)
	}
	if sc := claimString(t, parts.claims, "scope"); strings.TrimSpace(sc) == "" {
		t.Errorf("M02 scope claim 为空")
	}
	if _, has := parts.claims["token_usage"]; has {
		t.Errorf("M02 新 profile token 不得写 token_usage（设计 D8）")
	}
	if _, has := parts.claims["person_id"]; has {
		t.Errorf("M02 新 profile token 不得写 person_id（设计 §1.2）")
	}
	iat := claimNumber(t, parts.claims, "iat")
	exp := claimNumber(t, parts.claims, "exp")
	if ttl := exp - iat; ttl <= 0 || ttl > 900 {
		t.Errorf("M02 exp-iat=%v，期望 0<TTL≤900（默认 900）", ttl)
	}
	if jti := claimString(t, parts.claims, "jti"); jti == "" {
		t.Errorf("M02 缺 jti")
	}
}

// ---------------------------------------------------------------------------
// M3 — ResourceVerifier 显式接受 profile 集合 / 默认拒绝
// ---------------------------------------------------------------------------

// TestT20_M03_ResourceVerifierProfileSet：
//
// 判据（设计 §1.3 / §4）：
//   - ResourceVerifier 显式接受 [resource_delegated, resource_client_credentials] 时，
//     两种 profile 的 token 分别通过；
//   - 只传 resource_delegated（默认）时，新 profile token → ErrTokenProfileMismatch；
//   - 通用 Verifier 默认 legacy，不自动接受新 profile；
//   - 空集合 / 未知值 / legacy / 缺 token_profile → fail-closed。
//
// 说明：ResourceVerifier 是 sdk/rp 的 in-process 类型，e2e 黑盒模块不 import 生产包；
//
//	sdk 级权威证据在 A 的 sdk/rp 单测。e2e 侧只能经 HTTP 端点做黑盒旁证（见下）。
func TestT20_M03_ResourceVerifierProfileSet(t *testing.T) {
	t20RequireFlow(t)
	t.Skip("M3 的 profile 集合/默认拒绝属 sdk/rp 单测（T1 / A）；e2e 黑盒侧由 M6 的 /mcp/v1 端点 401/200 旁证")
}

// ---------------------------------------------------------------------------
// M4 — MCP admission 矩阵（ResourceAdmission 共用）
// ---------------------------------------------------------------------------

// TestT20_M04_McpAdmissionMatrix：
//
// 判据（设计 §2 表）：
//   - resource 存在/status=enable/audience 精确 → ✓
//   - resource_kind=mcp + verification_status=verified + app_id/owner_tenant_id 非空 → ✓
//   - 使用租户 active → ✓
//   - 非归属租户需 iam_tenant_api_resource 订阅启用 → ✓
//   - 绑定应用启用/归属一致/application.CheckUsable → ✓（service_account.id）
//   - scope ∈ 当前启用 iam_api_resource_scope 且 ≥1 resource scope → ✓
//   - iam_service_account_scope 子集；服务账号 active；凭据有效 → ✓
//   - 普通 resource_kind=api 的服务账号授权结果不变（不放宽）
//
// 黑盒：逐项把矩阵的某一环打掉 → token 端点不得签发新 token。
func TestT20_M04_McpAdmissionMatrix(t *testing.T) {
	t20RequireFlow(t)
	t.Skip("M4 待 T12 按验收矩阵 §2 实现：正例签发 + 矩阵逐环打掉负例（未 verified / 无订阅 / scope 未授 …）")
}

// ---------------------------------------------------------------------------
// M5 — delegated 基线回归 + 旧 legacy 服务账号 token 拒
// ---------------------------------------------------------------------------

// TestT20_M05_DelegatedBaselineRegression：
//
// 判据（设计 §4）：
//   - 旧 legacy 服务账号 token（含 aud=MCP）被 ResourceVerifier 拒；
//   - resource_delegated 不能过只接受 resource_client_credentials 的路径，反之亦然；
//   - 旧 OIDC 登录/授权/服务账号普通 API 路径零回归（复用 T16/T18/T19 既有基线）。
//
// 说明：delegated 基线 15+14+7 的回归由 T16/T18/T19 既有用例承担（本文件不改它们）；
//
//	此处保留 M5 的 T20 新增断言位（legacy SA token 拒 / 双向不互认）。无 env → skip。
func TestT20_M05_DelegatedBaselineRegression(t *testing.T) {
	t20RequireFlow(t)
	t.Skip("M5 待 T12 实现：legacy SA token 拒 + 双向 profile 不互认；delegated 15+14+7 基线由 T16/T18/T19 回归")
}

// ---------------------------------------------------------------------------
// M6 — /mcp/v1 runtime：显式 AcceptedTokenProfiles 后服务账号可真实调用
// ---------------------------------------------------------------------------

// TestT20_M06_McpRuntimeAcceptedProfiles：
//
// 判据（设计 §6 / T9）：
//   - 内置 3 个 /mcp/v1 resource 显式声明 AcceptedTokenProfiles=[resource_delegated,
//     resource_client_credentials] → 管理员已授 scope 的服务账号 token 可通过验签与 scope 判定；
//   - 真实 tools/list 与 tools/call 可用（不是只靠 sdk 单测）；
//   - WithResourceRequiredScopes 的 403 insufficient_scope 保持（验签通过但缺 scope）。
//
// 运行时缺省仍只接受 resource_delegated 由 pkg/appassembly/mcp runtime 单测锁定；
// 内置资源逐资源 opt-in 的接线由 apps/gateway/app 单测与本用例共同覆盖。
func TestT20_M06_McpRuntimeAcceptedProfiles(t *testing.T) {
	t20RequireFlow(t)
	h := newHarness(t)
	f := t20LoadFixture(t)

	body, status := t20ClientCredentials(t, h, f, f.resource, f.scopeGranted)
	tok := t20RequireTokenOK(t, body, status, "M06 client_credentials")

	// f.mcpPath 是内置 /mcp/v1/tenant-directory：已显式 opt-in 两 profile，管理员已授
	// directory.members:read → tools/list 200。
	res := t18RPCRequest(t, h, tok, f.mcpPath, "tools/list", nil)
	if res.status != http.StatusOK {
		t.Fatalf("M06 已 opt-in 的内置 resource 期望 200（接受 resource_client_credentials），实际 %d：%s",
			res.status, truncate(string(res.raw), 300))
	}
	result, _ := res.body["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	if len(tools) != 4 {
		t.Fatalf("M06 服务账号 tools/list 工具数=%d，期望 4：%s", len(tools), truncate(string(res.raw), 300))
	}

	// 真实工具调用：directory.members.get 需要 directory.members:read（已授），
	// 验签 + scope 判定通过后直调 DirectorySvc（服务层原有授权照旧）。
	callRes := t18ToolCall(t, h, tok, t18ToolMembersGet, map[string]any{"userID": f.tenantAUserID})
	t18RequireToolOK(t, callRes, "M06 服务账号 tools/call directory.members.get")

	// 未授给服务账号的 scope（directory.roles:read）仍须 403 insufficient_scope。
	denyRes := t18ToolCall(t, h, tok, "directory.roles.list", nil)
	if denyRes.status != http.StatusForbidden {
		t.Fatalf("M06 服务账号未授 scope 的 tools/call 期望 403，实际 %d：%s",
			denyRes.status, truncate(string(denyRes.raw), 300))
	}
}

// ---------------------------------------------------------------------------
// M7 — token_usage 不再作为判据
// ---------------------------------------------------------------------------

// TestT20_M07_TokenUsageRetired：
//
// 判据（设计 D8 / §1.3）：
//   - 新 profile 的 token 不含 token_usage；
//   - Identity.IsMachine 由已验证 token_profile 推导（不是 token_usage）；
//   - machine_token_skipped_path / oidc_auth / IdentityFromClaims 迁移；
//   - 全仓 grep disposition 无第三判据。
//
// 该条主要是包级单测 + grep；e2e 侧旁证：新 profile token 无 token_usage claim（M2 已断言），
// 且 /v1/auth/* 对 machine token 的行为与既有 machine_token_skipped_path 一致。
func TestT20_M07_TokenUsageRetired(t *testing.T) {
	t20RequireFlow(t)
	t.Skip("M7 的 token_usage 退场：单测 + grep disposition（A/B）；e2e 侧由 M2 的『无 token_usage claim』旁证")
}

// ---------------------------------------------------------------------------
// M8 — 发现元数据
// ---------------------------------------------------------------------------

// TestT20_M08_MetadataClientCredentials：
//
// 判据（设计 §3.4）：
//   - OIDC Discovery 与 RFC 8414 同一能力快照；
//   - grant_types_supported 含 client_credentials；
//   - token_endpoint_auth_methods_supported 含 private_key_jwt / client_secret_basic；
//   - 当前 oauth_issuer_metadata_test 既有断言不回归。
func TestT20_M08_MetadataClientCredentials(t *testing.T) {
	t20RequireFlow(t)
	h := newHarness(t)

	doc := h.getJSONDoc(h.oidcDiscoveryURL(), "OIDC discovery")
	grantTypes := doc.stringList("grant_types_supported")
	if !t20Contains(grantTypes, "client_credentials") {
		t.Errorf("M08 grant_types_supported=%v 缺 client_credentials", grantTypes)
	}
	authMethods := doc.stringList("token_endpoint_auth_methods_supported")
	for _, want := range []string{"private_key_jwt", "client_secret_basic"} {
		if !t20Contains(authMethods, want) {
			t.Errorf("M08 token_endpoint_auth_methods_supported=%v 缺 %s", authMethods, want)
		}
	}
	// RFC 8414 与 OIDC discovery 同一能力快照。
	rfc := h.getJSONDoc(h.rfc8414URL(), "RFC 8414")
	if !t20Contains(rfc.stringList("grant_types_supported"), "client_credentials") {
		t.Errorf("M08 RFC 8414 grant_types_supported 缺 client_credentials")
	}
}

func t20Contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// M9 — 负向矩阵
// ---------------------------------------------------------------------------

// TestT20_M09_NegativeMatrix：
//
// 判据（设计 §4）：
//   - 缺订阅 / 未 verified / 资源停用 / scope 未授或停用 / 服务账号停用 / 凭据撤销 → 不能换新；
//   - 已发 token 最迟到 exp 失效；
//   - 跨 profile / 同 aud 双向不互认。
//
// 典型期望错误：invalid_scope（scope 未授）、invalid_target（unknown target）、
//
//	invalid_client（account_suspended / client 认证失败）、access_denied（app 准入）。
func TestT20_M09_NegativeMatrix(t *testing.T) {
	t20RequireFlow(t)
	h := newHarness(t)
	f := t20LoadFixture(t)

	// 例：请求未授给服务账号的 scope → invalid_scope。
	body, status := t20ClientCredentials(t, h, f, f.resource, f.scopeUnused)
	t20RequireOAuthError(t, body, status, "M09 未授 scope", http.StatusBadRequest, "invalid_scope")

	// 例：错误 client_secret → invalid_client（401）。
	bad := &t20Fixture{
		saClientID: f.saClientID,
		saSecret:   f.saSecret + "-wrong",
	}
	body, status = t20ClientCredentials(t, h, bad, f.resource, f.scopeGranted)
	t20RequireOAuthError(t, body, status, "M09 错 client_secret", http.StatusUnauthorized, "invalid_client")
}

// ---------------------------------------------------------------------------
// M10 — 前端读字段（e2e 只做只读 API 回显旁证）
// ---------------------------------------------------------------------------

// TestT20_M10_FrontendReadFields：
//
// 判据（UI 设计）：MachineUserScopeItem 新增 resourceKind / verificationStatus / scopeCatalog
//
//	（scopeCatalog 含 disabled），待验证 scope 不可勾选，MCP 目录勾选无手输，
//	保存走旧 PUT .../scopes，`API 权限`→`资源权限` 文案与测试。
//
// e2e 侧只读旁证：GET /v1/tenant/machine-users/{id}/scopes 回显这三个字段；
// 前端断言在 E 的 frontend 测试。无 env → skip。
func TestT20_M10_FrontendReadFields(t *testing.T) {
	t20RequireFlow(t)
	h := newHarness(t)
	f := t20LoadFixture(t)
	hTenant := t18TenantHarness(t, h)
	tenantToken := t18TenantAdminToken(t, h, f.tenantAUsername, f.tenantAPassword, f.tenantAID)

	raw := hTenant.apiOK(http.MethodGet, "/v1/tenant/machine-users/"+f.saUserID+"/scopes", tenantToken, nil)
	var items []struct {
		ResourceID         string `json:"resourceID"`
		ResourceKind       string `json:"resourceKind"`
		VerificationStatus string `json:"verificationStatus"`
		ScopeCatalog       []struct {
			Code   string `json:"code"`
			Status string `json:"status"`
		} `json:"scopeCatalog"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("M10 GET scopes 响应不可解析：%v raw=%s", err, truncate(string(raw), 300))
	}
	found := false
	for _, it := range items {
		if it.ResourceID != f.resourceID {
			continue
		}
		found = true
		if it.ResourceKind != "mcp" {
			t.Errorf("M10 resourceKind=%q，期望 mcp", it.ResourceKind)
		}
		if it.VerificationStatus != "verified" {
			t.Errorf("M10 verificationStatus=%q，期望 verified", it.VerificationStatus)
		}
		if len(it.ScopeCatalog) == 0 {
			t.Errorf("M10 MCP 资源的 scopeCatalog 为空（期望来自 iam_api_resource_scope 的启用目录）")
		}
		seen := map[string]bool{}
		for _, sc := range it.ScopeCatalog {
			seen[sc.Code] = true
			if sc.Code == f.scopeGranted && sc.Status != "enable" {
				t.Errorf("M10 scopeCatalog[%s].status=%q，期望 enable", sc.Code, sc.Status)
			}
		}
		if !seen[f.scopeGranted] {
			t.Errorf("M10 scopeCatalog 未包含已授 scope %q（catalog=%v）", f.scopeGranted, it.ScopeCatalog)
		}
	}
	if !found {
		t.Fatalf("M10 GET scopes 未返回 fixture 资源 %s（items=%d）", f.resourceID, len(items))
	}
}

// ---------------------------------------------------------------------------
// M11 — sdk/rp.Verifier 既有调用方 WithTokenProfiles
// ---------------------------------------------------------------------------

// TestT20_M11_WithTokenProfilesCallers：
//
// 判据（plan §5 风险 3）：普通 API 服务账号 token 换 profile 后，调用方需显式
//
//	WithTokenProfiles(legacy, resource_client_credentials)；行为等价；旧 OIDC 登录/授权/登出/
//	服务账号普通 API 全回归。
//
// 该条是 sdk 单测 + 既有 suites 回归；e2e 侧旁证：普通 API 端点的服务账号 token 仍可过。
func TestT20_M11_WithTokenProfilesCallers(t *testing.T) {
	t20RequireFlow(t)
	t.Skip("M11 的 WithTokenProfiles 迁移为 sdk 单测 + 既有 suites 回归（A/B/F）；e2e 侧由 T16/T18 基线回归承接")
}

// ---------------------------------------------------------------------------
// M12 — docs/design 事实同步（非 Go 用例；由 T13 证据表承担）
// ---------------------------------------------------------------------------

// TestT20_M12_DocsFactSync：仅占位说明——M12 是非 Go 验收项（docs/design 已实现事实同步、
//
//	UI 文档/原型可追溯、无 .dsh 入库、最终 git diff main..HEAD 只在允许路径）。
//	不在本文件实现，恒 skip。
func TestT20_M12_DocsFactSync(t *testing.T) {
	t20RequireFlow(t)
	t.Skip("M12 是非 Go 验收项（docs 事实同步 / git diff 范围），由 T13 证据表与 lead 的 T14 最终审查承接")
}
