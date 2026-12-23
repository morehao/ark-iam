package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 服务账号 P0 五条索引的 SQLite 目录断言（design §数据模型「索引与查询匹配」）。
//
// 不能只断言 AutoMigrate 返回 nil：索引要「真实建出来」，必须读 sqlite_master 的
// 索引目录，逐条比对名字、列序、唯一性与部分谓词。

type sqliteIndexProbe struct {
	name    string
	unique  bool
	partial bool
	columns []string
	sql     string
}

func newServiceAccountIndexProbeDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:sa_index_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, AutoMigrateAll(db))
	return db
}

// sqliteIndexProbes 读取一张表的全部索引（sqlite_master + PRAGMA index_list/index_info）。
func sqliteIndexProbes(t *testing.T, db *gorm.DB, table string) map[string]sqliteIndexProbe {
	t.Helper()
	out := map[string]sqliteIndexProbe{}

	rows, err := db.Raw(fmt.Sprintf(`PRAGMA index_list(%q)`, table)).Rows()
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var seq int
		var name, origin string
		var unique, partial int
		require.NoError(t, rows.Scan(&seq, &name, &unique, &origin, &partial))
		out[name] = sqliteIndexProbe{name: name, unique: unique == 1, partial: partial == 1}
	}
	require.NoError(t, rows.Err())

	for name, probe := range out {
		var sql string
		if err := db.Raw(`SELECT COALESCE(sql, '') FROM sqlite_master WHERE type = 'index' AND tbl_name = ? AND name = ?`, table, name).Scan(&sql).Error; err != nil {
			t.Fatalf("query sqlite_master for %s: %v", name, err)
		}
		probe.sql = sql

		colRows, err := db.Raw(fmt.Sprintf(`PRAGMA index_info(%q)`, name)).Rows()
		require.NoError(t, err)
		for colRows.Next() {
			var seqno, cid int
			var colName string
			require.NoError(t, colRows.Scan(&seqno, &cid, &colName))
			probe.columns = append(probe.columns, colName)
		}
		require.NoError(t, colRows.Err())
		require.NoError(t, colRows.Close())
		out[name] = probe
	}
	return out
}

// TestServiceAccountIndexesSQLiteCatalog 五条索引在 SQLite 目录中的名字、列序、唯一性与谓词。
func TestServiceAccountIndexesSQLiteCatalog(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)
	// AutoMigrate + EnsurePerformanceIndexes 的 IF NOT EXISTS 路径可重跑（A15 的幂等侧）。
	require.NoError(t, AutoMigrateAll(db))

	cases := []struct {
		table   string
		name    string
		columns []string
		unique  bool
		partial bool
		// predicate 必须出现的关键词（大小写不敏感）；只有 partial=true 时检查。
		predicate []string
	}{
		{
			table: TableNameServiceAccountCredential, name: "iam_idx_service_account_credential_sa",
			columns: []string{"tenant_id", "service_account_id"}, unique: false, partial: true,
			predicate: []string{"deleted_at is null"},
		},
		{
			table: TableNameServiceAccountCredential, name: "iam_idx_service_account_credential_expiring",
			columns: []string{"expires_at"}, unique: false, partial: true,
			predicate: []string{"deleted_at is null", "revoked_at is null"},
		},
		{
			table: TableNameAPIResource, name: "iam_uk_api_resource_audience",
			columns: []string{"audience"}, unique: true, partial: false,
		},
		{
			table: TableNameAPIResource, name: "iam_idx_api_resource_app",
			columns: []string{"app_id", "status"}, unique: false, partial: true,
			predicate: []string{"deleted_at is null"},
		},
		{
			table: TableNameServiceAccountScope, name: "iam_uk_service_account_scope",
			columns: []string{"tenant_id", "service_account_id", "resource_id", "scope"}, unique: true, partial: false,
		},
	}

	probes := map[string]sqliteIndexProbe{}
	for _, c := range cases {
		for name, p := range sqliteIndexProbes(t, db, c.table) {
			probes[name] = p
		}
	}

	for _, want := range cases {
		got, ok := probes[want.name]
		if !ok {
			t.Errorf("索引 %s 不在 SQLite 目录里", want.name)
			continue
		}
		if got.unique != want.unique {
			t.Errorf("%s unique = %v, want %v（sql: %s）", want.name, got.unique, want.unique, got.sql)
		}
		if got.partial != want.partial {
			t.Errorf("%s partial = %v, want %v（sql: %s）", want.name, got.partial, want.partial, got.sql)
		}
		if strings.Join(got.columns, ",") != strings.Join(want.columns, ",") {
			t.Errorf("%s 列序 = %v, want %v", want.name, got.columns, want.columns)
		}
		lower := strings.ToLower(got.sql)
		for _, p := range want.predicate {
			if !strings.Contains(lower, p) {
				t.Errorf("%s 部分谓词缺 %q（sql: %s）", want.name, p, got.sql)
			}
		}
		if !want.partial && strings.Contains(lower, "where") {
			t.Errorf("%s 必须是全表索引，不得带 WHERE（sql: %s）", want.name, got.sql)
		}
	}
}

// TestServiceAccountIndexesBehavior 从行为侧钉住「唯一全表（含软删）」「部分索引」两个语义。
func TestServiceAccountIndexesBehavior(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)

	// iam_uk_api_resource_audience 是**全表**唯一：软删行仍占用 audience，不释放。
	first := &APIResourceEntity{Audience: "aud_unique", Name: "first", Status: APIResourceStatusEnable}
	require.NoError(t, db.Create(first).Error)
	require.Error(t, db.Create(&APIResourceEntity{Audience: "aud_unique", Name: "dup", Status: APIResourceStatusEnable}).Error,
		"未软删时同 audience 必须被唯一索引拒绝")
	require.NoError(t, db.Delete(&APIResourceEntity{}, "id = ?", first.ID).Error)
	require.Error(t, db.Create(&APIResourceEntity{Audience: "aud_unique", Name: "after-soft-delete", Status: APIResourceStatusEnable}).Error,
		"audience 全表唯一：软删行仍占用 audience（软删也不释放）")

	// iam_uk_service_account_scope 全表唯一（该表无软删列）：同一授权不得重复。
	scope := &ServiceAccountScopeEntity{TenantID: "t1", ServiceAccountID: "sa1", ResourceID: "r1", Scope: "directory.read"}
	require.NoError(t, db.Create(scope).Error)
	require.Error(t, db.Create(&ServiceAccountScopeEntity{TenantID: "t1", ServiceAccountID: "sa1", ResourceID: "r1", Scope: "directory.read"}).Error,
		"同 (tenant, service_account, resource, scope) 必须被唯一索引拒绝")

	// 部分索引只覆盖未删除行：软删凭据后，按 (tenant_id, service_account_id) 的列表不再包含它。
	cred := &ServiceAccountCredentialEntity{
		TenantID: "t1", ServiceAccountID: "sa1", Name: "cred",
		CredentialType: ServiceAccountCredentialTypeClientSecret,
		ExpiresAt:      time.Now().Add(time.Hour),
	}
	require.NoError(t, db.Create(cred).Error)
	var active int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM iam_service_account_credential WHERE tenant_id = ? AND service_account_id = ? AND deleted_at IS NULL`, "t1", "sa1").Scan(&active).Error)
	require.EqualValues(t, 1, active)
	require.NoError(t, db.Delete(&ServiceAccountCredentialEntity{}, "id = ?", cred.ID).Error)
	require.NoError(t, db.Raw(`SELECT count(*) FROM iam_service_account_credential WHERE tenant_id = ? AND service_account_id = ? AND deleted_at IS NULL`, "t1", "sa1").Scan(&active).Error)
	require.EqualValues(t, 0, active)
}
