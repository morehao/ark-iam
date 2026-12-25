/**
 * MCP 用户委托授权（单 issuer）管理面 API 客户端（T15 真实接线）。
 *
 * 与 T8 已合入的管理 API 一一对齐（相对 `request` 的 baseURL `/v1`）：
 * - 个人中心：`/auth/me/oauth-grants*`；
 * - 租户台：`/tenant/oauth-grants*`、`/tenant/mcp-resources*`、`/tenant/api-resource-subscriptions*`；
 * - 平台台：`/platform/oauth-trust-domains*`、`/platform/oauth-quota`、`/platform/oauth-audit-logs`、
 *   `/platform/oauth-grants/revoke`、`/platform/oauth-cimd-policies*`、`/platform/api-resources/{id}/scopes*`。
 *
 * 约定：
 * - 所有路径集中在 `MCP_AUTH_API_ENDPOINTS`，页面严禁自行拼接；
 * - 响应均走既有 `request` 拦截器：`{code,msg,data}` → 解包为 data；业务失败/401 由拦截器统一提示；
 * - 路径参数一律从 data 中剥离后放进 URL，body 只保留可写字段（后端 `json:"-"` 的 ID 不可被 body 覆盖）；
 * - 列表不传 page/pageSize 时后端返回全部（T8 `normalizePage(0,0) → 0,0`），页面做本地筛选；
 * - 时间字段统一秒级 int64（可空为 `null`）。
 */
import type {
  ApiResourceScopeCreateReq,
  ApiResourceScopeListResp,
  ApiResourceScopeUpdateReq,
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
import request from '../request'

/**
 * MCP 授权管理面 API 端点（相对 `request` 的 baseURL `/v1`）。
 * 唯一事实源：页面/组件禁止自行拼接这些路径。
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
  /** 绑定应用复用既有「归属当前租户的应用」端点。 */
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
/** GET /auth/me/oauth-grants — 当前自然人的授权（跨租户；可按租户/资源/状态/关键字筛选；空分页=全部）。 */
export const getMyOAuthGrants = (params?: OAuthGrantListReq) =>
  request.get<any, PageListResp<OAuthGrantItem>>(MCP_AUTH_API_ENDPOINTS.myGrants, { params })

/** GET /auth/me/oauth-grants/{grantID} — 个人授权详情（含关联协议 requestIDs）。 */
export const getMyOAuthGrantDetail = (grantID: string) =>
  request.get<any, OAuthGrantDetail>(MCP_AUTH_API_ENDPOINTS.myGrantDetail(grantID))

/** POST /auth/me/oauth-grants/{grantID}/revoke — 用户本人撤销（返回命中授权/刷新令牌计数）。 */
export const revokeMyOAuthGrant = (grantID: string) =>
  request.post<any, OAuthGrantRevokeResp>(MCP_AUTH_API_ENDPOINTS.revokeMyGrant(grantID))

// ==================== 租户台 · 授权记录 ====================
/** GET /tenant/oauth-grants — 本租户授权记录（含已撤销；空分页=全部）。 */
export const getTenantOAuthGrants = (params?: OAuthGrantListReq) =>
  request.get<any, PageListResp<OAuthGrantItem>>(MCP_AUTH_API_ENDPOINTS.tenantGrants, { params })

/** GET /tenant/oauth-grants/{grantID} — 租户内授权详情（含 requestIDs）。 */
export const getTenantOAuthGrantDetail = (grantID: string) =>
  request.get<any, OAuthGrantDetail>(MCP_AUTH_API_ENDPOINTS.tenantGrantDetail(grantID))

/** POST /tenant/oauth-grants/{grantID}/revoke — 租户管理员按条撤销（幂等）。 */
export const revokeTenantOAuthGrant = (grantID: string) =>
  request.post<any, OAuthGrantRevokeResp>(MCP_AUTH_API_ENDPOINTS.revokeTenantGrant(grantID))

/** POST /tenant/oauth-grants/revoke-by-resource — 按资源整体撤销本租户授权（不影响其他租户）。 */
export const revokeTenantOAuthGrantsByResource = (resourceID: string) =>
  request.post<any, OAuthGrantRevokeResp>(MCP_AUTH_API_ENDPOINTS.revokeTenantGrantsByResource, { resourceID })

// ==================== 租户台 · 资源目录（可订阅） ====================
/** GET /tenant/api-resource-subscriptions — 可订阅 MCP 资源目录（含本租户订阅状态/scope/订阅数）。 */
export const getTenantApiResourceDirectory = (params?: {
  keyword?: string
  page?: number
  pageSize?: number
}): Promise<PageListResp<TenantApiResourceDirectoryItem>> =>
  request.get<any, PageListResp<TenantApiResourceDirectoryItem>>(
    MCP_AUTH_API_ENDPOINTS.tenantResourceDirectory,
    { params },
  )

/** POST /tenant/api-resource-subscriptions — 订阅资源（不授予任何具体 scope；幂等）。 */
export const subscribeTenantApiResource = (resourceID: string) =>
  request.post<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceDirectory, { resourceID })

/** DELETE /tenant/api-resource-subscriptions/{resourceID} — 取消订阅（同事务撤销本租户该资源下全部授权）。 */
export const unsubscribeTenantApiResource = (resourceID: string) =>
  request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceSubscription(resourceID))

// ==================== 租户台 · 自有 MCP 资源 ====================
/** GET /tenant/mcp-resources — 本租户自有 MCP 资源（含 scopes / 验证状态 / 订阅数；空分页=全部）。 */
export const getTenantMcpResources = (params?: {
  keyword?: string
  page?: number
  pageSize?: number
}): Promise<PageListResp<TenantMcpResourceItem>> =>
  request.get<any, PageListResp<TenantMcpResourceItem>>(MCP_AUTH_API_ENDPOINTS.tenantResources, { params })

/** GET /tenant/mcp-resources/{resourceID}/scopes — 资源 scope 定义列表。 */
export const getTenantMcpResourceScopes = (resourceID: string) =>
  request.get<any, ApiResourceScopeListResp>(MCP_AUTH_API_ENDPOINTS.tenantResourceScopes(resourceID))

/** POST /tenant/mcp-resources — 登记 MCP 资源（待域名验证 + 初始停用；须绑定本租户启用应用）。 */
export const createTenantMcpResource = (data: TenantMcpResourceCreateReq) =>
  request.post<any, { resourceID: string }>(MCP_AUTH_API_ENDPOINTS.tenantResources, data)

/** PUT /tenant/mcp-resources/{resourceID} — 编辑名称/同意页品牌字段（audience、appID 不可改）。 */
export const updateTenantMcpResource = (data: TenantMcpResourceUpdateReq) => {
  const { resourceID, ...body } = data
  return request.put<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResource(resourceID), body)
}

/** PATCH /tenant/mcp-resources/{resourceID}/status — 启停（停用同事务撤销该资源下全部授权并失效刷新族）。 */
export const updateTenantMcpResourceStatus = (data: TenantMcpResourceStatusUpdateReq) =>
  request.patch<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceStatus(data.resourceID), { status: data.status })

/** DELETE /tenant/mcp-resources/{resourceID} — 删除资源（同事务撤销授权并软删 scope）。 */
export const deleteTenantMcpResource = (resourceID: string) =>
  request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResource(resourceID))

/** POST /tenant/mcp-resources/{resourceID}/scopes — 新增 scope 定义（code 资源内唯一）。 */
export const createTenantMcpResourceScope = (data: ApiResourceScopeCreateReq) => {
  const { resourceID, ...body } = data
  return request.post<any, { scopeID: string }>(MCP_AUTH_API_ENDPOINTS.tenantResourceScopes(resourceID), body)
}

/** PUT /tenant/mcp-resources/{resourceID}/scopes/{scopeID} — 编辑 / 启停 scope（code 不可改；停用收缩已有同意）。 */
export const updateTenantMcpResourceScope = (data: ApiResourceScopeUpdateReq) => {
  const { resourceID, scopeID, ...body } = data
  return request.put<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceScope(resourceID, scopeID), body)
}

/** DELETE /tenant/mcp-resources/{resourceID}/scopes/{scopeID} — 删除 scope 定义。 */
export const deleteTenantMcpResourceScope = (resourceID: string, scopeID: string) =>
  request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.tenantResourceScope(resourceID, scopeID))

/**
 * GET /tenant/applications/owned — 登记资源时可绑定的本租户归属应用（复用既有端点），
 * 仅映射页面需要的 `{appID, name}`。
 */
export const getMcpBindableApps = async (): Promise<{ list: McpBindableAppItem[] }> => {
  const resp = await request.get<any, { list?: { appID?: string; name?: string }[] }>(
    MCP_AUTH_API_ENDPOINTS.tenantBindableApps,
  )
  return {
    list: (resp?.list ?? [])
      .filter((a): a is { appID: string; name: string } => !!a?.appID)
      .map((a) => ({ appID: a.appID, name: a.name ?? '' })),
  }
}

// ==================== 平台台 · 授权治理 ====================
/** GET /platform/oauth-trust-domains — CIMD 来源 / 资源共享域全局策略（空分页=全部）。 */
export const getOAuthTrustDomains = (params?: {
  keyword?: string
  page?: number
  pageSize?: number
}): Promise<PageListResp<OAuthTrustDomainItem>> =>
  request.get<any, PageListResp<OAuthTrustDomainItem>>(MCP_AUTH_API_ENDPOINTS.trustDomains, { params })

/** POST /platform/oauth-trust-domains — 新增信任域。 */
export const createOAuthTrustDomain = (data: OAuthTrustDomainCreateReq) =>
  request.post<any, { trustDomainID: string }>(MCP_AUTH_API_ENDPOINTS.trustDomains, data)

/** PUT /platform/oauth-trust-domains/{trustDomainID} — 编辑信任域（body 为 domain/purpose/verifiedBy/note；ID 走 path）。 */
export const updateOAuthTrustDomain = (data: OAuthTrustDomainUpdateReq) => {
  const { trustDomainID, ...body } = data
  return request.put<any, void>(MCP_AUTH_API_ENDPOINTS.trustDomain(trustDomainID), body)
}

/** PATCH /platform/oauth-trust-domains/{trustDomainID}/status — 启停信任域。 */
export const updateOAuthTrustDomainStatus = (data: OAuthTrustDomainStatusUpdateReq) =>
  request.patch<any, void>(MCP_AUTH_API_ENDPOINTS.trustDomainStatus(data.trustDomainID), { status: data.status })

/** GET /platform/oauth-quota — 平台级配额（CIMD 抓取约束 / 每租户资源数 / 每资源 scope 上限）。 */
export const getOAuthQuota = () => request.get<any, OAuthQuotaResp>(MCP_AUTH_API_ENDPOINTS.quota)

/** GET /platform/oauth-audit-logs — 授权 / 拒绝 / 撤销 / 管理操作审计（空分页=全部）。 */
export const getOAuthAuditLogs = (params?: OAuthAuditLogListReq) =>
  request.get<any, PageListResp<OAuthAuditLogItem>>(MCP_AUTH_API_ENDPOINTS.auditLogs, { params })

/** POST /platform/oauth-grants/revoke — 平台管理员跨租户兜底撤销（至少一个条件）。 */
export const revokePlatformOAuthGrants = (data: PlatformOAuthGrantRevokeReq) =>
  request.post<any, OAuthGrantRevokeResp>(MCP_AUTH_API_ENDPOINTS.platformRevokeGrants, data)

/** GET /platform/oauth-cimd-policies — CIMD → 旧 OIDC 显式策略绑定（空分页=全部）。 */
export const getOAuthCimdPolicies = (params?: {
  keyword?: string
  page?: number
  pageSize?: number
}): Promise<PageListResp<OAuthCimdPolicyItem>> =>
  request.get<any, PageListResp<OAuthCimdPolicyItem>>(MCP_AUTH_API_ENDPOINTS.cimdPolicies, { params })

/** POST /platform/oauth-cimd-policies — 新增 CIMD 策略绑定（复用 application_client 配置）。 */
export const createOAuthCimdPolicy = (data: OAuthCimdPolicyCreateReq) =>
  request.post<any, { policyID: string }>(MCP_AUTH_API_ENDPOINTS.cimdPolicies, data)

/** PATCH /platform/oauth-cimd-policies/{policyID}/status — 启停策略绑定。 */
export const updateOAuthCimdPolicyStatus = (data: OAuthCimdPolicyStatusUpdateReq) =>
  request.patch<any, void>(MCP_AUTH_API_ENDPOINTS.cimdPolicyStatus(data.policyID), { status: data.status })

/** DELETE /platform/oauth-cimd-policies/{policyID} — 删除策略绑定。 */
export const deleteOAuthCimdPolicy = (policyID: string) =>
  request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.cimdPolicy(policyID))

// ==================== 平台台 · API 资源 scope 定义 ====================
/** GET /platform/api-resources/{apiResourceID}/scopes — 平台 API 资源 scope 定义列表。 */
export const getPlatformApiResourceScopes = (resourceID: string) =>
  request.get<any, ApiResourceScopeListResp>(MCP_AUTH_API_ENDPOINTS.platformResourceScopes(resourceID))

/** POST /platform/api-resources/{apiResourceID}/scopes — 新增 scope 定义。 */
export const createPlatformApiResourceScope = (data: ApiResourceScopeCreateReq) => {
  const { resourceID, ...body } = data
  return request.post<any, { scopeID: string }>(MCP_AUTH_API_ENDPOINTS.platformResourceScopes(resourceID), body)
}

/** PUT /platform/api-resources/{apiResourceID}/scopes/{scopeID} — 编辑 / 启停 scope。 */
export const updatePlatformApiResourceScope = (data: ApiResourceScopeUpdateReq) => {
  const { resourceID, scopeID, ...body } = data
  return request.put<any, void>(MCP_AUTH_API_ENDPOINTS.platformResourceScope(resourceID, scopeID), body)
}

/** DELETE /platform/api-resources/{apiResourceID}/scopes/{scopeID} — 删除 scope 定义。 */
export const deletePlatformApiResourceScope = (resourceID: string, scopeID: string) =>
  request.delete<any, void>(MCP_AUTH_API_ENDPOINTS.platformResourceScope(resourceID, scopeID))
