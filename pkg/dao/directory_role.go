package dao

import (
	"context"

	contractdirectory "github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm/clause"
)

// ---------------------------------------------------------------------------
// 角色搜索（根：iam_role，受服务端授权应用集合约束）
// ---------------------------------------------------------------------------

// DirectoryRoleCond 是角色搜索已校验条件的 DAO 输入。
type DirectoryRoleCond struct {
	Filter        *contractdirectory.RoleFilter
	AllowedAppIDs []string
	CursorID      string
	Limit         int
}

// DirectoryRoleRow 是角色搜索的根行（同时用于 RoleSummary）。
type DirectoryRoleRow struct {
	ID    string `gorm:"column:id"`
	AppID string `gorm:"column:app_id"`
	Code  string `gorm:"column:code"`
	Name  string `gorm:"column:name"`
}

// SearchDirectoryRoles 执行角色根搜索。
//
// 授权应用集合为空 → 匹配零行（不生成无条件查询）。
func (d *RoleDao) SearchDirectoryRoles(ctx context.Context, cond DirectoryRoleCond) ([]DirectoryRoleRow, error) {
	if len(cond.AllowedAppIDs) == 0 {
		return nil, nil
	}
	db := d.DB(ctx).Model(&model.RoleEntity{})
	c := newDirectoryFilterCompiler(ctx, db, dbclient.TenantIDFromContext(ctx), cond.AllowedAppIDs)

	expr, err := c.compileRoleFilter(cond.Filter)
	if err != nil {
		return nil, err
	}
	q := db.Select("id", "app_id", "code", "name").
		Where("app_id IN ?", toAnySlice(cond.AllowedAppIDs))
	if expr != nil {
		q = q.Where(expr)
	}
	if cond.CursorID != "" {
		q = q.Where(clause.Gt{Column: clause.Column{Table: model.TableNameRole, Name: "id"}, Value: cond.CursorID})
	}
	q = q.Order("id ASC").Limit(cond.Limit)

	var rows []DirectoryRoleRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListDirectoryRolesByIDs 按 id 批量取角色摘要（受允许应用集合约束；空集不返回任何行）。
func (d *RoleDao) ListDirectoryRolesByIDs(ctx context.Context, ids, allowedAppIDs []string, limit int) ([]DirectoryRoleRow, error) {
	if len(ids) == 0 || len(allowedAppIDs) == 0 {
		return nil, nil
	}
	var rows []DirectoryRoleRow
	err := d.DB(ctx).Model(&model.RoleEntity{}).
		Select("id", "app_id", "code", "name").
		Where("id IN ? AND app_id IN ?", toAnySlice(ids), toAnySlice(allowedAppIDs)).
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// ---------------------------------------------------------------------------
// 角色绑定搜索（根：iam_user_role；关联双方均须可见）
// ---------------------------------------------------------------------------

// DirectoryRoleAssignmentCond 是角色绑定搜索已校验条件的 DAO 输入。
type DirectoryRoleAssignmentCond struct {
	Filter        *contractdirectory.RoleAssignmentFilterNode
	AllowedAppIDs []string
	CursorID      string
	Limit         int
}

// DirectoryRoleAssignmentRow 是角色绑定搜索的根行（BindingID 是绑定记录主键，用于游标）。
type DirectoryRoleAssignmentRow struct {
	BindingID string `gorm:"column:binding_id"`
	UserID    string `gorm:"column:user_id"`
	RoleID    string `gorm:"column:role_id"`
}

// SearchDirectoryRoleAssignments 执行角色绑定根搜索。
//
// 根为一条 iam_user_role 绑定：成员（iam_user）与角色（iam_role）都必须可见
// （角色还须落在授权应用集合内）。授权应用集合为空 → 匹配零行。
func (d *UserRoleDao) SearchDirectoryRoleAssignments(ctx context.Context, cond DirectoryRoleAssignmentCond) ([]DirectoryRoleAssignmentRow, error) {
	if len(cond.AllowedAppIDs) == 0 {
		return nil, nil
	}
	db := d.DB(ctx)
	c := newDirectoryFilterCompiler(ctx, db, dbclient.TenantIDFromContext(ctx), cond.AllowedAppIDs)

	expr, err := c.compileRoleAssignmentFilter(cond.Filter)
	if err != nil {
		return nil, err
	}

	ur := quoteIdent(db, model.TableNameUserRole)
	role := quoteIdent(db, model.TableNameRole)
	user := quoteIdent(db, model.TableNameUser)

	q := db.Model(&model.UserRoleEntity{}).
		Select(ur+".id AS binding_id, "+ur+".user_id AS user_id, "+ur+".role_id AS role_id").
		Joins("JOIN "+role+" ON "+role+"."+quoteIdent(db, "id")+" = "+ur+"."+quoteIdent(db, "role_id")+
			" AND "+role+"."+quoteIdent(db, "tenant_id")+" = "+ur+"."+quoteIdent(db, "tenant_id")+
			" AND "+role+"."+quoteIdent(db, "deleted_at")+" IS NULL").
		Joins("JOIN "+user+" ON "+user+"."+quoteIdent(db, "id")+" = "+ur+"."+quoteIdent(db, "user_id")+
			" AND "+user+"."+quoteIdent(db, "tenant_id")+" = "+ur+"."+quoteIdent(db, "tenant_id")+
			" AND "+user+"."+quoteIdent(db, "deleted_at")+" IS NULL").
		Where(role+"."+quoteIdent(db, "app_id")+" IN ?", toAnySlice(cond.AllowedAppIDs))
	if expr != nil {
		q = q.Where(expr)
	}
	if cond.CursorID != "" {
		q = q.Where(clause.Gt{Column: clause.Column{Table: model.TableNameUserRole, Name: "id"}, Value: cond.CursorID})
	}
	q = q.Order(ur + ".id ASC").Limit(cond.Limit)

	var rows []DirectoryRoleAssignmentRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
