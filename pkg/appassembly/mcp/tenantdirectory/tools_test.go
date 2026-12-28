package tenantdirectory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/contract"
	contractdir "github.com/morehao/ark-iam/contract/directory"
	appdirectory "github.com/morehao/ark-iam/pkg/appassembly/directory"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	dbgormsqlite "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
)

const (
	testTenantID       = "tenant-1"
	otherTenantID      = "tenant-2"
	testCallerUserID   = "caller-user"
	testCallerPersonID = "caller-person"
)

// setupSQLite 打开独立内存 SQLite 并注册为全局 iam 库（挂同一份租户隔离插件，
// 与 pkg/appassembly/directory/directory_test.go 的 setupSQLite 同口径）。
func setupSQLite(t *testing.T, entities ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(dbgormsqlite.Open("sqlite://:memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(entities...))
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

type directoryFixture struct {
	memberID        string
	machineID       string
	foreignMemberID string
	rootDeptID      string
	childDeptID     string
	disabledDeptID  string
}

// seedDirectory 播种两个租户的成员 / 部门树 / 角色（租户 1 有 2 个成员 + 2 个启用部门 + 1 个停用部门 + 1 个角色；
// 租户 2 有 1 个成员 + 1 个角色，用来断言租户隔离）。
func seedDirectory(t *testing.T) directoryFixture {
	t.Helper()
	db := setupSQLite(t,
		&model.UserEntity{},
		&model.DepartmentEntity{},
		&model.DepartmentUserEntity{},
		&model.RoleEntity{},
	)
	tenantCtx := dbclient.CurrentTenantContext(context.Background(), testTenantID)

	users := []model.UserEntity{
		{TenantID: testTenantID, PersonID: "p-1", UserType: model.UserTypeMember, Name: "张三", Avatar: "https://avatar.example/zhangsan.png", Status: model.UserStatusActive},
		{TenantID: testTenantID, UserType: model.UserTypeMachine, Name: "服务账号", Status: model.UserStatusSuspended},
		{TenantID: otherTenantID, UserType: model.UserTypeMember, Name: "别租户成员", Status: model.UserStatusActive},
	}
	require.NoError(t, db.Create(&users).Error)

	depts := []model.DepartmentEntity{
		{TenantID: testTenantID, Name: "总部", Status: model.DeptNodeStatusEnable, DeptDepth: 1},
		{TenantID: testTenantID, Name: "平台组", Status: model.DeptNodeStatusEnable, DeptDepth: 2},
		{TenantID: testTenantID, Name: "停用部门", Status: model.DeptNodeStatusDisable, DeptDepth: 1},
	}
	require.NoError(t, db.Create(&depts).Error)
	require.NoError(t, db.WithContext(tenantCtx).Model(&model.DepartmentEntity{}).
		Where("id = ?", depts[1].ID).
		Update("parent_id", depts[0].ID).Error)

	relations := []model.DepartmentUserEntity{
		{TenantID: testTenantID, DepartmentID: depts[0].ID, UserID: users[0].ID, RelationType: model.DeptUserRelationPrimary},
		{TenantID: testTenantID, DepartmentID: depts[1].ID, UserID: users[0].ID, RelationType: model.DeptUserRelationSecondary},
	}
	require.NoError(t, db.Create(&relations).Error)

	require.NoError(t, db.Create(&model.RoleEntity{
		TenantID: testTenantID, AppID: "app-1", Name: "管理员", Code: "admin",
	}).Error)
	require.NoError(t, db.Create(&model.RoleEntity{
		TenantID: otherTenantID, AppID: "app-2", Name: "别租户角色", Code: "other_admin",
	}).Error)

	return directoryFixture{
		memberID:        users[0].ID,
		machineID:       users[1].ID,
		foreignMemberID: users[2].ID,
		rootDeptID:      depts[0].ID,
		childDeptID:     depts[1].ID,
		disabledDeptID:  depts[2].ID,
	}
}

func testIdentity(scopes ...string) *contract.Identity {
	return &contract.Identity{
		TenantID: testTenantID,
		UserID:   testCallerUserID,
		PersonID: testCallerPersonID,
		Scopes:   scopes,
	}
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

// TestToolsMatchExternalList 断言 4 个工具名 / scope / resource 名与「MCP 对外清单（最终）」逐字一致，
// 且能注册进 mcp.Registry、通过 mcp.Resource.Validate。
func TestToolsMatchExternalList(t *testing.T) {
	tools := Tools()
	require.Len(t, tools, 4)

	assert.Equal(t, "tenant-directory", ResourceName)
	assert.Equal(t, "directory.members:read", ScopeMembersRead)
	assert.Equal(t, "directory.departments:read", ScopeDepartmentsRead)
	assert.Equal(t, "directory.roles:read", ScopeRolesRead)

	wantScope := map[string]string{
		"directory.members.get":      "directory.members:read",
		"directory.members.batch":    "directory.members:read",
		"directory.departments.tree": "directory.departments:read",
		"directory.roles.list":       "directory.roles:read",
	}
	wantOrder := []string{
		"directory.members.get",
		"directory.members.batch",
		"directory.departments.tree",
		"directory.roles.list",
	}
	gotOrder := make([]string, 0, len(tools))
	for _, tl := range tools {
		gotOrder = append(gotOrder, tl.Name)
		scope, ok := wantScope[tl.Name]
		require.True(t, ok, "unexpected tool %q", tl.Name)
		assert.Equal(t, []string{scope}, tl.Scopes, tl.Name)
		assert.NotEmpty(t, tl.Description, tl.Name)
		require.NoError(t, tl.Validate(), tl.Name)
	}
	assert.Equal(t, wantOrder, gotOrder)

	require.NoError(t, mcp.Resource{Name: ResourceName, Tools: tools}.Validate())

	reg := mcp.NewRegistry()
	require.NoError(t, Register(reg))
	assert.Equal(t, 4, reg.Len())
	for _, name := range wantOrder {
		_, ok := reg.Lookup(name)
		assert.True(t, ok, name)
	}
}

// TestDirectoryMembersGet 覆盖 directory.members.get 的正常路径（有数据）。
func TestDirectoryMembersGet(t *testing.T) {
	fx := seedDirectory(t)
	tl := findTool(t, Tools(), ToolMembersGet)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersGet,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{"userID": fx.memberID}),
	})
	require.NoError(t, err)
	member, ok := res.(*contractdir.Member)
	require.True(t, ok, "want *contractdir.Member, got %T", res)
	assert.Equal(t, fx.memberID, member.UserID)
	assert.Equal(t, "张三", member.Name)
	assert.Equal(t, "https://avatar.example/zhangsan.png", member.Avatar)
	assert.Equal(t, "active", member.Status)
	assert.Equal(t, "member", member.UserType)
	assert.Equal(t, []string{"平台组", "总部"}, member.DepartmentNames)

	// 挂起成员照常返回（目录只服务展示，绝不用 status 做放行判定）。
	res, err = tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersGet,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{"userID": fx.machineID}),
	})
	require.NoError(t, err)
	machine, ok := res.(*contractdir.Member)
	require.True(t, ok)
	assert.Equal(t, "suspended", machine.Status)
	assert.Equal(t, "machine", machine.UserType)
}

// TestDirectoryMembersGetCrossTenantAndNotFound 覆盖跨租户不存在（与不存在不可区分）与 tenantID 不可由入参注入。
func TestDirectoryMembersGetCrossTenantAndNotFound(t *testing.T) {
	fx := seedDirectory(t)
	tl := findTool(t, Tools(), ToolMembersGet)

	for _, id := range []string{fx.foreignMemberID, "does-not-exist"} {
		res, err := tl.Handler(context.Background(), &mcp.Call{
			Tool:      ToolMembersGet,
			Identity:  testIdentity(ScopeMembersRead),
			Arguments: mustJSON(t, map[string]any{"userID": id}),
		})
		assert.Nil(t, res)
		require.Error(t, err)
		assert.ErrorIs(t, err, code.GetError(code.RpDirectoryNotFoundError))
		assert.NotContains(t, err.Error(), "别租户成员")
	}

	// tenantID 不能由请求入参注入：同一个（租户 1 的）身份即使传 tenantID=tenant-2，也读不到租户 2 的成员。
	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:     ToolMembersGet,
		Identity: testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{
			"userID":   fx.foreignMemberID,
			"tenantID": otherTenantID,
		}),
	})
	assert.Nil(t, res)
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.RpDirectoryNotFoundError))

	// 对照：同一入参下查本租户成员仍按 Identity.TenantID 的作用域返回。
	res, err = tl.Handler(context.Background(), &mcp.Call{
		Tool:     ToolMembersGet,
		Identity: testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{
			"userID":   fx.memberID,
			"tenantID": otherTenantID,
		}),
	})
	require.NoError(t, err)
	member, ok := res.(*contractdir.Member)
	require.True(t, ok)
	assert.Equal(t, fx.memberID, member.UserID)
}

// TestDirectoryMembersGetInvalidArguments 覆盖 userID 为空 / 参数 JSON 非法。
func TestDirectoryMembersGetInvalidArguments(t *testing.T) {
	_ = seedDirectory(t)
	tl := findTool(t, Tools(), ToolMembersGet)

	for _, raw := range []string{`{}`, `{"userID":""}`, `{"userID":"   "}`, ``} {
		_, err := tl.Handler(context.Background(), &mcp.Call{
			Tool:      ToolMembersGet,
			Identity:  testIdentity(ScopeMembersRead),
			Arguments: json.RawMessage(raw),
		})
		require.Error(t, err, raw)
		assert.ErrorIs(t, err, code.GetError(code.RpDirectoryBadRequestError), raw)
	}

	_, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersGet,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: json.RawMessage(`{"userID": 123}`),
	})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "invalid arguments"), err.Error())
}

// TestDirectoryMembersBatch 覆盖 directory.members.batch 的命中 / 缺失 / 跨租户 id 不可区分。
func TestDirectoryMembersBatch(t *testing.T) {
	fx := seedDirectory(t)
	tl := findTool(t, Tools(), ToolMembersBatch)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:     ToolMembersBatch,
		Identity: testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{"ids": []string{
			fx.memberID, fx.machineID, fx.foreignMemberID, "does-not-exist", fx.memberID,
		}}),
	})
	require.NoError(t, err)
	resp, ok := res.(*contractdir.MemberListResp)
	require.True(t, ok, "want *contractdir.MemberListResp, got %T", res)
	require.Len(t, resp.List, 2)
	assert.ElementsMatch(t, []string{fx.foreignMemberID, "does-not-exist"}, resp.Missing,
		"跨租户 id 与不存在 id 必须不可区分")

	byID := make(map[string]contractdir.Member, len(resp.List))
	for _, item := range resp.List {
		byID[item.UserID] = item
	}
	require.Contains(t, byID, fx.memberID)
	assert.Equal(t, "张三", byID[fx.memberID].Name)
	require.Contains(t, byID, fx.machineID)
	assert.Equal(t, "suspended", byID[fx.machineID].Status)
}

// TestDirectoryMembersBatchEmptyAndLimit 覆盖空 ids（空 list）与 100 上限（101 显式报错，不截断）。
func TestDirectoryMembersBatchEmptyAndLimit(t *testing.T) {
	_ = seedDirectory(t)
	tl := findTool(t, Tools(), ToolMembersBatch)

	for _, raw := range []string{`{"ids":[]}`, `{}`, ``} {
		res, err := tl.Handler(context.Background(), &mcp.Call{
			Tool:      ToolMembersBatch,
			Identity:  testIdentity(ScopeMembersRead),
			Arguments: json.RawMessage(raw),
		})
		require.NoError(t, err, raw)
		resp, ok := res.(*contractdir.MemberListResp)
		require.True(t, ok, raw)
		assert.Empty(t, resp.List, raw)
		assert.Empty(t, resp.Missing, raw)
	}

	ids := make([]string, 0, 101)
	for i := 0; i < 101; i++ {
		ids = append(ids, fmt.Sprintf("id-%03d", i))
	}
	_, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersBatch,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{"ids": ids}),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, code.GetError(code.RpDirectoryBadRequestError))

	// 恰好 100 个：允许（不报错；都不存在 → 全部进 missing）。
	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersBatch,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{"ids": ids[:100]}),
	})
	require.NoError(t, err)
	resp, ok := res.(*contractdir.MemberListResp)
	require.True(t, ok)
	assert.Empty(t, resp.List)
	assert.Len(t, resp.Missing, 100)
}

// TestDirectoryDepartmentsTree 覆盖 department tree 正常路径（仅 enable 节点、组装 children）。
func TestDirectoryDepartmentsTree(t *testing.T) {
	fx := seedDirectory(t)
	tl := findTool(t, Tools(), ToolDepartmentsTree)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolDepartmentsTree,
		Identity:  testIdentity(ScopeDepartmentsRead),
		Arguments: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	tree, ok := res.([]*contractdir.Department)
	require.True(t, ok, "want []*contractdir.Department, got %T", res)
	require.Len(t, tree, 1)
	assert.Equal(t, fx.rootDeptID, tree[0].ID)
	assert.Equal(t, "总部", tree[0].Name)
	require.Len(t, tree[0].Children, 1)
	assert.Equal(t, fx.childDeptID, tree[0].Children[0].ID)
	assert.Equal(t, "平台组", tree[0].Children[0].Name)
	var names []string
	for _, n := range tree {
		names = append(names, n.Name)
	}
	assert.NotContains(t, names, "停用部门")
}

// TestDirectoryRolesList 覆盖 role list 正常路径（租户隔离）。
func TestDirectoryRolesList(t *testing.T) {
	_ = seedDirectory(t)
	tl := findTool(t, Tools(), ToolRolesList)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolRolesList,
		Identity:  testIdentity(ScopeRolesRead),
		Arguments: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	resp, ok := res.(*contractdir.RoleListResp)
	require.True(t, ok, "want *contractdir.RoleListResp, got %T", res)
	require.Len(t, resp.List, 1)
	assert.Equal(t, contractdir.Role{Code: "admin", Name: "管理员", AppID: "app-1"}, resp.List[0])
	assert.False(t, resp.Truncated)
}

// spyDirectorySvc 记录调用次数，用于断言 scope 缺失时绝不触达 DirectorySvc；
// 也可注入 error 验证错误码映射。
type spyDirectorySvc struct {
	memberCalls     int
	membersCalls    int
	departmentCalls int
	rolesCalls      int
	memberErr       error
	membersErr      error
	departmentErr   error
	rolesErr        error
}

func (s *spyDirectorySvc) Member(context.Context, string) (*contractdir.Member, error) {
	s.memberCalls++
	if s.memberErr != nil {
		return nil, s.memberErr
	}
	return nil, nil
}

func (s *spyDirectorySvc) Members(context.Context, []string) (*contractdir.MemberListResp, error) {
	s.membersCalls++
	if s.membersErr != nil {
		return nil, s.membersErr
	}
	return &contractdir.MemberListResp{List: []contractdir.Member{}, Missing: []string{}}, nil
}

func (s *spyDirectorySvc) DepartmentTree(context.Context) ([]*contractdir.Department, error) {
	s.departmentCalls++
	if s.departmentErr != nil {
		return nil, s.departmentErr
	}
	return nil, nil
}

func (s *spyDirectorySvc) Roles(context.Context) (*contractdir.RoleListResp, error) {
	s.rolesCalls++
	if s.rolesErr != nil {
		return nil, s.rolesErr
	}
	return &contractdir.RoleListResp{List: []contractdir.Role{}}, nil
}

func (s *spyDirectorySvc) SearchMembers(context.Context, appdirectory.SearchOperator, *contractdir.MemberSearchReq) (*contractdir.MemberSearchResp, error) {
	return nil, nil
}

func (s *spyDirectorySvc) SearchDepartments(context.Context, appdirectory.SearchOperator, *contractdir.DepartmentSearchReq) (*contractdir.DepartmentSearchResp, error) {
	return nil, nil
}

func (s *spyDirectorySvc) SearchRoles(context.Context, appdirectory.SearchOperator, *contractdir.RoleSearchReq) (*contractdir.RoleSearchResp, error) {
	return nil, nil
}

func (s *spyDirectorySvc) SearchDepartmentMemberships(context.Context, appdirectory.SearchOperator, *contractdir.DepartmentMembershipSearchReq) (*contractdir.DepartmentMembershipSearchResp, error) {
	return nil, nil
}

func (s *spyDirectorySvc) SearchRoleAssignments(context.Context, appdirectory.SearchOperator, *contractdir.RoleAssignmentSearchReq) (*contractdir.RoleAssignmentSearchResp, error) {
	return nil, nil
}

func (s *spyDirectorySvc) total() int {
	return s.memberCalls + s.membersCalls + s.departmentCalls + s.rolesCalls
}

type scopeToolCase struct {
	name  string
	scope string
	args  string
}

func scopeToolCases() []scopeToolCase {
	return []scopeToolCase{
		{ToolMembersGet, ScopeMembersRead, `{"userID":"user-1"}`},
		{ToolMembersBatch, ScopeMembersRead, `{"ids":[]}`},
		{ToolDepartmentsTree, ScopeDepartmentsRead, `{}`},
		{ToolRolesList, ScopeRolesRead, `{}`},
	}
}

func otherScope(scope string) string {
	if scope == ScopeMembersRead {
		return ScopeRolesRead
	}
	return ScopeMembersRead
}

// TestHandlersEnforceResourceScope 断言 scope 有/缺：缺 scope（含「只有别的 scope」）→ ErrInsufficientScope
// 且绝不触达 DirectorySvc；带对 scope 才进入 DirectorySvc。
func TestHandlersEnforceResourceScope(t *testing.T) {
	spy := &spyDirectorySvc{}
	tools := ToolsWith(spy)

	for _, tc := range scopeToolCases() {
		tl := findTool(t, tools, tc.name)
		for _, ident := range []*contract.Identity{
			testIdentity(),
			testIdentity(otherScope(tc.scope)),
		} {
			_, err := tl.Handler(context.Background(), &mcp.Call{
				Tool:      tc.name,
				Identity:  ident,
				Arguments: json.RawMessage(tc.args),
			})
			require.Error(t, err, tc.name)
			assert.ErrorIs(t, err, ErrInsufficientScope, tc.name)
		}
	}
	assert.Zero(t, spy.total(), "缺 scope 不得触达 DirectorySvc")

	for _, tc := range scopeToolCases() {
		tl := findTool(t, tools, tc.name)
		_, _ = tl.Handler(context.Background(), &mcp.Call{
			Tool:      tc.name,
			Identity:  testIdentity(tc.scope),
			Arguments: json.RawMessage(tc.args),
		})
	}
	assert.Equal(t, 1, spy.memberCalls)
	assert.Equal(t, 1, spy.membersCalls)
	assert.Equal(t, 1, spy.departmentCalls)
	assert.Equal(t, 1, spy.rolesCalls)
}

// TestHandlersFailClosedWithoutVerifiedIdentity 断言没有已验签 Identity / 没有 tenant 时失败关闭、不触达 service。
func TestHandlersFailClosedWithoutVerifiedIdentity(t *testing.T) {
	spy := &spyDirectorySvc{}
	tools := ToolsWith(spy)
	for _, tc := range scopeToolCases() {
		tl := findTool(t, tools, tc.name)
		_, err := tl.Handler(context.Background(), &mcp.Call{Identity: nil, Arguments: json.RawMessage(tc.args)})
		require.Error(t, err, tc.name)
		_, err = tl.Handler(context.Background(), nil)
		require.Error(t, err, tc.name)
		_, err = tl.Handler(context.Background(), &mcp.Call{
			Identity:  &contract.Identity{Scopes: []string{tc.scope}},
			Arguments: json.RawMessage(tc.args),
		})
		require.Error(t, err, tc.name)
	}
	assert.Zero(t, spy.total())
}

// TestHandlersMapDirectorySvcErrors 断言 DirectorySvc 返回 err（系统错误）映射为既有目录错误码，不吞错。
func TestHandlersMapDirectorySvcErrors(t *testing.T) {
	boom := errors.New("db boom")
	spy := &spyDirectorySvc{
		memberErr:     boom,
		membersErr:    boom,
		departmentErr: boom,
		rolesErr:      boom,
	}
	tools := ToolsWith(spy)
	wantErr := map[string]int{
		ToolMembersGet:      code.RpDirectoryMembersError,
		ToolMembersBatch:    code.RpDirectoryMembersError,
		ToolDepartmentsTree: code.RpDirectoryDepartmentError,
		ToolRolesList:       code.RpDirectoryRolesError,
	}
	for _, tc := range scopeToolCases() {
		tl := findTool(t, tools, tc.name)
		_, err := tl.Handler(context.Background(), &mcp.Call{
			Tool:      tc.name,
			Identity:  testIdentity(tc.scope),
			Arguments: json.RawMessage(tc.args),
		})
		require.Error(t, err, tc.name)
		assert.ErrorIs(t, err, code.GetError(wantErr[tc.name]), tc.name)
	}
}

// TestOperatorOfIdentity 断言 Identity → Operator 的字段口径（UserID=租户成员 id，PersonID=自然人 id）。
func TestOperatorOfIdentity(t *testing.T) {
	op := operatorOf(&contract.Identity{UserID: "u-1", PersonID: "p-1", TenantID: "t-1"})
	assert.Equal(t, objidentity.Operator{UserID: "u-1", PersonID: "p-1"}, op)
	assert.True(t, operatorOf(nil).IsEmpty())
}

// TestNormalizeIDs 断言去空白/去重/保序口径（与旧 HTTP parseIDs 一致）。
func TestNormalizeIDs(t *testing.T) {
	assert.Equal(t, []string{"a", "b"}, normalizeIDs([]string{" a ", "b", "", "a", "  "}))
	assert.Empty(t, normalizeIDs(nil))
}
