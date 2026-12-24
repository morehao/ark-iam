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
	if _, err := resourceVerifierBuilder(nil, "https://issuer.example/oidc", "https://mcp-a.example.test/mcp/v1/tenant-directory", nil); err == nil {
		t.Fatal("nil key source should fail")
	}

	v, err := resourceVerifierBuilder(gatewayTestKeySource{}, "https://issuer.example/oidc", "https://mcp-a.example.test/mcp/v1/tenant-directory", []string{"directory.members:read"})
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
	if _, err := resourceVerifierBuilder(gatewayTestKeySource{}, "", "https://mcp-a.example.test/mcp/v1/tenant-directory", nil); err == nil {
		t.Fatal("empty issuer should fail")
	} else if !errors.Is(err, rp.ErrVerifierConfig) {
		t.Fatalf("empty issuer err=%v want rp.ErrVerifierConfig", err)
	}
}
