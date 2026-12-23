package dao

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ServiceAccountCredentialCond struct {
	*gormdao.BaseCond
	TenantID         string
	ServiceAccountID string
	CredentialType   model.ServiceAccountCredentialType
	Name             string // 模糊匹配
}

func (c *ServiceAccountCredentialCond) BuildCondition(db *gorm.DB, tableName string) {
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
	if c.CredentialType != "" {
		db.Where(clause.Eq{Column: col("credential_type"), Value: c.CredentialType})
	}
	if c.Name != "" {
		db.Where(clause.Like{Column: col("name"), Value: "%" + c.Name + "%"})
	}
}

type ServiceAccountCredentialDao struct {
	*gormdao.Dao[model.ServiceAccountCredentialEntity, model.ServiceAccountCredentialEntityList, string]
}

func NewServiceAccountCredentialDao(opts ...DaoOption) *ServiceAccountCredentialDao {
	return &ServiceAccountCredentialDao{
		Dao: gormdao.NewDao[model.ServiceAccountCredentialEntity, model.ServiceAccountCredentialEntityList, string](
			model.TableNameServiceAccountCredential, "ServiceAccountCredentialDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *ServiceAccountCredentialDao 类型，供链式调用）。
func (d *ServiceAccountCredentialDao) WithTxDB(tx *gorm.DB) *ServiceAccountCredentialDao {
	return &ServiceAccountCredentialDao{Dao: d.WithTx(tx)}
}
