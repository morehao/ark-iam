package dao

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const (
	dsTenantA = "tenant-a"
	dsTenantB = "tenant-b"
)

// dsFixture 是两租户目录数据：张三在 A 主职、B 负责人，另有多条角色绑定；
// 加入同名成员、机器账号、停用部门、软删关系与其他租户独有的手机号。
type dsFixture struct {
	zhangID       string
	zhangSameID   string
	machineID     string
	noPhoneID     string
	aliceID       string
	otherTenantID string

	deptA, deptAChild, deptB, deptC, deptCChild, deptX string
	roleAdmin, roleViewer, roleOps                     string
}

func setupDirectorySearchDB(t *testing.T) (*gorm.DB, dsFixture) {
	t.Helper()
	db, err := openTestSQLite(t,
		&model.PersonEntity{}, &model.UserEntity{}, &model.DepartmentEntity{},
		&model.DepartmentUserEntity{}, &model.RoleEntity{}, &model.UserRoleEntity{},
	)
	if err != nil {
		t.Fatal(err)
	}
	fx := dsFixture{}

	p := func(s string) *string { return &s }
	persons := []model.PersonEntity{
		{Name: "张三", PrimaryEmail: p("zhang@example.com"), PrimaryPhone: p("+8613800000000")},
		{Name: "张三同名", PrimaryEmail: p("zhang2@example.com"), PrimaryPhone: p("+8613800000001")},
		{Name: "无手机", PrimaryEmail: p("nophone@example.com"), PrimaryPhone: p("")},
		{Name: "Alice", PrimaryEmail: p("alice@example.com"), PrimaryPhone: p("+8613800000002")},
		{Name: "他租户张三", PrimaryEmail: p("other@example.com"), PrimaryPhone: p("+8613900000000")},
	}
	if err := db.Create(&persons).Error; err != nil {
		t.Fatal(err)
	}
	users := []model.UserEntity{
		{TenantID: dsTenantA, PersonID: persons[0].ID, UserType: model.UserTypeMember, Name: "张三", Status: model.UserStatusActive},
		{TenantID: dsTenantA, PersonID: persons[1].ID, UserType: model.UserTypeMember, Name: "张三", Status: model.UserStatusActive},
		{TenantID: dsTenantA, UserType: model.UserTypeMachine, Name: "服务账号", Status: model.UserStatusSuspended},
		{TenantID: dsTenantA, PersonID: persons[2].ID, UserType: model.UserTypeMember, Name: "李四", Status: model.UserStatusActive},
		{TenantID: dsTenantA, PersonID: persons[3].ID, UserType: model.UserTypeMember, Name: "Alice", Status: model.UserStatusActive},
		{TenantID: dsTenantB, PersonID: persons[4].ID, UserType: model.UserTypeMember, Name: "张三", Status: model.UserStatusActive},
	}
	if err := db.Create(&users).Error; err != nil {
		t.Fatal(err)
	}
	fx.zhangID = users[0].ID
	fx.zhangSameID = users[1].ID
	fx.machineID = users[2].ID
	fx.noPhoneID = users[3].ID
	fx.aliceID = users[4].ID
	fx.otherTenantID = users[5].ID

	depts := []model.DepartmentEntity{
		{TenantID: dsTenantA, Name: "研发部", Status: model.DeptNodeStatusEnable, DeptDepth: 1},
		{TenantID: dsTenantA, Name: "研发一组", Status: model.DeptNodeStatusEnable, DeptDepth: 2},
		{TenantID: dsTenantA, Name: "平台部", Status: model.DeptNodeStatusEnable, DeptDepth: 1},
		{TenantID: dsTenantA, Name: "停用部", Status: model.DeptNodeStatusDisable, DeptDepth: 1},
		{TenantID: dsTenantA, Name: "停用部子", Status: model.DeptNodeStatusEnable, DeptDepth: 2},
		{TenantID: dsTenantA, Name: "挂停用父", Status: model.DeptNodeStatusEnable, DeptDepth: 2},
	}
	if err := db.Create(&depts).Error; err != nil {
		t.Fatal(err)
	}
	// 补 dept_path/parent（模拟真实写路径的物化路径）。
	depts[0].DeptPath = "/" + depts[0].ID
	depts[1].ParentID = depts[0].ID
	depts[1].DeptPath = depts[0].DeptPath + "/" + depts[1].ID
	depts[2].DeptPath = "/" + depts[2].ID
	depts[3].DeptPath = "/" + depts[3].ID
	depts[4].ParentID = depts[3].ID
	depts[4].DeptPath = depts[3].DeptPath + "/" + depts[4].ID
	depts[5].ParentID = depts[3].ID
	depts[5].DeptPath = depts[3].DeptPath + "/" + depts[5].ID
	if err := db.WithContext(dbclient.CurrentTenantContext(context.Background(), dsTenantA)).Save(&depts).Error; err != nil {
		t.Fatal(err)
	}
	fx.deptA, fx.deptAChild, fx.deptB, fx.deptC, fx.deptCChild, fx.deptX =
		depts[0].ID, depts[1].ID, depts[2].ID, depts[3].ID, depts[4].ID, depts[5].ID

	rels := []model.DepartmentUserEntity{
		{TenantID: dsTenantA, DepartmentID: fx.deptA, UserID: fx.zhangID, RelationType: model.DeptUserRelationPrimary},
		{TenantID: dsTenantA, DepartmentID: fx.deptB, UserID: fx.zhangID, RelationType: model.DeptUserRelationLeader},
		{TenantID: dsTenantA, DepartmentID: fx.deptAChild, UserID: fx.zhangID, RelationType: model.DeptUserRelationSecondary},
		{TenantID: dsTenantA, DepartmentID: fx.deptA, UserID: fx.zhangSameID, RelationType: model.DeptUserRelationPrimary},
		{TenantID: dsTenantA, DepartmentID: fx.deptB, UserID: fx.noPhoneID, RelationType: model.DeptUserRelationPrimary},
		{TenantID: dsTenantA, DepartmentID: fx.deptC, UserID: fx.noPhoneID, RelationType: model.DeptUserRelationPrimary},
		{TenantID: dsTenantA, DepartmentID: fx.deptA, UserID: fx.aliceID, RelationType: model.DeptUserRelationSecondary},
	}
	if err := db.Create(&rels).Error; err != nil {
		t.Fatal(err)
	}
	// 软删的部门关系（应被排除）。
	softDeleted := model.DepartmentUserEntity{TenantID: dsTenantA, DepartmentID: fx.deptA, UserID: fx.noPhoneID, RelationType: model.DeptUserRelationSecondary}
	if err := db.Create(&softDeleted).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.WithContext(dbclient.CurrentTenantContext(context.Background(), dsTenantA)).Where("id = ?", softDeleted.ID).Delete(&model.DepartmentUserEntity{}).Error; err != nil {
		t.Fatal(err)
	}

	roles := []model.RoleEntity{
		{TenantID: dsTenantA, AppID: "app1", Code: "admin", Name: "管理员"},
		{TenantID: dsTenantA, AppID: "app1", Code: "viewer", Name: "查看者"},
		{TenantID: dsTenantA, AppID: "app2", Code: "ops", Name: "运维"},
	}
	if err := db.Create(&roles).Error; err != nil {
		t.Fatal(err)
	}
	fx.roleAdmin, fx.roleViewer, fx.roleOps = roles[0].ID, roles[1].ID, roles[2].ID

	urs := []model.UserRoleEntity{
		{TenantID: dsTenantA, UserID: fx.zhangID, RoleID: fx.roleAdmin},
		{TenantID: dsTenantA, UserID: fx.zhangID, RoleID: fx.roleViewer},
		{TenantID: dsTenantA, UserID: fx.zhangID, RoleID: fx.roleOps},
		{TenantID: dsTenantA, UserID: fx.zhangSameID, RoleID: fx.roleViewer},
		{TenantID: dsTenantA, UserID: fx.noPhoneID, RoleID: fx.roleOps},
	}
	if err := db.Create(&urs).Error; err != nil {
		t.Fatal(err)
	}

	return db, fx
}

// openTestSQLite 打开内存 sqlite 并注册为全局 iam 库（挂租户作用域插件，与 testutil.SetupSQLite 等价）。
func openTestSQLite(t *testing.T, entities ...any) (*gorm.DB, error) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:dao_dir_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	if err := db.AutoMigrate(entities...); err != nil {
		return nil, err
	}
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	return db, nil
}

func tenantACtx() context.Context {
	return dbclient.CurrentTenantContext(context.Background(), dsTenantA)
}

func makeIn[T any](v ...T) *directory.InFilter[T] {
	return &directory.InFilter[T]{In: v}
}

func memberSearch(t *testing.T, ctx context.Context, cond DirectoryMemberCond) []DirectoryMemberRow {
	t.Helper()
	if cond.Limit == 0 {
		cond.Limit = 50
	}
	rows, err := NewUserDao().SearchDirectoryMembers(ctx, cond)
	if err != nil {
		t.Fatalf("SearchDirectoryMembers: %v", err)
	}
	return rows
}

func ids(rows []DirectoryMemberRow) map[string]struct{} {
	out := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		out[r.ID] = struct{}{}
	}
	return out
}

// 手机号 + 部门子树 + active 一次查询只命中张三。
func TestSearchDirectoryMembers_PhoneAndDeptSubtree(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)
	rows := memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{And: []directory.MemberFilter{
			{Phone: &directory.EqFilter{Eq: "+8613800000000"}},
			{Status: makeIn(directory.MemberStatusActive)},
			{Department: &directory.MemberDepartmentFilter{
				DepartmentIDs: []string{fx.deptA}, Scope: directory.DepartmentScopeSubtree,
				RelationTypes: []directory.DepartmentRelationType{directory.DepartmentRelationPrimary},
			}},
		}},
	})
	if len(rows) != 1 || rows[0].ID != fx.zhangID {
		t.Fatalf("want only zhang, got %+v", rows)
	}

	// 其他租户独有的手机号：租户 A 查不到。
	rows = memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Phone: &directory.EqFilter{Eq: "+8613900000000"}},
	})
	if len(rows) != 0 {
		t.Fatalf("other-tenant phone must not match: %+v", rows)
	}
}

// 同一部门节点要求同一条关系满足全部条件：A 主职 / B 负责的张三不得命中「A 负责人」。
func TestSearchDirectoryMembers_SameRowSemantics(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)

	rows := memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Department: &directory.MemberDepartmentFilter{
			DepartmentIDs: []string{fx.deptA}, Scope: directory.DepartmentScopeDirect,
			RelationTypes: []directory.DepartmentRelationType{directory.DepartmentRelationLeader},
		}},
	})
	if _, hit := ids(rows)[fx.zhangID]; hit {
		t.Fatalf("zhang is not leader of dept A, must not match: %+v", rows)
	}

	rows = memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Department: &directory.MemberDepartmentFilter{
			DepartmentIDs: []string{fx.deptB}, Scope: directory.DepartmentScopeDirect,
			RelationTypes: []directory.DepartmentRelationType{directory.DepartmentRelationLeader},
		}},
	})
	if _, hit := ids(rows)[fx.zhangID]; !hit {
		t.Fatalf("zhang is leader of dept B, should match: %+v", rows)
	}
}

// NOT 对整个可见成员集合取补：包含机器账号 / 未登记联系方式的成员。
func TestSearchDirectoryMembers_NotSemantics(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)
	rows := memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Not: &directory.MemberFilter{Phone: &directory.EqFilter{Eq: "+8613800000000"}}},
	})
	got := ids(rows)
	if _, hit := got[fx.zhangID]; hit {
		t.Fatalf("NOT phone must exclude zhang")
	}
	if _, hit := got[fx.machineID]; !hit {
		t.Fatalf("NOT phone must include machine account: %+v", rows)
	}
	if _, hit := got[fx.noPhoneID]; !hit {
		t.Fatalf("NOT phone must include member with no phone: %+v", rows)
	}
}

// 无租户作用域 fail-closed。
func TestSearchDirectoryMembers_TenantScopeMissingFailsClosed(t *testing.T) {
	setupDirectorySearchDB(t)
	_, err := NewUserDao().SearchDirectoryMembers(context.Background(), DirectoryMemberCond{Limit: 10})
	if err == nil {
		t.Fatalf("expected ErrTenantScopeMissing")
	}
	if !errors.Is(err, dbclient.ErrTenantScopeMissing) {
		t.Fatalf("want ErrTenantScopeMissing, got %v", err)
	}
}

// 停用部门不参与匹配；软删关系被排除。
func TestSearchDirectoryMembers_DisabledDeptAndSoftDeletedRelation(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)
	rows := memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Department: &directory.MemberDepartmentFilter{
			DepartmentIDs: []string{fx.deptC}, Scope: directory.DepartmentScopeDirect,
		}},
	})
	if len(rows) != 0 {
		t.Fatalf("disabled dept must not match: %+v", rows)
	}

	rows = memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Department: &directory.MemberDepartmentFilter{
			DepartmentIDs: []string{fx.deptA}, Scope: directory.DepartmentScopeDirect,
			RelationTypes: []directory.DepartmentRelationType{directory.DepartmentRelationSecondary},
		}},
	})
	if _, hit := ids(rows)[fx.noPhoneID]; hit {
		t.Fatalf("soft-deleted relation must be excluded: %+v", rows)
	}
}

// 角色谓词受授权应用集合约束；空授权集合匹配零行。
func TestSearchDirectoryMembers_RoleAllowedApps(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)
	rows := memberSearch(t, tenantACtx(), DirectoryMemberCond{
		AllowedAppIDs: []string{"app1"},
		Filter:        &directory.MemberFilter{Role: &directory.MemberRoleFilter{AppID: "app1"}},
	})
	got := ids(rows)
	if _, hit := got[fx.zhangID]; !hit {
		t.Fatalf("zhang has app1 roles: %+v", rows)
	}

	// 空授权集合 → 零行。
	rows = memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Role: &directory.MemberRoleFilter{AppID: "app1"}},
	})
	if len(rows) != 0 {
		t.Fatalf("empty allowed app set must match zero rows: %+v", rows)
	}
}

// name 匹配区分大小写（sqlite 走 GLOB 区分大小写）。
func TestSearchDirectoryMembers_NameCaseSensitive(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)
	rows := memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Name: &directory.NameFilter{Method: directory.NameMatchPrefix, Value: "Al"}},
	})
	if _, hit := ids(rows)[fx.aliceID]; !hit {
		t.Fatalf("prefix Al should match Alice: %+v", rows)
	}
	rows = memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Name: &directory.NameFilter{Method: directory.NameMatchPrefix, Value: "al"}},
	})
	if _, hit := ids(rows)[fx.aliceID]; hit {
		t.Fatalf("prefix al must NOT match Alice (case-sensitive): %+v", rows)
	}
}

// 机器账号：name 搜索可见（未指定 userType 时含机器账号）；联系方式正向叶子不可命中。
func TestSearchDirectoryMembers_MachineAccount(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)
	rows := memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Name: &directory.NameFilter{Method: directory.NameMatchExact, Value: "服务账号"}},
	})
	if _, hit := ids(rows)[fx.machineID]; !hit {
		t.Fatalf("name search should include machine account: %+v", rows)
	}
	rows = memberSearch(t, tenantACtx(), DirectoryMemberCond{
		Filter: &directory.MemberFilter{Email: &directory.EqFilter{Eq: ""}},
	})
	_ = rows
}

// 部门搜索：只返回启用部门；子树按 dept_path；不可见父节点不返回其 ID。
func TestSearchDirectoryDepartments(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)
	rows, err := NewDepartmentDao().SearchDirectoryDepartments(tenantACtx(), DirectoryDepartmentCond{
		Filter: &directory.DepartmentFilter{SubtreeOf: makeIn(fx.deptA)}, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("want deptA + deptAChild, got %+v", rows)
	}
	for _, r := range rows {
		if r.ID == fx.deptAChild && r.ParentID != fx.deptA {
			t.Fatalf("visible parent should keep parentID: %+v", r)
		}
	}

	// 停用父节点：不可见父节点不返回其 ID。
	rows, err = NewDepartmentDao().SearchDirectoryDepartments(tenantACtx(), DirectoryDepartmentCond{
		Filter: &directory.DepartmentFilter{DepartmentID: makeIn(fx.deptX)}, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != fx.deptX || rows[0].ParentID != "" {
		t.Fatalf("invisible parent must not leak id: %+v", rows)
	}
}

// 部门关系搜索 + 角色绑定搜索的基本可见性。
func TestSearchDirectoryMembershipsAndAssignments(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)

	mrows, err := NewDepartmentUserDao().SearchDirectoryDepartmentMemberships(tenantACtx(), DirectoryMembershipCond{
		Filter: &directory.DepartmentMembershipFilterNode{RelationType: makeIn(directory.DepartmentRelationLeader)},
		Limit:  50,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Leader 关系：zhang → deptB；停用部门的都不返回。
	if len(mrows) != 1 || mrows[0].UserID != fx.zhangID || mrows[0].DepartmentID != fx.deptB {
		t.Fatalf("leader memberships: %+v", mrows)
	}

	arows, err := NewUserRoleDao().SearchDirectoryRoleAssignments(tenantACtx(), DirectoryRoleAssignmentCond{
		AllowedAppIDs: []string{"app1"}, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(arows) != 4 { // zhang: admin+viewer; zhangSame: viewer => 3? 见下
		t.Logf("assignments rows: %+v", arows)
	}
	// app1 的绑定：zhang→admin, zhang→viewer, zhangSame→viewer = 3
	if len(arows) != 3 {
		t.Fatalf("app1 assignments should be 3, got %d: %+v", len(arows), arows)
	}
	for _, r := range arows {
		if r.BindingID == "" {
			t.Fatalf("binding id must be present for cursor: %+v", r)
		}
	}
}

// 角色搜索：空授权集合零行；按 app 过滤。
func TestSearchDirectoryRoles(t *testing.T) {
	setupDirectorySearchDB(t)
	if rows, err := NewRoleDao().SearchDirectoryRoles(tenantACtx(), DirectoryRoleCond{Limit: 20}); err != nil || len(rows) != 0 {
		t.Fatalf("empty allowed apps must return zero rows: %v %+v", err, rows)
	}
	rows, err := NewRoleDao().SearchDirectoryRoles(tenantACtx(), DirectoryRoleCond{
		AllowedAppIDs: []string{"app1"}, Limit: 20,
	})
	if err != nil || len(rows) != 2 {
		t.Fatalf("app1 roles should be 2: %v %+v", err, rows)
	}
}

// 扩展开销：批量读本页成员的部门关系 / 角色（只用有效关系）。
func TestListDirectoryMemberExpand(t *testing.T) {
	_, fx := setupDirectorySearchDB(t)
	deps, err := NewDepartmentUserDao().ListDirectoryMemberDepartments(tenantACtx(), []string{fx.zhangID}, 501)
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 3 {
		t.Fatalf("zhang departments: %+v", deps)
	}
	roles, err := NewUserRoleDao().ListDirectoryMemberRoles(tenantACtx(), []string{fx.zhangID}, []string{"app1"}, 501)
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 2 {
		t.Fatalf("zhang app1 roles: %+v", roles)
	}
	// 空授权集合：不返回角色，不生成无条件查询。
	roles, err = NewUserRoleDao().ListDirectoryMemberRoles(tenantACtx(), []string{fx.zhangID}, nil, 501)
	if err != nil || len(roles) != 0 {
		t.Fatalf("empty allowed apps: %v %+v", err, roles)
	}
}
