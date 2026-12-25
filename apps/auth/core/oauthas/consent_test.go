package oauthas_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
	"github.com/morehao/ark-iam/pkg/model"
)

func (e *env) rawRequest(method, path string, body []byte, cookie *http.Cookie, headers map[string]string) (*http.Response, []byte) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.ts.URL+path, bytes.NewReader(body))
	require.NoError(e.t, err)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := e.http.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

// TestV13_ConsentEntryIsolation 覆盖独立同意入口的严格 CORS / Origin / 安全头 /
// consentToken 一次性绑定 / 重放 / 会话不匹配 / scope 篡改无扩大 / deny 不写 grant。
func TestV13_ConsentEntryIsolation(t *testing.T) {
	e := newTestEnv(t, func(cfg *oauthas.Config) {
		cfg.ConsentAllowedOrigins = []string{"https://admin.example.com"}
	})
	cookie := e.newSession(e.tenantA.ID)
	verifier, _ := newPKCE()
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier)
	token, _ := e.consentURLFor(q, cookie)

	// --- 安全头 ---
	status, _, hdr := e.getConsent(token, cookie)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "no-store", hdr.Get("Cache-Control"))
	require.Equal(t, "DENY", hdr.Get("X-Frame-Options"))
	require.Contains(t, hdr.Get("Content-Security-Policy"), "frame-ancestors 'none'")
	require.Equal(t, "no-referrer", hdr.Get("Referrer-Policy"))
	require.Equal(t, "nosniff", hdr.Get("X-Content-Type-Options"))

	// --- 跨站 Origin：预检 / GET / POST 都不回显任意 Origin，且 403 ---
	for _, method := range []string{http.MethodOptions, http.MethodGet, http.MethodPost} {
		headers := map[string]string{
			"Origin":                        "https://evil.example",
			"Access-Control-Request-Method": "POST",
		}
		body := []byte(nil)
		path := "/oauth/resource/consent?consent_token=" + url.QueryEscape(token)
		if method == http.MethodPost {
			body, _ = json.Marshal(map[string]any{"consentToken": token, "decision": "approve"})
			headers["Content-Type"] = "application/json"
		}
		resp, _ := e.rawRequest(method, path, body, cookie, headers)
		require.Equal(t, http.StatusForbidden, resp.StatusCode, "method=%s", method)
		require.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"), "must not echo arbitrary Origin")
		require.NotEqual(t, "*", resp.Header.Get("Access-Control-Allow-Origin"))
	}

	// 跨站尝试未消费 consentToken（仍可继续合法流程）。
	status, _, _ = e.getConsent(token, cookie)
	require.Equal(t, http.StatusOK, status)

	// --- 允许的 Origin：同源 + 显式白名单；预检 204 且只回显允许的 Origin ---
	sameOrigin := e.ts.URL
	for _, origin := range []string{sameOrigin, "https://admin.example.com"} {
		resp, _ := e.rawRequest(http.MethodOptions, "/oauth/resource/consent", nil, nil, map[string]string{
			"Origin":                        origin,
			"Access-Control-Request-Method": "POST",
		})
		require.Equal(t, http.StatusNoContent, resp.StatusCode, "origin=%s", origin)
		require.Equal(t, origin, resp.Header.Get("Access-Control-Allow-Origin"))
		require.Equal(t, "true", resp.Header.Get("Access-Control-Allow-Credentials"))
		require.Contains(t, resp.Header.Get("Access-Control-Allow-Methods"), "POST")
	}
	// Origin: null 拒绝。
	resp, _ := e.rawRequest(http.MethodOptions, "/oauth/resource/consent", nil, nil, map[string]string{
		"Origin":                        "null",
		"Access-Control-Request-Method": "POST",
	})
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))

	// --- GET 无参数 / 无会话 / 无效 token：4xx（不 5xx）---
	resp, _ = e.rawRequest(http.MethodGet, "/oauth/resource/consent", nil, cookie, nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = e.rawRequest(http.MethodGet, "/oauth/resource/consent?consent_token=not-a-token", nil, cookie, nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = e.rawRequest(http.MethodGet, "/oauth/resource/consent?consent_token="+url.QueryEscape(token), nil, nil, nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 会话不匹配（同一 person 的另一个 SSO 会话）：GET 403，不消费 token。
	otherSession := e.newSession(e.tenantA.ID)
	require.NotEqual(t, cookie.Value, otherSession.Value)
	status, body, _ := e.getConsent(token, otherSession)
	require.Equal(t, http.StatusForbidden, status)
	require.NotEmpty(t, body["error"])
	status, _, _ = e.getConsent(token, cookie)
	require.Equal(t, http.StatusOK, status, "mismatched session GET must not consume token")

	// POST 无 consentToken → 403；错误 decision → 400。
	status, body, _ = e.postJSON("/oauth/resource/consent", []byte(`{"decision":"approve"}`), cookie, nil)
	require.Equal(t, http.StatusForbidden, status)
	require.NotEmpty(t, body["error"])
	status, _, _ = e.postJSON("/oauth/resource/consent", []byte(`{"consentToken":"`+token+`","decision":"maybe"}`), cookie, nil)
	require.Equal(t, http.StatusBadRequest, status)

	// POST 会话不匹配：先 GETDEL 消费 token → 403；原会话随后 POST 也 403（已消费，重放拒绝）。
	status, _, _ = e.postConsent(token, "approve", otherSession, nil)
	require.Equal(t, http.StatusForbidden, status)
	status, _, _ = e.postConsent(token, "approve", cookie, nil)
	require.Equal(t, http.StatusForbidden, status)

	// --- 合法流程：POST 携带 scope 字段试图扩大授权 → 被忽略，不写入 grant ---
	verifier2, _ := newPKCE()
	q2 := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier2)
	token2, _ := e.consentURLFor(q2, cookie)
	payload, _ := json.Marshal(map[string]any{
		"consentToken": token2,
		"decision":     "approve",
		"scope":        "orders:read orders:write",
		"clientID":     "attacker-client",
	})
	// 同源 Origin + Sec-Fetch-Site same-origin（真实浏览器同源 POST）。
	status, body, hdr = e.postJSON("/oauth/resource/consent", payload, cookie, map[string]string{
		"Origin":         e.ts.URL,
		"Sec-Fetch-Site": "same-origin",
	})
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	require.Equal(t, e.ts.URL, hdr.Get("Access-Control-Allow-Origin"))
	continueURL, _ := body["continueURL"].(string)
	loc, err := url.Parse(continueURL)
	require.NoError(t, err)
	require.NotEmpty(t, loc.Query().Get("code"))
	require.Equal(t, e.issuer, loc.Query().Get("iss"))

	grant := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.NotNil(t, grant)
	require.Equal(t, model.OAuthClientKindRegistered, grant.ClientKind)
	require.Equal(t, testClientID, grant.ClientID, "clientID from request body must be ignored")
	require.ElementsMatch(t, []string{testScopeRead, "offline_access"}, grant.Scopes.Strings(),
		"scope in POST body must not expand the authorization")
	require.NotContains(t, grant.Scopes.Strings(), testScopeWrite)

	// 重放同一 consentToken → 403。
	status, _, _ = e.postConsent(token2, "approve", cookie, map[string]string{"Origin": e.ts.URL})
	require.Equal(t, http.StatusForbidden, status)

	// 跨站 fetch metadata（无 Origin 但 Sec-Fetch-Site: cross-site）→ 403。
	verifier3, _ := newPKCE()
	q3 := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier3)
	token3, _ := e.consentURLFor(q3, cookie)
	status, _, _ = e.postConsent(token3, "approve", cookie, map[string]string{"Sec-Fetch-Site": "cross-site"})
	require.Equal(t, http.StatusForbidden, status)
	// 该 attempt 未消费 token（handler 在 GETDEL 之前拒绝），合法同源 POST 仍可完成。
	status, body, _ = e.postConsent(token3, "approve", cookie, map[string]string{
		"Origin": e.ts.URL, "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json",
	})
	require.Equal(t, http.StatusOK, status, "body: %v", body)

	// --- deny：不写 grant，continueURL 带 access_denied + state + iss ---
	verifier4, _ := newPKCE()
	q4 := e.authorizeQuery(testClientID, testRedirectURI, testResourceB, testScopeReport+" offline_access", "deny-state", verifier4)
	token4, _ := e.consentURLFor(q4, cookie)
	status, body, _ = e.postConsent(token4, "deny", cookie, map[string]string{"Origin": e.ts.URL})
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	denyLoc, err := url.Parse(body["continueURL"].(string))
	require.NoError(t, err)
	require.Equal(t, "access_denied", denyLoc.Query().Get("error"))
	require.Equal(t, "deny-state", denyLoc.Query().Get("state"))
	require.Equal(t, e.issuer, denyLoc.Query().Get("iss"))
	require.Empty(t, denyLoc.Query().Get("code"))
	require.Nil(t, e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceB.ID),
		"deny must not write a grant row")

	// --- consentToken 过期：GET/POST 均 403 ---
	verifier5, _ := newPKCE()
	q5 := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead+" offline_access", testState, verifier5)
	token5, _ := e.consentURLFor(q5, cookie)
	e.now = e.now.Add(6 * time.Minute)
	status, _, _ = e.getConsent(token5, cookie)
	require.Equal(t, http.StatusForbidden, status)
	status, _, _ = e.postConsent(token5, "approve", cookie, map[string]string{"Origin": e.ts.URL})
	require.Equal(t, http.StatusForbidden, status)
	e.now = time.Now().UTC()
}

// TestV13_ConsentWebhooklessPreflightNoEchoWithoutOrigin 覆盖无 Origin 的 OPTIONS 不 5xx 且不下发 ACAO。
func TestV13_ConsentPreflightNoOrigin(t *testing.T) {
	e := newTestEnv(t, nil)
	resp, _ := e.rawRequest(http.MethodOptions, "/oauth/resource/consent", nil, nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	require.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
	// 不允许的方法/未知路径不应 5xx。
	resp, _ = e.rawRequest(http.MethodGet, "/oauth/resource/unknown", nil, nil, nil)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}
