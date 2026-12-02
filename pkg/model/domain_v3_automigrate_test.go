package model

import (
	"fmt"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestDomainV3AutoMigrate 验证 T1：AutoMigrate 建出 iam_domain_ownership 表、
// iam_domain 的 v3 新列（cert_status/cert_not_after/cert_last_error/challenge_record/
// ready_receipt/ready_receipt_at）与 iam_domain_ownership(scope,value) 唯一索引。
func TestDomainV3AutoMigrate(t *testing.T) {
	dsn := fmt.Sprintf("file:domain_v3_am_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := AutoMigrateAll(db); err != nil {
		t.Fatalf("AutoMigrateAll: %v", err)
	}

	// iam_domain 新列存在。
	for _, col := range []string{"cert_status", "cert_not_after", "cert_last_error", "challenge_record", "ready_receipt", "ready_receipt_at"} {
		if !db.Migrator().HasColumn(&DomainEntity{}, col) {
			t.Errorf("iam_domain 缺列: %s", col)
		}
	}
	// 新表存在。
	if !db.Migrator().HasTable(TableNameDomainOwnership) {
		t.Fatalf("缺表: %s", TableNameDomainOwnership)
	}
	for _, col := range []string{"scope", "value", "owner_tenant_id", "first_published_at", "frozen"} {
		if !db.Migrator().HasColumn(&DomainOwnershipEntity{}, col) {
			t.Errorf("iam_domain_ownership 缺列: %s", col)
		}
	}
	if !db.Migrator().HasIndex(&DomainOwnershipEntity{}, "iam_idx_domain_ownership_scope_value_unique") {
		t.Errorf("iam_domain_ownership 缺 (scope,value) 唯一索引")
	}
	// cert_status 默认 none：仅扩列、不据默认值判就绪。
	dom := &DomainEntity{TenantID: "t1", Domain: "x.example.com", DomainRole: DomainRolePrimary, DomainUsage: DomainUsageLogin, Status: DomainStatusDraft}
	if err := db.Create(dom).Error; err != nil {
		t.Fatalf("create domain: %v", err)
	}
	var loaded DomainEntity
	if err := db.First(&loaded, "id = ?", dom.ID).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if loaded.CertStatus != DomainCertStatusNone {
		t.Errorf("cert_status 默认应为 none，实际 %q", loaded.CertStatus)
	}
}
