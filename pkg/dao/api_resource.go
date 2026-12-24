package dao

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// APIResourceCond iam_api_resource 查询条件。该表无 tenant_id 列（全局表，见
// pkg/dbclient/gorm.go 的 tenantScopeSkipTables），读写走显式作用域。
type APIResourceCond struct {
	*gormdao.BaseCond
	Audience string
	// AppID 为 nil 不过滤；指向空串表示筛选 app-less 资源（app_id=''）。
	AppID  *string
	Status model.APIResourceStatus
	Name   string // 模糊匹配
	// ===== MCP 用户委托授权新增列 =====
	ResourceKind       model.APIResourceKind
	OwnerTenantID      string
	VerificationStatus model.APIResourceVerificationStatus
	// ResourceIDs 批量点查。
	ResourceIDs []string
}

func (c *APIResourceCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.Audience != "" {
		db.Where(clause.Eq{Column: col("audience"), Value: c.Audience})
	}
	if c.AppID != nil {
		db.Where(clause.Eq{Column: col("app_id"), Value: *c.AppID})
	}
	if c.Status != "" {
		db.Where(clause.Eq{Column: col("status"), Value: c.Status})
	}
	if c.Name != "" {
		db.Where(clause.Like{Column: col("name"), Value: "%" + c.Name + "%"})
	}
	if c.ResourceKind != "" {
		db.Where(clause.Eq{Column: col("resource_kind"), Value: c.ResourceKind})
	}
	if c.OwnerTenantID != "" {
		db.Where(clause.Eq{Column: col("owner_tenant_id"), Value: c.OwnerTenantID})
	}
	if c.VerificationStatus != "" {
		db.Where(clause.Eq{Column: col("verification_status"), Value: c.VerificationStatus})
	}
	if len(c.ResourceIDs) > 0 {
		db.Where(clause.IN{Column: col("id"), Values: toAnySlice(c.ResourceIDs)})
	}
}

type APIResourceDao struct {
	*gormdao.Dao[model.APIResourceEntity, model.APIResourceEntityList, string]
}

func NewAPIResourceDao(opts ...DaoOption) *APIResourceDao {
	return &APIResourceDao{
		Dao: gormdao.NewDao[model.APIResourceEntity, model.APIResourceEntityList, string](
			model.TableNameAPIResource, "APIResourceDao",
			resolveDBGetter(opts...),
		),
	}
}

// WithTxDB 返回绑定指定事务的同类型 DAO（保留 *APIResourceDao 类型，供链式调用）。
func (d *APIResourceDao) WithTxDB(tx *gorm.DB) *APIResourceDao {
	return &APIResourceDao{Dao: d.WithTx(tx)}
}
