package model

import (
	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameTenantAPIResource = "iam_tenant_api_resource"

// TenantAPIResourceStatus 租户订阅状态（启停语义统一使用 enable/disable）。
type TenantAPIResourceStatus string

// 租户订阅状态取值（禁止硬编码）。
const (
	TenantAPIResourceStatusEnable  TenantAPIResourceStatus = "enable"
	TenantAPIResourceStatusDisable TenantAPIResourceStatus = "disable"
)

// TenantAPIResourceEntity 租户对 API 资源的订阅（可订阅目录 / 使用权）。
//
// 唯一性：同一租户同一资源只允许一行未删除记录（部分唯一索引
// iam_uk_tenant_api_resource (tenant_id, resource_id) WHERE deleted_at IS NULL）。
// 本租户自有资源（iam_api_resource.owner_tenant_id = 本租户）不走订阅表，由 owner 判定。
type TenantAPIResourceEntity struct {
	gormdao.BaseEntity
	TenantID     string                  `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:订阅租户id" json:"tenantID"`
	ResourceID   string                  `gorm:"column:resource_id;type:varchar(36);not null;comment:资源id(iam_api_resource.id)" json:"resourceID"`
	Status       TenantAPIResourceStatus `gorm:"column:status;type:varchar(16);not null;default:'enable';comment:订阅状态(enable/disable)" json:"status"`
	SubscribedBy string                  `gorm:"column:subscribed_by;type:varchar(36);not null;default:'';comment:订阅操作人id" json:"subscribedBy"`
	CreatedBy    string                  `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy    string                  `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy    string                  `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
}

func (TenantAPIResourceEntity) TableName() string {
	return TableNameTenantAPIResource
}

type TenantAPIResourceEntityList []TenantAPIResourceEntity

func (l TenantAPIResourceEntityList) ToMap() map[string]TenantAPIResourceEntity {
	m := make(map[string]TenantAPIResourceEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
