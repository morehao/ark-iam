package router

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// seedMCPResource 建一个 mcp 资源（默认 enabled + verified + app-bound + owner tenant）。
func (e *saTokenEnv) seedMCPResource(id, audience, appID, ownerTenantID string, verified bool) {
	e.t.Helper()
	vs := model.APIResourceVerificationStatusPending
	if verified {
		vs = model.APIResourceVerificationStatusVerified
	}
	if err := e.db.Create(&model.APIResourceEntity{
		BaseEntity:         gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		AppID:              appID,
		Audience:           audience,
		Name:               "mcp-" + id,
		Status:             model.APIResourceStatusEnable,
		ResourceKind:       model.APIResourceKindMCP,
		OwnerTenantID:      ownerTenantID,
		VerificationStatus: vs,
	}).Error; err != nil {
		e.t.Fatalf("seed mcp resource: %v", err)
	}
}

func (e *saTokenEnv) seedMCPResourceScope(tenantID, resourceID, code string) {
	e.t.Helper()
	if err := e.db.Create(&model.APIResourceScopeEntity{
		TenantID: tenantID, ResourceID: resourceID, Code: code, Name: code,
		Status: model.APIResourceScopeStatusEnable,
	}).Error; err != nil {
		e.t.Fatalf("seed mcp resource scope: %v", err)
	}
}

func (e *saTokenEnv) seedTenantAPIResource(tenantID, resourceID string, status model.TenantAPIResourceStatus) {
	e.t.Helper()
	if err := e.db.Create(&model.TenantAPIResourceEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "tar-" + tenantID + "-" + resourceID}},
		TenantID:   tenantID, ResourceID: resourceID, Status: status,
	}).Error; err != nil {
		e.t.Fatalf("seed tenant_api_resource: %v", err)
	}
}

// TestServiceAccountToken_MCPStrictAdmission_A4 覆盖服务账号 client_credentials 走共享
// oauthas.AdmitForServiceAccount 的 MCP 严格矩阵（M4）：全绿可签 resource_client_credentials
// token；缺 verified / 缺启用 scope 目录 / scope 未授（iam_service_account_scope）→ 拒。
func TestServiceAccountToken_MCPStrictAdmission_A4(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-1", "t1")
	env.seedClientSecretCredential("cred-1", "t1", "sa-user-1", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAppAccess("app-mcp", "t1", "sa-user-1")
	// 绑定应用必须是 tenant-owned（owner_tenant_id == 资源归属租户）。
	require.NoError(t, env.db.Model(&model.ApplicationEntity{}).Where("id = ?", "app-mcp").
		Update("owner_tenant_id", "t1").Error)
	env.seedMCPResource("res-mcp", "https://mcp.example.com/mcp", "app-mcp", "t1", true)
	env.seedMCPResourceScope("t1", "res-mcp", "orders:read")
	env.seedScope("t1", "sa-user-1", "res-mcp", "orders:read")

	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-user-1"},
		"client_secret": {"s3cret-value"}, "resource": {"https://mcp.example.com/mcp"}, "scope": {"orders:read"}}

	// 全绿：可签，且 token_profile=resource_client_credentials。
	w := env.doToken(form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeJWTMap(t, jsonBody(t, w)["access_token"].(string))
	assert.Equal(t, "resource_client_credentials", raw["token_profile"])
	_, hasTokenUsage := raw["token_usage"]
	assert.False(t, hasTokenUsage)

	// 未 verified → 不得签发（invalid_target）。
	require.NoError(t, env.db.Model(&model.APIResourceEntity{}).Where("id = ?", "res-mcp").
		Update("verification_status", model.APIResourceVerificationStatusPending).Error)
	w = env.doToken(form)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "invalid_target", jsonBody(t, w)["error"])
	require.NoError(t, env.db.Model(&model.APIResourceEntity{}).Where("id = ?", "res-mcp").
		Update("verification_status", model.APIResourceVerificationStatusVerified).Error)

	// 启用 scope 目录为空（关闭唯一 resource scope）→ 拒（invalid_scope）。
	scoped := env.db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1"))
	require.NoError(t, scoped.Model(&model.APIResourceScopeEntity{}).
		Where("resource_id = ?", "res-mcp").Update("status", model.APIResourceScopeStatusDisable).Error)
	w = env.doToken(form)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "invalid_scope", jsonBody(t, w)["error"])
	require.NoError(t, scoped.Model(&model.APIResourceScopeEntity{}).
		Where("resource_id = ?", "res-mcp").Update("status", model.APIResourceScopeStatusEnable).Error)

	// app 准入被撤销（user_application disable）→ 403 access_denied。
	require.NoError(t, scoped.Model(&model.UserApplicationEntity{}).
		Where("tenant_id = ? AND app_id = ?", "t1", "app-mcp").
		Update("status", model.UserApplicationStatusDisable).Error)
	w = env.doToken(form)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "access_denied", jsonBody(t, w)["error"])
}
