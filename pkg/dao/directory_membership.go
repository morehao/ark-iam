package dao

import (
	"context"

	contractdirectory "github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm/clause"
)

// ---------------------------------------------------------------------------
// 部门关系搜索（根：iam_department_user；关联的成员与部门都须可见）
// ---------------------------------------------------------------------------

// DirectoryMembershipCond 是部门关系搜索已校验条件的 DAO 输入。
type DirectoryMembershipCond struct {
	Filter   *contractdirectory.DepartmentMembershipFilterNode
	CursorID string
	Limit    int
}

// DirectoryMembershipRow 是部门关系搜索的根行（BindingID 是绑定记录主键，用于游标）。
type DirectoryMembershipRow struct {
	BindingID    string                     `gorm:"column:binding_id"`
	UserID       string                     `gorm:"column:user_id"`
	DepartmentID string                     `gorm:"column:department_id"`
	RelationType model.DeptUserRelationType `gorm:"column:relation_type"`
}

// SearchDirectoryDepartmentMemberships 执行部门关系根搜索。
//
// 根为一条 iam_department_user 绑定；部门须启用且未删，成员须未删（同租户）。
func (d *DepartmentUserDao) SearchDirectoryDepartmentMemberships(ctx context.Context, cond DirectoryMembershipCond) ([]DirectoryMembershipRow, error) {
	db := d.DB(ctx)
	c := newDirectoryFilterCompiler(ctx, db, dbclient.TenantIDFromContext(ctx), nil)

	expr, err := c.compileDepartmentMembershipFilter(cond.Filter)
	if err != nil {
		return nil, err
	}

	du := quoteIdent(db, model.TableNameDepartmentUser)
	dept := quoteIdent(db, model.TableNameDepartment)
	user := quoteIdent(db, model.TableNameUser)

	q := db.Model(&model.DepartmentUserEntity{}).
		Select(du+".id AS binding_id, "+du+".user_id AS user_id, "+du+".department_id AS department_id, "+du+".relation_type AS relation_type").
		Joins("JOIN "+dept+" ON "+dept+"."+quoteIdent(db, "id")+" = "+du+"."+quoteIdent(db, "department_id")+
			" AND "+dept+"."+quoteIdent(db, "tenant_id")+" = "+du+"."+quoteIdent(db, "tenant_id")+
			" AND "+dept+"."+quoteIdent(db, "deleted_at")+" IS NULL").
		Joins("JOIN "+user+" ON "+user+"."+quoteIdent(db, "id")+" = "+du+"."+quoteIdent(db, "user_id")+
			" AND "+user+"."+quoteIdent(db, "tenant_id")+" = "+du+"."+quoteIdent(db, "tenant_id")+
			" AND "+user+"."+quoteIdent(db, "deleted_at")+" IS NULL").
		Where(dept+"."+quoteIdent(db, "status")+" = ?", model.DeptNodeStatusEnable)
	if expr != nil {
		q = q.Where(expr)
	}
	if cond.CursorID != "" {
		q = q.Where(clause.Gt{Column: clause.Column{Table: model.TableNameDepartmentUser, Name: "id"}, Value: cond.CursorID})
	}
	q = q.Order(du + ".id ASC").Limit(cond.Limit)

	var rows []DirectoryMembershipRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
