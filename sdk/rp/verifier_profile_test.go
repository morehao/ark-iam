package rp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/contract"
)

const testResourceURI = "https://mcp.example.com/orders"

// signProfileToken 用指定密钥签发任意 header typ + claims 的令牌。
// headerTyp == "" 表示刻意省略 typ 头（用于负向用例）。
func signProfileToken(t *testing.T, k testKey, headerTyp string, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = k.kid
	if headerTyp == "" {
		delete(token.Header, contract.HeaderTyp)
	} else {
		token.Header[contract.HeaderTyp] = headerTyp
	}
	signed, err := token.SignedString(k.key)
	require.NoError(t, err)
	return signed
}

// resourceDelegatedClaims 是新资源 access token 的合法 claim 基线。
func resourceDelegatedClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"sub":           "person:person-1",
		"person_id":     "person-1",
		"tenant_id":     "tenant-1",
		"user_id":       "user-1",
		"client_id":     "mcp-client",
		"scope":         "orders:read orders:write",
		"iss":           testIssuer,
		"aud":           testResourceURI,
		"token_profile": string(contract.TokenProfileResourceDelegated),
		"exp":           time.Now().Add(time.Hour).Unix(),
		"iat":           time.Now().Unix(),
	}
}

// signResourceToken 签发合法 resource_delegated 令牌（header typ=at+jwt）。
func signResourceToken(t *testing.T, k testKey, mutate func(jwt.MapClaims)) string {
	t.Helper()
	claims := resourceDelegatedClaims()
	if mutate != nil {
		mutate(claims)
	}
	return signProfileToken(t, k, contract.AccessTokenTyp, claims)
}

// legacyAccessToken 签发与资源令牌同 issuer / 同 aud / 同签名 key 的旧 access token。
func legacyAccessToken(t *testing.T, k testKey, aud string, mutate func(jwt.MapClaims)) string {
	t.Helper()
	claims := jwt.MapClaims{
		"sub":       "person:person-1",
		"person_id": "person-1",
		"tenant_id": "tenant-1",
		"user_id":   "user-1",
		"client_id": testAudience,
		"iss":       testIssuer,
		"aud":       aud,
		"exp":       time.Now().Add(time.Hour).Unix(),
		"iat":       time.Now().Unix(),
	}
	if mutate != nil {
		mutate(claims)
	}
	return signProfileToken(t, k, "JWT", claims)
}

// newResourceProfileVerifier 构造只接受 resource_delegated 的通用 Verifier
// （等价于显式配置入口，非 MCP ResourceVerifier 便捷入口）。
func newResourceProfileVerifier(t *testing.T, k testKey, opts ...VerifierOption) *Verifier {
	t.Helper()
	ks := newKeysFromKeyset(t, k)
	base := []VerifierOption{
		WithKeySource(ks),
		WithIssuer(testIssuer),
		WithAudiences(testResourceURI),
		WithTokenProfile(contract.TokenProfileResourceDelegated),
	}
	return NewVerifier(ks, append(base, opts...)...)
}

// ---------- 默认 legacy 策略 ----------

// TestVerify_DefaultPolicyAcceptsOnlyLegacy 覆盖 V4/V9 的反向封堵：
// 未显式指定 profile 的旧调用默认只接受 legacy；
// 新 resource token 即使同 issuer / 同 aud / 同签名 key 也被拒绝。
func TestVerify_DefaultPolicyAcceptsOnlyLegacy(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)
	// 与 pkg/appassembly、apps/*/app.go 的 verifierBuilder 完全同形态：
	// 只传 WithIssuer + WithAudiences，不传任何 profile 选项。
	v := NewVerifier(ks, WithIssuer(testIssuer), WithAudiences(testAudience, testResourceURI))

	t.Run("old person access token passes as legacy", func(t *testing.T) {
		id, err := v.Verify(context.Background(), legacyAccessToken(t, k, testAudience, nil))
		require.NoError(t, err)
		assert.Equal(t, contract.TokenProfileLegacy, id.TokenProfile)
		assert.Equal(t, "person-1", id.PersonID)
	})
	t.Run("old service account token is no longer a machine identity", func(t *testing.T) {
		// D8：token_usage 不再是判据，IsMachine 由 token_profile 推导。
		// 旧 legacy 服务账号令牌（token_usage=machine、无 token_profile）既无 person sub、
		// 也无 resource_client_credentials profile → 既非 person 也非 machine → 被拒。
		token := legacyAccessToken(t, k, testResourceURI, func(c jwt.MapClaims) {
			c["sub"] = "sa:machine-user-1"
			c["token_usage"] = string(contract.TokenUsageMachine)
			c["client_id"] = "sa_machine-user-1"
			c["user_id"] = "machine-user-1"
			delete(c, "person_id")
		})
		_, err := v.Verify(context.Background(), token)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract.ErrMissingClaim)
	})
	t.Run("explicit legacy claim passes", func(t *testing.T) {
		token := legacyAccessToken(t, k, testAudience, func(c jwt.MapClaims) {
			c["token_profile"] = string(contract.TokenProfileLegacy)
		})
		id, err := v.Verify(context.Background(), token)
		require.NoError(t, err)
		assert.Equal(t, contract.TokenProfileLegacy, id.TokenProfile)
	})
	t.Run("new resource token with same issuer/aud/key is rejected", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) {
			// 刻意让 aud 命中旧 verifier 的期望（与旧服务账号资源受众同值）。
			c["aud"] = testResourceURI
		})
		_, err := v.Verify(context.Background(), token)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
	})
	t.Run("unknown profile is rejected", func(t *testing.T) {
		token := legacyAccessToken(t, k, testAudience, func(c jwt.MapClaims) {
			c["token_profile"] = "future_profile"
		})
		_, err := v.Verify(context.Background(), token)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)
		assert.NotErrorIs(t, err, contract.ErrTokenProfileMismatch)
	})
}

// TestVerify_ExplicitLegacyProfile 锁定显式 legacy 与默认 legacy 语义一致。
func TestVerify_ExplicitLegacyProfile(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)
	v := NewVerifier(ks,
		WithIssuer(testIssuer),
		WithAudiences(testAudience),
		WithTokenProfile(contract.TokenProfileLegacy),
	)
	_, err := v.Verify(context.Background(), legacyAccessToken(t, k, testAudience, nil))
	require.NoError(t, err)

	// 即使 aud 命中、签名有效，resource_delegated 也不能进 legacy 入口。
	resourceToken := signResourceToken(t, k, func(c jwt.MapClaims) { c["aud"] = testAudience })
	_, err = v.Verify(context.Background(), resourceToken)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
}

// ---------- 显式 resource_delegated 通用入口 ----------

func TestVerify_ResourceProfileAcceptsValidToken(t *testing.T) {
	k := newTestKey(t, "kid-1")
	v := newResourceProfileVerifier(t, k)

	for _, typ := range []string{contract.AccessTokenTyp, contract.AccessTokenTypMediaType} {
		t.Run("typ="+typ, func(t *testing.T) {
			claims := resourceDelegatedClaims()
			id, err := v.Verify(context.Background(), signProfileToken(t, k, typ, claims))
			require.NoError(t, err)
			assert.Equal(t, "person-1", id.PersonID)
			assert.Equal(t, "tenant-1", id.TenantID)
			assert.Equal(t, "user-1", id.UserID)
			assert.Equal(t, "mcp-client", id.ClientID)
			assert.False(t, id.IsMachine)
			assert.Equal(t, contract.TokenProfileResourceDelegated, id.TokenProfile)
			assert.Equal(t, []string{"orders:read", "orders:write"}, id.Scopes)
			assert.True(t, id.HasScope("orders:read"))
			assert.False(t, id.HasScope("orders:admin"))
		})
	}
}

func TestVerify_ResourceProfileRejectsLegacyTokenShapes(t *testing.T) {
	k := newTestKey(t, "kid-1")
	v := newResourceProfileVerifier(t, k)
	ctx := context.Background()

	t.Run("legacy person access token same issuer/aud/key", func(t *testing.T) {
		token := legacyAccessToken(t, k, testResourceURI, nil)
		_, err := v.Verify(ctx, token)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
	})
	t.Run("legacy service account token same issuer/aud/key", func(t *testing.T) {
		token := legacyAccessToken(t, k, testResourceURI, func(c jwt.MapClaims) {
			c["sub"] = "sa:machine-user-1"
			c["token_usage"] = string(contract.TokenUsageMachine)
			c["client_id"] = "sa_machine-user-1"
			c["user_id"] = "machine-user-1"
			delete(c, "person_id")
		})
		_, err := v.Verify(ctx, token)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
	})
	t.Run("explicit legacy profile", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) {
			c["token_profile"] = string(contract.TokenProfileLegacy)
		})
		_, err := v.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
	})
	t.Run("unknown profile", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) {
			c["token_profile"] = "future_profile"
		})
		_, err := v.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)
	})
}

func TestVerify_ResourceProfileRejectsWrongTyp(t *testing.T) {
	k := newTestKey(t, "kid-1")
	v := newResourceProfileVerifier(t, k)
	claims := resourceDelegatedClaims()

	for _, typ := range []string{"", "JWT", "at+jwt2", "application/json", "jwt"} {
		name := typ
		if name == "" {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			_, err := v.Verify(context.Background(), signProfileToken(t, k, typ, claims))
			require.Error(t, err)
			assert.ErrorIs(t, err, contract.ErrBadTokenType)
		})
	}
}

func TestVerify_ResourceProfileRejectsMissingResourceClaims(t *testing.T) {
	k := newTestKey(t, "kid-1")
	v := newResourceProfileVerifier(t, k)

	cases := []struct {
		name   string
		mutate func(jwt.MapClaims)
		want   error
	}{
		{name: "missing tenant_id", mutate: func(c jwt.MapClaims) { delete(c, "tenant_id") }, want: contract.ErrMissingClaim},
		{name: "blank tenant_id", mutate: func(c jwt.MapClaims) { c["tenant_id"] = "  " }, want: contract.ErrMissingClaim},
		{name: "missing user_id member", mutate: func(c jwt.MapClaims) { delete(c, "user_id") }, want: contract.ErrMissingClaim},
		{name: "blank user_id member", mutate: func(c jwt.MapClaims) { c["user_id"] = " " }, want: contract.ErrMissingClaim},
		// 「非空 scope」是 MCP 资源侧 ResourceVerifier 的不变量（设计 §1.3），不是 generic
		// Verifier 的 profile 不变量（设计 §1.1：空 scope 沿用普通 API 的「只证明身份」语义）。
		// 这些用例改由 ResourceVerifier 断言，见 TestResourceVerifier_RejectsEmptyScope。
		{name: "non-person subject", mutate: func(c jwt.MapClaims) {
			c["sub"] = "client-abc"
			delete(c, "person_id")
		}, want: contract.ErrMissingClaim},
		{name: "machine token with resource profile", mutate: func(c jwt.MapClaims) {
			c["sub"] = "sa:machine-user-1"
			c["token_usage"] = string(contract.TokenUsageMachine)
			delete(c, "person_id")
		}, want: contract.ErrTokenProfileMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			token := signResourceToken(t, k, tc.mutate)
			_, err := v.Verify(context.Background(), token)
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.want)
		})
	}
}

// TestVerify_GenericVerifierAcceptsEmptyScope 覆盖：generic Verifier（非 ResourceVerifier）
// 显式接受资源 profile 时，「空 scope」是合法的「只证明身份」令牌（设计 §1.1：空 scope 仅
// 沿用普通 API 的「只证明身份」语义；§1.3 的「非空 scope」是 ResourceVerifier 的不变量）。
func TestVerify_GenericVerifierAcceptsEmptyScope(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ctx := context.Background()

	v := newResourceProfileVerifier(t, k) // generic Verifier，只接受 resource_delegated
	for name, mutate := range map[string]func(jwt.MapClaims){
		"missing scope": func(c jwt.MapClaims) { delete(c, "scope") },
		"blank scope":   func(c jwt.MapClaims) { c["scope"] = "   " },
	} {
		t.Run("delegated "+name, func(t *testing.T) {
			id, err := v.Verify(ctx, signResourceToken(t, k, mutate))
			require.NoError(t, err)
			assert.Empty(t, id.Scopes, "空 scope 只证明身份，不应凭空造出 scope")
		})
	}

	// generic Verifier 显式接受 resource_client_credentials：空 scope 同样可过（只证明身份）。
	generic := NewVerifier(newKeysFromKeyset(t, k),
		WithIssuer(testIssuer), WithAudiences(testResourceURI),
		WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceClientCredentials))
	for name, mutate := range map[string]func(jwt.MapClaims){
		"missing scope": func(c jwt.MapClaims) { delete(c, "scope") },
		"blank scope":   func(c jwt.MapClaims) { c["scope"] = "   " },
	} {
		t.Run("client credentials "+name, func(t *testing.T) {
			id, err := generic.Verify(ctx, signClientCredentialsToken(t, k, mutate))
			require.NoError(t, err)
			assert.True(t, id.IsMachine)
			assert.Empty(t, id.Scopes)
		})
	}
}

// TestResourceVerifier_RejectsEmptyScope 覆盖：MCP 资源侧 ResourceVerifier 对两个
// accepted profile 都强制「非空 scope」（设计 §1.3）——空 scope → ErrMissingClaim。
func TestResourceVerifier_RejectsEmptyScope(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ctx := context.Background()

	delegatedOnly := newTestResourceVerifier(t, k)
	_, err := delegatedOnly.Verify(ctx, signResourceToken(t, k, func(c jwt.MapClaims) { delete(c, "scope") }))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrMissingClaim)

	both := newAcceptBothResourceVerifier(t, k)
	for name, token := range map[string]string{
		"delegated missing scope":    signResourceToken(t, k, func(c jwt.MapClaims) { delete(c, "scope") }),
		"delegated blank scope":      signResourceToken(t, k, func(c jwt.MapClaims) { c["scope"] = "   " }),
		"client creds missing scope": signClientCredentialsToken(t, k, func(c jwt.MapClaims) { delete(c, "scope") }),
		"client creds blank scope":   signClientCredentialsToken(t, k, func(c jwt.MapClaims) { c["scope"] = "   " }),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := both.Verify(ctx, token)
			require.Error(t, err)
			assert.ErrorIs(t, err, contract.ErrMissingClaim)
		})
	}
}

func TestVerify_ResourceProfileRejectsAudienceViolations(t *testing.T) {
	k := newTestKey(t, "kid-1")
	v := newResourceProfileVerifier(t, k)
	ctx := context.Background()

	t.Run("multiple audiences even if one matches", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) {
			c["aud"] = []string{testResourceURI, "https://mcp.example.com/other"}
		})
		_, err := v.Verify(ctx, token)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract.ErrBadAudience)
	})
	t.Run("wrong audience", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) {
			c["aud"] = "https://mcp.example.com/other"
		})
		_, err := v.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrBadAudience)
	})
	t.Run("missing audience", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) { delete(c, "aud") })
		_, err := v.Verify(ctx, token)
		require.Error(t, err)
		// jwt/v5 对"期望 aud 但 claim 缺失"报 required claim missing。
		assert.ErrorIs(t, err, contract.ErrMissingClaim)
	})
	t.Run("single resource audience passes", func(t *testing.T) {
		_, err := v.Verify(ctx, signResourceToken(t, k, nil))
		require.NoError(t, err)
	})
}

func TestVerify_ResourceProfileRejectsBadIssuerExpiryAndSignature(t *testing.T) {
	k := newTestKey(t, "kid-1")
	v := newResourceProfileVerifier(t, k)
	ctx := context.Background()

	t.Run("wrong issuer", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) { c["iss"] = "https://evil.example.com/oidc" })
		_, err := v.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrBadIssuer)
	})
	t.Run("expired", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() })
		_, err := v.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrExpired)
	})
	t.Run("bad signature", func(t *testing.T) {
		other := newTestKey(t, "kid-1") // 同 kid，不同密钥
		token := signResourceToken(t, other, nil)
		_, err := v.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrBadSignature)
	})
}

// TestVerify_ResourceProfileRequiresIssuerAndAudienceConfig 断言显式开启
// resource_delegated 却漏配 iss/aud 时 fail-closed（而不是静默跳过收紧）。
func TestVerify_ResourceProfileRequiresIssuerAndAudienceConfig(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)
	token := signResourceToken(t, k, nil)
	ctx := context.Background()

	cases := []struct {
		name string
		opts []VerifierOption
	}{
		{name: "missing issuer and audience", opts: []VerifierOption{WithTokenProfile(contract.TokenProfileResourceDelegated)}},
		{name: "missing audience", opts: []VerifierOption{WithIssuer(testIssuer), WithTokenProfile(contract.TokenProfileResourceDelegated)}},
		{name: "missing issuer", opts: []VerifierOption{WithAudiences(testResourceURI), WithTokenProfile(contract.TokenProfileResourceDelegated)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := NewVerifier(ks, tc.opts...)
			_, err := v.Verify(ctx, token)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrVerifierConfig)
		})
	}

	t.Run("unknown expected profile", func(t *testing.T) {
		v := NewVerifier(ks, WithIssuer(testIssuer), WithAudiences(testResourceURI),
			WithTokenProfile(contract.TokenProfile("bogus")))
		_, err := v.Verify(ctx, legacyAccessToken(t, k, testResourceURI, nil))
		assert.ErrorIs(t, err, ErrVerifierConfig)
	})
	t.Run("empty expected profile set", func(t *testing.T) {
		v := NewVerifier(ks, WithIssuer(testIssuer), WithAudiences(testAudience), WithTokenProfiles())
		_, err := v.Verify(ctx, legacyAccessToken(t, k, testAudience, nil))
		assert.ErrorIs(t, err, ErrVerifierConfig)
	})
}

// TestVerify_TokenProfilePolicyFailClosed 锁定 profile 期望策略的 fail-closed 边界：
// WithTokenProfiles() 空集合、未知期望 profile、空字符串期望值都不得"退回默认 legacy"
// 或放行任何令牌；令牌携带未知/空 profile 时在 legacy 与 resource 入口下都被拒绝。
func TestVerify_TokenProfilePolicyFailClosed(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)
	legacyToken := legacyAccessToken(t, k, testAudience, nil)
	resourceToken := signResourceToken(t, k, nil)
	ctx := context.Background()

	badPolicies := []struct {
		name string
		opt  VerifierOption
	}{
		{name: "empty token profile", opt: WithTokenProfile(contract.TokenProfile(""))},
		{name: "unknown expected token profile", opt: WithTokenProfile(contract.TokenProfile("bogus"))},
		{name: "empty profile set", opt: WithTokenProfiles()},
		{name: "legacy plus unknown expected profile", opt: WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfile("bogus"))},
		{name: "resource plus unknown expected profile", opt: WithTokenProfiles(contract.TokenProfileResourceDelegated, contract.TokenProfile("bogus"))},
	}
	for _, tc := range badPolicies {
		t.Run(tc.name, func(t *testing.T) {
			v := NewVerifier(ks,
				WithIssuer(testIssuer),
				WithAudiences(testAudience, testResourceURI),
				tc.opt,
			)
			for _, token := range []string{legacyToken, resourceToken} {
				_, err := v.Verify(ctx, token)
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrVerifierConfig)
			}
		})
	}

	// 令牌侧显式空字符串 token_profile：与"没有 claim"区分，属于未知 profile（fail-closed），
	// legacy 默认与 resource 入口都以 ErrUnknownTokenProfile 拒绝（不回退 legacy）。
	emptyProfileLegacyToken := legacyAccessToken(t, k, testAudience, func(c jwt.MapClaims) {
		c["token_profile"] = ""
	})
	_, err := NewVerifier(ks, WithIssuer(testIssuer), WithAudiences(testAudience)).Verify(ctx, emptyProfileLegacyToken)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)

	emptyProfileResourceToken := signResourceToken(t, k, func(c jwt.MapClaims) {
		c["token_profile"] = ""
	})
	_, err = newResourceProfileVerifier(t, k).Verify(ctx, emptyProfileResourceToken)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)

	// 令牌侧未知 profile：无论 legacy 默认还是 resource 入口都拒绝（ErrUnknownTokenProfile）。
	unknownProfileToken := legacyAccessToken(t, k, testAudience, func(c jwt.MapClaims) {
		c["token_profile"] = "future_profile"
	})
	_, err = NewVerifier(ks, WithIssuer(testIssuer), WithAudiences(testAudience)).Verify(ctx, unknownProfileToken)
	assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)
	_, err = NewVerifier(ks,
		WithIssuer(testIssuer),
		WithAudiences(testAudience, testResourceURI),
		WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceDelegated),
	).Verify(ctx, unknownProfileToken)
	assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)
}

// TestVerify_ExplicitBothProfiles 覆盖"两种都收"必须显式配置：
// 显式 WithTokenProfiles(legacy, resource_delegated) 时两种令牌都收，但仍各自执行
// 本 profile 的校验（resource token 的 typ/claims 不被放宽）。
func TestVerify_ExplicitBothProfiles(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)
	v := NewVerifier(ks,
		WithIssuer(testIssuer),
		WithAudiences(testAudience, testResourceURI),
		WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceDelegated),
	)
	ctx := context.Background()

	legacyID, err := v.Verify(ctx, legacyAccessToken(t, k, testAudience, nil))
	require.NoError(t, err)
	assert.Equal(t, contract.TokenProfileLegacy, legacyID.TokenProfile)

	resourceID, err := v.Verify(ctx, signResourceToken(t, k, nil))
	require.NoError(t, err)
	assert.Equal(t, contract.TokenProfileResourceDelegated, resourceID.TokenProfile)

	unknown := signResourceToken(t, k, func(c jwt.MapClaims) { c["token_profile"] = "future_profile" })
	_, err = v.Verify(ctx, unknown)
	assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)

	badTyp := signProfileToken(t, k, "JWT", resourceDelegatedClaims())
	_, err = v.Verify(ctx, badTyp)
	assert.ErrorIs(t, err, contract.ErrBadTokenType)
}

// TestVerify_LegacyDefaultIDTokenBoundaryKnownGap 记录设计"已知未覆盖"中的旧
// ID Token / 旧 access token 用途边界：旧令牌没有 token_profile 且都用 typ=JWT，
// 默认 legacy 策略无法证明无 profile 的 JWT 一定是 access token（需要旧资源侧
// 配置精确 audience，ID Token 只走 OIDC RP 入口）。本用例锁定现状，不宣称已解决。
func TestVerify_LegacyDefaultIDTokenBoundaryKnownGap(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)
	v := NewVerifier(ks, WithIssuer(testIssuer), WithAudiences(testAudience))

	// ID Token 形态：typ=JWT、无 token_profile、无 token_usage、aud=client_id、sub=person:<id>。
	idTokenShaped := signProfileToken(t, k, "JWT", jwt.MapClaims{
		"sub":   "person:person-1",
		"iss":   testIssuer,
		"aud":   testAudience,
		"exp":   time.Now().Add(time.Hour).Unix(),
		"iat":   time.Now().Unix(),
		"nonce": "nonce-1",
	})
	id, err := v.Verify(context.Background(), idTokenShaped)
	require.NoError(t, err, "已知缺口：默认 legacy 无法区分旧 ID Token 与旧 access token")
	assert.Equal(t, contract.TokenProfileLegacy, id.TokenProfile)

	// 显式 MCP 资源入口对同一 ID Token 形态必须拒绝（缺 resource_delegated）。
	rv, err := NewResourceVerifier(ks, testIssuer, testAudience)
	require.NoError(t, err)
	_, err = rv.Verify(context.Background(), idTokenShaped)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
}

// ---------- MCP 资源显式入口 ResourceVerifier ----------

func newTestResourceVerifier(t *testing.T, k testKey, opts ...ResourceVerifierOption) *ResourceVerifier {
	t.Helper()
	rv, err := NewResourceVerifier(newKeysFromKeyset(t, k), testIssuer, testResourceURI, opts...)
	require.NoError(t, err)
	return rv
}

func TestResourceVerifier_AcceptsOnlyResourceDelegated(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv := newTestResourceVerifier(t, k, WithResourceRequiredScopes("orders:read"))
	ctx := context.Background()

	id, err := rv.Verify(ctx, signResourceToken(t, k, nil))
	require.NoError(t, err)
	assert.Equal(t, "person-1", id.PersonID)
	assert.Equal(t, "tenant-1", id.TenantID)
	assert.Equal(t, "user-1", id.UserID)
	assert.Equal(t, "mcp-client", id.ClientID)
	assert.Equal(t, contract.TokenProfileResourceDelegated, id.TokenProfile)
	assert.True(t, id.HasScope("orders:read"))

	// 旧 person access token 同 issuer/aud/key：无 profile 即拒绝。
	_, err = rv.Verify(ctx, legacyAccessToken(t, k, testResourceURI, nil))
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	// 旧服务账号 token 同 issuer/aud/key：同样拒绝（aud 对了不等于用户委托）。
	serviceToken := legacyAccessToken(t, k, testResourceURI, func(c jwt.MapClaims) {
		c["sub"] = "sa:machine-user-1"
		c["token_usage"] = string(contract.TokenUsageMachine)
		c["client_id"] = "sa_machine-user-1"
		c["user_id"] = "machine-user-1"
		c["scope"] = "orders:read"
		delete(c, "person_id")
	})
	_, err = rv.Verify(ctx, serviceToken)
	assert.ErrorIs(t, err, contract.ErrTokenProfileMismatch)
}

func TestResourceVerifier_RejectsWrongAudienceTypAndClaims(t *testing.T) {
	k := newTestKey(t, "kid-1")
	rv := newTestResourceVerifier(t, k)
	ctx := context.Background()

	t.Run("other resource audience", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) { c["aud"] = "https://mcp.example.com/other" })
		_, err := rv.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrBadAudience)
	})
	t.Run("multiple audiences", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) {
			c["aud"] = []string{testResourceURI, "https://mcp.example.com/other"}
		})
		_, err := rv.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrBadAudience)
	})
	t.Run("wrong typ", func(t *testing.T) {
		token := signProfileToken(t, k, "JWT", resourceDelegatedClaims())
		_, err := rv.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrBadTokenType)
	})
	t.Run("missing tenant_id", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) { delete(c, "tenant_id") })
		_, err := rv.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrMissingClaim)
	})
	t.Run("missing member user_id", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) { delete(c, "user_id") })
		_, err := rv.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrMissingClaim)
	})
	t.Run("unknown profile", func(t *testing.T) {
		token := signResourceToken(t, k, func(c jwt.MapClaims) { c["token_profile"] = "future_profile" })
		_, err := rv.Verify(ctx, token)
		assert.ErrorIs(t, err, contract.ErrUnknownTokenProfile)
	})
}

func TestResourceVerifier_RequiredScopes(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ctx := context.Background()

	rv := newTestResourceVerifier(t, k, WithResourceRequiredScopes("orders:read", "orders:admin"))
	_, err := rv.Verify(ctx, signResourceToken(t, k, nil)) // 只带 orders:read orders:write
	require.Error(t, err)
	assert.ErrorIs(t, err, contract.ErrMissingScope)
	assert.NotErrorIs(t, err, contract.ErrTokenProfileMismatch)
	assert.Contains(t, err.Error(), "orders:admin")
	assert.NotContains(t, err.Error(), "orders:read")

	okToken := signResourceToken(t, k, func(c jwt.MapClaims) {
		c["scope"] = "orders:read orders:admin"
	})
	id, err := rv.Verify(ctx, okToken)
	require.NoError(t, err)
	assert.True(t, id.HasScope("orders:admin"))

	// 未配置必配 scope 时，验签只要求 scope 非空，业务授权由调用方用 HasScope 判定。
	plain := newTestResourceVerifier(t, k)
	id, err = plain.Verify(ctx, signResourceToken(t, k, nil))
	require.NoError(t, err)
	assert.False(t, id.HasScope("orders:admin"))
}

func TestResourceVerifier_ConfigValidation(t *testing.T) {
	k := newTestKey(t, "kid-1")
	ks := newKeysFromKeyset(t, k)

	_, err := NewResourceVerifier(nil, testIssuer, testResourceURI)
	assert.ErrorIs(t, err, ErrVerifierConfig)
	_, err = NewResourceVerifier(ks, "", testResourceURI)
	assert.ErrorIs(t, err, ErrVerifierConfig)
	_, err = NewResourceVerifier(ks, "   ", testResourceURI)
	assert.ErrorIs(t, err, ErrVerifierConfig)
	_, err = NewResourceVerifier(ks, testIssuer, "")
	assert.ErrorIs(t, err, ErrVerifierConfig)
	_, err = NewResourceVerifier(ks, testIssuer, " ")
	assert.ErrorIs(t, err, ErrVerifierConfig)

	var nilRV *ResourceVerifier
	_, err = nilRV.Verify(context.Background(), "whatever")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrVerifierConfig)

	// 合法构造 + 坏令牌仍需正常返回令牌错误（不是配置错误）。
	rv, err := NewResourceVerifier(ks, testIssuer, testResourceURI)
	require.NoError(t, err)
	_, err = rv.Verify(context.Background(), "not-a-jwt")
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrVerifierConfig))
	assert.ErrorIs(t, err, contract.ErrMalformedToken)
}

func TestResourceVerifier_ClockAndLeeway(t *testing.T) {
	k := newTestKey(t, "kid-1")
	now := time.Now()
	rv := newTestResourceVerifier(t, k,
		WithResourceLeeway(0),
		withResourceNow(func() time.Time { return now }),
	)

	// 令牌在 now 时已过期 1 分钟 → 拒绝。
	expired := signResourceToken(t, k, func(c jwt.MapClaims) {
		c["iat"] = now.Add(-time.Hour).Unix()
		c["exp"] = now.Add(-time.Minute).Unix()
	})
	_, err := rv.Verify(context.Background(), expired)
	assert.ErrorIs(t, err, contract.ErrExpired)

	// 同一令牌在 iat 时刻（有效期之内）可通过。
	valid := signResourceToken(t, k, func(c jwt.MapClaims) {
		c["iat"] = now.Unix()
		c["exp"] = now.Add(time.Minute).Unix()
	})
	_, err = rv.Verify(context.Background(), valid)
	require.NoError(t, err)
}
