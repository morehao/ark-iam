package svcconsolebinding

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoconsolebinding"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:svcconsolebinding_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.ConsoleBindingEntity{}, &model.TenantEntity{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// TestDisableSucceeds 回归：Disable 必须真正落库（历史上 UpdateStatus 写不存在的 updated_by 列，
// PG 下报 “column updated_by does not exist”，导致所有 binding 停用失败；此处断言降级到 disable 成功）。
func TestDisableSucceeds(t *testing.T) {
	db := newTestDB(t)
	bind := &model.ConsoleBindingEntity{
		Host: "localhost:8100", TenantID: "t0", Issuer: "http://localhost:8100/oidc",
		ClientID: "platform_admin_web", Audience: "platform_admin_web",
		RedirectURI: "http://localhost:4001/auth/callback",
		Kind:        model.ConsoleBindingKindPlatform, Status: model.ConsoleBindingStatusEnable,
	}
	if err := dao.NewConsoleBindingDao().Create(dbclient.CrossTenantContext(context.Background()), nil, bind); err != nil {
		t.Fatalf("seed binding: %v", err)
	}

	svc := NewConsoleBindingSvc(nil)
	if err := svc.Disable(context.Background(), &dtoconsolebinding.ConsoleBindingDisableReq{
		BindingID: bind.ID, Operator: objidentity.Operator{UserID: "admin"},
	}); err != nil {
		t.Fatalf("Disable should succeed, got: %v", err)
	}

	var got model.ConsoleBindingEntity
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("id=?", bind.ID).First(&got).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got.Status != model.ConsoleBindingStatusDisable {
		t.Fatalf("status = %s, want disable", got.Status)
	}
	if got.UpdatedBy != "admin" {
		t.Fatalf("updated_by = %q, want admin", got.UpdatedBy)
	}
}
