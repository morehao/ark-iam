package model

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 服务账号 P0 三张新表的列清单与附录 DDL 逐项对齐（名字、非空、默认值、主键）。
// 表列多了/少了都会在这里失败（AutoMigrate 只增不删，防字段漂移）。

type sqliteTableColumn struct {
	name       string
	notNull    bool
	dflt       sql.NullString
	primaryKey int
}

func sqliteColumnsOf(t *testing.T, db *gorm.DB, table string) map[string]sqliteTableColumn {
	t.Helper()
	rows, err := db.Raw(fmt.Sprintf(`PRAGMA table_info(%q)`, table)).Rows()
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	out := map[string]sqliteTableColumn{}
	for rows.Next() {
		var cid int
		var c sqliteTableColumn
		require.NoError(t, rows.Scan(&cid, &c.name, new(string), &c.notNull, &c.dflt, &c.primaryKey))
		out[c.name] = c
	}
	require.NoError(t, rows.Err())
	return out
}

func TestServiceAccountTablesSchema(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)

	// 列名顺序按附录 DDL 的 CREATE TABLE 列序；只断言集合一致（列序由 DDL 表定义固定）。
	wantCols := map[string][]string{
		TableNameServiceAccountCredential: {
			"id", "tenant_id", "service_account_id", "name", "credential_type", "secret_hash",
			"secret_prefix", "public_key_jwk", "key_algorithm", "expires_at", "last_used_at",
			"revoked_at", "created_at", "updated_at", "deleted_at",
			"created_by", "updated_by", "deleted_by",
		},
		TableNameAPIResource: {
			"id", "app_id", "audience", "name", "status",
			"resource_kind", "owner_tenant_id", "description", "logo_url", "terms_url", "privacy_url",
			"verification_status", "verified_at", "verified_by",
			"created_at", "updated_at", "deleted_at",
			"created_by", "updated_by", "deleted_by",
		},
		TableNameServiceAccountScope: {
			"id", "tenant_id", "service_account_id", "resource_id", "scope",
			"created_at", "updated_at", "created_by", "updated_by",
		},
	}
	for table, want := range wantCols {
		got := sqliteColumnsOf(t, db, table)
		if len(got) != len(want) {
			t.Errorf("%s 列数 = %d, want %d（%v）", table, len(got), len(want), got)
		}
		for _, name := range want {
			if _, ok := got[name]; !ok {
				t.Errorf("%s 缺列 %s", table, name)
			}
		}
	}

	cred := sqliteColumnsOf(t, db, TableNameServiceAccountCredential)
	if cred["expires_at"].notNull == false || cred["expires_at"].dflt.Valid {
		t.Errorf("iam_service_account_credential.expires_at 必须 NOT NULL 且无默认值: %+v", cred["expires_at"])
	}
	if !cred["tenant_id"].dflt.Valid {
		t.Error("iam_service_account_credential.tenant_id 必须有默认值 ''")
	}
	if cred["public_key_jwk"].dflt.String != "'{}'" && cred["public_key_jwk"].dflt.String != "{}" {
		t.Errorf("public_key_jwk 默认值 = %q, want '{}'", cred["public_key_jwk"].dflt.String)
	}
	res := sqliteColumnsOf(t, db, TableNameAPIResource)
	if strings.Trim(res["status"].dflt.String, `'"`) != "enable" {
		t.Errorf("iam_api_resource.status 默认值 = %q, want 'enable'", res["status"].dflt.String)
	}
	if _, ok := sqliteColumnsOf(t, db, TableNameServiceAccountScope)["deleted_at"]; ok {
		t.Error("iam_service_account_scope 不得有 deleted_at 列（设计：无软删列）")
	}
}
