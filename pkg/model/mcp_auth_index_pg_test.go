//go:build pg

package model

import (
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// MCP 用户委托授权（T3）索引的 PostgreSQL 目录断言：与 SQLite 目录用例
// （TestMCPAuthIndexesSQLiteCatalog）覆盖同一组索引名 / 列序 / 唯一性 / partial 谓词，
// 证明 `CREATE ... INDEX IF NOT EXISTS ... WHERE deleted_at IS NULL` 在 PG 上同样成立。
//
// 运行方式: go test -tags pg ./pkg/model/ -run TestMCPAuthIndexesPostgresCatalog -v
// 复用 pkg/seed 的 PG 测试约定：IAM_PG_TEST_DSN 覆盖 + 库名必须含 test。
// 本机没有可用 PostgreSQL 时本用例不运行（构建标签 pg），在验收报告里标 [待核实]。
func TestMCPAuthIndexesPostgresCatalog(t *testing.T) {
	db, err := gorm.Open(postgres.Open(serviceAccountPGDSN(t)), &gorm.Config{Logger: logger.Default.LogMode(logger.Warn)})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	// 只重建本组新表，避免影响同库其它用例；iam_api_resource / iam_application_client
	// 是既有表，只由 AutoMigrate 补列，不删除。
	if err := db.Migrator().DropTable(
		&APIResourceScopeEntity{},
		&TenantAPIResourceEntity{},
		&OAuthGrantEntity{},
		&OAuthGrantRequestEntity{},
		&OAuthCIMDClientEntity{},
		&OAuthTrustDomainEntity{},
		&OAuthCIMDPolicyEntity{},
		&OAuthAuthCodeEntity{},
		&OAuthAccessTokenEntity{},
		&OAuthRefreshTokenEntity{},
	); err != nil {
		t.Fatalf("drop mcp auth tables: %v", err)
	}
	if err := AutoMigrateAll(db); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}

	// 既有表的新增列必须由 AutoMigrate 补齐（只增不删）。
	for column := range map[string]struct{}{
		"resource_kind": {}, "owner_tenant_id": {}, "description": {}, "logo_url": {},
		"terms_url": {}, "privacy_url": {}, "verification_status": {}, "verified_at": {}, "verified_by": {},
	} {
		if !db.Migrator().HasColumn(&APIResourceEntity{}, column) {
			t.Errorf("iam_api_resource 缺少新增列 %s", column)
		}
	}
	if !db.Migrator().HasColumn(&ApplicationClientEntity{}, "allow_resource_authorization") {
		t.Error("iam_application_client 缺少 allow_resource_authorization 列")
	}

	cases := []struct {
		name      string
		columns   []string
		unique    bool
		partial   bool
		predicate []string
	}{
		{"iam_idx_api_resource_kind", []string{"resource_kind", "status"}, false, true, []string{"deleted_at is null"}},
		{"iam_idx_api_resource_owner_tenant", []string{"owner_tenant_id", "status"}, false, true, []string{"deleted_at is null"}},
		{"iam_uk_api_resource_scope", []string{"resource_id", "code"}, true, true, []string{"deleted_at is null"}},
		{"iam_idx_api_resource_scope_resource", []string{"resource_id", "status"}, false, true, []string{"deleted_at is null"}},
		{"iam_uk_tenant_api_resource", []string{"tenant_id", "resource_id"}, true, true, []string{"deleted_at is null"}},
		{"iam_idx_tenant_api_resource_tenant", []string{"tenant_id", "status"}, false, true, []string{"deleted_at is null"}},
		{"iam_uk_oauth_grant", []string{"issuer", "tenant_id", "person_id", "client_kind", "client_id", "resource_id"}, true, true, []string{"deleted_at is null"}},
		{"iam_idx_oauth_grant_tenant", []string{"tenant_id", "status", "last_granted_at"}, false, false, nil},
		{"iam_idx_oauth_grant_person", []string{"person_id", "tenant_id"}, false, false, nil},
		{"iam_idx_oauth_grant_resource", []string{"resource_id", "status"}, false, false, nil},
		{"iam_idx_oauth_grant_client", []string{"client_id"}, false, false, nil},
		{"iam_uk_oauth_grant_request", []string{"request_id"}, true, false, nil},
		{"iam_idx_oauth_grant_request_grant", []string{"grant_id"}, false, false, nil},
		{"iam_uk_oauth_cimd_client_client_id", []string{"client_id"}, true, false, nil},
		{"iam_idx_oauth_cimd_client_expires", []string{"expires_at"}, false, false, nil},
		{"iam_uk_oauth_trust_domain", []string{"domain", "purpose"}, true, true, []string{"deleted_at is null"}},
		{"iam_uk_oauth_cimd_policy", []string{"client_id"}, true, true, []string{"deleted_at is null"}},
		{"iam_uk_oauth_auth_code", []string{"code_hash"}, true, false, nil},
		{"iam_idx_oauth_auth_code_request", []string{"request_id"}, false, false, nil},
		{"iam_idx_oauth_auth_code_expires", []string{"expires_at"}, false, false, nil},
		{"iam_uk_oauth_access_token", []string{"signature"}, true, false, nil},
		{"iam_idx_oauth_access_token_request", []string{"request_id"}, false, false, nil},
		{"iam_idx_oauth_access_token_expires", []string{"expires_at"}, false, false, nil},
		{"iam_uk_oauth_refresh_token", []string{"token_hash"}, true, false, nil},
		{"iam_idx_oauth_refresh_token_request", []string{"request_id"}, false, false, nil},
		{"iam_idx_oauth_refresh_token_grant", []string{"grant_id"}, false, false, nil},
		{"iam_idx_oauth_refresh_token_expires", []string{"expires_at"}, false, false, nil},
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
