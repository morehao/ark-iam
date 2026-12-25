package dao

import (
	"context"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OAuthCIMDClientCond iam_oauth_cimd_client 查询条件。
//
// 全局表（无 tenant_id，登记在 pkg/dbclient/gorm.go 的 tenantScopeSkipTables），
// 不参与租户插件过滤，内存读取不依赖租户作用域。
type OAuthCIMDClientCond struct {
	*gormdao.BaseCond
	ClientID   string
	SourceHost string
	// ExpiresBefore 非零时筛选 expires_at <= ExpiresBefore（过期 GC）。
	ExpiresBefore *time.Time
}

func (c *OAuthCIMDClientCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.ClientID != "" {
		db.Where(clause.Eq{Column: col("client_id"), Value: c.ClientID})
	}
	if c.SourceHost != "" {
		db.Where(clause.Eq{Column: col("source_host"), Value: c.SourceHost})
	}
	if c.ExpiresBefore != nil {
		db.Where(clause.Lte{Column: col("expires_at"), Value: *c.ExpiresBefore})
	}
}

// OAuthCIMDClientDao 承载 iam_oauth_cimd_client 的读写。
//
// 该表没有 deleted_at / 操作者列（缓存行按 expires_at 过期 GC），因此 DAO 关闭软删除：
// Delete 为物理删除。
type OAuthCIMDClientDao struct {
	*gormdao.Dao[model.OAuthCIMDClientEntity, model.OAuthCIMDClientEntityList, string]
}

func NewOAuthCIMDClientDao(opts ...DaoOption) *OAuthCIMDClientDao {
	return &OAuthCIMDClientDao{
		Dao: gormdao.NewDao[model.OAuthCIMDClientEntity, model.OAuthCIMDClientEntityList, string](
			model.TableNameOAuthCIMDClient, "OAuthCIMDClientDao",
			resolveDBGetter(opts...),
			gormdao.WithoutSoftDelete(),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *OAuthCIMDClientDao 类型，供链式调用）。
func (d *OAuthCIMDClientDao) WithTxDB(tx *gorm.DB) *OAuthCIMDClientDao {
	return &OAuthCIMDClientDao{Dao: d.WithTx(tx)}
}

// GetByClientID 按 CIMD client_id（HTTPS URL，全表唯一）定位缓存行。
func (d *OAuthCIMDClientDao) GetByClientID(ctx context.Context, clientID string) (*model.OAuthCIMDClientEntity, error) {
	return d.GetByCond(ctx, &OAuthCIMDClientCond{ClientID: clientID})
}

// DeleteExpired 物理删除 expires_at <= now 的过期缓存行（TTL GC），返回删除行数。
func (d *OAuthCIMDClientDao) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	res := d.DB(ctx).Where("expires_at <= ?", now).Delete(&model.OAuthCIMDClientEntity{})
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}
