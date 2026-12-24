/**
 * MCP 用户委托授权（单 issuer）T5 mock 数据源。
 *
 * 仅用于 T5「页面骨架 + mock 演示」：与 `mcpAuth.ts` 的公开函数一一对应，数据形状与
 * `@ark-iam/types/src/mcpAuth.ts` 的 DTO 草案一致。**不发起任何 HTTP 请求**。
 * T15 接入真实 API 时，把 `mcpAuth.ts` 中函数体替换为 `request.*` 调用后可整体删除本文件。
 *
 * 约定：
 * - 当前演示身份：租户台 = 晨星科技（t_chenxing），个人中心 = 林夏（p_linxia）；
 * - 所有时间为秒级 Unix 时间戳；
 * - 所有写操作仅改内存副本，刷新页面即复位（演示用，非持久化）。
 */
import type {
  ApiResourceScopeCreateReq,
  ApiResourceScopeItem,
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

const ts = (iso: string): number => Math.floor(Date.parse(iso) / 1000)
const nowSeconds = (): number => Math.floor(Date.now() / 1000)
/** 当前演示租户 / 当前演示自然人。 */
export const MOCK_CURRENT_TENANT_ID = 't_chenxing'
export const MOCK_CURRENT_PERSON_ID = 'p_linxia'

// ==================== 客户端展示信息（授权记录列表回填，避免页面再查一次 client） ====================
const CLIENTS = {
  claude: {
    clientID: 'https://claude.ai/oauth/mcp-client.json',
    clientKind: 'cimd' as const,
    clientName: 'Claude Desktop',
    clientSource: 'claude.ai',
  },
  ide: {
    clientID: 'ide_assistant',
    clientKind: 'registered' as const,
    clientName: 'IDE 编程助手',
    clientSource: 'ide.example.com',
  },
  ops: {
    clientID: 'ops_console',
    clientKind: 'registered' as const,
    clientName: '运维控制台',
    clientSource: 'ops.example.com',
  },
  chat: {
    clientID: 'https://chat.example.com/.well-known/oauth-client.json',
    clientKind: 'cimd' as const,
    clientName: 'Chat 助手',
    clientSource: 'chat.example.com',
  },
}

const scopeOf = (
  resourceID: string,
  scopeID: string,
  code: string,
  name: string,
  description: string,
  status: ApiResourceScopeItem['status'] = 'enable',
  createdAt = ts('2026-11-12T03:00:00Z'),
): ApiResourceScopeItem => ({
  scopeID,
  resourceID,
  code,
  name,
  description,
  status,
  createdAt,
  updatedAt: createdAt,
})

// ==================== 租户自有资源（晨星科技） ====================
const seedResources = (): TenantMcpResourceItem[] => [
  {
    resourceID: 'res_orders_mcp',
    name: '订单服务 MCP',
    audience: 'https://orders.example.com/mcp',
    appID: 'app_orders',
    appName: '订单中心',
    ownerTenantID: MOCK_CURRENT_TENANT_ID,
    resourceKind: 'mcp',
    status: 'enable',
    verificationStatus: 'verified',
    verifiedAt: ts('2026-11-12T03:00:00Z'),
    verifiedBy: 'orders.example.com · TXT',
    description: '订单中心对外开放的 MCP 工具集，供第三方客户端读写订单。',
    logoURL: '',
    termsURL: 'https://orders.example.com/terms',
    privacyURL: 'https://orders.example.com/privacy',
    scopes: [
      scopeOf('res_orders_mcp', 'scope_orders_read', 'orders:read', '读取订单', '查看订单列表与明细（只读）'),
      scopeOf('res_orders_mcp', 'scope_orders_write', 'orders:write', '修改订单', '创建、修改、取消订单'),
      scopeOf('res_orders_mcp', 'scope_orders_export', 'orders:export', '导出订单', '导出订单对账文件', 'disable'),
    ],
    subscriberCount: 3,
    createdAt: ts('2026-11-12T03:00:00Z'),
    updatedAt: ts('2026-12-24T02:10:00Z'),
  },
  {
    resourceID: 'res_billing_mcp',
    name: '计费账单 MCP',
    audience: 'https://billing.example.com/mcp',
    appID: 'app_billing',
    appName: '计费中心',
    ownerTenantID: MOCK_CURRENT_TENANT_ID,
    resourceKind: 'mcp',
    status: 'enable',
    verificationStatus: 'verified',
    verifiedAt: ts('2026-11-25T06:20:00Z'),
    verifiedBy: 'billing.example.com · TXT',
    description: '计费中心 MCP 工具集，可查询账单用量并提交退款申请。',
    logoURL: '',
    termsURL: 'https://billing.example.com/terms',
    privacyURL: 'https://billing.example.com/privacy',
    scopes: [
      scopeOf('res_billing_mcp', 'scope_billing_read', 'billing:read', '读取账单', '查看账单与用量（只读）'),
      scopeOf('res_billing_mcp', 'scope_billing_refund', 'billing:refund', '发起退款', '对已结算账单发起退款'),
    ],
    subscriberCount: 1,
    createdAt: ts('2026-11-25T06:20:00Z'),
    updatedAt: ts('2026-12-22T08:00:00Z'),
  },
  {
    resourceID: 'res_knowledge_mcp',
    name: '企业知识库 MCP',
    audience: 'https://kb.example.com/mcp',
    appID: 'app_kb',
    appName: '知识库',
    ownerTenantID: MOCK_CURRENT_TENANT_ID,
    resourceKind: 'mcp',
    status: 'enable',
    verificationStatus: 'verified',
    verifiedAt: ts('2026-12-03T02:00:00Z'),
    verifiedBy: 'kb.example.com · TXT',
    description: '企业知识库检索与写入。',
    logoURL: '',
    termsURL: '',
    privacyURL: '',
    scopes: [
      scopeOf('res_knowledge_mcp', 'scope_kb_read', 'kb:read', '检索知识库', '检索与读取已发布的文档'),
      scopeOf('res_knowledge_mcp', 'scope_kb_write', 'kb:write', '写入知识库', '创建、编辑草稿'),
    ],
    subscriberCount: 1,
    createdAt: ts('2026-12-03T02:00:00Z'),
    updatedAt: ts('2026-12-15T04:30:00Z'),
  },
  {
    resourceID: 'res_support_mcp',
    name: '工单支持 MCP',
    audience: 'https://support.example.com/mcp',
    appID: 'app_support',
    appName: '客户成功',
    ownerTenantID: MOCK_CURRENT_TENANT_ID,
    resourceKind: 'mcp',
    status: 'disable',
    verificationStatus: 'verified',
    verifiedAt: ts('2026-10-25T02:00:00Z'),
    verifiedBy: 'support.example.com · TXT',
    description: '客服工单处理工具集。',
    logoURL: '',
    termsURL: '',
    privacyURL: '',
    scopes: [
      scopeOf('res_support_mcp', 'scope_tickets_read', 'tickets:read', '读取工单', '查看工单详情'),
      scopeOf('res_support_mcp', 'scope_tickets_write', 'tickets:write', '处理工单', '回复、关闭工单'),
    ],
    subscriberCount: 0,
    createdAt: ts('2026-10-25T02:00:00Z'),
    updatedAt: ts('2026-12-23T10:00:00Z'),
  },
  {
    resourceID: 'res_docs_mcp',
    name: '文档协作 MCP',
    audience: 'https://docs.example.com/mcp',
    appID: 'app_kb',
    appName: '知识库',
    ownerTenantID: MOCK_CURRENT_TENANT_ID,
    resourceKind: 'mcp',
    status: 'disable',
    verificationStatus: 'pending',
    verifiedAt: null,
    verifiedBy: '等待域名控制权验证',
    description: '文档协作与评论。',
    logoURL: '',
    termsURL: '',
    privacyURL: '',
    scopes: [],
    subscriberCount: 0,
    createdAt: ts('2026-12-22T09:00:00Z'),
    updatedAt: ts('2026-12-22T09:00:00Z'),
  },
]

// ==================== 租户台 · 资源目录（可订阅，其他租户 / 平台发布） ====================
const seedDirectory = (): TenantApiResourceDirectoryItem[] => [
  {
    resourceID: 'dir_hr_mcp',
    name: 'HR 员工服务 MCP',
    audience: 'https://hr.example.com/mcp',
    description: '查询组织架构、员工花名册与入职流程。',
    providerName: '人力资源部',
    ownerTenantID: 't_xinghe',
    platformOwned: false,
    scopes: [
      scopeOf('dir_hr_mcp', 'scope_hr_read', 'hr:read', '读取花名册', '查看员工花名册（只读）'),
      scopeOf('dir_hr_mcp', 'scope_hr_onboard', 'hr:onboard', '发起入职', '创建入职流程'),
    ],
    subscribed: true,
    subscriptionStatus: 'enable',
    subscriberCount: 4,
    createdAt: ts('2026-11-30T02:00:00Z'),
    updatedAt: ts('2026-12-19T03:00:00Z'),
  },
  {
    resourceID: 'dir_analytics_mcp',
    name: '数据分析平台 MCP',
    audience: 'https://analytics.example.com/mcp',
    description: '查询报表、指标与临时 SQL。',
    providerName: '数据平台部',
    ownerTenantID: 't_data',
    platformOwned: false,
    scopes: [
      scopeOf('dir_analytics_mcp', 'scope_analytics_read', 'analytics:read', '读取报表', '查询已发布的报表与指标'),
      scopeOf('dir_analytics_mcp', 'scope_analytics_query', 'analytics:query', '执行查询', '提交只读查询'),
    ],
    subscribed: false,
    subscriptionStatus: 'disable',
    subscriberCount: 6,
    createdAt: ts('2026-11-20T02:00:00Z'),
    updatedAt: ts('2026-12-12T03:00:00Z'),
  },
  {
    resourceID: 'dir_meeting_mcp',
    name: '会议纪要 MCP',
    audience: 'https://meeting.example.com/mcp',
    description: '读取会议纪要并创建会议。',
    providerName: '办公协同',
    ownerTenantID: 't_office',
    platformOwned: false,
    scopes: [scopeOf('dir_meeting_mcp', 'scope_meeting_read', 'meeting:read', '读取纪要', '查看会议纪要')],
    subscribed: false,
    subscriptionStatus: 'disable',
    subscriberCount: 2,
    createdAt: ts('2026-12-04T02:00:00Z'),
    updatedAt: ts('2026-12-04T02:00:00Z'),
  },
]

// ==================== 授权（同意）记录 ====================
const seedGrants = (): OAuthGrantItem[] => [
  {
    grantID: 'g_01',
    issuer: 'https://iam.example.com/oidc',
    ...CLIENTS.claude,
    personID: 'p_linxia',
    personName: '林夏',
    personAccount: 'linxia@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u_linxia_chenxing',
    resourceID: 'res_orders_mcp',
    resourceName: '订单服务 MCP',
    resourceURI: 'https://orders.example.com/mcp',
    scopes: ['orders:read'],
    status: 'active',
    version: 1,
    grantedAt: ts('2026-12-13T03:00:00Z'),
    lastGrantedAt: ts('2026-12-13T03:00:00Z'),
    revokedAt: null,
    revokedBy: '',
    lastUsedAt: ts('2026-12-24T02:30:00Z'),
    createdAt: ts('2026-12-13T03:00:00Z'),
  },
  {
    grantID: 'g_02',
    issuer: 'https://iam.example.com/oidc',
    ...CLIENTS.claude,
    personID: 'p_linxia',
    personName: '林夏',
    personAccount: 'linxia@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u_linxia_chenxing',
    resourceID: 'res_billing_mcp',
    resourceName: '计费账单 MCP',
    resourceURI: 'https://billing.example.com/mcp',
    scopes: ['billing:read', 'offline_access'],
    status: 'active',
    version: 2,
    grantedAt: ts('2026-12-18T02:00:00Z'),
    lastGrantedAt: ts('2026-12-18T02:00:00Z'),
    revokedAt: null,
    revokedBy: '',
    lastUsedAt: ts('2026-12-23T22:00:00Z'),
    createdAt: ts('2026-12-18T02:00:00Z'),
  },
  {
    grantID: 'g_03',
    issuer: 'https://iam.example.com/oidc',
    ...CLIENTS.ide,
    personID: 'p_linxia',
    personName: '林夏',
    personAccount: 'linxia@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u_linxia_chenxing',
    resourceID: 'res_knowledge_mcp',
    resourceName: '企业知识库 MCP',
    resourceURI: 'https://kb.example.com/mcp',
    scopes: ['kb:read', 'kb:write'],
    status: 'active',
    version: 1,
    grantedAt: ts('2026-12-19T05:00:00Z'),
    lastGrantedAt: ts('2026-12-19T05:00:00Z'),
    revokedAt: null,
    revokedBy: '',
    lastUsedAt: ts('2026-12-23T08:00:00Z'),
    createdAt: ts('2026-12-19T05:00:00Z'),
  },
  {
    grantID: 'g_04',
    issuer: 'https://iam.example.com/oidc',
    ...CLIENTS.claude,
    personID: 'p_linxia',
    personName: '林夏',
    personAccount: 'linxia@chenxing.example.com',
    tenantID: 't_xinghe',
    tenantName: '星河物流',
    tenantMemberID: 'u_linxia_xinghe',
    resourceID: 'res_orders_mcp',
    resourceName: '订单服务 MCP',
    resourceURI: 'https://orders.example.com/mcp',
    scopes: ['orders:read', 'orders:write'],
    status: 'active',
    version: 1,
    grantedAt: ts('2026-12-15T02:00:00Z'),
    lastGrantedAt: ts('2026-12-15T02:00:00Z'),
    revokedAt: null,
    revokedBy: '',
    lastUsedAt: ts('2026-12-24T01:00:00Z'),
    createdAt: ts('2026-12-15T02:00:00Z'),
  },
  {
    grantID: 'g_05',
    issuer: 'https://iam.example.com/oidc',
    ...CLIENTS.ops,
    personID: 'p_zhouyan',
    personName: '周衍',
    personAccount: 'zhouyan@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u_zhouyan_chenxing',
    resourceID: 'res_orders_mcp',
    resourceName: '订单服务 MCP',
    resourceURI: 'https://orders.example.com/mcp',
    scopes: ['orders:read'],
    status: 'active',
    version: 1,
    grantedAt: ts('2026-12-21T02:00:00Z'),
    lastGrantedAt: ts('2026-12-21T02:00:00Z'),
    revokedAt: null,
    revokedBy: '',
    lastUsedAt: ts('2026-12-23T20:00:00Z'),
    createdAt: ts('2026-12-21T02:00:00Z'),
  },
  {
    grantID: 'g_06',
    issuer: 'https://iam.example.com/oidc',
    ...CLIENTS.claude,
    personID: 'p_linxia',
    personName: '林夏',
    personAccount: 'linxia@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u_linxia_chenxing',
    resourceID: 'res_orders_mcp',
    resourceName: '订单服务 MCP',
    resourceURI: 'https://orders.example.com/mcp',
    scopes: ['orders:read'],
    status: 'revoked',
    version: 2,
    grantedAt: ts('2026-11-29T02:00:00Z'),
    lastGrantedAt: ts('2026-11-29T02:00:00Z'),
    revokedAt: ts('2026-12-04T02:00:00Z'),
    revokedBy: 'user',
    lastUsedAt: ts('2026-12-02T02:00:00Z'),
    createdAt: ts('2026-11-29T02:00:00Z'),
  },
  {
    grantID: 'g_07',
    issuer: 'https://iam.example.com/oidc',
    ...CLIENTS.chat,
    personID: 'p_zhouyan',
    personName: '周衍',
    personAccount: 'zhouyan@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u_zhouyan_chenxing',
    resourceID: 'res_billing_mcp',
    resourceName: '计费账单 MCP',
    resourceURI: 'https://billing.example.com/mcp',
    scopes: ['billing:read'],
    status: 'revoked',
    version: 2,
    grantedAt: ts('2026-12-05T02:00:00Z'),
    lastGrantedAt: ts('2026-12-05T02:00:00Z'),
    revokedAt: ts('2026-12-18T02:00:00Z'),
    revokedBy: 'tenant',
    lastUsedAt: ts('2026-12-17T02:00:00Z'),
    createdAt: ts('2026-12-05T02:00:00Z'),
  },
  {
    grantID: 'g_08',
    issuer: 'https://iam.example.com/oidc',
    ...CLIENTS.ide,
    personID: 'p_linxia',
    personName: '林夏',
    personAccount: 'linxia@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u_linxia_chenxing',
    resourceID: 'res_support_mcp',
    resourceName: '工单支持 MCP',
    resourceURI: 'https://support.example.com/mcp',
    scopes: ['tickets:read'],
    status: 'revoked',
    version: 2,
    grantedAt: ts('2026-12-01T02:00:00Z'),
    lastGrantedAt: ts('2026-12-01T02:00:00Z'),
    revokedAt: ts('2026-12-23T10:00:00Z'),
    revokedBy: 'resource',
    lastUsedAt: ts('2026-12-20T02:00:00Z'),
    createdAt: ts('2026-12-01T02:00:00Z'),
  },
]

// ==================== 平台治理种子 ====================
const seedTrustDomains = (): OAuthTrustDomainItem[] => [
  {
    trustDomainID: 'td_1',
    domain: '*.example.com',
    purpose: 'resource',
    status: 'enable',
    verifiedBy: '平台登记',
    note: '租户可登记资源 URI 的共享域（按路径分配）',
    createdAt: ts('2026-12-01T02:00:00Z'),
    updatedAt: ts('2026-12-09T02:00:00Z'),
  },
  {
    trustDomainID: 'td_2',
    domain: 'claude.ai',
    purpose: 'cimd',
    status: 'enable',
    verifiedBy: 'CIMD 手工白名单',
    note: 'CIMD 客户端来源白名单',
    createdAt: ts('2026-12-21T02:00:00Z'),
    updatedAt: ts('2026-12-21T02:00:00Z'),
  },
  {
    trustDomainID: 'td_3',
    domain: 'chat.example.com',
    purpose: 'cimd',
    status: 'enable',
    verifiedBy: 'CIMD 手工白名单',
    note: 'CIMD 客户端来源白名单',
    createdAt: ts('2026-12-15T02:00:00Z'),
    updatedAt: ts('2026-12-15T02:00:00Z'),
  },
  {
    trustDomainID: 'td_4',
    domain: '*.internal.lan',
    purpose: 'cimd',
    status: 'disable',
    verifiedBy: '—',
    note: '已停用：内网地址不允许 CIMD 抓取',
    createdAt: ts('2026-12-04T02:00:00Z'),
    updatedAt: ts('2026-12-04T02:00:00Z'),
  },
]

const seedQuota = (): OAuthQuotaResp => ({
  cimdFetchRatePerMinute: 50,
  cimdMaxDocumentBytes: 5120,
  cimdFetchTimeoutSeconds: 5,
  maxResourcesPerTenant: 200,
  maxScopesPerResource: 32,
})

const seedAudit = (): OAuthAuditLogItem[] => [
  {
    auditLogID: 'a_01',
    createdAt: ts('2026-12-24T02:40:00Z'),
    actorName: '林夏',
    actorRole: 'user',
    actionType: 'consent',
    target: 'Claude Desktop → 订单服务 MCP',
    tenantName: '晨星科技',
    detail: '同意 orders:read',
  },
  {
    auditLogID: 'a_02',
    createdAt: ts('2026-12-24T02:20:00Z'),
    actorName: '林夏',
    actorRole: 'user',
    actionType: 'deny',
    target: 'Claude Desktop → 订单服务 MCP',
    tenantName: '晨星科技',
    detail: '拒绝 orders:write（access_denied）',
  },
  {
    auditLogID: 'a_03',
    createdAt: ts('2026-12-24T01:15:00Z'),
    actorName: '周衍',
    actorRole: 'tenant_admin',
    actionType: 'revoke',
    target: 'Chat 助手 → 计费账单 MCP',
    tenantName: '晨星科技',
    detail: '租户授权撤销 · 命中 1 条授权',
  },
  {
    auditLogID: 'a_04',
    createdAt: ts('2026-12-23T23:00:00Z'),
    actorName: '陈默',
    actorRole: 'platform_admin',
    actionType: 'admin',
    target: '计费账单 MCP',
    tenantName: '晨星科技',
    detail: '停用资源 → 异步清理副本与授权',
  },
  {
    auditLogID: 'a_05',
    createdAt: ts('2026-12-23T20:30:00Z'),
    actorName: '林夏',
    actorRole: 'user',
    actionType: 'revoke',
    target: 'Claude Desktop → 订单服务 MCP（星河物流）',
    tenantName: '星河物流',
    detail: '用户撤销 · 立即阻断刷新',
  },
  {
    auditLogID: 'a_06',
    createdAt: ts('2026-12-23T02:00:00Z'),
    actorName: '周衍',
    actorRole: 'tenant_admin',
    actionType: 'admin',
    target: '订单服务 MCP',
    tenantName: '晨星科技',
    detail: '新增 scope orders:write',
  },
  {
    auditLogID: 'a_07',
    createdAt: ts('2026-12-22T02:00:00Z'),
    actorName: '系统',
    actorRole: 'system',
    actionType: 'revoke',
    target: '工单支持 MCP',
    tenantName: '晨星科技',
    detail: '资源停用 → 撤销关联刷新族',
  },
  {
    auditLogID: 'a_08',
    createdAt: ts('2026-12-21T02:00:00Z'),
    actorName: '陈默',
    actorRole: 'platform_admin',
    actionType: 'admin',
    target: 'CIMD 信任域 claude.ai',
    tenantName: '—',
    detail: '新增信任域',
  },
  {
    auditLogID: 'a_09',
    createdAt: ts('2026-12-20T02:00:00Z'),
    actorName: '林夏',
    actorRole: 'user',
    actionType: 'consent',
    target: 'IDE 编程助手 → 企业知识库 MCP',
    tenantName: '晨星科技',
    detail: '同意 kb:read、kb:write',
  },
  {
    auditLogID: 'a_10',
    createdAt: ts('2026-12-18T02:00:00Z'),
    actorName: '林夏',
    actorRole: 'user',
    actionType: 'deny',
    target: 'Claude Desktop → 计费账单 MCP',
    tenantName: '晨星科技',
    detail: '拒绝 billing:refund',
  },
]

const seedCimdPolicies = (): OAuthCimdPolicyItem[] => [
  {
    policyID: 'policy_1',
    clientID: 'https://chat.example.com/.well-known/oauth-client.json',
    applicationClientID: 'appc_chat',
    applicationClientName: 'Chat 助手',
    status: 'enable',
    createdBy: 'platform_admin',
    createdAt: ts('2026-12-18T02:00:00Z'),
    updatedAt: ts('2026-12-18T02:00:00Z'),
  },
  {
    policyID: 'policy_2',
    clientID: 'https://claude.ai/oauth/mcp-client.json',
    applicationClientID: 'appc_claude_bridge',
    applicationClientName: 'Claude 接入桥',
    status: 'disable',
    createdBy: 'platform_admin',
    createdAt: ts('2026-12-19T02:00:00Z'),
    updatedAt: ts('2026-12-20T02:00:00Z'),
  },
]

const seedBindableApps = (): McpBindableAppItem[] => [
  { appID: 'app_orders', name: '订单中心' },
  { appID: 'app_billing', name: '计费中心' },
  { appID: 'app_kb', name: '知识库' },
  { appID: 'app_support', name: '客户成功' },
]

// ==================== 可变状态（仅本模块生命周期内） ====================
const state = {
  resources: seedResources(),
  directory: seedDirectory(),
  grants: seedGrants(),
  trustDomains: seedTrustDomains(),
  quota: seedQuota(),
  audit: seedAudit(),
  cimdPolicies: seedCimdPolicies(),
  bindableApps: seedBindableApps(),
  platformScopes: new Map<string, ApiResourceScopeItem[]>(),
  sequence: 100,
}

const nextID = (prefix: string): string => `${prefix}_${++state.sequence}`
const isoNow = (): number => nowSeconds()

/** 仅供 T5 测试使用：把内存 mock 恢复到种子状态（T15 删除 mock 时一并删除）。 */
export function resetMcpMockStore(): void {
  state.resources = seedResources()
  state.directory = seedDirectory()
  state.grants = seedGrants()
  state.trustDomains = seedTrustDomains()
  state.quota = seedQuota()
  state.audit = seedAudit()
  state.cimdPolicies = seedCimdPolicies()
  state.bindableApps = seedBindableApps()
  state.platformScopes = new Map()
  state.sequence = 100
}

function paginate<T>(list: T[], page?: number, pageSize?: number): PageListResp<T> {
  if (!page && !pageSize) return { list: [...list], total: list.length }
  const p = Math.max(1, page ?? 1)
  const size = Math.max(1, pageSize ?? 10)
  return { list: list.slice((p - 1) * size, p * size), total: list.length }
}

// ==================== 授权记录 ====================
export function mockListGrants(scope: 'mine' | 'tenant', params?: OAuthGrantListReq): PageListResp<OAuthGrantItem> {
  const keyword = (params?.keyword ?? '').trim().toLowerCase()
  const filtered = state.grants.filter((g) => {
    if (scope === 'mine' && g.personID !== MOCK_CURRENT_PERSON_ID) return false
    if (scope === 'tenant' && g.tenantID !== MOCK_CURRENT_TENANT_ID) return false
    if (params?.tenantID && g.tenantID !== params.tenantID) return false
    if (params?.resourceID && g.resourceID !== params.resourceID) return false
    if (params?.status && g.status !== params.status) return false
    if (keyword) {
      const haystack = `${g.personName} ${g.clientName} ${g.clientID} ${g.resourceName} ${g.resourceURI}`.toLowerCase()
      if (!haystack.includes(keyword)) return false
    }
    return true
  })
  return paginate(filtered, params?.page, params?.pageSize)
}

export function mockGetGrantDetail(grantID: string, scope: 'mine' | 'tenant'): OAuthGrantDetail {
  const g = state.grants.find((x) => x.grantID === grantID)
  if (!g) throw new Error('授权记录不存在')
  if (scope === 'mine' && g.personID !== MOCK_CURRENT_PERSON_ID) throw new Error('授权记录不存在')
  if (scope === 'tenant' && g.tenantID !== MOCK_CURRENT_TENANT_ID) throw new Error('授权记录不存在')
  const count = (g.version % 3) + 1
  return { ...g, requestIDs: Array.from({ length: count }, (_, i) => `req_${g.grantID}_${i + 1}`) }
}

export function mockRevokeGrant(grantID: string, by: 'user' | 'tenant'): void {
  const g = state.grants.find((x) => x.grantID === grantID)
  if (!g) throw new Error('授权记录不存在')
  if (g.status === 'revoked') return
  g.status = 'revoked'
  g.revokedAt = isoNow()
  g.revokedBy = by
  g.version += 1
}

export function mockRevokeGrantsByResource(resourceID: string): OAuthGrantRevokeResp {
  const hit = state.grants.filter(
    (g) => g.tenantID === MOCK_CURRENT_TENANT_ID && g.resourceID === resourceID && g.status === 'active',
  )
  for (const g of hit) {
    g.status = 'revoked'
    g.revokedAt = isoNow()
    g.revokedBy = 'tenant'
    g.version += 1
  }
  return { revokedGrants: hit.length, revokedRefreshTokens: hit.length * 2 }
}

export function mockRevokePlatformGrants(req: PlatformOAuthGrantRevokeReq): OAuthGrantRevokeResp {
  const conditions = [req.tenantID, req.personID, req.clientID, req.resourceID].filter((v) => (v ?? '').trim() !== '')
  if (conditions.length === 0) throw new Error('至少填写一个撤销条件（租户 / 用户 / 客户端 / 资源）')
  const hit = state.grants.filter((g) => {
    if (g.status !== 'active') return false
    if (req.tenantID && g.tenantID !== req.tenantID) return false
    if (req.personID && g.personID !== req.personID) return false
    if (req.clientID && g.clientID !== req.clientID) return false
    if (req.resourceID && g.resourceID !== req.resourceID) return false
    return true
  })
  for (const g of hit) {
    g.status = 'revoked'
    g.revokedAt = isoNow()
    g.revokedBy = 'platform'
    g.version += 1
  }
  return { revokedGrants: hit.length, revokedRefreshTokens: hit.length * 2 }
}

// ==================== 租户自有资源 ====================
export function mockListResources(keyword?: string): PageListResp<TenantMcpResourceItem> {
  const kw = (keyword ?? '').trim().toLowerCase()
  const list = state.resources.filter(
    (r) => r.ownerTenantID === MOCK_CURRENT_TENANT_ID && (!kw || r.name.toLowerCase().includes(kw) || r.audience.toLowerCase().includes(kw)),
  )
  return { list: list.map((r) => ({ ...r, scopes: [...r.scopes] })), total: list.length }
}

export function mockGetResourceScopes(resourceID: string): { list: ApiResourceScopeItem[]; total: number } {
  const r = state.resources.find((x) => x.resourceID === resourceID)
  if (!r) throw new Error('资源不存在')
  return { list: r.scopes.map((s) => ({ ...s })), total: r.scopes.length }
}

export function mockCreateResource(data: TenantMcpResourceCreateReq): { resourceID: string } {
  if (state.resources.some((r) => r.audience === data.audience)) throw new Error('audience 已存在：服务端按字节精确唯一')
  const app = state.bindableApps.find((a) => a.appID === data.appID)
  const resourceID = nextID('res')
  const now = isoNow()
  state.resources.unshift({
    resourceID,
    name: data.name.trim(),
    audience: data.audience.trim(),
    appID: data.appID,
    appName: app?.name ?? '',
    ownerTenantID: MOCK_CURRENT_TENANT_ID,
    resourceKind: 'mcp',
    status: 'disable',
    verificationStatus: 'pending',
    verifiedAt: null,
    verifiedBy: '等待域名控制权验证',
    description: data.description ?? '',
    logoURL: data.logoURL ?? '',
    termsURL: data.termsURL ?? '',
    privacyURL: data.privacyURL ?? '',
    scopes: [],
    subscriberCount: 0,
    createdAt: now,
    updatedAt: now,
  })
  return { resourceID }
}

export function mockUpdateResource(data: TenantMcpResourceUpdateReq): void {
  const r = state.resources.find((x) => x.resourceID === data.resourceID)
  if (!r) throw new Error('资源不存在')
  r.name = data.name.trim()
  r.description = data.description ?? ''
  r.logoURL = data.logoURL ?? ''
  r.termsURL = data.termsURL ?? ''
  r.privacyURL = data.privacyURL ?? ''
  r.updatedAt = isoNow()
}

export function mockUpdateResourceStatus(data: TenantMcpResourceStatusUpdateReq): void {
  const r = state.resources.find((x) => x.resourceID === data.resourceID)
  if (!r) throw new Error('资源不存在')
  if (r.status === data.status) return
  r.status = data.status
  r.updatedAt = isoNow()
  if (data.status === 'disable') {
    // 停用：先在 IAM 拒绝，关联生效中授权标记为资源停用撤销（原型语义：异步清理副本与授权）
    for (const g of state.grants) {
      if (g.resourceID === r.resourceID && g.tenantID === MOCK_CURRENT_TENANT_ID && g.status === 'active') {
        g.status = 'revoked'
        g.revokedAt = isoNow()
        g.revokedBy = 'resource'
        g.version += 1
      }
    }
  }
}

export function mockDeleteResource(resourceID: string): void {
  const idx = state.resources.findIndex((x) => x.resourceID === resourceID)
  if (idx < 0) throw new Error('资源不存在')
  state.resources.splice(idx, 1)
  for (const g of state.grants) {
    if (g.resourceID === resourceID && g.tenantID === MOCK_CURRENT_TENANT_ID && g.status === 'active') {
      g.status = 'revoked'
      g.revokedAt = isoNow()
      g.revokedBy = 'resource'
      g.version += 1
    }
  }
}

export function mockCreateScope(data: ApiResourceScopeCreateReq): { scopeID: string } {
  const r = state.resources.find((x) => x.resourceID === data.resourceID)
  if (!r) throw new Error('资源不存在')
  const code = data.code.trim()
  if (!code) throw new Error('scope code 不能为空')
  if (r.scopes.some((s) => s.code === code)) throw new Error(`scope code「${code}」已存在`)
  const now = isoNow()
  const scope: ApiResourceScopeItem = {
    scopeID: nextID('scope'),
    resourceID: r.resourceID,
    code,
    name: data.name.trim(),
    description: data.description ?? '',
    status: 'enable',
    createdAt: now,
    updatedAt: now,
  }
  r.scopes.push(scope)
  r.updatedAt = now
  return { scopeID: scope.scopeID }
}

export function mockUpdateScope(data: ApiResourceScopeUpdateReq): void {
  const r = state.resources.find((x) => x.resourceID === data.resourceID)
  if (!r) throw new Error('资源不存在')
  const s = r.scopes.find((x) => x.scopeID === data.scopeID)
  if (!s) throw new Error('scope 不存在')
  s.name = data.name.trim()
  s.description = data.description ?? ''
  s.status = data.status
  s.updatedAt = isoNow()
  r.updatedAt = isoNow()
  if (data.status === 'disable') {
    // 停用 scope：已有同意同步收缩（旧 grant 不能恢复已停用权限）
    for (const g of state.grants) {
      if (g.resourceID === r.resourceID && g.tenantID === MOCK_CURRENT_TENANT_ID && g.status === 'active' && g.scopes.includes(s.code)) {
        g.scopes = g.scopes.filter((c) => c !== s.code)
        g.version += 1
      }
    }
  }
}

export function mockDeleteScope(resourceID: string, scopeID: string): void {
  const r = state.resources.find((x) => x.resourceID === resourceID)
  if (!r) throw new Error('资源不存在')
  const idx = r.scopes.findIndex((x) => x.scopeID === scopeID)
  if (idx < 0) throw new Error('scope 不存在')
  const [removed] = r.scopes.splice(idx, 1)
  r.updatedAt = isoNow()
  for (const g of state.grants) {
    if (g.resourceID === r.resourceID && g.tenantID === MOCK_CURRENT_TENANT_ID && g.status === 'active' && g.scopes.includes(removed.code)) {
      g.scopes = g.scopes.filter((c) => c !== removed.code)
      g.version += 1
    }
  }
}

export function mockListBindableApps(): { list: McpBindableAppItem[] } {
  return { list: state.bindableApps.map((a) => ({ ...a })) }
}

// ==================== 租户资源目录（订阅） ====================
export function mockListDirectory(params?: { keyword?: string }): PageListResp<TenantApiResourceDirectoryItem> {
  const kw = (params?.keyword ?? '').trim().toLowerCase()
  const list = state.directory.filter(
    (d) =>
      !kw ||
      d.name.toLowerCase().includes(kw) ||
      d.audience.toLowerCase().includes(kw) ||
      d.providerName.toLowerCase().includes(kw),
  )
  return { list: list.map((d) => ({ ...d, scopes: d.scopes.map((s) => ({ ...s })) })), total: list.length }
}

export function mockSubscribeResource(resourceID: string, subscribed: boolean): void {
  const d = state.directory.find((x) => x.resourceID === resourceID)
  if (!d) throw new Error('资源不存在')
  if (d.subscribed === subscribed) return
  d.subscribed = subscribed
  d.subscriptionStatus = subscribed ? 'enable' : 'disable'
  d.subscriberCount = Math.max(0, d.subscriberCount + (subscribed ? 1 : -1))
  d.updatedAt = isoNow()
}

// ==================== 平台治理 ====================
export function mockListTrustDomains(keyword?: string): PageListResp<OAuthTrustDomainItem> {
  const kw = (keyword ?? '').trim().toLowerCase()
  const list = state.trustDomains.filter((d) => !kw || d.domain.toLowerCase().includes(kw))
  return { list: list.map((d) => ({ ...d })), total: list.length }
}

export function mockCreateTrustDomain(data: OAuthTrustDomainCreateReq): { trustDomainID: string } {
  const domain = data.domain.trim()
  if (state.trustDomains.some((d) => d.domain === domain && d.purpose === data.purpose)) {
    throw new Error('该用途下信任域已存在')
  }
  const now = isoNow()
  const trustDomainID = nextID('td')
  state.trustDomains.unshift({
    trustDomainID,
    domain,
    purpose: data.purpose,
    status: 'enable',
    verifiedBy: data.verifiedBy ?? '平台登记',
    note: data.note ?? '',
    createdAt: now,
    updatedAt: now,
  })
  return { trustDomainID }
}

export function mockUpdateTrustDomain(data: OAuthTrustDomainUpdateReq): void {
  const d = state.trustDomains.find((x) => x.trustDomainID === data.trustDomainID)
  if (!d) throw new Error('信任域不存在')
  d.domain = data.domain.trim()
  d.purpose = data.purpose
  d.verifiedBy = data.verifiedBy ?? d.verifiedBy
  d.note = data.note ?? d.note
  d.updatedAt = isoNow()
}

export function mockUpdateTrustDomainStatus(data: OAuthTrustDomainStatusUpdateReq): void {
  const d = state.trustDomains.find((x) => x.trustDomainID === data.trustDomainID)
  if (!d) throw new Error('信任域不存在')
  d.status = data.status
  d.updatedAt = isoNow()
}

export function mockGetQuota(): OAuthQuotaResp {
  return { ...state.quota }
}

export function mockListAuditLogs(params?: OAuthAuditLogListReq): PageListResp<OAuthAuditLogItem> {
  const kw = (params?.keyword ?? '').trim().toLowerCase()
  const list = state.audit.filter((a) => {
    if (params?.actionType && a.actionType !== params.actionType) return false
    if (kw) {
      const haystack = `${a.actorName} ${a.target} ${a.detail} ${a.tenantName}`.toLowerCase()
      if (!haystack.includes(kw)) return false
    }
    return true
  })
  return paginate(list, params?.page, params?.pageSize)
}

export function mockListCimdPolicies(keyword?: string): PageListResp<OAuthCimdPolicyItem> {
  const kw = (keyword ?? '').trim().toLowerCase()
  const list = state.cimdPolicies.filter((p) => !kw || p.clientID.toLowerCase().includes(kw) || p.applicationClientName.toLowerCase().includes(kw))
  return { list: list.map((p) => ({ ...p })), total: list.length }
}

export function mockCreateCimdPolicy(data: OAuthCimdPolicyCreateReq): { policyID: string } {
  if (state.cimdPolicies.some((p) => p.clientID === data.clientID)) throw new Error('该 client_id 已存在策略绑定')
  const now = isoNow()
  const policyID = nextID('policy')
  state.cimdPolicies.unshift({
    policyID,
    clientID: data.clientID,
    applicationClientID: data.applicationClientID,
    applicationClientName: '',
    status: 'enable',
    createdBy: 'platform_admin',
    createdAt: now,
    updatedAt: now,
  })
  return { policyID }
}

export function mockUpdateCimdPolicyStatus(data: OAuthCimdPolicyStatusUpdateReq): void {
  const p = state.cimdPolicies.find((x) => x.policyID === data.policyID)
  if (!p) throw new Error('策略绑定不存在')
  p.status = data.status
  p.updatedAt = isoNow()
}

export function mockDeleteCimdPolicy(policyID: string): void {
  const idx = state.cimdPolicies.findIndex((x) => x.policyID === policyID)
  if (idx < 0) throw new Error('策略绑定不存在')
  state.cimdPolicies.splice(idx, 1)
}

// ==================== 平台 API 资源 scope 定义 ====================
export function mockGetPlatformScopes(resourceID: string): { list: ApiResourceScopeItem[]; total: number } {
  const list = state.platformScopes.get(resourceID) ?? []
  return { list: list.map((s) => ({ ...s })), total: list.length }
}

export function mockCreatePlatformScope(data: ApiResourceScopeCreateReq): { scopeID: string } {
  const list = state.platformScopes.get(data.resourceID) ?? []
  const code = data.code.trim()
  if (!code) throw new Error('scope code 不能为空')
  if (list.some((s) => s.code === code)) throw new Error(`scope code「${code}」已存在`)
  const now = isoNow()
  const scope: ApiResourceScopeItem = {
    scopeID: nextID('scope'),
    resourceID: data.resourceID,
    code,
    name: data.name.trim(),
    description: data.description ?? '',
    status: 'enable',
    createdAt: now,
    updatedAt: now,
  }
  state.platformScopes.set(data.resourceID, [...list, scope])
  return { scopeID: scope.scopeID }
}

export function mockUpdatePlatformScope(data: ApiResourceScopeUpdateReq): void {
  const list = state.platformScopes.get(data.resourceID) ?? []
  const s = list.find((x) => x.scopeID === data.scopeID)
  if (!s) throw new Error('scope 不存在')
  s.name = data.name.trim()
  s.description = data.description ?? ''
  s.status = data.status
  s.updatedAt = isoNow()
}

export function mockDeletePlatformScope(resourceID: string, scopeID: string): void {
  const list = state.platformScopes.get(resourceID) ?? []
  const next = list.filter((x) => x.scopeID !== scopeID)
  if (next.length === list.length) throw new Error('scope 不存在')
  state.platformScopes.set(resourceID, next)
}
