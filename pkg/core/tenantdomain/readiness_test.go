package tenantdomain

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/core/domainauto"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
)

// fakeProber 返回单个已认证入口，供就绪回执测试。
type fakeProber struct{ notAfter int64 }

func (f fakeProber) Probe(_ context.Context, _ string) ([]domainauto.EntryProbe, error) {
	na := f.notAfter
	if na == 0 {
		na = time.Now().Add(90 * 24 * time.Hour).Unix()
	}
	return []domainauto.EntryProbe{{EntryPath: "/oidc", TargetInstance: "inst-1", RouteEpoch: 0, CertFingerprint: "aa:bb", NotAfter: na, Authenticated: true}}, nil
}

func buildTestReceipt(t *testing.T, dbReadyID, host, tenant string, epoch int64, probedAt time.Time) model.DomainReadyReceipt {
	t.Helper()
	return model.DomainReadyReceipt{
		DomainRecordID: dbReadyID, NormalizedHost: host, TenantID: tenant, ConfigEpoch: epoch, ProbedAt: probedAt.Unix(),
		Entries: model.DomainReadyReceiptEntryList{{EntryPath: "/oidc", TargetInstance: "inst-1", RouteEpoch: epoch, CertFingerprint: "aa:bb", NotAfter: time.Now().Add(90 * 24 * time.Hour).Unix()}},
	}
}

// TestConsumeReadinessReceiptJSONSafe 验证：verified→tls_ready 同事务写 ready_receipt，
// 且落库为真实 JSON（serializer 生效，非 Go struct 格式）。
func TestConsumeReadinessReceiptJSONSafe(t *testing.T) {
	db := setupTD(t)
	const host = "login.acme.com"
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	id := "d1"
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be(id), Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusVerified})
	now := time.Now()
	receipt := buildTestReceipt(t, id, host, "t1", 0, now)

	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		tx.Operator = "op"
		return tx.ConsumeReadinessReceipt(context.Background(), id, receipt, 0, now)
	})
	require.NoError(t, err)

	var raw string
	require.NoError(t, db.Raw("SELECT ready_receipt FROM iam_domain WHERE id = ?", id).Scan(&raw).Error)
	require.True(t, strings.Contains(raw, `"normalizedHost":"login.acme.com"`), "ready_receipt 必须落为 JSON，实际: %s", raw)
	require.False(t, strings.Contains(raw, "login.acme.com t1"), "不得落 Go struct 格式")

	d := getDomain(t, db, "t1", id)
	require.Equal(t, model.DomainStatusTLSReady, d.Status)
	require.Equal(t, model.DomainCertStatusReady, d.CertStatus)
	require.NotNil(t, d.ReadyReceiptAt)
}

// TestConsumeReadinessRejectsStale 过期回执（>5min）必须拒绝。
func TestConsumeReadinessRejectsStale(t *testing.T) {
	db := setupTD(t)
	const host = "login.acme.com"
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	id := "d1"
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be(id), Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusVerified})
	now := time.Now()
	receipt := buildTestReceipt(t, id, host, "t1", 0, now.Add(-10*time.Minute)) // 10 分钟前
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		return tx.ConsumeReadinessReceipt(context.Background(), id, receipt, 0, now)
	})
	require.ErrorIs(t, err, ErrReceiptRejected)
}

// TestConsumeReadinessRejectsEpochMismatch 代次不符必须拒绝。
func TestConsumeReadinessRejectsEpochMismatch(t *testing.T) {
	db := setupTD(t)
	const host = "login.acme.com"
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	id := "d1"
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be(id), Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusVerified})
	now := time.Now()
	receipt := buildTestReceipt(t, id, host, "t1", 5, now) // 回执代次 5，当前 3
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		return tx.ConsumeReadinessReceipt(context.Background(), id, receipt, 3, now)
	})
	require.ErrorIs(t, err, ErrReceiptRejected)
}

// TestBuildReceiptRejectsUnauthenticated 未认证入口不得产出回执。
func TestBuildReceiptRejectsUnauthenticated(t *testing.T) {
	_, err := domainauto.BuildReceipt(domainauto.ReadyRequest{DomainRecordID: "d1", NormalizedHost: "h", TenantID: "t1"},
		[]domainauto.EntryProbe{{EntryPath: "/x", Authenticated: false}}, time.Now())
	require.ErrorIs(t, err, domainauto.ErrReceiptEntryBad)
}
