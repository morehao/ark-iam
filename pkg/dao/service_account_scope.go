package dao

import (
	"context"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ServiceAccountScopeCond struct {
	*gormdao.BaseCond
	TenantID         string
	ServiceAccountID string
	ResourceID       string
	Scope            string
}

func (c *ServiceAccountScopeCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.TenantID != "" {
		db.Where(clause.Eq{Column: col("tenant_id"), Value: c.TenantID})
	}
	if c.ServiceAccountID != "" {
		db.Where(clause.Eq{Column: col("service_account_id"), Value: c.ServiceAccountID})
	}
	if c.ResourceID != "" {
		db.Where(clause.Eq{Column: col("resource_id"), Value: c.ResourceID})
	}
	if c.Scope != "" {
		db.Where(clause.Eq{Column: col("scope"), Value: c.Scope})
	}
}

// ServiceAccountScopeDao 承载 iam_service_account_scope 的读写。
//
// 该表没有 deleted_at 列（scope 授权全量替换 = 事务内物理 DELETE + INSERT，无 tombstone），
// 因此 DAO 关闭软删除：Delete 走 Unscoped 物理删除，查询也不追加 deleted_at 过滤。
type ServiceAccountScopeDao struct {
	*gormdao.Dao[model.ServiceAccountScopeEntity, model.ServiceAccountScopeEntityList, string]
}

func NewServiceAccountScopeDao(opts ...DaoOption) *ServiceAccountScopeDao {
	return &ServiceAccountScopeDao{
		Dao: gormdao.NewDao[model.ServiceAccountScopeEntity, model.ServiceAccountScopeEntityList, string](
			model.TableNameServiceAccountScope, "ServiceAccountScopeDao",
			resolveDBGetter(opts...),
			gormdao.WithoutSoftDelete(),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *ServiceAccountScopeDao 类型，供链式调用）。
func (d *ServiceAccountScopeDao) WithTxDB(tx *gorm.DB) *ServiceAccountScopeDao {
	return &ServiceAccountScopeDao{Dao: d.WithTx(tx)}
}

// ListByServiceAccount 按服务账号列出全部 scope 授权（单条 SELECT；token 签发读一致性要求）。
func (d *ServiceAccountScopeDao) ListByServiceAccount(ctx context.Context, serviceAccountID string) (model.ServiceAccountScopeEntityList, error) {
	return d.GetListByCond(ctx, &ServiceAccountScopeCond{ServiceAccountID: serviceAccountID})
}
