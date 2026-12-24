package dao

import (
	"context"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OAuthGrantCond iam_oauth_grant 查询条件。
//
// 该表含 tenant_id（使用租户）→ 受租户插件约束：ctx 必须声明租户作用域。
// 撤销版本（version）语义：同意范围变更 / 撤销都同事务 version+1；条件更新请用
// UpdateFields（写 status/version/revoked_at/revoked_by/scopes 等显式列）。
type OAuthGrantCond struct {
	*gormdao.BaseCond
	Issuer         string
	ClientID       string
	ClientKind     model.OAuthClientKind
	PersonID       string
	TenantID       string
	TenantMemberID string
	ResourceID     string
	ResourceIDs    []string
	Status         model.OAuthGrantStatus
}

func (c *OAuthGrantCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.Issuer != "" {
		db.Where(clause.Eq{Column: col("issuer"), Value: c.Issuer})
	}
	if c.ClientID != "" {
		db.Where(clause.Eq{Column: col("client_id"), Value: c.ClientID})
	}
	if c.ClientKind != "" {
		db.Where(clause.Eq{Column: col("client_kind"), Value: c.ClientKind})
	}
	if c.PersonID != "" {
		db.Where(clause.Eq{Column: col("person_id"), Value: c.PersonID})
	}
	if c.TenantID != "" {
		db.Where(clause.Eq{Column: col("tenant_id"), Value: c.TenantID})
	}
	if c.TenantMemberID != "" {
		db.Where(clause.Eq{Column: col("tenant_member_id"), Value: c.TenantMemberID})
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

// OAuthGrantDao 承载 iam_oauth_grant 的读写。
type OAuthGrantDao struct {
	*gormdao.Dao[model.OAuthGrantEntity, model.OAuthGrantEntityList, string]
}

func NewOAuthGrantDao(opts ...DaoOption) *OAuthGrantDao {
	return &OAuthGrantDao{
		Dao: gormdao.NewDao[model.OAuthGrantEntity, model.OAuthGrantEntityList, string](
			model.TableNameOAuthGrant, "OAuthGrantDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *OAuthGrantDao 类型，供链式调用）。
func (d *OAuthGrantDao) WithTxDB(tx *gorm.DB) *OAuthGrantDao {
	return &OAuthGrantDao{Dao: d.WithTx(tx)}
}

// GetByUnique 按授权唯一键定位未删除的授权记录：
// (issuer, tenant_id, person_id, client_kind, client_id, resource_id)。
//
// 调用方需传入带租户作用域的 ctx（使用租户）；同 person 跨租户是两行，不会互相命中。
func (d *OAuthGrantDao) GetByUnique(ctx context.Context, issuer, tenantID, personID string,
	clientKind model.OAuthClientKind, clientID, resourceID string) (*model.OAuthGrantEntity, error) {
	return d.GetByCond(ctx, &OAuthGrantCond{
		Issuer:     issuer,
		TenantID:   tenantID,
		PersonID:   personID,
		ClientKind: clientKind,
		ClientID:   clientID,
		ResourceID: resourceID,
	})
}
