package dtooauthgrant

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
)

// 个人中心「我的授权」DTO（/v1/auth/me/oauth-grants）。
//
// 个人中心按自然人维度跨租户查看（tenantID 可筛选）；列表/详情/撤销都只允许访问
// person_id == 当前操作人 的授权记录（对象级鉴权，跨人一律按不存在处理）。

type OAuthGrantListReq struct {
	Page       int                    `json:"page" form:"page"`
	PageSize   int                    `json:"pageSize" form:"pageSize"`
	TenantID   string                 `json:"tenantID" form:"tenantID"`
	ResourceID string                 `json:"resourceID" form:"resourceID"`
	Status     model.OAuthGrantStatus `json:"status" form:"status"`
	Keyword    string                 `json:"keyword" form:"keyword"`
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type OAuthGrantListResp struct {
	List  []OAuthGrantItem `json:"list"`
	Total int64            `json:"total"`
}

// OAuthGrantItem 一份授权（个人 / 租户列表共用字段，与前端 T5 草案 OAuthGrantItem 对齐）。
type OAuthGrantItem struct {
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

type OAuthGrantDetailReq struct {
	GrantID string `json:"-" uri:"grantID" binding:"required"`
	// Operator 由 controller 从鉴权结果填入。
	Operator objidentity.Operator
}

type OAuthGrantDetailResp struct {
	OAuthGrantItem
	RequestIDs []string `json:"requestIDs"`
}

type OAuthGrantRevokeReq struct {
	GrantID string `json:"-" uri:"grantID" binding:"required"`
	// Operator 由 controller 从鉴权结果填入。
	Operator objidentity.Operator
}

type OAuthGrantRevokeResp struct {
	RevokedGrants        int64 `json:"revokedGrants"`
	RevokedRefreshTokens int64 `json:"revokedRefreshTokens"`
}
