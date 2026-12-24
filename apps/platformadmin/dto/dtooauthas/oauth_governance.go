package dtooauthas

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
)

// 平台台 MCP 授权治理 DTO（/v1/platform/oauth-trust-domains、oauth-quota、oauth-audit-logs、
// oauth-grants/revoke、oauth-cimd-policies）。字段名与前端 T5 草案 mcpAuth.ts 对齐。

// ==================== 平台信任域 ====================

type TrustDomainListReq struct {
	Page     int    `json:"page" form:"page"`
	PageSize int    `json:"pageSize" form:"pageSize"`
	Keyword  string `json:"keyword" form:"keyword"`
	Operator objidentity.Operator
}

type TrustDomainItem struct {
	TrustDomainID string                        `json:"trustDomainID"`
	Domain        string                        `json:"domain"`
	Purpose       model.OAuthTrustDomainPurpose `json:"purpose"`
	Status        model.OAuthTrustDomainStatus  `json:"status"`
	VerifiedBy    string                        `json:"verifiedBy"`
	Note          string                        `json:"note"`
	CreatedAt     int64                         `json:"createdAt"`
	UpdatedAt     int64                         `json:"updatedAt"`
}

type TrustDomainListResp struct {
	List  []TrustDomainItem `json:"list"`
	Total int64             `json:"total"`
}

type TrustDomainCreateReq struct {
	Domain     string                        `json:"domain" binding:"required"`
	Purpose    model.OAuthTrustDomainPurpose `json:"purpose" binding:"required"`
	VerifiedBy string                        `json:"verifiedBy"`
	Note       string                        `json:"note"`
	Operator   objidentity.Operator
}

type TrustDomainCreateResp struct {
	TrustDomainID string `json:"trustDomainID"`
}

type TrustDomainUpdateReq struct {
	TrustDomainID string                        `json:"-" uri:"trustDomainID" binding:"required"`
	Domain        string                        `json:"domain" binding:"required"`
	Purpose       model.OAuthTrustDomainPurpose `json:"purpose" binding:"required"`
	VerifiedBy    string                        `json:"verifiedBy"`
	Note          string                        `json:"note"`
	Operator      objidentity.Operator
}

type TrustDomainStatusUpdateReq struct {
	TrustDomainID string                       `json:"-" uri:"trustDomainID" binding:"required"`
	Status        model.OAuthTrustDomainStatus `json:"status" binding:"required"`
	Operator      objidentity.Operator
}

type TrustDomainDeleteReq struct {
	TrustDomainID string `json:"-" uri:"trustDomainID" binding:"required"`
	Operator      objidentity.Operator
}

type TrustDomainDetailReq struct {
	TrustDomainID string `json:"-" uri:"trustDomainID" binding:"required"`
	Operator      objidentity.Operator
}

// ==================== 平台配额 ====================

type OAuthQuotaResp struct {
	CIMDFetchRatePerMinute  int `json:"cimdFetchRatePerMinute"`
	CIMDMaxDocumentBytes    int `json:"cimdMaxDocumentBytes"`
	CIMDFetchTimeoutSeconds int `json:"cimdFetchTimeoutSeconds"`
	MaxResourcesPerTenant   int `json:"maxResourcesPerTenant"`
	MaxScopesPerResource    int `json:"maxScopesPerResource"`
}

// ==================== 授权审计 ====================

type OAuthAuditActionType string

const (
	OAuthAuditActionTypeConsent OAuthAuditActionType = "consent"
	OAuthAuditActionTypeDeny    OAuthAuditActionType = "deny"
	OAuthAuditActionTypeRevoke  OAuthAuditActionType = "revoke"
	OAuthAuditActionTypeAdmin   OAuthAuditActionType = "admin"
)

type OAuthAuditActorRole string

const (
	OAuthAuditActorRoleUser          OAuthAuditActorRole = "user"
	OAuthAuditActorRoleTenantAdmin   OAuthAuditActorRole = "tenant_admin"
	OAuthAuditActorRolePlatformAdmin OAuthAuditActorRole = "platform_admin"
	OAuthAuditActorRoleSystem        OAuthAuditActorRole = "system"
)

type OAuthAuditLogListReq struct {
	Page       int                  `json:"page" form:"page"`
	PageSize   int                  `json:"pageSize" form:"pageSize"`
	Keyword    string               `json:"keyword" form:"keyword"`
	ActionType OAuthAuditActionType `json:"actionType" form:"actionType"`
	StartTime  int64                `json:"startTime" form:"startTime"`
	EndTime    int64                `json:"endTime" form:"endTime"`
	Operator   objidentity.Operator
}

type OAuthAuditLogItem struct {
	AuditLogID string               `json:"auditLogID"`
	CreatedAt  int64                `json:"createdAt"`
	ActorName  string               `json:"actorName"`
	ActorRole  OAuthAuditActorRole  `json:"actorRole"`
	ActionType OAuthAuditActionType `json:"actionType"`
	Target     string               `json:"target"`
	TenantName string               `json:"tenantName"`
	Detail     string               `json:"detail"`
}

type OAuthAuditLogListResp struct {
	List  []OAuthAuditLogItem `json:"list"`
	Total int64               `json:"total"`
}

// ==================== 平台兜底撤销 ====================

type OAuthGrantRevokeReq struct {
	TenantID   string `json:"tenantID"`
	PersonID   string `json:"personID"`
	ClientID   string `json:"clientID"`
	ResourceID string `json:"resourceID"`
	Operator   objidentity.Operator
}

type OAuthGrantRevokeResp struct {
	RevokedGrants        int64 `json:"revokedGrants"`
	RevokedRefreshTokens int64 `json:"revokedRefreshTokens"`
}

// ==================== CIMD → 旧 OIDC 策略绑定 ====================

type CIMDPolicyListReq struct {
	Page     int    `json:"page" form:"page"`
	PageSize int    `json:"pageSize" form:"pageSize"`
	Keyword  string `json:"keyword" form:"keyword"`
	Operator objidentity.Operator
}

type CIMDPolicyItem struct {
	PolicyID              string                      `json:"policyID"`
	ClientID              string                      `json:"clientID"`
	ApplicationClientID   string                      `json:"applicationClientID"`
	ApplicationClientName string                      `json:"applicationClientName"`
	Status                model.OAuthCIMDPolicyStatus `json:"status"`
	CreatedBy             string                      `json:"createdBy"`
	CreatedAt             int64                       `json:"createdAt"`
	UpdatedAt             int64                       `json:"updatedAt"`
}

type CIMDPolicyListResp struct {
	List  []CIMDPolicyItem `json:"list"`
	Total int64            `json:"total"`
}

type CIMDPolicyCreateReq struct {
	ClientID            string `json:"clientID" binding:"required"`
	ApplicationClientID string `json:"applicationClientID" binding:"required"`
	Operator            objidentity.Operator
}

type CIMDPolicyCreateResp struct {
	PolicyID string `json:"policyID"`
}

type CIMDPolicyUpdateReq struct {
	PolicyID            string `json:"-" uri:"policyID" binding:"required"`
	ClientID            string `json:"clientID"`
	ApplicationClientID string `json:"applicationClientID"`
	Operator            objidentity.Operator
}

type CIMDPolicyDetailReq struct {
	PolicyID string `json:"-" uri:"policyID" binding:"required"`
	Operator objidentity.Operator
}

type CIMDPolicyStatusUpdateReq struct {
	PolicyID string                      `json:"-" uri:"policyID" binding:"required"`
	Status   model.OAuthCIMDPolicyStatus `json:"status" binding:"required"`
	Operator objidentity.Operator
}

type CIMDPolicyDeleteReq struct {
	PolicyID string `json:"-" uri:"policyID" binding:"required"`
	Operator objidentity.Operator
}
