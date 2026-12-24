/**
 * MCP 用户委托授权（单 issuer）管理面 API 客户端 —— **T5 草案（mock 实现，未接真实 HTTP）**。
 *
 * 页面只从本模块调用，不自行拼接路径 / 权限码；端点集中在 `MCP_AUTH_API_ENDPOINTS`。
 * 当前每个函数体走 `mcpAuth.mock.ts` 的内存 mock（可演示交互）；T15 接线时按每个函数上方
 * 注释的「T15 →」替换为 `request.get/post/...` 即可，页面与类型不变。
 *
 * 端点仍属草案：T8（dataadmin 管理 API）落定后以 C lane 的 router 为准冻结。
 */
import type {
  ApiResourceScopeCreateReq,
  ApiResourceScopeItem,
  ApiResourceScopeListResp,
  ApiResourceScopeUpdateReq,
  ApiResourceStatus,
  McpBindableAppItem,
  OAuthAuditLogItem,
  OAuthAuditLogListReq,
  OAuthCimdPolicyCreateReq,
  OAuthCimdPolicyItem,
  OAuthCimdPolicyStatusUpdateReq,
  OAuthGrantDetail,
  OAuthGrantItem,
  OAuthGrantListReq,
  OAuthGrantRevokeResp,
  OAuthQuotaResp,
  OAuthTrustDomainCreateReq,
  OAuthTrustDomainItem,
  OAuthTrustDomainStatusUpdateReq,
  OAuthTrustDomainUpdateReq,
  PageListResp,
  PlatformOAuthGrantRevokeReq,
  TenantApiResourceDirectoryItem,
  TenantMcpResourceCreateReq,
  TenantMcpResourceItem,
  TenantMcpResourceStatusUpdateReq,
  TenantMcpResourceUpdateReq,
} from '@ark-iam/types'
import {
  mockCreateCimdPolicy,
  mockCreatePlatformScope,
  mockCreateResource,
  mockCreateScope,
  mockCreateTrustDomain,
  mockDeleteCimdPolicy,
  mockDeletePlatformScope,
  mockDeleteResource,
  mockDeleteScope,
  mockGetGrantDetail,
  mockGetPlatformScopes,
  mockGetQuota,
  mockGetResourceScopes,
  mockListAuditLogs,
  mockListBindableApps,
  mockListCimdPolicies,
  mockListDirectory,
  mockListGrants,
  mockListResources,
  mockListTrustDomains,
  mockRevokeGrantsByResource,
  mockRevokeGrant,
  mockRevokePlatformGrants,
  mockSubscribeResource,
  mockUpdateCimdPolicyStatus,
  mockUpdatePlatformScope,
  mockUpdateResource,
  mockUpdateResourceStatus,
  mockUpdateScope,
  mockUpdateTrustDomain,
  mockUpdateTrustDomainStatus,
} from './mcpAuth.mock'

/**
 * MCP 授权管理面 API 端点（相对 `request` 的 baseURL `/v1`）。
 * 唯一事实源：页面/组件禁止自行拼接这些路径；T15 直接引用本表。
 */
export const MCP_AUTH_API_ENDPOINTS = {
  // 个人中心「我的授权」
  myGrants: '/auth/me/oauth-grants',
  myGrantDetail: (grantID: string) => `/auth/me/oauth-grants/${grantID}`,
  revokeMyGrant: (grantID: string) => `/auth/me/oauth-grants/${grantID}/revoke`,
  // 租户台 · 授权记录
  tenantGrants: '/tenant/oauth-grants',
  tenantGrantDetail: (grantID: string) => `/tenant/oauth-grants/${grantID}`,
  revokeTenantGrant: (grantID: string) => `/tenant/oauth-grants/${grantID}/revoke`,
  revokeTenantGrantsByResource: '/tenant/oauth-grants/revoke-by-resource',
  // 租户台 · 自有 MCP 资源 / scope
  tenantResources: '/tenant/mcp-resources',
  tenantResource: (resourceID: string) => `/tenant/mcp-resources/${resourceID}`,
  tenantResourceStatus: (resourceID: string) => `/tenant/mcp-resources/${resourceID}/status`,
  tenantResourceScopes: (resourceID: string) => `/tenant/mcp-resources/${resourceID}/scopes`,
  tenantResourceScope: (resourceID: string, scopeID: string) =>
    `/tenant/mcp-resources/${resourceID}/scopes/${scopeID}`,
  tenantBindableApps: '/tenant/applications/owned',
  // 租户台 · 资源目录 / 订阅
  tenantResourceDirectory: '/tenant/api-resource-subscriptions',
  tenantResourceSubscription: (resourceID: string) => `/tenant/api-resource-subscriptions/${resourceID}`,
  // 平台台 · 授权治理
  trustDomains: '/platform/oauth-trust-domains',
  trustDomain: (trustDomainID: string) => `/platform/oauth-trust-domains/${trustDomainID}`,
  trustDomainStatus: (trustDomainID: string) => `/platform/oauth-trust-domains/${trustDomainID}/status`,
  quota: '/platform/oauth-quota',
  auditLogs: '/platform/oauth-audit-logs',
  platformRevokeGrants: '/platform/oauth-grants/revoke',
  // 平台台 · CIMD → 旧 OIDC 策略绑定（V2 iam_oauth_cimd_policy）
  cimdPolicies: '/platform/oauth-cimd-policies',
  cimdPolicyStatus: (policyID: string) => `/platform/oauth-cimd-policies/${policyID}/status`,
  cimdPolicy: (policyID: string) => `/platform/oauth-cimd-policies/${policyID}`,
  // 平台台 · API 资源 scope 定义
  platformResourceScopes: (resourceID: string) => `/platform/api-resources/${resourceID}/scopes`,
  platformResourceScope: (resourceID: string, scopeID: string) =>
    `/platform/api-resources/${resourceID}/scopes/${scopeID}`,
} as const

// ==================== 个人中心 · 我的授权 ====================
/** GET /auth/me/oauth-grants — 当前自然人的授权（可按租户 / 资源 / 状态筛选）。 */
export async function getMyOAuthGrants(params?: OAuthGrantListReq): Promise<PageListResp<OAuthGrantItem>> {
  // T15 → return request.get<any, PageListResp<OAuthGrantItem>>(MCP_AUTH_API_ENDPOINTS.myGrants, { params })
  return mockListGrants('mine', params)
}

/** GET /auth/me/oauth-grants/{grantID} — 个人授权详情。 */
export async function getMyOAuthGrantDetail(grantID: string): Promise<OAuthGrantDetail> {
  // T15 → return request.get<any, OAuthGrantDetail>(MCP_AUTH_API_ENDPOINTS.myGrantDetail(grantID))
  return mockGetGrantDetail(grantID, 'mine')
}

/** POST /auth/me/oauth-grants/{grantID}/revoke — 用户本人撤销（刷新立即被拒，访问令牌最迟 exp 失效）。 */
export async function revokeMyOAuthGrant(grantID: string): Promise<void> {
  // T15 → return request.post<any, void>(MCP_AUTH_API_ENDPOINTS.revokeMyGrant(grantID))
  mockRevokeGrant(grantID, 'user')
}

// ==================== 租户台 · 授权记录 ====================
/** GET /tenant/oauth-grants — 本租户授权记录（含已撤销）。 */
export async function getTenantOAuthGrants(params?: OAuthGrantListReq): Promise<PageListResp<OAuthGrantItem>> {
  // T15 → return request.get<any, PageListResp<OAuthGrantItem>>(MCP_AUTH_API_ENDPOINTS.tenantGrants, { params })
  return mockListGrants('tenant', params)
}

/** GET /tenant/oauth-grants/{grantID} — 租户内授权详情。 */
export async function getTenantOAuthGrantDetail(grantID: string): Promise<OAuthGrantDetail> {
  // T15 → return request.get<any, OAuthGrantDetail>(MCP_AUTH_API_ENDPOINTS.tenantGrantDetail(grantID))
  return mockGetGrantDetail(grantID, 'tenant')
}

/** POST /tenant/oauth-grants/{grantID}/revoke — 租户管理员按条撤销。 */
export async function revokeTenantOAuthGrant(grantID: string): Promise<void> {
  // T15 → return request.post<any, void>(MCP_AUTH_API_ENDPOINTS.revokeTenantGrant(grantID))
  mockRevokeGrant(grantID, 'tenant')
}

/** POST /tenant/oauth-grants/revoke-by-resource — 按资源整体撤销本租户授权。 */
export async function revokeTenantOAuthGrantsByResource(resourceID: string): Promise<OAuthGrantRevokeResp> {
  // T15 → return request.post<any, OAuthGrantRevokeResp>(MCP_AUTH_API_ENDPOINTS.revokeTenantGrantsByResource, { resourceID })
  return mockRevokeGrantsByResource(resourceID)
}

// ==================== 租户台 · 资源目录（可订阅） ====================
/** GET /tenant/api-resource-subscriptions — 可订阅 MCP 资源目录（含本租户订阅状态）。 */
export async function getTenantApiResourceDirectory(params?: {
  keyword?: string
}): Promise<PageListResp<TenantApiResourceDirectoryItem>> {
  // T15 → return request.get<any, PageListResp<TenantApiResourceDirectoryItem>>(MCP_AUTH_API_ENDPOINTS.tenantResourceDirectory, { params })
  return mockListDirectory(params)
}

/** POST /tenant/api-resource-subscriptions — 订阅资源（不授予任何具体 scope）。 */
export async function subscribeTenantApiResource(resourceID: string): Promise<void> {
  // T15 → return request.post<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceDirectory, { resourceID })
  mockSubscribeResource(resourceID, true)
}

/** DELETE /tenant/api-resource-subscriptions/{resourceID} — 取消订阅。 */
export async function unsubscribeTenantApiResource(resourceID: string): Promise<void> {
  // T15 → return request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceSubscription(resourceID))
  mockSubscribeResource(resourceID, false)
}

// ==================== 租户台 · 自有 MCP 资源 ====================
/** GET /tenant/mcp-resources — 本租户自有 MCP 资源（含 scope 定义 / 验证状态）。 */
export async function getTenantMcpResources(params?: {
  keyword?: string
}): Promise<PageListResp<TenantMcpResourceItem>> {
  // T15 → return request.get<any, PageListResp<TenantMcpResourceItem>>(MCP_AUTH_API_ENDPOINTS.tenantResources, { params })
  return mockListResources(params?.keyword)
}

/** GET /tenant/mcp-resources/{resourceID}/scopes — 资源 scope 定义列表。 */
export async function getTenantMcpResourceScopes(resourceID: string): Promise<ApiResourceScopeListResp> {
  // T15 → return request.get<any, ApiResourceScopeListResp>(MCP_AUTH_API_ENDPOINTS.tenantResourceScopes(resourceID))
  return mockGetResourceScopes(resourceID)
}

/** POST /tenant/mcp-resources — 登记 MCP 资源（必须绑定本租户应用；登记后待域名控制权验证）。 */
export async function createTenantMcpResource(data: TenantMcpResourceCreateReq): Promise<{ resourceID: string }> {
  // T15 → return request.post<any, { resourceID: string }>(MCP_AUTH_API_ENDPOINTS.tenantResources, data)
  return mockCreateResource(data)
}

/** PUT /tenant/mcp-resources/{resourceID} — 编辑名称 / 同意页品牌字段（audience、appID 不可改）。 */
export async function updateTenantMcpResource(data: TenantMcpResourceUpdateReq): Promise<void> {
  // T15 → { const { resourceID, ...body } = data; return request.put<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResource(resourceID), body) }
  mockUpdateResource(data)
}

/** PATCH /tenant/mcp-resources/{resourceID}/status — 启停资源（停用：先在 IAM 拒绝，异步清理副本与授权）。 */
export async function updateTenantMcpResourceStatus(data: TenantMcpResourceStatusUpdateReq): Promise<void> {
  // T15 → return request.patch<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceStatus(data.resourceID), { status: data.status })
  mockUpdateResourceStatus(data)
}

/** DELETE /tenant/mcp-resources/{resourceID} — 删除资源（关联授权与刷新令牌同时失效）。 */
export async function deleteTenantMcpResource(resourceID: string): Promise<void> {
  // T15 → return request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResource(resourceID))
  mockDeleteResource(resourceID)
}

/** POST /tenant/mcp-resources/{resourceID}/scopes — 新增 scope 定义。 */
export async function createTenantMcpResourceScope(data: ApiResourceScopeCreateReq): Promise<{ scopeID: string }> {
  // T15 → { const { resourceID, ...body } = data; return request.post<any, { scopeID: string }>(MCP_AUTH_API_ENDPOINTS.tenantResourceScopes(resourceID), body) }
  return mockCreateScope(data)
}

/** PUT /tenant/mcp-resources/{resourceID}/scopes/{scopeID} — 编辑 scope（code 不可改）/ 启停。 */
export async function updateTenantMcpResourceScope(data: ApiResourceScopeUpdateReq): Promise<void> {
  // T15 → { const { resourceID, scopeID, ...body } = data; return request.put<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceScope(resourceID, scopeID), body) }
  mockUpdateScope(data)
}

/** DELETE /tenant/mcp-resources/{resourceID}/scopes/{scopeID} — 删除 scope 定义。 */
export async function deleteTenantMcpResourceScope(resourceID: string, scopeID: string): Promise<void> {
  // T15 → return request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceScope(resourceID, scopeID))
  mockDeleteScope(resourceID, scopeID)
}

/** GET /tenant/applications/owned — 登记资源时可绑定的本租户应用（复用现有 owned applications）。 */
export async function getMcpBindableApps(): Promise<{ list: McpBindableAppItem[] }> {
  // T15 → return request.get<any, { list: McpBindableAppItem[] }>(MCP_AUTH_API_ENDPOINTS.tenantBindableApps)
  return mockListBindableApps()
}

// ==================== 平台台 · 授权治理 ====================
/** GET /platform/oauth-trust-domains — CIMD 来源 / 资源共享域全局策略。 */
export async function getOAuthTrustDomains(params?: { keyword?: string }): Promise<PageListResp<OAuthTrustDomainItem>> {
  // T15 → return request.get<any, PageListResp<OAuthTrustDomainItem>>(MCP_AUTH_API_ENDPOINTS.trustDomains, { params })
  return mockListTrustDomains(params?.keyword)
}

/** POST /platform/oauth-trust-domains — 新增信任域。 */
export async function createOAuthTrustDomain(data: OAuthTrustDomainCreateReq): Promise<{ trustDomainID: string }> {
  // T15 → return request.post<any, { trustDomainID: string }>(MCP_AUTH_API_ENDPOINTS.trustDomains, data)
  return mockCreateTrustDomain(data)
}

/** PUT /platform/oauth-trust-domains/{trustDomainID} — 编辑信任域。 */
export async function updateOAuthTrustDomain(data: OAuthTrustDomainUpdateReq): Promise<void> {
  // T15 → { const { trustDomainID, ...body } = data; return request.put<any, void>(MCP_AUTH_API_ENDPOINTS.trustDomain(trustDomainID), body) }
  mockUpdateTrustDomain(data)
}

/** PATCH /platform/oauth-trust-domains/{trustDomainID}/status — 启停信任域。 */
export async function updateOAuthTrustDomainStatus(data: OAuthTrustDomainStatusUpdateReq): Promise<void> {
  // T15 → return request.patch<any, void>(MCP_AUTH_API_ENDPOINTS.trustDomainStatus(data.trustDomainID), { status: data.status })
  mockUpdateTrustDomainStatus(data)
}

/** GET /platform/oauth-quota — 平台级配额（CIMD 抓取约束 / 每租户资源数 / 每资源 scope 上限）。 */
export async function getOAuthQuota(): Promise<OAuthQuotaResp> {
  // T15 → return request.get<any, OAuthQuotaResp>(MCP_AUTH_API_ENDPOINTS.quota)
  return mockGetQuota()
}

/** GET /platform/oauth-audit-logs — 授权 / 拒绝 / 撤销 / 管理操作审计（不含原始凭证）。 */
export async function getOAuthAuditLogs(params?: OAuthAuditLogListReq): Promise<PageListResp<OAuthAuditLogItem>> {
  // T15 → return request.get<any, PageListResp<OAuthAuditLogItem>>(MCP_AUTH_API_ENDPOINTS.auditLogs, { params })
  return mockListAuditLogs(params)
}

/** POST /platform/oauth-grants/revoke — 平台管理员跨租户兜底撤销（至少一个条件）。 */
export async function revokePlatformOAuthGrants(data: PlatformOAuthGrantRevokeReq): Promise<OAuthGrantRevokeResp> {
  // T15 → return request.post<any, OAuthGrantRevokeResp>(MCP_AUTH_API_ENDPOINTS.platformRevokeGrants, data)
  return mockRevokePlatformGrants(data)
}

/** GET /platform/oauth-cimd-policies — CIMD → 旧 OIDC 显式策略绑定（V2：无行/停用即拒绝）。 */
export async function getOAuthCimdPolicies(params?: { keyword?: string }): Promise<PageListResp<OAuthCimdPolicyItem>> {
  // T15 → return request.get<any, PageListResp<OAuthCimdPolicyItem>>(MCP_AUTH_API_ENDPOINTS.cimdPolicies, { params })
  return mockListCimdPolicies(params?.keyword)
}

/** POST /platform/oauth-cimd-policies — 新增 CIMD 策略绑定（复用 application_client 配置）。 */
export async function createOAuthCimdPolicy(data: OAuthCimdPolicyCreateReq): Promise<{ policyID: string }> {
  // T15 → return request.post<any, { policyID: string }>(MCP_AUTH_API_ENDPOINTS.cimdPolicies, data)
  return mockCreateCimdPolicy(data)
}

/** PATCH /platform/oauth-cimd-policies/{policyID}/status — 启停策略绑定。 */
export async function updateOAuthCimdPolicyStatus(data: OAuthCimdPolicyStatusUpdateReq): Promise<void> {
  // T15 → return request.patch<any, void>(MCP_AUTH_API_ENDPOINTS.cimdPolicyStatus(data.policyID), { status: data.status })
  mockUpdateCimdPolicyStatus(data)
}

/** DELETE /platform/oauth-cimd-policies/{policyID} — 删除策略绑定。 */
export async function deleteOAuthCimdPolicy(policyID: string): Promise<void> {
  // T15 → return request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.cimdPolicy(policyID))
  mockDeleteCimdPolicy(policyID)
}

// ==================== 平台台 · API 资源 scope 定义 ====================
/** GET /platform/api-resources/{resourceID}/scopes — 平台 API 资源 scope 定义列表。 */
export async function getPlatformApiResourceScopes(resourceID: string): Promise<ApiResourceScopeListResp> {
  // T15 → return request.get<any, ApiResourceScopeListResp>(MCP_AUTH_API_ENDPOINTS.platformResourceScopes(resourceID))
  return mockGetPlatformScopes(resourceID)
}

/** POST /platform/api-resources/{resourceID}/scopes — 新增 scope 定义。 */
export async function createPlatformApiResourceScope(data: ApiResourceScopeCreateReq): Promise<{ scopeID: string }> {
  // T15 → { const { resourceID, ...body } = data; return request.post<any, { scopeID: string }>(MCP_AUTH_API_ENDPOINTS.platformResourceScopes(resourceID), body) }
  return mockCreatePlatformScope(data)
}

/** PUT /platform/api-resources/{resourceID}/scopes/{scopeID} — 编辑 / 启停 scope。 */
export async function updatePlatformApiResourceScope(data: ApiResourceScopeUpdateReq): Promise<void> {
  // T15 → { const { resourceID, scopeID, ...body } = data; return request.put<any, void>(MCP_AUTH_API_ENDPOINTS.platformResourceScope(resourceID, scopeID), body) }
  mockUpdatePlatformScope(data)
}

/** DELETE /platform/api-resources/{resourceID}/scopes/{scopeID} — 删除 scope 定义。 */
export async function deletePlatformApiResourceScope(resourceID: string, scopeID: string): Promise<void> {
  // T15 → return request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.platformResourceScope(resourceID, scopeID))
  mockDeletePlatformScope(resourceID, scopeID)
}

// 显式引用类型，确保 mock 与 API 契约的类型在同一文件被交叉检查（同时避免未使用 import 告警）。
export type {
  ApiResourceScopeItem,
  ApiResourceStatus,
  OAuthAuditLogItem,
  OAuthGrantItem,
  OAuthTrustDomainItem,
  TenantApiResourceDirectoryItem,
  TenantMcpResourceItem,
}
