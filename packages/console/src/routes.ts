/**
 * 控制台前端路由 path 的唯一真相源。
 *
 * App.tsx 的路由注册、列表页跳转、详情页返回都引用这里，避免"注册 `/oauth-client/:id`
 * 却跳到 `/oauthClient/:id`"这类字面量漂移——那会让点击名称进入空白页（无匹配路由）。
 *
 * 约定：path 与后端动态菜单的 path 一致（绝对路径 + kebab-case，见 seed 的菜单定义）。
 */

/** OAuth 客户端列表 */
export const OAUTH_CLIENT_LIST_PATH = '/oauth-client'

/** OAuth 客户端详情路由（静态注册，不进侧边栏菜单；`:id` 为控制台内部主键 applicationClientID） */
export const OAUTH_CLIENT_DETAIL_ROUTE = '/oauth-client/:id'

/** 拼接某个客户端的详情地址（`:id` 用内部主键 applicationClientID，非客户端编码） */
export function oauthClientDetailPath(applicationClientID: string): string {
  return `${OAUTH_CLIENT_LIST_PATH}/${applicationClientID}`
}

/** 租户控制台一级菜单「服务账号」列表（与后端菜单 path=/service-account 一致） */
export const SERVICE_ACCOUNT_LIST_PATH = '/service-account'

/** 服务账号页内二级入口「凭据总览」（不占一级菜单，静态路由注册） */
export const SERVICE_ACCOUNT_CREDENTIALS_PATH = '/service-account/credentials'

// ============================================================================
// 授权管理（租户台）/ 授权治理（平台台）—— MCP 用户委托授权页面路由
// ----------------------------------------------------------------------------
// 与后端 T8 seed 菜单 path 冻结一致（lead 2026-12-24 裁决）：
//   租户台：/mcp/catalog、/mcp/resources、/mcp/grants
//   平台台：/mcp/trust、/mcp/quota、/mcp/audit、/mcp/revoke
// 后端菜单未下发前，T5 骨架期先在 console.tsx 静态注册以便直达演示；菜单下发后由
// componentMap 走动态路由渲染同一组件。
// ============================================================================

/** 租户台 · 资源目录（可订阅的 MCP 资源目录） */
export const TENANT_MCP_CATALOG_PATH = '/mcp/catalog'
/** 租户台 · 自有资源（本租户 MCP 资源 + scope 管理） */
export const TENANT_MCP_RESOURCES_PATH = '/mcp/resources'
/** 租户台 · 授权记录（按条 / 按资源撤销） */
export const TENANT_MCP_GRANTS_PATH = '/mcp/grants'

/** 平台台 · 信任域（CIMD 来源 + 资源共享域） */
export const PLATFORM_OAUTH_TRUST_PATH = '/mcp/trust'
/** 平台台 · 配额（CIMD 抓取约束 + 每租户资源/scope 上限） */
export const PLATFORM_OAUTH_QUOTA_PATH = '/mcp/quota'
/** 平台台 · 授权审计 */
export const PLATFORM_OAUTH_AUDIT_PATH = '/mcp/audit'
/** 平台台 · 兜底撤销（跨租户按条件批量撤销） */
export const PLATFORM_OAUTH_REVOKE_PATH = '/mcp/revoke'
