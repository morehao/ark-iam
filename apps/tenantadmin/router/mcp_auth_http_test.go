package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	tenanttestutil "github.com/morehao/ark-iam/apps/tenantadmin/testutil"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// mcpAuthHTTPVerifier 是 contract.Verifier 的测试桩：返回固定 Identity，模拟真实
// OIDCAuth 验签成功后的上下文写入（租户作用域、user/person/client）。
type mcpAuthHTTPVerifier struct {
	ident *contract.Identity
}

func (v mcpAuthHTTPVerifier) Verify(context.Context, string) (*contract.Identity, error) {
	return v.ident, nil
}

type httpEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func seedHTTPTenantAdmin(t *testing.T, db *gorm.DB, tenantID, userID string) {
	t.Helper()
	roleID := "http-role-" + tenantID + "-" + userID
	require.NoError(t, db.Create(&model.RoleEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: roleID}},
		TenantID:   tenantID, AppID: "app-http", Name: "admin", Source: model.RoleSourceCustom,
		AdminType: model.SysAdminTypeAdmin,
	}).Error)
	require.NoError(t, db.Create(&model.UserRoleEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "http-ur-" + tenantID + "-" + userID}},
		TenantID:   tenantID, UserID: userID, RoleID: roleID,
	}).Error)
}

func newMCPAuthHTTPEngine(t *testing.T, ident *contract.Identity) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	grp := engine.Group("/v1/tenant")
	grp.Use(middleware.OIDCAuth(middleware.WithVerifier(mcpAuthHTTPVerifier{ident: ident})))
	// 走真实挂载路径（applicationRouter 内调用 mcpAuthRouter），验证不与其他路由冲突。
	applicationRouter(grp, dbclient.IamDB)
	return engine
}

func doMCPAuthHTTP(t *testing.T, engine *gin.Engine, method, path, body string, withAuth bool) (int, httpEnvelope) {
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
	var env httpEnvelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return w.Code, env
}

func TestMCPAuthTenantRoutesHTTPAuthAndIDOR(t *testing.T) {
	db := tenanttestutil.SetupSQLite(t, model.AllEntities()...)
	tenantID, otherTenantID := "t-http-1", "t-http-2"
	adminID, otherAdminID := "admin-http-1", "admin-http-2"
	seedHTTPTenantAdmin(t, db, tenantID, adminID)
	seedHTTPTenantAdmin(t, db, otherTenantID, otherAdminID)

	require.NoError(t, db.Create(&model.TenantEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: tenantID}}, Code: "http-1", Name: "晨星科技", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive}).Error)
	require.NoError(t, db.Create(&model.TenantEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: otherTenantID}}, Code: "http-2", Name: "星河物流", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive}).Error)
	res := &model.APIResourceEntity{Audience: "https://http1.example.com/mcp", Name: "HTTP MCP", ResourceKind: model.APIResourceKindMCP, OwnerTenantID: tenantID, Status: model.APIResourceStatusEnable, VerificationStatus: model.APIResourceVerificationStatusVerified}
	require.NoError(t, db.Create(res).Error)
	g1 := &model.OAuthGrantEntity{Issuer: "https://iam.example.com/oidc", ClientID: "mcp_client", ClientKind: model.OAuthClientKindRegistered, PersonID: "person-http-1", TenantID: tenantID, TenantMemberID: adminID, ResourceID: res.ID, Scopes: model.ScopeList{"orders:read"}, Status: model.OAuthGrantStatusActive, Version: 1}
	require.NoError(t, db.Create(g1).Error)
	g2 := &model.OAuthGrantEntity{Issuer: "https://iam.example.com/oidc", ClientID: "mcp_client", ClientKind: model.OAuthClientKindRegistered, PersonID: "person-http-1", TenantID: otherTenantID, TenantMemberID: otherAdminID, ResourceID: res.ID, Scopes: model.ScopeList{"orders:read"}, Status: model.OAuthGrantStatusActive, Version: 1}
	require.NoError(t, db.Create(g2).Error)
	exp := time.Now().Add(time.Hour)
	require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{TokenHash: "http-tok-g1", RequestID: "http-req-g1", GrantID: g1.ID, ExpiresAt: exp}).Error)
	require.NoError(t, db.Create(&model.OAuthAccessTokenEntity{Signature: "http-sig-g1", RequestID: "http-req-g1", GrantID: g1.ID, ExpiresAt: exp}).Error)

	ident := &contract.Identity{
		PersonID: "person-http-1", TenantID: tenantID, UserID: adminID,
		ClientID: "tenant_admin_web", TokenProfile: contract.TokenProfileLegacy,
	}
	engine := newMCPAuthHTTPEngine(t, ident)

	// 未带令牌 → 真实 OIDCAuth 中间件 401，业务 handler 不执行。
	if status, _ := doMCPAuthHTTP(t, engine, http.MethodGet, "/v1/tenant/oauth-grants", "", false); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", status)
	}

	// 列表：只返回当前租户 g1（不泄漏 g2）。
	status, env := doMCPAuthHTTP(t, engine, http.MethodGet, "/v1/tenant/oauth-grants", "", true)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, 0, env.Code, env.Msg)
	var list struct {
		List []struct {
			GrantID  string `json:"grantID"`
			TenantID string `json:"tenantID"`
		} `json:"list"`
		Total int64 `json:"total"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &list))
	require.EqualValues(t, 1, list.Total)
	require.Len(t, list.List, 1)
	require.Equal(t, g1.ID, list.List[0].GrantID)
	require.Equal(t, tenantID, list.List[0].TenantID)

	// 跨租户 IDOR：详情/撤销他租户 grant → 业务错误 NotExist（HTTP 200 + 非 0 code）。
	notExist := code.GetError(code.OAuthGrantNotExistError).GetCode()
	_, env = doMCPAuthHTTP(t, engine, http.MethodGet, "/v1/tenant/oauth-grants/"+g2.ID, "", true)
	require.Equal(t, notExist, env.Code)
	_, env = doMCPAuthHTTP(t, engine, http.MethodPost, "/v1/tenant/oauth-grants/"+g2.ID+"/revoke", "", true)
	require.Equal(t, notExist, env.Code)
	var still model.OAuthGrantEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("id = ?", g2.ID).Take(&still).Error)
	require.Equal(t, model.OAuthGrantStatusActive, still.Status, "IDOR revoke must not change other tenant grant")
	require.Equal(t, 1, still.Version)

	// 撤销本租户 g1：HTTP 成功 + 计数，库内 revoked/version+1/刷新族失效/access 删除。
	_, env = doMCPAuthHTTP(t, engine, http.MethodPost, "/v1/tenant/oauth-grants/"+g1.ID+"/revoke", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	var revokeResp struct {
		RevokedGrants        int64 `json:"revokedGrants"`
		RevokedRefreshTokens int64 `json:"revokedRefreshTokens"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &revokeResp))
	require.EqualValues(t, 1, revokeResp.RevokedGrants)
	require.EqualValues(t, 1, revokeResp.RevokedRefreshTokens)
	still = model.OAuthGrantEntity{}
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("id = ?", g1.ID).Take(&still).Error)
	require.Equal(t, model.OAuthGrantStatusRevoked, still.Status)
	require.Equal(t, 2, still.Version)
	require.Equal(t, model.OAuthGrantRevokedByTenant, still.RevokedBy)

	// 按资源整体撤销路由（静态段优先于 :grantID）可达：g1 已撤销 → 0 命中，不报 404/参数错误。
	_, env = doMCPAuthHTTP(t, engine, http.MethodPost, "/v1/tenant/oauth-grants/revoke-by-resource", fmt.Sprintf(`{"resourceID":%q}`, res.ID), true)
	require.Equal(t, 0, env.Code, env.Msg)

	// 非管理员（无 admin_type=admin 角色）：真实中间件注入身份后 service 层拒绝。
	nonAdmin := &contract.Identity{PersonID: "person-http-1", TenantID: tenantID, UserID: "nonadmin-http-1", ClientID: "tenant_admin_web", TokenProfile: contract.TokenProfileLegacy}
	nonAdminEngine := newMCPAuthHTTPEngine(t, nonAdmin)
	_, env = doMCPAuthHTTP(t, nonAdminEngine, http.MethodGet, "/v1/tenant/oauth-grants", "", true)
	require.Equal(t, code.GetError(code.UserSystemAdminRequiredError).GetCode(), env.Code)

	// 自有资源路由已挂载：GET /tenant/mcp-resources 返回 200/0（管理员）。
	_, env = doMCPAuthHTTP(t, engine, http.MethodGet, "/v1/tenant/mcp-resources", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
}
