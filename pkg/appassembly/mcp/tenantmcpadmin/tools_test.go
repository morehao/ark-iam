package tenantmcpadmin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	dbgormsqlite "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"github.com/morehao/golib/dbaccess/gormdao"
)

const (
	adminTenant    = "t1"
	otherTenant    = "t2"
	adminUserID    = "admin-t1"
	nonAdminUserID = "member-t1"
	adminIssuer    = "https://iam.example.com/oidc"
)

func setupSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(dbgormsqlite.Open("sqlite://:memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(model.AllEntities()...))
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func dbGetter(db *gorm.DB) gormdao.DBGetter {
	return func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }
}

func testIdentity(tenantID, userID string, scopes ...string) *contract.Identity {
	return &contract.Identity{TenantID: tenantID, UserID: userID, PersonID: "person-caller", Scopes: scopes}
}

func findTool(t *testing.T, tools []mcp.Tool, name string) mcp.Tool {
	t.Helper()
	for _, tl := range tools {
		if tl.Name == name {
			return tl
		}
	}
	t.Fatalf("tool %q not found", name)
	return mcp.Tool{}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func seedAdminRole(t *testing.T, db *gorm.DB, tenantID, userID string) {
	t.Helper()
	roleID := "role-admin-" + tenantID + "-" + userID
	require.NoError(t, db.Create(&model.RoleEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: roleID}},
		TenantID:   tenantID, AppID: "app-admin", Name: "管理员",
		Source: model.RoleSourceBuiltin, AdminType: model.SysAdminTypeAdmin, CreatedBy: "seed",
	}).Error)
	require.NoError(t, db.Create(&model.UserRoleEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "ur-" + roleID}},
		TenantID:   tenantID, UserID: userID, RoleID: roleID, CreatedBy: "seed",
	}).Error)
}

type mcpAdminFixture struct {
	db                  *gorm.DB
	resource1           string
	resource2           string
	scope1              string
	scope2              string
	scope3              string
	grant1              string
	adminReadIdentity   *contract.Identity
	adminManageIdentity *contract.Identity
	adminAllIdentity    *contract.Identity
}

// seedMcpAdmin 播种 t1 的自有 MCP 资源 r1（2 个 scope + 1 条 grant）与 t2 的 r2（1 个 scope）。
func seedMcpAdmin(t *testing.T) mcpAdminFixture {
	t.Helper()
	db := setupSQLite(t)

	app := &model.ApplicationEntity{
		Code: "mcp_admin_app", Name: "管理应用", Source: model.AppSourceThirdParty,
		OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: adminTenant, Status: model.AppStatusEnable,
	}
	require.NoError(t, db.Create(app).Error)

	r1 := &model.APIResourceEntity{
		AppID: app.ID, Audience: "https://mcp-admin-r1.t1.example.test/mcp/v1/tenant-mcp-resource-admin",
		Name: "资源1", Status: model.APIResourceStatusEnable, ResourceKind: model.APIResourceKindMCP,
		OwnerTenantID: adminTenant, VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	r2 := &model.APIResourceEntity{
		AppID: app.ID, Audience: "https://mcp-admin-r2.t2.example.test/mcp/v1/tenant-mcp-resource-admin",
		Name: "别租户资源2", Status: model.APIResourceStatusEnable, ResourceKind: model.APIResourceKindMCP,
		OwnerTenantID: otherTenant, VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	require.NoError(t, db.Create(r1).Error)
	require.NoError(t, db.Create(r2).Error)

	s1 := &model.APIResourceScopeEntity{TenantID: adminTenant, ResourceID: r1.ID, Code: "orders:read", Name: "读取订单", Description: "读", Status: model.APIResourceScopeStatusEnable}
	s2 := &model.APIResourceScopeEntity{TenantID: adminTenant, ResourceID: r1.ID, Code: "orders:write", Name: "写订单", Description: "写", Status: model.APIResourceScopeStatusEnable}
	s3 := &model.APIResourceScopeEntity{TenantID: otherTenant, ResourceID: r2.ID, Code: "other:read", Name: "别租户 scope", Status: model.APIResourceScopeStatusEnable}
	require.NoError(t, db.Create(s1).Error)
	require.NoError(t, db.Create(s2).Error)
	require.NoError(t, db.Create(s3).Error)

	g := &model.OAuthGrantEntity{
		Issuer: adminIssuer, ClientID: "c1", ClientKind: model.OAuthClientKindRegistered,
		PersonID: "p1", TenantID: adminTenant, TenantMemberID: "m1", ResourceID: r1.ID,
		Scopes: model.ScopeList{"orders:read"}, Status: model.OAuthGrantStatusActive, Version: 1,
	}
	require.NoError(t, db.Create(g).Error)

	seedAdminRole(t, db, adminTenant, adminUserID)

	return mcpAdminFixture{
		db:                  db,
		resource1:           r1.ID,
		resource2:           r2.ID,
		scope1:              s1.ID,
		scope2:              s2.ID,
		scope3:              s3.ID,
		grant1:              g.ID,
		adminReadIdentity:   testIdentity(adminTenant, adminUserID, ScopeResourcesRead),
		adminManageIdentity: testIdentity(adminTenant, adminUserID, ScopeResourcesManage),
		adminAllIdentity:    testIdentity(adminTenant, adminUserID, ScopeResourcesRead, ScopeResourcesManage),
	}
}

// TestToolsMatchExternalList 断言 7 个工具名 / scope / resource 名与设计「MCP 对外清单（最终）」逐字一致。
func TestToolsMatchExternalList(t *testing.T) {
	tools := Tools(nil)
	require.Len(t, tools, 7)
	assert.Equal(t, "tenant-mcp-resource-admin", ResourceName)
	assert.Equal(t, "mcp_resources:read", ScopeResourcesRead)
	assert.Equal(t, "mcp_resources:manage", ScopeResourcesManage)

	want := map[string]string{
		"mcp_resources.list":         "mcp_resources:read",
		"mcp_resources.get":          "mcp_resources:read",
		"mcp_resources.list_scopes":  "mcp_resources:read",
		"mcp_resources.set_status":   "mcp_resources:manage",
		"mcp_resources.create_scope": "mcp_resources:manage",
		"mcp_resources.update_scope": "mcp_resources:manage",
		"mcp_resources.delete_scope": "mcp_resources:manage",
	}
	wantOrder := []string{
		"mcp_resources.list", "mcp_resources.get", "mcp_resources.list_scopes",
		"mcp_resources.set_status", "mcp_resources.create_scope", "mcp_resources.update_scope", "mcp_resources.delete_scope",
	}
	gotOrder := make([]string, 0, len(tools))
	for _, tl := range tools {
		gotOrder = append(gotOrder, tl.Name)
		assert.Equal(t, []string{want[tl.Name]}, tl.Scopes, tl.Name)
		assert.NotEmpty(t, tl.Description, tl.Name)
		require.NoError(t, tl.Validate(), tl.Name)
	}
	assert.Equal(t, wantOrder, gotOrder)
	require.NoError(t, mcp.Resource{Name: ResourceName, Tools: tools}.Validate())

	reg := mcp.NewRegistry()
	require.NoError(t, Register(reg, nil))
	assert.Equal(t, 7, reg.Len())
}

// TestMcpResourcesList 覆盖 mcp_resources.list 正常路径 + 租户隔离 + keyword 过滤。
func TestMcpResourcesList(t *testing.T) {
	fx := seedMcpAdmin(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesList)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesList, Identity: fx.adminReadIdentity, Arguments: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	resp, ok := res.(*dtotenant.McpResourceListResp)
	require.True(t, ok, "want *dtotenant.McpResourceListResp, got %T", res)
	require.EqualValues(t, 1, resp.Total)
	require.Len(t, resp.List, 1)
	assert.Equal(t, fx.resource1, resp.List[0].ResourceID)
	assert.Equal(t, "资源1", resp.List[0].Name)
	assert.Len(t, resp.List[0].Scopes, 2)

	res, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesList, Identity: fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"keyword": "资源1"}),
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, res.(*dtotenant.McpResourceListResp).Total)

	res, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesList, Identity: fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"keyword": "no-such"}),
	})
	require.NoError(t, err)
	assert.EqualValues(t, 0, res.(*dtotenant.McpResourceListResp).Total)
}

// TestMcpResourcesGet 覆盖 mcp_resources.get 正常 + 跨租户/不存在 111076 + 必填 111077。
func TestMcpResourcesGet(t *testing.T) {
	fx := seedMcpAdmin(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesGet)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesGet, Identity: fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.NoError(t, err)
	item, ok := res.(*dtotenant.McpResourceItem)
	require.True(t, ok, "want *dtotenant.McpResourceItem, got %T", res)
	assert.Equal(t, fx.resource1, item.ResourceID)
	assert.Equal(t, "资源1", item.Name)
	assert.Len(t, item.Scopes, 2)

	for _, id := range []string{fx.resource2, "does-not-exist"} {
		_, err := tl.Handler(context.Background(), &mcp.Call{
			Tool: ToolResourcesGet, Identity: fx.adminReadIdentity,
			Arguments: mustJSON(t, map[string]any{"resourceID": id}),
		})
		require.Error(t, err, id)
		assert.ErrorIs(t, err, code.GetError(code.OAuthResourceNotExistError), id)
	}
	_, err = tl.Handler(context.Background(), &mcp.Call{Tool: ToolResourcesGet, Identity: fx.adminReadIdentity, Arguments: json.RawMessage(`{}`)})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthResourceParamInvalidError))
}

// TestMcpResourcesListScopes 覆盖 mcp_resources.list_scopes 正常 + 跨租户 111076。
func TestMcpResourcesListScopes(t *testing.T) {
	fx := seedMcpAdmin(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesListScopes)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesListScopes, Identity: fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.NoError(t, err)
	resp, ok := res.(*dtotenant.McpScopeListResp)
	require.True(t, ok, "want *dtotenant.McpScopeListResp, got %T", res)
	require.EqualValues(t, 2, resp.Total)
	codes := []string{}
	for _, it := range resp.List {
		codes = append(codes, it.Code)
	}
	assert.Equal(t, []string{"orders:read", "orders:write"}, codes)

	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesListScopes, Identity: fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource2}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthResourceNotExistError))
}

// TestMcpResourcesSetStatus 覆盖 set_status 正常（enable→disable）/ 非法 status / 跨租户 111076。
func TestMcpResourcesSetStatus(t *testing.T) {
	fx := seedMcpAdmin(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesSetStatus)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesSetStatus, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1, "status": "disable"}),
	})
	require.NoError(t, err)
	assert.Nil(t, res)
	var got model.APIResourceEntity
	require.NoError(t, fx.db.WithContext(dbclient.CrossTenantContext(context.Background())).First(&got, "id = ?", fx.resource1).Error)
	assert.Equal(t, model.APIResourceStatusDisable, got.Status)

	// 重新 enable。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesSetStatus, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1, "status": "enable"}),
	})
	require.NoError(t, err)

	// 非法 status → service 既有 111077；缺 status → 包内 fail-closed 111077。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesSetStatus, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1, "status": "bogus"}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthResourceParamInvalidError))
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesSetStatus, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthResourceParamInvalidError))

	// 跨租户资源 → 111076。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesSetStatus, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource2, "status": "disable"}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthResourceNotExistError))
}

// TestMcpResourcesCreateScope 覆盖 create_scope 正常 + 重复 code 111026 + 跨租户 111076。
func TestMcpResourcesCreateScope(t *testing.T) {
	fx := seedMcpAdmin(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesCreateScope)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesCreateScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1, "code": "orders:admin", "name": "管理订单", "description": "d"}),
	})
	require.NoError(t, err)
	created, ok := res.(*dtotenant.McpScopeCreateResp)
	require.True(t, ok, "want *dtotenant.McpScopeCreateResp, got %T", res)
	assert.NotEmpty(t, created.ScopeID)

	list := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesListScopes)
	lres, err := list.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesListScopes, Identity: fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.NoError(t, err)
	assert.EqualValues(t, 3, lres.(*dtotenant.McpScopeListResp).Total)

	// 重复 code → 既有 111026。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesCreateScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1, "code": "orders:read"}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthScopeCodeConflictError))

	// 缺 code → 111025。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesCreateScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthScopeParamInvalidError))

	// 跨租户资源 → 111076。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesCreateScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource2, "code": "x:read"}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthResourceNotExistError))
}

// TestMcpResourcesUpdateScopeShrinksGrant 对 VM-10：update_scope(status=disable) → grant.version+1、
// scope 从 grant 移去；并覆盖必填/跨租户。
func TestMcpResourcesUpdateScopeShrinksGrant(t *testing.T) {
	fx := seedMcpAdmin(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesUpdateScope)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesUpdateScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1, "scopeID": fx.scope1, "status": "disable"}),
	})
	require.NoError(t, err)
	assert.Nil(t, res)

	var g model.OAuthGrantEntity
	require.NoError(t, fx.db.WithContext(dbclient.CrossTenantContext(context.Background())).First(&g, "id = ?", fx.grant1).Error)
	assert.Equal(t, 2, g.Version, "VM-10: scope 停用 → grant.version +1")
	assert.NotContains(t, []string(g.Scopes), "orders:read", "VM-10: scope 从 grant 移去")

	// 跨租户资源 → 111076；缺 scopeID → 111025。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesUpdateScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource2, "scopeID": fx.scope3, "status": "disable"}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthResourceNotExistError))
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesUpdateScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthScopeParamInvalidError))
}

// TestMcpResourcesDeleteScope 覆盖 delete_scope 正常 + 必填 + 跨租户。
func TestMcpResourcesDeleteScope(t *testing.T) {
	fx := seedMcpAdmin(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesDeleteScope)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesDeleteScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1, "scopeID": fx.scope2}),
	})
	require.NoError(t, err)
	assert.Nil(t, res)

	list := findTool(t, Tools(dbGetter(fx.db)), ToolResourcesListScopes)
	lres, err := list.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesListScopes, Identity: fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, lres.(*dtotenant.McpScopeListResp).Total)

	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesDeleteScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthScopeParamInvalidError))

	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool: ToolResourcesDeleteScope, Identity: fx.adminManageIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource2, "scopeID": fx.scope3}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthResourceNotExistError))
}

// TestNonAdminAllToolsGet100838 对应 VM-17：普通成员（无 admin_type=admin）带正确 scope 调任一
// tenant-mcp-resource-admin 工具 → 既有 svctenant service 的 100838（不是 scope 错）。
func TestNonAdminAllToolsGet100838(t *testing.T) {
	fx := seedMcpAdmin(t)
	tools := Tools(dbGetter(fx.db))
	nonAdmin := testIdentity(adminTenant, nonAdminUserID, ScopeResourcesRead, ScopeResourcesManage)
	cases := []struct {
		name string
		args json.RawMessage
	}{
		{ToolResourcesList, json.RawMessage(`{}`)},
		{ToolResourcesGet, mustJSON(t, map[string]any{"resourceID": fx.resource1})},
		{ToolResourcesListScopes, mustJSON(t, map[string]any{"resourceID": fx.resource1})},
		{ToolResourcesSetStatus, mustJSON(t, map[string]any{"resourceID": fx.resource1, "status": "enable"})},
		{ToolResourcesCreateScope, mustJSON(t, map[string]any{"resourceID": fx.resource1, "code": "x:read"})},
		{ToolResourcesUpdateScope, mustJSON(t, map[string]any{"resourceID": fx.resource1, "scopeID": fx.scope1, "status": "enable"})},
		{ToolResourcesDeleteScope, mustJSON(t, map[string]any{"resourceID": fx.resource1, "scopeID": fx.scope2})},
	}
	for _, c := range cases {
		_, err := findTool(t, tools, c.name).Handler(context.Background(), &mcp.Call{
			Tool: c.name, Identity: nonAdmin, Arguments: c.args,
		})
		require.Error(t, err, c.name)
		assert.ErrorIs(t, err, code.GetError(code.UserSystemAdminRequiredError), c.name)
		assert.Contains(t, err.Error(), "100838", c.name)
		assert.False(t, errors.Is(err, ErrInsufficientScope), c.name)
	}
}

// --- scope gate spy ---

type spyResourceSvc struct {
	pageCalls, detailCalls, updateStatusCalls int
}

func (s *spyResourceSvc) PageList(context.Context, *dtotenant.McpResourceListReq) (*dtotenant.McpResourceListResp, error) {
	s.pageCalls++
	return &dtotenant.McpResourceListResp{}, nil
}
func (s *spyResourceSvc) Detail(context.Context, *dtotenant.McpResourceDetailReq) (*dtotenant.McpResourceItem, error) {
	s.detailCalls++
	return &dtotenant.McpResourceItem{}, nil
}
func (s *spyResourceSvc) Create(context.Context, *dtotenant.McpResourceCreateReq) (*dtotenant.McpResourceCreateResp, error) {
	return &dtotenant.McpResourceCreateResp{}, nil
}
func (s *spyResourceSvc) Update(context.Context, *dtotenant.McpResourceUpdateReq) error { return nil }
func (s *spyResourceSvc) UpdateStatus(context.Context, *dtotenant.McpResourceStatusUpdateReq) error {
	s.updateStatusCalls++
	return nil
}
func (s *spyResourceSvc) Delete(context.Context, *dtotenant.McpResourceDeleteReq) error { return nil }

type spyScopeSvc struct {
	listCalls, createCalls, updateCalls, deleteCalls int
}

func (s *spyScopeSvc) List(context.Context, *dtotenant.McpScopeListReq) (*dtotenant.McpScopeListResp, error) {
	s.listCalls++
	return &dtotenant.McpScopeListResp{}, nil
}
func (s *spyScopeSvc) Create(context.Context, *dtotenant.McpScopeCreateReq) (*dtotenant.McpScopeCreateResp, error) {
	s.createCalls++
	return &dtotenant.McpScopeCreateResp{ScopeID: "s-1"}, nil
}
func (s *spyScopeSvc) Update(context.Context, *dtotenant.McpScopeUpdateReq) error {
	s.updateCalls++
	return nil
}
func (s *spyScopeSvc) Delete(context.Context, *dtotenant.McpScopeDeleteReq) error {
	s.deleteCalls++
	return nil
}

type adminToolCase struct {
	name  string
	scope string
	args  string
}

func adminToolCases() []adminToolCase {
	return []adminToolCase{
		{ToolResourcesList, ScopeResourcesRead, `{}`},
		{ToolResourcesGet, ScopeResourcesRead, `{"resourceID":"r-1"}`},
		{ToolResourcesListScopes, ScopeResourcesRead, `{"resourceID":"r-1"}`},
		{ToolResourcesSetStatus, ScopeResourcesManage, `{"resourceID":"r-1","status":"enable"}`},
		{ToolResourcesCreateScope, ScopeResourcesManage, `{"resourceID":"r-1","code":"c:read"}`},
		{ToolResourcesUpdateScope, ScopeResourcesManage, `{"resourceID":"r-1","scopeID":"s-1"}`},
		{ToolResourcesDeleteScope, ScopeResourcesManage, `{"resourceID":"r-1","scopeID":"s-1"}`},
	}
}

func otherAdminScope(scope string) string {
	if scope == ScopeResourcesRead {
		return ScopeResourcesManage
	}
	return ScopeResourcesRead
}

// TestHandlersEnforceResourceScope 断言 mcp_resources:read / mcp_resources:manage 分开：
// 缺 scope 或只有另一个 scope → ErrInsufficientScope 且绝不触达 service。
func TestHandlersEnforceResourceScope(t *testing.T) {
	res := &spyResourceSvc{}
	scope := &spyScopeSvc{}
	tools := ToolsWithServices(res, scope)
	for _, tc := range adminToolCases() {
		tl := findTool(t, tools, tc.name)
		for _, ident := range []*contract.Identity{
			testIdentity(adminTenant, adminUserID),
			testIdentity(adminTenant, adminUserID, otherAdminScope(tc.scope)),
		} {
			_, err := tl.Handler(context.Background(), &mcp.Call{
				Tool: tc.name, Identity: ident, Arguments: json.RawMessage(tc.args),
			})
			require.Error(t, err, tc.name)
			assert.ErrorIs(t, err, ErrInsufficientScope, tc.name)
		}
	}
	assert.Zero(t, res.pageCalls+res.detailCalls+res.updateStatusCalls+scope.listCalls+scope.createCalls+scope.updateCalls+scope.deleteCalls)

	for _, tc := range adminToolCases() {
		tl := findTool(t, tools, tc.name)
		_, err := tl.Handler(context.Background(), &mcp.Call{
			Tool: tc.name, Identity: testIdentity(adminTenant, adminUserID, tc.scope), Arguments: json.RawMessage(tc.args),
		})
		require.NoError(t, err, tc.name)
	}
	assert.Equal(t, 1, res.pageCalls)
	assert.Equal(t, 1, res.detailCalls)
	assert.Equal(t, 1, res.updateStatusCalls)
	assert.Equal(t, 1, scope.listCalls)
	assert.Equal(t, 1, scope.createCalls)
	assert.Equal(t, 1, scope.updateCalls)
	assert.Equal(t, 1, scope.deleteCalls)
}

// TestHandlersFailClosedWithoutIdentity 断言 Identity nil / TenantID 空 → fail-closed、不触达 service。
func TestHandlersFailClosedWithoutIdentity(t *testing.T) {
	res := &spyResourceSvc{}
	scope := &spyScopeSvc{}
	tools := ToolsWithServices(res, scope)
	for _, tc := range adminToolCases() {
		tl := findTool(t, tools, tc.name)
		_, err := tl.Handler(context.Background(), &mcp.Call{Identity: nil, Arguments: json.RawMessage(tc.args)})
		require.Error(t, err, tc.name)
		_, err = tl.Handler(context.Background(), nil)
		require.Error(t, err, tc.name)
		_, err = tl.Handler(context.Background(), &mcp.Call{
			Identity: &contract.Identity{Scopes: []string{tc.scope}}, Arguments: json.RawMessage(tc.args),
		})
		require.Error(t, err, tc.name)
	}
	assert.Zero(t, res.pageCalls+res.detailCalls+res.updateStatusCalls+scope.listCalls+scope.createCalls+scope.updateCalls+scope.deleteCalls)
}

// TestOperatorOfIdentity 断言 Identity → Operator 的字段口径。
func TestOperatorOfIdentity(t *testing.T) {
	op := operatorOf(&contract.Identity{UserID: "u-1", PersonID: "p-1", TenantID: "t-1"})
	assert.Equal(t, objidentity.Operator{UserID: "u-1", PersonID: "p-1"}, op)
	assert.True(t, operatorOf(nil).IsEmpty())
}

// TestInputSchemasAreExact 断言 inputSchema：入参名忠实原 DTO 语义，且任何 schema 都不接受 tenantID/tenant_id。
func TestInputSchemasAreExact(t *testing.T) {
	tools := Tools(nil)
	want := map[string][]string{
		ToolResourcesList:        {"page", "pageSize", "keyword"},
		ToolResourcesGet:         {"resourceID"},
		ToolResourcesListScopes:  {"resourceID"},
		ToolResourcesSetStatus:   {"resourceID", "status"},
		ToolResourcesCreateScope: {"resourceID", "code", "name", "description"},
		ToolResourcesUpdateScope: {"resourceID", "scopeID", "name", "description", "status"},
		ToolResourcesDeleteScope: {"resourceID", "scopeID"},
	}
	for name, wantProps := range want {
		var m map[string]any
		require.NoError(t, json.Unmarshal(findTool(t, tools, name).InputSchema, &m), name)
		props, _ := m["properties"].(map[string]any)
		got := make([]string, 0, len(props))
		for k := range props {
			got = append(got, k)
		}
		assert.ElementsMatch(t, wantProps, got, name)
	}
	for _, tl := range tools {
		lower := strings.ToLower(string(tl.InputSchema))
		assert.NotContains(t, lower, "tenantid", tl.Name)
		assert.NotContains(t, lower, "tenant_id", tl.Name)
	}
	required := map[string][]any{
		ToolResourcesGet:         {"resourceID"},
		ToolResourcesListScopes:  {"resourceID"},
		ToolResourcesSetStatus:   {"resourceID", "status"},
		ToolResourcesCreateScope: {"resourceID", "code"},
		ToolResourcesUpdateScope: {"resourceID", "scopeID"},
		ToolResourcesDeleteScope: {"resourceID", "scopeID"},
	}
	for name, wantReq := range required {
		var m map[string]any
		require.NoError(t, json.Unmarshal(findTool(t, tools, name).InputSchema, &m), name)
		assert.ElementsMatch(t, wantReq, m["required"], name)
	}
}
