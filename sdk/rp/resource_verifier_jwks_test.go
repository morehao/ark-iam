package rp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/contract"
)

// TestNewResourceVerifierFromJWKS_RealJWKSAndProfileBoundary 覆盖 T9 的 MCP 资源
// 便捷入口：真实 httptest JWKS 预取 → 接受 T7 形态的 resource_delegated 令牌；
// 同 issuer / 同 aud / 同签名 key 的旧 access / 服务账号令牌仍被拒绝。
func TestNewResourceVerifierFromJWKS_RealJWKSAndProfileBoundary(t *testing.T) {
	k := newTestKey(t, "kid-http-1")
	var requests int32
	srv := jwksServer(t, func() []byte { return jwksBody(t, k) }, &requests)
	ctx := context.Background()

	rv, keys, err := NewResourceVerifierFromJWKS(ctx, srv.URL+"/oidc/keys", testIssuer, testResourceURI,
		WithResourceRequiredScopes("orders:read"),
	)
	require.NoError(t, err)
	require.NotNil(t, rv)
	require.NotNil(t, keys)
	defer keys.Close()
	require.Equal(t, int32(1), atomic.LoadInt32(&requests), "构造期必须同步预取一次真实 JWKS")

	// 模拟 T7 将签发的 resource token 形态（含 token_profile=resource_delegated、
	// typ=at+jwt、sub=person:<id>、tenant_id、user_id=租户成员、client_id、scope、groups）。
	resourceToken := signResourceToken(t, k, func(c jwt.MapClaims) {
		c["client_id"] = "mcp-client"
		c["scope"] = "orders:read offline_access"
		c["groups"] = []string{"reader"}
	})
	id, err := rv.Verify(ctx, resourceToken)
	require.NoError(t, err)
	assert.Equal(t, "person-1", id.PersonID)
	assert.Equal(t, "tenant-1", id.TenantID)
	assert.Equal(t, "user-1", id.UserID)
	assert.Equal(t, "mcp-client", id.ClientID)
	assert.Equal(t, contract.TokenProfileResourceDelegated, id.TokenProfile)
	assert.True(t, id.HasScope("orders:read"))
	assert.False(t, id.IsMachine)
	assert.Equal(t, []string{"reader"}, id.Groups)

	// 同 issuer / 同 aud / 同签名 key 的旧 person access token：无 profile → 拒绝。
	legacyPerson := legacyAccessToken(t, k, testResourceURI, nil)
	_, err = rv.Verify(ctx, legacyPerson)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	// 同 issuer / 同 aud / 同签名 key 的旧服务账号 token：aud 对了也拒绝。
	legacyService := legacyAccessToken(t, k, testResourceURI, func(c jwt.MapClaims) {
		c["sub"] = "sa:machine-user-1"
		c["token_usage"] = string(contract.TokenUsageMachine)
		c["client_id"] = "sa_machine-user-1"
		c["user_id"] = "machine-user-1"
		delete(c, "person_id")
	})
	_, err = rv.Verify(ctx, legacyService)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	// 显式 token_profile=legacy 的旧令牌同样进不了 MCP 资源入口。
	explicitLegacy := signResourceToken(t, k, func(c jwt.MapClaims) {
		c["token_profile"] = string(contract.TokenProfileLegacy)
	})
	_, err = rv.Verify(ctx, explicitLegacy)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	// 失效边界：typ / aud / scope / 有效期 / 未知 profile。
	cases := []struct {
		name   string
		token  string
		wantIs error
	}{
		{
			name:   "wrong typ",
			token:  signProfileToken(t, k, "JWT", resourceDelegatedClaims()),
			wantIs: contract.ErrBadTokenType,
		},
		{
			name: "wrong aud",
			token: signResourceToken(t, k, func(c jwt.MapClaims) {
				c["aud"] = "https://mcp.example.com/other"
			}),
			wantIs: contract.ErrBadAudience,
		},
		{
			name: "missing required scope",
			token: signResourceToken(t, k, func(c jwt.MapClaims) {
				c["scope"] = "orders:write"
			}),
			wantIs: contract.ErrMissingScope,
		},
		{
			name: "expired",
			token: signResourceToken(t, k, func(c jwt.MapClaims) {
				c["exp"] = time.Now().Add(-time.Hour).Unix()
			}),
			wantIs: contract.ErrExpired,
		},
		{
			name: "unknown profile",
			token: signResourceToken(t, k, func(c jwt.MapClaims) {
				c["token_profile"] = "future_profile"
			}),
			wantIs: contract.ErrUnknownTokenProfile,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := rv.Verify(ctx, tc.token)
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.wantIs)
		})
	}
}

// TestNewVerifierFromJWKS_DefaultRemainsLegacy 断言新增资源便捷入口不改通用入口：
// NewVerifierFromJWKS 仍默认只接受 legacy；显式 WithTokenProfile(resource_delegated)
// 时才接受新资源令牌。
func TestNewVerifierFromJWKS_DefaultRemainsLegacy(t *testing.T) {
	k := newTestKey(t, "kid-http-2")
	var requests int32
	srv := jwksServer(t, func() []byte { return jwksBody(t, k) }, &requests)
	ctx := context.Background()

	legacyVerifier, legacyKeys, err := NewVerifierFromJWKS(ctx, srv.URL+"/oidc/keys",
		WithIssuer(testIssuer), WithAudiences(testAudience, testResourceURI))
	require.NoError(t, err)
	defer legacyKeys.Close()

	legacyToken := legacyAccessToken(t, k, testAudience, nil)
	id, err := legacyVerifier.Verify(ctx, legacyToken)
	require.NoError(t, err)
	assert.Equal(t, contract.TokenProfileLegacy, id.TokenProfile)

	resourceToken := signResourceToken(t, k, nil)
	_, err = legacyVerifier.Verify(ctx, resourceToken)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	unknown := legacyAccessToken(t, k, testAudience, func(c jwt.MapClaims) {
		c["token_profile"] = "future_profile"
	})
	_, err = legacyVerifier.Verify(ctx, unknown)
	assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)

	// 通用便捷入口同样可显式选 resource profile；此时旧 token 被拒。
	resourceVerifier, resourceKeys, err := NewVerifierFromJWKS(ctx, srv.URL+"/oidc/keys",
		WithIssuer(testIssuer),
		WithAudiences(testResourceURI),
		WithTokenProfile(contract.TokenProfileResourceDelegated),
	)
	require.NoError(t, err)
	defer resourceKeys.Close()
	_, err = resourceVerifier.Verify(ctx, resourceToken)
	require.NoError(t, err)
	_, err = resourceVerifier.Verify(ctx, legacyToken)
	assert.ErrorIs(t, err, contract.ErrBadAudience)
	// 用同 aud 的旧 token 才能把错误归因到 profile 而不是 aud。
	_, err = resourceVerifier.Verify(ctx, legacyAccessToken(t, k, testResourceURI, nil))
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
}

// TestNewResourceVerifierFromJWKS_ConfigFailsBeforeNetwork 配置缺失必须在发起 JWKS
// 网络请求前失败（ErrVerifierConfig），而不是先拉密钥再报错或带着空配置运行。
func TestNewResourceVerifierFromJWKS_ConfigFailsBeforeNetwork(t *testing.T) {
	k := newTestKey(t, "kid-http-3")
	var requests int32
	srv := jwksServer(t, func() []byte { return jwksBody(t, k) }, &requests)
	ctx := context.Background()

	cases := []struct {
		name                      string
		jwksURL, issuer, resource string
	}{
		{name: "empty jwksURL", jwksURL: "", issuer: testIssuer, resource: testResourceURI},
		{name: "blank jwksURL", jwksURL: "   ", issuer: testIssuer, resource: testResourceURI},
		{name: "empty issuer", jwksURL: srv.URL + "/oidc/keys", issuer: "", resource: testResourceURI},
		{name: "blank issuer", jwksURL: srv.URL + "/oidc/keys", issuer: " \t", resource: testResourceURI},
		{name: "empty resource", jwksURL: srv.URL + "/oidc/keys", issuer: testIssuer, resource: ""},
		{name: "blank resource", jwksURL: srv.URL + "/oidc/keys", issuer: testIssuer, resource: "  "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rv, keys, err := NewResourceVerifierFromJWKS(ctx, tc.jwksURL, tc.issuer, tc.resource)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrVerifierConfig)
			assert.Nil(t, rv)
			assert.Nil(t, keys)
		})
	}
	assert.Equal(t, int32(0), atomic.LoadInt32(&requests), "配置缺失时不得发起任何 JWKS 网络请求")
}

// TestNewResourceVerifierFromJWKS_PrefetchFailureFailsFast 覆盖 JWKS 预取失败：
// 构造即返回错误（不返回可用的半成品 verifier），避免"起来了但全部 401"。
func TestNewResourceVerifierFromJWKS_PrefetchFailureFailsFast(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	rv, keys, err := NewResourceVerifierFromJWKS(context.Background(), srv.URL+"/oidc/keys", testIssuer, testResourceURI)
	require.Error(t, err)
	assert.Nil(t, rv)
	assert.Nil(t, keys)
	assert.False(t, errors.Is(err, ErrVerifierConfig), "网络/预取失败不是配置错误")
}

// TestNewResourceVerifierFromJWKS_UnknownKidFailsClosed 覆盖未知 kid：不匹配任何已发布
// 密钥的令牌被拒绝（ErrUnknownKid），不会被误当成有效资源令牌放行。
func TestNewResourceVerifierFromJWKS_UnknownKidFailsClosed(t *testing.T) {
	k := newTestKey(t, "kid-known")
	var requests int32
	srv := jwksServer(t, func() []byte { return jwksBody(t, k) }, &requests)
	ctx := context.Background()

	rv, keys, err := NewResourceVerifierFromJWKS(ctx, srv.URL+"/oidc/keys", testIssuer, testResourceURI)
	require.NoError(t, err)
	defer keys.Close()

	unknown := newTestKey(t, "kid-unknown")
	_, err = rv.Verify(ctx, signResourceToken(t, unknown, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrUnknownKid)
	// 预取刚完成仍在 1 分钟限速窗口内：未知 kid 不会立刻重复拉取 JWKS。
	assert.Equal(t, int32(1), atomic.LoadInt32(&requests))
}

// TestNewResourceVerifier_KeyRotationViaJWKSRefresh 覆盖资源校验链路下的密钥轮换：
// 手写装配（NewKeys + WithMinRefreshInterval(0) + NewResourceVerifier）时未知 kid
// 触发一次 JWKS 刷新后，新 key 签发的 resource token 可通过，旧 key 仍可用。
func TestNewResourceVerifier_KeyRotationViaJWKSRefresh(t *testing.T) {
	oldKey := newTestKey(t, "kid-old")
	newKey := newTestKey(t, "kid-new")
	var requests int32
	body := jwksBody(t, oldKey)
	srv := jwksServer(t, func() []byte { return body }, &requests)
	ctx := context.Background()

	ks, err := NewKeys(ctx, srv.URL+"/oidc/keys", WithMinRefreshInterval(0))
	require.NoError(t, err)
	defer ks.Close()
	require.Equal(t, int32(1), atomic.LoadInt32(&requests))

	rv, err := NewResourceVerifier(ks, testIssuer, testResourceURI)
	require.NoError(t, err)

	// 旧 key 签发的新资源令牌通过。
	_, err = rv.Verify(ctx, signResourceToken(t, oldKey, nil))
	require.NoError(t, err)

	// 模拟轮换：JWKS 追加新 key（旧 key 仍在保留窗口内）。
	body = jwksBody(t, oldKey, newKey)
	id, err := rv.Verify(ctx, signResourceToken(t, newKey, nil))
	require.NoError(t, err, "未知 kid 应触发一次刷新后通过")
	assert.Equal(t, contract.TokenProfileResourceDelegated, id.TokenProfile)
	assert.GreaterOrEqual(t, atomic.LoadInt32(&requests), int32(2))

	// 旧 key 仍可验签，直到其从 JWKS 移除/令牌过期。
	_, err = rv.Verify(ctx, signResourceToken(t, oldKey, nil))
	require.NoError(t, err)
}
