// Package tenantdirectory 是 MCP resource「tenant-directory」（E1 只读目录）的 4 个工具。
//
// 对外名字逐字对齐设计「MCP 对外清单（最终）」
// （.dsh/docs/specs/2026-12-24-platform-tenant-mcp-enablement-design.md）：
//
//	directory.members.get      → directory.members:read      → DirectorySvc.Member
//	directory.members.batch    → directory.members:read      → DirectorySvc.Members
//	directory.departments.tree → directory.departments:read  → DirectorySvc.DepartmentTree
//	directory.roles.list       → directory.roles:read        → DirectorySvc.Roles
//
// 每次调用只做薄适配：把验签后的 contract.Identity 映射成 objidentity.Operator，
// 用 dbclient.CurrentTenantContext(ctx, Identity.TenantID) 声明租户作用域，然后直调
// pkg/appassembly/directory.DirectorySvc——不经旧 /v1/rp/directory/* 的
// RequireDirectoryRead（它要求的 directory.read 不属于本 resource），也不重做
// application.CheckUsable 等准入。
package tenantdirectory

import (
	"encoding/json"

	"github.com/morehao/ark-iam/pkg/appassembly/directory"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
)

const (
	// ResourceName 是 /mcp/v1 下的 resource 路径段（端点 /mcp/v1/tenant-directory）。
	ResourceName = "tenant-directory"

	// 3 个 resource scope（逐字对齐对外清单）。
	ScopeMembersRead     = "directory.members:read"
	ScopeDepartmentsRead = "directory.departments:read"
	ScopeRolesRead       = "directory.roles:read"

	// 4 个工具名（逐字对齐对外清单）。
	ToolMembersGet      = "directory.members.get"
	ToolMembersBatch    = "directory.members.batch"
	ToolDepartmentsTree = "directory.departments.tree"
	ToolRolesList       = "directory.roles.list"
)

var (
	membersGetInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "userID": {"type": "string", "description": "成员用户 ID（iam_user.id）"}
  },
  "required": ["userID"],
  "additionalProperties": false
}`)

	membersBatchInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "ids": {
      "type": "array",
      "items": {"type": "string"},
      "maxItems": 100,
      "description": "成员用户 ID 列表；去空白去重后最多 100 个"
    }
  },
  "required": ["ids"],
  "additionalProperties": false
}`)

	noArgumentsInputSchema = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
)

// Tools 返回 tenant-directory resource 的 4 个 MCP 工具（注册顺序 = 对外清单顺序）。
func Tools() []mcp.Tool { return ToolsWith(directory.NewDirectorySvc()) }

// ToolsWith 是 Tools 的可注入版本（单测可用给定 DirectorySvc 构造同一组工具）。
func ToolsWith(svc directory.DirectorySvc) []mcp.Tool {
	return []mcp.Tool{
		{
			Name:        ToolMembersGet,
			Description: "读取本租户单个成员摘要（姓名、头像、状态、账号类型、所属部门名）。userID 是租户成员 ID；不存在与跨租户同样返回「资源不存在」。",
			InputSchema: membersGetInputSchema,
			Scopes:      []string{ScopeMembersRead},
			Handler:     membersGetHandler(svc),
		},
		{
			Name:        ToolMembersBatch,
			Description: "批量读取本租户成员摘要。ids 去空白去重后最多 100 个（超出显式报错，不截断）；命中的进 list，未命中的进 missing（与跨租户 id 不可区分）；空 ids 返回空 list。",
			InputSchema: membersBatchInputSchema,
			Scopes:      []string{ScopeMembersRead},
			Handler:     membersBatchHandler(svc),
		},
		{
			Name:        ToolDepartmentsTree,
			Description: "读取本租户启用中的部门树（仅 enable 节点，按 parentID 组装 children）。",
			InputSchema: noArgumentsInputSchema,
			Scopes:      []string{ScopeDepartmentsRead},
			Handler:     departmentsTreeHandler(svc),
		},
		{
			Name:        ToolRolesList,
			Description: "读取本租户角色清单（code / name / appID；最多 500 条，超出 truncated=true）。",
			InputSchema: noArgumentsInputSchema,
			Scopes:      []string{ScopeRolesRead},
			Handler:     rolesListHandler(svc),
		},
	}
}

// Register 把 tenant-directory 的 4 个工具注册进一个 MCP Registry（便捷入口）。
func Register(reg *mcp.Registry) error { return reg.RegisterAll(Tools()...) }
