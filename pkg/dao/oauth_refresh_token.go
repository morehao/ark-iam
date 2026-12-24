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

// OAuthRefreshTokenCond iam_oauth_refresh_token 查询条件。
//
// **DDL 没有 tenant_id 列**：本表是全局表（已登记 pkg/dbclient/gorm.go 的
// tenantScopeSkipTables），租户归属经 grant_id → iam_oauth_grant.tenant_id 回查。
// 协议状态表由 oauthas 的 storage 适配层独占写；按全局唯一键（token_hash /
// request_id / grant_id）操作的 DAO 方法仍显式声明 CrossTenantContext（见方法注释）。
type OAuthRefreshTokenCond struct {
	*gormdao.BaseCond
	TokenHash       string
	RequestID       string
	GrantID         string
	Active          model.OAuthRefreshTokenActiveFlag
	AccessSignature string
	ExpiresBefore   *time.Time
}

func (c *OAuthRefreshTokenCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.TokenHash != "" {
		db.Where(clause.Eq{Column: col("token_hash"), Value: c.TokenHash})
	}
	if c.RequestID != "" {
		db.Where(clause.Eq{Column: col("request_id"), Value: c.RequestID})
	}
	if c.GrantID != "" {
		db.Where(clause.Eq{Column: col("grant_id"), Value: c.GrantID})
	}
	if c.Active != "" {
		db.Where(clause.Eq{Column: col("active"), Value: c.Active})
	}
	if c.AccessSignature != "" {
		db.Where(clause.Eq{Column: col("access_signature"), Value: c.AccessSignature})
	}
	if c.ExpiresBefore != nil {
		db.Where(clause.Lte{Column: col("expires_at"), Value: *c.ExpiresBefore})
	}
}

// OAuthRefreshTokenDao 承载 iam_oauth_refresh_token 的读写。
//
// 该表没有 deleted_at 列（签发 → 轮换 / 撤销置 active=disable → TTL 过期 GC），
// 因此 DAO 关闭软删除：Delete 为物理删除。
type OAuthRefreshTokenDao struct {
	*gormdao.Dao[model.OAuthRefreshTokenEntity, model.OAuthRefreshTokenEntityList, string]
}

func NewOAuthRefreshTokenDao(opts ...DaoOption) *OAuthRefreshTokenDao {
	return &OAuthRefreshTokenDao{
		Dao: gormdao.NewDao[model.OAuthRefreshTokenEntity, model.OAuthRefreshTokenEntityList, string](
			model.TableNameOAuthRefreshToken, "OAuthRefreshTokenDao",
			resolveDBGetter(opts...),
			gormdao.WithoutSoftDelete(),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *OAuthRefreshTokenDao 类型，供链式调用）。
func (d *OAuthRefreshTokenDao) WithTxDB(tx *gorm.DB) *OAuthRefreshTokenDao {
	return &OAuthRefreshTokenDao{Dao: d.WithTx(tx)}
}

// GetByTokenHash 按 refresh token SHA-256 定位刷新令牌行。
//
// token_hash 全表唯一（iam_uk_oauth_refresh_token）；刷新 / 撤销入口在拿到 token 之前
// 无法知道使用租户，方法内显式声明 CrossTenantContext 反查唯一键。
func (d *OAuthRefreshTokenDao) GetByTokenHash(ctx context.Context, tokenHash string) (*model.OAuthRefreshTokenEntity, error) {
	return d.GetByCond(dbclient.CrossTenantContext(ctx), &OAuthRefreshTokenCond{TokenHash: tokenHash})
}

// DeleteByTokenHash 按 token_hash 物理删除刷新令牌行，返回是否命中。
// token_hash 全局唯一，方法内显式声明 CrossTenantContext。
func (d *OAuthRefreshTokenDao) DeleteByTokenHash(ctx context.Context, tokenHash string) (bool, error) {
	res := d.DB(dbclient.CrossTenantContext(ctx)).
		Where("token_hash = ?", tokenHash).
		Delete(&model.OAuthRefreshTokenEntity{})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// ListByRequestID 列出某刷新族 request_id 下的全部刷新令牌行（按族撤销 / 轮换审计）。
// request_id 是协议全局键，方法内显式声明 CrossTenantContext。
func (d *OAuthRefreshTokenDao) ListByRequestID(ctx context.Context, requestID string) (model.OAuthRefreshTokenEntityList, error) {
	return d.GetListByCond(dbclient.CrossTenantContext(ctx), &OAuthRefreshTokenCond{RequestID: requestID})
}

// ListByGrantID 列出某授权 grant_id 下的全部刷新令牌行（按授权撤销）。
// grant_id 是 iam_oauth_grant 主键，方法内显式声明 CrossTenantContext 定位。
func (d *OAuthRefreshTokenDao) ListByGrantID(ctx context.Context, grantID string) (model.OAuthRefreshTokenEntityList, error) {
	return d.GetListByCond(dbclient.CrossTenantContext(ctx), &OAuthRefreshTokenCond{GrantID: grantID})
}

// DisableByTokenHash 把单条刷新令牌置为 active=disable（轮换消费），
// 返回本次是否命中一条仍为 enable 的行。token_hash 全局唯一，方法内显式声明 CrossTenantContext。
func (d *OAuthRefreshTokenDao) DisableByTokenHash(ctx context.Context, tokenHash string) (bool, error) {
	affected, err := d.disableWhere(ctx, "token_hash = ?", tokenHash)
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// DisableByRequestID 把某刷新族 request_id 下全部仍启用的刷新令牌置为 active=disable，
// 返回命中行数。request_id 是协议全局键，方法内显式声明 CrossTenantContext。
func (d *OAuthRefreshTokenDao) DisableByRequestID(ctx context.Context, requestID string) (int64, error) {
	return d.disableWhere(ctx, "request_id = ?", requestID)
}

// DisableByGrantID 把某授权 grant_id 下全部仍启用的刷新令牌置为 active=disable，
// 返回命中行数。grant_id 是 iam_oauth_grant 主键，方法内显式声明 CrossTenantContext。
func (d *OAuthRefreshTokenDao) DisableByGrantID(ctx context.Context, grantID string) (int64, error) {
	return d.disableWhere(ctx, "grant_id = ?", grantID)
}

func (d *OAuthRefreshTokenDao) disableWhere(ctx context.Context, query string, args ...any) (int64, error) {
	res := d.DB(dbclient.CrossTenantContext(ctx)).Model(&model.OAuthRefreshTokenEntity{}).
		Where(query, args...).
		Where("active = ?", model.OAuthRefreshTokenActiveFlagEnable).
		Update("active", model.OAuthRefreshTokenActiveFlagDisable)
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}
