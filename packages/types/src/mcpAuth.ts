// MCP 用户委托授权（单 issuer）前端 DTO 类型草案（T5）。
//
// 对齐：
// - V1《MCP 授权技术方案》§字段表（iam_api_resource / iam_api_resource_scope / iam_tenant_api_resource /
//   iam_oauth_grant / iam_oauth_trust_domain 等）；
// - V2《单 issuer 技术方案》§客户端与同意 / §数据模型影响（allow_resource_authorization、CIMD 策略绑定）。
//
// 约定：
// - ID 字段统一 `<name>ID`；时间字段统一秒级 Unix 时间戳（可空用 `| null`）；
// - 字典字段一律具名联合类型，页面只引用常量值/映射，不裸写字符串；
// - DB snake_case → 前端 camelCase（client_id → clientID，allow_resource_authorization → allowResourceAuthorization）。
// T8/T12 冻结后端 DTO 后只在此处微调，页面与 API 客户端不改字段口径。

import type { ApiResourceKind, ApiResourceStatus, ResourceVerificationStatus } from './platform'

// ==================== 字典（与 V1/V2 字段表取值一一对应） ====================
/** 授权（同意）状态（V1 iam_oauth_grant.status）：active-生效中 / revoked-已撤销（终态）。 */
export type OAuthGrantStatus = 'active' | 'revoked'

/** 撤销来源（V1 iam_oauth_grant.revoked_by）：user / tenant / platform / resource / member_removed。 */
export type OAuthGrantRevokedBy = 'user' | 'tenant' | 'platform' | 'resource' | 'member_removed'

/** 授权记录的客户端种类（V1 iam_oauth_grant.client_kind）：registered-预注册 / cimd-CIMD 自声明。 */
export type OAuthGrantClientKind = 'registered' | 'cimd'

/** 平台信任域用途（V1 iam_oauth_trust_domain.purpose）：cimd-客户端来源 / resource-资源共享域。 */
export type OAuthTrustDomainPurpose = 'cimd' | 'resource'

/** 平台信任域启停状态（enable / disable）。 */
export type OAuthTrustDomainStatus = 'enable' | 'disable'

/** 租户资源订阅状态（V1 iam_tenant_api_resource.status）：enable-已订阅 / disable-已取消。 */
export type ApiResourceSubscriptionStatus = 'enable' | 'disable'

/** CIMD → 旧 OIDC 客户端策略绑定状态（V2 iam_oauth_cimd_policy.status）。 */
export type OAuthCimdPolicyStatus = 'enable' | 'disable'

/** 同意决定（POST /oauth/resource/consent）：approve-同意 / deny-拒绝。 */
export type ResourceConsentDecision = 'approve' | 'deny'

/** 同意形态：first-首次同意 / expand-范围变化（新增权限）再确认。 */
export type ResourceConsentMode = 'first' | 'expand'

/** 授权审计动作（对应 V1 §审计留痕：同意 / 拒绝 / 撤销 / 管理操作）。 */
export type OAuthAuditActionType = 'consent' | 'deny' | 'revoke' | 'admin'

/** 授权审计操作者角色。 */
export type OAuthAuditActorRole = 'user' | 'tenant_admin' | 'platform_admin' | 'system'

// ==================== 资源 scope ====================
/** 资源 scope 定义（V1 iam_api_resource_scope；租户台 / 平台台共用）。 */
export interface ApiResourceScopeItem {
  scopeID: string
  resourceID: string
  /** scope token，如 orders:read（同一资源内按 code 唯一） */
  code: string
  /** 展示名（同意页「请求的权限」标题） */
  name: string
  /** 描述（同意页说明） */
  description: string
  status: ApiResourceStatus
  createdAt: number
  /** T8 如列表 DTO 回传 updatedAt 则展示；缺省按 '-' 回退（DESIGN.md R3 要求可编辑主体成对时间列） */
  updatedAt?: number
}

export interface ApiResourceScopeListResp {
  list: ApiResourceScopeItem[]
  total: number
}

export interface ApiResourceScopeCreateReq {
  resourceID: string
  code: string
  name: string
  description?: string
}

/** scope 编辑：code 不可改（按 resource + code 唯一），只改展示名 / 描述 / 状态。 */
export interface ApiResourceScopeUpdateReq {
  resourceID: string
  scopeID: string
  name: string
  description?: string
  status: ApiResourceStatus
}

// ==================== 同意页（独立入口 /oauth/resource/consent） ====================
/** 同意页 scope 行（请求范围只能来自服务端 AuthRequest）。 */
export interface ResourceConsentScopeItem {
  code: string
  name: string
  description: string
  /** 本次授权请求是否请求该 scope；未请求的置灰展示、不参与同意 */
  requested: boolean
  /** 既有同意里是否已包含（expand 时标「已授权」） */
  alreadyGranted: boolean
}

/** GET /oauth/resource/consent（页面上下文）下发的只读授权事务快照。 */
export interface ResourceConsentContext {
  /** 一次性同意令牌：POST 原样回传；绑定会话 / 授权请求 / scope / 过期时间，服务端一次性消费 */
  consentToken: string
  clientID: string
  clientKind: OAuthGrantClientKind
  clientName: string
  /** 客户端来源 host（CIMD 文档 host / 预注册客户端来源；仅展示，不可信） */
  clientSource: string
  tenantID: string
  tenantName: string
  personID: string
  personName: string
  personAccount: string
  resourceID: string
  resourceName: string
  /** 规范 URI（audience），token aud 与之按字节精确匹配 */
  resourceURI: string
  resourceOwner: string
  /** 同意页品牌字段（资源 owner 在「自有资源」维护；均为空串时回落 IAM 默认） */
  resourceDescription: string
  resourceLogoURL: string
  resourceTermsURL: string
  resourcePrivacyURL: string
  /** 本次请求涉及的 scope 全集（含未请求的置灰项） */
  scopes: ResourceConsentScopeItem[]
  mode: ResourceConsentMode
}

export interface ResourceConsentSubmitReq {
  consentToken: string
  /** 页面只能提交同意/拒绝决定；scope 以服务端授权事务为准，不能扩大授权 */
  decision: ResourceConsentDecision
}

export interface ResourceConsentSubmitResp {
  /** 继续授权流程的跳转 URL（成功带 code + iss，拒绝/错误带 OAuth error） */
  continueURL: string
}

// ==================== 租户台 · 资源目录（可订阅） ====================
/** 租户台「资源目录」项（可订阅的其他租户 / 平台发布的 MCP 资源）。 */
export interface TenantApiResourceDirectoryItem {
  resourceID: string
  name: string
  audience: string
  description: string
  /** 提供方展示名（资源归属租户名 / 平台内置） */
  providerName: string
  ownerTenantID: string
  platformOwned: boolean
  scopes: ApiResourceScopeItem[]
  /** 本租户是否已订阅（订阅后本租户成员才可对这些资源授权） */
  subscribed: boolean
  subscriptionStatus: ApiResourceSubscriptionStatus
  subscriberCount: number
  createdAt: number
  updatedAt: number
}

/** 租户订阅：POST 订阅（body {resourceID}）/ DELETE 取消。 */
export interface TenantApiResourceSubscribeReq {
  resourceID: string
}

// ==================== 租户台 · 自有资源（资源 owner） ====================
/** 租户自有 MCP 资源项（iam_api_resource，resource_kind=mcp）。 */
export interface TenantMcpResourceItem {
  resourceID: string
  name: string
  /** 规范 URI = audience；全局唯一、创建后不可改 */
  audience: string
  appID: string
  appName: string
  /** 资源归属租户（= 绑定应用 owner tenant；语义列，非 tenant_id） */
  ownerTenantID: string
  resourceKind: ApiResourceKind
  status: ApiResourceStatus
  /** 域名控制权验证状态：pending / verified / failed */
  verificationStatus: ResourceVerificationStatus
  verifiedAt: number | null
  /** 验证方式 / 依据 */
  verifiedBy: string
  /** 同意页品牌字段（空串 = 回落 IAM 默认） */
  description: string
  logoURL: string
  termsURL: string
  privacyURL: string
  scopes: ApiResourceScopeItem[]
  subscriberCount: number
  createdAt: number
  updatedAt: number
}

export interface TenantMcpResourceCreateReq {
  name: string
  audience: string
  appID: string
  description?: string
  logoURL?: string
  termsURL?: string
  privacyURL?: string
}

/** 编辑自有资源：audience / appID 创建后不可改，只改名称与同意页品牌字段。 */
export interface TenantMcpResourceUpdateReq {
  resourceID: string
  name: string
  description?: string
  logoURL?: string
  termsURL?: string
  privacyURL?: string
}

export interface TenantMcpResourceStatusUpdateReq {
  resourceID: string
  status: ApiResourceStatus
}

/** 登记资源时「绑定应用」候选项（复用租户归属应用列表）。 */
export interface McpBindableAppItem {
  appID: string
  name: string
}

// ==================== 授权记录（个人 / 租户共用条目） ====================
/** 一份授权（同意）记录（V1 iam_oauth_grant 列表/详情共用字段）。 */
export interface OAuthGrantItem {
  grantID: string
  /** 所属 issuer（单 issuer：平台 issuer） */
  issuer: string
  /** 客户端标识：预注册=application_client.code；CIMD=HTTPS URL */
  clientID: string
  clientKind: OAuthGrantClientKind
  clientName: string
  /** 客户端来源 host（仅展示） */
  clientSource: string
  personID: string
  personName: string
  personAccount: string
  tenantID: string
  tenantName: string
  tenantMemberID: string
  resourceID: string
  resourceName: string
  resourceURI: string
  /** 同意范围并集（含 offline_access） */
  scopes: string[]
  status: OAuthGrantStatus
  /** 撤销版本：同意变更 / 撤销均 +1；服务端换码/刷新实时校验 */
  version: number
  /** 首次同意时间 */
  grantedAt: number
  /** 最近一次同意时间（列表「授权时间」列） */
  lastGrantedAt: number
  revokedAt: number | null
  /** 撤销来源；未撤销为空串 */
  revokedBy: OAuthGrantRevokedBy | ''
  lastUsedAt: number | null
  createdAt: number
}

/** 授权详情：附带关联的协议 requestID（授权事务 / 刷新族）。 */
export interface OAuthGrantDetail extends OAuthGrantItem {
  requestIDs: string[]
}

/** 授权列表筛选（个人 / 租户共用；空字段表示不筛选）。 */
export interface OAuthGrantListReq {
  page?: number
  pageSize?: number
  tenantID?: string
  resourceID?: string
  status?: OAuthGrantStatus
  keyword?: string
}

/** 撤销授权（按条 / 按资源 / 平台兜底）返回的命中计数。 */
export interface OAuthGrantRevokeResp {
  revokedGrants: number
  revokedRefreshTokens: number
}

/** 租户台按资源整体撤销本租户授权。 */
export interface TenantOAuthGrantRevokeByResourceReq {
  resourceID: string
}

// ==================== 平台台 · 授权治理 ====================
/** 平台信任域（V1 iam_oauth_trust_domain，全局表）。 */
export interface OAuthTrustDomainItem {
  trustDomainID: string
  /** 域名或通配域（如 *.example.com） */
  domain: string
  purpose: OAuthTrustDomainPurpose
  status: OAuthTrustDomainStatus
  verifiedBy: string
  note: string
  createdAt: number
  updatedAt?: number
}

export interface OAuthTrustDomainCreateReq {
  domain: string
  purpose: OAuthTrustDomainPurpose
  verifiedBy?: string
  note?: string
}

export interface OAuthTrustDomainUpdateReq {
  trustDomainID: string
  domain: string
  purpose: OAuthTrustDomainPurpose
  verifiedBy?: string
  note?: string
}

export interface OAuthTrustDomainStatusUpdateReq {
  trustDomainID: string
  status: OAuthTrustDomainStatus
}

/** 平台级配额（CIMD 抓取约束 + 每租户资源/scope 上限）。 */
export interface OAuthQuotaResp {
  /** CIMD 抓取速率：每 host 每分钟次数 */
  cimdFetchRatePerMinute: number
  /** CIMD 文档大小上限（解压后，字节） */
  cimdMaxDocumentBytes: number
  /** CIMD 抓取超时（秒） */
  cimdFetchTimeoutSeconds: number
  /** 每租户 MCP 资源上限 */
  maxResourcesPerTenant: number
  /** 每资源 scope 上限 */
  maxScopesPerResource: number
}

/** 授权审计记录（复用 iam_audit_log；不含任何原始凭证）。 */
export interface OAuthAuditLogItem {
  auditLogID: string
  createdAt: number
  actorName: string
  actorRole: OAuthAuditActorRole
  actionType: OAuthAuditActionType
  /** 审计对象摘要（如「Claude Desktop → 订单服务 MCP」） */
  target: string
  tenantName: string
  detail: string
}

export interface OAuthAuditLogListReq {
  page?: number
  pageSize?: number
  /** 操作者 / 对象 / 详情关键词 */
  keyword?: string
  actionType?: OAuthAuditActionType
}

/** 平台兜底撤销（跨租户按条件批量撤销；至少填一个条件）。 */
export interface PlatformOAuthGrantRevokeReq {
  tenantID?: string
  personID?: string
  clientID?: string
  resourceID?: string
}

/** CIMD → 旧 OIDC 的显式策略绑定（V2 iam_oauth_cimd_policy）：无行/停用即拒绝。 */
export interface OAuthCimdPolicyItem {
  policyID: string
  /** CIMD 客户端 URL（= client_id） */
  clientID: string
  /** 复用的预注册 application_client 内部主键 */
  applicationClientID: string
  applicationClientName: string
  status: OAuthCimdPolicyStatus
  createdBy: string
  createdAt: number
  updatedAt?: number
}

export interface OAuthCimdPolicyCreateReq {
  clientID: string
  applicationClientID: string
}

export interface OAuthCimdPolicyStatusUpdateReq {
  policyID: string
  status: OAuthCimdPolicyStatus
}
