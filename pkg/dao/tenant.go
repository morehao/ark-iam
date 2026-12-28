package dao

import (
	"context"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TenantCond struct {
	*gormdao.BaseCond
	IDs           []string // 批量按主键取（名称回填等场景）
	CreatedBy     string
	DbUser        string
	DeletedBy     string
	Issuer        string // 按派生缓存 issuer 精确匹配（D 租户登录方式策略解析等）
	Keyword       string // 模糊搜索：租户名 LIKE
	Name          string
	IsolationMode model.TenantIsolationMode // 空值表示不过滤
	Status        model.TenantStatus        // 空值表示不过滤
	Tag           string
	UpdatedBy     string
}

func (c *TenantCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if len(c.IDs) > 0 {
		db.Where(clause.IN{Column: col("id"), Values: toAnySlice(c.IDs)})
	}
	if c.CreatedBy != "" {
		db.Where(clause.Eq{Column: col("created_by"), Value: c.CreatedBy})
	}
	if c.DbUser != "" {
		db.Where(clause.Eq{Column: col("db_user"), Value: c.DbUser})
	}
	if c.DeletedBy != "" {
		db.Where(clause.Eq{Column: col("deleted_by"), Value: c.DeletedBy})
	}
	if c.Issuer != "" {
		db.Where(clause.Eq{Column: col("issuer"), Value: c.Issuer})
	}
	if c.IsolationMode != "" {
		db.Where(clause.Eq{Column: col("isolation_mode"), Value: c.IsolationMode})
	}
	if c.Status != "" {
		db.Where(clause.Eq{Column: col("status"), Value: c.Status})
	}
	if c.Keyword != "" {
		db.Where(clause.Like{Column: col("name"), Value: "%" + c.Keyword + "%"})
	}
	if c.Name != "" {
		db.Where(clause.Eq{Column: col("name"), Value: c.Name})
	}
	if c.Tag != "" {
		db.Where(clause.Eq{Column: col("tag"), Value: c.Tag})
	}
	if c.UpdatedBy != "" {
		db.Where(clause.Eq{Column: col("updated_by"), Value: c.UpdatedBy})
	}
}

type TenantDao struct {
	*gormdao.Dao[model.TenantEntity, model.TenantEntityList, string]
}

func NewTenantDao(opts ...DaoOption) *TenantDao {
	return &TenantDao{
		Dao: gormdao.NewDao[model.TenantEntity, model.TenantEntityList, string](
			model.TableNameTenant, "TenantDao",
			resolveDBGetter(opts...),
		),
	}
}

// BumpDomainEpochWithTx 在调用方事务内把指定租户的 domain_epoch +1（跨租户作用域）。
// 供「影响 Host/binding/alias/pin/旧验签态/域角色」的写动作在**与写同一事务**推进共同路由代次
// （v3 §5.2 失效契约）。iam_tenant 是 skip 表，走 CrossTenantContext。
func (dao *TenantDao) BumpDomainEpochWithTx(ctx context.Context, tx *gorm.DB, tenantID string) error {
	return dao.WithTx(tx).DB(dbclient.CrossTenantContext(ctx)).Model(&model.TenantEntity{}).
		Where("id = ? AND deleted_at IS NULL", tenantID).
		Update("domain_epoch", gorm.Expr("domain_epoch + 1")).Error
}
