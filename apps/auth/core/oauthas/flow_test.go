package oauthas_test

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/sdk/rp"
)

// TestV3_V4_ResourceProfileEndToEnd 覆盖真实 Authelia provider + SQLite + miniredis +
// 真实 sdk/rp 验签的完整资源 profile 主链路（V3 资源受众 / V4 双向 profile 隔离）。
func TestV3_V4_ResourceProfileEndToEnd(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)
	verifier, _ := newPKCE()
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier)

	token, out := e.consentURLFor(q, cookie)
	require.Equal(t, e.ts.URL+"/oauth/resource/consent", out.location.Scheme+"://"+out.location.Host+out.location.Path)
	require.Empty(t, out.location.Query().Get("code"))

	// GET 只读上下文，且可重复读取（不消费 consentToken）。
	status, ctxBody, _ := e.getConsent(token, cookie)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, token, ctxBody["consentToken"])
	require.Equal(t, testClientID, ctxBody["clientID"])
	require.Equal(t, "registered", ctxBody["clientKind"])
	require.Equal(t, "MCP Test Client", ctxBody["clientName"])
	require.Equal(t, e.tenantA.ID, ctxBody["tenantID"])
	require.Equal(t, "Tenant A", ctxBody["tenantName"])
	require.Equal(t, e.person.ID, ctxBody["personID"])
	require.Equal(t, "Alice", ctxBody["personName"])
	require.Equal(t, e.resourceA.ID, ctxBody["resourceID"])
	require.Equal(t, "Orders MCP", ctxBody["resourceName"])
	require.Equal(t, testResourceA, ctxBody["resourceURI"])
	require.Equal(t, "first", ctxBody["mode"])
	scopesJSON, _ := json.Marshal(ctxBody["scopes"])
	var scopeItems []struct {
		Code           string `json:"code"`
		Requested      bool   `json:"requested"`
		AlreadyGranted bool   `json:"alreadyGranted"`
	}
	require.NoError(t, json.Unmarshal(scopesJSON, &scopeItems))
	byCode := map[string]struct {
		Requested      bool
		AlreadyGranted bool
	}{}
	for _, it := range scopeItems {
		byCode[it.Code] = struct {
			Requested      bool
			AlreadyGranted bool
		}{it.Requested, it.AlreadyGranted}
	}
	require.True(t, byCode[testScopeRead].Requested)
	require.False(t, byCode[testScopeWrite].Requested)
	require.False(t, byCode[testScopeRead].AlreadyGranted)

	status, _, _ = e.getConsent(token, cookie)
	require.Equal(t, http.StatusOK, status, "GET must not consume consent token")

	// 同意：写 grant（version=1、scopes 并集、active），签发 code + state + iss。
	status, body, _ := e.postConsent(token, "approve", cookie, nil)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	continueURL, _ := body["continueURL"].(string)
	loc, err := url.Parse(continueURL)
	require.NoError(t, err)
	code := loc.Query().Get("code")
	require.NotEmpty(t, code)
	require.Equal(t, testState, loc.Query().Get("state"))
	require.Equal(t, e.issuer, loc.Query().Get("iss"), "RFC 9207 iss required on resource profile success response")
	require.Equal(t, testRedirectURI, loc.Scheme+"://"+loc.Host+loc.Path)

	grant := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.NotNil(t, grant)
	require.Equal(t, model.OAuthGrantStatusActive, grant.Status)
	require.Equal(t, 1, grant.Version)
	require.Equal(t, e.memberA.ID, grant.TenantMemberID)
	require.ElementsMatch(t, []string{testScopeRead, "offline_access"}, grant.Scopes.Strings())
	require.NotContains(t, grant.Scopes.Strings(), testScopeWrite)

	// consentToken 一次性：重放 approve / deny 都 403。
	status, _, _ = e.postConsent(token, "approve", cookie, nil)
	require.Equal(t, http.StatusForbidden, status)
	status, _, _ = e.postConsent(token, "deny", cookie, nil)
	require.Equal(t, http.StatusForbidden, status)

	// 换码。
	status, tok := e.exchange(testClientID, code, verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "exchange body: %v", tok)
	access := tok["access_token"].(string)
	refresh := tok["refresh_token"].(string)
	require.NotEmpty(t, access)
	require.NotEmpty(t, refresh)
	require.Equal(t, "bearer", tok["token_type"])
	expiresIn, _ := tok["expires_in"].(float64)
	require.Greater(t, expiresIn, float64(0))
	require.LessOrEqual(t, expiresIn, float64(900), "access token TTL must be <= 900s")

	// JWT profile claims（V3 / RFC 9068 / token_profile）。
	header, claims := claimsOf(t, access)
	require.Equal(t, "at+jwt", header["typ"])
	require.Equal(t, "RS256", header["alg"])
	require.Equal(t, testKID, header["kid"])
	require.Equal(t, e.issuer, claims["iss"])
	aud, _ := claims["aud"].([]any)
	require.Len(t, aud, 1, "aud must be exactly one resource")
	require.Equal(t, testResourceA, aud[0])
	require.Equal(t, string(contract.TokenProfileResourceDelegated), claims["token_profile"])
	require.Equal(t, contract.BuildPersonSubject(e.person.ID), claims["sub"])
	require.Equal(t, e.tenantA.ID, claims["tenant_id"])
	require.Equal(t, e.memberA.ID, claims["user_id"])
	require.Equal(t, e.person.ID, claims["person_id"])
	require.Equal(t, testClientID, claims["client_id"])
	scope, _ := claims["scope"].(string)
	require.ElementsMatch(t, []string{testScopeRead, "offline_access"}, splitFields(scope))
	iat := int64(claims["iat"].(float64))
	exp := int64(claims["exp"].(float64))
	require.Greater(t, exp, iat)
	require.LessOrEqual(t, exp-iat, int64(900), "access token lifetime must be <= 900s")
	require.False(t, claims["token_usage"] != nil && claims["token_usage"] == "machine")

	// 真实 sdk/rp 资源验签（显式 resource_delegated）。
	ctx := context.Background()
	ks := rp.NewKeysFromSet(map[string]*rsa.PublicKey{testKID: &testSigningKey(t).PublicKey})
	rv, err := rp.NewResourceVerifier(ks, e.issuer, testResourceA)
	require.NoError(t, err)
	who, err := rv.Verify(ctx, access)
	require.NoError(t, err)
	require.Equal(t, e.tenantA.ID, who.TenantID)
	require.Equal(t, e.memberA.ID, who.UserID)
	require.Equal(t, e.person.ID, who.PersonID)
	require.Equal(t, testClientID, who.ClientID)
	require.Equal(t, contract.TokenProfileResourceDelegated, who.TokenProfile)
	require.True(t, who.HasScope(testScopeRead))
	require.False(t, who.HasScope(testScopeWrite))

	// A 的令牌不能通过 B 的资源验签（同 issuer / 同密钥）。
	rvB, err := rp.NewResourceVerifier(ks, e.issuer, testResourceB)
	require.NoError(t, err)
	_, err = rvB.Verify(ctx, access)
	require.Error(t, err)

	// 旧 sdk/rp 默认 legacy 策略必须拒绝新 profile 令牌（即使同 issuer / 同 aud / 同密钥）。
	legacyVerifier := rp.NewVerifier(ks, rp.WithIssuer(e.issuer), rp.WithAudiences(testResourceA))
	_, err = legacyVerifier.Verify(ctx, access)
	require.Error(t, err, "default legacy verifier must reject resource_delegated tokens")
	require.ErrorIs(t, err, contract.ErrTokenProfileMismatch)

	// 旧服务账号样式令牌（同 issuer / 同 aud / 同签名密钥，但无 token_profile）：
	// - 资源验签拒绝；
	// - 默认 legacy 验签接受。
	legacyToken := signLegacyAccessToken(t, e, testResourceA, e.person.ID, e.tenantA.ID, e.memberA.ID, testScopeRead)
	_, err = rv.Verify(ctx, legacyToken)
	require.Error(t, err, "resource verifier must reject legacy token without token_profile")
	legacyWho, err := legacyVerifier.Verify(ctx, legacyToken)
	require.NoError(t, err)
	require.Equal(t, testScopeRead, legacyWho.Scopes[0])

	// Profile 定位（验证前路由）：三张协议状态表按凭证命中。
	prof, ok := e.adapter.LookupCredentialProfile(ctx, code)
	require.True(t, ok)
	require.Equal(t, contract.TokenProfileResourceDelegated, prof)
	prof, ok = e.adapter.LookupCredentialProfile(ctx, refresh)
	require.True(t, ok)
	require.Equal(t, contract.TokenProfileResourceDelegated, prof)
	prof, ok = e.adapter.LookupCredentialProfile(ctx, access)
	require.True(t, ok)
	require.Equal(t, contract.TokenProfileResourceDelegated, prof)
	// 旧 / 未知凭证不属于资源 profile（不 fallback）。
	prof, ok = e.adapter.LookupCredentialProfile(ctx, legacyToken)
	require.False(t, ok)
	require.Equal(t, contract.TokenProfileLegacy, prof)
	prof, ok = e.adapter.LookupCredentialProfile(ctx, "unknown-legacy-code")
	require.False(t, ok)

	// 刷新轮换：新 refresh != 旧 refresh；新 access 仍 aud=同一资源。
	status, tok2 := e.refresh(testClientID, refresh, testResourceA)
	require.Equal(t, http.StatusOK, status, "refresh body: %v", tok2)
	access2 := tok2["access_token"].(string)
	refresh2 := tok2["refresh_token"].(string)
	require.NotEqual(t, access, access2)
	require.NotEqual(t, refresh, refresh2)
	_, claims2 := claimsOf(t, access2)
	aud2, _ := claims2["aud"].([]any)
	require.Len(t, aud2, 1)
	require.Equal(t, testResourceA, aud2[0])
	who2, err := rv.Verify(ctx, access2)
	require.NoError(t, err)
	require.Equal(t, e.tenantA.ID, who2.TenantID)

	// 旧 refresh 重用 → invalid_grant，并撤销整个刷新族：最新 refresh 也失效。
	status, body = e.refresh(testClientID, refresh, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])
	status, body = e.refresh(testClientID, refresh2, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])
}

// TestV3_ResourceAudienceIsolation 覆盖 A→B / 缺 / 多 / 重复 / 空 resource 拒绝。
func TestV3_ResourceAudienceIsolation(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	// 缺 resource → 302 回已登记 redirect，带 invalid_target / state / iss。
	q := e.authorizeQuery(testClientID, testRedirectURI, "", testScopeRead, testState, "")
	delete(q, "resource")
	out := e.authorize(q, cookie)
	requireRedirect(t, out)
	require.Equal(t, "invalid_target", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))
	require.Empty(t, out.location.Query().Get("code"))

	// 空 resource。
	q = e.authorizeQuery(testClientID, testRedirectURI, "", testScopeRead+" offline_access", testState, "")
	out = e.authorize(q, cookie)
	require.Equal(t, "invalid_target", out.location.Query().Get("error"))

	// 多 resource。
	q = e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead, testState, "")
	q.Add("resource", testResourceB)
	out = e.authorize(q, cookie)
	require.Equal(t, "invalid_target", out.location.Query().Get("error"))

	// 重复同一 resource（库会去重，必须在原始参数层拒绝）。
	q = e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead, testState, "")
	q.Add("resource", testResourceA)
	out = e.authorize(q, cookie)
	require.Equal(t, "invalid_target", out.location.Query().Get("error"))

	// 未登记资源（不在目录）→ invalid_target（非前缀 / 大小写敏感）。
	q = e.authorizeQuery(testClientID, testRedirectURI, testResourceA+"/", testScopeRead, testState, "")
	out = e.authorize(q, cookie)
	require.Equal(t, "invalid_target", out.location.Query().Get("error"))

	// A 授权码换 B：invalid_target，且不消耗原 code（仍可用 A 换码）。
	verifier, _ := newPKCE()
	q = e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier)
	flow := e.approveWithQuery(q, verifier, cookie)

	status, body := e.exchange(testClientID, flow.code, verifier, testRedirectURI, testResourceB)
	require.Equal(t, http.StatusBadRequest, status, "body: %v", body)
	require.Equal(t, "invalid_target", body["error"])
	// 资源 B 的 scope 也不允许换 A 的 code。
	status, body = e.exchange(testClientID, flow.code, verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "original code must remain redeemable for resource A: %v", body)
	rt := body["refresh_token"].(string)

	// 刷新换到 B → 拒绝。
	status, body = e.refresh(testClientID, rt, testResourceB)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_target", body["error"])
	// 刷新缺 / 多 resource → invalid_target。
	status, body = e.refresh(testClientID, rt, "")
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_target", body["error"])
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {testClientID}, "refresh_token": {rt}, "resource": {testResourceA, testResourceB}}
	status, body = e.postForm("/oidc/oauth/token", form, nil)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_target", body["error"])
	// 原资源仍可刷新（错误请求不落库/不轮换）。
	status, body = e.refresh(testClientID, rt, testResourceA)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
}

// TestV4_PKCEAndOpenIDBoundary 覆盖 S256 强制、错误 verifier、openid+resource 拒绝。
func TestV4_PKCEAndOpenIDBoundary(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	// 缺 code_challenge → invalid_request redirect（带 state/iss，不发 code）。
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead, testState, "")
	delete(q, "code_challenge")
	q.Del("code_challenge_method")
	out := e.authorize(q, cookie)
	requireRedirect(t, out)
	require.Equal(t, "invalid_request", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))

	// plain PKCE 拒绝。
	q = e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead, testState, "")
	q.Set("code_challenge_method", "plain")
	out = e.authorize(q, cookie)
	require.Equal(t, "invalid_request", out.location.Query().Get("error"))

	// openid + resource → invalid_request（必须在跳登录/同意前拒绝）。
	q = e.authorizeQuery(testClientID, testRedirectURI, testResourceA, "openid "+testScopeRead, testState, "")
	out = e.authorize(q, cookie)
	requireRedirect(t, out)
	require.Equal(t, "invalid_request", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))
	require.Empty(t, out.location.Query().Get("code"))

	// 错误 verifier → invalid_grant。
	verifier, _ := newPKCE()
	q = e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier)
	flow := e.approveWithQuery(q, verifier, cookie)
	status, body := e.exchange(testClientID, flow.code, "wrong-verifier-"+verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])

	// 未登记 redirect_uri → 直接 400 JSON（不向攻击者地址 302）。
	q = e.authorizeQuery(testClientID, "https://evil.example.org/callback", testResourceA, testScopeRead, testState, "")
	out = e.authorize(q, cookie)
	require.Equal(t, http.StatusBadRequest, out.status)
	require.Nil(t, out.location)
}

// TestV4_CrossProfileCredentialRejected 覆盖两个 profile 的凭证不能跨适配器兑换：
// 旧 / 未知凭证走资源适配器一律 invalid_grant，且不 fallback；已消费的 code 仍定位到 resource profile。
func TestV4_CrossProfileCredentialRejected(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)
	verifier, _ := newPKCE()
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier)
	flow := e.approveWithQuery(q, verifier, cookie)

	// 旧 OIDC 风格 / 未知 code 在资源适配器 → invalid_grant（无 fallback）。
	status, body := e.exchange(testClientID, "legacy.code.signed-by-old-engine", verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])

	// 正常换码；已消费的 code 再换 → invalid_grant，并且仍被定位为 resource profile（不会回落旧适配器）。
	status, body = e.exchange(testClientID, flow.code, verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status)
	prof, ok := e.adapter.LookupCredentialProfile(context.Background(), flow.code)
	require.True(t, ok)
	require.Equal(t, contract.TokenProfileResourceDelegated, prof)
	status, body = e.exchange(testClientID, flow.code, verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])
}

// TestV8_GrantRevocationAndVersion 覆盖撤销 / version 变化后 refresh invalid_grant、
// 重新同意复用同一行 version+1、撤销后旧刷新族失效。
func TestV8_GrantRevocationAndVersion(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	flow1 := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	status, tok1 := e.exchange(testClientID, flow1.code, flow1.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status)
	rt1 := tok1["refresh_token"].(string)
	grant := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.Equal(t, 1, grant.Version)

	// 1) 仅 version 变化（如 scope 变更 / 重新同意）→ 旧 refresh 的快照不一致 → invalid_grant。
	e.updateGrantFields(grant.ID, map[string]any{"version": grant.Version + 1})
	status, body := e.refresh(testClientID, rt1, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])

	// 2) 重新同意：同一唯一键复用同一行 → status=active、scopes 并集、version+1。
	flow2 := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	grant2 := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.Equal(t, grant.ID, grant2.ID, "re-consent must update the same unique row")
	require.Equal(t, 3, grant2.Version, "consent bumps version on same row")
	require.Equal(t, model.OAuthGrantStatusActive, grant2.Status)
	status, tok2 := e.exchange(testClientID, flow2.code, flow2.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "body: %v", tok2)
	rt2 := tok2["refresh_token"].(string)
	at2 := tok2["access_token"].(string)

	// 3) 撤销 grant（status=revoked、version+1）并同事务清理协议态：refresh 立即 invalid_grant。
	status, intro := e.introspect(e.confidentialClient.Code, e.confidentialSecret, at2)
	require.Equal(t, http.StatusOK, status, "introspect body: %v", intro)
	require.Equal(t, true, intro["active"])

	err := e.rawDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.OAuthGrantEntity{}).Where("id = ?", grant.ID).
			Updates(map[string]any{
				"status":     model.OAuthGrantStatusRevoked,
				"version":    grant2.Version + 1,
				"revoked_by": model.OAuthGrantRevokedByUser,
			}).Error; err != nil {
			return err
		}
		return e.adapter.RevokeGrantTokensWithDB(context.Background(), tx, grant.ID)
	})
	require.NoError(t, err)

	status, body = e.refresh(testClientID, rt2, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])
	// 在线撤销：access token 存根被删 → 内省 inactive。
	status, intro = e.introspect(e.confidentialClient.Code, e.confidentialSecret, at2)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, false, intro["active"])

	// 4) 撤销后的重新同意：同一行 status 回 active、version+1、旧值清空。
	flow3 := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	grant3 := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.Equal(t, grant.ID, grant3.ID)
	require.Equal(t, model.OAuthGrantStatusActive, grant3.Status)
	require.Equal(t, grant2.Version+2, grant3.Version)
	require.Nil(t, grant3.RevokedAt)
	require.Equal(t, model.OAuthGrantRevokedBy(""), grant3.RevokedBy)
	status, tok3 := e.exchange(testClientID, flow3.code, flow3.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "re-consented grant must issue tokens: %v", tok3)
	// 旧 refresh 仍然无效。
	status, body = e.refresh(testClientID, rt2, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])
}

// TestV8_MultiTenantGrantIsolation 覆盖同一自然人、同一资源、两个租户各有 grant，
// 撤销 A 不影响 B，且 A 的同意码不能换到 B 的租户作用域。
func TestV8_MultiTenantGrantIsolation(t *testing.T) {
	e := newTestEnv(t, nil)
	cookieA := e.newSession(e.tenantA.ID)
	cookieB := e.newSession(e.tenantB.ID)

	// 租户 A 授权：资源 A 为 A 自有（无需订阅）。
	flowA := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookieA)
	status, tokA := e.exchange(testClientID, flowA.code, flowA.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "A exchange: %v", tokA)
	rtA := tokA["refresh_token"].(string)
	grantA := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.NotNil(t, grantA)
	require.Equal(t, e.tenantA.ID, grantA.TenantID)
	require.Equal(t, e.memberA.ID, grantA.TenantMemberID)

	// 租户 B 授权：B 订阅了资源 A；grant 唯一键含 tenant，因此是另一行。
	flowB := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookieB)
	status, tokB := e.exchange(testClientID, flowB.code, flowB.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "B exchange: %v", tokB)
	rtB := tokB["refresh_token"].(string)
	grantB := e.currentGrantFor(e.tenantB.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.NotNil(t, grantB)
	require.NotEqual(t, grantA.ID, grantB.ID)
	require.Equal(t, e.tenantB.ID, grantB.TenantID)
	require.Equal(t, e.memberB.ID, grantB.TenantMemberID)

	// 两个租户的令牌 claim 各自绑定本租户成员。
	_, claimsA := claimsOf(t, tokA["access_token"].(string))
	_, claimsB := claimsOf(t, tokB["access_token"].(string))
	require.Equal(t, e.tenantA.ID, claimsA["tenant_id"])
	require.Equal(t, e.memberA.ID, claimsA["user_id"])
	require.Equal(t, e.tenantB.ID, claimsB["tenant_id"])
	require.Equal(t, e.memberB.ID, claimsB["user_id"])

	// 撤销 A（含协议态清理）：A 的 refresh 失败，B 的 refresh 仍成功。
	require.NoError(t, e.rawDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.OAuthGrantEntity{}).Where("id = ?", grantA.ID).Updates(map[string]any{
			"status": model.OAuthGrantStatusRevoked, "version": grantA.Version + 1, "revoked_by": model.OAuthGrantRevokedByUser,
		}).Error; err != nil {
			return err
		}
		return e.adapter.RevokeGrantTokensWithDB(context.Background(), tx, grantA.ID)
	}))
	status, body := e.refresh(testClientID, rtA, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])
	status, tokB2 := e.refresh(testClientID, rtB, testResourceA)
	require.Equal(t, http.StatusOK, status, "revoking A must not affect B: %v", tokB2)

	// 用 A 会话发起的授权码，其 grant tenant_id 必须是 A（不能是客户端可指定的 B）。
	flowA2 := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookieA)
	status, tokA2 := e.exchange(testClientID, flowA2.code, flowA2.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status)
	_, claimsA2 := claimsOf(t, tokA2["access_token"].(string))
	require.Equal(t, e.tenantA.ID, claimsA2["tenant_id"], "usage tenant must come from server-side session, not client input")
}

// TestV8_LiveAdmissionOnRefresh 覆盖成员/订阅/应用准入/scope/资源停用后 refresh 失败 invalid_grant。
func TestV8_LiveAdmissionOnRefresh(t *testing.T) {
	cases := []struct {
		name   string
		tenant string
		breach func(e *env)
	}{
		{
			name:   "member_suspended",
			tenant: "A",
			breach: func(e *env) {
				require.NoError(e.t, e.rawDB().Model(&model.UserEntity{}).Where("id = ?", e.memberA.ID).
					Update("status", model.UserStatusSuspended).Error)
			},
		},
		{
			name:   "subscription_disabled",
			tenant: "B",
			breach: func(e *env) {
				require.NoError(e.t, e.rawDB().Model(&model.TenantAPIResourceEntity{}).
					Where("tenant_id = ? AND resource_id = ?", e.tenantB.ID, e.resourceA.ID).
					Update("status", model.TenantAPIResourceStatusDisable).Error)
			},
		},
		{
			name:   "app_access_disabled",
			tenant: "A",
			breach: func(e *env) {
				require.NoError(e.t, e.rawDB().Model(&model.UserApplicationEntity{}).
					Where("tenant_id = ? AND user_id = ? AND app_id = ?", e.tenantA.ID, e.memberA.ID, e.app.ID).
					Update("status", model.UserApplicationStatusDisable).Error)
			},
		},
		{
			name:   "scope_disabled",
			tenant: "A",
			breach: func(e *env) {
				require.NoError(e.t, e.rawDB().Model(&model.APIResourceScopeEntity{}).
					Where("id = ?", e.scopeRead.ID).Update("status", model.APIResourceScopeStatusDisable).Error)
			},
		},
		{
			name:   "resource_disabled",
			tenant: "A",
			breach: func(e *env) {
				require.NoError(e.t, e.rawDB().Model(&model.APIResourceEntity{}).
					Where("id = ?", e.resourceA.ID).Update("status", model.APIResourceStatusDisable).Error)
			},
		},
		{
			name:   "tenant_suspended",
			tenant: "A",
			breach: func(e *env) {
				require.NoError(e.t, e.rawDB().Model(&model.TenantEntity{}).
					Where("id = ?", e.tenantA.ID).Update("status", model.TenantStatusSuspended).Error)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t, nil)
			cookie := e.newSession(e.tenantA.ID)
			if tc.tenant == "B" {
				cookie = e.newSession(e.tenantB.ID)
			}
			flow := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
			status, tok := e.exchange(testClientID, flow.code, flow.verifier, testRedirectURI, testResourceA)
			require.Equal(t, http.StatusOK, status, "exchange body: %v", tok)
			rt := tok["refresh_token"].(string)

			tc.breach(e)

			status, body := e.refresh(testClientID, rt, testResourceA)
			require.Equal(t, http.StatusBadRequest, status, "body: %v", body)
			require.Equal(t, "invalid_grant", body["error"])
		})
	}
}

// TestV8_ConsentPreAdmission 覆盖同意前实时准入：未订阅 / 成员无效 → authorize 拒绝（不发 code）。
func TestV8_ConsentPreAdmission(t *testing.T) {
	e := newTestEnv(t, nil)

	// 租户 B 未订阅资源 B → access_denied（不跳同意页）。
	require.NoError(t, e.rawDB().Where("tenant_id = ? AND resource_id = ?", e.tenantB.ID, e.resourceB.ID).
		Delete(&model.TenantAPIResourceEntity{}).Error)
	cookieB := e.newSession(e.tenantB.ID)
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceB, testScopeReport+" offline_access", testState, "")
	out := e.authorize(q, cookieB)
	requireRedirect(t, out)
	require.Equal(t, "access_denied", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))

	// 未 opt-in 的旧客户端带 resource → unauthorized_client，不回退旧适配器。
	cookieA := e.newSession(e.tenantA.ID)
	q = e.authorizeQuery(e.disabledOptInClient.Code, testRedirectURI, testResourceA, testScopeRead, testState, "")
	out = e.authorize(q, cookieA)
	requireRedirect(t, out)
	require.Equal(t, "unauthorized_client", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))

	// 客户端根本没开 refresh_token grant 时，exchange 失败（无效 grant）——不影响 authorize。
	require.NoError(t, e.rawDB().Model(&model.ApplicationClientEntity{}).Where("id = ?", e.client.ID).
		Update("allow_resource_authorization", model.ClientResourceAuthorizationPolicyDisable).Error)
	out = e.authorize(q, cookieA)
	require.Equal(t, "unauthorized_client", out.location.Query().Get("error"))
}

// TestV3_TTLBounds 覆盖 access token TTL ≤ 900s、refresh 30 天、授权码过期拒绝。
func TestV3_TTLBounds(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	flow := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	status, tok := e.exchange(testClientID, flow.code, flow.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status)
	_, claims := claimsOf(t, tok["access_token"].(string))
	exp := int64(claims["exp"].(float64))
	iat := int64(claims["iat"].(float64))
	require.LessOrEqual(t, exp-iat, int64(900))

	// refresh token 有效期 30 天（查库）。
	rt := tok["refresh_token"].(string)
	var row model.OAuthRefreshTokenEntity
	require.NoError(t, e.rawDB().Where("request_id <> ''").Order("created_at DESC").Take(&row).Error)
	require.WithinDuration(t, time.Now().Add(30*24*time.Hour), row.ExpiresAt, 2*time.Minute)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagEnable, row.Active)
	_ = rt

	// 授权码 TTL：越过 codeTTL 后换码 → invalid_grant（缺省 5 分钟）。
	flow2 := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	e.now = e.now.Add(6 * time.Minute)
	status, body := e.exchange(testClientID, flow2.code, flow2.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])

	// Refresh token 过期（把行过期时间拨到过去）→ invalid_grant。
	e.now = time.Now().UTC()
	require.NoError(t, e.rawDB().Model(&model.OAuthRefreshTokenEntity{}).
		Where("request_id = ?", row.RequestID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	status, body = e.refresh(testClientID, rt, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])
}

// signLegacyAccessToken 构造一个与旧 OIDC / 服务账号同 issuer、同 aud、同签名密钥，
// 但无 token_profile（legacy）的 access token，用于双向负向测试。
func signLegacyAccessToken(t *testing.T, e *env, audience, personID, tenantID, userID, scope string) string {
	t.Helper()
	now := time.Now()
	claims := contract.TokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    e.issuer,
			Subject:   contract.BuildPersonSubject(personID),
			Audience:  jwt.ClaimStrings{audience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
			ID:        "legacy-jti",
		},
		TenantID:      tenantID,
		UserID:        userID,
		ClientID:      testClientID,
		PersonIDClaim: personID,
		Scope:         scope,
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["typ"] = "JWT"
	tok.Header["kid"] = testKID
	signed, err := tok.SignedString(testSigningKey(t))
	require.NoError(t, err)
	return signed
}
