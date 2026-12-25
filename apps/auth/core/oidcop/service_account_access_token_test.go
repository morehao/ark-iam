package oidcop

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// decodeJWTParts 拆开 JWS 的 header/payload（不验签，只读 JSON 字段）。
func decodeJWTParts(t *testing.T, token string) (map[string]any, map[string]any) {
	t.Helper()
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)
	dec := func(s string) map[string]any {
		raw, err := base64.RawURLEncoding.DecodeString(s)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		return m
	}
	return dec(parts[0]), dec(parts[1])
}

// TestIssueServiceAccountAccessToken 锁定服务账号 client_credentials token 的
// resource_client_credentials 契约（设计 §1.2）：
//   - header typ=at+jwt、kid=当前签名 key、alg=RS256；
//   - token_profile=resource_client_credentials；不写 token_usage / person_id；
//   - sub=sa:<id>、client_id、tenant_id、user_id、aud 唯一=resource audience、scope、groups；
//   - exp-iat ≤ 900s、jti 非空。
func TestIssueServiceAccountAccessToken(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	storage := NewOIDCStorage(nil, NewPersistentStore(), privateKey, "test-key")

	const issuer = "https://iam.example.com/oidc"
	req := &ServiceAccountTokenRequest{
		TenantID: "t1",
		UserID:   "sa-1",
		ClientID: "sa_sa-1",
		Scopes:   []string{"orders:read"},
		Audience: []string{"https://orders.example.com/mcp"},
		Groups:   []string{"operator"},
	}
	ctx := op.ContextWithIssuer(context.Background(), issuer)
	token, err := storage.IssueServiceAccountAccessToken(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, token)

	header, claims := decodeJWTParts(t, token)
	require.Equal(t, "at+jwt", header["typ"], "resource_client_credentials 必须 typ=at+jwt")
	require.Equal(t, "test-key", header["kid"])
	require.Equal(t, "RS256", header["alg"])

	require.Equal(t, "resource_client_credentials", claims["token_profile"])
	_, hasTokenUsage := claims["token_usage"]
	require.False(t, hasTokenUsage, "不得写 token_usage")
	_, hasPersonID := claims["person_id"]
	require.False(t, hasPersonID, "不得写 person_id")

	require.Equal(t, "sa:sa-1", claims["sub"])
	require.Equal(t, "sa_sa-1", claims["client_id"])
	require.Equal(t, "t1", claims["tenant_id"])
	require.Equal(t, "sa-1", claims["user_id"])
	require.Equal(t, "orders:read", claims["scope"])
	require.Equal(t, []any{"operator"}, claims["groups"])
	require.Equal(t, issuer, claims["iss"])
	require.NotEmpty(t, claims["jti"])

	aud, ok := claims["aud"].([]any)
	require.True(t, ok)
	require.Equal(t, []any{"https://orders.example.com/mcp"}, aud)

	exp, ok := claims["exp"].(float64)
	require.True(t, ok)
	iat, ok := claims["iat"].(float64)
	require.True(t, ok)
	require.LessOrEqual(t, exp-iat, float64(900), "exp-iat ≤ 900s")
	require.Greater(t, exp-iat, float64(0))
}
