package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameOAuthAuthCode = "iam_oauth_auth_code"

// OAuthAuthCodeActiveFlag 授权码有效位：对应库的 ErrInvalidatedAuthorizeCode 语义。
type OAuthAuthCodeActiveFlag string

// 授权码有效位取值（禁止硬编码）。
const (
	OAuthAuthCodeActiveFlagEnable  OAuthAuthCodeActiveFlag = "enable"
	OAuthAuthCodeActiveFlagDisable OAuthAuthCodeActiveFlag = "disable"
)

// OAuthAuthCodeEntity 协议状态：授权码（oauthas storage 适配层独占写）。
//
// 无软删除 / 无 updated_at 列：签发 → 换码（active=disable）→ TTL 过期 GC。
// code_hash 是授权码的 SHA-256（**不存原文**），全表唯一（iam_uk_oauth_auth_code）。
// tenant_id 是租户作用域列，由租户插件自动过滤。
type OAuthAuthCodeEntity struct {
	gormdao.StringID
	CodeHash   string                  `gorm:"column:code_hash;type:varchar(64);not null;uniqueIndex:iam_uk_oauth_auth_code;comment:授权码SHA-256(不存原文)" json:"-"`
	RequestID  string                  `gorm:"column:request_id;type:varchar(64);not null;comment:协议引擎requestID(授权事务/刷新族id)" json:"requestID"`
	Issuer     string                  `gorm:"column:issuer;type:varchar(256);not null;default:'';comment:所属issuer" json:"issuer"`
	ClientID   string                  `gorm:"column:client_id;type:varchar(512);not null;default:'';comment:客户端标识(预注册=application_client.code;CIMD=HTTPS URL)" json:"clientID"`
	ResourceID string                  `gorm:"column:resource_id;type:varchar(36);not null;default:'';comment:资源id(iam_api_resource.id)" json:"resourceID"`
	PersonID   string                  `gorm:"column:person_id;type:varchar(36);not null;default:'';comment:自然人id(person:<id>的<id>)" json:"personID"`
	TenantID   string                  `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:使用租户id(租户作用域列)" json:"tenantID"`
	Payload    OAuthRequesterPayload   `gorm:"column:payload;type:json;serializer:json;not null;default:('{}');comment:requester序列化JSON(含PKCE等)" json:"payload"`
	Active     OAuthAuthCodeActiveFlag `gorm:"column:active;type:varchar(16);not null;default:'enable';comment:有效位(enable/disable)" json:"active"`
	ExpiresAt  time.Time               `gorm:"column:expires_at;not null;comment:过期时间" json:"expiresAt"`
	CreatedAt  time.Time               `gorm:"column:created_at;not null;default:CURRENT_TIMESTAMP;comment:创建时间" json:"createdAt"`
}

func (OAuthAuthCodeEntity) TableName() string {
	return TableNameOAuthAuthCode
}

type OAuthAuthCodeEntityList []OAuthAuthCodeEntity

func (l OAuthAuthCodeEntityList) ToMap() map[string]OAuthAuthCodeEntity {
	m := make(map[string]OAuthAuthCodeEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
