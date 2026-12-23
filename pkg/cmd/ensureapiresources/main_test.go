package main

import (
	"context"
	"testing"

	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newEnsureTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:ensure_api_resources_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := model.AutoMigrateAll(db); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

// TestEnsureAPIResources_Idempotent：空表首次跑 → 两行；再跑 → 无重复（created=0, unchanged=2）。
func TestEnsureAPIResources_Idempotent(t *testing.T) {
	db := newEnsureTestDB(t)
	ctx := context.Background()

	res, err := ensureAPIResources(ctx, db)
	if err != nil {
		t.Fatalf("first ensure: %v", err)
	}
	if res.Created != 2 || res.Updated != 0 || res.Unchanged != 0 {
		t.Fatalf("first result = %+v, want created=2", res)
	}
	for _, audience := range []string{model.SeedBuiltinAPIResourceAudienceRPAPI, model.SeedBuiltinAPIResourceAudienceIAMExchange} {
		var n int64
		if err := db.Model(&model.APIResourceEntity{}).Where("audience = ? AND app_id = '' AND status = ?", audience, model.APIResourceStatusEnable).Count(&n).Error; err != nil {
			t.Fatalf("count %s: %v", audience, err)
		}
		if n != 1 {
			t.Errorf("after ensure %s active rows = %d, want 1", audience, n)
		}
	}
	res2, err := ensureAPIResources(ctx, db)
	if err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if res2.Created != 0 || res2.Updated != 0 || res2.Unchanged != 2 {
		t.Fatalf("second result = %+v, want unchanged=2", res2)
	}
	var total int64
	if err := db.Model(&model.APIResourceEntity{}).Count(&total).Error; err != nil {
		t.Fatalf("count total: %v", err)
	}
	if total != 2 {
		t.Errorf("total api resource rows = %d, want 2 (no duplicates)", total)
	}
}

// TestEnsureAPIResources_ReconcilesExisting：已存在但被停用/置空 name 的行 → 收敛回 app_id=”、enable。
func TestEnsureAPIResources_ReconcilesExisting(t *testing.T) {
	db := newEnsureTestDB(t)
	ctx := context.Background()
	row := &model.APIResourceEntity{AppID: "app-1", Audience: model.SeedBuiltinAPIResourceAudienceRPAPI, Name: "", Status: model.APIResourceStatusDisable}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	res, err := ensureAPIResources(ctx, db)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if res.Updated < 1 {
		t.Fatalf("want updated >= 1, got %+v", res)
	}
	var got model.APIResourceEntity
	if err := db.Where("id = ?", row.ID).First(&got).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got.AppID != "" || got.Status != model.APIResourceStatusEnable {
		t.Errorf("reconciled row = app_id=%q status=%q, want ''/enable", got.AppID, got.Status)
	}
}

// TestEnsureAPIResources_SoftDeletedAudienceDoesNotResurrect：只找到软删行 → 报错，不复活。
func TestEnsureAPIResources_SoftDeletedAudienceDoesNotResurrect(t *testing.T) {
	db := newEnsureTestDB(t)
	ctx := context.Background()
	row := &model.APIResourceEntity{Audience: model.SeedBuiltinAPIResourceAudienceRPAPI, Name: "old", Status: model.APIResourceStatusEnable}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := db.Delete(&model.APIResourceEntity{}, "id = ?", row.ID).Error; err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	if _, err := ensureAPIResources(ctx, db); err == nil {
		t.Fatal("期望软删 audience 报错，不自动复活")
	}
}

// TestEnsureAPIResources_FailureRollsBackAndRetryRecovers 模拟「第二步失败」：
// 第一行已 INSERT、第二行 INSERT 时注入失败 → 整个事务回滚（不能留下半成品行）→
// 去掉故障后重跑 → 恰好两行、无重复（A15 的失败重试）。
func TestEnsureAPIResources_FailureRollsBackAndRetryRecovers(t *testing.T) {
	db := newEnsureTestDB(t)
	ctx := context.Background()

	// 用 SQLite trigger 在 iam_exchange 插入时 RAISE(ABORT) 模拟事务中途失败。
	if err := db.Exec(`CREATE TRIGGER inject_ensure_api_resource_fail
		BEFORE INSERT ON iam_api_resource
		WHEN NEW.audience = 'iam_exchange'
		BEGIN
			SELECT RAISE(ABORT, 'injected failure');
		END`).Error; err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	if _, err := ensureAPIResources(ctx, db); err == nil {
		t.Fatal("注入失败后 ensureAPIResources 必须返回错误")
	}
	// 事务整体回滚：第一行 rpapi 也不得残留（否则重跑会出现已结果重新创建但状态不一致）。
	var total int64
	if err := db.Model(&model.APIResourceEntity{}).Count(&total).Error; err != nil {
		t.Fatalf("count after failed ensure: %v", err)
	}
	if total != 0 {
		t.Fatalf("失败后应整体回滚，实际残留 %d 行", total)
	}
	if err := db.Exec("DROP TRIGGER inject_ensure_api_resource_fail").Error; err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}

	res, err := ensureAPIResources(ctx, db)
	if err != nil {
		t.Fatalf("retry ensure: %v", err)
	}
	if res.Created != 2 || res.Updated != 0 || res.Unchanged != 0 {
		t.Fatalf("retry result = %+v, want created=2", res)
	}
	if err := db.Model(&model.APIResourceEntity{}).Count(&total).Error; err != nil {
		t.Fatalf("count after retry: %v", err)
	}
	if total != 2 {
		t.Fatalf("重跑后应为 2 行，实际 %d", total)
	}
	for _, audience := range []string{model.SeedBuiltinAPIResourceAudienceRPAPI, model.SeedBuiltinAPIResourceAudienceIAMExchange} {
		var n int64
		if err := db.Model(&model.APIResourceEntity{}).Where("audience = ? AND app_id = '' AND status = ?", audience, model.APIResourceStatusEnable).Count(&n).Error; err != nil {
			t.Fatalf("count %s after retry: %v", audience, err)
		}
		if n != 1 {
			t.Errorf("重跑后 %s active 行 = %d, want 1", audience, n)
		}
	}
}
