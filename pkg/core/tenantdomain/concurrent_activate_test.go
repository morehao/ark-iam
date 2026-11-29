package tenantdomain

import (
	"context"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
)

// TestConcurrentActivateOnlyOneWins AC-9（并发逻辑）：同一租户下两个 primary 均处于 tls_ready，
// 连续发起两次 activate（单线程模拟并发竞争的两个 CAS 落定顺序）——只有第一个成功转 active，
// 第二个被「无其他 active primary」不变量拒绝，租户 issuer/epoch 只落定一次（自增 1），
// 不会出现两条 active primary。真实多协程 FOR UPDATE 竞争在 PG 集成/PG spike 验证，
// 此处锁定的胜出唯一性/幂等口径与并发下 CAS+active 校验的终局一致。
func TestConcurrentActivateOnlyOneWins(t *testing.T) {
	db := setupTD(t)
	seedTenant(t, db, "t1", model.TenantStatusProvisioning)
	seedDomain(t, db, "t1", &model.DomainEntity{
		BaseEntity: be("d1"), Domain: "login1.acme.com", DomainRole: model.DomainRolePrimary,
		DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusTLSReady,
	})
	seedDomain(t, db, "t1", &model.DomainEntity{
		BaseEntity: be("d2"), Domain: "login2.acme.com", DomainRole: model.DomainRolePrimary,
		DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusTLSReady,
	})

	// 第一个 activate：胜出，转 active。
	_, err := withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		return tx.Activate(context.Background(), "d1")
	})
	require.NoError(t, err, "第一个 activate 应成功")
	require.Equal(t, model.DomainStatusActive, getDomain(t, db, "t1", "d1").Status)

	// 第二个 activate：失败（已有 active primary），不得转 active。
	_, err = withTx(t, db, func(tx *Tx) ([]string, error) {
		tx.TenantID = "t1"
		return tx.Activate(context.Background(), "d2")
	})
	require.ErrorIs(t, err, ErrAlreadyActivePrimary, "第二个 activate 必须被拒（只一成功）")
	require.Equal(t, model.DomainStatusTLSReady, getDomain(t, db, "t1", "d2").Status, "落败的 primary 保持 tls_ready")

	// 租户：仅一条 active primary，issuer 派生自胜出域，epoch 只 +1。
	tn := getTenant(t, db, "t1")
	require.Equal(t, model.TenantStatusActive, tn.Status)
	require.Equal(t, "https://login1.acme.com/oidc", tn.Issuer)
	require.EqualValues(t, 1, tn.DomainEpoch, "两次 activate 竞争，epoch 只应自增一次")
	_ = time.Now
}
