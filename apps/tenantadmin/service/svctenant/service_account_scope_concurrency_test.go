package svctenant

import (
	"sync"
	"testing"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/model"
)

// TestServiceAccountScopeUpdateConcurrent_SQLite 是 A13 在 SQLite 上的最小并发冒烟（真正的
// 行锁语义在 PG：见 service_account_scope_concurrency_pg_test.go）。两种并发 PUT 的最终
// 结果只允许等于其中一个完整请求，绝不出现并集；scope 表行数等于赢家条数。
func TestServiceAccountScopeUpdateConcurrent_SQLite(t *testing.T) {
	db, tenantID, admin, machine := newSACredentialTestFixture(t)
	// SQLite 单写者：连接池收到 1 条连接让两个 goroutine 在连接层排队（不模拟 PG 行锁，
	// 行锁语义见 PG 专测）；避免 SQLite 共享缓存的 "database is locked" 噪声。
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	ctx, op := saAdminOp(t, tenantID, admin.ID)
	res1 := &model.APIResourceEntity{AppID: "", Audience: "c_api_1", Name: "并发资源一", Status: model.APIResourceStatusEnable}
	res2 := &model.APIResourceEntity{AppID: "", Audience: "c_api_2", Name: "并发资源二", Status: model.APIResourceStatusEnable}
	for _, r := range []*model.APIResourceEntity{res1, res2} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("seed resource: %v", err)
		}
	}
	svc := NewServiceAccountScopeSvc(nil)

	setA := []dtotenant.MachineUserScopeGrant{
		{ResourceID: res1.ID, Scopes: []string{"a.one", "a.two"}},
		{ResourceID: res2.ID, Scopes: []string{"a.one"}},
	}
	setB := []dtotenant.MachineUserScopeGrant{
		{ResourceID: res1.ID, Scopes: []string{"b.one"}},
		{ResourceID: res2.ID, Scopes: []string{"b.one", "b.two"}},
	}
	for round := 0; round < 10; round++ {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for i, grants := range [][]dtotenant.MachineUserScopeGrant{setA, setB} {
			wg.Add(1)
			go func(i int, grants []dtotenant.MachineUserScopeGrant) {
				defer wg.Done()
				<-start
				errs[i] = svc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{
					MachineUserID: machine.ID, Grants: grants, Operator: op,
				})
			}(i, grants)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d request %d: %v", round, i, err)
			}
		}
		var rows []model.ServiceAccountScopeEntity
		if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Where("service_account_id = ?", machine.ID).Find(&rows).Error; err != nil {
			t.Fatalf("round %d query rows: %v", round, err)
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
