package tenantdomain

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"
)

// 本文件实现 C3「不可变历史归属」在状态机内的接入（v3 §5.5 / §6）：
//   - 首次发布（primary → active、SwitchPrimaryDomain 升新）时**同事务**写
//     owner(issuer→租户) + owner(Host→租户)，保证「写归属」与「变可路由」原子；
//   - 发布前用 AssertOwnership 按**历史归属**（不看当前 iam_domain 角色）判定是否允许；
//   - Release/Offboard/软删**不删不转**归属行（不可变账，本包不提供删除路径）。

// ErrHostOwnedByOther 曾发布 host/issuer 已被其他租户占用（C3 跨租户复用拒绝）。
var ErrHostOwnedByOther = errors.New("tenantdomain: host/issuer owned by another tenant")

// ErrHostFrozen 该 host/issuer 归属冻结（历史不明/冲突），fail-closed 拒绝发布。
var ErrHostFrozen = errors.New("tenantdomain: host/issuer ownership frozen")

// ownershipDao 返回绑定本 tx 的归属 DAO（所有读写都必须走事务连接，避免与事务锁争用）。
func (t *Tx) ownershipDao() *dao.DomainOwnershipDao {
	return dao.NewDomainOwnershipDao().WithTxDB(t.DB)
}

// AssertOwnership 在发布前按历史归属判定租户是否有权使用该 host/issuer（C3）。
// 用于 Create / grant / 重登记 / binding 发布 / Activate / SwitchPrimaryDomain 全路径。
// 无归属行（从未发布）或归属本租户 → 通过；冻结或归属他租户 → 返回对应哨兵错误。
func (t *Tx) AssertOwnership(ctx context.Context, scope model.DomainOwnershipScope, value string) error {
	verdict, _, err := t.ownershipDao().AssertOwnedBy(ctx, scope, value, t.TenantID)
	if err != nil {
		return err
	}
	switch verdict {
	case dao.OwnershipRejectedFrozen:
		return ErrHostFrozen
	case dao.OwnershipRejectedOtherTenant:
		return ErrHostOwnedByOther
	default:
		return nil
	}
}

// recordOwnership 在发布事务内幂等写入 (scope,value) → 本租户的归属行（不可变）。
//   - 无行：新增 owner_tenant_id=本租户、first_published_at=now、frozen=disable；
//   - 已有本租户行：不动（首次发布时刻不覆盖）；
//   - 已有他租户/冻结行：返回对应哨兵错误（并发抢占时唯一索引 + 本判定双保险）。
func (t *Tx) recordOwnership(ctx context.Context, scope model.DomainOwnershipScope, value string, now time.Time) error {
	verdict, _, err := t.ownershipDao().AssertOwnedBy(ctx, scope, value, t.TenantID)
	if err != nil {
		return err
	}
	switch verdict {
	case dao.OwnershipRejectedFrozen:
		return ErrHostFrozen
	case dao.OwnershipRejectedOtherTenant:
		return ErrHostOwnedByOther
	case dao.OwnershipAllowedSameTenant:
		return nil // 已归属本租户，不覆盖首次发布时刻
	}
	// OwnershipAllowedNeverPublished：首次发布写归属。
	row := &model.DomainOwnershipEntity{
		Scope:            scope,
		Value:            value,
		OwnerTenantID:    t.TenantID,
		FirstPublishedAt: now,
		Frozen:           model.DomainOwnershipFrozenDisable,
	}
	return t.ownershipDao().InsertWithTx(ctx, t.DB, row)
}

// recordPublishOwnership 首次发布 primary 时同事务写 issuer 与 Host 两条归属。
func (t *Tx) recordPublishOwnership(ctx context.Context, host, issuer string, now time.Time) error {
	if err := t.recordOwnership(ctx, model.DomainOwnershipScopeHost, host, now); err != nil {
		return err
	}
	if issuer != "" {
		if err := t.recordOwnership(ctx, model.DomainOwnershipScopeIssuer, issuer, now); err != nil {
			return err
		}
	}
	return nil
}
