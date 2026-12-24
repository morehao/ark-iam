package model

import (
	"time"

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

// APIResourceKind API 资源种类：只有 mcp 资源可被用户委托授权。
type APIResourceKind string

// API 资源种类取值（禁止硬编码）。
const (
	APIResourceKindAPI APIResourceKind = "api"
	APIResourceKindMCP APIResourceKind = "mcp"
)

// APIResourceVerificationStatus API 资源域名控制权验证状态。
type APIResourceVerificationStatus string

// API 资源验证状态取值（禁止硬编码）。
const (
	APIResourceVerificationStatusPending  APIResourceVerificationStatus = "pending"
	APIResourceVerificationStatusVerified APIResourceVerificationStatus = "verified"
	APIResourceVerificationStatusFailed   APIResourceVerificationStatus = "failed"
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
//
// owner_tenant_id 是「资源归属租户」语义列（= 绑定应用的 owner tenant），**不是** tenant_id：
// 本表是全局表（见 pkg/dbclient/gorm.go 的 tenantScopeSkipTables），不参与租户插件自动过滤。
// 资源 scope 目录（iam_api_resource_scope）与租户订阅（iam_tenant_api_resource）才带 tenant_id。
type APIResourceEntity struct {
	gormdao.BaseEntity
	AppID        string            `gorm:"column:app_id;type:varchar(36);not null;default:'';comment:绑定应用id(空串=不绑定应用)" json:"appID"`
	Audience     string            `gorm:"column:audience;type:varchar(255);not null;default:'';uniqueIndex:iam_uk_api_resource_audience;comment:OAuth audience/resource值(大小写敏感,全局唯一)" json:"audience"`
	Name         string            `gorm:"column:name;type:varchar(128);not null;default:'';comment:资源展示名" json:"name"`
	Status       APIResourceStatus `gorm:"column:status;type:varchar(16);not null;default:'enable';comment:状态(enable/disable)" json:"status"`
	ResourceKind APIResourceKind   `gorm:"column:resource_kind;type:varchar(16);not null;default:'api';comment:资源种类(api/mcp,仅mcp可被用户委托授权)" json:"resourceKind"`
	// OwnerTenantID 资源归属租户（语义列，非 tenant 作用域列）：写时从绑定应用的 owner_tenant_id 派生。
	OwnerTenantID      string                        `gorm:"column:owner_tenant_id;type:varchar(36);not null;default:'';comment:资源归属租户id(语义列,非租户作用域列)" json:"ownerTenantID"`
	Description        string                        `gorm:"column:description;type:varchar(512);not null;default:'';comment:资源说明(同意页展示)" json:"description"`
	LogoURL            string                        `gorm:"column:logo_url;type:varchar(1024);not null;default:'';comment:同意页Logo URL" json:"logoURL"`
	TermsURL           string                        `gorm:"column:terms_url;type:varchar(1024);not null;default:'';comment:使用条款 URL" json:"termsURL"`
	PrivacyURL         string                        `gorm:"column:privacy_url;type:varchar(1024);not null;default:'';comment:隐私政策 URL" json:"privacyURL"`
	VerificationStatus APIResourceVerificationStatus `gorm:"column:verification_status;type:varchar(16);not null;default:'pending';comment:域名控制权验证状态(pending/verified/failed)" json:"verificationStatus"`
	VerifiedAt         *time.Time                    `gorm:"column:verified_at;comment:验证通过时间" json:"verifiedAt"`
	VerifiedBy         string                        `gorm:"column:verified_by;type:varchar(256);not null;default:'';comment:验证方式/依据" json:"verifiedBy"`
	CreatedBy          string                        `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy          string                        `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy          string                        `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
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
