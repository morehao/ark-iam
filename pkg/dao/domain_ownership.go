package dao

import (
	"context"
	"errors"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
)

// DomainOwnershipDao 承载 iam_domain_ownership（C3 不可变历史归属账本）的读写。
//
// 作用域约定：本表无 tenant_id 列（归属租户是 owner_tenant_id 语义列），已登记为全局表，
// 所有读写都走 dbclient.CrossTenantContext。
type DomainOwnershipDao struct {
	*gormdao.Dao[model.DomainOwnershipEntity, model.DomainOwnershipEntityList, string]
}

func NewDomainOwnershipDao(opts ...DaoOption) *DomainOwnershipDao {
	return &DomainOwnershipDao{
		Dao: gormdao.NewDao[model.DomainOwnershipEntity, model.DomainOwnershipEntityList, string](
			model.TableNameDomainOwnership, "DomainOwnershipDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *DomainOwnershipDao 类型，供 tenantdomain 链式调用）。
func (d *DomainOwnershipDao) WithTxDB(tx *gorm.DB) *DomainOwnershipDao {
	return &DomainOwnershipDao{Dao: d.WithTx(tx)}
}

// GetByScopeValue 按 (scope, value) 取归属行（跨租户读取）。
func (d *DomainOwnershipDao) GetByScopeValue(ctx context.Context, scope model.DomainOwnershipScope, value string) (*model.DomainOwnershipEntity, error) {
	var entity model.DomainOwnershipEntity
	err := d.DB(dbclient.CrossTenantContext(ctx)).Model(&model.DomainOwnershipEntity{}).
		Where("scope = ? AND value = ?", scope, value).
		Where("deleted_at IS NULL").
		First(&entity).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &entity, nil
}

// InsertWithTx 在调用方事务内写一条归属行（跨租户作用域）。
// 唯一索引 (scope,value) 兜底：重复写会撞键（并发抢占最多一个成功）。
func (d *DomainOwnershipDao) InsertWithTx(ctx context.Context, tx *gorm.DB, entity *model.DomainOwnershipEntity) error {
	return d.WithTx(tx).DB(dbclient.CrossTenantContext(ctx)).Create(entity).Error
}

// OwnershipVerdict 是 AssertOwnedBy 的判定结果。
type OwnershipVerdict int

const (
	// OwnershipAllowedNeverPublished 从未发布 → 允许首次登记/发布。
	OwnershipAllowedNeverPublished OwnershipVerdict = iota
	// OwnershipAllowedSameTenant 已归属本租户且未冻结 → 允许重登记/重发布。
	OwnershipAllowedSameTenant
	// OwnershipRejectedFrozen 归属行 frozen=enable（历史不明/冲突）→ fail-closed 拒绝。
	OwnershipRejectedFrozen
	// OwnershipRejectedOtherTenant 已归属别的租户 → 拒绝跨租户转让/发布。
	OwnershipRejectedOtherTenant
)

// AssertOwnedBy 判定 (scope, value) 的历史归属是否允许 tenantID 使用（C3）。
//
// 规则（按历史归属判定，不看 iam_domain 当前角色）：
//   - 无归属行（从未发布）→ OwnershipAllowedNeverPublished；
//   - frozen=enable（历史不明/冲突）→ OwnershipRejectedFrozen（fail-closed，先于租户判断）；
//   - owner_tenant_id == tenantID → OwnershipAllowedSameTenant；
//   - owner_tenant_id != tenantID → OwnershipRejectedOtherTenant。
//
// 返回 (verdict, entity, error)：存储错误单独返回（err!=nil 时 verdict 无意义）。
func (d *DomainOwnershipDao) AssertOwnedBy(ctx context.Context, scope model.DomainOwnershipScope, value, tenantID string) (OwnershipVerdict, *model.DomainOwnershipEntity, error) {
	row, err := d.GetByScopeValue(ctx, scope, value)
	if err != nil {
		return 0, nil, err
	}
	if row == nil {
		return OwnershipAllowedNeverPublished, nil, nil
	}
	if row.Frozen == model.DomainOwnershipFrozenEnable {
		return OwnershipRejectedFrozen, row, nil
	}
	if row.OwnerTenantID != tenantID {
		return OwnershipRejectedOtherTenant, row, nil
	}
	return OwnershipAllowedSameTenant, row, nil
}

// ListAll 取全部归属行（回填对账/运维核查用，跨租户读取）。
func (d *DomainOwnershipDao) ListAll(ctx context.Context) (model.DomainOwnershipEntityList, error) {
	var list model.DomainOwnershipEntityList
	err := d.DB(dbclient.CrossTenantContext(ctx)).Model(&model.DomainOwnershipEntity{}).
		Where("deleted_at IS NULL").Find(&list).Error
	if err != nil {
		return nil, err
	}
	return list, nil
}
