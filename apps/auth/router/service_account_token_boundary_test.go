package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/sdk/rp"
)

// newAuthBoundaryEngine 用生产同一套 router.Register 装配 /v1/auth/*（OIDCAuth →
// authRouter 里挂的 RejectMachineTokenUnless → 业务路由），只是把验签器收窄为
// issuer 校验（与 router.Register 的 buildVerifier 注入形态一致）。
func newAuthBoundaryEngine(t *testing.T, env *saTokenEnv) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	dbGetter := func(ctx context.Context) *gorm.DB { return env.db.WithContext(ctx) }
	Register(
		engine.Group("/v1/auth"),
		engine.Group("/"),
		dbGetter,
		Options{
			CoreAuth:  true,
			Connector: true,
			OnLogoutWorkerStarted: func(stop func()) {
				t.Cleanup(stop)
			},
		},
		func(ks contract.KeySource, issuer string) contract.Verifier {
			// 与 apps/auth/app/app.go 的 verifierBuilder 同步：显式接受 legacy +
			// resource_client_credentials（服务账号 token 的新 profile）。
			// sdk/rp 要求资源 profile 必须配 WithAudiences（否则 ErrVerifierConfig），
			// 这里带上本测试的两个 resource audience（rpapi / iam_exchange）。
			return rp.NewVerifier(ks, rp.WithIssuer(issuer),
				rp.WithAudiences("rpapi", "iam_exchange"),
				rp.WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceClientCredentials))
		},
	)
	return engine
}

// issueMachineToken 在 env 的 token 端点上用 client_secret 换一条机器 token。
func issueMachineToken(t *testing.T, env *saTokenEnv, scope string) string {
	t.Helper()
	w := env.doToken(url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"sa_sa-user-1"},
		"client_secret": {"s3cret-value"},
		"resource":      {"rpapi"},
		"scope":         {scope},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	token, _ := jsonBody(t, w)["access_token"].(string)
	require.NotEmpty(t, token)
	return token
}

func doAuthRequest(engine *gin.Engine, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(""))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// TestAuthMachineTokenBoundary_A12 /v1/auth/* 的 machine token allowlist：
// 只有 POST /v1/auth/external/exchange 放行；其它人类语义路由逐条 403（不是 401）。
func TestAuthMachineTokenBoundary_A12(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")
	token := issueMachineToken(t, env, "directory.read")
	engine := newAuthBoundaryEngine(t, env)

	routes := []struct{ method, path string }{
		{http.MethodGet, "/v1/auth/me"},
		{http.MethodGet, "/v1/auth/me/tenants"},
		{http.MethodPost, "/v1/auth/me/changePassword"},
		{http.MethodPost, "/v1/auth/me/email-verification"},
		{http.MethodGet, "/v1/auth/me/sessions"},
		{http.MethodDelete, "/v1/auth/me/sessions"},
		{http.MethodDelete, "/v1/auth/me/sessions/session-x"},
		{http.MethodPost, "/v1/auth/joinTenant"},
		{http.MethodPost, "/v1/auth/logout"},
		{http.MethodPost, "/v1/auth/logoutAll"},
		{http.MethodGet, "/v1/auth/userinfo"},
		{http.MethodPost, "/v1/auth/connectors/conn-x/authorize"},
		{http.MethodGet, "/v1/auth/connectors/callback"},
	}
	for _, r := range routes {
		w := doAuthRequest(engine, r.method, r.path, token)
		assert.Equal(t, http.StatusForbidden, w.Code, "%s %s with machine token should be 403, body=%s", r.method, r.path, w.Body.String())
	}

	// 无 token：仍是 OIDCAuth 的 401（不因边界中间件改变）。
	w := doAuthRequest(engine, http.MethodGet, "/v1/auth/me", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// 被 allowlist 的 external/exchange：无 external:exchange scope 的机器 token 也过不了
	// RequireExternalExchange 的 scope 门禁 → 403（而不是被边界 403 骗过；均为 403 需看 body msg）。
	w = doAuthRequest(engine, http.MethodPost, "/v1/auth/external/exchange", token)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestExternalExchangeScopeGate_A12 带 external:exchange scope 的机器 token 可以进
// /v1/auth/external/exchange（不再要求旧 API Key 通道）；无该 scope 的机器 token 被拒。
func TestExternalExchangeScopeGate_A12(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedAPIResource("res-exchange", "iam_exchange", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")
	env.seedScope("t1", "sa-user-1", "res-exchange", "external:exchange")
	engine := newAuthBoundaryEngine(t, env)

	// 无 external:exchange scope → 403（scope gate）。
	noScope := issueMachineToken(t, env, "directory.read")
	w := doAuthRequest(engine, http.MethodPost, "/v1/auth/external/exchange", noScope)
	assert.Equal(t, http.StatusForbidden, w.Code)
	emptyScope := issueMachineToken(t, env, "")
	w = doAuthRequest(engine, http.MethodPost, "/v1/auth/external/exchange", emptyScope)
	assert.Equal(t, http.StatusForbidden, w.Code, "空 scope 机器 token 不得通过 external:exchange 门禁")

	// 有 external:exchange scope → 通过边界与 scope gate，进入业务 controller（不是 403）。
	withScope := issueMachineTokenFromResource(t, env, "iam_exchange", "external:exchange")
	w = doAuthRequest(engine, http.MethodPost, "/v1/auth/external/exchange", withScope)
	assert.NotEqual(t, http.StatusForbidden, w.Code, "带 external:exchange 的机器 token 应通过中间件: %s", w.Body.String())
	assert.NotEqual(t, http.StatusUnauthorized, w.Code)
}

func issueMachineTokenFromResource(t *testing.T, env *saTokenEnv, resource, scope string) string {
	t.Helper()
	w := env.doToken(url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"sa_sa-user-1"},
		"client_secret": {"s3cret-value"},
		"resource":      {resource},
		"scope":         {scope},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	token, _ := jsonBody(t, w)["access_token"].(string)
	require.NotEmpty(t, token)
	return token
}
