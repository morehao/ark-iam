package dao

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type DomainCond struct {
	*gormdao.BaseCond
	TenantID       string
	Domain         string
	DomainRole     model.DomainRole
	DomainUsage    model.DomainUsage
	Status         model.DomainStatus
	TargetDomainID string
}

func (c *DomainCond) BuildCondition(db *gorm.DB, tableName string) {
	if c.BaseCond != nil {
		c.BaseCond.BuildCondition(db, tableName)
	}
	col := condCols(tableName)
	if c.TenantID != "" {
		db.Where(clause.Eq{Column: col("tenant_id"), Value: c.TenantID})
	}
	if c.Domain != "" {
		db.Where(clause.Like{Column: col("domain"), Value: "%" + c.Domain + "%"})
	}
	if c.DomainRole != "" {
		db.Where(clause.Eq{Column: col("domain_role"), Value: c.DomainRole})
	}
	if c.DomainUsage != "" {
		db.Where(clause.Eq{Column: col("domain_usage"), Value: c.DomainUsage})
	}
	if c.Status != "" {
		db.Where(clause.Eq{Column: col("status"), Value: c.Status})
	}
	if c.TargetDomainID != "" {
		db.Where(clause.Eq{Column: col("target_domain_id"), Value: c.TargetDomainID})
	}
}

type DomainDao struct {
	*gormdao.Dao[model.DomainEntity, model.DomainEntityList, string]
}

func NewDomainDao(opts ...DaoOption) *DomainDao {
	return &DomainDao{
		Dao: gormdao.NewDao[model.DomainEntity, model.DomainEntityList, string](
			model.TableNameDomain, "DomainDao",
			resolveDBGetter(opts...),
		),
	}
}

func (dao *DomainDao) GetByTenantAndDomain(ctx context.Context, tenantID string, domain string) (*model.DomainEntity, error) {
	db := dao.DB(ctx).Table(model.TableNameDomain)
	var entity model.DomainEntity
	err := db.
		Where("tenant_id = ? AND domain = ?", tenantID, domain).
		Where("deleted_at IS NULL").
		First(&entity).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &entity, nil
}

func (dao *DomainDao) Delete(ctx context.Context, id string, deletedBy string) error {
	db := dao.DB(ctx).Table(model.TableNameDomain)
	now := time.Now()
	if err := db.Where("id = ?", id).Updates(map[string]any{
		"deleted_at": now,
		"deleted_by": deletedBy,
	}).Error; err != nil {
		return err
	}
	return nil
}

// UpdateFieldsWithTx 在调用方事务内按 id 局部更新指定列，返回命中的行数。
//
// 供域名状态机（pkg/core/tenantdomain）在 SELECT ... FOR UPDATE 后做「带 RowsAffected 的
// 条件更新」：0 行视为并发冲突/前置状态不满足（DG-CORE-4 / redesign §4.5）。
// 只允许更新给定 columns（列名白名单由调用方保证），不写 JSON 列以外语义。
func (dao *DomainDao) UpdateFieldsWithTx(ctx context.Context, tx *gorm.DB, id string, columns map[string]any) (int64, error) {
	res := dao.WithTx(tx).DB(ctx).Model(&model.DomainEntity{}).
		Where("id = ? AND deleted_at IS NULL", id).
		Updates(columns)
	return res.RowsAffected, res.Error
}

// CompareAndSetStatusWithTx 条件状态迁移：仅当当前 status==from 时改为 to，返回是否命中。
// 与部分唯一索引配合：索引兜底、此处做前置状态校验（0 行=并发已被他人迁移）。
func (dao *DomainDao) CompareAndSetStatusWithTx(ctx context.Context, tx *gorm.DB, id string, from, to model.DomainStatus, extra map[string]any) (bool, error) {
	columns := map[string]any{"status": to}
	for k, v := range extra {
		columns[k] = v
	}
	res := dao.WithTx(tx).DB(ctx).Model(&model.DomainEntity{}).
		Where("id = ? AND status = ? AND deleted_at IS NULL", id, from).
		Updates(columns)
	return res.RowsAffected == 1, res.Error
}

// CASWriteEntityWithTx 是「带前置状态条件的实体结构化更新」：仅当当前 status==from 时，
// 用 Select(fields).Updates(entity) 写指定列，返回是否命中（0 行=并发冲突/前置态不满足）。
//
// 与 CompareAndSetStatusWithTx 的区别：本方法走**结构化 Updates(entity)** 路径，
// 使 gorm:"serializer:json" 生效——写 JSON 列（如 ready_receipt）必须用本方法，
// 否则 map 更新会绕过 serializer 把 struct 的 Go 格式（{a b}）静默写入（AGENTS.md JSON 列写路径）。
func (dao *DomainDao) CASWriteEntityWithTx(ctx context.Context, tx *gorm.DB, id string, from model.DomainStatus, entity *model.DomainEntity, fields []string) (bool, error) {
	if len(fields) == 0 {
		return false, ErrUpdateFieldsEmpty
	}
	res := dao.WithTx(tx).DB(ctx).Model(&model.DomainEntity{}).
		Where("id = ? AND status = ? AND deleted_at IS NULL", id, from).
		Select(fields).
		Updates(entity)
	return res.RowsAffected == 1, res.Error
}

// LockByIDWithTx 在调用方事务内 SELECT ... FOR UPDATE 锁单行（PG 生效；SQLite 单测不模拟锁语义）。
// 锁 iam_tenant 行的主入口在 tenantdomain 用 raw SQL 实现；此处提供 domain 行级锁辅助。
func (dao *DomainDao) LockByIDWithTx(ctx context.Context, tx *gorm.DB, id string) (*model.DomainEntity, error) {
	var entity model.DomainEntity
	err := dao.WithTx(tx).DB(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND deleted_at IS NULL", id).
		First(&entity).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &entity, nil
}

// ErrDomainHostAmbiguous 表示按 host 反查 iam_domain 命中多行（数据不一致/索引缺失）。
// Host 解析入口必须 fail-closed：多行时拒绝解析（返回 5xx），绝不 First 随便挑一行，
// 否则可能把请求导向错误租户（越权）。
var ErrDomainHostAmbiguous = errors.New("dao: 同一 host 命中多行 iam_domain（应被唯一索引排除）")

// GetByDomainCrossTenant 按归一化 host 跨全部租户查未释放的域名行（Host 解析入口用，G1）。
//
// 查询口径与部分唯一索引 iam_idx_domain_host_unique 逐字对齐：
// `deleted_at IS NULL AND status <> 'released'`（released 释放 host、可被新租户重新登记）。
// 确定性排序：active 优先、primary 优先、新登记优先；多行 → 返回 ErrDomainHostAmbiguous
// 由调用方 fail-closed，绝不 First 随便取一行。
func (dao *DomainDao) GetByDomainCrossTenant(ctx context.Context, domain string) (*model.DomainEntity, error) {
	var list []model.DomainEntity
	err := dao.DB(dbclient.CrossTenantContext(ctx)).Model(&model.DomainEntity{}).
		Where("domain = ?", domain).
		Where("deleted_at IS NULL").
		Where("status <> ?", model.DomainStatusReleased).
		Order("CASE WHEN status = 'active' THEN 0 ELSE 1 END").
		Order("CASE WHEN domain_role = 'primary' THEN 0 ELSE 1 END").
		Order("created_at DESC").
		Find(&list).Error
	if err != nil {
		return nil, err
	}
	switch len(list) {
	case 0:
		return nil, nil
	case 1:
		return &list[0], nil
	default:
		return nil, ErrDomainHostAmbiguous
	}
}
