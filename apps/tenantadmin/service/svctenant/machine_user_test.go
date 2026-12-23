package svctenant

import (
	"context"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/biz/gcontext"
)

// seedTestOperator 播种租户 tenantID 下的真实操作者；super=true 时授予内置超级角色。
func seedTestOperator(t *testing.T, tenantID string, super bool) *model.UserEntity {
	t.Helper()
	db := dbclient.IamDB(context.Background())
	op := &model.UserEntity{
		TenantID: tenantID,
		UserType: model.UserTypeMember,
		Name:     "operator",
	}
	if err := db.Create(op).Error; err != nil {
		t.Fatalf("seed operator: %v", err)
	}
	if !super {
		return op
	}
	role := &model.RoleEntity{
		TenantID:  tenantID,
		AppID:     "app-admin",
		Name:      "测试超级角色",
		Source:    model.RoleSourceBuiltin,
		AdminType: model.SysAdminTypeAdmin,
	}
	if err := db.Create(role).Error; err != nil {
		t.Fatalf("seed super role: %v", err)
	}
	ur := &model.UserRoleEntity{TenantID: tenantID, UserID: op.ID, RoleID: role.ID}
	if err := db.Create(ur).Error; err != nil {
		t.Fatalf("bind super role: %v", err)
	}
	return op
}

// newTestTenantCtx 构造测试用 gin 上下文：写入租户作用域与 userID 投影，形同生产鉴权中间件。
// 挂上真实 Request，service 内的 ctx.Request.Context() 才能透传作用域（生产链路必有）。
func newTestTenantCtx(tenantID, userID string) *gin.Context {
	ctx, _ := gin.CreateTestContext(nil)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	ctx.Set(gcontext.KeyTenantID, tenantID)
	gincontext.SetTenantScope(ctx, gcontext.CurrentScope(tenantID))
	ctx.Set(gcontext.KeyUserID, userID)
	return ctx
}

// seedTestDept 播种租户下的部门节点。
func seedTestDept(t *testing.T, tenantID, name string) *model.DepartmentEntity {
	t.Helper()
	db := dbclient.IamDB(context.Background())
	dept := &model.DepartmentEntity{
		TenantID: tenantID,
		ParentID: "",
		Name:     name,
		Sort:     0,
		Status:   model.DeptNodeStatusEnable,
	}
	if err := db.Create(dept).Error; err != nil {
		t.Fatalf("seed dept %s: %v", name, err)
	}
	return dept
}

// TestMachineUserDeptLifecycleAndGuards 覆盖服务账号部门归属生命周期与守卫：
// 创建(需 super+主部门) → 列表主部门 → 详情归属 → 改主部门/清参与 → 挂起 → 角色(禁授 super) →
// 删除(有有效凭据拒绝;成功后级联清理凭据/角色与部门关系)。
func TestMachineUserDeptLifecycleAndGuards(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.UserEntity{}, &model.RoleEntity{}, &model.UserRoleEntity{}, &model.UserApplicationEntity{},
		&model.ApplicationEntity{}, &model.ServiceAccountCredentialEntity{}, &model.ServiceAccountScopeEntity{}, &model.PersonEntity{},
		&model.DepartmentEntity{}, &model.DepartmentUserEntity{})
	tenantID := "t1"
	adminOp := seedTestOperator(t, tenantID, true)
	memberOp := seedTestOperator(t, tenantID, false)
	rd := seedTestDept(t, tenantID, "研发部")
	op := seedTestDept(t, tenantID, "运维部")
	fin := seedTestDept(t, tenantID, "财务部")

	svc := NewMachineUserSvc(nil)

	// 非 super 创建被拒
	_, err := svc.Create(requestCtx(newTestTenantCtx(tenantID, memberOp.ID)), &dtotenant.MachineUserCreateReq{
		Name:                "forbidden",
		PrimaryDepartmentID: rd.ID,
	})
	if err != code.GetError(code.UserSystemAdminRequiredError) {
		t.Fatalf("member create: want system admin required, got %v", err)
	}
	// 缺主部门被拒（主部门为单值入参，"多主部门"在类型层面已不可表达）
	if _, err := svc.Create(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserCreateReq{Name: "no-dept", Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != code.GetError(code.MachineUserDepartmentRequiredError) {
		t.Fatalf("create without primary dept: want dept required, got %v", err)
	}
	// 跨租户部门被拒
	if _, err := svc.Create(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserCreateReq{
		Name: "cross", PrimaryDepartmentID: "dept-other-tenant",
		Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID)),
	}); err != code.GetError(code.DepartmentNotExistError) {
		t.Fatalf("create with foreign dept: want not exist, got %v", err)
	}

	// super 创建：主部门 rd + 参与 op
	created, err := svc.Create(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserCreateReq{
		Name: "svc-pay", Description: "支付回调", PrimaryDepartmentID: rd.ID, SecondaryDepartmentIDs: []string{op.ID},
		Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID)),
	})
	if err != nil {
		t.Fatalf("create machine user: %v", err)
	}
	machineID := created.MachineUserID

	// 部门归属落库：1 primary(rd) + 1 secondary(op)
	relList, err := dao.NewDepartmentUserDao().GetListByCond(newTestTenantCtx(tenantID, adminOp.ID), &dao.DepartmentUserCond{TenantID: tenantID, UserID: machineID})
	if err != nil {
		t.Fatalf("query dept relations: %v", err)
	}
	byType := map[model.DeptUserRelationType]string{}
	for _, r := range relList {
		byType[r.RelationType] = r.DepartmentID
	}
	if byType[model.DeptUserRelationPrimary] != rd.ID || byType[model.DeptUserRelationSecondary] != op.ID {
		t.Fatalf("dept relations mismatch: %+v", byType)
	}

	// 列表：主部门名称回填
	page, err := svc.PageList(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserPageListReq{Name: "svc-pay"})
	if err != nil {
		t.Fatalf("page list: %v", err)
	}
	if page.Total != 1 || page.List[0].MachineUserID != machineID ||
		page.List[0].PrimaryDepartmentID != rd.ID || page.List[0].PrimaryDepartmentName != "研发部" {
		t.Fatalf("page list mismatch: %+v", page)
	}
	// 列表必须同时回传创建时间与更新时间（前端「创建时间」「更新时间」两列直读）
	if item := page.List[0]; item.CreatedAt <= 0 || item.UpdatedAt <= 0 {
		t.Fatalf("createdAt/updatedAt not returned: %+v", item)
	}
	// 状态枚举筛选：空串=不过滤；命中白名单按状态过滤；非法枚举被拒
	page, err = svc.PageList(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserPageListReq{Status: model.UserStatusActive})
	if err != nil {
		t.Fatalf("page list active: %v", err)
	}
	if page.Total != 1 || page.List[0].Status != model.UserStatusActive {
		t.Fatalf("active filter mismatch: %+v", page)
	}
	page, err = svc.PageList(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserPageListReq{Status: model.UserStatusSuspended})
	if err != nil {
		t.Fatalf("page list suspended: %v", err)
	}
	if page.Total != 0 {
		t.Fatalf("suspended filter should be empty, got %d", page.Total)
	}
	if _, err := svc.PageList(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserPageListReq{Status: model.UserStatus("bogus")}); err != code.GetError(code.MachineUserGetPageListError) {
		t.Fatalf("page list with invalid status: want %v, got %v", code.GetError(code.MachineUserGetPageListError), err)
	}

	// 详情：部门归属 + 角色
	detail, err := svc.Detail(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserDetailReq{MachineUserID: machineID})
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if detail.Name != "svc-pay" || len(detail.Roles) != 0 {
		t.Fatalf("detail mismatch: %+v", detail)
	}
	foundPrimary, foundSecondary := false, false
	for _, dept := range detail.Departments {
		switch dept.RelationType {
		case model.DeptUserRelationPrimary:
			foundPrimary = dept.DepartmentID == rd.ID
		case model.DeptUserRelationSecondary:
			foundSecondary = dept.DepartmentID == op.ID
		}
	}
	if !foundPrimary || !foundSecondary {
		t.Fatalf("detail departments mismatch: %+v", detail.Departments)
	}

	// 更新：改主部门→fin、参与部门全量替换为 [op, fin]
	newSecondary := []string{op.ID, fin.ID}
	if err := svc.Update(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserUpdateReq{
		MachineUserID: machineID, Name: "svc-pay-v2", Description: "支付回调V2",
		PrimaryDepartmentID: &fin.ID, SecondaryDepartmentIDs: &newSecondary,
		Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID)),
	}); err != nil {
		t.Fatalf("update dept: %v", err)
	}
	relList, err = dao.NewDepartmentUserDao().GetListByCond(newTestTenantCtx(tenantID, adminOp.ID), &dao.DepartmentUserCond{TenantID: tenantID, UserID: machineID})
	if err != nil {
		t.Fatalf("re-query dept relations: %v", err)
	}
	byType = map[model.DeptUserRelationType]string{}
	for _, r := range relList {
		byType[r.RelationType] = r.DepartmentID
	}
	if byType[model.DeptUserRelationPrimary] != fin.ID {
		t.Fatalf("primary should move to fin, got %s", byType[model.DeptUserRelationPrimary])
	}

	// 主部门不可清空
	if err := svc.Update(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserUpdateReq{
		MachineUserID: machineID, Name: "svc-pay-v2", PrimaryDepartmentID: strPtr(""),
		Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID)),
	}); err != code.GetError(code.MachineUserDepartmentRequiredError) {
		t.Fatalf("clear primary: want dept required, got %v", err)
	}
	// 挂起
	if err := svc.UpdateStatus(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserStatusReq{MachineUserID: machineID, Status: model.UserStatusSuspended, Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	reloaded, err := dao.NewUserDao().GetByID(newTestTenantCtx(tenantID, adminOp.ID), machineID)
	if err != nil || reloaded == nil {
		t.Fatalf("reload machine user: %v", err)
	}
	if reloaded.Name != "svc-pay-v2" || reloaded.Status != model.UserStatusSuspended {
		t.Fatalf("reload mismatch: %+v", reloaded)
	}

	// 非法枚举值被拒（service 入口白名单校验），且不落库
	if err := svc.UpdateStatus(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserStatusReq{MachineUserID: machineID, Status: model.UserStatus("bogus"), Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != code.GetError(code.MachineUserStatusUpdateError) {
		t.Fatalf("invalid status: want %v, got %v", code.GetError(code.MachineUserStatusUpdateError), err)
	}
	if err := svc.UpdateStatus(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserStatusReq{MachineUserID: machineID, Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != code.GetError(code.MachineUserStatusUpdateError) {
		t.Fatalf("empty status: want %v, got %v", code.GetError(code.MachineUserStatusUpdateError), err)
	}
	reloaded, err = dao.NewUserDao().GetByID(newTestTenantCtx(tenantID, adminOp.ID), machineID)
	if err != nil || reloaded == nil {
		t.Fatalf("reload machine user after invalid status: %v", err)
	}
	if reloaded.Status != model.UserStatusSuspended {
		t.Fatalf("invalid status must not change stored value, got %q", reloaded.Status)
	}

	// 普通角色可授、super 角色禁授（按应用授权：role.app_id 须与 req.AppID 一致）
	devRole := &model.RoleEntity{
		TenantID: tenantID, AppID: "app-tenant", Name: "开发者",
		Source: model.RoleSourceCustom, AdminType: model.SysAdminTypeNormal,
	}
	if err := db.Create(devRole).Error; err != nil {
		t.Fatalf("seed dev role: %v", err)
	}
	if err := svc.UpdateRoles(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserRolesUpdateReq{MachineUserID: machineID, AppID: "app-tenant", RoleIDs: []string{devRole.ID}, Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != nil {
		t.Fatalf("grant dev role: %v", err)
	}
	// 不变式 I1：服务账号与真实成员同口径——授予角色即同事务补齐该应用准入（enable/role）
	machineGrant := &model.UserApplicationEntity{}
	if err := db.WithContext(newTestTenantCtx(tenantID, adminOp.ID)).
		Where("tenant_id = ? AND user_id = ? AND app_id = ?", tenantID, machineID, "app-tenant").
		First(machineGrant).Error; err != nil {
		t.Fatalf("machine app access missing after role assign: %v", err)
	}
	if machineGrant.Status != model.UserApplicationStatusEnable || machineGrant.Source != model.UserApplicationSourceRole {
		t.Fatalf("machine app access expect enable/role, got %+v", machineGrant)
	}
	adminRole := &model.RoleEntity{
		TenantID: tenantID, AppID: "app-tenant", Name: "租户管理员",
		Source: model.RoleSourceBuiltin, AdminType: model.SysAdminTypeAdmin,
	}
	if err := db.Create(adminRole).Error; err != nil {
		t.Fatalf("seed super role 2: %v", err)
	}
	if err := svc.UpdateRoles(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserRolesUpdateReq{MachineUserID: machineID, AppID: "app-tenant", RoleIDs: []string{adminRole.ID}, Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != code.GetError(code.UserAdminRoleAssignForbidden) {
		t.Fatalf("grant super role to machine: want forbidden, got %v", err)
	}

	// 按应用隔离：授另一个应用的普通角色后，原应用角色不受影响；跨应用角色拒绝
	opsRole := &model.RoleEntity{
		TenantID: tenantID, AppID: "app-other", Name: "运维",
		Source: model.RoleSourceCustom, AdminType: model.SysAdminTypeNormal,
	}
	if err := db.Create(opsRole).Error; err != nil {
		t.Fatalf("seed ops role: %v", err)
	}
	if err := svc.UpdateRoles(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserRolesUpdateReq{MachineUserID: machineID, AppID: "app-other", RoleIDs: []string{opsRole.ID}, Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != nil {
		t.Fatalf("grant ops role: %v", err)
	}
	var machRoleIDs []string
	if err := db.WithContext(newTestTenantCtx(tenantID, adminOp.ID)).Model(&model.UserRoleEntity{}).Where("tenant_id = ? AND user_id = ?", tenantID, machineID).Pluck("role_id", &machRoleIDs).Error; err != nil {
		t.Fatalf("query machine roles: %v", err)
	}
	hasRole := func(ids []string, id string) bool {
		for _, v := range ids {
			if v == id {
				return true
			}
		}
		return false
	}
	if len(machRoleIDs) != 2 || !hasRole(machRoleIDs, devRole.ID) || !hasRole(machRoleIDs, opsRole.ID) {
		t.Fatalf("expected dev+ops roles kept per-app, got %+v", machRoleIDs)
	}
	if err := svc.UpdateRoles(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserRolesUpdateReq{MachineUserID: machineID, AppID: "app-tenant", RoleIDs: []string{opsRole.ID}, Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != code.GetError(code.RoleNotExistError) {
		t.Fatalf("cross-app role grant: want RoleNotExist, got %v", err)
	}

	// 服务账号下有未撤销未过期凭据时禁止删除
	cred := &model.ServiceAccountCredentialEntity{
		TenantID: tenantID, ServiceAccountID: machineID, Name: "machine-cred",
		CredentialType: model.ServiceAccountCredentialTypeClientSecret,
		SecretHash:     "h", SecretPrefix: "prefix", ExpiresAt: time.Now().Add(time.Hour), CreatedBy: adminOp.ID,
	}
	if err := db.Create(cred).Error; err != nil {
		t.Fatalf("seed machine credential: %v", err)
	}
	if err := svc.Delete(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserDeleteReq{MachineUserID: machineID, Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != code.GetError(code.MachineUserDeleteHasValidCredentialsError) {
		t.Fatalf("delete with valid credentials: want valid-credentials forbidden, got %v", err)
	}
	// 撤销全部有效凭据后删除成功：用户软删 + 凭据/角色/部门关系级联清理
	if err := db.WithContext(newTestTenantCtx(tenantID, adminOp.ID)).Model(&model.ServiceAccountCredentialEntity{}).Where("id = ?", cred.ID).Update("revoked_at", time.Now()).Error; err != nil {
		t.Fatalf("revoke credential: %v", err)
	}
	if err := svc.Delete(requestCtx(newTestTenantCtx(tenantID, adminOp.ID)), &dtotenant.MachineUserDeleteReq{MachineUserID: machineID, Operator: operatorOf(newTestTenantCtx(tenantID, adminOp.ID))}); err != nil {
		t.Fatalf("delete machine user: %v", err)
	}
	var credDeleted int64
	if err := db.WithContext(newTestTenantCtx(tenantID, adminOp.ID)).Unscoped().Model(&model.ServiceAccountCredentialEntity{}).Where("id = ? AND deleted_at IS NOT NULL", cred.ID).Count(&credDeleted).Error; err != nil {
		t.Fatalf("count soft deleted credential: %v", err)
	}
	if credDeleted != 1 {
		t.Fatalf("credential should be soft-deleted in same tx, got %d", credDeleted)
	}
	gone, err := dao.NewUserDao().GetByID(newTestTenantCtx(tenantID, adminOp.ID), machineID)
	if err != nil {
		t.Fatalf("query deleted machine user: %v", err)
	}
	if gone != nil {
		t.Fatal("machine user should be soft-deleted")
	}
	var deptRelCount int64
	if err := db.WithContext(newTestTenantCtx(tenantID, adminOp.ID)).Model(&model.DepartmentUserEntity{}).Where("user_id = ?", machineID).Count(&deptRelCount).Error; err != nil {
		t.Fatalf("count dept relations: %v", err)
	}
	if deptRelCount != 0 {
		t.Fatalf("dept relations should be cascade cleaned, got %d", deptRelCount)
	}
	var roleRelCount int64
	if err := db.WithContext(newTestTenantCtx(tenantID, adminOp.ID)).Model(&model.UserRoleEntity{}).Where("user_id = ?", machineID).Count(&roleRelCount).Error; err != nil {
		t.Fatalf("count role relations: %v", err)
	}
	if roleRelCount != 0 {
		t.Fatalf("role relations should be cascade cleaned, got %d", roleRelCount)
	}
}

func strPtr(s string) *string {
	return &s
}

// TestServiceAccountCannotBeLeader 服务账号不可被设为主管(leader)；参与(secondary)关系允许。
func TestServiceAccountCannotBeLeader(t *testing.T) {
	testutil.SetupSQLite(t, &model.UserEntity{}, &model.DepartmentEntity{}, &model.DepartmentUserEntity{},
		&model.RoleEntity{}, &model.UserRoleEntity{})
	tenantID := "t1"
	adminOp := seedTestOperator(t, tenantID, true)
	dept := seedTestDept(t, tenantID, "研发部")
	machine := &model.UserEntity{
		TenantID: tenantID,
		UserType: model.UserTypeMachine,
		Name:     "svc-pay",
	}
	if err := dbclient.IamDB(context.Background()).Create(machine).Error; err != nil {
		t.Fatalf("seed machine: %v", err)
	}

	svc := NewDepartmentUserSvc(nil)
	ctx := newTestTenantCtx(tenantID, adminOp.ID)
	// leader：拒绝
	if _, err := svc.Create(requestCtx(ctx), &dtotenant.DepartmentUserCreateReq{
		DepartmentID: dept.ID,
		UserID:       machine.ID,
		RelationType: model.DeptUserRelationLeader,

		Operator: operatorOf(ctx)}); err != code.GetError(code.UserMemberOperationOnlyError) {
		t.Fatalf("machine as leader: want member-operation-only, got %v", err)
	}
	// secondary：允许
	if _, err := svc.Create(requestCtx(ctx), &dtotenant.DepartmentUserCreateReq{
		DepartmentID: dept.ID,
		UserID:       machine.ID,
		RelationType: model.DeptUserRelationSecondary,

		Operator: operatorOf(ctx)}); err != nil {
		t.Fatalf("machine as secondary member: %v", err)
	}
	// 已挂 primary 关系的服务账号收敛为 leader 同样拒绝
	if err := svc.Update(requestCtx(ctx), &dtotenant.DepartmentUserUpdateReq{
		DepartmentID: dept.ID,
		UserID:       machine.ID,
		RelationType: model.DeptUserRelationLeader,

		Operator: operatorOf(ctx)}); err != code.GetError(code.UserMemberOperationOnlyError) {
		t.Fatalf("converge machine to leader: want member-operation-only, got %v", err)
	}
}

// TestMachineUserUpdateRolesGrantsAppAccess 锁定 I1 在**服务账号**路径上同样成立（AC-6）：
// 服务账号与真实成员共用 user_id=user.id 的口径，本次确实授予角色时必须同事务补出
// enable/role 准入；清空角色属撤销授权，不反向撤准入（与 userSvc 的用例对称）。
func TestMachineUserUpdateRolesGrantsAppAccess(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.UserEntity{}, &model.RoleEntity{}, &model.UserRoleEntity{}, &model.UserApplicationEntity{})
	tenantID := "t1"
	adminOp := seedTestOperator(t, tenantID, true)
	ginCtx := newTestTenantCtx(tenantID, adminOp.ID)

	// 服务账号（user_type=machine，与成员同行同表）
	machine := &model.UserEntity{TenantID: tenantID, UserType: model.UserTypeMachine, Name: "svc-pay"}
	if err := db.Create(machine).Error; err != nil {
		t.Fatalf("seed machine user: %v", err)
	}
	role := &model.RoleEntity{TenantID: tenantID, AppID: "app-a", Name: "自定义角色"}
	if err := db.Create(role).Error; err != nil {
		t.Fatalf("seed role: %v", err)
	}

	svc := NewMachineUserSvc(nil)
	if err := svc.UpdateRoles(requestCtx(ginCtx), &dtotenant.MachineUserRolesUpdateReq{
		MachineUserID: machine.ID, AppID: "app-a", RoleIDs: []string{role.ID},

		Operator: operatorOf(ginCtx)}); err != nil {
		t.Fatalf("grant role to machine user: %v", err)
	}

	grant := &model.UserApplicationEntity{}
	if err := db.WithContext(dbclient.CrossTenantContext(ginCtx)).Where("tenant_id = ? AND user_id = ? AND app_id = ?", tenantID, machine.ID, "app-a").
		First(grant).Error; err != nil {
		t.Fatalf("授权后应出现准入行: %v", err)
	}
	if grant.Status != model.UserApplicationStatusEnable || grant.Source != model.UserApplicationSourceRole {
		t.Fatalf("服务账号准入应为 enable/role，got status:%s source:%s", grant.Status, grant.Source)
	}

	// 清空角色 → 准入保留（撤销授权不反向撤准入）
	if err := svc.UpdateRoles(requestCtx(ginCtx), &dtotenant.MachineUserRolesUpdateReq{
		MachineUserID: machine.ID, AppID: "app-a", RoleIDs: []string{},

		Operator: operatorOf(ginCtx)}); err != nil {
		t.Fatalf("clear machine user roles: %v", err)
	}
	kept := &model.UserApplicationEntity{}
	if err := db.WithContext(dbclient.CrossTenantContext(ginCtx)).Where("tenant_id = ? AND user_id = ? AND app_id = ?", tenantID, machine.ID, "app-a").
		First(kept).Error; err != nil {
		t.Fatalf("清空角色后准入行应保留: %v", err)
	}
	if kept.Status != model.UserApplicationStatusEnable {
		t.Fatalf("清空角色不应反向撤准入，got status:%s", kept.Status)
	}
}
