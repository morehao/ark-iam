// Package tenantmcpadmin 是 MCP resource「tenant-mcp-resource-admin」（E2）的 7 个工具。
//
// 对外名字逐字对齐设计「MCP 对外清单（最终）」（设计 L305-311）：
//
//	mcp_resources.list          → mcp_resources:read   → McpResourceSvc.PageList
//	mcp_resources.get           → mcp_resources:read   → McpResourceSvc.Detail
//	mcp_resources.list_scopes   → mcp_resources:read   → McpScopeSvc.List
//	mcp_resources.set_status    → mcp_resources:manage → McpResourceSvc.UpdateStatus
//	mcp_resources.create_scope  → mcp_resources:manage → McpScopeSvc.Create
//	mcp_resources.update_scope  → mcp_resources:manage → McpScopeSvc.Update
//	mcp_resources.delete_scope  → mcp_resources:manage → McpScopeSvc.Delete
//
// 每次调用只做薄适配：验签后的 contract.Identity → objidentity.Operator +
// dbclient.CurrentTenantContext(ctx, Identity.TenantID) → 直调既有
// apps/tenantadmin/service/svctenant 的 McpResourceSvc / McpScopeSvc。requireSystemAdmin
// 由既有 service 原样判（非 admin → 100838），对象级归属（owner_tenant_id == 当前租户）
// 也归 service（跨租户/不存在 → 111076）；MCP 不复制、不另造权限层，不读 arguments 的
// tenantID，不走 HTTP，只按单条 grantID / 本租户 own resource 做受控写。
package tenantmcpadmin

import (
	"encoding/json"

	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/golib/dbaccess/gormdao"
)

const (
	// ResourceName 是 /mcp/v1 下的 resource 路径段（端点 /mcp/v1/tenant-mcp-resource-admin）。
	ResourceName = "tenant-mcp-resource-admin"

	// 2 个 resource scope（逐字对齐对外清单）。
	ScopeResourcesRead   = "mcp_resources:read"
	ScopeResourcesManage = "mcp_resources:manage"

	// 7 个工具名（逐字对齐对外清单）。
	ToolResourcesList        = "mcp_resources.list"
	ToolResourcesGet         = "mcp_resources.get"
	ToolResourcesListScopes  = "mcp_resources.list_scopes"
	ToolResourcesSetStatus   = "mcp_resources.set_status"
	ToolResourcesCreateScope = "mcp_resources.create_scope"
	ToolResourcesUpdateScope = "mcp_resources.update_scope"
	ToolResourcesDeleteScope = "mcp_resources.delete_scope"
)

var (
	resourcesListInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "page": {"type": "integer", "description": "页码（从 1 开始）"},
    "pageSize": {"type": "integer", "description": "每页条数"},
    "keyword": {"type": "string", "description": "关键字过滤（name / audience）"}
  },
  "additionalProperties": false
}`)

	resourceIDInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "resourceID": {"type": "string", "description": "本租户自有 MCP 资源 ID（iam_api_resource.id）"}
  },
  "required": ["resourceID"],
  "additionalProperties": false
}`)

	resourceStatusInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "resourceID": {"type": "string", "description": "本租户自有 MCP 资源 ID（iam_api_resource.id）"},
    "status": {"type": "string", "enum": ["enable", "disable"], "description": "目标状态：enable 启用 / disable 停用（停用撤销该资源全部 active 授权）"}
  },
  "required": ["resourceID", "status"],
  "additionalProperties": false
}`)

	scopeCreateInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "resourceID": {"type": "string", "description": "本租户自有 MCP 资源 ID（iam_api_resource.id）"},
    "code": {"type": "string", "description": "scope token（1–64 字节、无空白；资源内唯一；创建后不可改）"},
    "name": {"type": "string", "description": "展示名"},
    "description": {"type": "string", "description": "说明"}
  },
  "required": ["resourceID", "code"],
  "additionalProperties": false
}`)

	scopeUpdateInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "resourceID": {"type": "string", "description": "本租户自有 MCP 资源 ID（iam_api_resource.id）"},
    "scopeID": {"type": "string", "description": "scope 定义 ID（iam_api_resource_scope.id）"},
    "name": {"type": "string", "description": "展示名"},
    "description": {"type": "string", "description": "说明"},
    "status": {"type": "string", "enum": ["enable", "disable"], "description": "目标状态（省略时保持原状态；停用会收缩已有授权并 version+1）"}
  },
  "required": ["resourceID", "scopeID"],
  "additionalProperties": false
}`)

	scopeDeleteInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "resourceID": {"type": "string", "description": "本租户自有 MCP 资源 ID（iam_api_resource.id）"},
    "scopeID": {"type": "string", "description": "scope 定义 ID（iam_api_resource_scope.id）"}
  },
  "required": ["resourceID", "scopeID"],
  "additionalProperties": false
}`)
)

// Tools 返回 tenant-mcp-resource-admin resource 的 7 个 MCP 工具（注册顺序 = 对外清单顺序）。
//
// db 是应用装配的 DBGetter（gateway 传 application.DBGetter()）；nil 时 svctenant
// 构造器退回 dbclient.IamDB。
func Tools(db gormdao.DBGetter) []mcp.Tool {
	return ToolsWithServices(svctenant.NewMcpResourceSvc(db), svctenant.NewMcpScopeSvc(db))
}

// ToolsWithServices 是 Tools 的可注入版本（单测可用给定 McpResourceSvc / McpScopeSvc 构造同一组工具）。
func ToolsWithServices(resSvc svctenant.McpResourceSvc, scopeSvc svctenant.McpScopeSvc) []mcp.Tool {
	return []mcp.Tool{
		{
			Name:        ToolResourcesList,
			Description: "本租户自有 MCP 资源列表（含 scope / 验证状态 / 订阅数）。可按 keyword 过滤并分页。",
			InputSchema: resourcesListInputSchema,
			Scopes:      []string{ScopeResourcesRead},
			Handler:     resourcesListHandler(resSvc),
		},
		{
			Name:        ToolResourcesGet,
			Description: "本租户自有 MCP 资源详情。跨租户/不存在按「MCP 资源不存在（111076）」。",
			InputSchema: resourceIDInputSchema,
			Scopes:      []string{ScopeResourcesRead},
			Handler:     resourcesGetHandler(resSvc),
		},
		{
			Name:        ToolResourcesListScopes,
			Description: "某本租户自有 MCP 资源的 scope 定义列表（含停用；按 code 排序）。",
			InputSchema: resourceIDInputSchema,
			Scopes:      []string{ScopeResourcesRead},
			Handler:     resourcesListScopesHandler(scopeSvc),
		},
		{
			Name:        ToolResourcesSetStatus,
			Description: "启停本租户自有 MCP 资源。停用：同事务撤销该资源全部 active 授权并失效 refresh 族；重新启用不复活旧授权。",
			InputSchema: resourceStatusInputSchema,
			Scopes:      []string{ScopeResourcesManage},
			Handler:     resourcesSetStatusHandler(resSvc),
		},
		{
			Name:        ToolResourcesCreateScope,
			Description: "为自有 MCP 资源新增 scope 定义（code 资源内唯一；创建后不可改；受每资源 scope 配额限制）。",
			InputSchema: scopeCreateInputSchema,
			Scopes:      []string{ScopeResourcesManage},
			Handler:     resourcesCreateScopeHandler(scopeSvc),
		},
		{
			Name:        ToolResourcesUpdateScope,
			Description: "编辑 / 启停自有 MCP 资源的 scope（code 不可改；停用会收缩已有同意并 version+1）。",
			InputSchema: scopeUpdateInputSchema,
			Scopes:      []string{ScopeResourcesManage},
			Handler:     resourcesUpdateScopeHandler(scopeSvc),
		},
		{
			Name:        ToolResourcesDeleteScope,
			Description: "删除自有 MCP 资源的 scope 定义（同事务从 active grant 移除该 scope 并 version+1）。",
			InputSchema: scopeDeleteInputSchema,
			Scopes:      []string{ScopeResourcesManage},
			Handler:     resourcesDeleteScopeHandler(scopeSvc),
		},
	}
}

// Register 把 tenant-mcp-resource-admin 的 7 个工具注册进一个 MCP Registry（便捷入口）。
func Register(reg *mcp.Registry, db gormdao.DBGetter) error {
	return reg.RegisterAll(Tools(db)...)
}
