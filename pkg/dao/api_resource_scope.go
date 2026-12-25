package dao

import (
	"context"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// APIResourceScopeCond iam_api_resource_scope 查询条件。
//
// 该表含 tenant_id（资源归属租户）→ 受租户插件约束：ctx 必须声明租户作用域，
// 缺失时 fail-closed 报错（pkg/dbclient.ErrTenantScopeMissing）。
type APIResourceScopeCond struct {
	*gormdao.BaseCond
	TenantID    string
	ResourceID  string
	ResourceIDs []string
	Code        string
	Status      model.APIResourceScopeStatus
}

func (c *APIResourceScopeCond) BuildCondition(db *gorm.DB, tableName string) {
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
	if c.Code != "" {
		db.Where(clause.Eq{Column: col("code"), Value: c.Code})
	}
	if c.Status != "" {
		db.Where(clause.Eq{Column: col("status"), Value: c.Status})
	}
}

// APIResourceScopeDao 承载 iam_api_resource_scope 的读写。
type APIResourceScopeDao struct {
	*gormdao.Dao[model.APIResourceScopeEntity, model.APIResourceScopeEntityList, string]
}

func NewAPIResourceScopeDao(opts ...DaoOption) *APIResourceScopeDao {
	return &APIResourceScopeDao{
		Dao: gormdao.NewDao[model.APIResourceScopeEntity, model.APIResourceScopeEntityList, string](
			model.TableNameAPIResourceScope, "APIResourceScopeDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *APIResourceScopeDao 类型，供链式调用）。
func (d *APIResourceScopeDao) WithTxDB(tx *gorm.DB) *APIResourceScopeDao {
	return &APIResourceScopeDao{Dao: d.WithTx(tx)}
}

// GetByResourceAndCode 按 (resource_id, code) 定位未删除的 scope 定义。
// 调用方需传入带租户作用域的 ctx（资源归属租户）。
func (d *APIResourceScopeDao) GetByResourceAndCode(ctx context.Context, resourceID, code string) (*model.APIResourceScopeEntity, error) {
	return d.GetByCond(ctx, &APIResourceScopeCond{ResourceID: resourceID, Code: code})
}

// ListByResourceID 列出某资源下全部 scope 定义（含停用的；是否过滤 status 由调用方决定）。
// 调用方需传入带租户作用域的 ctx（资源归属租户）。
func (d *APIResourceScopeDao) ListByResourceID(ctx context.Context, resourceID string) (model.APIResourceScopeEntityList, error) {
	return d.GetListByCond(ctx, &APIResourceScopeCond{ResourceID: resourceID})
}
