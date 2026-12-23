package dao

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newServiceAccountDAOTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:sa_dao_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := model.AutoMigrateAll(db); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func saTestDBGetter(db *gorm.DB) DaoOption {
	return WithDBGetter(func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) })
}

func TestServiceAccountCredentialDaoBasic(t *testing.T) {
	db := newServiceAccountDAOTestDB(t)
	ctx := context.Background()
	d := NewServiceAccountCredentialDao(saTestDBGetter(db))

	expires := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	cred := &model.ServiceAccountCredentialEntity{
		TenantID: "t1", ServiceAccountID: "sa1", Name: "ci-prod",
		CredentialType: model.ServiceAccountCredentialTypeClientSecret,
		SecretHash:     "hash-1", SecretPrefix: "abcd1234",
		ExpiresAt: expires,
	}
	if err := d.Insert(ctx, cred); err != nil {
		t.Fatalf("insert credential: %v", err)
	}
	if cred.ID == "" {
		t.Fatal("insert 必须自动生成 ID")
	}
	got, err := d.GetByID(ctx, cred.ID)
	if err != nil {
		t.Fatalf("get by id: %v", err)
	}
	if got == nil || got.Name != "ci-prod" || got.CredentialType != model.ServiceAccountCredentialTypeClientSecret {
		t.Fatalf("get by id = %+v", got)
	}
	if !got.ExpiresAt.Equal(expires) {
		t.Errorf("expires_at = %v, want %v", got.ExpiresAt, expires)
	}

	list, err := d.GetListByCond(ctx, &ServiceAccountCredentialCond{TenantID: "t1", ServiceAccountID: "sa1"})
	if err != nil {
		t.Fatalf("list by cond: %v", err)
	}
	if len(list) != 1 || list[0].ID != cred.ID {
		t.Fatalf("list by (tenant, service_account) = %+v", list)
	}
	none, err := d.GetListByCond(ctx, &ServiceAccountCredentialCond{TenantID: "t1", ServiceAccountID: "sa2"})
	if err != nil || len(none) != 0 {
		t.Fatalf("list wrong service account: n=%d err=%v", len(none), err)
	}

	// 结构化 UpdateFields 写 revoked_at（零值字段可写），读回一致。
	revoked := time.Now().Truncate(time.Second)
	if err := UpdateFields(ctx, d.Dao, cred.ID, &model.ServiceAccountCredentialEntity{RevokedAt: &revoked}, "revoked_at"); err != nil {
		t.Fatalf("update revoked_at: %v", err)
	}
	got, _ = d.GetByID(ctx, cred.ID)
	if got.RevokedAt == nil || !got.RevokedAt.Equal(revoked) {
		t.Errorf("revoked_at = %v, want %v", got.RevokedAt, revoked)
	}
	if got.IsUsableAt(time.Now()) {
		t.Error("已撤销凭据 IsUsableAt 必须为 false")
	}

	// 软删除后 GetByID 不再返回（deleted_at 过滤）。
	if err := d.Delete(ctx, cred.ID, "u1"); err != nil {
		t.Fatalf("delete credential: %v", err)
	}
	if got, err := d.GetByID(ctx, cred.ID); err != nil || got != nil {
		t.Fatalf("soft deleted credential still visible: %+v err=%v", got, err)
	}
}

func TestAPIResourceDaoBasic(t *testing.T) {
	db := newServiceAccountDAOTestDB(t)
	ctx := context.Background()
	d := NewAPIResourceDao(saTestDBGetter(db))

	res := &model.APIResourceEntity{AppID: "", Audience: "rpapi", Name: "只读目录 API", Status: model.APIResourceStatusEnable}
	if err := d.Insert(ctx, res); err != nil {
		t.Fatalf("insert api resource: %v", err)
	}
	got, err := d.GetByCond(ctx, &APIResourceCond{Audience: "rpapi"})
	if err != nil || got == nil || got.Name != "只读目录 API" {
		t.Fatalf("get by audience = %+v err=%v", got, err)
	}
	if got.Status != model.APIResourceStatusEnable || got.AppID != "" {
		t.Errorf("default fields: %+v", got)
	}

	empty := ""
	appless, err := d.GetListByCond(ctx, &APIResourceCond{AppID: &empty, Status: model.APIResourceStatusEnable})
	if err != nil || len(appless) != 1 {
		t.Fatalf("filter app-less = %+v err=%v", appless, err)
	}
	if err := d.Insert(ctx, &model.APIResourceEntity{Audience: "rpapi", Name: "dup", Status: model.APIResourceStatusEnable}); err == nil {
		t.Error("同 audience 重复插入必须被唯一索引拒绝")
	}
}

func TestServiceAccountScopeDaoBasic(t *testing.T) {
	db := newServiceAccountDAOTestDB(t)
	ctx := context.Background()
	d := NewServiceAccountScopeDao(saTestDBGetter(db))

	for _, scope := range []string{"directory.read", "directory.write"} {
		if err := d.Insert(ctx, &model.ServiceAccountScopeEntity{
			TenantID: "t1", ServiceAccountID: "sa1", ResourceID: "r1", Scope: scope,
		}); err != nil {
			t.Fatalf("insert scope %s: %v", scope, err)
		}
	}
	list, err := d.ListByServiceAccount(ctx, "sa1")
	if err != nil {
		t.Fatalf("list by service account: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("list by service account = %d, want 2", len(list))
	}
	byRes, err := d.GetListByCond(ctx, &ServiceAccountScopeCond{TenantID: "t1", ServiceAccountID: "sa1", ResourceID: "r1"})
	if err != nil || len(byRes) != 2 {
		t.Fatalf("list by resource = %d err=%v", len(byRes), err)
	}
	if _, err := d.GetByCond(ctx, &ServiceAccountScopeCond{TenantID: "t1", ServiceAccountID: "sa1", ResourceID: "r1", Scope: "directory.read"}); err != nil {
		t.Fatalf("get by cond: %v", err)
	}

	// scope 表无 deleted_at：Delete 是物理删除（无 tombstone）。
	if err := d.Delete(ctx, list[0].ID, ""); err != nil {
		t.Fatalf("hard delete scope: %v", err)
	}
	var n int64
	if err := db.Table(model.TableNameServiceAccountScope).Count(&n).Error; err != nil {
		t.Fatalf("count scope rows: %v", err)
	}
	if n != 1 {
		t.Errorf("scope rows after hard delete = %d, want 1", n)
	}
}
