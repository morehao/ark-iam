package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	platformtestutil "github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
)

type mcpAuthPlatformHTTPVerifier struct {
	ident *contract.Identity
}

func (v mcpAuthPlatformHTTPVerifier) Verify(context.Context, string) (*contract.Identity, error) {
	return v.ident, nil
}

type platformHTTPEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func newMCPAuthPlatformHTTPEngine(t *testing.T, ident *contract.Identity) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	grp := engine.Group("/v1/platform")
	grp.Use(middleware.OIDCAuth(middleware.WithVerifier(mcpAuthPlatformHTTPVerifier{ident: ident})))
	// 走真实挂载路径（applicationRouter 内同时注册既有 api-resources 路由与 mcpAuthRouter），
	// 验证 /api-resources/:apiResourceID 与 /:apiResourceID/scopes 不冲突。
	applicationRouter(grp, dbclient.IamDB)
	return engine
}

func doPlatformMCPHTTP(t *testing.T, engine *gin.Engine, method, path, body string, withAuth bool) (int, platformHTTPEnvelope) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if withAuth {
		req.Header.Set("Authorization", "Bearer test-token")
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	var env platformHTTPEnvelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return w.Code, env
}

func TestMCPAuthPlatformRoutesHTTPAuth(t *testing.T) {
	db := platformtestutil.SetupSQLite(t, model.AllEntities()...)
	require.NoError(t, db.Create(&model.TenantEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "tp"}}, Code: "tp", Name: "平台运营", Type: model.TenantTypePlatform, Status: model.TenantStatusActive}).Error)
	res := &model.APIResourceEntity{Audience: "https://platform-http.example.com/mcp", Name: "Platform HTTP MCP", ResourceKind: model.APIResourceKindMCP, OwnerTenantID: "tp", Status: model.APIResourceStatusEnable, VerificationStatus: model.APIResourceVerificationStatusVerified}
	require.NoError(t, db.Create(res).Error)

	ident := &contract.Identity{PersonID: "pp", TenantID: "tp", UserID: "pu", ClientID: "platform_admin_web", TokenProfile: contract.TokenProfileLegacy}
	engine := newMCPAuthPlatformHTTPEngine(t, ident)

	// 缺令牌 → 真实 OIDCAuth 401。
	if status, _ := doPlatformMCPHTTP(t, engine, http.MethodGet, "/v1/platform/oauth-trust-domains", "", false); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", status)
	}

	// 信任域：列表空 → 创建 → 列表可见；审计列表含该管理动作（admin / platform_admin）。
	_, env := doPlatformMCPHTTP(t, engine, http.MethodGet, "/v1/platform/oauth-trust-domains", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	_, env = doPlatformMCPHTTP(t, engine, http.MethodPost, "/v1/platform/oauth-trust-domains", `{"domain":"*.example.com","purpose":"cimd","note":"http test"}`, true)
	require.Equal(t, 0, env.Code, env.Msg)
	var createResp struct {
		TrustDomainID string `json:"trustDomainID"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &createResp))
	require.NotEmpty(t, createResp.TrustDomainID)
	_, env = doPlatformMCPHTTP(t, engine, http.MethodGet, "/v1/platform/oauth-trust-domains?keyword=example", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	var listResp struct {
		Total int64 `json:"total"`
		List  []struct {
			Domain string `json:"domain"`
		} `json:"list"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &listResp))
	require.EqualValues(t, 1, listResp.Total)
	require.Equal(t, "*.example.com", listResp.List[0].Domain)

	// 配额。
	_, env = doPlatformMCPHTTP(t, engine, http.MethodGet, "/v1/platform/oauth-quota", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	var quota struct {
		MaxResourcesPerTenant int `json:"maxResourcesPerTenant"`
		MaxScopesPerResource  int `json:"maxScopesPerResource"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &quota))
	require.Equal(t, 200, quota.MaxResourcesPerTenant)
	require.Equal(t, 32, quota.MaxScopesPerResource)

	// 平台兜底撤销空条件 → 业务错误「至少一个条件」。
	_, env = doPlatformMCPHTTP(t, engine, http.MethodPost, "/v1/platform/oauth-grants/revoke", `{}`, true)
	require.Equal(t, code.GetError(code.OAuthGrantRevokeConditionRequiredError).GetCode(), env.Code)

	// 授权审计：trust domain create 被记录为 admin / platform_admin / tenantName 平台。
	_, env = doPlatformMCPHTTP(t, engine, http.MethodGet, "/v1/platform/oauth-audit-logs", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	var auditResp struct {
		Total int64 `json:"total"`
		List  []struct {
			ActionType string `json:"actionType"`
			ActorRole  string `json:"actorRole"`
			TenantName string `json:"tenantName"`
			Target     string `json:"target"`
		} `json:"list"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &auditResp))
	require.GreaterOrEqual(t, auditResp.Total, int64(1))
	found := false
	for _, it := range auditResp.List {
		if it.ActionType == "admin" && it.ActorRole == "platform_admin" && it.TenantName == "平台" && strings.Contains(it.Target, "*.example.com") {
			found = true
		}
	}
	require.True(t, found, "trust domain audit item not found: %+v", auditResp.List)

	// 平台 API 资源 scope 路由：与既有 /api-resources/:apiResourceID 共用 wildcard 名，不冲突；可列/可建。
	_, env = doPlatformMCPHTTP(t, engine, http.MethodGet, "/v1/platform/api-resources", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	_, env = doPlatformMCPHTTP(t, engine, http.MethodGet, fmt.Sprintf("/v1/platform/api-resources/%s/scopes", res.ID), "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	_, env = doPlatformMCPHTTP(t, engine, http.MethodPost, fmt.Sprintf("/v1/platform/api-resources/%s/scopes", res.ID), `{"code":"orders:read","name":"读取订单"}`, true)
	require.Equal(t, 0, env.Code, env.Msg)
	var scopeResp struct {
		ScopeID string `json:"scopeID"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &scopeResp))
	require.NotEmpty(t, scopeResp.ScopeID)
	_, env = doPlatformMCPHTTP(t, engine, http.MethodGet, fmt.Sprintf("/v1/platform/api-resources/%s/scopes", res.ID), "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	var scopeList struct {
		Total int64 `json:"total"`
		List  []struct {
			Code string `json:"code"`
		} `json:"list"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &scopeList))
	require.EqualValues(t, 1, scopeList.Total)
	require.Equal(t, "orders:read", scopeList.List[0].Code)
}
