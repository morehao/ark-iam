//go:build pg

package svctenant

import (
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const defaultSAScopePGTestDSN = "postgres://postgres:123456@127.0.0.1:5432/iam_satest?sslmode=disable"

func saScopePGTestDSN(t *testing.T) string {
	t.Helper()
	dsn := defaultSAScopePGTestDSN
	if v := os.Getenv("IAM_PG_TEST_DSN"); v != "" {
		dsn = v
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	if !strings.Contains(strings.TrimPrefix(u.Path, "/"), "test") {
		t.Fatalf("拒绝在非测试库 %q 上执行破坏性并发用例：请把 IAM_PG_TEST_DSN 指向库名含 test 的专用库", u.Path)
	}
	return dsn
}

func newSAScopePGTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.Open(saScopePGTestDSN(t)), &gorm.Config{Logger: logger.Default.LogMode(logger.Warn)})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = sqlDB.Close() })

	for _, tbl := range []string{model.TableNameServiceAccountScope, model.TableNameServiceAccountCredential, model.TableNameAPIResource,
		model.TableNameAuditLog, model.TableNameUserRole, model.TableNameUserApplication, model.TableNameRole, model.TableNameUser} {
		if err := db.Exec("DROP TABLE IF EXISTS " + tbl).Error; err != nil {
			t.Fatalf("drop %s: %v", tbl, err)
		}
	}
	if err := db.AutoMigrate(&model.UserEntity{}, &model.RoleEntity{}, &model.UserRoleEntity{}, &model.UserApplicationEntity{},
		&model.APIResourceEntity{}, &model.ServiceAccountScopeEntity{}, &model.AuditLogEntity{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() { dbclient.ClearDBForTest(dbclient.ServiceNameIam) })
	return db
}

// TestServiceAccountScopeUpdateConcurrent_Postgres 是 A13 的 PG 并发验收：
// 同一 SA 的两次并发 PUT（集合相交与不相交）最终 active 集合只等于其中一个完整请求，
// 不出现并集；scope 表行数等于最后请求的条数。事务内对 iam_user 的 SA 行
// SELECT ... FOR UPDATE 把并发写串行化（同事务物理 DELETE + INSERT，无 tombstone）。
//
// 运行方式: go test -tags pg ./apps/tenantadmin/service/svctenant -run TestServiceAccountScopeUpdateConcurrent_Postgres -v
// 本机无 PostgreSQL → 验收报告标 [待核实]。
func TestServiceAccountScopeUpdateConcurrent_Postgres(t *testing.T) {
	db := newSAScopePGTestDB(t)

	tenantID := "t1"
	admin := seedTestOperator(t, tenantID, true)
	machine := &model.UserEntity{TenantID: tenantID, UserType: model.UserTypeMachine, Name: "pg-svc"}
	if err := db.Create(machine).Error; err != nil {
		t.Fatalf("seed machine: %v", err)
	}
	res1 := &model.APIResourceEntity{AppID: "", Audience: "pg_c_api_1", Name: "PG并发一", Status: model.APIResourceStatusEnable}
	res2 := &model.APIResourceEntity{AppID: "", Audience: "pg_c_api_2", Name: "PG并发二", Status: model.APIResourceStatusEnable}
	for _, r := range []*model.APIResourceEntity{res1, res2} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("seed api resource: %v", err)
		}
	}
	ctx := requestCtx(newTestTenantCtx(tenantID, admin.ID))
	op := operatorOf(newTestTenantCtx(tenantID, admin.ID))
	svc := NewServiceAccountScopeSvc(nil)

	setA := []dtotenant.MachineUserScopeGrant{
		{ResourceID: res1.ID, Scopes: []string{"a.one", "a.two"}},
		{ResourceID: res2.ID, Scopes: []string{"a.one"}},
	}
	setB := []dtotenant.MachineUserScopeGrant{
		{ResourceID: res1.ID, Scopes: []string{"b.one"}},
		{ResourceID: res2.ID, Scopes: []string{"b.one", "b.two"}},
	}
	for round := 0; round < 20; round++ {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for i, grants := range [][]dtotenant.MachineUserScopeGrant{setA, setB} {
			wg.Add(1)
			go func(i int, grants []dtotenant.MachineUserScopeGrant) {
				defer wg.Done()
				<-start
				errs[i] = svc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{MachineUserID: machine.ID, Grants: grants, Operator: op})
			}(i, grants)
		}
		close(start)
		wg.Wait()
		for i, e := range errs {
			if e != nil {
				t.Fatalf("round %d request %d: %v", round, i, e)
			}
		}
		var rows []model.ServiceAccountScopeEntity
		if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Where("service_account_id = ?", machine.ID).Find(&rows).Error; err != nil {
			t.Fatalf("round %d query: %v", round, err)
		}
		got := make(map[string]bool, len(rows))
		for _, r := range rows {
			got[r.ResourceID+":"+r.Scope] = true
		}
		match := func(grants []dtotenant.MachineUserScopeGrant) bool {
			want := map[string]bool{}
			total := 0
			for _, g := range grants {
				for _, s := range g.Scopes {
					want[g.ResourceID+":"+s] = true
					total++
				}
			}
			if len(got) != total || len(got) != len(want) {
				return false
			}
			for k := range want {
				if !got[k] {
					return false
				}
			}
			return true
		}
		if !match(setA) && !match(setB) {
			t.Fatalf("round %d final scopes not equal to either request: %v", round, got)
		}
	}
}

// TestServiceAccountScopeUpdateAndIssueReadConcurrent_Postgres 是 A13 第二句的 PG 并发验收：
// 「两连接同时跑 token 请求与 PUT，循环 100 次，每次结果只允许 old 或 new 完整集合，
// 不出现半集合 / 短暂全部拒绝」。
//
// token 端点的 scope 读取与 apps/auth/core/oidcop.ListServiceAccountScopeValues 同路径：
// 对 (tenant_id, service_account_id, resource_id) 的单条 SELECT（ServiceAccountScopeDao.GetListByCond）。
// 断言的「读到集合」必须是旧全集或新全集之一，绝不出现部分集合或空集合。
func TestServiceAccountScopeUpdateAndIssueReadConcurrent_Postgres(t *testing.T) {
	db := newSAScopePGTestDB(t)
	tenantID := "t1"
	admin := seedTestOperator(t, tenantID, true)
	machine := &model.UserEntity{TenantID: tenantID, UserType: model.UserTypeMachine, Name: "pg-issue-svc"}
	if err := db.Create(machine).Error; err != nil {
		t.Fatalf("seed machine: %v", err)
	}
	res := &model.APIResourceEntity{AppID: "", Audience: "pg_issue_api", Name: "PG签发并发", Status: model.APIResourceStatusEnable}
	if err := db.Create(res).Error; err != nil {
		t.Fatalf("seed api resource: %v", err)
	}
	ctx := requestCtx(newTestTenantCtx(tenantID, admin.ID))
	op := operatorOf(newTestTenantCtx(tenantID, admin.ID))
	svc := NewServiceAccountScopeSvc(nil)
	scopeDao := dao.NewServiceAccountScopeDao()

	setA := []string{"scope.a1", "scope.a2", "scope.a3"}
	setB := []string{"scope.b1", "scope.b2"}
	keyOf := func(scopes []string) string {
		cp := append([]string(nil), scopes...)
		sort.Strings(cp)
		return strings.Join(cp, ",")
	}
	readOnce := func() (string, error) {
		rows, err := scopeDao.GetListByCond(ctx, &dao.ServiceAccountScopeCond{
			TenantID: tenantID, ServiceAccountID: machine.ID, ResourceID: res.ID,
		})
		if err != nil {
			return "", err
		}
		scopes := make([]string, 0, len(rows))
		for _, row := range rows {
			scopes = append(scopes, row.Scope)
		}
		return keyOf(scopes), nil
	}
	update := func(scopes []string) error {
		return svc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{
			MachineUserID: machine.ID,
			Grants:        []dtotenant.MachineUserScopeGrant{{ResourceID: res.ID, Scopes: scopes}},
			Operator:      op,
		})
	}
	if err := update(setA); err != nil {
		t.Fatalf("seed initial scopes: %v", err)
	}

	oldSet, newSet := setA, setB
	for round := 0; round < 100; round++ {
		oldKey, newKey := keyOf(oldSet), keyOf(newSet)
		done := make(chan struct{})
		readerStarted := make(chan struct{})
		badObserved := make(chan string, 1)
		var readerWG sync.WaitGroup
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			first := true
			for {
				select {
				case <-done:
					return
				default:
				}
				got, err := readOnce()
				if err != nil {
					badObserved <- "read err: " + err.Error()
					return
				}
				if got != oldKey && got != newKey {
					badObserved <- "got " + got
					return
				}
				if first {
					first = false
					close(readerStarted)
				}
				runtime.Gosched()
				time.Sleep(50 * time.Microsecond)
			}
		}()
		<-readerStarted
		if err := update(newSet); err != nil {
			close(done)
			readerWG.Wait()
			t.Fatalf("round %d update: %v", round, err)
		}
		close(done)
		readerWG.Wait()
		select {
		case msg := <-badObserved:
			t.Fatalf("round %d: non-atomic scope read: %s", round, msg)
		default:
		}
		if got, err := readOnce(); err != nil || got != newKey {
			t.Fatalf("round %d final read = %q err=%v, want new full set %q", round, got, err, newKey)
		}
		oldSet, newSet = newSet, oldSet
	}
}
