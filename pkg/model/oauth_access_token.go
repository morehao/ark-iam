package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameOAuthAccessToken = "iam_oauth_access_token"

// OAuthAccessTokenEntity 协议状态：访问令牌（oauthas storage 适配层独占写）。
//
// 无软删除 / 无 updated_at 列：签发 → 撤销（物理删除）/ TTL 过期 GC。
// 存的是签名 → session 的存根（不存 JWT 原文）；signature 全表唯一
// （iam_uk_oauth_access_token）。tenant_id 是租户作用域列，由租户插件自动过滤。
type OAuthAccessTokenEntity struct {
	gormdao.StringID
	Signature  string                `gorm:"column:signature;type:varchar(256);not null;uniqueIndex:iam_uk_oauth_access_token;comment:JWT签名(不存原文)" json:"-"`
	RequestID  string                `gorm:"column:request_id;type:varchar(64);not null;comment:协议引擎requestID(刷新族id)" json:"requestID"`
	GrantID    string                `gorm:"column:grant_id;type:varchar(36);not null;default:'';comment:授权id(iam_oauth_grant.id)" json:"grantID"`
	Issuer     string                `gorm:"column:issuer;type:varchar(256);not null;default:'';comment:所属issuer" json:"issuer"`
	ClientID   string                `gorm:"column:client_id;type:varchar(512);not null;default:'';comment:客户端标识(预注册=application_client.code;CIMD=HTTPS URL)" json:"clientID"`
	ResourceID string                `gorm:"column:resource_id;type:varchar(36);not null;default:'';comment:资源id(iam_api_resource.id)" json:"resourceID"`
	TenantID   string                `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:使用租户id(租户作用域列)" json:"tenantID"`
	PersonID   string                `gorm:"column:person_id;type:varchar(36);not null;default:'';comment:自然人id(person:<id>的<id>)" json:"personID"`
	UserID     string                `gorm:"column:user_id;type:varchar(36);not null;default:'';comment:租户成员user id" json:"userID"`
	Payload    OAuthRequesterPayload `gorm:"column:payload;type:json;serializer:json;not null;default:('{}');comment:requester序列化JSON(含scope等)" json:"payload"`
	ExpiresAt  time.Time             `gorm:"column:expires_at;not null;comment:过期时间" json:"expiresAt"`
	CreatedAt  time.Time             `gorm:"column:created_at;not null;default:CURRENT_TIMESTAMP;comment:创建时间" json:"createdAt"`
}

func (OAuthAccessTokenEntity) TableName() string {
	return TableNameOAuthAccessToken
}

type OAuthAccessTokenEntityList []OAuthAccessTokenEntity

func (l OAuthAccessTokenEntityList) ToMap() map[string]OAuthAccessTokenEntity {
	m := make(map[string]OAuthAccessTokenEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
