package model

import (
	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameAPIResource = "iam_api_resource"

// APIResourceStatus API 资源启停状态（启停语义统一使用 enable/disable）。
type APIResourceStatus string

// API 资源状态取值（禁止硬编码）。
const (
	APIResourceStatusEnable  APIResourceStatus = "enable"
	APIResourceStatusDisable APIResourceStatus = "disable"
)

// 内置 app-less API 资源的 audience 与展示名（Bootstrap 种子写入的两行）。
// 这两个 audience 是全局共享常量：签发侧与种子侧必须用同一份值。
const (
	SeedBuiltinAPIResourceAudienceRPAPI       = "rpapi"
	SeedBuiltinAPIResourceAudienceIAMExchange = "iam_exchange"
	SeedBuiltinAPIResourceNameRPAPI           = "只读目录 API"
	SeedBuiltinAPIResourceNameIAMExchange     = "外部主体换取"
)

// APIResourceEntity API 资源（OAuth resource / aud 目录）。
//
// audience 全局唯一（含软删行，软删也不释放；全表唯一索引 iam_uk_api_resource_audience）；
// audience 与 app_id 创建后不可改。app_id 为空串表示不绑定应用的 API（只做 scope 授权）。
type APIResourceEntity struct {
	gormdao.BaseEntity
	AppID     string            `gorm:"column:app_id;type:varchar(36);not null;default:'';comment:绑定应用id(空串=不绑定应用)" json:"appID"`
	Audience  string            `gorm:"column:audience;type:varchar(255);not null;default:'';uniqueIndex:iam_uk_api_resource_audience;comment:OAuth audience/resource值(大小写敏感,全局唯一)" json:"audience"`
	Name      string            `gorm:"column:name;type:varchar(128);not null;default:'';comment:资源展示名" json:"name"`
	Status    APIResourceStatus `gorm:"column:status;type:varchar(16);not null;default:'enable';comment:状态(enable/disable)" json:"status"`
	CreatedBy string            `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy string            `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy string            `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
}

func (APIResourceEntity) TableName() string {
	return TableNameAPIResource
}

type APIResourceEntityList []APIResourceEntity

func (l APIResourceEntityList) ToMap() map[string]APIResourceEntity {
	m := make(map[string]APIResourceEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
