package tenantdomain

import (
	"context"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
)

// TestSwitchPrimaryDomainAtomic 覆盖 S11：old active primary + new tls_ready(带新鲜回执) → 原子切换。
// 提交态恰一个 active primary；issuer 切到新；旧域 disabled；epoch 变化。
func TestSwitchPrimaryDomainAtomic(t *testing.T) {
	db := setupTD(t)
	seedTenant(t, db, "t1", model.TenantStatusActive)
	// 当前主域 old（active）。
	oldID := "d-old"
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be(oldID), Domain: "old.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive})
	// 目标主域 new（tls_ready + 新鲜回执，代次=租户当前 epoch）。
	now := time.Now()
	newID := "d-new"
	seedDomain(t, db, "t1", &model.DomainEntity{
		BaseEntity: be(newID), Domain: "new.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusTLSReady,
		TLSReadyAt: &now, ReadyReceiptAt: &now,
		ReadyReceipt: model.DomainReadyReceipt{DomainRecordID: newID, NormalizedHost: "new.acme.com", TenantID: "t1", ConfigEpoch: 0, ProbedAt: now.Unix(),
			Entries: model.DomainReadyReceiptEntryList{{EntryPath: "/oidc", TargetInstance: "i1", CertFingerprint: "aa", NotAfter: now.Add(90 * 24 * time.Hour).Unix()}}},
	})
	// 设 tenant 当前 epoch=0（默认），与回执代次一致。

	var res *SwitchResult
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		tx.Operator = "op"
		r, e := tx.SwitchPrimaryDomain(context.Background(), newID)
		res = r
		if e != nil {
			return nil, e
		}
		return r.AffectedHosts, nil
	})
	require.NoError(t, err)
	require.Equal(t, oldID, res.OldPrimaryID)
	require.Equal(t, newID, res.NewPrimaryID)

	// 恰一个 active primary = new。
	require.Equal(t, model.DomainStatusDisabled, getDomain(t, db, "t1", oldID).Status)
	require.Equal(t, model.DomainStatusActive, getDomain(t, db, "t1", newID).Status)
	// issuer 切到新域。
	require.Equal(t, "https://new.acme.com/oidc", getTenant(t, db, "t1").Issuer)
	// ownership 写了新 primary。
	hostRow := getOwnership(t, db, model.DomainOwnershipScopeHost, "new.acme.com")
	require.NotNil(t, hostRow)
	require.Equal(t, "t1", hostRow.OwnerTenantID)
}

// TestSwitchPrimaryDomainRejectsStaleReceipt：目标 tls_ready 但回执过期 → 拒绝（B6）。
func TestSwitchPrimaryDomainRejectsStaleReceipt(t *testing.T) {
	db := setupTD(t)
	seedTenant(t, db, "t1", model.TenantStatusActive)
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be("d-old"), Domain: "old.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive})
	now := time.Now()
	stale := now.Add(-10 * time.Minute)
	seedDomain(t, db, "t1", &model.DomainEntity{
		BaseEntity: be("d-new"), Domain: "new.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusTLSReady,
		TLSReadyAt: &now, ReadyReceiptAt: &stale,
		ReadyReceipt: model.DomainReadyReceipt{DomainRecordID: "d-new", NormalizedHost: "new.acme.com", TenantID: "t1", ConfigEpoch: 0, ProbedAt: stale.Unix(),
			Entries: model.DomainReadyReceiptEntryList{{EntryPath: "/oidc", TargetInstance: "i1", CertFingerprint: "aa", NotAfter: now.Add(time.Hour).Unix()}}},
	})
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		_, e := tx.SwitchPrimaryDomain(context.Background(), "d-new")
		return nil, e
	})
	require.ErrorIs(t, err, ErrReceiptRejected, "stale receipt must reject switch")
	// 状态不变：old 仍 active、new 仍 tls_ready。
	require.Equal(t, model.DomainStatusActive, getDomain(t, db, "t1", "d-old").Status)
	require.Equal(t, model.DomainStatusTLSReady, getDomain(t, db, "t1", "d-new").Status)
}

// TestSwitchWritesRetirementWindow：切换写旧 issuer 只读窗口，Tend=Emax+30s，max_issued_exp 抬高。
func TestSwitchWritesRetirementWindow(t *testing.T) {
	db := setupTD(t)
	seedTenant(t, db, "t1", model.TenantStatusActive)
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be("d-old"), Domain: "old.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive})
	now := time.Now()
	seedDomain(t, db, "t1", &model.DomainEntity{
		BaseEntity: be("d-new"), Domain: "new.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusTLSReady,
		TLSReadyAt: &now, ReadyReceiptAt: &now,
		ReadyReceipt: model.DomainReadyReceipt{DomainRecordID: "d-new", NormalizedHost: "new.acme.com", TenantID: "t1", ConfigEpoch: 0, ProbedAt: now.Unix(),
			Entries: model.DomainReadyReceiptEntryList{{EntryPath: "/oidc", TargetInstance: "i1", CertFingerprint: "aa", NotAfter: now.Add(24 * time.Hour).Unix()}}},
	})
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		tx.Operator = "op"
		tx.MaxTokenTTL = time.Hour
		_, e := tx.SwitchPrimaryDomain(context.Background(), "d-new")
		return nil, e
	})
	require.NoError(t, err)

	var row model.DomainIssuerRetirementEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Where("old_host = ?", "old.acme.com").First(&row).Error)
	require.Equal(t, "https://old.acme.com/oidc", row.OldIssuer)
	require.Equal(t, "t1", row.TenantID)
	// Tend = Emax + 30s，且 Emax >= now+1h。
	require.Equal(t, row.EmaxExp+30, row.Tend.Unix())
	require.GreaterOrEqual(t, row.EmaxExp, now.Add(time.Hour).Unix()-1)
	// max_issued_exp 抬高至 Emax。
	require.GreaterOrEqual(t, getTenant(t, db, "t1").MaxIssuedExp, row.EmaxExp)
}
