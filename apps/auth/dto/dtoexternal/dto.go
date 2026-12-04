// SPDX-License-Identifier: AGPL-3.0-only

package dtoexternal

import "github.com/morehao/ark-iam/pkg/object/objidentity"

// ExternalProfile 是可选的外部身份建档资料（透传给统一账号建档）。
type ExternalProfile struct {
	UnionID     string `json:"unionid"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	AvatarURL   string `json:"avatarUrl"`
	Email       string `json:"email"`
}

// ExternalExchangeReq 是外部主体换取入口请求体。
//
// 该入口仅允许**服务端机器**（m2m / API Key 通道）调用，绝不暴露给小程序直连：
// 否则任意人可伪造 openid 换取到他人 token（越权登录）。
type ExternalExchangeReq struct {
	// Issuer 外部身份源标识，落 user_identity.issuer；用于定位 connector（protocol=external 且 provider==issuer）。
	Issuer string `json:"issuer" binding:"required"`
	// ExternalSubject 外部主体（微信 openid），落 user_identity.external_subject。
	ExternalSubject string `json:"externalSubject" binding:"required"`
	// TenantID 目标租户（可选，仅作**显式确认**）：缺省取 connector.default_tenant_id；
	// 显式传入时必须与该 connector 的默认租户**完全相等**，否则拒绝（首版单租户，不支持跨租户兑换）。
	TenantID string `json:"tenantId"`
	// Profile 可选建档资料。
	Profile *ExternalProfile `json:"profile"`

	// Operator 由 controller 从鉴权结果填入（json:"-"），服务层只读它判断调用方机器主体。
	Operator objidentity.Operator `json:"-"`
}

// ExternalExchangeResp 是外部主体换取入口响应体。
type ExternalExchangeResp struct {
	// AccessToken ark-iam 签发的 RS256 access JWT（含 person_id/user_id/tenant_id 私有 claim）。
	AccessToken string `json:"accessToken"`
	// ExpiresIn access token 有效期（秒）。
	ExpiresIn int64 `json:"expiresIn"`
	// TokenType 固定 "Bearer"。
	TokenType string `json:"tokenType"`
	// PersonID ark-iam 统一自然人 ID（om 用它写 om_user.person_ref）。
	PersonID string `json:"personId"`
}
