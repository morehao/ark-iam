package tenantdomain

import (
	"context"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedOwnership 直接在跨租户作用域插入一条归属行（模拟回填）。
func seedOwnership(t *testing.T, db *gorm.DB, scope model.DomainOwnershipScope, value, owner string, frozen model.DomainOwnershipFrozen) {
	t.Helper()
	row := &model.DomainOwnershipEntity{Scope: scope, Value: value, OwnerTenantID: owner, FirstPublishedAt: time.Now(), Frozen: frozen}
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(row).Error)
}

// getOwnership 读归属行（跨租户）。
func getOwnership(t *testing.T, db *gorm.DB, scope model.DomainOwnershipScope, value string) *model.DomainOwnershipEntity {
	t.Helper()
	row, err := dao.NewDomainOwnershipDao(dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return db })).GetByScopeValue(context.Background(), scope, value)
	require.NoError(t, err)
	return row
}

// TestActivateWritesOwnershipSameTx 验证 T6：primary 首次发布（Activate）同事务写 host+issuer 两条归属。
func TestActivateWritesOwnershipSameTx(t *testing.T) {
	db := setupTD(t)
	const host = "login.acme.com"
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	id := "d1"
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be(id), Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDraft})
	now := time.Now()
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.Verify(context.Background(), id, model.DomainVerificationManual, "", now) })
	require.NoError(t, err)
	_, err = withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.TLSReady(context.Background(), id, now) })
	require.NoError(t, err)
	_, err = withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.Activate(context.Background(), id) })
	require.NoError(t, err)

	hostRow := getOwnership(t, db, model.DomainOwnershipScopeHost, host)
	require.NotNil(t, hostRow, "Activate 应同事务写 host 归属")
	require.Equal(t, "t1", hostRow.OwnerTenantID)
	issuerRow := getOwnership(t, db, model.DomainOwnershipScopeIssuer, "https://"+host+"/oidc")
	require.NotNil(t, issuerRow, "Activate 应同事务写 issuer 归属")
	require.Equal(t, "t1", issuerRow.OwnerTenantID)
}

// TestReActivateKeepsFirstPublishedAt 验证归属行不可变：本租户重新发布不覆盖 first_published_at。
func TestReActivateKeepsFirstPublishedAt(t *testing.T) {
	db := setupTD(t)
	const host = "login.acme.com"
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	id := "d1"
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be(id), Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDraft})
	now := time.Now()
	_, _ = withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.Verify(context.Background(), id, model.DomainVerificationManual, "", now) })
	_, _ = withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.TLSReady(context.Background(), id, now) })
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.Activate(context.Background(), id) })
	require.NoError(t, err)
	first := getOwnership(t, db, model.DomainOwnershipScopeHost, host)

	// 直接再调 recordOwnership（本租户）模拟重发布。
	_, err = withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		return nil, tx.recordOwnership(context.Background(), model.DomainOwnershipScopeHost, host, time.Now().Add(time.Hour))
	})
	require.NoError(t, err)
	again := getOwnership(t, db, model.DomainOwnershipScopeHost, host)
	require.Equal(t, first.FirstPublishedAt.Unix(), again.FirstPublishedAt.Unix(), "首次发布时刻不得被覆盖")
}

// TestActivateRejectsHostOwnedByOtherTenant 验证 C3：曾发布给其他租户的 host 不能再被本租户激活。
func TestActivateRejectsHostOwnedByOtherTenant(t *testing.T) {
	db := setupTD(t)
	const host = "login.acme.com"
	seedTenant(t, db, "t2", model.TenantStatusProvisioning)
	// 回填：host 历史上归 tenantA。
	seedOwnership(t, db, model.DomainOwnershipScopeHost, host, "tenantA", model.DomainOwnershipFrozenDisable)

	id := "d2"
	seedDomain(t, db, "t2", &model.DomainEntity{BaseEntity: be(id), Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDraft})
	now := time.Now()
	_, _ = withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t2"; tx.Operator = "op"; return tx.Verify(context.Background(), id, model.DomainVerificationManual, "", now) })
	_, _ = withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t2"; tx.Operator = "op"; return tx.TLSReady(context.Background(), id, now) })
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t2"; tx.Operator = "op"; return tx.Activate(context.Background(), id) })
	require.ErrorIs(t, err, ErrHostOwnedByOther, "跨租户复用已发布 host 必须拒绝")
}

// TestActivateRejectsFrozenOwnership 验证：归属冻结（历史不明/冲突）fail-closed 拒绝发布。
func TestActivateRejectsFrozenOwnership(t *testing.T) {
	db := setupTD(t)
	const host = "login.acme.com"
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	seedOwnership(t, db, model.DomainOwnershipScopeHost, host, "t1", model.DomainOwnershipFrozenEnable) // 冻结（即便同租户）

	id := "d1"
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be(id), Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDraft})
	now := time.Now()
	_, _ = withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.Verify(context.Background(), id, model.DomainVerificationManual, "", now) })
	_, _ = withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.TLSReady(context.Background(), id, now) })
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) { tx.TenantID = "t1"; tx.Operator = "op"; return tx.Activate(context.Background(), id) })
	require.ErrorIs(t, err, ErrHostFrozen, "归属冻结必须 fail-closed 拒绝")
}

// TestAssertOwnershipNeverPublishedAllowed 验证：从未发布的 host 允许（nil 无行）。
func TestAssertOwnershipNeverPublishedAllowed(t *testing.T) {
	db := setupTD(t)
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		return nil, tx.AssertOwnership(context.Background(), model.DomainOwnershipScopeHost, "fresh.example.com")
	})
	require.NoError(t, err, "从未发布的 host 应允许")
}

// TestBackfillOwnership 验证 C3 存量回填：单一租户曾发布行写归属；多租户同 host 冲突冻结；
// 幂等（二次执行不重复写）。
func TestBackfillOwnership(t *testing.T) {
	db := setupTD(t)
	// t1 曾发布 login.acme.com（active）；t2 有一个从未发布的 draft 不参与。
	seedDomain(t, db, "t1", &model.DomainEntity{BaseEntity: be("b1"), Domain: "login.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive})
	seedDomain(t, db, "t2", &model.DomainEntity{BaseEntity: be("b2"), Domain: "draft2.example.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDraft})

	res, err := BackfillOwnership(context.Background(), db)
	require.NoError(t, err)
	require.Equal(t, 1, res.HostRecorded, "host 归属应为 1 条")
	require.Equal(t, 1, res.IssuerRecorded, "issuer 归属应为 1 条")
	hostRow := getOwnership(t, db, model.DomainOwnershipScopeHost, "login.acme.com")
	require.NotNil(t, hostRow)
	require.Equal(t, "t1", hostRow.OwnerTenantID)
	require.Nil(t, getOwnership(t, db, model.DomainOwnershipScopeHost, "draft2.example.com"), "从未发布的 host 不入账")

	// 幂等：再次回填不新增。
	res2, err := BackfillOwnership(context.Background(), db)
	require.NoError(t, err)
	require.Equal(t, 0, res2.HostRecorded+res2.IssuerRecorded, "二次回填应幂等不新增")
}

// TestBackfillOwnershipConflictFrozen 验证历史冲突（多租户同一 host 都曾发布）→ 冻结。
func TestBackfillOwnershipConflictFrozen(t *testing.T) {
	db := setupTD(t)
	// 历史脏数据：同一 host 两条已发布行属不同租户（唯一索引下仅 released+active 可共存）。
	seedDomain(t, db, "tOld", &model.DomainEntity{BaseEntity: be("c1"), Domain: "shared.example.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusReleased})
	seedDomain(t, db, "tNew", &model.DomainEntity{BaseEntity: be("c2"), Domain: "shared.example.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive})

	res, err := BackfillOwnership(context.Background(), db)
	require.NoError(t, err)
	require.GreaterOrEqual(t, res.Frozen, 1, "冲突应至少冻结 1 条(host/issuer)")
	row := getOwnership(t, db, model.DomainOwnershipScopeHost, "shared.example.com")
	require.NotNil(t, row)
	require.Equal(t, model.DomainOwnershipFrozenEnable, row.Frozen, "冲突 host 必须冻结 fail-closed")
}
