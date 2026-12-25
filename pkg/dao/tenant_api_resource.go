package dao

import (
	"context"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TenantAPIResourceCond iam_tenant_api_resource 查询条件。
//
// 该表含 tenant_id（订阅租户）→ 受租户插件约束：ctx 必须声明租户作用域。
type TenantAPIResourceCond struct {
	*gormdao.BaseCond
	TenantID    string
	ResourceID  string
	ResourceIDs []string
	Status      model.TenantAPIResourceStatus
}

func (c *TenantAPIResourceCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.TenantID != "" {
		db.Where(clause.Eq{Column: col("tenant_id"), Value: c.TenantID})
	}
	if c.ResourceID != "" {
		db.Where(clause.Eq{Column: col("resource_id"), Value: c.ResourceID})
	}
	if len(c.ResourceIDs) > 0 {
		db.Where(clause.IN{Column: col("resource_id"), Values: toAnySlice(c.ResourceIDs)})
	}
	if c.Status != "" {
		db.Where(clause.Eq{Column: col("status"), Value: c.Status})
	}
}

// TenantAPIResourceDao 承载 iam_tenant_api_resource 的读写。
type TenantAPIResourceDao struct {
	*gormdao.Dao[model.TenantAPIResourceEntity, model.TenantAPIResourceEntityList, string]
}

func NewTenantAPIResourceDao(opts ...DaoOption) *TenantAPIResourceDao {
	return &TenantAPIResourceDao{
		Dao: gormdao.NewDao[model.TenantAPIResourceEntity, model.TenantAPIResourceEntityList, string](
			model.TableNameTenantAPIResource, "TenantAPIResourceDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *TenantAPIResourceDao 类型，供链式调用）。
func (d *TenantAPIResourceDao) WithTxDB(tx *gorm.DB) *TenantAPIResourceDao {
	return &TenantAPIResourceDao{Dao: d.WithTx(tx)}
}

// GetByTenantAndResource 按 (tenant_id, resource_id) 定位未删除的订阅行。
// 调用方需传入带租户作用域的 ctx。
func (d *TenantAPIResourceDao) GetByTenantAndResource(ctx context.Context, tenantID, resourceID string) (*model.TenantAPIResourceEntity, error) {
	return d.GetByCond(ctx, &TenantAPIResourceCond{TenantID: tenantID, ResourceID: resourceID})
}
