package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	tadminrouter "github.com/morehao/ark-iam/apps/tenantadmin/router"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/biz/gcontext"
	"github.com/morehao/golib/glog"
)

// TestServiceAccountToken_TwoClientSecrets_A7 是 A7 的端到端证据：
// 同一 SA 两把 client_secret 并存、都能换 token；撤销旧的 → 旧 401 invalid_client、新继续 200；
// 成功认证后 last_used_at 更新（≤1 分钟精度）；过期凭据被拒。
func TestServiceAccountToken_TwoClientSecrets_A7(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-a7", "t1")
	env.seedClientSecretCredential("cred-old", "t1", "sa-a7", "old-secret-value", time.Now().Add(24*time.Hour))
	env.seedClientSecretCredential("cred-new", "t1", "sa-a7", "new-secret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-a7", "res-rpapi", "directory.read")

	formFor := func(secret string) url.Values {
		return url.Values{
			"grant_type":    {"client_credentials"},
			"client_id":     {"sa_sa-a7"},
			"client_secret": {secret},
			"resource":      {"rpapi"},
			"scope":         {"directory.read"},
		}
	}

	// 两把 client_secret 并存，都能换到 token。
	wOld := env.doToken(formFor("old-secret-value"))
	require.Equal(t, http.StatusOK, wOld.Code, wOld.Body.String())
	wNew := env.doToken(formFor("new-secret-value"))
	require.Equal(t, http.StatusOK, wNew.Code, wNew.Body.String())
	for _, w := range []*httptest.ResponseRecorder{wOld, wNew} {
		token, _ := jsonBody(t, w)["access_token"].(string)
		require.NotEmpty(t, token)
		ident, err := env.audienceVerifier("rpapi").Verify(context.Background(), token)
		require.NoError(t, err)
		assert.True(t, ident.IsMachine)
		assert.Equal(t, "sa-a7", ident.UserID)
	}

	// last_used_at 在成功认证后更新（≤1 分钟精度）。
	scopeCtx := dbclient.ExplicitTenantContext(context.Background(), "t1")
	for _, id := range []string{"cred-old", "cred-new"} {
		var cred model.ServiceAccountCredentialEntity
		require.NoError(t, env.db.WithContext(scopeCtx).Where("id = ?", id).First(&cred).Error)
		require.NotNil(t, cred.LastUsedAt, "%s last_used_at 应已更新", id)
		assert.WithinDuration(t, time.Now(), *cred.LastUsedAt, time.Minute)
	}

	// 撤销旧的：旧凭据 401 invalid_client，新凭据继续 200。
	now := time.Now()
	require.NoError(t, env.db.WithContext(scopeCtx).Model(&model.ServiceAccountCredentialEntity{}).
		Where("id = ?", "cred-old").Update("revoked_at", &now).Error)
	wOld = env.doToken(formFor("old-secret-value"))
	assert.Equal(t, http.StatusUnauthorized, wOld.Code)
	assertOAuthErrorBody(t, wOld, http.StatusUnauthorized, "invalid_client", "client authentication failed")
	wNew = env.doToken(formFor("new-secret-value"))
	assert.Equal(t, http.StatusOK, wNew.Code, wNew.Body.String())

	// 过期凭据被拒 → 401 invalid_client。
	env.seedClientSecretCredential("cred-expired", "t1", "sa-a7", "expired-secret-value", time.Now().Add(-time.Hour))
	wExpired := env.doToken(formFor("expired-secret-value"))
	assert.Equal(t, http.StatusUnauthorized, wExpired.Code)
	assertOAuthErrorBody(t, wExpired, http.StatusUnauthorized, "invalid_client", "client authentication failed")
}

// TestServiceAccountToken_LegacyAPIKeyEntries_A8 覆盖 A8 的三种旧入口回归（终态应全部 401）：
//  1. 只带 x-api-key 头 → OIDCAuth 不认该头 → 401；
//  2. Authorization: Bearer <原始 API Key> → 验签失败 → 401；
//  3. client_id == client_secret == 旧 API Key 的 client_credentials → 401 invalid_client。
//
// 旧 API Key 已是随机遗留值（无模型/无入口），这里只验证「不再作为认证入口」。
func TestServiceAccountToken_LegacyAPIKeyEntries_A8(t *testing.T) {
	env := newSATokenEnv(t)
	engine := newAuthBoundaryEngine(t, env)
	legacyRaw := "ak_legacy_raw_api_key_value"

	// 1) 只带 x-api-key 头 → 401（需被无视，不能认证通过）。
	req := httptest.NewRequest(http.MethodGet, "/v1/auth/me", nil)
	req.Header.Set("x-api-key", legacyRaw)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code, "x-api-key 头不再是认证入口: %s", w.Body.String())

	// 2) Authorization: Bearer <原始 API Key> → 401（不是 JWT，验签失败）。
	w = doAuthRequest(engine, http.MethodGet, "/v1/auth/me", legacyRaw)
	assert.Equal(t, http.StatusUnauthorized, w.Code, "Bearer 原始 API Key 不再是认证入口: %s", w.Body.String())

	// 3) client_id == client_secret == 旧 API Key 的 client_credentials → 401 invalid_client。
	w = env.doToken(url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {legacyRaw},
		"client_secret": {legacyRaw},
		"resource":      {"rpapi"},
	})
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")

	// application_client 不再接受 client_credentials grant：普通 OIDC 客户端 code 走该 grant 同样 401。
	w = env.doToken(url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"console_web"},
		"client_secret": {"old-application-client-secret"},
		"resource":      {"rpapi"},
	})
	assert.Equal(t, http.StatusUnauthorized, w.Code, "application_client 不得再走 client_credentials: %s", w.Body.String())
}

// TestServiceAccountToken_LogsCarryRequestIDAndReason_A14 断言 A14 的日志侧：
// 同一 request_id 的失败日志里有内部 error_reason，而响应 error_description 只给固定文案、不泄漏内部原因。
func TestServiceAccountToken_LogsCarryRequestIDAndReason_A14(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-1", "res-rpapi", "directory.read")

	// 在 OIDC 路由前给 gin 上下文设置 requestID（生产由请求横切字段中间件设置）。
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(ctx *gin.Context) {
		ctx.Set(gcontext.KeyRequestID, "req-a14-log-001")
		ctx.Next()
	})
	InitOIDC(engine.Group("/"), env.ctr)

	// 捕获 glog 输出到临时文件。
	oldCfg := glog.CloneLogConfig(glog.GetLoggerConfig())
	dir := t.TempDir()
	require.NoError(t, glog.InitLogger(&glog.LogConfig{
		Service:    "auth-a14-log",
		Module:     "test",
		Level:      glog.DebugLevel,
		LoggerType: glog.LoggerTypeZap,
		Writers:    []glog.WriterConfig{{Type: glog.WriterFile, Dir: dir}},
	}))
	t.Cleanup(func() { _ = glog.InitLogger(oldCfg) })

	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"sa_sa-user-1"},
		"client_secret": {"definitely-wrong-secret"},
		"resource":      {"rpapi"},
	}
	req := httptest.NewRequest(http.MethodPost, "/oidc/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
	require.NoError(t, glog.Close())

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var logText strings.Builder
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		require.NoError(t, readErr)
		logText.Write(data)
	}
	logs := logText.String()
	assert.Contains(t, logs, "request_id=req-a14-log-001", "同一 request_id 必须出现在失败日志")
	assert.Contains(t, logs, "error_reason=bad_secret", "内部 reason 必须出现在日志")
	assert.Contains(t, logs, "outcome=invalid_client")

	// 响应只有固定 error_description（不泄漏内部 reason）。
	body := w.Body.String()
	assert.NotContains(t, body, "bad_secret")
	assert.NotContains(t, body, "credential")
	assert.NotContains(t, body, "request_id")
}

// TestManagementPlaneIsStillBusinessEnvelope_A14 断言 A14 的管理面一侧：
// 管理面（租户端服务账号凭据接口）仍是统一业务信封（HTTP 200 + pkg/code 的
// code/requestID/msg/data 四字段），而不是 OAuth token 端点的 error/error_description 形状。
func TestManagementPlaneIsStillBusinessEnvelope_A14(t *testing.T) {
	env := newSATokenEnv(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	rg := engine.Group("/v1/tenant")
	dbGetter := func(ctx context.Context) *gorm.DB { return env.db.WithContext(ctx) }
	tadminrouter.Registry["machine-user"](rg, dbGetter)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/tenant/machine-users/no-such-sa/credentials", nil)
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "管理面应 HTTP 200 业务信封: %s", w.Body.String())
	body := jsonBody(t, w)
	for _, k := range []string{"code", "requestID", "msg", "data"} {
		_, ok := body[k]
		assert.True(t, ok, "业务信封缺字段 %s: %s", k, w.Body.String())
	}
	_, hasCode := body["code"].(float64)
	assert.True(t, hasCode)
	assert.NotEqual(t, float64(0), body["code"], "未授权应返回非 0 pkg/code 业务错误码")
	_, hasError := body["error"]
	assert.False(t, hasError, "管理面不得是 OAuth 的 error/error_description 形状")
	_, hasErrorDesc := body["error_description"]
	assert.False(t, hasErrorDesc)
}
