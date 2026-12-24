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

// OAuthAccessTokenCond iam_oauth_access_token 查询条件。
//
// 该表含 tenant_id（使用租户）→ 受租户插件约束。协议状态表由 oauthas 的 storage
// 适配层独占写；按全局唯一键（signature / request_id）反查的 DAO 方法内部显式声明
// CrossTenantContext（见方法注释）。
type OAuthAccessTokenCond struct {
	*gormdao.BaseCond
	Signature     string
	RequestID     string
	GrantID       string
	TenantID      string
	ClientID      string
	ResourceID    string
	ExpiresBefore *time.Time
}

func (c *OAuthAccessTokenCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.Signature != "" {
		db.Where(clause.Eq{Column: col("signature"), Value: c.Signature})
	}
	if c.RequestID != "" {
		db.Where(clause.Eq{Column: col("request_id"), Value: c.RequestID})
	}
	if c.GrantID != "" {
		db.Where(clause.Eq{Column: col("grant_id"), Value: c.GrantID})
	}
	if c.TenantID != "" {
		db.Where(clause.Eq{Column: col("tenant_id"), Value: c.TenantID})
	}
	if c.ClientID != "" {
		db.Where(clause.Eq{Column: col("client_id"), Value: c.ClientID})
	}
	if c.ResourceID != "" {
		db.Where(clause.Eq{Column: col("resource_id"), Value: c.ResourceID})
	}
	if c.ExpiresBefore != nil {
		db.Where(clause.Lte{Column: col("expires_at"), Value: *c.ExpiresBefore})
	}
}

// OAuthAccessTokenDao 承载 iam_oauth_access_token 的读写。
//
// 该表没有 deleted_at / updated_at 列（签发 → 撤销物理删除 / TTL 过期 GC），
// 因此 DAO 关闭软删除：Delete 为物理删除。
type OAuthAccessTokenDao struct {
	*gormdao.Dao[model.OAuthAccessTokenEntity, model.OAuthAccessTokenEntityList, string]
}

func NewOAuthAccessTokenDao(opts ...DaoOption) *OAuthAccessTokenDao {
	return &OAuthAccessTokenDao{
		Dao: gormdao.NewDao[model.OAuthAccessTokenEntity, model.OAuthAccessTokenEntityList, string](
			model.TableNameOAuthAccessToken, "OAuthAccessTokenDao",
			resolveDBGetter(opts...),
			gormdao.WithoutSoftDelete(),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *OAuthAccessTokenDao 类型，供链式调用）。
func (d *OAuthAccessTokenDao) WithTxDB(tx *gorm.DB) *OAuthAccessTokenDao {
	return &OAuthAccessTokenDao{Dao: d.WithTx(tx)}
}

// GetBySignature 按 JWT 签名定位访问令牌存根。
//
// signature 全表唯一（iam_uk_oauth_access_token）；资源令牌校验入口在验签前无法知道
// 使用租户，方法内显式声明 CrossTenantContext 反查唯一键。
func (d *OAuthAccessTokenDao) GetBySignature(ctx context.Context, signature string) (*model.OAuthAccessTokenEntity, error) {
	return d.GetByCond(dbclient.CrossTenantContext(ctx), &OAuthAccessTokenCond{Signature: signature})
}

// DeleteBySignature 按 JWT 签名物理删除访问令牌存根（RFC 7009 撤销单条），
// 返回是否命中。signature 全局唯一，方法内显式声明 CrossTenantContext。
func (d *OAuthAccessTokenDao) DeleteBySignature(ctx context.Context, signature string) (bool, error) {
	res := d.DB(dbclient.CrossTenantContext(ctx)).
		Where("signature = ?", signature).
		Delete(&model.OAuthAccessTokenEntity{})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// ListByRequestID 列出某刷新族 request_id 下的全部访问令牌存根（按族撤销 / 审计）。
// request_id 是协议全局键，方法内显式声明 CrossTenantContext。
func (d *OAuthAccessTokenDao) ListByRequestID(ctx context.Context, requestID string) (model.OAuthAccessTokenEntityList, error) {
	return d.GetListByCond(dbclient.CrossTenantContext(ctx), &OAuthAccessTokenCond{RequestID: requestID})
}

// DeleteByRequestID 物理删除某刷新族 request_id 下的全部访问令牌存根
// （对应库的 RevokeAccessToken(requestID)），返回删除行数。
// request_id 是协议全局键，方法内显式声明 CrossTenantContext。
func (d *OAuthAccessTokenDao) DeleteByRequestID(ctx context.Context, requestID string) (int64, error) {
	res := d.DB(dbclient.CrossTenantContext(ctx)).
		Where("request_id = ?", requestID).
		Delete(&model.OAuthAccessTokenEntity{})
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}
