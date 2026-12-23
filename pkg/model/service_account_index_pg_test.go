//go:build pg

package model

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 服务账号 P0 五条索引的 PostgreSQL 目录断言（design §数据模型「索引与查询匹配」）。
//
// 运行方式: go test -tags pg ./pkg/model/ -run TestServiceAccountIndexesPostgresCatalog -v
// 复用 pkg/seed 的 PG 测试约定：IAM_PG_TEST_DSN 覆盖 + 库名必须含 test。
// 本机没有可用 PostgreSQL 时本用例不运行（构建标签 pg），在验收报告里标 [待核实]。

const defaultServiceAccountPGDSN = "postgres://postgres:123456@127.0.0.1:5432/iam_satest?sslmode=disable"

func serviceAccountPGDSN(t *testing.T) string {
	t.Helper()
	dsn := defaultServiceAccountPGDSN
	if v := os.Getenv("IAM_PG_TEST_DSN"); v != "" {
		dsn = v
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	if !strings.Contains(strings.TrimPrefix(u.Path, "/"), "test") {
		t.Fatalf("拒绝在非测试库 %q 上执行破坏性索引用例：请把 IAM_PG_TEST_DSN 指向库名含 test 的专用库", u.Path)
	}
	return dsn
}

func TestServiceAccountIndexesPostgresCatalog(t *testing.T) {
	db, err := gorm.Open(postgres.Open(serviceAccountPGDSN(t)), &gorm.Config{Logger: logger.Default.LogMode(logger.Warn)})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	// 只重建本组新表，避免影响同库其它用例。
	if err := db.Migrator().DropTable(&ServiceAccountCredentialEntity{}, &APIResourceEntity{}, &ServiceAccountScopeEntity{}); err != nil {
		t.Fatalf("drop service account tables: %v", err)
	}
	if err := AutoMigrateAll(db); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}

	cases := []struct {
		name      string
		columns   []string
		unique    bool
		partial   bool
		predicate []string
	}{
		{"iam_idx_service_account_credential_sa", []string{"tenant_id", "service_account_id"}, false, true, []string{"deleted_at is null"}},
		{"iam_idx_service_account_credential_expiring", []string{"expires_at"}, false, true, []string{"deleted_at is null", "revoked_at is null"}},
		{"iam_uk_api_resource_audience", []string{"audience"}, true, false, nil},
		{"iam_idx_api_resource_app", []string{"app_id", "status"}, false, true, []string{"deleted_at is null"}},
		{"iam_uk_service_account_scope", []string{"tenant_id", "service_account_id", "resource_id", "scope"}, true, false, nil},
	}

	for _, want := range cases {
		var row struct {
			IndexName string `gorm:"column:indexname"`
			IndexDef  string `gorm:"column:indexdef"`
		}
		if err := db.Raw(`SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = current_schema() AND indexname = ?`, want.name).Scan(&row).Error; err != nil {
			t.Fatalf("query pg_indexes %s: %v", want.name, err)
		}
		if row.IndexName == "" {
			t.Errorf("索引 %s 不在 pg_indexes 目录里", want.name)
			continue
		}
		def := strings.ToLower(row.IndexDef)
		if strings.Contains(def, " unique ") != want.unique {
			t.Errorf("%s unique = %v, want %v（indexdef: %s）", want.name, strings.Contains(def, " unique "), want.unique, row.IndexDef)
		}
		if strings.Contains(def, " where ") != want.partial {
			t.Errorf("%s partial = %v, want %v（indexdef: %s）", want.name, strings.Contains(def, " where "), want.partial, row.IndexDef)
		}
		colSeq := "(" + strings.Join(want.columns, ", ") + ")"
		if !strings.Contains(def, colSeq) {
			t.Errorf("%s 列序应为 %s（indexdef: %s）", want.name, colSeq, row.IndexDef)
		}
		for _, p := range want.predicate {
			if !strings.Contains(def, p) {
				t.Errorf("%s 部分谓词缺 %q（indexdef: %s）", want.name, p, row.IndexDef)
			}
		}
	}
}
