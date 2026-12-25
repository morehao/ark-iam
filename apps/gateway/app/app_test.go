package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/sdk/rp"
)

type gatewayTestKeySource struct{}

func (gatewayTestKeySource) PublicKey(context.Context, string) (*rsa.PublicKey, error) {
	return nil, contract.ErrUnknownKid
}

// TestResourceVerifierBuilder_WiresResourceVerifier：gateway 组合根注入的 builder 必须用
// sdk/rp.NewResourceVerifier 语义构造（nil KeySource fail-closed；正常构造后可用）。
func TestResourceVerifierBuilder_WiresResourceVerifier(t *testing.T) {
	if _, err := resourceVerifierBuilder(nil, "https://issuer.example/oidc", "https://mcp-a.example.test/mcp/v1/tenant-directory", nil, nil); err == nil {
		t.Fatal("nil key source should fail")
	}

	v, err := resourceVerifierBuilder(gatewayTestKeySource{}, "https://issuer.example/oidc", "https://mcp-a.example.test/mcp/v1/tenant-directory", []string{"directory.members:read"}, nil)
	if err != nil {
		t.Fatalf("resourceVerifierBuilder: %v", err)
	}
	if v == nil {
		t.Fatal("resourceVerifierBuilder returned nil verifier")
	}
	// 非法 token 必须被拒（返回非 nil error）。
	if _, err := v.Verify(context.Background(), "not-a-jwt"); err == nil {
		t.Fatal("invalid token should be rejected")
	}

	// 缺 issuer / resource 属配置错误（rp.ErrVerifierConfig），不得静默放行。
	if _, err := resourceVerifierBuilder(gatewayTestKeySource{}, "", "https://mcp-a.example.test/mcp/v1/tenant-directory", nil, nil); err == nil {
		t.Fatal("empty issuer should fail")
	} else if !errors.Is(err, rp.ErrVerifierConfig) {
		t.Fatalf("empty issuer err=%v want rp.ErrVerifierConfig", err)
	}
}

// TestMCPResources_Manifest：gateway 组合根必须注册设计「MCP 对外清单（最终）」的
// 3 个 resource / 15 个工具 / 7 个 resource scope（E1 + E2）。
func TestMCPResources_Manifest(t *testing.T) {
	resources := mcpResources(nil)
	wantCounts := map[string]int{
		"tenant-directory":          4,
		"tenant-oauth-governance":   4,
		"tenant-mcp-resource-admin": 7,
	}
	if len(resources) != len(wantCounts) {
		t.Fatalf("mcpResources count=%d want %d", len(resources), len(wantCounts))
	}
	total := 0
	scopes := make(map[string][]string)
	for _, res := range resources {
		want, ok := wantCounts[res.Name]
		if !ok {
			t.Errorf("unexpected resource %q", res.Name)
			continue
		}
		if len(res.Tools) != want {
			t.Errorf("resource %q tools=%d want %d", res.Name, len(res.Tools), want)
		}
		total += len(res.Tools)
		for _, tool := range res.Tools {
			if len(tool.Scopes) != 1 {
				t.Errorf("tool %q scopes=%v want exactly 1", tool.Name, tool.Scopes)
			}
			scopes[tool.Name] = tool.Scopes
		}
	}
	if total != 15 {
		t.Errorf("total tools=%d want 15", total)
	}
	// 抽检对外清单的 scope 映射（E2 新增 11 工具 / 4 scope）。
	wantScope := map[string]string{
		"directory.members.get":           "directory.members:read",
		"directory.departments.tree":      "directory.departments:read",
		"oauth_grants.list":               "oauth_grants:read",
		"oauth_grants.revoke":             "oauth_grants:revoke",
		"oauth_grants.revoke_by_resource": "oauth_grants:revoke",
		"mcp_resources.list":              "mcp_resources:read",
		"mcp_resources.list_scopes":       "mcp_resources:read",
		"mcp_resources.set_status":        "mcp_resources:manage",
		"mcp_resources.update_scope":      "mcp_resources:manage",
		"mcp_resources.delete_scope":      "mcp_resources:manage",
	}
	for tool, want := range wantScope {
		got := scopes[tool]
		if len(got) != 1 || got[0] != want {
			t.Errorf("tool %q scopes=%v want [%s]", tool, got, want)
		}
	}
}

// gwTestKeySource 用单把 RSA 公钥做 kid 查找（测试内自签自验，无网络）。
type gwTestKeySource struct {
	kid string
	pub *rsa.PublicKey
}

func (s gwTestKeySource) PublicKey(_ context.Context, kid string) (*rsa.PublicKey, error) {
	if kid != s.kid {
		return nil, contract.ErrUnknownKid
	}
	return s.pub, nil
}

func newGWTestKeySource(t *testing.T) (gwTestKeySource, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return gwTestKeySource{kid: "kid-1", pub: &key.PublicKey}, key
}

func signGWTestToken(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	tok.Header[contract.HeaderTyp] = contract.AccessTokenTyp
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return signed
}

// TestVerifierBuilder_AcceptsLegacyAndResourceClientCredentials：T9 的 gateway verifierBuilder
// 迁移（M11）——有 audiences 时显式 WithTokenProfiles(legacy, resource_client_credentials)：
//   - 旧的 OIDC 登录 legacy token 仍能通过；
//   - 普通 API 服务账号 token 换 token_profile=resource_client_credentials 后仍能通过（IsMachine=true）；
//   - 未显式接受的 resource_delegated 不得被误收（集合是完整集合，不是全开）。
func TestVerifierBuilder_AcceptsLegacyAndResourceClientCredentials(t *testing.T) {
	ks, key := newGWTestKeySource(t)
	const issuer = "https://issuer.example/oidc"
	const aud = "platform-admin-web"
	v := verifierBuilder(ks, issuer, []string{aud})
	if v == nil {
		t.Fatal("verifierBuilder returned nil")
	}
	now := time.Now().Unix()

	legacy := signGWTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": aud, "sub": "person:person-1", "tenant_id": "t1",
		"user_id": "user-1", "client_id": aud,
		"exp": now + 3600, "iat": now,
	})
	if _, err := v.Verify(context.Background(), legacy); err != nil {
		t.Errorf("legacy token must pass gateway verifierBuilder: %v", err)
	}

	rcc := signGWTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": aud, "sub": "sa:machine-1", "tenant_id": "t1",
		"user_id": "machine-1", "client_id": "sa_machine-1", "scope": "directory.read",
		"token_profile": string(contract.TokenProfileResourceClientCredentials),
		"exp":           now + 3600, "iat": now,
	})
	identity, err := v.Verify(context.Background(), rcc)
	if err != nil {
		t.Fatalf("resource_client_credentials token must pass gateway verifierBuilder: %v", err)
	}
	if !identity.IsMachine {
		t.Errorf("resource_client_credentials token IsMachine = false, want true")
	}

	delegated := signGWTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": aud, "sub": "person:p1", "person_id": "p1",
		"tenant_id": "t1", "user_id": "u1", "client_id": "mcp-client", "scope": "orders:read",
		"token_profile": string(contract.TokenProfileResourceDelegated),
		"exp":           now + 3600, "iat": now,
	})
	if _, err := v.Verify(context.Background(), delegated); err == nil {
		t.Error("resource_delegated token must NOT be accepted by gateway verifierBuilder (only legacy + resource_client_credentials)")
	}
}

// TestVerifierBuilder_NoAudiencesNoResourceProfile：authVerifierBuilder 以 audiences=nil 调
// verifierBuilder（auth 自身 /v1/auth/* 业务组）——门控不得加资源 profile（sdk/rp 要求资源
// profile 必须配 WithAudiences，否则每次 Verify 都 ErrVerifierConfig → 全 401）。
func TestVerifierBuilder_NoAudiencesNoResourceProfile(t *testing.T) {
	ks, key := newGWTestKeySource(t)
	const issuer = "https://issuer.example/oidc"
	if v := verifierBuilder(ks, issuer, nil); v == nil {
		t.Fatal("verifierBuilder(nil audiences) returned nil")
	}

	// audiences=nil 时仍按默认 legacy 策略：无 token_profile 的 legacy token 通过。
	now := time.Now().Unix()
	legacy := signGWTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "sub": "person:person-1", "tenant_id": "t1",
		"user_id": "user-1", "client_id": "platform-admin-web",
		"exp": now + 3600, "iat": now,
	})
	v := verifierBuilder(ks, issuer, nil)
	if _, err := v.Verify(context.Background(), legacy); err != nil {
		t.Errorf("legacy token must pass nil-audience verifierBuilder: %v", err)
	}
	rcc := signGWTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": "platform-admin-web", "sub": "sa:machine-1", "tenant_id": "t1",
		"user_id": "machine-1", "client_id": "sa_machine-1", "scope": "directory.read",
		"token_profile": string(contract.TokenProfileResourceClientCredentials),
		"exp":           now + 3600, "iat": now,
	})
	if _, err := v.Verify(context.Background(), rcc); err == nil {
		t.Error("nil-audience gateway verifierBuilder must NOT accept resource_client_credentials (default legacy only)")
	}
}

// TestResourceVerifierBuilder_AcceptedProfilesWiring 覆盖 M6 的组合根侧接线：
//   - 未声明 accepted（nil）⇒ 默认只接受 resource_delegated → resource_client_credentials token 拒；
//   - 显式声明 accepted=[resource_delegated, resource_client_credentials] ⇒ 新 profile token 可过
//     （经真实 sdk/rp ResourceVerifier 验签，且 WithResourceRequiredScopes 仍生效：缺 scope →
//     contract.ErrMissingScope，不是 profile 错）。
func TestResourceVerifierBuilder_AcceptedProfilesWiring(t *testing.T) {
	ks, key := newGWTestKeySource(t)
	const issuer = "https://issuer.example/oidc"
	const resource = "https://mcp-a.example.test/mcp/v1/tenant-directory"
	now := time.Now().Unix()
	tok := signGWTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": resource, "sub": "sa:machine-1", "tenant_id": "t1",
		"user_id": "machine-1", "client_id": "sa_machine-1", "scope": "directory.members:read",
		"token_profile": string(contract.TokenProfileResourceClientCredentials),
		"exp":           now + 3600, "iat": now,
	})
	ctx := context.Background()

	// 默认（未声明 accepted）→ 只 resource_delegated。
	base, err := resourceVerifierBuilder(ks, issuer, resource, []string{"directory.members:read"}, nil)
	if err != nil {
		t.Fatalf("resourceVerifierBuilder(default): %v", err)
	}
	if _, err := base.Verify(ctx, tok); err == nil {
		t.Error("default resource verifier (no accepted profiles) must reject resource_client_credentials")
	}

	accepted := []contract.TokenProfile{
		contract.TokenProfileResourceDelegated, contract.TokenProfileResourceClientCredentials,
	}
	v, err := resourceVerifierBuilder(ks, issuer, resource, []string{"directory.members:read"}, accepted)
	if err != nil {
		t.Fatalf("resourceVerifierBuilder(accepted both): %v", err)
	}
	id, err := v.Verify(ctx, tok)
	if err != nil {
		t.Fatalf("accepted both: resource_client_credentials token must pass: %v", err)
	}
	if !id.IsMachine {
		t.Error("accepted both: Identity.IsMachine = false, want true (profile-derived)")
	}

	// WithResourceRequiredScopes 仍生效：验签通过但缺 scope → contract.ErrMissingScope。
	v2, err := resourceVerifierBuilder(ks, issuer, resource, []string{"directory.roles:read"}, accepted)
	if err != nil {
		t.Fatalf("resourceVerifierBuilder(accepted both, other scope): %v", err)
	}
	if _, err := v2.Verify(ctx, tok); !errors.Is(err, contract.ErrMissingScope) {
		t.Errorf("required scope missing: err=%v, want contract.ErrMissingScope", err)
	}
}

// TestMCPResources_AcceptBothResourceProfiles：三个内置 /mcp/v1 资源显式 opt-in 两种
// 资源 profile（resource_delegated + resource_client_credentials），且不得混入 legacy。
// 这是服务账号真实调用内置 MCP server 的网关接线依据。
func TestMCPResources_AcceptBothResourceProfiles(t *testing.T) {
	want := map[contract.TokenProfile]bool{
		contract.TokenProfileResourceDelegated:         true,
		contract.TokenProfileResourceClientCredentials: true,
	}
	resources := mcpResources(nil)
	if len(resources) != 3 {
		t.Fatalf("mcpResources count = %d, want 3", len(resources))
	}
	for _, res := range resources {
		got := make(map[contract.TokenProfile]bool, len(res.AcceptedTokenProfiles))
		for _, p := range res.AcceptedTokenProfiles {
			got[p] = true
		}
		if len(got) != len(want) {
			t.Errorf("resource %q acceptedProfiles = %v, want both resource profiles", res.Name, res.AcceptedTokenProfiles)
			continue
		}
		for p := range want {
			if !got[p] {
				t.Errorf("resource %q acceptedProfiles = %v, missing %q", res.Name, res.AcceptedTokenProfiles, p)
			}
		}
		if got[contract.TokenProfileLegacy] {
			t.Errorf("resource %q must not accept legacy profile", res.Name)
		}
	}
}
