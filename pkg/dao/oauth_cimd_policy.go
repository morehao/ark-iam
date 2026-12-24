package dao

import (
	"context"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OAuthCIMDPolicyCond iam_oauth_cimd_policy 查询条件。
//
// 全局表（无 tenant_id，登记在 pkg/dbclient/gorm.go 的 tenantScopeSkipTables），
// 按 CIMD URL 识别；按 application_client_id 查策略时调用方再显式带入对应租户作用域
// 查 iam_application_client（配置字段只在 application_client 保存）。
type OAuthCIMDPolicyCond struct {
	*gormdao.BaseCond
	ClientID            string
	ApplicationClientID string
	Status              model.OAuthCIMDPolicyStatus
}

func (c *OAuthCIMDPolicyCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.ClientID != "" {
		db.Where(clause.Eq{Column: col("client_id"), Value: c.ClientID})
	}
	if c.ApplicationClientID != "" {
		db.Where(clause.Eq{Column: col("application_client_id"), Value: c.ApplicationClientID})
	}
	if c.Status != "" {
		db.Where(clause.Eq{Column: col("status"), Value: c.Status})
	}
}

// OAuthCIMDPolicyDao 承载 iam_oauth_cimd_policy 的读写。
type OAuthCIMDPolicyDao struct {
	*gormdao.Dao[model.OAuthCIMDPolicyEntity, model.OAuthCIMDPolicyEntityList, string]
}

func NewOAuthCIMDPolicyDao(opts ...DaoOption) *OAuthCIMDPolicyDao {
	return &OAuthCIMDPolicyDao{
		Dao: gormdao.NewDao[model.OAuthCIMDPolicyEntity, model.OAuthCIMDPolicyEntityList, string](
			model.TableNameOAuthCIMDPolicy, "OAuthCIMDPolicyDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *OAuthCIMDPolicyDao 类型，供链式调用）。
func (d *OAuthCIMDPolicyDao) WithTxDB(tx *gorm.DB) *OAuthCIMDPolicyDao {
	return &OAuthCIMDPolicyDao{Dao: d.WithTx(tx)}
}

// GetByClientID 按 CIMD client_id（HTTPS URL）定位策略绑定行；无行即拒绝旧 OIDC。
func (d *OAuthCIMDPolicyDao) GetByClientID(ctx context.Context, clientID string) (*model.OAuthCIMDPolicyEntity, error) {
	return d.GetByCond(ctx, &OAuthCIMDPolicyCond{ClientID: clientID})
}
