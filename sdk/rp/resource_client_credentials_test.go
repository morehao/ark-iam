package rp

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/contract"
)

// resourceClientCredentialsClaims 是 resource_client_credentials access token 的合法
// claim 基线（服务账号经 client_credentials 签发）：typ=at+jwt、sub=sa:<id>、
// tenant_id / client_id / scope / token_profile 齐全；无 token_usage、无 person_id。
func resourceClientCredentialsClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"sub":           "sa:machine-user-1",
		"tenant_id":     "tenant-1",
		"user_id":       "machine-user-1",
		"client_id":     "sa_machine-user-1",
		"scope":         "orders:read orders:write",
		"iss":           testIssuer,
		"aud":           testResourceURI,
		"token_profile": string(contract.TokenProfileResourceClientCredentials),
		"exp":           time.Now().Add(time.Hour).Unix(),
		"iat":           time.Now().Unix(),
	}
}

// signClientCredentialsToken 签发合法 resource_client_credentials 令牌（header typ=at+jwt）。
func signClientCredentialsToken(t *testing.T, k testKey, mutate func(jwt.MapClaims)) string {
	t.Helper()
	claims := resourceClientCredentialsClaims()
	if mutate != nil {
		mutate(claims)
	}
	return signProfileToken(t, k, contract.AccessTokenTyp, claims)
}

// newAcceptBothResourceVerifier 构造显式接受 resource_delegated + resource_client_credentials
// 两个资源 profile 的 ResourceVerifier（逐资源 opt-in 的终局形态）。
func newAcceptBothResourceVerifier(t *testing.T, k testKey, opts ...ResourceVerifierOption) *ResourceVerifier {
	t.Helper()
	base := []ResourceVerifierOption{
		WithAcceptedTokenProfiles(contract.TokenProfileResourceDelegated, contract.TokenProfileResourceClientCredentials),
	}
	rv, err := NewResourceVerifier(newKeysFromKeyset(t, k), testIssuer, testResourceURI, append(base, opts...)...)
	require.NoError(t, err)
	return rv
}

// TestResourceVerifier_AcceptedProfiles_BothPass 覆盖 M3 正向：显式接受两个资源
// profile 时，resource_delegated 与 resource_client_credentials 分别通过，并各自
// 归到正确的 profile 与主体形状。
func TestResourceVerifier_AcceptedProfiles_BothPass(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv := newAcceptBothResourceVerifier(t, k)
	ctx := context.Background()

	delegated, err := rv.Verify(ctx, signResourceToken(t, k, nil))
	require.NoError(t, err)
	assert.Equal(t, contract.TokenProfileResourceDelegated, delegated.TokenProfile)
	assert.False(t, delegated.IsMachine)
	assert.Equal(t, "person-1", delegated.PersonID)

	machine, err := rv.Verify(ctx, signClientCredentialsToken(t, k, nil))
	require.NoError(t, err)
	assert.Equal(t, contract.TokenProfileResourceClientCredentials, machine.TokenProfile)
	assert.True(t, machine.IsMachine, "IsMachine 由已验证 token_profile=resource_client_credentials 推导")
	assert.Equal(t, "", machine.PersonID)
	assert.Equal(t, "machine-user-1", machine.UserID)
	assert.Equal(t, "tenant-1", machine.TenantID)
	assert.Equal(t, "sa_machine-user-1", machine.ClientID)
	assert.True(t, machine.HasScope("orders:read"))
}

// TestResourceVerifier_DefaultRejectsClientCredentialsToken 覆盖 M3：默认（不传
// WithAcceptedTokenProfiles）仍只接受 resource_delegated —— 新 profile 令牌被拒
// （ErrTokenProfileMismatch），现状不变。
func TestResourceVerifier_DefaultRejectsClientCredentialsToken(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv := newTestResourceVerifier(t, k) // 默认只 resource_delegated
	ctx := context.Background()

	_, err := rv.Verify(ctx, signClientCredentialsToken(t, k, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	// 默认入口仍接受 delegated（现状不变）。
	id, err := rv.Verify(ctx, signResourceToken(t, k, nil))
	require.NoError(t, err)
	assert.Equal(t, contract.TokenProfileResourceDelegated, id.TokenProfile)
}

// TestResourceVerifier_AcceptedProfiles_OnlyClientCredentialsRejectsDelegated 覆盖
// 双向不互认：只显式接受 resource_client_credentials 的入口，delegated 令牌被拒。
func TestResourceVerifier_AcceptedProfiles_OnlyClientCredentialsRejectsDelegated(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv, err := NewResourceVerifier(newKeysFromKeyset(t, k), testIssuer, testResourceURI,
		WithAcceptedTokenProfiles(contract.TokenProfileResourceClientCredentials))
	require.NoError(t, err)
	ctx := context.Background()

	_, err = rv.Verify(ctx, signResourceToken(t, k, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	id, err := rv.Verify(ctx, signClientCredentialsToken(t, k, nil))
	require.NoError(t, err)
	assert.Equal(t, contract.TokenProfileResourceClientCredentials, id.TokenProfile)
	assert.True(t, id.IsMachine)
}

// TestResourceVerifier_AcceptedProfiles_OnlyDelegatedRejectsClientCredentials 覆盖
// 另一向：只显式接受 resource_delegated 的入口，新 profile 令牌被拒。
func TestResourceVerifier_AcceptedProfiles_OnlyDelegatedRejectsClientCredentials(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv, err := NewResourceVerifier(newKeysFromKeyset(t, k), testIssuer, testResourceURI,
		WithAcceptedTokenProfiles(contract.TokenProfileResourceDelegated))
	require.NoError(t, err)

	_, err = rv.Verify(context.Background(), signClientCredentialsToken(t, k, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
}

// TestResourceVerifier_AcceptedProfiles_FailClosed 覆盖 M3 的 fail-closed 集合：
// WithAcceptedTokenProfiles 空集合、legacy、空字符串、未知值 ⇒ NewResourceVerifier
// 返回 ErrVerifierConfig（不能"退回默认 delegated"，也不能放 legacy 进可接受面）。
func TestResourceVerifier_AcceptedProfiles_FailClosed(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)

	badSets := []struct {
		name     string
		profiles []contract.TokenProfile
	}{
		{name: "empty explicit set", profiles: []contract.TokenProfile{}},
		{name: "legacy only", profiles: []contract.TokenProfile{contract.TokenProfileLegacy}},
		{name: "legacy plus delegated", profiles: []contract.TokenProfile{contract.TokenProfileLegacy, contract.TokenProfileResourceDelegated}},
		{name: "empty string", profiles: []contract.TokenProfile{contract.TokenProfile("")}},
		{name: "unknown value", profiles: []contract.TokenProfile{contract.TokenProfile("future_profile")}},
		{name: "delegated plus unknown", profiles: []contract.TokenProfile{contract.TokenProfileResourceDelegated, contract.TokenProfile("bogus")}},
		{name: "client credentials plus legacy", profiles: []contract.TokenProfile{contract.TokenProfileResourceClientCredentials, contract.TokenProfileLegacy}},
	}
	for _, tc := range badSets {
		t.Run(tc.name, func(t *testing.T) {
			rv, err := NewResourceVerifier(ks, testIssuer, testResourceURI,
				WithAcceptedTokenProfiles(tc.profiles...))
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrVerifierConfig)
			assert.Nil(t, rv)
		})
	}

	// 显式 WithAcceptedTokenProfiles() 空参数也 fail-closed（不是"退回默认 delegated"）。
	rv, err := NewResourceVerifier(ks, testIssuer, testResourceURI, WithAcceptedTokenProfiles())
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrVerifierConfig)
	assert.Nil(t, rv)
}

// TestResourceClientCredentialsToken_RejectsInvalidShapes 覆盖新 profile 的分
// profile 校验：typ=at+jwt、iss 精确、aud 唯一且精确等于 resource、scope 非空、
// sub=sa:<id> 可解析、tenant_id/client_id 非空、出现 person_id 即拒；不要求 token_usage。
func TestResourceClientCredentialsToken_RejectsInvalidShapes(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv := newAcceptBothResourceVerifier(t, k)
	ctx := context.Background()

	// 合法基线：无 token_usage 也通过（不要求 token_usage）。
	valid := resourceClientCredentialsClaims()
	assert.NotContains(t, valid, "token_usage")
	_, err := rv.Verify(ctx, signProfileToken(t, k, contract.AccessTokenTyp, valid))
	require.NoError(t, err)

	// typ 违例：缺 typ / JWT / 其它。
	for _, headerTyp := range []string{"", "JWT", "application/json"} {
		name := headerTyp
		if name == "" {
			name = "missing"
		}
		t.Run("typ "+name, func(t *testing.T) {
			_, err := rv.Verify(ctx, signProfileToken(t, k, headerTyp, resourceClientCredentialsClaims()))
			require.Error(t, err)
			assert.ErrorIs(t, err, contract.ErrBadTokenType)
		})
	}

	t.Run("wrong issuer", func(t *testing.T) {
		_, err := rv.Verify(ctx, signClientCredentialsToken(t, k, func(c jwt.MapClaims) {
			c["iss"] = "https://evil.example.com/oidc"
		}))
		assert.ErrorIs(t, err, contract.ErrBadIssuer)
	})
	t.Run("wrong audience", func(t *testing.T) {
		_, err := rv.Verify(ctx, signClientCredentialsToken(t, k, func(c jwt.MapClaims) {
			c["aud"] = "https://mcp.example.com/other"
		}))
		assert.ErrorIs(t, err, contract.ErrBadAudience)
	})
	t.Run("multiple audiences", func(t *testing.T) {
		_, err := rv.Verify(ctx, signClientCredentialsToken(t, k, func(c jwt.MapClaims) {
			c["aud"] = []string{testResourceURI, "https://mcp.example.com/other"}
		}))
		assert.ErrorIs(t, err, contract.ErrBadAudience)
	})

	cases := []struct {
		name   string
		mutate func(jwt.MapClaims)
		want   error
	}{
		{name: "missing scope", mutate: func(c jwt.MapClaims) { delete(c, "scope") }, want: contract.ErrMissingClaim},
		{name: "blank scope", mutate: func(c jwt.MapClaims) { c["scope"] = "   " }, want: contract.ErrMissingClaim},
		{name: "missing tenant_id", mutate: func(c jwt.MapClaims) { delete(c, "tenant_id") }, want: contract.ErrMissingClaim},
		{name: "blank tenant_id", mutate: func(c jwt.MapClaims) { c["tenant_id"] = "  " }, want: contract.ErrMissingClaim},
		{name: "missing client_id", mutate: func(c jwt.MapClaims) { delete(c, "client_id") }, want: contract.ErrMissingClaim},
		{name: "blank client_id", mutate: func(c jwt.MapClaims) { c["client_id"] = " " }, want: contract.ErrMissingClaim},
		{name: "missing sub", mutate: func(c jwt.MapClaims) { delete(c, "sub") }, want: contract.ErrMissingClaim},
		{name: "sub is a person subject", mutate: func(c jwt.MapClaims) { c["sub"] = "person:person-1" }, want: contract.ErrMissingClaim},
		{name: "sub has no sa: prefix", mutate: func(c jwt.MapClaims) { c["sub"] = "machine-user-1" }, want: contract.ErrMissingClaim},
		{name: "sub sa: with empty id", mutate: func(c jwt.MapClaims) { c["sub"] = "sa:" }, want: contract.ErrMissingClaim},
		{name: "person_id present rejected", mutate: func(c jwt.MapClaims) { c["person_id"] = "person-1" }, want: contract.ErrTokenProfileMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := rv.Verify(ctx, signClientCredentialsToken(t, k, tc.mutate))
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.want)
		})
	}

	// 过期 / 签名错误沿用通用 sentinel。
	t.Run("expired", func(t *testing.T) {
		_, err := rv.Verify(ctx, signClientCredentialsToken(t, k, func(c jwt.MapClaims) {
			c["exp"] = time.Now().Add(-time.Hour).Unix()
		}))
		assert.ErrorIs(t, err, contract.ErrExpired)
	})
	t.Run("bad signature", func(t *testing.T) {
		other := newTestKey(t, "kid-1")
		_, err := rv.Verify(ctx, signClientCredentialsToken(t, other, nil))
		assert.ErrorIs(t, err, contract.ErrBadSignature)
	})
}

// TestResourceClientCredentialsToken_NotAcceptedByDelegatedOnlyEntry 覆盖「新 profile
// 不得被只接受 resource_delegated 的入口接受」（同 aud / 同 issuer / 同签名 key）。
func TestResourceClientCredentialsToken_NotAcceptedByDelegatedOnlyEntry(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv := newTestResourceVerifier(t, k) // 默认只 delegated
	_, err := rv.Verify(context.Background(), signClientCredentialsToken(t, k, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
}

// TestVerify_GeneralVerifierDefaultRejectsClientCredentialsProfile 覆盖 M3：
// 通用 Verifier 默认仍 legacy、不自动接受新 profile；调用方需显式
// WithTokenProfiles(legacy, resource_client_credentials) 才接受。
func TestVerify_GeneralVerifierDefaultRejectsClientCredentialsProfile(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)
	ctx := context.Background()

	defaultVerifier := NewVerifier(ks, WithIssuer(testIssuer), WithAudiences(testResourceURI))
	_, err := defaultVerifier.Verify(ctx, signClientCredentialsToken(t, k, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	explicit := NewVerifier(ks,
		WithIssuer(testIssuer),
		WithAudiences(testResourceURI),
		WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceClientCredentials),
	)
	id, err := explicit.Verify(ctx, signClientCredentialsToken(t, k, nil))
	require.NoError(t, err)
	assert.True(t, id.IsMachine)
	assert.Equal(t, contract.TokenProfileResourceClientCredentials, id.TokenProfile)

	// 该显式集合仍按 profile 校验主体形状：person_id 出现即拒。
	_, err = explicit.Verify(ctx, signClientCredentialsToken(t, k, func(c jwt.MapClaims) {
		c["person_id"] = "person-1"
	}))
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
}

// TestVerify_GeneralVerifierClientCredentialsProfileRequiresIssuerAndAudience 覆盖：
// 期望集合含 resource_client_credentials 时同样强制 issuer/aud 收紧（fail-closed）。
func TestVerify_GeneralVerifierClientCredentialsProfileRequiresIssuerAndAudience(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)
	ctx := context.Background()

	v := NewVerifier(ks, WithTokenProfiles(contract.TokenProfileResourceClientCredentials))
	_, err := v.Verify(ctx, signClientCredentialsToken(t, k, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrVerifierConfig)

	v2 := NewVerifier(ks, WithIssuer(testIssuer), WithTokenProfiles(contract.TokenProfileResourceClientCredentials))
	_, err = v2.Verify(ctx, signClientCredentialsToken(t, k, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrVerifierConfig)
}

// TestResourceVerifier_AcceptedProfiles_RequiredScopesStillApply 覆盖：显式接受两
// profile 后，WithResourceRequiredScopes 的授权判定对两个 profile 都生效（缺 scope →
// ErrMissingScope，不是 profile 错）。
func TestResourceVerifier_AcceptedProfiles_RequiredScopesStillApply(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv := newAcceptBothResourceVerifier(t, k, WithResourceRequiredScopes("orders:admin"))
	ctx := context.Background()

	_, err := rv.Verify(ctx, signClientCredentialsToken(t, k, nil))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrMissingScope)
	assert.NotErrorIs(t, err, contract.ErrTokenProfileMismatch)

	ok := signClientCredentialsToken(t, k, func(c jwt.MapClaims) { c["scope"] = "orders:admin" })
	id, err := rv.Verify(ctx, ok)
	require.NoError(t, err)
	assert.True(t, id.HasScope("orders:admin"))
}

// TestNewResourceVerifierFromJWKS_AcceptedProfilesFailFast 覆盖：显式 accepted set
// 非法时 NewResourceVerifierFromJWKS 必须在发起 JWKS 网络请求前失败（ErrVerifierConfig），
// 而不是先拉密钥再报错。
func TestNewResourceVerifierFromJWKS_AcceptedProfilesFailFast(t *testing.T) {
	k := newTestKey(t, "kid-http-9")
	var requests int32
	srv := jwksServer(t, func() []byte { return jwksBody(t, k) }, &requests)
	ctx := context.Background()

	for _, profiles := range [][]contract.TokenProfile{
		{contract.TokenProfileLegacy},
		{contract.TokenProfile("bogus")},
	} {
		rv, keys, err := NewResourceVerifierFromJWKS(ctx, srv.URL+"/oidc/keys", testIssuer, testResourceURI,
			WithAcceptedTokenProfiles(profiles...))
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrVerifierConfig)
		assert.Nil(t, rv)
		assert.Nil(t, keys)
	}
	assert.Equal(t, int32(0), atomic.LoadInt32(&requests), "配置非法时不得发起任何 JWKS 网络请求")
}
