//go:build pg

package dao

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 本文件是目录在线搜索的 PostgreSQL 语义回归（-tags pg）。
//
// 运行：go test -tags pg ./pkg/dao/ -run TestDirectorySearchPostgres -v
// 前置：本地 127.0.0.1:5432 有 postgres/123456；测试会创建独立的
// iam_directory_search_test 库并重建相关表（不影响其它库）。

const defaultDirectoryPGDSN = "postgres://postgres:123456@127.0.0.1:5432/iam_directory_search_test?sslmode=disable"

func openDirectoryPG(t *testing.T) *gorm.DB {
	return openDirectoryPGWith(t, true)
}

func openDirectoryPGWith(t *testing.T, reset bool) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("DIRECTORY_PG_DSN")
	if dsn == "" {
		dsn = defaultDirectoryPGDSN
	}
	// 确保库存在：先连 postgres 库，如不存在则 CREATE DATABASE。
	admin, err := gorm.Open(postgres.Open("postgres://postgres:123456@127.0.0.1:5432/postgres?sslmode=disable"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Skipf("postgres not reachable: %v", err)
	}
	if !strings.Contains(dsn, "/iam_directory_search_test") {
		t.Skipf("unexpected DIRECTORY_PG_DSN")
	}
	var cnt int64
	admin.Raw("select count(*) from pg_database where datname = ?", "iam_directory_search_test").Scan(&cnt)
	if cnt == 0 {
		if err := admin.Exec("CREATE DATABASE iam_directory_search_test").Error; err != nil {
			t.Fatalf("create database: %v", err)
		}
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open pg: %v", err)
	}
	if err := dbclient.UseTenantScopePlugin(db); err != nil {
		t.Fatalf("tenant plugin: %v", err)
	}
	if reset {
		// 重建表（drop + migrate）。
		_ = db.Exec("DROP TABLE IF EXISTS iam_person, iam_user, iam_department, iam_department_user, iam_role, iam_user_role CASCADE").Error
	}
	// AutoMigrate 幂等：首次建表；已有数据时补建新索引（不删数据）。
	if err := db.AutoMigrate(&model.PersonEntity{}, &model.UserEntity{}, &model.DepartmentEntity{}, &model.DepartmentUserEntity{}, &model.RoleEntity{}, &model.UserRoleEntity{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func TestDirectorySearchPostgres_Semantics(t *testing.T) {
	db := openDirectoryPG(t)
	sctx := dbclient.CurrentTenantContext(context.Background(), "pg-tenant-a")

	sp := func(s string) *string { return &s }
	p1 := model.PersonEntity{Name: "张三", PrimaryEmail: sp("zhang@example.com"), PrimaryPhone: sp("+8613800000000")}
	p2 := model.PersonEntity{Name: "Alice", PrimaryEmail: sp("alice@example.com"), PrimaryPhone: sp("+8613800000001")}
	if err := db.Create(&p1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&p2).Error; err != nil {
		t.Fatal(err)
	}
	u1 := model.UserEntity{TenantID: "pg-tenant-a", PersonID: p1.ID, UserType: model.UserTypeMember, Name: "张三", Status: model.UserStatusActive}
	u2 := model.UserEntity{TenantID: "pg-tenant-a", PersonID: p2.ID, UserType: model.UserTypeMember, Name: "Alice", Status: model.UserStatusActive}
	m1 := model.UserEntity{TenantID: "pg-tenant-a", UserType: model.UserTypeMachine, Name: "服务账号", Status: model.UserStatusSuspended}
	if err := db.Create(&u1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&u2).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&m1).Error; err != nil {
		t.Fatal(err)
	}

	d := model.DepartmentEntity{TenantID: "pg-tenant-a", Name: "研发部", Status: model.DeptNodeStatusEnable, DeptDepth: 1}
	if err := db.Create(&d).Error; err != nil {
		t.Fatal(err)
	}
	_ = db.Exec("UPDATE iam_department SET dept_path = ? WHERE id = ?", "/"+d.ID, d.ID).Error
	if err := db.Create(&model.DepartmentUserEntity{TenantID: "pg-tenant-a", DepartmentID: d.ID, UserID: u1.ID, RelationType: model.DeptUserRelationPrimary}).Error; err != nil {
		t.Fatal(err)
	}
	r := model.RoleEntity{TenantID: "pg-tenant-a", AppID: "app1", Code: "admin", Name: "管理员"}
	if err := db.Create(&r).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.UserRoleEntity{TenantID: "pg-tenant-a", UserID: u1.ID, RoleID: r.ID}).Error; err != nil {
		t.Fatal(err)
	}
	_ = r.ID

	q := func(cond DirectoryMemberCond) []DirectoryMemberRow {
		if cond.Limit == 0 {
			cond.Limit = 50
		}
		rows, err := NewUserDao(WithDBGetter(func(c context.Context) *gorm.DB { return db.WithContext(c) })).SearchDirectoryMembers(sctx, cond)
		if err != nil {
			t.Fatalf("search: %v", err)
		}
		return rows
	}

	// phone + 部门子树 + active。
	rows := q(DirectoryMemberCond{
		AllowedAppIDs: []string{"app1"},
		Filter: &directory.MemberFilter{And: []directory.MemberFilter{
			{Phone: &directory.EqFilter{Eq: "+8613800000000"}},
			{Status: &directory.InFilter[directory.MemberStatus]{In: []directory.MemberStatus{directory.MemberStatusActive}}},
			{Department: &directory.MemberDepartmentFilter{DepartmentIDs: []string{d.ID}, Scope: directory.DepartmentScopeSubtree,
				RelationTypes: []directory.DepartmentRelationType{directory.DepartmentRelationPrimary}}},
		}},
	})
	if len(rows) != 1 || rows[0].ID != u1.ID {
		t.Fatalf("phone+dept: %+v", rows)
	}

	// name case-sensitive on PG (LIKE ESCAPE).
	rows = q(DirectoryMemberCond{Filter: &directory.MemberFilter{Name: &directory.NameFilter{Method: directory.NameMatchPrefix, Value: "Al"}}})
	if len(rows) != 1 || rows[0].ID != u2.ID {
		t.Fatalf("prefix Al: %+v", rows)
	}
	rows = q(DirectoryMemberCond{Filter: &directory.MemberFilter{Name: &directory.NameFilter{Method: directory.NameMatchPrefix, Value: "al"}}})
	if len(rows) != 0 {
		t.Fatalf("prefix al must not match on PG (case-sensitive): %+v", rows)
	}

	// NOT phone 取补（含 machine）。
	rows = q(DirectoryMemberCond{Filter: &directory.MemberFilter{Not: &directory.MemberFilter{Phone: &directory.EqFilter{Eq: "+8613800000000"}}}})
	got := ids(rows)
	if _, ok := got[m1.ID]; !ok {
		t.Fatalf("NOT phone must include machine: %+v", rows)
	}
	if _, ok := got[u1.ID]; ok {
		t.Fatalf("NOT phone must exclude zhang")
	}

	// 捕获实际 SQL（gorm query callback）。
	var capturedSQL string
	var capturedVars []any
	_ = db.Callback().Query().After("gorm:query").Register("test:directory:capture", func(tx *gorm.DB) {
		capturedSQL = tx.Statement.SQL.String()
		capturedVars = append([]any(nil), tx.Statement.Vars...)
	})
	_, _ = NewUserDao(WithDBGetter(func(c context.Context) *gorm.DB { return db.WithContext(c) })).SearchDirectoryMembers(sctx, DirectoryMemberCond{
		Limit: 101, Filter: &directory.MemberFilter{Department: &directory.MemberDepartmentFilter{DepartmentIDs: []string{d.ID}, Scope: directory.DepartmentScopeSubtree}},
	})
	t.Logf("SQL: %s", capturedSQL)
	if !strings.Contains(strings.ToUpper(capturedSQL), "EXISTS") {
		t.Fatalf("expect EXISTS in SQL: %s", capturedSQL)
	}

	// 执行计划（EXPLAIN ANALYZE，带真实绑定变量）。
	explainSQL := "EXPLAIN (ANALYZE, BUFFERS) " + capturedSQL
	rows2, err := db.Raw(explainSQL, capturedVars...).Rows()
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	var plan string
	for rows2.Next() {
		var line string
		_ = rows2.Scan(&line)
		plan += line + "\n"
	}
	_ = rows2.Close()
	t.Logf("EXPLAIN ANALYZE:\n%s", plan)
	_ = fmt.Sprint
	_ = time.Now
}
