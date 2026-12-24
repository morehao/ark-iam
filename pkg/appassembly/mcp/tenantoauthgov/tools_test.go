package tenantoauthgov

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
	govTenantA     = "t1"
	govTenantB     = "t2"
	govAdminUserID = "admin-t1"
	govNonAdminID  = "member-t1"
	govIssuer      = "https://iam.example.com/oidc"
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

// seedAdminRole 给指定用户绑定一个 admin_type=admin 的内置系统角色（requireSystemAdmin 通过）。
func seedAdminRole(t *testing.T, db *gorm.DB, tenantID, userID string) {
	t.Helper()
	roleID := "role-admin-" + tenantID + "-" + userID
	require.NoError(t, db.Create(&model.RoleEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: roleID}},
		TenantID:   tenantID,
		AppID:      "app-admin",
		Name:       "管理员",
		Source:     model.RoleSourceBuiltin,
		AdminType:  model.SysAdminTypeAdmin,
		CreatedBy:  "seed",
	}).Error)
	require.NoError(t, db.Create(&model.UserRoleEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "ur-" + roleID}},
		TenantID:   tenantID,
		UserID:     userID,
		RoleID:     roleID,
		CreatedBy:  "seed",
	}).Error)
}

type oauthGovFixture struct {
	db                 *gorm.DB
	resource1          string
	resource2          string
	grant1             string
	grant2             string
	grant3             string
	grant4             string
	grant1RequestID    string
	adminIdentity      *contract.Identity
	adminReadIdentity  *contract.Identity
	adminWriteIdentity *contract.Identity
}

// seedOAuthGov 播种两个租户的授权记录：t1 有 g1/g3/g4，t2 有 g2（跨租户隔离用）。
func seedOAuthGov(t *testing.T) oauthGovFixture {
	t.Helper()
	db := setupSQLite(t)

	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: govTenantA}},
		Code:       "code-t1", Name: "晨星科技", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: govTenantB}},
		Code:       "code-t2", Name: "星河物流", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)

	p1 := &model.PersonEntity{Name: "Alice", Username: model.StrPtr("alice")}
	p2 := &model.PersonEntity{Name: "Bob", Username: model.StrPtr("bob")}
	require.NoError(t, db.Create(p1).Error)
	require.NoError(t, db.Create(p2).Error)

	r1 := &model.APIResourceEntity{
		AppID: "app-1", Audience: "https://gov-r1.t1.example.test/mcp/v1/tenant-oauth-governance",
		Name: "治理资源1", Status: model.APIResourceStatusEnable, ResourceKind: model.APIResourceKindMCP,
		OwnerTenantID: govTenantA, VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	r2 := &model.APIResourceEntity{
		AppID: "app-1", Audience: "https://gov-r2.t1.example.test/mcp/v1/tenant-oauth-governance",
		Name: "治理资源2", Status: model.APIResourceStatusEnable, ResourceKind: model.APIResourceKindMCP,
		OwnerTenantID: govTenantA, VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	require.NoError(t, db.Create(r1).Error)
	require.NoError(t, db.Create(r2).Error)

	seedGrant := func(tenantID, personID, memberID, resourceID string) *model.OAuthGrantEntity {
		g := &model.OAuthGrantEntity{
			Issuer: govIssuer, ClientID: "mcp_client", ClientKind: model.OAuthClientKindRegistered,
			PersonID: personID, TenantID: tenantID, TenantMemberID: memberID,
			ResourceID: resourceID, Scopes: model.ScopeList{"oauth_grants:read"},
			Status: model.OAuthGrantStatusActive, Version: 1,
		}
		require.NoError(t, db.Create(g).Error)
		return g
	}
	g1 := seedGrant(govTenantA, p1.ID, "member-1", r1.ID)
	g2 := seedGrant(govTenantB, p1.ID, "member-2", r1.ID)
	g3 := seedGrant(govTenantA, p2.ID, "member-3", r1.ID)
	g4 := seedGrant(govTenantA, p1.ID, "member-1", r2.ID)
	require.NoError(t, db.Create(&model.OAuthGrantRequestEntity{GrantID: g1.ID, RequestID: "req-g1", TenantID: govTenantA}).Error)

	seedAdminRole(t, db, govTenantA, govAdminUserID)

	return oauthGovFixture{
		db:                 db,
		resource1:          r1.ID,
		resource2:          r2.ID,
		grant1:             g1.ID,
		grant2:             g2.ID,
		grant3:             g3.ID,
		grant4:             g4.ID,
		grant1RequestID:    "req-g1",
		adminIdentity:      testIdentity(govTenantA, govAdminUserID, ScopeGrantsRead, ScopeGrantsRevoke),
		adminReadIdentity:  testIdentity(govTenantA, govAdminUserID, ScopeGrantsRead),
		adminWriteIdentity: testIdentity(govTenantA, govAdminUserID, ScopeGrantsRevoke),
	}
}

// TestToolsMatchExternalList 断言 4 个工具名 / scope / resource 名与「MCP 对外清单（最终）」逐字一致。
func TestToolsMatchExternalList(t *testing.T) {
	tools := Tools(nil)
	require.Len(t, tools, 4)
	assert.Equal(t, "tenant-oauth-governance", ResourceName)
	assert.Equal(t, "oauth_grants:read", ScopeGrantsRead)
	assert.Equal(t, "oauth_grants:revoke", ScopeGrantsRevoke)

	want := map[string]string{
		"oauth_grants.list":               "oauth_grants:read",
		"oauth_grants.get":                "oauth_grants:read",
		"oauth_grants.revoke":             "oauth_grants:revoke",
		"oauth_grants.revoke_by_resource": "oauth_grants:revoke",
	}
	wantOrder := []string{
		"oauth_grants.list", "oauth_grants.get", "oauth_grants.revoke", "oauth_grants.revoke_by_resource",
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
	assert.Equal(t, 4, reg.Len())
}

// TestOAuthGrantsList 覆盖 oauth_grants.list 正常路径 + 租户隔离 + 过滤/分页参数透传。
func TestOAuthGrantsList(t *testing.T) {
	fx := seedOAuthGov(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolGrantsList)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsList,
		Identity:  fx.adminReadIdentity,
		Arguments: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	resp, ok := res.(*dtotenant.TenantOAuthGrantListResp)
	require.True(t, ok, "want *dtotenant.TenantOAuthGrantListResp, got %T", res)
	assert.EqualValues(t, 3, resp.Total)
	require.Len(t, resp.List, 3)
	seen := map[string]bool{}
	for _, it := range resp.List {
		assert.Equal(t, govTenantA, it.TenantID)
		seen[it.GrantID] = true
	}
	assert.True(t, seen[fx.grant1])
	assert.True(t, seen[fx.grant3])
	assert.True(t, seen[fx.grant4])
	assert.False(t, seen[fx.grant2], "t2 grant 不得出现在 t1 列表")

	// resourceID 过滤 / 分页参数（原 DTO 语义）。
	res, err = tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsList,
		Identity:  fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource2}),
	})
	require.NoError(t, err)
	filtered := res.(*dtotenant.TenantOAuthGrantListResp)
	require.EqualValues(t, 1, filtered.Total)
	assert.Equal(t, fx.grant4, filtered.List[0].GrantID)

	res, err = tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsList,
		Identity:  fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"page": 1, "pageSize": 1}),
	})
	require.NoError(t, err)
	paged := res.(*dtotenant.TenantOAuthGrantListResp)
	assert.EqualValues(t, 3, paged.Total)
	assert.Len(t, paged.List, 1)

	// 非法 status → service 既有 111004。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsList,
		Identity:  fx.adminReadIdentity,
		Arguments: json.RawMessage(`{"status":"bogus"}`),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthGrantParamInvalidError))
}

// TestOAuthGrantsGetAndCrossTenant 覆盖 oauth_grants.get 正常路径 + 跨租户/不存在 111003。
func TestOAuthGrantsGetAndCrossTenant(t *testing.T) {
	fx := seedOAuthGov(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolGrantsGet)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsGet,
		Identity:  fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"grantID": fx.grant1}),
	})
	require.NoError(t, err)
	detail, ok := res.(*dtotenant.TenantOAuthGrantDetailResp)
	require.True(t, ok, "want *dtotenant.TenantOAuthGrantDetailResp, got %T", res)
	assert.Equal(t, fx.grant1, detail.GrantID)
	require.Equal(t, []string{fx.grant1RequestID}, detail.RequestIDs)

	for _, id := range []string{fx.grant2, "does-not-exist"} {
		_, err := tl.Handler(context.Background(), &mcp.Call{
			Tool:      ToolGrantsGet,
			Identity:  fx.adminReadIdentity,
			Arguments: mustJSON(t, map[string]any{"grantID": id}),
		})
		require.Error(t, err, id)
		assert.ErrorIs(t, err, code.GetError(code.OAuthGrantNotExistError), id)
	}

	// 必填 grantID fail-closed。
	for _, raw := range []string{`{}`, `{"grantID":""}`, `{"grantID":"   "}`} {
		_, err := tl.Handler(context.Background(), &mcp.Call{
			Tool:      ToolGrantsGet,
			Identity:  fx.adminReadIdentity,
			Arguments: json.RawMessage(raw),
		})
		require.Error(t, err, raw)
		assert.ErrorIs(t, err, code.GetError(code.OAuthGrantParamInvalidError), raw)
	}
}

// TestOAuthGrantsRevoke 覆盖 oauth_grants.revoke 正常路径 + 跨租户 111003 + 必填校验。
func TestOAuthGrantsRevoke(t *testing.T) {
	fx := seedOAuthGov(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolGrantsRevoke)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsRevoke,
		Identity:  fx.adminWriteIdentity,
		Arguments: mustJSON(t, map[string]any{"grantID": fx.grant1}),
	})
	require.NoError(t, err)
	rev, ok := res.(*dtotenant.TenantOAuthGrantRevokeResp)
	require.True(t, ok, "want *dtotenant.TenantOAuthGrantRevokeResp, got %T", res)
	assert.EqualValues(t, 1, rev.RevokedGrants)

	// 通过 Detail 复读：状态已变为 revoked。
	get := findTool(t, Tools(dbGetter(fx.db)), ToolGrantsGet)
	got, err := get.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsGet,
		Identity:  fx.adminReadIdentity,
		Arguments: mustJSON(t, map[string]any{"grantID": fx.grant1}),
	})
	require.NoError(t, err)
	assert.Equal(t, model.OAuthGrantStatusRevoked, got.(*dtotenant.TenantOAuthGrantDetailResp).Status)

	// 跨租户 grant（t2 的 g2）按 111003 不存在，不泄露、不改它。
	_, err = tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsRevoke,
		Identity:  fx.adminWriteIdentity,
		Arguments: mustJSON(t, map[string]any{"grantID": fx.grant2}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.OAuthGrantNotExistError))

	for _, raw := range []string{`{}`, `{"grantID":""}`} {
		_, err = tl.Handler(context.Background(), &mcp.Call{
			Tool:      ToolGrantsRevoke,
			Identity:  fx.adminWriteIdentity,
			Arguments: json.RawMessage(raw),
		})
		require.Error(t, err, raw)
		assert.ErrorIs(t, err, code.GetError(code.OAuthGrantParamInvalidError), raw)
	}
}

// TestOAuthGrantsRevokeByResource 覆盖 oauth_grants.revoke_by_resource 正常路径 + 必填校验。
func TestOAuthGrantsRevokeByResource(t *testing.T) {
	fx := seedOAuthGov(t)
	tl := findTool(t, Tools(dbGetter(fx.db)), ToolGrantsRevokeByResource)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolGrantsRevokeByResource,
		Identity:  fx.adminWriteIdentity,
		Arguments: mustJSON(t, map[string]any{"resourceID": fx.resource1}),
	})
	require.NoError(t, err)
	rev, ok := res.(*dtotenant.TenantOAuthGrantRevokeResp)
	require.True(t, ok)
	assert.EqualValues(t, 2, rev.RevokedGrants, "t1 在 r1 上有 g1/g3 两条 active grant")

	// 跨租户对照：t2 的 g2 不受影响（直接读 DB 断言）。
	var g2 model.OAuthGrantEntity
	require.NoError(t, fx.db.WithContext(dbclient.CrossTenantContext(context.Background())).First(&g2, "id = ?", fx.grant2).Error)
	assert.Equal(t, model.OAuthGrantStatusActive, g2.Status)

	for _, raw := range []string{`{}`, `{"resourceID":"   "}`} {
		_, err = tl.Handler(context.Background(), &mcp.Call{
			Tool:      ToolGrantsRevokeByResource,
			Identity:  fx.adminWriteIdentity,
			Arguments: json.RawMessage(raw),
		})
		require.Error(t, err, raw)
		assert.ErrorIs(t, err, code.GetError(code.OAuthGrantParamInvalidError), raw)
	}
}

// TestNonAdminAllToolsGet100838 对应 VM-17：普通成员（无 admin_type=admin 角色）带正确 scope 调
// 任一 E2 工具 → 既有 svctenant service 的 100838（不是 403 by scope，也不被 MCP 绕过）。
func TestNonAdminAllToolsGet100838(t *testing.T) {
	fx := seedOAuthGov(t)
	tools := Tools(dbGetter(fx.db))
	nonAdmin := testIdentity(govTenantA, govNonAdminID, ScopeGrantsRead, ScopeGrantsRevoke)
	cases := []struct {
		name string
		args json.RawMessage
	}{
		{ToolGrantsList, json.RawMessage(`{}`)},
		{ToolGrantsGet, mustJSON(t, map[string]any{"grantID": fx.grant1})},
		{ToolGrantsRevoke, mustJSON(t, map[string]any{"grantID": fx.grant1})},
		{ToolGrantsRevokeByResource, mustJSON(t, map[string]any{"resourceID": fx.resource1})},
	}
	for _, c := range cases {
		_, err := findTool(t, tools, c.name).Handler(context.Background(), &mcp.Call{
			Tool: c.name, Identity: nonAdmin, Arguments: c.args,
		})
		require.Error(t, err, c.name)
		assert.ErrorIs(t, err, code.GetError(code.UserSystemAdminRequiredError), c.name)
		assert.False(t, errors.Is(err, ErrInsufficientScope), "%s: 100838 不是 scope 错", c.name)
		assert.Contains(t, err.Error(), "100838", c.name)
	}
}

// spyGrantSvc 记录调用次数：scope 缺失时绝不触达 svctenant service。
type spyGrantSvc struct {
	pageCalls, detailCalls, revokeCalls, revokeByResourceCalls int
}

func (s *spyGrantSvc) PageList(context.Context, *dtotenant.TenantOAuthGrantListReq) (*dtotenant.TenantOAuthGrantListResp, error) {
	s.pageCalls++
	return &dtotenant.TenantOAuthGrantListResp{}, nil
}

func (s *spyGrantSvc) Detail(context.Context, *dtotenant.TenantOAuthGrantDetailReq) (*dtotenant.TenantOAuthGrantDetailResp, error) {
	s.detailCalls++
	return &dtotenant.TenantOAuthGrantDetailResp{}, nil
}

func (s *spyGrantSvc) Revoke(context.Context, *dtotenant.TenantOAuthGrantRevokeReq) (*dtotenant.TenantOAuthGrantRevokeResp, error) {
	s.revokeCalls++
	return &dtotenant.TenantOAuthGrantRevokeResp{}, nil
}

func (s *spyGrantSvc) RevokeByResource(context.Context, *dtotenant.TenantOAuthGrantRevokeByResourceReq) (*dtotenant.TenantOAuthGrantRevokeResp, error) {
	s.revokeByResourceCalls++
	return &dtotenant.TenantOAuthGrantRevokeResp{}, nil
}

func (s *spyGrantSvc) total() int {
	return s.pageCalls + s.detailCalls + s.revokeCalls + s.revokeByResourceCalls
}

func otherScope(scope string) string {
	if scope == ScopeGrantsRead {
		return ScopeGrantsRevoke
	}
	return ScopeGrantsRead
}

// TestHandlersEnforceResourceScope 断言读/写 scope 分开：缺 scope 或只有另一个 scope → ErrInsufficientScope
// 且绝不触达 service；带对 scope 才进 service。
func TestHandlersEnforceResourceScope(t *testing.T) {
	spy := &spyGrantSvc{}
	tools := ToolsWithService(spy)
	cases := []struct {
		name  string
		scope string
		args  string
	}{
		{ToolGrantsList, ScopeGrantsRead, `{}`},
		{ToolGrantsGet, ScopeGrantsRead, `{"grantID":"g-1"}`},
		{ToolGrantsRevoke, ScopeGrantsRevoke, `{"grantID":"g-1"}`},
		{ToolGrantsRevokeByResource, ScopeGrantsRevoke, `{"resourceID":"r-1"}`},
	}
	for _, tc := range cases {
		tl := findTool(t, tools, tc.name)
		for _, ident := range []*contract.Identity{
			testIdentity(govTenantA, govAdminUserID),
			testIdentity(govTenantA, govAdminUserID, otherScope(tc.scope)),
		} {
			_, err := tl.Handler(context.Background(), &mcp.Call{
				Tool: tc.name, Identity: ident, Arguments: json.RawMessage(tc.args),
			})
			require.Error(t, err, tc.name)
			assert.ErrorIs(t, err, ErrInsufficientScope, tc.name)
		}
	}
	assert.Zero(t, spy.total(), "缺 scope 不得触达 TenantOAuthGrantSvc")

	for _, tc := range cases {
		tl := findTool(t, tools, tc.name)
		_, err := tl.Handler(context.Background(), &mcp.Call{
			Tool: tc.name, Identity: testIdentity(govTenantA, govAdminUserID, tc.scope), Arguments: json.RawMessage(tc.args),
		})
		require.NoError(t, err, tc.name)
	}
	assert.Equal(t, 1, spy.pageCalls)
	assert.Equal(t, 1, spy.detailCalls)
	assert.Equal(t, 1, spy.revokeCalls)
	assert.Equal(t, 1, spy.revokeByResourceCalls)
}

// TestHandlersFailClosedWithoutIdentity 断言 Identity nil / 无 tenant 时 fail-closed、不触达 service。
func TestHandlersFailClosedWithoutIdentity(t *testing.T) {
	spy := &spyGrantSvc{}
	tools := ToolsWithService(spy)
	cases := []struct {
		name  string
		scope string
		args  string
	}{
		{ToolGrantsList, ScopeGrantsRead, `{}`},
		{ToolGrantsGet, ScopeGrantsRead, `{"grantID":"g-1"}`},
		{ToolGrantsRevoke, ScopeGrantsRevoke, `{"grantID":"g-1"}`},
		{ToolGrantsRevokeByResource, ScopeGrantsRevoke, `{"resourceID":"r-1"}`},
	}
	for _, tc := range cases {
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
	assert.Zero(t, spy.total())
}

// TestOperatorOfIdentity 断言 Identity → Operator 的字段口径。
func TestOperatorOfIdentity(t *testing.T) {
	op := operatorOf(&contract.Identity{UserID: "u-1", PersonID: "p-1", TenantID: "t-1"})
	assert.Equal(t, objidentity.Operator{UserID: "u-1", PersonID: "p-1"}, op)
	assert.True(t, operatorOf(nil).IsEmpty())
}

// TestInputSchemasAreExact 断言 inputSchema：入参名忠实原 DTO（grantID/resourceID/page/pageSize/status/keyword），
// 且任何 schema 都不接受 tenantID / tenant_id 入参。
func TestInputSchemasAreExact(t *testing.T) {
	tools := Tools(nil)
	tokens := map[string][]string{
		ToolGrantsList:             {"page", "pageSize", "resourceID", "status", "keyword"},
		ToolGrantsGet:              {"grantID"},
		ToolGrantsRevoke:           {"grantID"},
		ToolGrantsRevokeByResource: {"resourceID"},
	}
	for name, wantProps := range tokens {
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
	// 必填字段与 DTO binding required 对齐：get/revoke 的 grantID；revoke_by_resource 的 resourceID。
	for _, name := range []string{ToolGrantsGet, ToolGrantsRevoke} {
		var m map[string]any
		require.NoError(t, json.Unmarshal(findTool(t, tools, name).InputSchema, &m))
		assert.Equal(t, []any{"grantID"}, m["required"], name)
	}
	var m map[string]any
	require.NoError(t, json.Unmarshal(findTool(t, tools, ToolGrantsRevokeByResource).InputSchema, &m))
	assert.Equal(t, []any{"resourceID"}, m["required"])
}
