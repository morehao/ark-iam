package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// oauthGrantHTTPVerifier 是 contract.Verifier 桩：返回固定 Identity，走真实 OIDCAuth
// 中间件（由中间件写租户作用域 / user / person / client）。
type oauthGrantHTTPVerifier struct {
	ident *contract.Identity
}

func (v oauthGrantHTTPVerifier) Verify(context.Context, string) (*contract.Identity, error) {
	return v.ident, nil
}

type oauthGrantHTTPEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func seedOAuthGrantHTTPDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.SetupSQLite(t, model.AllEntities()...)
}

func newOAuthGrantHTTPEngine(t *testing.T, ident *contract.Identity) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	grp := engine.Group("/v1/auth")
	grp.Use(middleware.OIDCAuth(middleware.WithVerifier(oauthGrantHTTPVerifier{ident: ident})))
	InitOAuthGrant(grp, dbclient.IamDB)
	return engine
}

func doOAuthGrantHTTP(t *testing.T, engine *gin.Engine, method, path, body string, withAuth bool) (int, oauthGrantHTTPEnvelope) {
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
	var env oauthGrantHTTPEnvelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return w.Code, env
}

func TestOAuthGrantPersonalRoutesHTTPAuthAndIDOR(t *testing.T) {
	db := seedOAuthGrantHTTPDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.TenantEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t-auth-1"}}, Code: "t-auth-1", Name: "晨星科技", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive}).Error)
	require.NoError(t, db.Create(&model.TenantEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t-auth-2"}}, Code: "t-auth-2", Name: "星河物流", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive}).Error)
	res := &model.APIResourceEntity{Audience: "https://auth1.example.com/mcp", Name: "Auth MCP", ResourceKind: model.APIResourceKindMCP, OwnerTenantID: "t-auth-1", Status: model.APIResourceStatusEnable, VerificationStatus: model.APIResourceVerificationStatusVerified}
	require.NoError(t, db.Create(res).Error)
	p1 := &model.PersonEntity{Name: "Alice", Username: model.StrPtr("alice")}
	require.NoError(t, db.Create(p1).Error)
	p2 := &model.PersonEntity{Name: "Bob", Username: model.StrPtr("bob")}
	require.NoError(t, db.Create(p2).Error)
	require.NoError(t, db.Create(&model.ApplicationClientEntity{TenantID: "t-auth-1", Code: "mcp_client", Issuer: "https://iam.example.com/oidc", Name: "Orders Client"}).Error)

	mkGrant := func(tenantID string, personID, memberID string) *model.OAuthGrantEntity {
		g := &model.OAuthGrantEntity{Issuer: "https://iam.example.com/oidc", ClientID: "mcp_client", ClientKind: model.OAuthClientKindRegistered, PersonID: personID, TenantID: tenantID, TenantMemberID: memberID, ResourceID: res.ID, Scopes: model.ScopeList{"orders:read"}, Status: model.OAuthGrantStatusActive, Version: 1}
		require.NoError(t, db.Create(g).Error)
		return g
	}
	g1 := mkGrant("t-auth-1", p1.ID, "u-1")
	g2 := mkGrant("t-auth-2", p1.ID, "u-2")
	g3 := mkGrant("t-auth-1", p2.ID, "u-3")
	exp := time.Now().Add(time.Hour)
	require.NoError(t, db.Create(&model.OAuthGrantRequestEntity{GrantID: g1.ID, RequestID: "http-req-1", TenantID: "t-auth-1"}).Error)
	require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{TokenHash: "http-tok-1", RequestID: "http-req-1", GrantID: g1.ID, ExpiresAt: exp}).Error)
	require.NoError(t, db.Create(&model.OAuthAccessTokenEntity{Signature: "http-sig-1", RequestID: "http-req-1", GrantID: g1.ID, ExpiresAt: exp}).Error)

	identP1 := &contract.Identity{PersonID: p1.ID, TenantID: "t-auth-1", UserID: "u-1", ClientID: "auth_web", TokenProfile: contract.TokenProfileLegacy}
	engine := newOAuthGrantHTTPEngine(t, identP1)

	// 缺令牌 → 真实 OIDCAuth 401。
	if status, _ := doOAuthGrantHTTP(t, engine, http.MethodGet, "/v1/auth/me/oauth-grants", "", false); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", status)
	}

	// 我的授权：跨租户列出当前 person 的 2 条（g1、g2），不含其他人的 g3。
	status, env := doOAuthGrantHTTP(t, engine, http.MethodGet, "/v1/auth/me/oauth-grants", "", true)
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
	require.EqualValues(t, 2, list.Total)
	for _, it := range list.List {
		require.NotEqual(t, g3.ID, it.GrantID)
	}

	// 按租户筛选 query 生效。
	_, env = doOAuthGrantHTTP(t, engine, http.MethodGet, "/v1/auth/me/oauth-grants?tenantID=t-auth-2", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	require.NoError(t, json.Unmarshal(env.Data, &list))
	require.EqualValues(t, 1, list.Total)
	require.Equal(t, g2.ID, list.List[0].GrantID)

	// 他人 grant：详情/撤销一律 NotExist（IDOR），且未改动。
	notExist := code.GetError(code.OAuthGrantNotExistError).GetCode()
	_, env = doOAuthGrantHTTP(t, engine, http.MethodGet, "/v1/auth/me/oauth-grants/"+g3.ID, "", true)
	require.Equal(t, notExist, env.Code)
	_, env = doOAuthGrantHTTP(t, engine, http.MethodPost, "/v1/auth/me/oauth-grants/"+g3.ID+"/revoke", "", true)
	require.Equal(t, notExist, env.Code)
	var still model.OAuthGrantEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("id = ?", g3.ID).Take(&still).Error)
	require.Equal(t, model.OAuthGrantStatusActive, still.Status)

	// 本人授权详情带 requestIDs。
	_, env = doOAuthGrantHTTP(t, engine, http.MethodGet, "/v1/auth/me/oauth-grants/"+g1.ID, "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	var detail struct {
		GrantID    string   `json:"grantID"`
		RequestIDs []string `json:"requestIDs"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	require.Equal(t, g1.ID, detail.GrantID)
	require.Equal(t, []string{"http-req-1"}, detail.RequestIDs)

	// 本人撤销 g1：刷新族失效、access 删除、version+1；g2 仍 active。
	_, env = doOAuthGrantHTTP(t, engine, http.MethodPost, "/v1/auth/me/oauth-grants/"+g1.ID+"/revoke", "", true)
	require.Equal(t, 0, env.Code, env.Msg)
	var revokeResp struct {
		RevokedGrants        int64 `json:"revokedGrants"`
		RevokedRefreshTokens int64 `json:"revokedRefreshTokens"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &revokeResp))
	require.EqualValues(t, 1, revokeResp.RevokedGrants)
	require.EqualValues(t, 1, revokeResp.RevokedRefreshTokens)
	still = model.OAuthGrantEntity{}
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("id = ?", g1.ID).Take(&still).Error)
	require.Equal(t, model.OAuthGrantStatusRevoked, still.Status)
	require.Equal(t, 2, still.Version)
	require.Equal(t, model.OAuthGrantRevokedByUser, still.RevokedBy)
	g2After := model.OAuthGrantEntity{}
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("id = ?", g2.ID).Take(&g2After).Error)
	require.Equal(t, model.OAuthGrantStatusActive, g2After.Status, "撤销租户 A 的授权不得影响租户 B")
	require.Equal(t, 1, g2After.Version)
	var audit model.AuditLogEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("action = ? AND target_id = ?", model.AuditActionOAuthGrantRevoke, g1.ID).Take(&audit).Error)
	require.Contains(t, audit.Detail, `"revokedBy":"user"`)
}

// 额外确认：使用同一 OIDCAuth 中间件的另一自然人（p2）无法看到/撤销 p1 的 grant。
func TestOAuthGrantPersonalRoutesHTTPIDORCrossPerson(t *testing.T) {
	db := seedOAuthGrantHTTPDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.APIResourceEntity{Audience: "https://auth2.example.com/mcp", Name: "Auth MCP 2", ResourceKind: model.APIResourceKindMCP, OwnerTenantID: "t-auth-1", Status: model.APIResourceStatusEnable, VerificationStatus: model.APIResourceVerificationStatusVerified}).Error)
	var res model.APIResourceEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("audience = ?", "https://auth2.example.com/mcp").Take(&res).Error)
	p1 := &model.PersonEntity{Name: "Alice"}
	require.NoError(t, db.Create(p1).Error)
	p2 := &model.PersonEntity{Name: "Bob"}
	require.NoError(t, db.Create(p2).Error)
	g := &model.OAuthGrantEntity{Issuer: "https://iam.example.com/oidc", ClientID: "mcp_client", ClientKind: model.OAuthClientKindRegistered, PersonID: p1.ID, TenantID: "t-auth-1", TenantMemberID: "u-1", ResourceID: res.ID, Scopes: model.ScopeList{"orders:read"}, Status: model.OAuthGrantStatusActive, Version: 1}
	require.NoError(t, db.Create(g).Error)

	identP2 := &contract.Identity{PersonID: p2.ID, TenantID: "t-auth-1", UserID: "u-2", ClientID: "auth_web", TokenProfile: contract.TokenProfileLegacy}
	engine := newOAuthGrantHTTPEngine(t, identP2)
	listStatus, env := doOAuthGrantHTTP(t, engine, http.MethodGet, "/v1/auth/me/oauth-grants", "", true)
	require.Equal(t, http.StatusOK, listStatus)
	require.Equal(t, 0, env.Code, env.Msg)
	var list struct {
		Total int64 `json:"total"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &list))
	require.EqualValues(t, 0, list.Total, "other person must not see p1 grants")
	_, env = doOAuthGrantHTTP(t, engine, http.MethodPost, "/v1/auth/me/oauth-grants/"+g.ID+"/revoke", "", true)
	require.Equal(t, code.GetError(code.OAuthGrantNotExistError).GetCode(), env.Code)
	still := model.OAuthGrantEntity{}
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("id = ?", g.ID).Take(&still).Error)
	require.Equal(t, model.OAuthGrantStatusActive, still.Status)
}
