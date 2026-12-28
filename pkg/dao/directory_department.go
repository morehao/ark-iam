package dao

import (
	"context"

	contractdirectory "github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm/clause"
)

// ---------------------------------------------------------------------------
// 部门搜索（根：iam_department，仅启用且未删的可见部门）
// ---------------------------------------------------------------------------

// DirectoryDepartmentCond 是部门搜索已校验条件的 DAO 输入。
type DirectoryDepartmentCond struct {
	Filter   *contractdirectory.DepartmentFilter
	CursorID string
	Limit    int
}

// DirectoryDepartmentRow 是部门搜索的根行。
type DirectoryDepartmentRow struct {
	ID       string `gorm:"column:id"`
	ParentID string `gorm:"column:parent_id"`
	Name     string `gorm:"column:name"`
}

// SearchDirectoryDepartments 执行部门根搜索（只返回启用部门）。
func (d *DepartmentDao) SearchDirectoryDepartments(ctx context.Context, cond DirectoryDepartmentCond) ([]DirectoryDepartmentRow, error) {
	db := d.DB(ctx).Model(&model.DepartmentEntity{})
	c := newDirectoryFilterCompiler(ctx, db, dbclient.TenantIDFromContext(ctx), nil)

	expr, err := c.compileDepartmentFilter(cond.Filter)
	if err != nil {
		return nil, err
	}
	q := db.Select("id", "parent_id", "name").
		Where("status = ?", model.DeptNodeStatusEnable)
	if expr != nil {
		q = q.Where(expr)
	}
	if cond.CursorID != "" {
		q = q.Where(clause.Gt{Column: clause.Column{Table: model.TableNameDepartment, Name: "id"}, Value: cond.CursorID})
	}
	q = q.Order("id ASC").Limit(cond.Limit)

	var rows []DirectoryDepartmentRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	// 不可见父节点不返回其 ID：对非空 parentID 做一次可见性批量核验，不可见的抹零。
	if err := maskInvisibleParents(ctx, d, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// maskInvisibleParents 把 parentID 指向「不可见（停用/已删/不存在）父节点」的行的
// ParentID 置空（设计：不可见父节点不返回其 ID）。
func maskInvisibleParents(ctx context.Context, d *DepartmentDao, rows []DirectoryDepartmentRow) error {
	parentIDs := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for i := range rows {
		p := rows[i].ParentID
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		parentIDs = append(parentIDs, p)
	}
	if len(parentIDs) == 0 {
		return nil
	}
	var parents model.DepartmentEntityList
	if err := d.DB(ctx).Model(&model.DepartmentEntity{}).
		Select("id").Where("id IN ? AND status = ?", toAnySlice(parentIDs), model.DeptNodeStatusEnable).
		Find(&parents).Error; err != nil {
		return err
	}
	visible := make(map[string]struct{}, len(parents))
	for i := range parents {
		visible[parents[i].ID] = struct{}{}
	}
	for i := range rows {
		if rows[i].ParentID == "" {
			continue
		}
		if _, ok := visible[rows[i].ParentID]; !ok {
			rows[i].ParentID = ""
		}
	}
	return nil
}

// ListDirectoryDepartmentsByIDs 按 id 批量取启用部门摘要（expand parent / 关系展开用）。
func (d *DepartmentDao) ListDirectoryDepartmentsByIDs(ctx context.Context, ids []string, limit int) ([]DirectoryDepartmentRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []DirectoryDepartmentRow
	err := d.DB(ctx).Model(&model.DepartmentEntity{}).
		Select("id", "parent_id", "name").
		Where("id IN ? AND status = ?", toAnySlice(ids), model.DeptNodeStatusEnable).
		Limit(limit).
		Find(&rows).Error
	return rows, err
}
