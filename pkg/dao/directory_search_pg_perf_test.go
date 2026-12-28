//go:build pg

package dao

import (
	"context"
	"fmt"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// 设计 §7 的样本压测（-tags pg + DIRECTORY_PERF=1 才跑）。
//
// 样本：单租户 10 万 user、30 万部门关系、50 万角色绑定；
// 20 并发；测「精确定位」「子树与角色交集」「双展开」三类查询的 p95。
// 目标（暂定假设）：p95 分别 < 100 / 300 / 500 ms。
//
// 运行：DIRECTORY_PERF=1 go test -tags pg ./pkg/dao/ -run TestDirectorySearchPostgres_PerfSample -v -timeout 30m

const (
	perfTenant  = "perf-tenant"
	perfUsers   = 100000
	perfDepts   = 1000
	perfRoles   = 200
	perfConcur  = 20
	perfRunEach = 20 * time.Second
)

func perfPhone(i int) string { return fmt.Sprintf("+86138%08d", i) }

func TestDirectorySearchPostgres_PerfSample(t *testing.T) {
	if os.Getenv("DIRECTORY_PERF") == "" {
		t.Skip("set DIRECTORY_PERF=1 to run the design §7 sample perf test")
	}
	db := openDirectoryPGWith(t, false)
	// 固定连接池大小，避免 20 并发 + 默认 MaxIdleConns=2 造成连接反复开关（临时端口耗尽）。
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(perfConcur + 5)
		sqlDB.SetMaxIdleConns(perfConcur + 5)
		sqlDB.SetConnMaxLifetime(time.Hour)
	}
	perfSeed(t, db)

	ctx := dbclient.CurrentTenantContext(context.Background(), perfTenant)
	q := func(c context.Context) *gorm.DB { return db.WithContext(c) }
	userDao := NewUserDao(WithDBGetter(q))
	deptUserDao := NewDepartmentUserDao(WithDBGetter(q))
	userRoleDao := NewUserRoleDao(WithDBGetter(q))

	// 取样本用的 dept id / phone / 角色 app。
	var rootDept model.DepartmentEntity
	if err := db.WithContext(ctx).Where("tenant_id = ? AND parent_id = ''", perfTenant).First(&rootDept).Error; err != nil {
		t.Fatalf("root dept: %v", err)
	}
	targetPhone := perfPhone(perfUsers / 2)

	cases := []struct {
		name string
		run  func() error
	}{
		{"精确定位 phone+status", func() error {
			_, err := userDao.SearchDirectoryMembers(ctx, DirectoryMemberCond{
				Limit: 21,
				Filter: &directory.MemberFilter{And: []directory.MemberFilter{
					{Phone: &directory.EqFilter{Eq: targetPhone}},
					{Status: &directory.InFilter[directory.MemberStatus]{In: []directory.MemberStatus{directory.MemberStatusActive}}},
				}},
			})
			return err
		}},
		{"子树与角色交集", func() error {
			_, err := userDao.SearchDirectoryMembers(ctx, DirectoryMemberCond{
				AllowedAppIDs: []string{"app1"},
				Limit:         21,
				Filter: &directory.MemberFilter{And: []directory.MemberFilter{
					{Department: &directory.MemberDepartmentFilter{DepartmentIDs: []string{rootDept.ID}, Scope: directory.DepartmentScopeSubtree,
						RelationTypes: []directory.DepartmentRelationType{directory.DepartmentRelationPrimary}}},
					{Role: &directory.MemberRoleFilter{AppID: "app1"}},
				}},
			})
			return err
		}},
		{"双展开", func() error {
			rows, err := userDao.SearchDirectoryMembers(ctx, DirectoryMemberCond{
				AllowedAppIDs: []string{"app1"},
				Limit:         21,
				Filter:        &directory.MemberFilter{Status: &directory.InFilter[directory.MemberStatus]{In: []directory.MemberStatus{directory.MemberStatusActive}}},
			})
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return nil
			}
			ids := make([]string, 0, len(rows))
			for i := range rows {
				if i < 20 { // 每页 limit=20
					ids = append(ids, rows[i].ID)
				}
			}
			if _, err := deptUserDao.ListDirectoryMemberDepartments(ctx, ids, 501); err != nil {
				return err
			}
			_, err = userRoleDao.ListDirectoryMemberRoles(ctx, ids, []string{"app1"}, 501)
			return err
		}},
	}

	for _, tc := range cases {
		p50, p95, p99, n, errs, firstErr := perfMeasure(perfConcur, perfRunEach, tc.run)
		t.Logf("[PERF] %-24s n=%-7d errs=%d p50=%v p95=%v p99=%v err=%v", tc.name, n, errs, p50, p95, p99, firstErr)
	}
}

func perfMeasure(concurrency int, dur time.Duration, fn func() error) (p50, p95, p99 time.Duration, total int, errs int, firstErr error) {
	var mu sync.Mutex
	var lats []time.Duration
	var errCnt int
	deadline := time.Now().Add(dur)
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var local []time.Duration
			localErrs := 0
			var localFirst error
			for time.Now().Before(deadline) {
				s := time.Now()
				e := fn()
				local = append(local, time.Since(s))
				if e != nil {
					localErrs++
					if localFirst == nil {
						localFirst = e
					}
				}
			}
			mu.Lock()
			lats = append(lats, local...)
			errCnt += localErrs
			if firstErr == nil && localFirst != nil {
				firstErr = localFirst
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	pct := func(p float64) time.Duration {
		if len(lats) == 0 {
			return 0
		}
		idx := int(float64(len(lats)-1) * p)
		return lats[idx]
	}
	return pct(0.50), pct(0.95), pct(0.99), len(lats), errCnt, firstErr
}

func perfSeed(t *testing.T, db *gorm.DB) {
	t.Helper()
	var cnt int64
	_ = db.Raw("select count(*) from iam_user where tenant_id = ?", perfTenant).Scan(&cnt).Error
	if cnt >= perfUsers {
		t.Logf("perf tenant data already seeded (%d users), skip seeding", cnt)
		perfFixDeptPaths(db)
		_ = db.Exec("ANALYZE iam_user, iam_department, iam_department_user, iam_role, iam_user_role, iam_person").Error
		return
	}
	t.Logf("seeding perf tenant: users=%d depts=%d roles=%d (may take a few minutes)", perfUsers, perfDepts, perfRoles)

	start := time.Now()
	// persons（phone 精确叶子需要）
	persons := make([]model.PersonEntity, 0, perfUsers)
	for i := 0; i < perfUsers; i++ {
		ph := perfPhone(i)
		persons = append(persons, model.PersonEntity{Name: fmt.Sprintf("用户%06d", i), PrimaryPhone: &ph})
	}
	if err := db.CreateInBatches(persons, 2000).Error; err != nil {
		t.Fatalf("seed persons: %v", err)
	}
	users := make([]model.UserEntity, 0, perfUsers)
	for i := 0; i < perfUsers; i++ {
		users = append(users, model.UserEntity{
			TenantID: perfTenant, PersonID: persons[i].ID, UserType: model.UserTypeMember,
			Name: fmt.Sprintf("用户%06d", i), Status: model.UserStatusActive,
		})
	}
	if err := db.CreateInBatches(users, 2000).Error; err != nil {
		t.Fatalf("seed users: %v", err)
	}
	t.Logf("seeded persons+users in %v", time.Since(start))

	// departments: 1 root + 999 children
	root := model.DepartmentEntity{TenantID: perfTenant, Name: "根部门", Status: model.DeptNodeStatusEnable, DeptDepth: 1}
	if err := db.Create(&root).Error; err != nil {
		t.Fatalf("seed root dept: %v", err)
	}
	_ = db.Exec("UPDATE iam_department SET dept_path = ? WHERE id = ?", "/"+root.ID, root.ID).Error
	children := make([]model.DepartmentEntity, 0, perfDepts-1)
	for i := 0; i < perfDepts-1; i++ {
		children = append(children, model.DepartmentEntity{TenantID: perfTenant, ParentID: root.ID, Name: fmt.Sprintf("部门%04d", i), Status: model.DeptNodeStatusEnable, DeptDepth: 2})
	}
	if err := db.CreateInBatches(children, 500).Error; err != nil {
		t.Fatalf("seed dept children: %v", err)
	}
	perfFixDeptPaths(db)

	// dept relations: 3 per user = 300k
	const relBatch = 3000
	relBuf := make([]model.DepartmentUserEntity, 0, relBatch)
	flushRels := func() {
		if len(relBuf) == 0 {
			return
		}
		if err := db.CreateInBatches(relBuf, relBatch).Error; err != nil {
			t.Fatalf("seed dept relations: %v", err)
		}
		relBuf = relBuf[:0]
	}
	for i := 0; i < perfUsers; i++ {
		d1 := children[i%len(children)].ID
		d2 := children[(i+1)%len(children)].ID
		d3 := children[(i+2)%len(children)].ID
		relBuf = append(relBuf,
			model.DepartmentUserEntity{TenantID: perfTenant, DepartmentID: d1, UserID: users[i].ID, RelationType: model.DeptUserRelationPrimary},
			model.DepartmentUserEntity{TenantID: perfTenant, DepartmentID: d2, UserID: users[i].ID, RelationType: model.DeptUserRelationSecondary},
			model.DepartmentUserEntity{TenantID: perfTenant, DepartmentID: d3, UserID: users[i].ID, RelationType: model.DeptUserRelationLeader},
		)
		if len(relBuf) >= relBatch {
			flushRels()
		}
	}
	flushRels()
	t.Logf("seeded 300k dept relations in %v", time.Since(start))

	// roles: 200, user_role: 5 per user = 500k
	roles := make([]model.RoleEntity, 0, perfRoles)
	for i := 0; i < perfRoles; i++ {
		roles = append(roles, model.RoleEntity{TenantID: perfTenant, AppID: "app1", Code: model.RoleCode(fmt.Sprintf("role_%04d", i)), Name: fmt.Sprintf("角色%04d", i)})
	}
	if err := db.CreateInBatches(roles, 200).Error; err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	urBatch := 3000
	urBuf := make([]model.UserRoleEntity, 0, urBatch)
	flushUR := func() {
		if len(urBuf) == 0 {
			return
		}
		if err := db.CreateInBatches(urBuf, urBatch).Error; err != nil {
			t.Fatalf("seed user_role: %v", err)
		}
		urBuf = urBuf[:0]
	}
	for i := 0; i < perfUsers; i++ {
		for k := 0; k < 5; k++ {
			urBuf = append(urBuf, model.UserRoleEntity{TenantID: perfTenant, UserID: users[i].ID, RoleID: roles[(i*5+k)%len(roles)].ID})
		}
		if len(urBuf) >= urBatch {
			flushUR()
		}
	}
	flushUR()
	// 刚大流量灌数后刷新规划器统计，避免 stale stats 让计划退化。
	_ = db.Exec("ANALYZE iam_user, iam_department, iam_department_user, iam_role, iam_user_role, iam_person").Error
	t.Logf("seeded roles+500k user_role, total seeding %v", time.Since(start))
}

// perfFixDeptPaths 用原生 SQL（绕过 tenant 插件）修正 dept_path：
//
//	root:     "/<rootID>"
//	children: "/<rootID>/<childID>"
func perfFixDeptPaths(db *gorm.DB) {
	// 用 Raw 读（绕过 tenant 插件：无作用域 ctx 时插件 fail-closed 会查不到）。
	var rootID string
	if err := db.Raw("select id from iam_department where tenant_id = ? and parent_id = '' limit 1", perfTenant).Scan(&rootID).Error; err != nil || rootID == "" {
		return
	}
	_ = db.Exec("UPDATE iam_department SET dept_path = ? WHERE id = ?", "/"+rootID, rootID).Error
	_ = db.Exec("UPDATE iam_department SET dept_path = ? || '/' || id WHERE tenant_id = ? AND parent_id = ?", "/"+rootID, perfTenant, rootID).Error
}
