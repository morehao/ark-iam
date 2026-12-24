package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameOAuthCIMDClient = "iam_oauth_cimd_client"

// CIMDClientMetadata CIMD 客户端 metadata 载具（iam_oauth_cimd_client.metadata）。
//
// 对应 Client ID Metadata Document 的白名单字段（client_name / redirect_uris 等）。
// 来源是外部文档，全部字段视为**不可信文本**：展示前须转义 / 限长 / 去 bidi；
// CIMD 元数据不能自行授予资源，许可集合来自 iam_api_resource 目录。
// 不使用 map[string]any / json.RawMessage 承载，避免未知字段与类型漂移。
type CIMDClientMetadata struct {
	ClientID                string                  `json:"client_id,omitempty"`
	ClientName              string                  `json:"client_name,omitempty"`
	ClientURI               string                  `json:"client_uri,omitempty"`
	LogoURI                 string                  `json:"logo_uri,omitempty"`
	RedirectURIs            RedirectURIList         `json:"redirect_uris,omitempty"`
	GrantTypes              GrantTypeList           `json:"grant_types,omitempty"`
	ResponseTypes           ResponseTypeList        `json:"response_types,omitempty"`
	Scope                   string                  `json:"scope,omitempty"`
	TokenEndpointAuthMethod TokenEndpointAuthMethod `json:"token_endpoint_auth_method,omitempty"`
	ApplicationType         string                  `json:"application_type,omitempty"`
	Contacts                []string                `json:"contacts,omitempty"`
	TOSURI                  string                  `json:"tos_uri,omitempty"`
	PolicyURI               string                  `json:"policy_uri,omitempty"`
	SoftwareID              string                  `json:"software_id,omitempty"`
	SoftwareVersion         string                  `json:"software_version,omitempty"`
	JWKSURI                 string                  `json:"jwks_uri,omitempty"`
}

// OAuthCIMDClientEntity CIMD 客户端 metadata 缓存（全局表，无 tenant_id，登记在
// pkg/dbclient/gorm.go 的 tenantScopeSkipTables）。
//
// 无软删除 / 无操作者列：缓存行按 expires_at 过期 GC（物理删除）。
// client_id 全表唯一（iam_uk_oauth_cimd_client_client_id）；过期 GC 扫 expires_at。
type OAuthCIMDClientEntity struct {
	gormdao.StringID
	ClientID      string             `gorm:"column:client_id;type:varchar(512);not null;uniqueIndex:iam_uk_oauth_cimd_client_client_id;comment:CIMD客户端标识(HTTPS URL)" json:"clientID"`
	Metadata      CIMDClientMetadata `gorm:"column:metadata;type:json;serializer:json;not null;default:('{}');comment:CIMD客户端元数据(不可信文本)" json:"metadata"`
	SourceHost    string             `gorm:"column:source_host;type:varchar(256);not null;default:'';comment:源host(展示/白名单)" json:"sourceHost"`
	ExpiresAt     time.Time          `gorm:"column:expires_at;not null;comment:缓存过期时间" json:"expiresAt"`
	LastSuccessAt *time.Time         `gorm:"column:last_success_at;comment:最近一次成功抓取时间" json:"lastSuccessAt"`
	CreatedAt     time.Time          `gorm:"column:created_at;not null;default:CURRENT_TIMESTAMP;comment:创建时间" json:"createdAt"`
	UpdatedAt     time.Time          `gorm:"column:updated_at;not null;default:CURRENT_TIMESTAMP;comment:更新时间" json:"updatedAt"`
}

func (OAuthCIMDClientEntity) TableName() string {
	return TableNameOAuthCIMDClient
}

type OAuthCIMDClientEntityList []OAuthCIMDClientEntity

func (l OAuthCIMDClientEntityList) ToMap() map[string]OAuthCIMDClientEntity {
	m := make(map[string]OAuthCIMDClientEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
