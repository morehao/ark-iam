// Package tenantoauthgov 是 MCP resource「tenant-oauth-governance」（E2）的 4 个工具。
//
// 对外名字逐字对齐设计「MCP 对外清单（最终）」（设计 L301-304）：
//
//	oauth_grants.list              → oauth_grants:read   → TenantOAuthGrantSvc.PageList
//	oauth_grants.get               → oauth_grants:read   → TenantOAuthGrantSvc.Detail
//	oauth_grants.revoke            → oauth_grants:revoke → TenantOAuthGrantSvc.Revoke
//	oauth_grants.revoke_by_resource → oauth_grants:revoke → TenantOAuthGrantSvc.RevokeByResource
//
// 每次调用只做薄适配：验签后的 contract.Identity → objidentity.Operator +
// dbclient.CurrentTenantContext(ctx, Identity.TenantID) → 直调既有
// apps/tenantadmin/service/svctenant.TenantOAuthGrantSvc。requireSystemAdmin 由既有
// service 原样判（非 admin → 100838），MCP 不复制、不另造权限层；不读 arguments 的
// tenantID，不走 HTTP，也不做全租户/平台兜底批量撤销。
package tenantoauthgov

import (
	"encoding/json"

	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/golib/dbaccess/gormdao"
)

const (
	// ResourceName 是 /mcp/v1 下的 resource 路径段（端点 /mcp/v1/tenant-oauth-governance）。
	ResourceName = "tenant-oauth-governance"

	// 2 个 resource scope（逐字对齐对外清单）。
	ScopeGrantsRead   = "oauth_grants:read"
	ScopeGrantsRevoke = "oauth_grants:revoke"

	// 4 个工具名（逐字对齐对外清单）。
	ToolGrantsList             = "oauth_grants.list"
	ToolGrantsGet              = "oauth_grants.get"
	ToolGrantsRevoke           = "oauth_grants.revoke"
	ToolGrantsRevokeByResource = "oauth_grants.revoke_by_resource"
)

var (
	grantsListInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "page": {"type": "integer", "description": "页码（从 1 开始）"},
    "pageSize": {"type": "integer", "description": "每页条数"},
    "resourceID": {"type": "string", "description": "按资源 ID 过滤"},
    "status": {"type": "string", "description": "按授权状态过滤（active / revoked）"},
    "keyword": {"type": "string", "description": "关键字过滤"}
  },
  "additionalProperties": false
}`)

	grantIDInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "grantID": {"type": "string", "description": "授权记录 ID（iam_oauth_grant.id）"}
  },
  "required": ["grantID"],
  "additionalProperties": false
}`)

	revokeByResourceInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "resourceID": {"type": "string", "description": "本租户的资源 ID（iam_api_resource.id）"}
  },
  "required": ["resourceID"],
  "additionalProperties": false
}`)
)

// Tools 返回 tenant-oauth-governance resource 的 4 个 MCP 工具（注册顺序 = 对外清单顺序）。
//
// db 是应用装配的 DBGetter（gateway 传 application.DBGetter()）；nil 时 svctenant
// 构造器退回 dbclient.IamDB，与既有 service 的默认口径一致。
func Tools(db gormdao.DBGetter) []mcp.Tool {
	return ToolsWithService(svctenant.NewTenantOAuthGrantSvc(db))
}

// ToolsWithService 是 Tools 的可注入版本（单测可用给定 TenantOAuthGrantSvc 构造同一组工具）。
func ToolsWithService(svc svctenant.TenantOAuthGrantSvc) []mcp.Tool {
	return []mcp.Tool{
		{
			Name:        ToolGrantsList,
			Description: "本租户 OAuth 授权记录列表（含已撤销；按最近授权时间倒序）。可按 resourceID / status / keyword 过滤并分页。",
			InputSchema: grantsListInputSchema,
			Scopes:      []string{ScopeGrantsRead},
			Handler:     grantsListHandler(svc),
		},
		{
			Name:        ToolGrantsGet,
			Description: "本租户单条 OAuth 授权记录详情（含关联协议 requestID）。跨租户/不存在按「授权记录不存在（111003）」。",
			InputSchema: grantIDInputSchema,
			Scopes:      []string{ScopeGrantsRead},
			Handler:     grantsGetHandler(svc),
		},
		{
			Name:        ToolGrantsRevoke,
			Description: "租户管理员按单条 grantID 撤销本租户授权（refresh 族立即失效）。跨租户/不存在按「授权记录不存在（111003）」。",
			InputSchema: grantIDInputSchema,
			Scopes:      []string{ScopeGrantsRevoke},
			Handler:     grantsRevokeHandler(svc),
		},
		{
			Name:        ToolGrantsRevokeByResource,
			Description: "租户管理员按本租户资源 ID 整体撤销该资源在本租户的全部 active 授权（不影响其他租户）。",
			InputSchema: revokeByResourceInputSchema,
			Scopes:      []string{ScopeGrantsRevoke},
			Handler:     grantsRevokeByResourceHandler(svc),
		},
	}
}

// Register 把 tenant-oauth-governance 的 4 个工具注册进一个 MCP Registry（便捷入口）。
func Register(reg *mcp.Registry, db gormdao.DBGetter) error {
	return reg.RegisterAll(Tools(db)...)
}
