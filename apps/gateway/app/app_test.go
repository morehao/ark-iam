package app

import (
	"context"
	"crypto/rsa"
	"errors"
	"testing"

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
