package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameDomainOwnership = "iam_domain_ownership"

// DomainOwnershipScope 归属映射的两类维度（C3 不可变历史归属）。
type DomainOwnershipScope string

const (
	// DomainOwnershipScopeIssuer 按完整 issuer URL 归属（防止跨租户复用已发布主 issuer）。
	DomainOwnershipScopeIssuer DomainOwnershipScope = "issuer"
	// DomainOwnershipScopeHost 按归一化 Host 归属（防止跨租户复用已发布 host）。
	DomainOwnershipScopeHost DomainOwnershipScope = "host"
)

// DomainOwnershipFrozen 冻结语义（具名枚举，禁止 bool 承载）。
type DomainOwnershipFrozen string

const (
	DomainOwnershipFrozenEnable  DomainOwnershipFrozen = "enable"  // 历史缺失/冲突 → 冻结，全路径拒绝跨租户转让与发布
	DomainOwnershipFrozenDisable DomainOwnershipFrozen = "disable" // 正常归属（可证历史回填）
)

// DomainOwnershipEntity 是 C3 的不可变历史归属账本（v3 §5.5 B5）。
//
// 语义：某 scope(issuer|host) 上的某个 value 首次被某租户发布时写一行，此后**降级/停用/释放/
// 软删均不删不转**——它是「该 host/issuer 历史上归谁」的唯一事实源，与 iam_domain 当前角色
// 无关（全路径按本表历史归属判定，而非当前 iam_domain 角色）。
//
// 唯一索引 (scope, value) 跨租户全局唯一，保证「曾发布」的 host/issuer 只有原租户能再次使用；
// 「从未发布」的 host 允许任意租户首次登记。
//
// 本表无 tenant_id 列（归属租户存在 owner_tenant_id 语义列），读走 CrossTenant，
// 故登记到 pkg/dbclient tenantScopeSkipTables。
type DomainOwnershipEntity struct {
	gormdao.BaseEntity
	Scope           DomainOwnershipScope `gorm:"column:scope;type:varchar(16);not null;default:'host';comment:归属维度: issuer/host"`
	Value           string               `gorm:"column:value;type:varchar(256);not null;default:'';comment:归一化后的完整issuerURL或归一化Host"`
	OwnerTenantID   string               `gorm:"column:owner_tenant_id;type:varchar(36);not null;default:'';comment:首次发布时的原租户(不可变)"`
	FirstPublishedAt time.Time           `gorm:"column:first_published_at;not null;comment:首次发布时刻"`
	// Frozen 冻结判定（varchar + 具名枚举）：历史缺失或冲突写 enable，全路径拒绝跨租户转让与发布。
	Frozen DomainOwnershipFrozen `gorm:"column:frozen;type:varchar(16);not null;default:'disable';comment:冻结判定: enable-冻结(历史不明/冲突), disable-正常"`
}

func (DomainOwnershipEntity) TableName() string {
	return TableNameDomainOwnership
}

type DomainOwnershipEntityList []DomainOwnershipEntity

func (l DomainOwnershipEntityList) ToMap() map[string]DomainOwnershipEntity {
	m := make(map[string]DomainOwnershipEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
