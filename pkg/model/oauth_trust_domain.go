package model

import (
	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameOAuthTrustDomain = "iam_oauth_trust_domain"

// OAuthTrustDomainPurpose 平台信任域用途。
type OAuthTrustDomainPurpose string

// 信任域用途取值（禁止硬编码）。
const (
	OAuthTrustDomainPurposeCIMD     OAuthTrustDomainPurpose = "cimd"     // CIMD 来源域
	OAuthTrustDomainPurposeResource OAuthTrustDomainPurpose = "resource" // 资源共享域
)

// OAuthTrustDomainStatus 平台信任域启停状态。
type OAuthTrustDomainStatus string

// 信任域状态取值（禁止硬编码）。
const (
	OAuthTrustDomainStatusEnable  OAuthTrustDomainStatus = "enable"
	OAuthTrustDomainStatusDisable OAuthTrustDomainStatus = "disable"
)

// OAuthTrustDomainEntity 平台信任域（全局表，无 tenant_id，登记在
// pkg/dbclient/gorm.go 的 tenantScopeSkipTables）。
//
// 唯一性：同一 (domain, purpose) 只允许一行未删除记录（部分唯一索引
// iam_uk_oauth_trust_domain WHERE deleted_at IS NULL）。domain 可为域名或通配域（*.example.com）。
type OAuthTrustDomainEntity struct {
	gormdao.BaseEntity
	Domain     string                  `gorm:"column:domain;type:varchar(256);not null;comment:域名或通配域(如*.example.com)" json:"domain"`
	Purpose    OAuthTrustDomainPurpose `gorm:"column:purpose;type:varchar(16);not null;default:'';comment:用途(cimd/resource)" json:"purpose"`
	Status     OAuthTrustDomainStatus  `gorm:"column:status;type:varchar(16);not null;default:'enable';comment:状态(enable/disable)" json:"status"`
	VerifiedBy string                  `gorm:"column:verified_by;type:varchar(128);not null;default:'';comment:验证方式/依据" json:"verifiedBy"`
	Note       string                  `gorm:"column:note;type:varchar(256);not null;default:'';comment:说明" json:"note"`
	CreatedBy  string                  `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy  string                  `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy  string                  `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
}

func (OAuthTrustDomainEntity) TableName() string {
	return TableNameOAuthTrustDomain
}

type OAuthTrustDomainEntityList []OAuthTrustDomainEntity

func (l OAuthTrustDomainEntityList) ToMap() map[string]OAuthTrustDomainEntity {
	m := make(map[string]OAuthTrustDomainEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
