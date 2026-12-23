//go:build pg

package svctenant

import (
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// defaultSACredFlowPGDSN 是服务账号 P0 在 Docker PostgreSQL 上的「管理面完整流程」专用测试库。
// 库名含 test 的破坏性保护与其它 -tags pg 用例一致；可用 IAM_PG_TEST_DSN 覆盖。
const defaultSACredFlowPGDSN = "postgres://postgres:123456@127.0.0.1:5432/iam_saflowtest?sslmode=disable"

func saCredFlowPGDSN(t *testing.T) string {
	t.Helper()
	dsn := defaultSACredFlowPGDSN
	if v := os.Getenv("IAM_PG_TEST_DSN"); v != "" {
		dsn = v
	}
	if !strings.Contains(dsn, "/iam_") || !strings.Contains(dsn, "test") {
		t.Fatalf("refuse to run destructive pg flow on non-test dsn: %s", dsn)
	}
	return dsn
}

// newSACredentialTestFixturePG 是 newSACredentialTestFixture 的 PostgreSQL 版本：
// 同一套 service 代码、真实 PostgreSQL 的 iam_saflowtest 库（每次重建 schema）。
func newSACredentialTestFixturePG(t *testing.T) (*gorm.DB, string, *model.UserEntity, *model.UserEntity) {
	t.Helper()
	db, err := gorm.Open(postgres.Open(saCredFlowPGDSN(t)), &gorm.Config{})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.Exec("DROP SCHEMA IF EXISTS public CASCADE").Error; err != nil {
		t.Fatalf("drop schema: %v", err)
	}
	if err := db.Exec("CREATE SCHEMA public").Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	if err := db.AutoMigrate(
		&model.UserEntity{}, &model.RoleEntity{}, &model.UserRoleEntity{}, &model.UserApplicationEntity{},
		&model.ApplicationEntity{}, &model.TenantApplicationEntity{},
		&model.ServiceAccountCredentialEntity{}, &model.ServiceAccountScopeEntity{}, &model.APIResourceEntity{},
		&model.AuditLogEntity{}, &model.DepartmentEntity{}, &model.DepartmentUserEntity{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() { dbclient.ClearDBForTest(dbclient.ServiceNameIam) })

	tenantID := "t1"
	admin := seedTestOperator(t, tenantID, true)
	machine := &model.UserEntity{TenantID: tenantID, UserType: model.UserTypeMachine, Name: "svc-cred-pg"}
	if err := db.Create(machine).Error; err != nil {
		t.Fatalf("seed machine: %v", err)
	}
	return db, tenantID, admin, machine
}

// TestServiceAccountCredentialScopePGFlow 在真实 Docker PostgreSQL 上跑通管理面主链：
// 建凭据（client_secret）→ 列表 → 建资源 → 全量设 scope → 读 scope → 撤销 → 列表态可见。
func TestServiceAccountCredentialScopePGFlow(t *testing.T) {
	db, tenantID, admin, machine := newSACredentialTestFixturePG(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)

	credSvc := NewServiceAccountCredentialSvc(nil)
	created, err := credSvc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "pg-flow",
		Type: model.ServiceAccountCredentialTypeClientSecret, Operator: op,
	})
	if err != nil {
		t.Fatalf("create credential on pg: %v", err)
	}
	if created.CredentialID == "" || created.ClientID != model.BuildServiceAccountClientID(machine.ID) || created.Secret == "" {
		t.Fatalf("create resp = %+v", created)
	}
	list, err := credSvc.List(ctx, &dtotenant.MachineUserCredentialListReq{MachineUserID: machine.ID, Operator: op})
	if err != nil || list.Total != 1 || len(list.List) != 1 {
		t.Fatalf("list credentials: total=%v len=%d err=%v", list, len(list.List), err)
	}

	res := &model.APIResourceEntity{AppID: "", Audience: "pg_flow_api", Name: "pg flow api", Status: model.APIResourceStatusEnable}
	if err := db.Create(res).Error; err != nil {
		t.Fatalf("seed api resource: %v", err)
	}
	scopeSvc := NewServiceAccountScopeSvc(nil)
	if err := scopeSvc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{
		MachineUserID: machine.ID,
		Grants:        []dtotenant.MachineUserScopeGrant{{ResourceID: res.ID, Scopes: []string{"pg.read", "pg.write"}}},
		Operator:      op,
	}); err != nil {
		t.Fatalf("update scopes on pg: %v", err)
	}
	got, err := scopeSvc.List(ctx, &dtotenant.MachineUserScopeListReq{MachineUserID: machine.ID, Operator: op})
	if err != nil {
		t.Fatalf("list scopes on pg: %v", err)
	}
	found := false
	for _, item := range got {
		if item.ResourceID == res.ID && len(item.Scopes) == 2 && item.Scopes[0] == "pg.read" && item.Scopes[1] == "pg.write" {
			found = true
		}
	}
	if !found {
		t.Fatalf("scope list miss pg grants: %+v", got)
	}

	if err := credSvc.Revoke(ctx, &dtotenant.MachineUserCredentialRevokeReq{
		MachineUserID: machine.ID, CredentialID: created.CredentialID, Operator: op,
	}); err != nil {
		t.Fatalf("revoke on pg: %v", err)
	}
	var after model.ServiceAccountCredentialEntity
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Where("id = ?", created.CredentialID).First(&after).Error; err != nil {
		t.Fatalf("reload credential: %v", err)
	}
	if after.RevokedAt == nil || !after.RevokedAt.After(time.Now().Add(-time.Minute)) {
		t.Fatalf("revoked_at = %v", after.RevokedAt)
	}
}
