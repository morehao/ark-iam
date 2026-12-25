package model

import "time"

// OAuthRequesterPayload 协议引擎 requester 的持久化载具
// （iam_oauth_auth_code / iam_oauth_access_token / iam_oauth_refresh_token 的 payload 列共用）。
//
// 只声明资源委托授权（resource_delegated）流程回放所需的显式字段：请求 / 授予的 scope 与
// resource、原始表单参数（含 PKCE challenge / verifier 等）、登录会话快照。
// 不使用 map[string]any / json.RawMessage / datatypes.JSON 承载，字段白名单完全可枚举。
// 表结构 (`payload json NOT NULL DEFAULT '{}'`) 不随字段扩展变化。
type OAuthRequesterPayload struct {
	// ID 是协议 requester id（= request_id 列，冗余存一份便于回放 oauth2.Request）；
	// 回放时以行上的 request_id 列为准。
	ID string `json:"id,omitempty"`
	// GrantVersion 同意/签发时快照的 grant.version（保留 JSON 键 __ark_grant_version）：
	// T7/T12 换码、刷新时与当前 grant.version 比较；不一致（撤销/范围变更/重新同意）=> invalid_grant。
	GrantVersion      int                          `json:"__ark_grant_version,omitempty"`
	RequestedAt       *time.Time                   `json:"requestedAt,omitempty"`
	RequestedScopes   ScopeList                    `json:"requestedScopes,omitempty"`
	GrantedScopes     ScopeList                    `json:"grantedScopes,omitempty"`
	RequestedAudience ScopeList                    `json:"requestedAudience,omitempty"`
	GrantedAudience   ScopeList                    `json:"grantedAudience,omitempty"`
	RequestedResource ScopeList                    `json:"requestedResource,omitempty"`
	GrantedResource   ScopeList                    `json:"grantedResource,omitempty"`
	Form              OAuthRequesterFormParamList  `json:"form,omitempty"`
	Session           OAuthRequesterSessionPayload `json:"session,omitempty"`
}

// OAuthRequesterFormParam 单个原始表单参数（url.Values 的显式化表达，避免裸 map 载具）。
type OAuthRequesterFormParam struct {
	Name   string   `json:"name"`
	Values []string `json:"values,omitempty"`
}

// OAuthRequesterFormParamList 原始表单参数列表（保持 url.Values 的多值语义）。
type OAuthRequesterFormParamList []OAuthRequesterFormParam

// OAuthRequesterSessionPayload 授权请求绑定的登录会话快照（payload.session）。
//
// 会话以服务端已选定的租户为准；tenantID / tenantMemberID 不由客户端入参决定。
type OAuthRequesterSessionPayload struct {
	Subject        string         `json:"subject,omitempty"`
	Username       string         `json:"username,omitempty"`
	PersonID       string         `json:"personID,omitempty"`
	TenantID       string         `json:"tenantID,omitempty"`
	TenantMemberID string         `json:"tenantMemberID,omitempty"`
	AuthTime       *time.Time     `json:"authTime,omitempty"`
	AMR            AuthMethodList `json:"amr,omitempty"`
	ClientIP       string         `json:"clientIP,omitempty"`
	UserAgent      string         `json:"userAgent,omitempty"`
}
