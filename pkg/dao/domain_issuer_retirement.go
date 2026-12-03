package dao

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
)

// DomainIssuerRetirementDao 承载 iam_domain_issuer_retirement（旧 issuer 只读验签窗口，v3 §5.9）。
//
// 表含 tenant_id 列（走租户隔离插件）：读旧 host 的活跃窗口在 Host 解析入口用 CrossTenant，
// 写入在切换事务内用该租户作用域。
type DomainIssuerRetirementDao struct {
	*gormdao.Dao[model.DomainIssuerRetirementEntity, model.DomainIssuerRetirementEntityList, string]
}

// NewDomainIssuerRetirementDao 构造 DAO。
func NewDomainIssuerRetirementDao(opts ...DaoOption) *DomainIssuerRetirementDao {
	return &DomainIssuerRetirementDao{
		Dao: gormdao.NewDao[model.DomainIssuerRetirementEntity, model.DomainIssuerRetirementEntityList, string](
			model.TableNameDomainIssuerRetirement, "DomainIssuerRetirementDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO。
func (d *DomainIssuerRetirementDao) WithTxDB(tx *gorm.DB) *DomainIssuerRetirementDao {
	return &DomainIssuerRetirementDao{Dao: d.WithTx(tx)}
}

// GetActiveByHost 跨租户查某旧 host 的活跃只读窗口（t0 <= now < tend）。无窗口返回 (nil, nil)。
// Host 解析入口用（Host 解析无租户上下文，须显式跨租户）。
func (d *DomainIssuerRetirementDao) GetActiveByHost(ctx context.Context, host string, now time.Time) (*model.DomainIssuerRetirementEntity, error) {
	var entity model.DomainIssuerRetirementEntity
	err := d.DB(dbclient.CrossTenantContext(ctx)).Model(&model.DomainIssuerRetirementEntity{}).
		Where("old_host = ?", host).
		Where("deleted_at IS NULL").
		Where("t0 <= ? AND tend > ?", now, now).
		Order("tend DESC").
		First(&entity).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &entity, nil
}

// GetByHostEverRetired 跨租户查某 host 是否存在**任何**退下记录（含已过窗口，供 410 判定）。
func (d *DomainIssuerRetirementDao) GetByHostEverRetired(ctx context.Context, host string) (*model.DomainIssuerRetirementEntity, error) {
	var entity model.DomainIssuerRetirementEntity
	err := d.DB(dbclient.CrossTenantContext(ctx)).Model(&model.DomainIssuerRetirementEntity{}).
		Where("old_host = ?", host).
		Where("deleted_at IS NULL").
		Order("tend DESC").
		First(&entity).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &entity, nil
}

// InsertWithTx 在调用方事务内写一条退下记录（该租户作用域）。
func (d *DomainIssuerRetirementDao) InsertWithTx(ctx context.Context, tx *gorm.DB, tenantID string, entity *model.DomainIssuerRetirementEntity) error {
	return d.WithTx(tx).DB(dbclient.ExplicitTenantContext(ctx, tenantID)).Create(entity).Error
}
