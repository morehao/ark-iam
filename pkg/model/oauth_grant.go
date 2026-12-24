package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameOAuthGrant = "iam_oauth_grant"

// OAuthClientKind 资源授权客户端的种类：注册客户端 / CIMD 客户端。
type OAuthClientKind string

// 客户端种类取值（禁止硬编码）。
const (
	OAuthClientKindRegistered OAuthClientKind = "registered"
	OAuthClientKindCIMD       OAuthClientKind = "cimd"
)

// OAuthGrantStatus 授权（同意）记录状态。
type OAuthGrantStatus string

// 授权状态取值（禁止硬编码）。
const (
	OAuthGrantStatusActive  OAuthGrantStatus = "active"
	OAuthGrantStatusRevoked OAuthGrantStatus = "revoked"
)

// OAuthGrantRevokedBy 授权撤销来源。
type OAuthGrantRevokedBy string

// 授权撤销来源取值（禁止硬编码）。
const (
	OAuthGrantRevokedByUser          OAuthGrantRevokedBy = "user"
	OAuthGrantRevokedByTenant        OAuthGrantRevokedBy = "tenant"
	OAuthGrantRevokedByPlatform      OAuthGrantRevokedBy = "platform"
	OAuthGrantRevokedByResource      OAuthGrantRevokedBy = "resource"
	OAuthGrantRevokedByMemberRemoved OAuthGrantRevokedBy = "member_removed"
)

// OAuthGrantEntity 授权（同意）记录：一条 = 「某 person 在租户 T 通过客户端 C
// 在资源 R 上同意了 scopes」。
//
// 唯一键（部分唯一索引 iam_uk_oauth_grant，deleted_at IS NULL）：
// (issuer, tenant_id, person_id, client_kind, client_id, resource_id)。
// 同一 person 跨租户天然隔离（唯一键与租户作用域列都含 tenant_id）；同一行只做 scopes 并集
// 与 version+1，不新增第二行。status=active 且 version 与签发时一致才可继续换码 / 刷新。
type OAuthGrantEntity struct {
	gormdao.BaseEntity
	Issuer         string              `gorm:"column:issuer;type:varchar(256);not null;default:'';comment:所属issuer" json:"issuer"`
	ClientID       string              `gorm:"column:client_id;type:varchar(512);not null;default:'';comment:客户端标识(预注册=application_client.code;CIMD=HTTPS URL)" json:"clientID"`
	ClientKind     OAuthClientKind     `gorm:"column:client_kind;type:varchar(16);not null;default:'';comment:客户端种类(registered/cimd)" json:"clientKind"`
	PersonID       string              `gorm:"column:person_id;type:varchar(36);not null;default:'';comment:自然人id(person:<id>的<id>)" json:"personID"`
	TenantID       string              `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:使用租户id(租户作用域列)" json:"tenantID"`
	TenantMemberID string              `gorm:"column:tenant_member_id;type:varchar(36);not null;default:'';comment:租户成员id(iam_user.id)" json:"tenantMemberID"`
	ResourceID     string              `gorm:"column:resource_id;type:varchar(36);not null;comment:资源id(iam_api_resource.id,必须为mcp)" json:"resourceID"`
	Scopes         ScopeList           `gorm:"column:scopes;type:json;serializer:json;not null;default:('[]');comment:同意范围并集(含offline_access)" json:"scopes"`
	Status         OAuthGrantStatus    `gorm:"column:status;type:varchar(16);not null;default:'active';comment:授权状态(active/revoked)" json:"status"`
	Version        int                 `gorm:"column:version;type:int;not null;default:1;comment:撤销版本(同意变更/撤销+1)" json:"version"`
	GrantedAt      time.Time           `gorm:"column:granted_at;not null;default:CURRENT_TIMESTAMP;comment:首次同意时间" json:"grantedAt"`
	LastGrantedAt  time.Time           `gorm:"column:last_granted_at;not null;default:CURRENT_TIMESTAMP;comment:最近一次同意时间" json:"lastGrantedAt"`
	RevokedAt      *time.Time          `gorm:"column:revoked_at;comment:撤销时间" json:"revokedAt"`
	RevokedBy      OAuthGrantRevokedBy `gorm:"column:revoked_by;type:varchar(16);not null;default:'';comment:撤销来源(user/tenant/platform/resource/member_removed)" json:"revokedBy"`
	LastUsedAt     *time.Time          `gorm:"column:last_used_at;comment:最近一次使用时间(换码/刷新)" json:"lastUsedAt"`
	CreatedBy      string              `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy      string              `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy      string              `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
}

func (OAuthGrantEntity) TableName() string {
	return TableNameOAuthGrant
}

// IsActive 授权是否生效中（status=active）。
func (e *OAuthGrantEntity) IsActive() bool {
	return e != nil && e.Status == OAuthGrantStatusActive
}

type OAuthGrantEntityList []OAuthGrantEntity

func (l OAuthGrantEntityList) ToMap() map[string]OAuthGrantEntity {
	m := make(map[string]OAuthGrantEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
