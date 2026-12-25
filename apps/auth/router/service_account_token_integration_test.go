package router

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/sdk/rp"
)

// 服务账号 token 已切到 token_profile=resource_client_credentials：通用 Verifier 默认只
// legacy，测试需显式写完整 accepted 集合（legacy + resource_client_credentials）。
func (e *saTokenEnv) verifier() *rp.Verifier {
	return rp.NewVerifier(e.ctr.KeySource(), rp.WithIssuer(e.issuer),
		rp.WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceClientCredentials))
}

func (e *saTokenEnv) audienceVerifier(aud string) *rp.Verifier {
	return rp.NewVerifier(e.ctr.KeySource(), rp.WithIssuer(e.issuer), rp.WithAudiences(aud),
		rp.WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceClientCredentials))
}

// ---- A1 / A14: client_secret 成功签发 ----

func TestServiceAccountToken_ClientSecret_Success_A1_A14(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read", "directory.write")

	w := env.doToken(url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"sa_sa-user-1"},
		"client_secret": {"s3cret-value"},
		"resource":      {"rpapi"},
		"scope":         {"directory.read"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// A14 成功响应契约：Content-Type / no-store / 仅允许字段 / 无 refresh_token。
	assert.Equal(t, "application/json; charset=UTF-8", w.Header().Get("Content-Type"))
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, "no-cache", w.Header().Get("Pragma"))
	payload := jsonBody(t, w)
	_, hasRefresh := payload["refresh_token"]
	assert.False(t, hasRefresh, "服务账号 token 无 refresh_token")
	assert.Equal(t, "Bearer", payload["token_type"])
	assert.Equal(t, float64(900), payload["expires_in"])
	assert.Equal(t, "directory.read", payload["scope"])
	for _, k := range []string{"access_token", "token_type", "expires_in", "scope"} {
		_, ok := payload[k]
		assert.True(t, ok, "missing %s", k)
	}
	assert.Len(t, payload, 4)

	accessToken, _ := payload["access_token"].(string)
	require.NotEmpty(t, accessToken)

	// 经 sdk/rp.Verifier 验签：A1 的 claims 断言。
	ident, err := env.audienceVerifier("rpapi").Verify(context.Background(), accessToken)
	require.NoError(t, err)
	assert.True(t, ident.IsMachine)
	assert.Equal(t, "sa-user-1", ident.UserID)
	assert.Equal(t, "t1", ident.TenantID)
	assert.Equal(t, "sa_sa-user-1", ident.ClientID)
	assert.Equal(t, "", ident.PersonID)
	assert.Equal(t, "", ident.SessionID)
	assert.Equal(t, []string{"directory.read"}, ident.Scopes)
	assert.False(t, ident.HasGroup("operator"))

	raw := decodeJWTMap(t, accessToken)
	assert.Equal(t, "sa:sa-user-1", raw["sub"])
	assert.Equal(t, "sa_sa-user-1", raw["client_id"])
	assert.Equal(t, "t1", raw["tenant_id"])
	assert.Equal(t, "sa-user-1", raw["user_id"])
	// 新契约：token_profile=resource_client_credentials（不再写 token_usage），header typ=at+jwt。
	assert.Equal(t, "resource_client_credentials", raw["token_profile"])
	_, hasTokenUsage := raw["token_usage"]
	assert.False(t, hasTokenUsage, "新 profile token 不再写 token_usage")
	assert.Equal(t, "directory.read", raw["scope"])
	assert.Equal(t, env.issuer, raw["iss"])
	assert.Equal(t, float64(900), raw["exp"].(float64)-raw["iat"].(float64), "exp-iat=900")
	// JWT header typ=at+jwt（RFC 9068）。
	if hdr, _, err := jwt.NewParser().ParseUnverified(accessToken, jwt.MapClaims{}); err == nil {
		assert.Equal(t, "at+jwt", hdr.Header["typ"])
	} else {
		assert.Failf(t, "parse header", "err=%v", err)
	}
	_, hasAct := raw["act"]
	assert.False(t, hasAct, "act 已移除")
	_, hasSid := raw["sid"]
	assert.False(t, hasSid, "机器 token 无 sid")
	_, hasPersonID := raw["person_id"]
	assert.False(t, hasPersonID, "机器 token 无 person_id")
	_, hasGroups := raw["groups"]
	assert.False(t, hasGroups, "app-less 资源不带 groups")

	// last_used_at 成功认证后更新（节流）。
	var cred model.ServiceAccountCredentialEntity
	require.NoError(t, env.db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Where("id = ?", "cred-1").First(&cred).Error)
	require.NotNil(t, cred.LastUsedAt)
	assert.WithinDuration(t, time.Now(), *cred.LastUsedAt, time.Minute)
	firstUsedAt := *cred.LastUsedAt
	// 同凭据 1 分钟内再成功一次：节流，不再写回（last_used_at 不变）。
	w2 := env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"rpapi"}, "scope": {"directory.read"}})
	require.Equal(t, http.StatusOK, w2.Code)
	var cred2 model.ServiceAccountCredentialEntity
	require.NoError(t, env.db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Where("id = ?", "cred-1").First(&cred2).Error)
	require.NotNil(t, cred2.LastUsedAt)
	assert.True(t, cred2.LastUsedAt.Equal(firstUsedAt), "1 分钟内重复成功不应再次写 last_used_at")
}

// ---- A2: private_key_jwt 成功 + jti 重放 ----

func TestServiceAccountToken_PrivateKeyJWT_Success_A2(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-2", "t1")
	priv, pub := newRSAKeyPair(t)
	env.seedPublicKeyCredential("cred-pub-1", "t1", "sa-user-2", pub, model.ServiceAccountKeyAlgorithmRS256, time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-2", "res-rpapi", "directory.read")

	clientID := "sa_sa-user-2"
	assertion := makeRS256Assertion(t, priv, "cred-pub-1", clientID, nil)
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_id":             {clientID},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion},
		"resource":              {"rpapi"},
		"scope":                 {"directory.read"},
	}
	w := env.doToken(form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	payload := jsonBody(t, w)
	token := payload["access_token"].(string)

	ident, err := env.audienceVerifier("rpapi").Verify(context.Background(), token)
	require.NoError(t, err)
	assert.True(t, ident.IsMachine)
	assert.Equal(t, "sa-user-2", ident.UserID)
	assert.Equal(t, "sa:sa-user-2", decodeJWTMap(t, token)["sub"])

	// jti 重放：同一断言再来一次 → 401 invalid_client。
	w2 := env.doToken(form)
	assert.Equal(t, http.StatusUnauthorized, w2.Code)
	assertOAuthErrorBody(t, w2, http.StatusUnauthorized, "invalid_client", "client authentication failed")
}

func TestServiceAccountToken_PrivateKeyJWT_Rejects_A2(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-2", "t1")
	priv, pub := newRSAKeyPair(t)
	env.seedPublicKeyCredential("cred-pub-1", "t1", "sa-user-2", pub, model.ServiceAccountKeyAlgorithmRS256, time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-2", "res-rpapi", "directory.read")

	clientID := "sa_sa-user-2"
	otherPriv, _ := newRSAKeyPair(t)
	aud := saTokenTestIssuer + "/oauth/token"
	now := time.Now()

	cases := []struct {
		name   string
		mutate func(jwt.MapClaims, map[string]any)
		signer any // private key
	}{
		{"bad signature", nil, otherPriv},
		{"wrong aud", func(c jwt.MapClaims, h map[string]any) { c["aud"] = "https://wrong.example/oauth/token" }, priv},
		{"issuer mismatch", func(c jwt.MapClaims, h map[string]any) { c["iss"] = "someone-else" }, priv},
		{"subject mismatch", func(c jwt.MapClaims, h map[string]any) { c["sub"] = "someone-else" }, priv},
		{"expired", func(c jwt.MapClaims, h map[string]any) { c["exp"] = now.Add(-time.Hour).Unix() }, priv},
		{"exp too far", func(c jwt.MapClaims, h map[string]any) { c["exp"] = now.Add(10 * time.Minute).Unix() }, priv},
		{"iat in future", func(c jwt.MapClaims, h map[string]any) { c["iat"] = now.Add(2 * time.Minute).Unix() }, priv},
		{"missing jti", func(c jwt.MapClaims, h map[string]any) { delete(c, "jti") }, priv},
		{"unknown kid", func(c jwt.MapClaims, h map[string]any) { h["kid"] = "no-such-cred" }, priv},
		{"forbidden jwk header", func(c jwt.MapClaims, h map[string]any) { h["jwk"] = map[string]any{"kty": "RSA"} }, priv},
		{"forbidden jku header", func(c jwt.MapClaims, h map[string]any) { h["jku"] = "https://evil.example/jwks.json" }, priv},
		{"forbidden x5u header", func(c jwt.MapClaims, h map[string]any) { h["x5u"] = "https://evil.example/cert.pem" }, priv},
		{"wrong alg", nil, "es256-ish"},
	}
	_ = aud

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 每个子用例都用新的 jti，避免被前一个用例的 jti 占位影响。
			var assertion string
			if tc.signer == "es256-ish" {
				assertion = makeRS256Assertion(t, priv, "cred-pub-1", clientID, func(c jwt.MapClaims, h map[string]any) {
					h["alg"] = "ES256"
				})
			} else if k, ok := tc.signer.(*rsa.PrivateKey); ok {
				assertion = makeRS256Assertion(t, k, "cred-pub-1", clientID, tc.mutate)
			} else {
				assertion = makeRS256Assertion(t, priv, "cred-pub-1", clientID, tc.mutate)
			}
			w := env.doToken(url.Values{
				"grant_type":            {"client_credentials"},
				"client_id":             {clientID},
				"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
				"client_assertion":      {assertion},
				"resource":              {"rpapi"},
			})
			assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
			assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		})
	}
}

func TestServiceAccountToken_PrivateKeyJWT_SignatureFailureDoesNotConsumeJTI_A2(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-2", "t1")
	priv, pub := newRSAKeyPair(t)
	_ = pub
	env.seedPublicKeyCredential("cred-pub-1", "t1", "sa-user-2", &priv.PublicKey, model.ServiceAccountKeyAlgorithmRS256, time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-2", "res-rpapi", "directory.read")

	clientID := "sa_sa-user-2"
	wrongPriv, _ := newRSAKeyPair(t)
	jti := "same-jti-after-bad-signature"
	// 先发一条签名错误但 jti 相同的断言（签名不通过 → 不能占 jti）。
	bad := makeRS256Assertion(t, wrongPriv, "cred-pub-1", clientID, func(c jwt.MapClaims, h map[string]any) { c["jti"] = jti })
	w := env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_assertion": {bad}, "resource": {"rpapi"}})
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	// 再发正确签名同一 jti → 应成功（证明坏签名未占位）。
	good := makeRS256Assertion(t, priv, "cred-pub-1", clientID, func(c jwt.MapClaims, h map[string]any) { c["jti"] = jti })
	w = env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_assertion": {good}, "resource": {"rpapi"}})
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestServiceAccountToken_PrivateKeyJWT_JTIReplayConcurrent_A2(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-2", "t1")
	priv, pub := newRSAKeyPair(t)
	env.seedPublicKeyCredential("cred-pub-1", "t1", "sa-user-2", pub, model.ServiceAccountKeyAlgorithmRS256, time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-2", "res-rpapi", "directory.read")

	clientID := "sa_sa-user-2"
	assertion := makeRS256Assertion(t, priv, "cred-pub-1", clientID, nil)
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_assertion": {assertion}, "resource": {"rpapi"}}

	results := make([]int, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = env.doToken(form).Code
		}(i)
	}
	wg.Wait()
	success, denied := 0, 0
	for _, c := range results {
		if c == http.StatusOK {
			success++
		} else if c == http.StatusUnauthorized {
			denied++
		}
	}
	assert.Equal(t, 1, success, "并发同 jti 只允许一成功: %v", results)
	assert.Equal(t, 1, denied)
}

// ---- A3: resource 参数与资源判定 ----

func TestServiceAccountToken_ResourceErrors_A3(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedAPIResource("res-disabled", "disabled-api", "", model.APIResourceStatusDisable)
	env.seedAPIResource("res-app", "app-api", "app-noaccess", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")

	base := func() url.Values {
		return url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}}
	}

	cases := []struct {
		name string
		set  func(v url.Values)
		code int
		err  string
	}{
		{"missing resource", func(v url.Values) {}, 400, "invalid_request"},
		{"empty resource", func(v url.Values) { v.Set("resource", "") }, 400, "invalid_request"},
		{"duplicate resource", func(v url.Values) { v.Add("resource", "rpapi"); v.Add("resource", "rpapi") }, 400, "invalid_request"},
		{"empty and non-empty repeat", func(v url.Values) { v.Add("resource", ""); v.Add("resource", "rpapi") }, 400, "invalid_request"},
		{"unknown resource", func(v url.Values) { v.Set("resource", "no-such-audience") }, 400, "invalid_target"},
		{"disabled resource", func(v url.Values) { v.Set("resource", "disabled-api") }, 400, "invalid_target"},
		{"app-bound without user_application", func(v url.Values) { v.Set("resource", "app-api") }, 403, "access_denied"},
		{"whitespace-trimmed resource matches", func(v url.Values) { v.Set("resource", "  rpapi  ") }, 200, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base()
			tc.set(v)
			w := env.doToken(v)
			require.Equal(t, tc.code, w.Code, w.Body.String())
			if tc.code == 200 {
				return
			}
			assertOAuthErrorBody(t, w, tc.code, tc.err, oauthDescForTest(tc.err))
		})
	}
}

// ---- A4: scope 语义 ----

func TestServiceAccountToken_ScopeRules_A4(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-a", "api-a", "", model.APIResourceStatusEnable)
	env.seedAPIResource("res-b", "api-b", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-a", "scope.a", "scope.b")
	env.seedScope("t1", "sa-user-1", "res-b", "scope.c")

	// 非授权子集 → invalid_scope
	w := env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"api-a"}, "scope": {"scope.c"}})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assertOAuthErrorBody(t, w, http.StatusBadRequest, "invalid_scope", "invalid scope")

	// 请求子集 → token 的 scope 就是请求值（不含未请求的 scope.b）
	w = env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"api-a"}, "scope": {"scope.a"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	m := jsonBody(t, w)
	assert.Equal(t, "scope.a", m["scope"])
	token := m["access_token"].(string)
	ident, err := env.audienceVerifier("api-a").Verify(context.Background(), token)
	require.NoError(t, err)
	assert.Equal(t, []string{"scope.a"}, ident.Scopes)
	assert.True(t, ident.HasScope("scope.a"))
	assert.False(t, ident.HasScope("scope.b"))

	// 空 scope 合法但只有身份、没有 API 能力（scope claim 省略）
	w = env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"api-a"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	m = jsonBody(t, w)
	_, hasScope := m["scope"]
	assert.False(t, hasScope, "空 scope 不应回带 scope")
	ident, err = env.audienceVerifier("api-a").Verify(context.Background(), m["access_token"].(string))
	require.NoError(t, err)
	assert.Empty(t, ident.Scopes)

	// 同一 SA 两个 resource 的 scope 授权互不串扰：api-b 的 scope.c 不能在 api-a 用
	w = env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"api-a"}, "scope": {"scope.c"}})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "invalid_scope", jsonBody(t, w)["error"])
	// api-b 只授了 scope.c → scope.a 不可用
	w = env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"api-b"}, "scope": {"scope.a"}})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ---- A5: groups per app ----

func TestServiceAccountToken_GroupsPerApp_A5(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAppAccess("app-a", "t1", "sa-user-1")
	env.seedAppAccess("app-b", "t1", "sa-user-1")
	env.seedRole("role-a-ops", "t1", "app-a", "operator", "sa-user-1")
	env.seedRole("role-a-view", "t1", "app-a", "viewer", "sa-user-1")
	env.seedRole("role-b-only", "t1", "app-b", "b_role", "sa-user-1")
	// custom role（code 空）不能出现在 groups。
	env.seedRole("role-a-custom", "t1", "app-a", "", "sa-user-1")
	env.seedAPIResource("res-a", "api-a", "app-a", model.APIResourceStatusEnable)
	env.seedAPIResource("res-b", "api-b", "app-b", model.APIResourceStatusEnable)
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-a", "app.write")
	env.seedScope("t1", "sa-user-1", "res-b", "app.write")
	env.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")

	// app-a token groups 只含 app-a 的角色 code（去重、排序），不含 app-b / custom。
	w := env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"api-a"}, "scope": {"app.write"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	token := jsonBody(t, w)["access_token"].(string)
	ident, err := env.audienceVerifier("api-a").Verify(context.Background(), token)
	require.NoError(t, err)
	assert.Equal(t, []string{"operator", "viewer"}, ident.Groups)
	assert.True(t, ident.HasGroup("operator"))
	assert.False(t, ident.HasGroup("b_role"))
	assert.False(t, ident.HasGroup(""))

	// app-b token groups 只含 app-b 角色。
	w = env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"api-b"}, "scope": {"app.write"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	ident2, err := env.audienceVerifier("api-b").Verify(context.Background(), jsonBody(t, w)["access_token"].(string))
	require.NoError(t, err)
	assert.Equal(t, []string{"b_role"}, ident2.Groups)

	// app-less 资源（rpapi）无 groups，即便该 SA 在别的 app 有角色。
	w = env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"rpapi"}, "scope": {"directory.read"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeJWTMap(t, jsonBody(t, w)["access_token"].(string))
	_, hasGroups := raw["groups"]
	assert.False(t, hasGroups, "app-less 资源不带 groups")
}

// ---- A6: 状态变更后的签发拒绝 / 已签发 token 仍按 exp 有效 ----

func TestServiceAccountToken_StateChanges_A6(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")

	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"s3cret-value"}, "resource": {"rpapi"}, "scope": {"directory.read"}}
	w := env.doToken(form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	beforeToken := jsonBody(t, w)["access_token"].(string)

	// 挂起服务账号：新请求 401 invalid_client；停用前已签发 token 仍可验签。
	require.NoError(t, env.db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Model(&model.UserEntity{}).Where("id = ?", "sa-user-1").Update("status", model.UserStatusSuspended).Error)
	w = env.doToken(form)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
	_, err := env.audienceVerifier("rpapi").Verify(context.Background(), beforeToken)
	assert.NoError(t, err, "停用前已签发 token 仍可验到 exp")

	// 恢复 active；撤销凭据 → 新请求 401 invalid_client。
	require.NoError(t, env.db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Model(&model.UserEntity{}).Where("id = ?", "sa-user-1").Update("status", model.UserStatusActive).Error)
	now := time.Now()
	require.NoError(t, env.db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Model(&model.ServiceAccountCredentialEntity{}).Where("id = ?", "cred-1").Update("revoked_at", &now).Error)
	w = env.doToken(form)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")

	// 未撤销但已过期 → 401 invalid_client。
	env2 := newSATokenEnv(t)
	env2.seedTenant("t1", "")
	env2.seedServiceAccount("sa-user-1", "t1")
	env2.seedClientSecretCredential("cred-exp", "t1", "sa-user-1", "s3cret-value", time.Now().Add(-time.Hour))
	env2.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env2.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")
	w = env2.doToken(form)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")

	// 挂起租户 → 401 invalid_client。
	env3 := newSATokenEnv(t)
	env3.seedTenant("t1", "")
	env3.seedServiceAccount("sa-user-1", "t1")
	env3.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env3.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env3.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")
	require.NoError(t, env3.db.WithContext(dbclient.CrossTenantContext(context.Background())).Model(&model.TenantEntity{}).Where("id = ?", "t1").Update("status", model.TenantStatusSuspended).Error)
	w = env3.doToken(form)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// 已签发 token 过期后验签失败（用一个相同签名密钥、exp 已过期的 token 证明）。
	expired := resignWithExpired(t, env, beforeToken)
	_, err = env.audienceVerifier("rpapi").Verify(context.Background(), expired)
	assert.ErrorIs(t, err, contract.ErrExpired)
}

// ---- A14: 错误响应只含 error / error_description，无 pkg/code 信封；401 可带 WWW-Authenticate ----

func TestServiceAccountToken_ErrorResponseContract_A14(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")

	w := env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"}, "client_secret": {"wrong-secret"}, "resource": {"rpapi"}})
	assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
	assert.Equal(t, `Basic realm="token"`, w.Header().Get("WWW-Authenticate"))
	// 不泄漏内部原因
	assert.NotContains(t, w.Body.String(), "bad_secret")
	assert.NotContains(t, w.Body.String(), "credential")
}

// assertOAuthErrorBody 断言 OAuth 令牌端点错误响应契约（A14）：
// body 只有 error/error_description、无 pkg/code 信封、no-store 头。
func assertOAuthErrorBody(t *testing.T, w *httptest.ResponseRecorder, status int, code, desc string) {
	t.Helper()
	assert.Equal(t, status, w.Code, w.Body.String())
	assert.Equal(t, "application/json; charset=UTF-8", w.Header().Get("Content-Type"))
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, "no-cache", w.Header().Get("Pragma"))
	var m map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m), "body=%s", w.Body.String())
	assert.Len(t, m, 2, "错误 body 只能有 error/error_description: %s", w.Body.String())
	assert.Equal(t, code, m["error"])
	assert.Equal(t, desc, m["error_description"])
	_, hasCode := m["code"]
	assert.False(t, hasCode, "不得套 pkg/code 业务信封")
}

// ---- helpers used above ----

func oauthDescForTest(code string) string {
	switch code {
	case "invalid_request":
		return "invalid token request"
	case "invalid_target":
		return "invalid target"
	case "invalid_scope":
		return "invalid scope"
	case "access_denied":
		return "access denied"
	case "invalid_client":
		return "client authentication failed"
	}
	return ""
}

func newRSAKeyPair(t *testing.T) (*rsa.PrivateKey, *rsa.PublicKey) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return priv, &priv.PublicKey
}

func resignWithExpired(t *testing.T, env *saTokenEnv, token string) string {
	t.Helper()
	raw := decodeJWTMap(t, token)
	raw["exp"] = time.Now().Add(-time.Minute).Unix()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims(raw))
	if hdrRaw, _, err := jwt.NewParser().ParseUnverified(token, jwt.MapClaims{}); err == nil {
		if kid, ok := hdrRaw.Header["kid"].(string); ok {
			tok.Header["kid"] = kid
		}
		// 保留原 header typ（新 profile 的 access token 是 at+jwt；否则会在 profile 校验
		// 阶段先报 ErrBadTokenType，测不到 exp 过期）。
		if typ, ok := hdrRaw.Header["typ"].(string); ok && typ != "" {
			tok.Header["typ"] = typ
		}
	}
	signer, _, err := env.ctr.Provider().SigningKey(context.Background())
	require.NoError(t, err)
	signed, err := tok.SignedString(signer)
	require.NoError(t, err)
	return signed
}
