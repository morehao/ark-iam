package dao

import (
	"context"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OAuthTrustDomainCond iam_oauth_trust_domain 查询条件。
//
// 全局表（无 tenant_id，登记在 pkg/dbclient/gorm.go 的 tenantScopeSkipTables），
// 不参与租户插件过滤。
type OAuthTrustDomainCond struct {
	*gormdao.BaseCond
	Domain  string
	Purpose model.OAuthTrustDomainPurpose
	Status  model.OAuthTrustDomainStatus
}

func (c *OAuthTrustDomainCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.Domain != "" {
		db.Where(clause.Eq{Column: col("domain"), Value: c.Domain})
	}
	if c.Purpose != "" {
		db.Where(clause.Eq{Column: col("purpose"), Value: c.Purpose})
	}
	if c.Status != "" {
		db.Where(clause.Eq{Column: col("status"), Value: c.Status})
	}
}

// OAuthTrustDomainDao 承载 iam_oauth_trust_domain 的读写。
type OAuthTrustDomainDao struct {
	*gormdao.Dao[model.OAuthTrustDomainEntity, model.OAuthTrustDomainEntityList, string]
}

func NewOAuthTrustDomainDao(opts ...DaoOption) *OAuthTrustDomainDao {
	return &OAuthTrustDomainDao{
		Dao: gormdao.NewDao[model.OAuthTrustDomainEntity, model.OAuthTrustDomainEntityList, string](
			model.TableNameOAuthTrustDomain, "OAuthTrustDomainDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *OAuthTrustDomainDao 类型，供链式调用）。
func (d *OAuthTrustDomainDao) WithTxDB(tx *gorm.DB) *OAuthTrustDomainDao {
	return &OAuthTrustDomainDao{Dao: d.WithTx(tx)}
}

// GetByDomainAndPurpose 按 (domain, purpose) 定位未删除的信任域行。
func (d *OAuthTrustDomainDao) GetByDomainAndPurpose(ctx context.Context, domain string, purpose model.OAuthTrustDomainPurpose) (*model.OAuthTrustDomainEntity, error) {
	return d.GetByCond(ctx, &OAuthTrustDomainCond{Domain: domain, Purpose: purpose})
}
