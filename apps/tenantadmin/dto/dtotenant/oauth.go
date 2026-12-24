package dtotenant

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
)

// 租户台 MCP 用户委托授权管理面 DTO（/v1/tenant/oauth-grants、/v1/tenant/mcp-resources、
// /v1/tenant/api-resource-subscriptions）。字段名与前端 T5 草案 mcpAuth.ts 对齐。

// ==================== 授权记录 ====================

type TenantOAuthGrantListReq struct {
	Page       int                    `json:"page" form:"page"`
	PageSize   int                    `json:"pageSize" form:"pageSize"`
	ResourceID string                 `json:"resourceID" form:"resourceID"`
	Status     model.OAuthGrantStatus `json:"status" form:"status"`
	Keyword    string                 `json:"keyword" form:"keyword"`
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type TenantOAuthGrantItem struct {
	GrantID        string                    `json:"grantID"`
	Issuer         string                    `json:"issuer"`
	ClientID       string                    `json:"clientID"`
	ClientKind     model.OAuthClientKind     `json:"clientKind"`
	ClientName     string                    `json:"clientName"`
	ClientSource   string                    `json:"clientSource"`
	PersonID       string                    `json:"personID"`
	PersonName     string                    `json:"personName"`
	PersonAccount  string                    `json:"personAccount"`
	TenantID       string                    `json:"tenantID"`
	TenantName     string                    `json:"tenantName"`
	TenantMemberID string                    `json:"tenantMemberID"`
	ResourceID     string                    `json:"resourceID"`
	ResourceName   string                    `json:"resourceName"`
	ResourceURI    string                    `json:"resourceURI"`
	Scopes         []string                  `json:"scopes"`
	Status         model.OAuthGrantStatus    `json:"status"`
	Version        int                       `json:"version"`
	GrantedAt      int64                     `json:"grantedAt"`
	LastGrantedAt  int64                     `json:"lastGrantedAt"`
	RevokedAt      *int64                    `json:"revokedAt"`
	RevokedBy      model.OAuthGrantRevokedBy `json:"revokedBy"`
	LastUsedAt     *int64                    `json:"lastUsedAt"`
	CreatedAt      int64                     `json:"createdAt"`
}

type TenantOAuthGrantListResp struct {
	List  []TenantOAuthGrantItem `json:"list"`
	Total int64                  `json:"total"`
}

type TenantOAuthGrantDetailReq struct {
	GrantID  string `json:"-" uri:"grantID" binding:"required"`
	Operator objidentity.Operator
}

type TenantOAuthGrantDetailResp struct {
	TenantOAuthGrantItem
	RequestIDs []string `json:"requestIDs"`
}

type TenantOAuthGrantRevokeReq struct {
	GrantID  string `json:"-" uri:"grantID" binding:"required"`
	Operator objidentity.Operator
}

type TenantOAuthGrantRevokeResp struct {
	RevokedGrants        int64 `json:"revokedGrants"`
	RevokedRefreshTokens int64 `json:"revokedRefreshTokens"`
}

type TenantOAuthGrantRevokeByResourceReq struct {
	ResourceID string `json:"resourceID" binding:"required"`
	Operator   objidentity.Operator
}

// ==================== 租户资源订阅（可订阅目录） ====================

type TenantAPIResourceDirectoryReq struct {
	Page     int    `json:"page" form:"page"`
	PageSize int    `json:"pageSize" form:"pageSize"`
	Keyword  string `json:"keyword" form:"keyword"`
	Operator objidentity.Operator
}

type TenantAPIResourceDirectoryItem struct {
	ResourceID         string                        `json:"resourceID"`
	Name               string                        `json:"name"`
	Audience           string                        `json:"audience"`
	Description        string                        `json:"description"`
	ProviderName       string                        `json:"providerName"`
	OwnerTenantID      string                        `json:"ownerTenantID"`
	PlatformOwned      bool                          `json:"platformOwned"`
	Scopes             []McpScopeItem                `json:"scopes"`
	Subscribed         bool                          `json:"subscribed"`
	SubscriptionStatus model.TenantAPIResourceStatus `json:"subscriptionStatus"`
	SubscriberCount    int64                         `json:"subscriberCount"`
	CreatedAt          int64                         `json:"createdAt"`
	UpdatedAt          int64                         `json:"updatedAt"`
}

type TenantAPIResourceDirectoryResp struct {
	List  []TenantAPIResourceDirectoryItem `json:"list"`
	Total int64                            `json:"total"`
}

type TenantAPIResourceSubscribeReq struct {
	ResourceID string `json:"resourceID" binding:"required"`
	Operator   objidentity.Operator
}

type TenantAPIResourceUnsubscribeReq struct {
	ResourceID string `json:"-" uri:"resourceID" binding:"required"`
	Operator   objidentity.Operator
}

// ==================== 资源 scope 定义 ====================

type McpScopeItem struct {
	ScopeID     string                       `json:"scopeID"`
	ResourceID  string                       `json:"resourceID"`
	Code        string                       `json:"code"`
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Status      model.APIResourceScopeStatus `json:"status"`
	CreatedAt   int64                        `json:"createdAt"`
	UpdatedAt   int64                        `json:"updatedAt"`
}

type McpScopeListResp struct {
	List  []McpScopeItem `json:"list"`
	Total int64          `json:"total"`
}

type McpScopeCreateReq struct {
	ResourceID  string `json:"-" uri:"resourceID" binding:"required"`
	Code        string `json:"code" binding:"required"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Operator    objidentity.Operator
}

type McpScopeUpdateReq struct {
	ResourceID  string                       `json:"-" uri:"resourceID" binding:"required"`
	ScopeID     string                       `json:"-" uri:"scopeID" binding:"required"`
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Status      model.APIResourceScopeStatus `json:"status"`
	Operator    objidentity.Operator
}

type McpScopeDeleteReq struct {
	ResourceID string `json:"-" uri:"resourceID" binding:"required"`
	ScopeID    string `json:"-" uri:"scopeID" binding:"required"`
	Operator   objidentity.Operator
}

// ==================== 租户自有 MCP 资源 ====================

type McpResourceListReq struct {
	Page     int    `json:"page" form:"page"`
	PageSize int    `json:"pageSize" form:"pageSize"`
	Keyword  string `json:"keyword" form:"keyword"`
	Operator objidentity.Operator
}

type McpResourceItem struct {
	ResourceID         string                              `json:"resourceID"`
	Name               string                              `json:"name"`
	Audience           string                              `json:"audience"`
	AppID              string                              `json:"appID"`
	AppName            string                              `json:"appName"`
	OwnerTenantID      string                              `json:"ownerTenantID"`
	ResourceKind       model.APIResourceKind               `json:"resourceKind"`
	Status             model.APIResourceStatus             `json:"status"`
	VerificationStatus model.APIResourceVerificationStatus `json:"verificationStatus"`
	VerifiedAt         *int64                              `json:"verifiedAt"`
	VerifiedBy         string                              `json:"verifiedBy"`
	Description        string                              `json:"description"`
	LogoURL            string                              `json:"logoURL"`
	TermsURL           string                              `json:"termsURL"`
	PrivacyURL         string                              `json:"privacyURL"`
	Scopes             []McpScopeItem                      `json:"scopes"`
	SubscriberCount    int64                               `json:"subscriberCount"`
	CreatedAt          int64                               `json:"createdAt"`
	UpdatedAt          int64                               `json:"updatedAt"`
}

type McpResourceListResp struct {
	List  []McpResourceItem `json:"list"`
	Total int64             `json:"total"`
}

type McpResourceDetailReq struct {
	ResourceID string `json:"-" uri:"resourceID" binding:"required"`
	Operator   objidentity.Operator
}

type McpResourceCreateReq struct {
	Name        string `json:"name" binding:"required"`
	Audience    string `json:"audience" binding:"required"`
	AppID       string `json:"appID" binding:"required"`
	Description string `json:"description"`
	LogoURL     string `json:"logoURL"`
	TermsURL    string `json:"termsURL"`
	PrivacyURL  string `json:"privacyURL"`
	Operator    objidentity.Operator
}

type McpResourceUpdateReq struct {
	ResourceID  string `json:"-" uri:"resourceID" binding:"required"`
	Name        string `json:"name"`
	Description string `json:"description"`
	LogoURL     string `json:"logoURL"`
	TermsURL    string `json:"termsURL"`
	PrivacyURL  string `json:"privacyURL"`
	Operator    objidentity.Operator
}

type McpResourceStatusUpdateReq struct {
	ResourceID string                  `json:"-" uri:"resourceID" binding:"required"`
	Status     model.APIResourceStatus `json:"status" binding:"required"`
	Operator   objidentity.Operator
}

type McpResourceDeleteReq struct {
	ResourceID string `json:"-" uri:"resourceID" binding:"required"`
	Operator   objidentity.Operator
}

type McpScopeListReq struct {
	ResourceID string `json:"-" uri:"resourceID" binding:"required"`
	Operator   objidentity.Operator
}

type McpScopeCreateResp struct {
	ScopeID string `json:"scopeID"`
}

type McpScopeDeleteResp struct {
	ScopeID string `json:"scopeID"`
}

type McpResourceCreateResp struct {
	ResourceID string `json:"resourceID"`
}
