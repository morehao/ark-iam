package svcdomain

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtodomain"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
	"github.com/morehao/golib/biz/gcontext"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// newTestDB 内存 SQLite 注册 iam 库，迁移租户/域名/应用/客户端/绑定表（activate 收尾需应用/客户端/绑定表）。
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:svcdomain_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.TenantEntity{}, &model.DomainEntity{},
		&model.ApplicationEntity{}, &model.ApplicationClientEntity{}, &model.ConsoleBindingEntity{}, &model.DomainOwnershipEntity{}, &model.DomainIssuerRetirementEntity{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	// 播种内置 tenant_admin 应用：primary activate 收尾（D console client 创建）据此定位应用。
	app := &model.ApplicationEntity{Code: "tenant_admin", SeedKey: "tenant_admin", Source: model.AppSourceBuiltin}
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(app).Error; err != nil {
		t.Fatalf("seed tenant_admin app: %v", err)
	}
	return db
}

func newGinCtx(tenantID, userID string) *gin.Context {
	ctx, _ := gin.CreateTestContext(nil)
	if ctx.Request == nil {
		ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	}
	ctx.Set(gcontext.KeyTenantID, tenantID)
	gincontext.SetTenantScope(ctx, gcontext.CurrentScope(tenantID))
	ctx.Set(gcontext.KeyUserID, userID)
	return ctx
}

// seedTenant 插入租户（iam_tenant 是 skip 表，CrossTenant 写）。
func seedTenant(t *testing.T, db *gorm.DB, id string, status model.TenantStatus) {
	t.Helper()
	tn := &model.TenantEntity{Status: status, IsolationMode: model.TenantIsolationDedicated}
	tn.ID = id
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(tn).Error; err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
}

func getDomain(t *testing.T, db *gorm.DB, tenantID, id string) *model.DomainEntity {
	t.Helper()
	var d model.DomainEntity
	if err := db.WithContext(dbclient.ExplicitTenantContext(context.Background(), tenantID)).Where("id=?", id).First(&d).Error; err != nil {
		t.Fatalf("get domain: %v", err)
	}
	return &d
}

// TestDomainLifecycle 覆盖 primary draft→verified→tls_ready→active，tenant 被激活。
func TestDomainLifecycle(t *testing.T) {
	db := newTestDB(t)
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	ctx := newGinCtx("t1", "u1")
	reqCtx := requestCtx(ctx)
	svc := setFakeProber(NewDomainSvc(nil))

	cr, err := svc.Create(reqCtx, &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "login.acme.com",
		DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin,
		Operator: operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if getDomain(t, db, "t1", cr.ID).Status != model.DomainStatusDraft {
		t.Fatal("expected draft after create")
	}
	if _, err := svc.Verify(reqCtx, &dtodomain.DomainVerifyReq{DomainID: cr.ID, Operator: operatorOf(ctx)}); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if _, err := svc.TLSReady(reqCtx, &dtodomain.DomainTLSReadyReq{DomainID: cr.ID, Operator: operatorOf(ctx)}); err != nil {
		t.Fatalf("TLSReady: %v", err)
	}
	if _, err := svc.Activate(reqCtx, &dtodomain.DomainActivateReq{DomainID: cr.ID, Operator: operatorOf(ctx)}); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	d := getDomain(t, db, "t1", cr.ID)
	if d.Status != model.DomainStatusActive {
		t.Fatalf("expected active, got %s", d.Status)
	}
	// tenant 被激活 + issuer 派生
	var tn model.TenantEntity
	db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("id=?", "t1").First(&tn)
	if tn.Status != model.TenantStatusActive {
		t.Fatalf("expected tenant active, got %s", tn.Status)
	}
	if tn.Issuer != "https://login.acme.com/oidc" {
		t.Fatalf("issuer = %q", tn.Issuer)
	}
}

// TestAliasRequiresTarget 覆盖 alias 无 target 被拒。
func TestAliasRequiresTarget(t *testing.T) {
	db := newTestDB(t)
	seedTenant(t, db, "t1", model.TenantStatusActive)
	ctx := newGinCtx("t1", "u1")
	svc := setFakeProber(NewDomainSvc(nil))
	_, err := svc.Create(requestCtx(ctx), &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "sso.acme.com",
		DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin,
		Operator: operatorOf(ctx),
	})
	if err == nil {
		t.Fatal("expected error for alias without target")
	}
}

// TestPrimaryEmailUsageRejected 覆盖 primary usage=email 被拒。
func TestPrimaryEmailUsageRejected(t *testing.T) {
	db := newTestDB(t)
	seedTenant(t, db, "t1", model.TenantStatusActive)
	ctx := newGinCtx("t1", "u1")
	svc := setFakeProber(NewDomainSvc(nil))
	_, err := svc.Create(requestCtx(ctx), &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "acme.com",
		DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageEmail,
		Operator: operatorOf(ctx),
	})
	if err == nil {
		t.Fatal("expected error for primary with usage=email")
	}
}

// TestDeleteRejectedWhenReferencedByAlias 覆盖有未 released alias 引用时删除被拒。
func TestDeleteRejectedWhenReferencedByAlias(t *testing.T) {
	db := newTestDB(t)
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	ctx := newGinCtx("t1", "u1")
	svc := setFakeProber(NewDomainSvc(nil))
	reqCtx := requestCtx(ctx)

	pRes, err := svc.Create(reqCtx, &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "login.acme.com",
		DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Operator: operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("create primary: %v", err)
	}
	if _, err := svc.Create(reqCtx, &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "sso.acme.com",
		DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin, TargetDomain: "login.acme.com",
		Operator: operatorOf(ctx),
	}); err != nil {
		t.Fatalf("create alias: %v", err)
	}
	if err := svc.Delete(reqCtx, &dtodomain.DomainDeleteReq{DomainID: pRes.ID, Operator: operatorOf(ctx)}); err == nil {
		t.Fatal("expected delete rejected when referenced by alias")
	}
}

// TestDomainActionsUnderPlatformAdminScope 覆盖运行态真实作用域：平台管理员的 access token 携带
// 「平台租户」作用域（见 pkg/middleware/oidc_auth.go），但域名动作端点是平台代客户租户操作，
// 目标域名属于另一租户（t1）。回归点：load() 必须以 domainID 跨租户反查，而不能按调用方
// （平台租户 t0）作用域查——否则会因「平台租户里没有该域名」而报域名不存在（历史运行态 bug）。
func TestDomainActionsUnderPlatformAdminScope(t *testing.T) {
	db := newTestDB(t)
	seedTenant(t, db, "t0", model.TenantStatusActive)               // 平台租户（调用方作用域）
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)         // 客户租户（域名归属）
	adminCtx := newGinCtx("t0", "admin")                            // 平台 admin：作用域=平台租户 t0
	reqCtx := requestCtx(adminCtx)
	svc := setFakeProber(NewDomainSvc(nil))

	// 以平台 admin 作用域为 t1 建 primary 域名（Create 已按 req.TenantID 显式落 t1 作用域）。
	cr, err := svc.Create(reqCtx, &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "d.acme.com",
		DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Operator: operatorOf(adminCtx),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// 关键回归：Detail / Verify / TLSReady / Activate 在 t0 作用域下必须能操作 t1 的域名。
	if _, err := svc.Detail(reqCtx, &dtodomain.DomainDetailReq{DomainID: cr.ID}); err != nil {
		t.Fatalf("Detail under platform-admin scope should succeed, got: %v", err)
	}
	if _, err := svc.Verify(reqCtx, &dtodomain.DomainVerifyReq{DomainID: cr.ID, Operator: operatorOf(adminCtx)}); err != nil {
		t.Fatalf("Verify under platform-admin scope: %v", err)
	}
	if _, err := svc.TLSReady(reqCtx, &dtodomain.DomainTLSReadyReq{DomainID: cr.ID, Operator: operatorOf(adminCtx)}); err != nil {
		t.Fatalf("TLSReady under platform-admin scope: %v", err)
	}
	if _, err := svc.Activate(reqCtx, &dtodomain.DomainActivateReq{DomainID: cr.ID, Operator: operatorOf(adminCtx)}); err != nil {
		t.Fatalf("Activate under platform-admin scope: %v", err)
	}
	if got := getDomain(t, db, "t1", cr.ID).Status; got != model.DomainStatusActive {
		t.Fatalf("expected active, got %s", got)
	}
	var tn model.TenantEntity
	db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("id=?", "t1").First(&tn)
	if tn.Status != model.TenantStatusActive || tn.Issuer != "https://d.acme.com/oidc" {
		t.Fatalf("tenant1 status=%s issuer=%q", tn.Status, tn.Issuer)
	}
}

var _ = dao.NewDomainDao

// TestActivateCreatesDedicatedConsoleClientAndBackfillsBinding 覆盖 §5：primary activate 同事务创建
// D console client(tenant_console) 并回填 tenant-kind binding 的 client_id/issuer/audience/redirect_uri。
func TestActivateCreatesDedicatedConsoleClientAndBackfillsBinding(t *testing.T) {
	db := newTestDB(t) // 已迁移应用/客户端/绑定表并播种 tenant_admin 应用
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)

	var app model.ApplicationEntity
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("seed_key=?", "tenant_admin").First(&app).Error; err != nil {
		t.Fatalf("load tenant_admin app: %v", err)
	}
	// onboarding 骨架：primary(draft) + tenant binding(draft)。
	primary := &model.DomainEntity{TenantID: "t1", Domain: "d.acme.com", DomainRole: model.DomainRolePrimary,
		DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDraft, VerificationMethod: model.DomainVerificationManual}
	if err := db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Create(primary).Error; err != nil {
		t.Fatalf("seed primary: %v", err)
	}
	binding := &model.ConsoleBindingEntity{Host: "d.acme.com", TenantID: "t1", Kind: model.ConsoleBindingKindTenant, Status: model.ConsoleBindingStatusDraft}
	if err := dao.NewConsoleBindingDao().Create(context.Background(), nil, binding); err != nil {
		t.Fatalf("seed binding: %v", err)
	}

	ctx := newGinCtx("t1", "u1")
	reqCtx := requestCtx(ctx)
	svc := setFakeProber(NewDomainSvc(nil))
	for _, step := range []func() error{
		func() error { _, e := svc.Verify(reqCtx, &dtodomain.DomainVerifyReq{DomainID: primary.ID, Operator: operatorOf(ctx)}); return e },
		func() error { _, e := svc.TLSReady(reqCtx, &dtodomain.DomainTLSReadyReq{DomainID: primary.ID, Operator: operatorOf(ctx)}); return e },
		func() error { _, e := svc.Activate(reqCtx, &dtodomain.DomainActivateReq{DomainID: primary.ID, Operator: operatorOf(ctx)}); return e },
	} {
		if err := step(); err != nil {
			t.Fatalf("lifecycle step: %v", err)
		}
	}

	// D console client 已创建且字段正确。
	var client model.ApplicationClientEntity
	if err := db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).
		Where("tenant_id=? AND code=?", "t1", model.SeedDedicatedConsoleClientCode).First(&client).Error; err != nil {
		t.Fatalf("D console client should exist: %v", err)
	}
	if client.Issuer != "https://d.acme.com/oidc" {
		t.Fatalf("client issuer = %q", client.Issuer)
	}
	if client.AppID != app.ID {
		t.Fatalf("client app_id = %q, want %q", client.AppID, app.ID)
	}
	// 授权回调含 /auth/callback（前端实际用）；登出回跳含 /login（否则 end_session 被拒）。
	ru := client.RedirectURIs.Strings()
	require.Contains(t, ru, "https://d.acme.com/auth/callback")
	require.Contains(t, ru, "https://d.acme.com/admin/callback")
	require.Contains(t, client.PostLogoutRedirectURIs.Strings(), "https://d.acme.com/login",
		"tenant_console 必须写登出回跳白名单，否则 D 域登出报 post_logout_redirect_uri invalid")

	// binding 已回填。
	var got model.ConsoleBindingEntity
	if err := db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Where("id=?", binding.ID).First(&got).Error; err != nil {
		t.Fatalf("reload binding: %v", err)
	}
	if got.ClientID != model.SeedDedicatedConsoleClientCode || got.Issuer != "https://d.acme.com/oidc" ||
		got.Audience != model.SeedDedicatedConsoleClientCode || got.RedirectURI != "https://d.acme.com/admin/callback" {
		t.Fatalf("binding not backfilled: %+v", got)
	}
}

// TestDiscoveryRoleConstraints 覆盖 S10 §5.8：email 只允许 discovery；discovery 禁设 target。
func TestDiscoveryRoleConstraints(t *testing.T) {
	db := newTestDB(t)
	seedTenant(t, db, "t1", model.TenantStatusActive)
	ctx := newGinCtx("t1", "u1")
	svc := setFakeProber(NewDomainSvc(nil))

	// discovery + login 用途：拒（discovery 必须 email）。
	if _, err := svc.Create(requestCtx(ctx), &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "acme.com", DomainRole: model.DomainRoleDiscovery, DomainUsage: model.DomainUsageLogin, Operator: operatorOf(ctx),
	}); err == nil {
		t.Fatal("discovery + login should be rejected")
	}
	// 非 discovery 的 email 用途：拒（纯 email 只做 discovery）。
	if _, err := svc.Create(requestCtx(ctx), &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "acme.com", DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageEmail, Operator: operatorOf(ctx),
	}); err == nil {
		t.Fatal("alias + email should be rejected")
	}
	// discovery + email + target：拒。
	if _, err := svc.Create(requestCtx(ctx), &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "acme.com", DomainRole: model.DomainRoleDiscovery, DomainUsage: model.DomainUsageEmail, TargetDomain: "x.example.com", Operator: operatorOf(ctx),
	}); err == nil {
		t.Fatal("discovery with target should be rejected")
	}
	// discovery + email 无 target：通过。
	if _, err := svc.Create(requestCtx(ctx), &dtodomain.DomainCreateReq{
		TenantID: "t1", Domain: "acme.com", DomainRole: model.DomainRoleDiscovery, DomainUsage: model.DomainUsageEmail, Operator: operatorOf(ctx),
	}); err != nil {
		t.Fatalf("valid discovery create should pass, got %v", err)
	}
}
