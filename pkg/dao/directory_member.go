package dao

import (
	"context"

	contractdirectory "github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ---------------------------------------------------------------------------
// 成员搜索（根：iam_user）
// ---------------------------------------------------------------------------

// DirectoryMemberCond 是成员搜索已校验条件的 DAO 输入。
type DirectoryMemberCond struct {
	Filter        *contractdirectory.MemberFilter
	AllowedAppIDs []string
	SortField     contractdirectory.MemberSortField
	SortDesc      bool
	CursorID      string // 上一页最后一条的主键（游标边界）
	CursorName    string // name 排序时上一页最后一条的 name
	Limit         int    // page limit + 1
}

// DirectoryMemberRow 是成员搜索的根行。
type DirectoryMemberRow struct {
	ID       string           `gorm:"column:id"`
	Name     string           `gorm:"column:name"`
	Avatar   string           `gorm:"column:avatar"`
	Status   model.UserStatus `gorm:"column:status"`
	UserType model.UserType   `gorm:"column:user_type"`
}

// SearchDirectoryMembers 执行成员根搜索（强制租户/软删在根查询，调用方条件在括号内）。
func (d *UserDao) SearchDirectoryMembers(ctx context.Context, cond DirectoryMemberCond) ([]DirectoryMemberRow, error) {
	db := d.DB(ctx).Model(&model.UserEntity{})
	c := newDirectoryFilterCompiler(ctx, db, dbclient.TenantIDFromContext(ctx), cond.AllowedAppIDs)

	expr, err := c.compileMemberFilter(cond.Filter)
	if err != nil {
		return nil, err
	}

	q := db.Select("id", "name", "avatar", "status", "user_type")
	if expr != nil {
		q = q.Where(expr)
	}
	q = applyMemberCursor(q, cond)

	q = applyMemberOrder(q, cond.SortField, cond.SortDesc)
	q = q.Limit(cond.Limit)

	var rows []DirectoryMemberRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// applyMemberCursor 追加游标边界（排序键 + 唯一主键，同方向）。
func applyMemberCursor(q *gorm.DB, cond DirectoryMemberCond) *gorm.DB {
	if cond.CursorID == "" {
		return q
	}
	idCol := clause.Column{Table: model.TableNameUser, Name: "id"}
	if cond.SortField == contractdirectory.MemberSortFieldName && cond.CursorName != "" {
		nameCol := clause.Column{Table: model.TableNameUser, Name: "name"}
		if cond.SortDesc {
			return q.Where(clause.Or(
				clause.Lt{Column: nameCol, Value: cond.CursorName},
				clause.And(clause.Eq{Column: nameCol, Value: cond.CursorName}, clause.Lt{Column: idCol, Value: cond.CursorID}),
			))
		}
		return q.Where(clause.Or(
			clause.Gt{Column: nameCol, Value: cond.CursorName},
			clause.And(clause.Eq{Column: nameCol, Value: cond.CursorName}, clause.Gt{Column: idCol, Value: cond.CursorID}),
		))
	}
	if cond.SortDesc {
		return q.Where(clause.Lt{Column: idCol, Value: cond.CursorID})
	}
	return q.Where(clause.Gt{Column: idCol, Value: cond.CursorID})
}

// applyMemberOrder 按白名单应用成员排序（默认主键升序；name 排序追加同方向唯一主键）。
func applyMemberOrder(q *gorm.DB, field contractdirectory.MemberSortField, desc bool) *gorm.DB {
	dir := "ASC"
	if desc {
		dir = "DESC"
	}
	if field == contractdirectory.MemberSortFieldName {
		return q.Order("name " + dir + ", id " + dir)
	}
	return q.Order("id " + dir)
}

// ListDirectoryMembersByIDs 按 userID 批量取成员摘要（关系展开 / 成员展开用）。
func (d *UserDao) ListDirectoryMembersByIDs(ctx context.Context, ids []string, limit int) ([]DirectoryMemberRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []DirectoryMemberRow
	err := d.DB(ctx).Model(&model.UserEntity{}).
		Select("id", "name", "avatar", "status", "user_type").
		Where("id IN ?", toAnySlice(ids)).
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// ---------------------------------------------------------------------------
// 成员展开：部门关系（按本页 userIDs 批量）
// ---------------------------------------------------------------------------

// DirectoryMemberDepartmentRow 是成员展开的一条部门关系摘要（只有启用部门）。
type DirectoryMemberDepartmentRow struct {
	UserID       string                     `gorm:"column:user_id"`
	DepartmentID string                     `gorm:"column:department_id"`
	Name         string                     `gorm:"column:name"`
	RelationType model.DeptUserRelationType `gorm:"column:relation_type"`
}

// ListDirectoryMemberDepartments 批量读本页成员的可见（启用）部门关系。
func (d *DepartmentUserDao) ListDirectoryMemberDepartments(ctx context.Context, userIDs []string, limit int) ([]DirectoryMemberDepartmentRow, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	db := d.DB(ctx)
	dept := quoteIdent(db, model.TableNameDepartment)
	du := quoteIdent(db, model.TableNameDepartmentUser)
	q := db.Model(&model.DepartmentUserEntity{}).
		Select(du+".user_id AS user_id, "+du+".department_id AS department_id, d.name AS name, "+du+".relation_type AS relation_type").
		Joins("JOIN "+dept+" d ON d."+quoteIdent(db, "id")+" = "+du+"."+quoteIdent(db, "department_id")+
			" AND d."+quoteIdent(db, "tenant_id")+" = "+du+"."+quoteIdent(db, "tenant_id")+
			" AND d."+quoteIdent(db, "deleted_at")+" IS NULL").
		Where(du+".user_id IN ?", toAnySlice(userIDs)).
		Where("d."+quoteIdent(db, "status")+" = ?", model.DeptNodeStatusEnable).
		Order(du + ".user_id, " + du + ".id").
		Limit(limit)

	var rows []DirectoryMemberDepartmentRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ---------------------------------------------------------------------------
// 成员展开：角色（按本页 userIDs 批量，受授权应用集合限制）
// ---------------------------------------------------------------------------

// DirectoryMemberRoleRow 是成员展开的一条角色摘要。
type DirectoryMemberRoleRow struct {
	UserID string `gorm:"column:user_id"`
	RoleID string `gorm:"column:role_id"`
	AppID  string `gorm:"column:app_id"`
	Code   string `gorm:"column:code"`
	Name   string `gorm:"column:name"`
}

// ListDirectoryMemberRoles 批量读本页成员的可见（授权应用内）角色绑定。
//
// 授权应用集合为空时返回空（不生成无条件批量查询）。
func (d *UserRoleDao) ListDirectoryMemberRoles(ctx context.Context, userIDs, allowedAppIDs []string, limit int) ([]DirectoryMemberRoleRow, error) {
	if len(userIDs) == 0 || len(allowedAppIDs) == 0 {
		return nil, nil
	}
	db := d.DB(ctx)
	role := quoteIdent(db, model.TableNameRole)
	ur := quoteIdent(db, model.TableNameUserRole)
	q := db.Model(&model.UserRoleEntity{}).
		Select(ur+".user_id AS user_id, "+ur+".role_id AS role_id, r.app_id AS app_id, r.code AS code, r.name AS name").
		Joins("JOIN "+role+" r ON r."+quoteIdent(db, "id")+" = "+ur+"."+quoteIdent(db, "role_id")+
			" AND r."+quoteIdent(db, "tenant_id")+" = "+ur+"."+quoteIdent(db, "tenant_id")+
			" AND r."+quoteIdent(db, "deleted_at")+" IS NULL").
		Where(ur+".user_id IN ?", toAnySlice(userIDs)).
		Where("r."+quoteIdent(db, "app_id")+" IN ?", toAnySlice(allowedAppIDs)).
		Order(ur + ".user_id, " + ur + ".id").
		Limit(limit)

	var rows []DirectoryMemberRoleRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
