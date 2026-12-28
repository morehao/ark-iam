package svctenant

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/gerror"
)

// setupTenantLoginMethodEnv 迁移建租户/更新/列表所需的全部表，并预置内置应用与菜单。
func setupTenantLoginMethodEnv(t *testing.T) *gorm.DB {
	t.Helper()
	db := testutil.SetupSQLite(t,
		&model.TenantEntity{},
		&model.DepartmentEntity{},
		&model.PersonEntity{},
		&model.UserEntity{},
		&model.DepartmentUserEntity{},
		&model.ApplicationEntity{},
		&model.MenuEntity{},
		&model.RoleEntity{},
		&model.RoleMenuEntity{},
		&model.TenantApplicationEntity{},
		&model.UserRoleEntity{},
		&model.UserApplicationEntity{},
		&model.RefreshTokenEntity{},
		&model.DomainEntity{},
		&model.ConsoleBindingEntity{},
		&model.ApplicationClientEntity{},
	)
	seedTenantAdminApp(t, db)
	return db
}

// loadTenantEntity 读取租户落库实体（登录方式断言用）。
func loadTenantEntity(t *testing.T, tenantID string) *model.TenantEntity {
	t.Helper()
	got, err := dao.NewTenantDao().GetByID(dbclient.CrossTenantContext(context.Background()), tenantID)
	require.NoError(t, err)
	require.NotNil(t, got)
	return got
}

// invalidTenantLoginMethodCases 当前不支持的登录方式：未实现的验证码组合、旧标识类型值、
// 未知值以及大小写不匹配；D 租户创建/更新均必须拒绝（100213）。
func invalidTenantLoginMethodCases() []model.LoginMethodList {
	return []model.LoginMethodList{
		{model.LoginMethod("whatsapp")},
		{model.LoginMethodUsernamePassword, model.LoginMethod("line")},
		{model.LoginMethod("email_otp")},
		{model.LoginMethod("phone_otp")},
		{model.LoginMethod("username")},
		{model.LoginMethod("email")},
		{model.LoginMethod("phone")},
		{model.LoginMethodEmailPassword, model.LoginMethod("email_otp")},
		{model.LoginMethodPhonePassword, model.LoginMethod("phone_otp")},
	}
}

// newDedicatedTenantCreateReq 构造带登录方式配置的 D 租户创建入参。
func newDedicatedTenantCreateReq(name, email, primaryDomain string, methods model.LoginMethodList) *dtotenant.TenantCreateReq {
	req := newTenantCreateReq(name, email)
	req.IsolationMode = model.TenantIsolationDedicated
	req.PrimaryDomain = primaryDomain
	req.LoginMethods = methods
	return req
}

// newDedicatedTenantUpdateReq 构造 D 租户通用 PUT 入参（status 与原值一致以通过 D 守卫）。
func newDedicatedTenantUpdateReq(tenantID string, methods model.LoginMethodList, op func(op *dtotenant.TenantUpdateReq)) *dtotenant.TenantUpdateReq {
	req := &dtotenant.TenantUpdateReq{TenantID: tenantID}
	req.Name = "Acme D"
	req.Type = model.TenantTypeCustomer
	req.Status = model.TenantStatusProvisioning
	req.LoginMethods = methods
	if op != nil {
		op(req)
	}
	return req
}

// findTenantInPage 在租户分页结果里按 ID 找一项。
func findTenantInPage(t *testing.T, svc TenantSvc, tenantID string) dtotenant.TenantPageListItem {
	t.Helper()
	ctx := newTenantScopeGinCtx("")
	resp, err := svc.PageList(requestCtx(ctx), &dtotenant.TenantPageListReq{Page: 1, PageSize: 50})
	require.NoError(t, err)
	for _, item := range resp.List {
		if item.TenantID == tenantID {
			return item
		}
	}
	t.Fatalf("tenant %s not found in page list", tenantID)
	return dtotenant.TenantPageListItem{}
}

// TestTenantLoginMethodsDedicatedCreateUpdateAndRead D（dedicated）租户创建/更新配置读写：
// 创建指定子集归一化落库；更新子集、省略不修改、显式 [] 全关；Detail/PageList 回显；
// 非法值（含未实现的 OTP 组合与旧标识类型值）100213 且不落库/不改库。
func TestTenantLoginMethodsDedicatedCreateUpdateAndRead(t *testing.T) {
	setupTenantLoginMethodEnv(t)
	svc := &tenantSvc{db: dbclient.IamDB}
	ctx := newTenantScopeGinCtx("")

	// D 创建：传 {phone_password, username_password}（无序、重复），归一化为 username_password → phone_password 落库
	createReq := newDedicatedTenantCreateReq("Acme D", "admin@acme-d.com", "login.acme.com", model.LoginMethodList{
		model.LoginMethodPhonePassword, model.LoginMethodUsernamePassword, model.LoginMethodUsernamePassword,
	})
	createReq.Operator = operatorOf(ctx)
	created, err := svc.Create(requestCtx(ctx), createReq)
	require.NoError(t, err)
	tenantID := created.TenantID

	stored := loadTenantEntity(t, tenantID)
	wantSubset := model.LoginMethodList{model.LoginMethodUsernamePassword, model.LoginMethodPhonePassword}
	require.Equal(t, wantSubset, stored.AllowedLoginMethods())
	require.Equal(t, model.TenantUsernamePasswordLoginPolicyEnable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.TenantEmailPasswordLoginPolicyDisable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.TenantPhonePasswordLoginPolicyEnable, stored.AllowPhonePasswordLogin)

	// Detail 回显
	detail, err := svc.Detail(requestCtx(ctx), &dtotenant.TenantDetailReq{TenantID: tenantID})
	require.NoError(t, err)
	require.Equal(t, wantSubset, detail.LoginMethods)
	// PageList 回显
	require.Equal(t, wantSubset, findTenantInPage(t, svc, tenantID).LoginMethods)

	// 更新为子集 {email_password}
	updateReq := newDedicatedTenantUpdateReq(tenantID, model.LoginMethodList{model.LoginMethodEmailPassword}, func(op *dtotenant.TenantUpdateReq) {
		op.Operator = operatorOf(ctx)
	})
	require.NoError(t, svc.Update(requestCtx(ctx), updateReq))
	stored = loadTenantEntity(t, tenantID)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, stored.AllowedLoginMethods())
	require.Equal(t, model.TenantUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.TenantEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.TenantPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)
	detail, err = svc.Detail(requestCtx(ctx), &dtotenant.TenantDetailReq{TenantID: tenantID})
	require.NoError(t, err)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, detail.LoginMethods)

	// 省略（nil）不修改：仍为 {email_password}，且三个开关列保持不变
	updateReq = newDedicatedTenantUpdateReq(tenantID, nil, func(op *dtotenant.TenantUpdateReq) {
		op.Operator = operatorOf(ctx)
	})
	require.NoError(t, svc.Update(requestCtx(ctx), updateReq))
	stored = loadTenantEntity(t, tenantID)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, stored.AllowedLoginMethods())
	require.Equal(t, model.TenantUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.TenantEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.TenantPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)

	// 显式 [] 全部关闭
	updateReq = newDedicatedTenantUpdateReq(tenantID, model.LoginMethodList{}, func(op *dtotenant.TenantUpdateReq) {
		op.Operator = operatorOf(ctx)
	})
	require.NoError(t, svc.Update(requestCtx(ctx), updateReq))
	stored = loadTenantEntity(t, tenantID)
	require.NotNil(t, stored.AllowedLoginMethods())
	require.Empty(t, stored.AllowedLoginMethods())
	require.Equal(t, model.TenantUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.TenantEmailPasswordLoginPolicyDisable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.TenantPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)
	detail, err = svc.Detail(requestCtx(ctx), &dtotenant.TenantDetailReq{TenantID: tenantID})
	require.NoError(t, err)
	require.NotNil(t, detail.LoginMethods)
	require.Empty(t, detail.LoginMethods)
	raw, err := json.Marshal(detail)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"loginMethods":[]`)
	require.NotNil(t, findTenantInPage(t, svc, tenantID).LoginMethods)
	require.Empty(t, findTenantInPage(t, svc, tenantID).LoginMethods)

	// 非法值拒绝（100213），且不修改既有配置（仍为全关）
	for i, methods := range invalidTenantLoginMethodCases() {
		updateReq = newDedicatedTenantUpdateReq(tenantID, methods, func(op *dtotenant.TenantUpdateReq) {
			op.Operator = operatorOf(ctx)
		})
		err = svc.Update(requestCtx(ctx), updateReq)
		require.Error(t, err, "case %d: %v", i, methods)
		require.Equal(t, int(code.TenantLoginMethodsInvalidError), gerror.GetCode(err), "case %d: %v", i, methods)
		stored = loadTenantEntity(t, tenantID)
		require.Empty(t, stored.AllowedLoginMethods(), "case %d: %v", i, methods)
		require.Equal(t, model.TenantUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin, "case %d: %v", i, methods)
		require.Equal(t, model.TenantEmailPasswordLoginPolicyDisable, stored.AllowEmailPasswordLogin, "case %d: %v", i, methods)
		require.Equal(t, model.TenantPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin, "case %d: %v", i, methods)
	}

	// 开启 {phone_password} 后，非法更新（未实现 OTP 组合与旧标识类型值）仍拒绝且保留既有配置
	updateReq = newDedicatedTenantUpdateReq(tenantID, model.LoginMethodList{model.LoginMethodPhonePassword}, func(op *dtotenant.TenantUpdateReq) {
		op.Operator = operatorOf(ctx)
	})
	require.NoError(t, svc.Update(requestCtx(ctx), updateReq))
	for _, methods := range []model.LoginMethodList{
		{model.LoginMethodEmailPassword, model.LoginMethod("email_otp")},
		{model.LoginMethod("phone_otp")},
		{model.LoginMethod("username")},
		{model.LoginMethod("email")},
		{model.LoginMethod("phone")},
	} {
		updateReq = newDedicatedTenantUpdateReq(tenantID, methods, func(op *dtotenant.TenantUpdateReq) {
			op.Operator = operatorOf(ctx)
		})
		err = svc.Update(requestCtx(ctx), updateReq)
		require.Error(t, err)
		require.Equal(t, int(code.TenantLoginMethodsInvalidError), gerror.GetCode(err))
		stored = loadTenantEntity(t, tenantID)
		require.Equal(t, model.LoginMethodList{model.LoginMethodPhonePassword}, stored.AllowedLoginMethods())
		require.Equal(t, model.TenantUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
		require.Equal(t, model.TenantEmailPasswordLoginPolicyDisable, stored.AllowEmailPasswordLogin)
		require.Equal(t, model.TenantPhonePasswordLoginPolicyEnable, stored.AllowPhonePasswordLogin)
	}
}

// TestTenantCreateDedicatedDefaultLoginMethods D 租户创建省略 loginMethods（nil）= 全部允许。
func TestTenantCreateDedicatedDefaultLoginMethods(t *testing.T) {
	setupTenantLoginMethodEnv(t)
	svc := &tenantSvc{db: dbclient.IamDB}
	ctx := newTenantScopeGinCtx("")

	createReq := newDedicatedTenantCreateReq("Acme D", "admin@acme-d.com", "login.acme.com", nil)
	createReq.Operator = operatorOf(ctx)
	created, err := svc.Create(requestCtx(ctx), createReq)
	require.NoError(t, err)

	stored := loadTenantEntity(t, created.TenantID)
	require.Equal(t, model.AllLoginMethods(), stored.AllowedLoginMethods())
	require.Equal(t, model.TenantUsernamePasswordLoginPolicyEnable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.TenantEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.TenantPhonePasswordLoginPolicyEnable, stored.AllowPhonePasswordLogin)

	detail, err := svc.Detail(requestCtx(ctx), &dtotenant.TenantDetailReq{TenantID: created.TenantID})
	require.NoError(t, err)
	require.Equal(t, model.AllLoginMethods(), detail.LoginMethods)
}

// TestTenantCreateDedicatedRejectsInvalidLoginMethods D 租户创建传非法登录方式
// （含未实现的 email_otp/phone_otp 与旧标识类型值 username/email/phone）必须被拒（100213），且不落库。
func TestTenantCreateDedicatedRejectsInvalidLoginMethods(t *testing.T) {
	db := setupTenantLoginMethodEnv(t)
	svc := &tenantSvc{db: dbclient.IamDB}
	ctx := newTenantScopeGinCtx("")

	for i, methods := range invalidTenantLoginMethodCases() {
		createReq := newDedicatedTenantCreateReq("Acme D", "admin@acme-d.com", "login.acme.com", methods)
		createReq.Operator = operatorOf(ctx)
		_, err := svc.Create(requestCtx(ctx), createReq)
		require.Error(t, err, "case %d: %v", i, methods)
		require.Equal(t, int(code.TenantLoginMethodsInvalidError), gerror.GetCode(err), "case %d: %v", i, methods)

		require.Zero(t, countEntities(t, db, &model.TenantEntity{}, "1 = 1"), "case %d: %v", i, methods)
	}
}

// TestTenantLoginMethodsSharedRejected shared 租户不可配置登录方式：
// 创建/更新传非 nil（含显式 []）一律 100213；省略时既不拒写，也不覆盖已有开关列；
// Detail/PageList 回显（默认全部允许）。
func TestTenantLoginMethodsSharedRejected(t *testing.T) {
	db := setupTenantLoginMethodEnv(t)
	svc := &tenantSvc{db: dbclient.IamDB}
	ctx := newTenantScopeGinCtx("")

	// shared 创建传非 nil（子集 / 显式空集）→ 100213，不落库
	for _, methods := range []model.LoginMethodList{
		{model.LoginMethodUsernamePassword},
		{},
	} {
		createReq := newTenantCreateReq("Shared Co", "admin@shared.com")
		createReq.LoginMethods = methods
		createReq.Operator = operatorOf(ctx)
		_, err := svc.Create(requestCtx(ctx), createReq)
		require.Error(t, err)
		require.Equal(t, int(code.TenantLoginMethodsInvalidError), gerror.GetCode(err))
	}
	require.Zero(t, countEntities(t, db, &model.TenantEntity{}, "1 = 1"))

	// shared 创建省略 loginMethods → 成功，默认全部允许
	createReq := newTenantCreateReq("Shared Co", "admin@shared.com")
	createReq.Operator = operatorOf(ctx)
	created, err := svc.Create(requestCtx(ctx), createReq)
	require.NoError(t, err)
	tenantID := created.TenantID

	stored := loadTenantEntity(t, tenantID)
	require.Equal(t, model.AllLoginMethods(), stored.AllowedLoginMethods())
	require.Equal(t, model.TenantUsernamePasswordLoginPolicyEnable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.TenantEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.TenantPhonePasswordLoginPolicyEnable, stored.AllowPhonePasswordLogin)

	// Detail/PageList 回显默认全部允许
	detail, err := svc.Detail(requestCtx(ctx), &dtotenant.TenantDetailReq{TenantID: tenantID})
	require.NoError(t, err)
	require.Equal(t, model.AllLoginMethods(), detail.LoginMethods)
	require.Equal(t, model.AllLoginMethods(), findTenantInPage(t, svc, tenantID).LoginMethods)

	// shared 更新传非 nil（子集 / 显式空集）→ 100213，且不修改既有配置
	for _, methods := range []model.LoginMethodList{
		{model.LoginMethodEmailPassword},
		{},
	} {
		updateReq := &dtotenant.TenantUpdateReq{TenantID: tenantID}
		updateReq.Name = "Shared Co"
		updateReq.Type = model.TenantTypeCustomer
		updateReq.Status = model.TenantStatusActive
		updateReq.LoginMethods = methods
		updateReq.Operator = operatorOf(ctx)
		err := svc.Update(requestCtx(ctx), updateReq)
		require.Error(t, err)
		require.Equal(t, int(code.TenantLoginMethodsInvalidError), gerror.GetCode(err))
	}
	stored = loadTenantEntity(t, tenantID)
	require.Equal(t, model.AllLoginMethods(), stored.AllowedLoginMethods())

	// shared 更新省略 loginMethods 时不得用默认值覆盖已有开关列：
	// 先把库里的用户名+密码开关改为 disable，再走通用 PUT，列值必须保持不变。
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Model(&model.TenantEntity{}).
		Where("id = ?", tenantID).
		Update("allow_username_password_login", model.TenantUsernamePasswordLoginPolicyDisable).Error)

	updateReq := &dtotenant.TenantUpdateReq{TenantID: tenantID}
	updateReq.Name = "Shared Co Renamed"
	updateReq.Type = model.TenantTypeCustomer
	updateReq.Status = model.TenantStatusActive
	updateReq.Operator = operatorOf(ctx)
	require.NoError(t, svc.Update(requestCtx(ctx), updateReq))

	stored = loadTenantEntity(t, tenantID)
	require.Equal(t, model.TenantUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.TenantEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.TenantPhonePasswordLoginPolicyEnable, stored.AllowPhonePasswordLogin)
	require.Equal(t, "Shared Co Renamed", stored.Name)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword, model.LoginMethodPhonePassword}, stored.AllowedLoginMethods())
}
