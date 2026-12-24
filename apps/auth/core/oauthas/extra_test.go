package oauthas_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
	"github.com/morehao/ark-iam/apps/auth/router"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/sso"
)

// TestDisabledProfileFailsClosed 覆盖 Enabled=false：不装配 provider，路由 / 同意入口都 404，
// LookupCredentialProfile 一律 legacy（不路由到资源 profile），且不触碰旧 OIDC。
func TestDisabledProfileFailsClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a, err := oauthas.NewAdapter(oauthas.Config{Enabled: false})
	require.NoError(t, err)
	require.False(t, a.Enabled())

	engine := gin.New()
	engine.GET("/oidc/authorize", a.Authorize)
	engine.POST("/oidc/oauth/token", a.Token)
	engine.POST("/oidc/revoke", a.Revoke)
	engine.POST("/oidc/oauth/introspect", a.Introspect)
	router.InitOAuthConsent(engine.Group(""), a)

	w := perform(engine, http.MethodGet, "/oidc/authorize?client_id=x", nil, nil)
	require.Equal(t, http.StatusNotFound, w.Code)
	w = perform(engine, http.MethodPost, "/oidc/oauth/token", []byte("grant_type=refresh_token"), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	require.Equal(t, http.StatusNotFound, w.Code)
	w = perform(engine, http.MethodGet, "/oauth/resource/consent?consent_token=x", nil, nil)
	require.Equal(t, http.StatusNotFound, w.Code)
	w = perform(engine, http.MethodPost, "/oauth/resource/consent", []byte(`{"consentToken":"x","decision":"approve"}`), map[string]string{"Content-Type": "application/json"})
	require.Equal(t, http.StatusNotFound, w.Code)
	// OPTIONS 预检不 5xx。
	w = perform(engine, http.MethodOptions, "/oauth/resource/consent", nil, map[string]string{"Origin": "https://evil.example"})
	require.Equal(t, http.StatusForbidden, w.Code)

	prof, ok := a.LookupCredentialProfile(context.Background(), "anything")
	require.False(t, ok)
	require.Equal(t, contract.TokenProfileLegacy, prof)
}

func TestNewAdapterValidation(t *testing.T) {
	_, err := oauthas.NewAdapter(oauthas.Config{Enabled: true})
	require.Error(t, err, "issuer/signing key/redis required when enabled")
	_, err = oauthas.NewAdapter(oauthas.Config{Enabled: true, Issuer: "not-a-url"})
	require.Error(t, err)
}

// TestAuthorizeNoSessionAndTenantSelection 覆盖无 SSO 会话 / 需要选租户路径：
// 未配置 LoginURL 时以 RFC 9207 错误响应 login_required 结束；配置 LoginURL 时 302 登录页。
func TestAuthorizeNoSessionAndTenantSelection(t *testing.T) {
	e := newTestEnv(t, nil)
	verifier, _ := newPKCE()
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier)

	// 无会话 → 302/303 到已登记 redirect，error=login_required + state + iss。
	out := e.authorize(q, nil)
	requireRedirect(t, out)
	require.Equal(t, "login_required", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))

	// 会话存在但服务端尚未选定租户 → login_required（不拿客户端参数决定身份）。
	store := sso.NewSSOSessionStore()
	sid, err := store.CreateSession(context.Background(), e.person.ID, []string{"pwd"})
	require.NoError(t, err)
	unknownCookie := &http.Cookie{Name: sso.SessionCookieName, Value: sid}
	out = e.authorize(q, unknownCookie)
	requireRedirect(t, out)
	require.Equal(t, "login_required", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))

	// 配置 LoginURL：无会话时 302 登录页（带 return_to），不向 redirect_uri 发错误。
	e2 := newTestEnv(t, func(cfg *oauthas.Config) {
		cfg.LoginURL = "https://login.example.com/login"
	})
	out = e2.authorize(q, nil)
	require.Equal(t, http.StatusFound, out.status)
	require.NotNil(t, out.location)
	require.Equal(t, "login.example.com", out.location.Host)
	require.Equal(t, "/login", out.location.Path)
	require.Contains(t, out.location.Query().Get("return_to"), "/oidc/authorize")
}

// TestV8_ConsentScopeUnionAndExpandMode 覆盖同一行 scopes 并集 / version+1 / expand 模式。
func TestV8_ConsentScopeUnionAndExpandMode(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	// 首次同意：仅 orders:read + offline_access。
	flow1 := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	g1 := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.NotNil(t, g1)
	require.Equal(t, 1, g1.Version)
	require.ElementsMatch(t, []string{testScopeRead, "offline_access"}, g1.Scopes.Strings())
	_ = flow1

	// 第二次请求新增 orders:write：同意页 mode=expand，已授权项标记 alreadyGranted。
	verifier2, _ := newPKCE()
	q2 := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeWrite+" offline_access", testState, verifier2)
	token2, _ := e.consentURLFor(q2, cookie)
	status, ctxBody, _ := e.getConsent(token2, cookie)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "expand", ctxBody["mode"])
	scopesJSON, _ := jsonMarshal(ctxBody["scopes"])
	var items []struct {
		Code           string `json:"code"`
		Requested      bool   `json:"requested"`
		AlreadyGranted bool   `json:"alreadyGranted"`
	}
	require.NoError(t, jsonUnmarshal(scopesJSON, &items))
	byCode := map[string]struct{ Req, Already bool }{}
	for _, it := range items {
		byCode[it.Code] = struct{ Req, Already bool }{it.Requested, it.AlreadyGranted}
	}
	require.True(t, byCode[testScopeRead].Already)
	require.False(t, byCode[testScopeRead].Req, "not requested in this round")
	require.True(t, byCode[testScopeWrite].Req)
	require.False(t, byCode[testScopeWrite].Already)

	status, body, _ := e.postConsent(token2, "approve", cookie, nil)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	loc, err := parseURL(body["continueURL"].(string))
	require.NoError(t, err)
	code2 := loc.Query().Get("code")

	// 同一行更新：scopes 并集（read + write + offline）、version+1、不新增第二行。
	g2 := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.Equal(t, g1.ID, g2.ID)
	require.Equal(t, 2, g2.Version)
	require.ElementsMatch(t, []string{testScopeRead, testScopeWrite, "offline_access"}, g2.Scopes.Strings())

	// 新 code 换码成功；token scope 只含本次请求的 write + offline_access（不扩大到 grant 里未请求的 read）。
	status, tok2 := e.exchange(testClientID, code2, verifier2, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "exchange body: %v", tok2)
	_, claims := claimsOf(t, tok2["access_token"].(string))
	scope, _ := claims["scope"].(string)
	require.ElementsMatch(t, []string{testScopeWrite, "offline_access"}, splitFields(scope))
}

// TestV8_RFC7009Revocation 覆盖 RFC 7009 撤销：refresh 撤销后刷新失败；access 撤销后
// 内省 inactive；已删除的 access token 仍能被 profile 路由（不回落旧适配器）。
func TestV8_RFC7009Revocation(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	// --- 撤销 refresh token ---
	flow := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	status, tok := e.exchange(testClientID, flow.code, flow.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "exchange: %v", tok)
	rt := tok["refresh_token"].(string)
	status, _ = e.revoke(testClientID, rt, "refresh_token")
	require.Equal(t, http.StatusOK, status)
	status, body := e.refresh(testClientID, rt, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])

	// --- 撤销 access token ---
	flow2 := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	status, tok2 := e.exchange(testClientID, flow2.code, flow2.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status)
	at2 := tok2["access_token"].(string)

	status, intro := e.introspect(e.confidentialClient.Code, e.confidentialSecret, at2)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, true, intro["active"])

	status, _ = e.revoke(testClientID, at2, "access_token")
	require.Equal(t, http.StatusOK, status)

	status, intro = e.introspect(e.confidentialClient.Code, e.confidentialSecret, at2)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, false, intro["active"], "revoked access token must introspect inactive")

	// access token 行已删除，但按未验签 token_profile 仍路由到 resource profile（不回落旧 OIDC）。
	prof, ok := e.adapter.LookupCredentialProfile(context.Background(), at2)
	require.True(t, ok, "revoked resource token must still route to resource profile before verification")
	require.Equal(t, contract.TokenProfileResourceDelegated, prof)

	// 重复撤销按 RFC 7009 不泄露存在性：仍 200。
	status, _ = e.revoke(testClientID, at2, "access_token")
	require.Equal(t, http.StatusOK, status)
}

// TestAccessTTLConfigCapped 覆盖配置 AccessTokenTTL > 900s 时被钳制。
func TestAccessTTLConfigCapped(t *testing.T) {
	e := newTestEnv(t, func(cfg *oauthas.Config) {
		cfg.AccessTokenTTL = 2 * time.Hour
	})
	require.NoError(t, e.rawDB().Model(&model.ApplicationClientEntity{}).
		Where("id = ?", e.client.ID).Update("access_token_ttl", 7200).Error)
	cookie := e.newSession(e.tenantA.ID)
	flow := e.approve(testClientID, testResourceA, testScopeRead+" offline_access", testState, cookie)
	status, tok := e.exchange(testClientID, flow.code, flow.verifier, testRedirectURI, testResourceA)
	require.Equal(t, http.StatusOK, status, "exchange: %v", tok)
	_, claims := claimsOf(t, tok["access_token"].(string))
	require.LessOrEqual(t, int64(claims["exp"].(float64))-int64(claims["iat"].(float64)), int64(900))
}

// TestV4_CrossResourceScopeAndClientPolicy 覆盖跨资源 scope 拒绝、停用客户端与未知客户端。
func TestV4_CrossResourceScopeAndClientPolicy(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	// 资源 A 的授权请求携带资源 B 的 scope → invalid_scope（scope 必须属于目标资源）。
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeReport+" offline_access", testState, "")
	out := e.authorize(q, cookie)
	requireRedirect(t, out)
	require.Equal(t, "invalid_scope", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))

	// 未知客户端 → 4xx 直接响应，不重定向（无法安全确认 redirect 归属）。
	q = e.authorizeQuery("unknown_client", testRedirectURI, testResourceA, testScopeRead, testState, "")
	out = e.authorize(q, cookie)
	require.GreaterOrEqual(t, out.status, 400)
	require.Less(t, out.status, 500)
	require.Nil(t, out.location)

	// 停用已 opt-in 的客户端 → unauthorized_client，不回退旧适配器。
	require.NoError(t, e.rawDB().Model(&model.ApplicationClientEntity{}).
		Where("id = ?", e.client.ID).Update("status", model.ApplicationClientStatusDisable).Error)
	q = e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead, testState, "")
	out = e.authorize(q, cookie)
	requireRedirect(t, out)
	require.Equal(t, "unauthorized_client", out.location.Query().Get("error"))
}

// TestV13_ConsentAllowedOriginPost 覆盖显式白名单 Origin 的实际 POST（含 Sec-Fetch-Site: cross-site）。
func TestV13_ConsentAllowedOriginPost(t *testing.T) {
	e := newTestEnv(t, func(cfg *oauthas.Config) {
		cfg.ConsentAllowedOrigins = []string{"https://admin.example.com"}
	})
	cookie := e.newSession(e.tenantA.ID)
	verifier, _ := newPKCE()
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier)
	token, _ := e.consentURLFor(q, cookie)
	status, body, hdr := e.postConsent(token, "approve", cookie, map[string]string{
		"Origin":         "https://admin.example.com",
		"Sec-Fetch-Site": "cross-site",
	})
	require.Equal(t, http.StatusOK, status, "allowlisted Origin must be accepted: %v", body)
	require.Equal(t, "https://admin.example.com", hdr.Get("Access-Control-Allow-Origin"))
	require.Equal(t, "true", hdr.Get("Access-Control-Allow-Credentials"))
	loc, err := parseURL(body["continueURL"].(string))
	require.NoError(t, err)
	require.NotEmpty(t, loc.Query().Get("code"))
}

func TestV14_ResourceTargetErrorKeepsStateAndIss(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)
	q := e.authorizeQuery(testClientID, testRedirectURI, "https://unknown.example.com/mcp", testScopeRead, "s-42", "")
	out := e.authorize(q, cookie)
	requireRedirect(t, out)
	require.Equal(t, "invalid_target", out.location.Query().Get("error"))
	require.Equal(t, "s-42", out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))
}

func perform(engine *gin.Engine, method, target string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func jsonMarshal(v any) ([]byte, error)   { return json.Marshal(v) }
func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
