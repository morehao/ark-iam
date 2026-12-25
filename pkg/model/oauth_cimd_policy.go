package model

import (
	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameOAuthCIMDPolicy = "iam_oauth_cimd_policy"

// OAuthCIMDPolicyStatus CIMD 旧 OIDC 策略绑定启停状态。
type OAuthCIMDPolicyStatus string

// CIMD 策略绑定状态取值（禁止硬编码）。
const (
	OAuthCIMDPolicyStatusEnable  OAuthCIMDPolicyStatus = "enable"
	OAuthCIMDPolicyStatusDisable OAuthCIMDPolicyStatus = "disable"
)

// OAuthCIMDPolicyEntity CIMD → 既有 application_client 的旧 OIDC 显式准入映射
// （V2 §数据模型影响 / §客户端）。
//
// 全局表（按 URL 识别客户端、无 tenant_id，登记在 pkg/dbclient/gorm.go 的
// tenantScopeSkipTables）。client_id 为 CIMD URL，部分唯一索引 iam_uk_oauth_cimd_policy
// (client_id) WHERE deleted_at IS NULL；默认无行即拒绝旧 OIDC 请求。
// 绑定表**不复制**应用客户端配置：tenant/app、grant/response、scope、TTL、状态仍只在
// iam_application_client 保存；按 application_client_id 查策略时再显式带入对应租户作用域。
// 该表不适用于资源 profile（resource_delegated）的授权判断。
type OAuthCIMDPolicyEntity struct {
	gormdao.BaseEntity
	ClientID            string                `gorm:"column:client_id;type:varchar(512);not null;comment:CIMD客户端标识(HTTPS URL)" json:"clientID"`
	ApplicationClientID string                `gorm:"column:application_client_id;type:varchar(36);not null;default:'';comment:绑定的既有application_client.id" json:"applicationClientID"`
	Status              OAuthCIMDPolicyStatus `gorm:"column:status;type:varchar(16);not null;default:'enable';comment:状态(enable/disable)" json:"status"`
	CreatedBy           string                `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy           string                `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy           string                `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
}

func (OAuthCIMDPolicyEntity) TableName() string {
	return TableNameOAuthCIMDPolicy
}

type OAuthCIMDPolicyEntityList []OAuthCIMDPolicyEntity

func (l OAuthCIMDPolicyEntityList) ToMap() map[string]OAuthCIMDPolicyEntity {
	m := make(map[string]OAuthCIMDPolicyEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
