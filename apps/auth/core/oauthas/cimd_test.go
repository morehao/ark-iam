package oauthas_test

import (
	"context"
	"crypto/rsa"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/sdk/rp"
)

// TestV6_CIMDSharedResolution 覆盖 CIMD URL client_id 的共享解析：信任域、缓存、
// 资源由目录授权（不能自声明）、同意与 token 全链路、失败即拒（信任域停用）。
func TestV6_CIMDSharedResolution(t *testing.T) {
	var hits int32
	docURL, hc := seedCIMDServer(t, &hits, func(_ string, doc map[string]any) {
		// 文档试图自授资源与额外 scope：只能被忽略 / 拒绝，不能进入权限判定。
		doc["scope"] = "orders:read admin:all offline_access"
		doc["resource"] = []string{"https://evil.example.com/mcp"}
		doc["audience"] = []string{"https://evil.example.com/mcp"}
	})
	newTestEnvCIMD := func(t *testing.T) *env {
		return newTestEnv(t, func(cfg *oauthas.Config) {
			cfg.CIMD = &oauthclient.Config{HTTPClient: hc}
		})
	}

	e := newTestEnvCIMD(t)
	require.NoError(t, e.rawDB().Create(&model.OAuthTrustDomainEntity{
		Domain: "127.0.0.1", Purpose: model.OAuthTrustDomainPurposeCIMD, Status: model.OAuthTrustDomainStatusEnable,
	}).Error)

	cookie := e.newSession(e.tenantA.ID)
	verifier, _ := newPKCE()
	const cimdRedirect = "https://cimd-client.example/callback"
	q := e.authorizeQuery(docURL, cimdRedirect, testResourceA, testScopeRead+" offline_access", testState, verifier)
	token, _ := e.consentURLFor(q, cookie)
	status, ctxBody, _ := e.getConsent(token, cookie)
	require.Equal(t, http.StatusOK, status, "context: %v", ctxBody)
	require.Equal(t, "cimd", ctxBody["clientKind"])
	require.Equal(t, "CIMD Test Client", ctxBody["clientName"])
	require.Equal(t, "127.0.0.1", ctxBody["clientSource"])
	require.Equal(t, docURL, ctxBody["clientID"])

	status, body, _ := e.postConsent(token, "approve", cookie, map[string]string{"Origin": e.ts.URL})
	require.Equal(t, http.StatusOK, status, "consent body: %v", body)
	continueURL := body["continueURL"].(string)
	loc, err := parseURL(continueURL)
	require.NoError(t, err)
	code := loc.Query().Get("code")
	require.NotEmpty(t, code)
	require.Equal(t, e.issuer, loc.Query().Get("iss"))

	// 资源 profile 的 CIMD 客户端不要求旧 OIDC 绑定策略（iam_oauth_cimd_policy 不参与）。
	grant := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindCIMD, docURL, e.resourceA.ID)
	require.NotNil(t, grant)
	require.Equal(t, model.OAuthClientKindCIMD, grant.ClientKind)
	require.Equal(t, docURL, grant.ClientID)
	require.ElementsMatch(t, []string{testScopeRead, "offline_access"}, grant.Scopes.Strings(),
		"CIMD document scope/resource must not grant extra permissions")

	status, tok := e.exchange(docURL, code, verifier, cimdRedirect, testResourceA)
	require.Equal(t, http.StatusOK, status, "exchange body: %v", tok)
	access := tok["access_token"].(string)
	_, claims := claimsOf(t, access)
	require.Equal(t, docURL, claims["client_id"])
	require.Equal(t, string(contract.TokenProfileResourceDelegated), claims["token_profile"])

	ks := rp.NewKeysFromSet(map[string]*rsa.PublicKey{testKID: &testSigningKey(t).PublicKey})
	rv, err := rp.NewResourceVerifier(ks, e.issuer, testResourceA)
	require.NoError(t, err)
	who, err := rv.Verify(context.Background(), access)
	require.NoError(t, err)
	require.Equal(t, docURL, who.ClientID)
	require.Equal(t, e.tenantA.ID, who.TenantID)

	// 缓存命中：再次 authorize/consent 不重新抓文档。
	require.Equal(t, int32(1), atomic.LoadInt32(&hits))
	verifier2, _ := newPKCE()
	q2 := e.authorizeQuery(docURL, cimdRedirect, testResourceA, testScopeRead+" offline_access", testState, verifier2)
	token2, _ := e.consentURLFor(q2, cookie)
	status, _, _ = e.getConsent(token2, cookie)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, int32(1), atomic.LoadInt32(&hits), "cache hit must avoid refetching CIMD document")
	// 缓存表落库。
	var cache model.OAuthCIMDClientEntity
	require.NoError(t, e.rawDB().Where("client_id = ?", docURL).Take(&cache).Error)
	require.Equal(t, "127.0.0.1", cache.SourceHost)

	// CIMD 文档不能自授 scope：admin:all 不在资源目录 → 授权拒绝（invalid_scope）。
	verifier3, _ := newPKCE()
	q3 := e.authorizeQuery(docURL, cimdRedirect, testResourceA, "admin:all offline_access", testState, verifier3)
	out := e.authorize(q3, cookie)
	requireRedirect(t, out)
	require.True(t, out.location.Query().Get("error") == "invalid_scope" || out.location.Query().Get("error") == "invalid_request",
		"unexpected error: %s", out.location.Query().Get("error"))

	// CIMD 文档不能自授资源：未登记 resource → invalid_target。
	verifier4, _ := newPKCE()
	q4 := e.authorizeQuery(docURL, cimdRedirect, "https://evil.example.com/mcp", testScopeRead, testState, verifier4)
	out = e.authorize(q4, cookie)
	requireRedirect(t, out)
	require.Equal(t, "invalid_target", out.location.Query().Get("error"))

	// 信任域停用：即使已有缓存也必须失败即拒（不回落缓存；也不再 302 到不可信客户端的 redirect）。
	require.NoError(t, e.rawDB().Model(&model.OAuthTrustDomainEntity{}).
		Where("domain = ?", "127.0.0.1").Update("status", model.OAuthTrustDomainStatusDisable).Error)
	verifier5, _ := newPKCE()
	q5 := e.authorizeQuery(docURL, cimdRedirect, testResourceA, testScopeRead+" offline_access", testState, verifier5)
	out = e.authorize(q5, cookie)
	require.Equal(t, http.StatusBadRequest, out.status)
	require.Nil(t, out.location, "untrusted CIMD client must not receive a redirect")
}

// TestV6_V7_CIMDLoopbackRedirect 覆盖 CIMD 元数据里的 loopback redirect 同样遵循
// 资源 profile 的严格 loopback 规则（IP literal + 动态端口 + 精确 path）。
func TestV6_V7_CIMDLoopbackRedirect(t *testing.T) {
	var hits int32
	const registeredLoopback = "http://127.0.0.1:9999/cb"
	docURL, hc := seedCIMDServer(t, &hits, func(_ string, doc map[string]any) {
		doc["redirect_uris"] = []string{registeredLoopback}
		doc["application_type"] = "native"
	})
	e := newTestEnv(t, func(cfg *oauthas.Config) {
		cfg.CIMD = &oauthclient.Config{HTTPClient: hc}
	})
	require.NoError(t, e.rawDB().Create(&model.OAuthTrustDomainEntity{
		Domain: "127.0.0.1", Purpose: model.OAuthTrustDomainPurposeCIMD, Status: model.OAuthTrustDomainStatusEnable,
	}).Error)
	cookie := e.newSession(e.tenantA.ID)

	// 动态端口通过。
	verifier, _ := newPKCE()
	dynamic := "http://127.0.0.1:43211/cb"
	q := e.authorizeQuery(docURL, dynamic, testResourceA, testScopeRead+" offline_access", testState, verifier)
	flow := e.approveWithQuery(q, verifier, cookie)
	status, tok := e.exchange(docURL, flow.code, verifier, dynamic, testResourceA)
	require.Equal(t, http.StatusOK, status, "CIMD loopback exchange body: %v", tok)

	// 错 path 拒绝（直接 400，不重定向）。
	q = e.authorizeQuery(docURL, "http://127.0.0.1:43211/cb/extra", testResourceA, testScopeRead+" offline_access", testState, "")
	out := e.authorize(q, cookie)
	require.Equal(t, http.StatusBadRequest, out.status)
	require.Nil(t, out.location)

	// localhost 不享受 loopback 动态端口。
	q = e.authorizeQuery(docURL, "http://localhost:43211/cb", testResourceA, testScopeRead+" offline_access", testState, "")
	out = e.authorize(q, cookie)
	require.Equal(t, http.StatusBadRequest, out.status)

}
