package model

import (
	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameAPIResourceScope = "iam_api_resource_scope"

// APIResourceScopeStatus 资源 scope 启停状态（启停语义统一使用 enable/disable）。
type APIResourceScopeStatus string

// 资源 scope 状态取值（禁止硬编码）。
const (
	APIResourceScopeStatusEnable  APIResourceScopeStatus = "enable"
	APIResourceScopeStatusDisable APIResourceScopeStatus = "disable"
)

// APIResourceScopeEntity 资源 scope 定义（同意页「权限名 / 说明」的事实源）。
//
// 唯一性：同一资源下 code 唯一（部分唯一索引 iam_uk_api_resource_scope (resource_id, code)
// WHERE deleted_at IS NULL）。tenant_id 是资源归属租户（owner tenant），由租户插件自动过滤。
// 停用一个 scope 时须同事务收缩已有 grant 的 scopes 并 version+1（见设计 §7.3）。
type APIResourceScopeEntity struct {
	gormdao.BaseEntity
	TenantID    string                 `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:资源归属租户id" json:"tenantID"`
	ResourceID  string                 `gorm:"column:resource_id;type:varchar(36);not null;comment:资源id(iam_api_resource.id)" json:"resourceID"`
	Code        string                 `gorm:"column:code;type:varchar(128);not null;comment:scope token(如 orders:read)" json:"code"`
	Name        string                 `gorm:"column:name;type:varchar(64);not null;default:'';comment:展示名(同意页权限名)" json:"name"`
	Description string                 `gorm:"column:description;type:varchar(256);not null;default:'';comment:描述(同意页说明)" json:"description"`
	Status      APIResourceScopeStatus `gorm:"column:status;type:varchar(16);not null;default:'enable';comment:状态(enable/disable)" json:"status"`
	CreatedBy   string                 `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy   string                 `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy   string                 `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
}

func (APIResourceScopeEntity) TableName() string {
	return TableNameAPIResourceScope
}

type APIResourceScopeEntityList []APIResourceScopeEntity

func (l APIResourceScopeEntityList) ToMap() map[string]APIResourceScopeEntity {
	m := make(map[string]APIResourceScopeEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
