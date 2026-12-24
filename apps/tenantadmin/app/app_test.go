package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/morehao/ark-iam/contract"
)

// testKeySource 用单把 RSA 公钥做 kid 查找（测试内自签自验，无网络）。
type testKeySource struct {
	kid string
	pub *rsa.PublicKey
}

func (s testKeySource) PublicKey(_ context.Context, kid string) (*rsa.PublicKey, error) {
	if kid != s.kid {
		return nil, contract.ErrUnknownKid
	}
	return s.pub, nil
}

func newTestKeySource(t *testing.T) (testKeySource, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return testKeySource{kid: "kid-1", pub: &key.PublicKey}, key
}

func signTestToken(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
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

// TestVerifierBuilder_AcceptsLegacyAndResourceClientCredentials 验证 T10 的 verifierBuilder
// 迁移（M11）：显式 WithTokenProfiles(legacy, resource_client_credentials) 后，
//   - 旧的 OIDC 登录 legacy token 仍能通过；
//   - 普通 API 服务账号 token 换 token_profile=resource_client_credentials 后仍能通过；
//   - 未显式接受的其他 profile（resource_delegated）不得被误收（集合是完整集合，不是全开）。
func TestVerifierBuilder_AcceptsLegacyAndResourceClientCredentials(t *testing.T) {
	ks, key := newTestKeySource(t)
	const issuer = "https://issuer.example/oidc"
	const aud = "tenant-admin-web"
	v := verifierBuilder(ks, issuer, []string{aud})
	if v == nil {
		t.Fatal("verifierBuilder returned nil")
	}
	now := time.Now().Unix()

	// legacy（OIDC 登录）令牌：sub=person:<id>，无 token_profile 或显式 legacy 均可
	legacy := signTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": aud, "sub": "person:person-1", "tenant_id": "t1",
		"user_id": "user-1", "client_id": aud,
		"exp": now + 3600, "iat": now,
	})
	if _, err := v.Verify(context.Background(), legacy); err != nil {
		t.Errorf("legacy token must pass verifierBuilder: %v", err)
	}

	// legacy 显式 token_profile=legacy 的令牌同样通过
	legacyExplicit := signTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": aud, "sub": "person:person-1", "tenant_id": "t1",
		"user_id": "user-1", "client_id": aud,
		"token_profile": string(contract.TokenProfileLegacy),
		"exp":           now + 3600, "iat": now,
	})
	if _, err := v.Verify(context.Background(), legacyExplicit); err != nil {
		t.Errorf("legacy (explicit profile) token must pass verifierBuilder: %v", err)
	}

	// 普通 API 服务账号 client_credentials 令牌：token_profile=resource_client_credentials
	rcc := signTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": aud, "sub": "sa:machine-1", "tenant_id": "t1",
		"user_id": "machine-1", "client_id": "sa_machine-1", "scope": "directory.read",
		"token_profile": string(contract.TokenProfileResourceClientCredentials),
		"exp":           now + 3600, "iat": now,
	})
	identity, err := v.Verify(context.Background(), rcc)
	if err != nil {
		t.Fatalf("resource_client_credentials token must pass verifierBuilder: %v", err)
	}
	if !identity.IsMachine {
		t.Errorf("resource_client_credentials token IsMachine = false, want true")
	}

	// 未显式接受的 resource_delegated 不得被这个 verifier 接受（完整集合不是"全收"）。
	delegated := signTestToken(t, key, "kid-1", jwt.MapClaims{
		"iss": issuer, "aud": aud, "sub": "person:p1", "person_id": "p1",
		"tenant_id": "t1", "user_id": "u1", "client_id": "mcp-client", "scope": "orders:read",
		"token_profile": string(contract.TokenProfileResourceDelegated),
		"exp":           now + 3600, "iat": now,
	})
	if _, err := v.Verify(context.Background(), delegated); err == nil {
		t.Error("resource_delegated token must NOT be accepted by verifierBuilder (only legacy + resource_client_credentials)")
	}
}
