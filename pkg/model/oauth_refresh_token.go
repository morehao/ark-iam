package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameOAuthRefreshToken = "iam_oauth_refresh_token"

// OAuthRefreshTokenActiveFlag 刷新令牌有效位：对应库的 ErrInactiveToken 语义。
type OAuthRefreshTokenActiveFlag string

// 刷新令牌有效位取值（禁止硬编码）。
const (
	OAuthRefreshTokenActiveFlagEnable  OAuthRefreshTokenActiveFlag = "enable"
	OAuthRefreshTokenActiveFlagDisable OAuthRefreshTokenActiveFlag = "disable"
)

// OAuthRefreshTokenEntity 协议状态：刷新令牌族（oauthas storage 适配层独占写）。
//
// 无软删除列：签发 → 轮换 / 撤销（active=disable）→ TTL 过期 GC。
// token_hash 是 refresh token 的 SHA-256（**不存原文**），全表唯一（iam_uk_oauth_refresh_token）。
// request_id 是刷新族 id（一次授权码换码一个；轮换不变）。**DDL 没有 tenant_id 列**：
// 本表是全局表（已登记 pkg/dbclient/gorm.go 的 tenantScopeSkipTables），租户归属经
// grant_id → iam_oauth_grant.tenant_id 回查。grace_deadline 仅实现
// RefreshTokenGracePeriodStorage 时使用。
type OAuthRefreshTokenEntity struct {
	gormdao.StringID
	TokenHash       string                      `gorm:"column:token_hash;type:varchar(64);not null;uniqueIndex:iam_uk_oauth_refresh_token;comment:refresh token SHA-256(不存原文)" json:"-"`
	RequestID       string                      `gorm:"column:request_id;type:varchar(64);not null;comment:协议引擎requestID(刷新族id,轮换不变)" json:"requestID"`
	GrantID         string                      `gorm:"column:grant_id;type:varchar(36);not null;default:'';comment:授权id(iam_oauth_grant.id)" json:"grantID"`
	AccessSignature string                      `gorm:"column:access_signature;type:varchar(256);not null;default:'';comment:同批签发的access token签名" json:"-"`
	Active          OAuthRefreshTokenActiveFlag `gorm:"column:active;type:varchar(16);not null;default:'enable';comment:有效位(enable/disable)" json:"active"`
	GraceDeadline   *time.Time                  `gorm:"column:grace_deadline;comment:刷新宽限期(可选)" json:"graceDeadline"`
	Payload         OAuthRequesterPayload       `gorm:"column:payload;type:json;serializer:json;not null;default:('{}');comment:requester序列化JSON(含scopes/auth_time/amr等)" json:"payload"`
	ExpiresAt       time.Time                   `gorm:"column:expires_at;not null;comment:过期时间" json:"expiresAt"`
	CreatedAt       time.Time                   `gorm:"column:created_at;not null;default:CURRENT_TIMESTAMP;comment:创建时间" json:"createdAt"`
	UpdatedAt       time.Time                   `gorm:"column:updated_at;not null;default:CURRENT_TIMESTAMP;comment:更新时间" json:"updatedAt"`
}

func (OAuthRefreshTokenEntity) TableName() string {
	return TableNameOAuthRefreshToken
}

type OAuthRefreshTokenEntityList []OAuthRefreshTokenEntity

func (l OAuthRefreshTokenEntityList) ToMap() map[string]OAuthRefreshTokenEntity {
	m := make(map[string]OAuthRefreshTokenEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
