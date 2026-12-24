// Package mcp 承载 /mcp/v1 的同进程薄 MCP server 运行时（E1 tenant-directory 起）。
//
// 边界（.dsh/docs/specs/2026-12-24-platform-tenant-mcp-enablement-design.md D-10）：
//   - 独立的 /mcp/v1 路由组：不挂 /v1 业务路由组，不挂 OIDCAuth / RequireAppAccess，
//     也不进入 OIDC/OAuth discovery；
//   - 一个 MCP resource 一个端点：POST /mcp/v1/<resource 名>，JSON-RPC 2.0；
//   - 只做「验 token → Identity → Operator → 既有 service」的薄适配：不新增权限码 / 菜单，
//     不重做 application.CheckUsable 等准入（access token 在 exp 前有效，与既有 token 语义一致）；
//   - token 只经 contract.Verifier（组合根用 sdk/rp.NewResourceVerifier + WithResourceRequiredScopes
//     构造并注入）验证：缺/坏 token → 401，scope 不足 → 403 insufficient_scope。
//
// 本文件的导出类型是 lane A（运行时）与 lane B（pkg/appassembly/mcp/tenantdirectory 等
// capability 子包）之间的冻结接口：只做 additive 变更，子包按这里的签名实现 Tool。
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/morehao/ark-iam/contract"
)

// Handler 是一个 MCP 工具的实现（同进程直调既有 service）。
//
// 入参：
//   - ctx：请求的 context.Context（**未**设置租户作用域——handler 必须用
//     call.Identity.TenantID 自己调 dbclient.CurrentTenantContext(ctx, identity.TenantID)；
//     绝不可接受请求参数里的 tenantID）；
//   - call：已验签的 Identity 与 tools/call 的 arguments（JSON object，可为 nil）。
//
// 返回：
//   - (result, nil)：result 会被序列化为 MCP tools/call 的 content[0].text（string 原样作为
//     text，其它类型 json.Marshal）；isError=false；
//   - (_, err)：作为**工具执行错误**返回（isError=true，text=err.Error()），不是 JSON-RPC error。
type Handler func(ctx context.Context, call *Call) (any, error)

// Call 是一次 tools/call 交给 Handler 的输入。
type Call struct {
	// Tool 是工具名（与 Tool.Name 一致）。
	Tool string
	// Identity 是 contract.Verifier 验过的身份（TenantID/UserID/PersonID/Scopes 等）。
	// UserID 是租户成员 iam_user.id，PersonID 是自然人 id（sub=person:<id>）。
	Identity *contract.Identity
	// Arguments 是 tools/call 的 arguments 原始 JSON（object；调用方未传时为 nil）。
	Arguments json.RawMessage
}

// DecodeArguments 把 call.Arguments 解到 v（空参数等价于 {}，不报错）。
func (c *Call) DecodeArguments(v any) error {
	if c == nil || len(c.Arguments) == 0 || string(c.Arguments) == "null" {
		return nil
	}
	return json.Unmarshal(c.Arguments, v)
}

// Tool 是一个可经 MCP 对外暴露的工具的静态定义。
type Tool struct {
	// Name 是工具名（全 registry 唯一；E1 用点分命名，如 directory.members.get）。
	Name string
	// Description 是给 MCP 客户端展示的说明。
	Description string
	// InputSchema 是该工具入参的 JSON Schema（object）。nil/空时输出最小 {"type":"object"}。
	InputSchema json.RawMessage
	// Scopes 是调用本工具所需的 resource scope（全部满足才可调用；E1 每个工具恰好 1 个）。
	// 运行时经资源 verifier 的 WithResourceRequiredScopes 语义判定：缺任一 → 403 insufficient_scope。
	Scopes []string
	// Handler 是工具实现（必填）。
	Handler Handler
}

// Validate 校验工具定义的静态约束。
func (t Tool) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return errors.New("mcp: tool name is required")
	}
	if strings.TrimSpace(t.Name) != t.Name || strings.ContainsAny(t.Name, " \t\r\n") {
		return fmt.Errorf("mcp: invalid tool name %q", t.Name)
	}
	if t.Handler == nil {
		return fmt.Errorf("mcp: tool %q handler is required", t.Name)
	}
	if len(t.Scopes) == 0 {
		return fmt.Errorf("mcp: tool %q must declare at least one required scope", t.Name)
	}
	for _, s := range t.Scopes {
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("mcp: tool %q has an empty required scope", t.Name)
		}
	}
	if len(t.InputSchema) > 0 && !json.Valid(t.InputSchema) {
		return fmt.Errorf("mcp: tool %q input schema is not valid JSON", t.Name)
	}
	return nil
}

// Registry 是某个 MCP resource 的工具注册表（工具名唯一；Tools() 保持注册顺序）。
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
	order []string
}

// NewRegistry 构造空工具注册表。
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

// Register 注册一个工具；重名、缺 Name / Handler / Scopes 均返回错误（不会部分注册）。
func (r *Registry) Register(tool Tool) error {
	if r == nil {
		return errors.New("mcp: nil registry")
	}
	if err := tool.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]Tool)
	}
	if _, dup := r.tools[tool.Name]; dup {
		return fmt.Errorf("mcp: duplicate tool %q", tool.Name)
	}
	r.tools[tool.Name] = tool
	r.order = append(r.order, tool.Name)
	return nil
}

// RegisterAll 依次注册多个工具（任一失败即中止并返回）。
func (r *Registry) RegisterAll(tools ...Tool) error {
	for _, t := range tools {
		if err := r.Register(t); err != nil {
			return err
		}
	}
	return nil
}

// Tools 返回按注册顺序排列的工具快照（返回的 slice 为副本，可安全修改）。
func (r *Registry) Tools() []Tool {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name])
	}
	return out
}

// Lookup 按工具名取工具定义。
func (r *Registry) Lookup(name string) (Tool, bool) {
	if r == nil {
		return Tool{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Len 返回已注册工具数。
func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.order)
}

// Resource 是一个 MCP resource 端点定义：Name 是 /mcp/v1 下的路径段
// （如 tenant-directory → 端点 /mcp/v1/tenant-directory），Tools 是该 resource 的全部工具。
type Resource struct {
	Name  string
	Tools []Tool
	// AcceptedTokenProfiles 声明本资源显式接受哪些 token profile（逐资源 opt-in，默认空）。
	//
	// 空 ⇒ 只接受 resource_delegated（现状不变）；要接受服务账号的
	// resource_client_credentials 令牌必须显式列出（resource_delegated +
	// resource_client_credentials）。legacy / 未知 profile 永不接受。
	AcceptedTokenProfiles []contract.TokenProfile
}

// Validate 校验 resource 定义（Name 不能含路径分隔符；工具名不能重复）。
func (r Resource) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("mcp: resource name is required")
	}
	if strings.ContainsAny(r.Name, "/ \t\r\n") {
		return fmt.Errorf("mcp: invalid resource name %q", r.Name)
	}
	seen := make(map[string]struct{}, len(r.Tools))
	for _, t := range r.Tools {
		if err := t.Validate(); err != nil {
			return err
		}
		if _, dup := seen[t.Name]; dup {
			return fmt.Errorf("mcp: duplicate tool %q in resource %q", t.Name, r.Name)
		}
		seen[t.Name] = struct{}{}
	}
	return nil
}
