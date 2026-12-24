package oauthas_test

import (
	"context"
	"crypto/rsa"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/sdk/rp"
)

// TestV7_LoopbackNativeClient 覆盖资源 profile 原生公共客户端的 loopback 动态端口：
//   - 登记 http://127.0.0.1:9999/cb，授权请求用 http://127.0.0.1:<任意端口>/cb 可通过并完成换码；
//   - localhost / 其它回环地址 / 公网 http / 错 path / 错 scheme 全部拒绝（直接 400，不重定向）；
//   - 强制 S256 PKCE。
func TestV7_LoopbackNativeClient(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	// 登记端口为 9999，请求使用动态端口 43210（仅端口变化）→ 允许。
	verifier, _ := newPKCE()
	dynamicRedirect := "http://127.0.0.1:43210/cb"
	q := e.authorizeQuery(e.loopbackClient.Code, dynamicRedirect, testResourceA, testScopeRead+" offline_access", testState, verifier)
	flow := e.approveWithQuery(q, verifier, cookie)
	require.Equal(t, dynamicRedirect, flow.location.Scheme+"://"+flow.location.Host+flow.location.Path)
	require.Equal(t, e.issuer, flow.location.Query().Get("iss"))

	status, tok := e.exchange(e.loopbackClient.Code, flow.code, verifier, dynamicRedirect, testResourceA)
	require.Equal(t, http.StatusOK, status, "exchange body: %v", tok)
	access := tok["access_token"].(string)
	_, claims := claimsOf(t, access)
	require.Equal(t, e.loopbackClient.Code, claims["client_id"])

	ks := rp.NewKeysFromSet(map[string]*rsa.PublicKey{testKID: &testSigningKey(t).PublicKey})
	rv, err := rp.NewResourceVerifier(ks, e.issuer, testResourceA)
	require.NoError(t, err)
	who, err := rv.Verify(context.Background(), access)
	require.NoError(t, err)
	require.Equal(t, e.loopbackClient.Code, who.ClientID)

	// 负向：不匹配的 redirect_uri 直接 400 JSON（不得重定向到未登记地址）。
	badRedirects := []string{
		"http://localhost:43210/cb", // localhost 不享受动态端口
		"http://localhost:9999/cb",  // localhost 精确也不是 IP literal
		"http://127.0.0.2:43210/cb", // 其它回环地址
		"http://127.0.0.2:9999/cb",
		"http://127.0.0.1:43210/cb/extra", // path 不得前缀放宽
		"http://127.0.0.1:43210/cbx",      // path 必须精确
		"http://127.0.0.1:43210/CB",       // 大小写敏感
		"https://127.0.0.1:9999/cb",       // scheme 必须匹配
		"http://evil.example.com:9999/cb", // 任意公网 host
		"http://127.0.0.1:43210/cb?x=1",   // query 不匹配
		"http://user@127.0.0.1:43210/cb",  // userinfo 拒绝
	}
	for _, redir := range badRedirects {
		q := e.authorizeQuery(e.loopbackClient.Code, redir, testResourceA, testScopeRead+" offline_access", testState, "")
		out := e.authorize(q, cookie)
		require.Equal(t, http.StatusBadRequest, out.status, "redirect %q must be rejected without redirect", redir)
		require.Nil(t, out.location, "must not 302 to unregistered redirect %q", redir)
	}

	// loopback 公共客户端仍强制 S256 PKCE：缺 challenge → invalid_request（redirect 合法，带 state/iss）。
	q = e.authorizeQuery(e.loopbackClient.Code, dynamicRedirect, testResourceA, testScopeRead+" offline_access", testState, "")
	q.Del("code_challenge")
	q.Del("code_challenge_method")
	out := e.authorize(q, cookie)
	requireRedirect(t, out)
	require.Equal(t, "invalid_request", out.location.Query().Get("error"))
	require.Equal(t, testState, out.location.Query().Get("state"))
	require.Equal(t, e.issuer, out.location.Query().Get("iss"))

	// 错 verifier → invalid_grant。
	verifier2, _ := newPKCE()
	q = e.authorizeQuery(e.loopbackClient.Code, dynamicRedirect, testResourceA, testScopeRead+" offline_access", testState, verifier2)
	flow2 := e.approveWithQuery(q, verifier2, cookie)
	status, body := e.exchange(e.loopbackClient.Code, flow2.code, verifier2+"x", dynamicRedirect, testResourceA)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_grant", body["error"])
}
