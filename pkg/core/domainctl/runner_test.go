package domainctl

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/core/domainauto"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	_ "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	dbgormsqlite "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	gormdao "github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// fakeResolver 返回预置 TXT（按记录名）。
type fakeResolver struct{ records map[string][]string }

func (f fakeResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	return f.records[name], nil
}

func setupDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:domainctl_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(dbgormsqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.TenantEntity{}, &model.DomainEntity{}, &model.ConsoleBindingEntity{}, &model.DomainOwnershipEntity{}, &model.DomainIssuerRetirementEntity{}))
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if s, _ := db.DB(); s != nil {
			_ = s.Close()
		}
	})
	return db
}

func seedTenant(t *testing.T, db *gorm.DB, id string) {
	tn := &model.TenantEntity{Status: model.TenantStatusProvisioning, IsolationMode: model.TenantIsolationDedicated}
	tn.ID = id
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(tn).Error)
}

func seedDraft(t *testing.T, db *gorm.DB, id, tenant, host string) {
	d := &model.DomainEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}}, TenantID: tenant, Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDraft}
	require.NoError(t, db.WithContext(dbclient.ExplicitTenantContext(context.Background(), tenant)).Create(d).Error)
}

func getDomain(t *testing.T, db *gorm.DB, tenant, id string) *model.DomainEntity {
	var d model.DomainEntity
	require.NoError(t, db.WithContext(dbclient.ExplicitTenantContext(context.Background(), tenant)).Where("id = ?", id).First(&d).Error)
	return &d
}

// TestRunVerifyOnceAdvancesOnMatchTXT：TXT 命中本租户/本域/代次 的精确值 → draft 推进 verified。
func TestRunVerifyOnceAdvancesOnMatchTXT(t *testing.T) {
	db := setupDB(t)
	seedTenant(t, db, "t1")
	seedDraft(t, db, "d1", "t1", "login.acme.com")

	r := &Runner{DB: db}
	// 先用一次「空解析」拿 token：RunVerifyOnce 内部会生成 token 再查；这里预置解析器在调用后
	// 通过自定义 resolver 读取当前 verification_token 匹配放行。
	res := &matchingResolver{db: db}
	r.Resolver = res
	out, err := r.RunVerifyOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, out.Scanned)
	require.Equal(t, 1, out.Advanced)
	require.Equal(t, model.DomainStatusVerified, getDomain(t, db, "t1", "d1").Status)
}

// matchingResolver 查库拿到该域当前 verification_token，据此回填正确 TXT（模拟权威 DNS 已写入正确值）。
type matchingResolver struct{ db *gorm.DB }

func (m *matchingResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	host := name[len(domainauto.VerifyChallengePrefix):]
	var d model.DomainEntity
	if err := m.db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Where("domain = ? AND deleted_at IS NULL", host).First(&d).Error; err != nil {
		return nil, nil
	}
	exp := domainauto.VerifyExpectation{DomainRecordID: d.ID, TenantID: d.TenantID, NormalizedHost: host, Token: d.VerificationToken, Generation: 1}
	// 复刻期望值（与 domainauto.expectedTXTValue 同构）。
	return []string{fmt.Sprintf("iam-verify;t=%s;d=%s;g=%d;k=%s", exp.TenantID, exp.DomainRecordID, exp.Generation, exp.Token)}, nil
}

// TestRunVerifyOnceNoMatchLeavesDraft：TXT 未命中 → 不推进，计入 NoMatch。
func TestRunVerifyOnceNoMatchLeavesDraft(t *testing.T) {
	db := setupDB(t)
	seedTenant(t, db, "t1")
	seedDraft(t, db, "d1", "t1", "login.acme.com")
	r := &Runner{DB: db, Resolver: fakeResolver{records: map[string][]string{}}}
	out, err := r.RunVerifyOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, out.NoMatch)
	require.Equal(t, model.DomainStatusDraft, getDomain(t, db, "t1", "d1").Status)
}

// readyProber 返回单入口已认证的实测结果。
type readyProber struct{}

func (readyProber) Probe(_ context.Context, _ string) ([]domainauto.EntryProbe, error) {
	return []domainauto.EntryProbe{{EntryPath: "/oidc", TargetInstance: "i1", CertFingerprint: "aa:bb", NotAfter: time.Now().Add(90 * 24 * time.Hour).Unix(), Authenticated: true}}, nil
}

// TestRunReadinessOnce：verified 域经实测回执推进 tls_ready（B6）。
func TestRunReadinessOnce(t *testing.T) {
	db := setupDB(t)
	seedTenant(t, db, "t1")
	d := &model.DomainEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "d1"}}, TenantID: "t1", Domain: "login.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusVerified}
	require.NoError(t, db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Create(d).Error)

	r := &Runner{DB: db, Prober: readyProber{}}
	out, err := r.RunReadinessOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, out.Scanned)
	require.Equal(t, 1, out.Advanced)
	require.Equal(t, model.DomainStatusTLSReady, getDomain(t, db, "t1", "d1").Status)
	require.Equal(t, model.DomainCertStatusReady, getDomain(t, db, "t1", "d1").CertStatus)

	// 无 Prober 时不推进。
	r2 := &Runner{DB: db}
	out2, err := r2.RunReadinessOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 0, out2.Scanned)
}
