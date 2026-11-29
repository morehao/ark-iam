package tenantdomain

import (
	"context"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
)

// TestSameHostReRegisterAfterReleaseNotUpserted 覆盖 L-5：旧租户 release 其 primary host 后，
// 同一 Host 可被新租户重新登记并激活；旧行保持 released（终态），新租户得到独立的 active 行，
// 不存在「按 host upsert 复活旧 released 行」的路径。
//
// 步骤：
//  1. 租户 A：primary(login.acme.com) 已 retired（隔离期已满），tenant A suspended；
//  2. A release → 该 primary 行 released（host 可重新登记）；
//  3. 租户 B（provisioning）在**同一 host** 新建 primary draft，verify → tls_ready → activate；
//  4. 断言：B 的域名 active、B 租户 active 且 issuer 派生自该 host；A 的原行仍为 released 且未被复用。
func TestSameHostReRegisterAfterReleaseNotUpserted(t *testing.T) {
	db := setupTD(t)
	const host = "login.acme.com"

	// 租户 A：suspended（offboard 后），其 primary 已 retired 且隔离期已满。
	seedTenant(t, db, "tenantA", model.TenantStatusSuspended)
	pastRetired := time.Now().Add(-(ReleaseIsolationPeriod + 24*time.Hour))
	oldID := "dA-old"
	seedDomain(t, db, "tenantA", &model.DomainEntity{
		BaseEntity:  be(oldID),
		Domain:      host,
		DomainRole:  model.DomainRolePrimary,
		DomainUsage: model.DomainUsageLogin,
		Status:      model.DomainStatusRetired,
		RetiredAt:   &pastRetired,
	})

	// A release：retired → released（满隔离期 + 审批单）。
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "tenantA"
		tx.Operator = "opA"
		return tx.Release(context.Background(), oldID, "ticket-A", time.Now())
	})
	require.NoError(t, err)
	require.Equal(t, model.DomainStatusReleased, getDomain(t, db, "tenantA", oldID).Status)

	// 租户 B：provisioning，在**同一 host** 重新登记 primary。
	seedTenant(t, db, "tenantB", model.TenantStatusProvisioning)
	newID := "dB-new"
	seedDomain(t, db, "tenantB", &model.DomainEntity{
		BaseEntity:  be(newID),
		Domain:      host,
		DomainRole:  model.DomainRolePrimary,
		DomainUsage: model.DomainUsageLogin,
		Status:      model.DomainStatusDraft,
	})
	now := time.Now()
	_, err = withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "tenantB"
		tx.Operator = "opB"
		return tx.Verify(context.Background(), newID, model.DomainVerificationManual, "", now)
	})
	require.NoError(t, err)
	_, err = withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "tenantB"
		tx.Operator = "opB"
		return tx.TLSReady(context.Background(), newID, now)
	})
	require.NoError(t, err)
	_, err = withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "tenantB"
		tx.Operator = "opB"
		return tx.Activate(context.Background(), newID)
	})
	require.NoError(t, err, "同 Host 新租户应能成功激活")

	// B：新行 active、租户 active、issuer 派生自该 host。
	require.Equal(t, model.DomainStatusActive, getDomain(t, db, "tenantB", newID).Status)
	tnB := getTenant(t, db, "tenantB")
	require.Equal(t, model.TenantStatusActive, tnB.Status)
	require.Equal(t, "https://"+host+"/oidc", tnB.Issuer)

	// 关键不变量：A 的原 released 行未被「复用/复活」。
	oldRow := getDomain(t, db, "tenantA", oldID)
	require.Equal(t, model.DomainStatusReleased, oldRow.Status, "旧租户的 released 行不得被复活")
	require.Equal(t, "tenantA", oldRow.TenantID, "旧行归属不得被改写")
	// B 是独立新行，与旧行不是同一行。
	require.NotEqual(t, oldID, newID)
}
