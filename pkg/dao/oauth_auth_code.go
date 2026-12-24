package dao

import (
	"context"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OAuthAuthCodeCond iam_oauth_auth_code 查询条件。
//
// 该表含 tenant_id（使用租户）→ 受租户插件约束。协议状态表由 oauthas 的 storage
// 适配层独占写；单条协议操作按全局唯一键（code_hash / request_id）反查时，DAO 方法
// 内部显式声明 CrossTenantContext（见方法注释），不要依赖「ctx 恰好没有作用域」。
type OAuthAuthCodeCond struct {
	*gormdao.BaseCond
	CodeHash      string
	RequestID     string
	TenantID      string
	Active        model.OAuthAuthCodeActiveFlag
	ExpiresBefore *time.Time
}

func (c *OAuthAuthCodeCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.CodeHash != "" {
		db.Where(clause.Eq{Column: col("code_hash"), Value: c.CodeHash})
	}
	if c.RequestID != "" {
		db.Where(clause.Eq{Column: col("request_id"), Value: c.RequestID})
	}
	if c.TenantID != "" {
		db.Where(clause.Eq{Column: col("tenant_id"), Value: c.TenantID})
	}
	if c.Active != "" {
		db.Where(clause.Eq{Column: col("active"), Value: c.Active})
	}
	if c.ExpiresBefore != nil {
		db.Where(clause.Lte{Column: col("expires_at"), Value: *c.ExpiresBefore})
	}
}

// OAuthAuthCodeDao 承载 iam_oauth_auth_code 的读写。
//
// 该表没有 deleted_at / updated_at 列（授权码签发 → 换码失效 → TTL 过期 GC），
// 因此 DAO 关闭软删除：Delete 为物理删除。
type OAuthAuthCodeDao struct {
	*gormdao.Dao[model.OAuthAuthCodeEntity, model.OAuthAuthCodeEntityList, string]
}

func NewOAuthAuthCodeDao(opts ...DaoOption) *OAuthAuthCodeDao {
	return &OAuthAuthCodeDao{
		Dao: gormdao.NewDao[model.OAuthAuthCodeEntity, model.OAuthAuthCodeEntityList, string](
			model.TableNameOAuthAuthCode, "OAuthAuthCodeDao",
			resolveDBGetter(opts...),
			gormdao.WithoutSoftDelete(),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *OAuthAuthCodeDao 类型，供链式调用）。
func (d *OAuthAuthCodeDao) WithTxDB(tx *gorm.DB) *OAuthAuthCodeDao {
	return &OAuthAuthCodeDao{Dao: d.WithTx(tx)}
}

// GetByCodeHash 按授权码 SHA-256 定位授权码行。
//
// code_hash 是全表唯一键（iam_uk_oauth_auth_code），协议换码入口在拿到 code 之前无法
// 知道使用租户，因此方法内显式声明 CrossTenantContext 反查唯一键；调用方拿到行后应
// 用行上的 tenant_id 为后续 grant / token 写入声明 ExplicitTenantContext。
func (d *OAuthAuthCodeDao) GetByCodeHash(ctx context.Context, codeHash string) (*model.OAuthAuthCodeEntity, error) {
	return d.GetByCond(dbclient.CrossTenantContext(ctx), &OAuthAuthCodeCond{CodeHash: codeHash})
}

// InvalidateByCodeHash 把授权码置为 active=disable（换码消费标记），返回本次是否命中
// 一条仍为 enable 的授权码。code_hash 全局唯一，方法内显式声明 CrossTenantContext。
func (d *OAuthAuthCodeDao) InvalidateByCodeHash(ctx context.Context, codeHash string) (bool, error) {
	res := d.DB(dbclient.CrossTenantContext(ctx)).Model(&model.OAuthAuthCodeEntity{}).
		Where("code_hash = ?", codeHash).
		Where("active = ?", model.OAuthAuthCodeActiveFlagEnable).
		Update("active", model.OAuthAuthCodeActiveFlagDisable)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// ListByRequestID 列出某授权事务（request_id）关联的授权码行。
// request_id 是协议全局键，方法内显式声明 CrossTenantContext。
func (d *OAuthAuthCodeDao) ListByRequestID(ctx context.Context, requestID string) (model.OAuthAuthCodeEntityList, error) {
	return d.GetListByCond(dbclient.CrossTenantContext(ctx), &OAuthAuthCodeCond{RequestID: requestID})
}
