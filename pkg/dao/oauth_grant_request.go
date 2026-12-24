package dao

import (
	"context"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OAuthGrantRequestCond iam_oauth_grant_request 查询条件。
//
// 该表含 tenant_id（使用租户）→ 受租户插件约束：ctx 必须声明租户作用域。
// 按 requestID 撤销的调用方从服务端授权事务 / 租户上下文取得作用域。
type OAuthGrantRequestCond struct {
	*gormdao.BaseCond
	GrantID   string
	RequestID string
	TenantID  string
}

func (c *OAuthGrantRequestCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.GrantID != "" {
		db.Where(clause.Eq{Column: col("grant_id"), Value: c.GrantID})
	}
	if c.RequestID != "" {
		db.Where(clause.Eq{Column: col("request_id"), Value: c.RequestID})
	}
	if c.TenantID != "" {
		db.Where(clause.Eq{Column: col("tenant_id"), Value: c.TenantID})
	}
}

// OAuthGrantRequestDao 承载 iam_oauth_grant_request 的读写。
//
// 该表没有 deleted_at / updated_at 列（追加型，一行只插一次），因此 DAO 关闭软删除：
// 不存在 deleted_at 过滤，Delete 为物理删除。
type OAuthGrantRequestDao struct {
	*gormdao.Dao[model.OAuthGrantRequestEntity, model.OAuthGrantRequestEntityList, string]
}

func NewOAuthGrantRequestDao(opts ...DaoOption) *OAuthGrantRequestDao {
	return &OAuthGrantRequestDao{
		Dao: gormdao.NewDao[model.OAuthGrantRequestEntity, model.OAuthGrantRequestEntityList, string](
			model.TableNameOAuthGrantRequest, "OAuthGrantRequestDao",
			resolveDBGetter(opts...),
			gormdao.WithoutSoftDelete(),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *OAuthGrantRequestDao 类型，供链式调用）。
func (d *OAuthGrantRequestDao) WithTxDB(tx *gorm.DB) *OAuthGrantRequestDao {
	return &OAuthGrantRequestDao{Dao: d.WithTx(tx)}
}

// GetByRequestID 按协议 requestID 定位关联行（request_id 全表唯一）。
// 调用方需传入带租户作用域的 ctx（使用租户）。
func (d *OAuthGrantRequestDao) GetByRequestID(ctx context.Context, requestID string) (*model.OAuthGrantRequestEntity, error) {
	return d.GetByCond(ctx, &OAuthGrantRequestCond{RequestID: requestID})
}

// ListByGrantID 列出某授权关联的全部 requestID。
// 调用方需传入带租户作用域的 ctx（使用租户）。
func (d *OAuthGrantRequestDao) ListByGrantID(ctx context.Context, grantID string) (model.OAuthGrantRequestEntityList, error) {
	return d.GetListByCond(ctx, &OAuthGrantRequestCond{GrantID: grantID})
}
