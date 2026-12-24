import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App as AntdApp } from 'antd'
import type {
  ApiResourceScopeItem,
  OAuthAuditLogItem,
  OAuthGrantItem,
  OAuthQuotaResp,
  OAuthTrustDomainItem,
  TenantApiResourceDirectoryItem,
  TenantMcpResourceItem,
} from '@ark-iam/types'

const apiMock = vi.hoisted(() => ({
  // 目录
  getTenantApiResourceDirectory: vi.fn(),
  subscribeTenantApiResource: vi.fn(),
  unsubscribeTenantApiResource: vi.fn(),
  // 自有资源 / scope
  getTenantMcpResources: vi.fn(),
  getMcpBindableApps: vi.fn(),
  getTenantMcpResourceScopes: vi.fn(),
  createTenantMcpResourceScope: vi.fn(),
  updateTenantMcpResourceScope: vi.fn(),
  deleteTenantMcpResourceScope: vi.fn(),
  updateTenantMcpResourceStatus: vi.fn(),
  deleteTenantMcpResource: vi.fn(),
  createTenantMcpResource: vi.fn(),
  updateTenantMcpResource: vi.fn(),
  // 授权记录
  getTenantOAuthGrants: vi.fn(),
  revokeTenantOAuthGrant: vi.fn(),
  revokeTenantOAuthGrantsByResource: vi.fn(),
  // 平台治理
  getOAuthTrustDomains: vi.fn(),
  createOAuthTrustDomain: vi.fn(),
  updateOAuthTrustDomain: vi.fn(),
  updateOAuthTrustDomainStatus: vi.fn(),
  getOAuthQuota: vi.fn(),
  getOAuthAuditLogs: vi.fn(),
  revokePlatformOAuthGrants: vi.fn(),
}))

vi.mock('@ark-iam/api', () => apiMock)

const TenantMcpCatalogPage = (await import('../pages/tenant/mcpCatalog')).default
const TenantMcpResourcesPage = (await import('../pages/tenant/mcpResource')).default
const TenantMcpGrantsPage = (await import('../pages/tenant/mcpGrant')).default
const PlatformOAuthTrustDomainPage = (await import('../pages/platform/oauthTrustDomain')).default
const PlatformOAuthQuotaPage = (await import('../pages/platform/oauthQuota')).default
const PlatformOAuthAuditPage = (await import('../pages/platform/oauthAudit')).default
const PlatformOAuthRevokePage = (await import('../pages/platform/oauthRevoke')).default

function renderWithApp(node: ReactNode) {
  return render(<AntdApp>{node}</AntdApp>)
}

const scope = (
  resourceID: string,
  scopeID: string,
  code: string,
  status: ApiResourceScopeItem['status'] = 'enable',
): ApiResourceScopeItem => ({
  scopeID,
  resourceID,
  code,
  name: `${code} 名称`,
  description: `${code} 说明`,
  status,
  createdAt: 1789000000,
  updatedAt: 1789000000,
})

const directory = (): TenantApiResourceDirectoryItem[] => [
  {
    resourceID: 'dir_hr_mcp',
    name: 'HR 员工服务 MCP',
    audience: 'https://hr.example.com/mcp',
    description: 'HR',
    providerName: '人力资源部',
    ownerTenantID: 't_xinghe',
    platformOwned: false,
    scopes: [scope('dir_hr_mcp', 's_hr', 'hr:read')],
    subscribed: true,
    subscriptionStatus: 'enable',
    subscriberCount: 4,
    createdAt: 1789000000,
    updatedAt: 1789000000,
  },
  {
    resourceID: 'dir_analytics_mcp',
    name: '数据分析平台 MCP',
    audience: 'https://analytics.example.com/mcp',
    description: 'B',
    providerName: '数据平台部',
    ownerTenantID: 't_data',
    platformOwned: false,
    scopes: [scope('dir_analytics_mcp', 's_an', 'analytics:read')],
    subscribed: false,
    subscriptionStatus: 'disable',
    subscriberCount: 6,
    createdAt: 1789000000,
    updatedAt: 1789000000,
  },
]

const resources = (): TenantMcpResourceItem[] => [
  {
    resourceID: 'res_orders_mcp',
    name: '订单服务 MCP',
    audience: 'https://orders.example.com/mcp',
    appID: 'app_orders',
    appName: '订单中心',
    ownerTenantID: 't_chenxing',
    resourceKind: 'mcp',
    status: 'enable',
    verificationStatus: 'verified',
    verifiedAt: 1789000000,
    verifiedBy: 'orders.example.com · TXT',
    description: '订单',
    logoURL: '',
    termsURL: '',
    privacyURL: '',
    scopes: [scope('res_orders_mcp', 's_read', 'orders:read'), scope('res_orders_mcp', 's_export', 'orders:export', 'disable')],
    subscriberCount: 3,
    createdAt: 1789000000,
    updatedAt: 1789000000,
  },
  {
    resourceID: 'res_docs_mcp',
    name: '文档协作 MCP',
    audience: 'https://docs.example.com/mcp',
    appID: 'app_kb',
    appName: '知识库',
    ownerTenantID: 't_chenxing',
    resourceKind: 'mcp',
    status: 'disable',
    verificationStatus: 'pending',
    verifiedAt: null,
    verifiedBy: '等待域名控制权验证',
    description: '',
    logoURL: '',
    termsURL: '',
    privacyURL: '',
    scopes: [],
    subscriberCount: 0,
    createdAt: 1789000000,
    updatedAt: 1789000000,
  },
]

const grants = (): OAuthGrantItem[] => [
  {
    grantID: 'g1',
    issuer: 'https://iam.example.com/oidc',
    clientID: 'https://claude.ai/oauth/mcp-client.json',
    clientKind: 'cimd',
    clientName: 'Claude Desktop',
    clientSource: 'claude.ai',
    personID: 'p_linxia',
    personName: '林夏',
    personAccount: 'linxia@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u1',
    resourceID: 'res_orders_mcp',
    resourceName: '订单服务 MCP',
    resourceURI: 'https://orders.example.com/mcp',
    scopes: ['orders:read'],
    status: 'active',
    version: 1,
    grantedAt: 1789000000,
    lastGrantedAt: 1789000000,
    revokedAt: null,
    revokedBy: '',
    lastUsedAt: 1789100000,
    createdAt: 1789000000,
  },
  {
    grantID: 'g2',
    issuer: 'https://iam.example.com/oidc',
    clientID: 'ops_console',
    clientKind: 'registered',
    clientName: '运维控制台',
    clientSource: 'ops.example.com',
    personID: 'p_zhouyan',
    personName: '周衍',
    personAccount: 'zhouyan@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u2',
    resourceID: 'res_billing_mcp',
    resourceName: '计费账单 MCP',
    resourceURI: 'https://billing.example.com/mcp',
    scopes: ['billing:read'],
    status: 'active',
    version: 1,
    grantedAt: 1789000000,
    lastGrantedAt: 1789000000,
    revokedAt: null,
    revokedBy: '',
    lastUsedAt: null,
    createdAt: 1789000000,
  },
  {
    grantID: 'g3',
    issuer: 'https://iam.example.com/oidc',
    clientID: 'https://claude.ai/oauth/mcp-client.json',
    clientKind: 'cimd',
    clientName: 'Claude Desktop',
    clientSource: 'claude.ai',
    personID: 'p_linxia',
    personName: '林夏',
    personAccount: 'linxia@chenxing.example.com',
    tenantID: 't_chenxing',
    tenantName: '晨星科技',
    tenantMemberID: 'u1',
    resourceID: 'res_orders_mcp',
    resourceName: '订单服务 MCP',
    resourceURI: 'https://orders.example.com/mcp',
    scopes: ['orders:read'],
    status: 'revoked',
    version: 2,
    grantedAt: 1789000000,
    lastGrantedAt: 1789000000,
    revokedAt: 1789200000,
    revokedBy: 'user',
    lastUsedAt: null,
    createdAt: 1789000000,
  },
]

const trustDomains = (): OAuthTrustDomainItem[] => [
  {
    trustDomainID: 'td1',
    domain: '*.example.com',
    purpose: 'resource',
    status: 'enable',
    verifiedBy: '平台登记',
    note: '共享域',
    createdAt: 1789000000,
    updatedAt: 1789000000,
  },
  {
    trustDomainID: 'td2',
    domain: 'claude.ai',
    purpose: 'cimd',
    status: 'enable',
    verifiedBy: 'CIMD 手工白名单',
    note: 'CIMD 来源',
    createdAt: 1789000000,
    updatedAt: 1789000000,
  },
]

const quota: OAuthQuotaResp = {
  cimdFetchRatePerMinute: 50,
  cimdMaxDocumentBytes: 5120,
  cimdFetchTimeoutSeconds: 5,
  maxResourcesPerTenant: 200,
  maxScopesPerResource: 32,
}

const auditLogs = (): OAuthAuditLogItem[] => [
  {
    auditLogID: 'a1',
    createdAt: 1789000000,
    actorName: '林夏',
    actorRole: 'user',
    actionType: 'consent',
    target: 'Claude Desktop → 订单服务 MCP',
    tenantName: '晨星科技',
    detail: '同意 orders:read',
  },
  {
    auditLogID: 'a2',
    createdAt: 1789000000,
    actorName: '周衍',
    actorRole: 'tenant_admin',
    actionType: 'deny',
    target: 'Claude Desktop → 计费账单 MCP',
    tenantName: '晨星科技',
    detail: '拒绝 billing:refund',
  },
]

beforeEach(() => {
  Object.values(apiMock).forEach((fn) => fn.mockReset())

  let dir = directory()
  apiMock.getTenantApiResourceDirectory.mockImplementation(async () => ({ list: dir, total: dir.length }))
  apiMock.subscribeTenantApiResource.mockImplementation(async (id: string) => {
    dir = dir.map((d) => (d.resourceID === id ? { ...d, subscribed: true, subscriptionStatus: 'enable' } : d))
  })
  apiMock.unsubscribeTenantApiResource.mockImplementation(async (id: string) => {
    dir = dir.map((d) => (d.resourceID === id ? { ...d, subscribed: false, subscriptionStatus: 'disable' } : d))
  })

  const res = resources()
  apiMock.getTenantMcpResources.mockResolvedValue({ list: res, total: res.length })
  apiMock.getMcpBindableApps.mockResolvedValue({ list: [{ appID: 'app_orders', name: '订单中心' }] })
  apiMock.getTenantMcpResourceScopes.mockImplementation(async (id: string) => {
    const scopes = res.find((r) => r.resourceID === id)?.scopes ?? []
    return { list: scopes, total: scopes.length }
  })
  apiMock.updateTenantMcpResourceStatus.mockResolvedValue(undefined)
  apiMock.deleteTenantMcpResource.mockResolvedValue(undefined)
  apiMock.createTenantMcpResource.mockResolvedValue({ resourceID: 'res_new' })
  apiMock.updateTenantMcpResource.mockResolvedValue(undefined)
  apiMock.createTenantMcpResourceScope.mockResolvedValue({ scopeID: 's_new' })
  apiMock.updateTenantMcpResourceScope.mockResolvedValue(undefined)
  apiMock.deleteTenantMcpResourceScope.mockResolvedValue(undefined)

  let gs = grants()
  apiMock.getTenantOAuthGrants.mockImplementation(async () => ({ list: gs, total: gs.length }))
  apiMock.revokeTenantOAuthGrant.mockImplementation(async (id: string) => {
    gs = gs.map((g) => (g.grantID === id ? { ...g, status: 'revoked', revokedBy: 'tenant', revokedAt: 1789300000 } : g))
    return { revokedGrants: 1, revokedRefreshTokens: 1 }
  })
  apiMock.revokeTenantOAuthGrantsByResource.mockImplementation(async (resourceID: string) => {
    const hit = gs.filter((g) => g.resourceID === resourceID && g.status === 'active')
    gs = gs.map((g) => (hit.some((h) => h.grantID === g.grantID) ? { ...g, status: 'revoked', revokedBy: 'tenant' } : g))
    return { revokedGrants: hit.length, revokedRefreshTokens: hit.length * 2 }
  })

  apiMock.getOAuthTrustDomains.mockResolvedValue({ list: trustDomains(), total: 2 })
  apiMock.createOAuthTrustDomain.mockResolvedValue({ trustDomainID: 'td_new' })
  apiMock.updateOAuthTrustDomain.mockResolvedValue(undefined)
  apiMock.updateOAuthTrustDomainStatus.mockResolvedValue(undefined)
  apiMock.getOAuthQuota.mockResolvedValue(quota)
  apiMock.getOAuthAuditLogs.mockResolvedValue({ list: auditLogs(), total: 2 })
  apiMock.revokePlatformOAuthGrants.mockResolvedValue({ revokedGrants: 4, revokedRefreshTokens: 8 })
})

describe('租户台 · 资源目录（/mcp/catalog）', () => {
  it('展示目录与订阅状态；订阅后调用真实 API 并刷新状态', async () => {
    renderWithApp(<TenantMcpCatalogPage />)

    expect(await screen.findByText('HR 员工服务 MCP')).toBeTruthy()
    expect(screen.getByText('目录 ≠ 自有资源')).toBeTruthy()
    expect(screen.getByText(/服务账号的授权在 服务账号 → 资源权限，不走用户同意/)).toBeTruthy()
    const hrRow = screen.getByText('HR 员工服务 MCP').closest('tr') as HTMLElement
    expect(within(hrRow).getByText('已订阅')).toBeTruthy()

    const analyticsRow = screen.getByText('数据分析平台 MCP').closest('tr') as HTMLElement
    fireEvent.click(within(analyticsRow).getByRole('button', { name: /订阅使用/ }))

    await waitFor(() => expect(apiMock.subscribeTenantApiResource).toHaveBeenCalledWith('dir_analytics_mcp'))
    await waitFor(() => {
      const refreshed = screen.getByText('数据分析平台 MCP').closest('tr') as HTMLElement
      expect(within(refreshed).getByText('已订阅')).toBeTruthy()
    })
  })
})

describe('租户台 · 自有资源（/mcp/resources）', () => {
  it('展示资源与验证状态，并打开 scope 抽屉（调用 GET .../scopes）', async () => {
    renderWithApp(<TenantMcpResourcesPage />)

    expect(await screen.findByText('订单服务 MCP')).toBeTruthy()
    expect(screen.getByText('文档协作 MCP')).toBeTruthy()
    expect(screen.getByText(/服务账号的授权在 服务账号 → 资源权限，不走用户同意/)).toBeTruthy()
    const docsRow = screen.getByText('文档协作 MCP').closest('tr') as HTMLElement
    expect(within(docsRow).getByText('待验证')).toBeTruthy()

    const ordersRow = screen.getByText('订单服务 MCP').closest('tr') as HTMLElement
    fireEvent.click(within(ordersRow).getByRole('button', { name: /scope/i }))

    expect(await screen.findByText('订单服务 MCP · scope 管理')).toBeTruthy()
    expect(await screen.findByText('orders:read')).toBeTruthy()
    expect(apiMock.getTenantMcpResourceScopes).toHaveBeenCalledWith('res_orders_mcp')
    expect(screen.getByText('scope 是资源权限的唯一白名单')).toBeTruthy()
    expect(screen.getByText('orders:export')).toBeTruthy()
  })
})

describe('租户台 · 授权记录（/mcp/grants）', () => {
  it('展示授权记录（含已撤销）与筛选；按资源撤销弹窗可提交并刷新', async () => {
    renderWithApp(<TenantMcpGrantsPage />)

    expect(await screen.findByText('授权记录')).toBeTruthy()
    expect(screen.getByText(/本页仅显示用户委托（OAuth 授权码）；服务账号授权在 服务账号 → 资源权限/)).toBeTruthy()
    await waitFor(() => expect(screen.getAllByText('周衍').length).toBeGreaterThan(0))
    expect(screen.getAllByText('已撤销').length).toBeGreaterThan(0)
    expect(apiMock.getTenantOAuthGrants).toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: /按资源撤销/ }))
    expect(await screen.findByText('按资源撤销本租户授权')).toBeTruthy()

    // 选择资源 → 确认撤销 → 调 revokeTenantOAuthGrantsByResource 并重拉列表
    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.mouseDown(within(modal).getByRole('combobox'))
    fireEvent.click(await screen.findByText('订单服务 MCP', { selector: '.ant-select-item-option-content' }))
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() => expect(apiMock.revokeTenantOAuthGrantsByResource).toHaveBeenCalledWith('res_orders_mcp'))
    await waitFor(() => {
      const cells = screen.getAllByText('订单服务 MCP').filter((c) => !!c.closest('tr'))
      expect(cells.length).toBeGreaterThan(0)
      // 该资源下全部生效中授权（g1）已变为已撤销；已撤销的 g3 本来也是已撤销
      cells.forEach((c) => expect(c.closest('tr')?.textContent ?? '').toContain('已撤销'))
    })
  })
})

describe('平台台 · 授权治理', () => {
  it('信任域：展示域/用途/状态', async () => {
    renderWithApp(<PlatformOAuthTrustDomainPage />)

    expect(await screen.findByText('*.example.com')).toBeTruthy()
    expect(screen.getByText('claude.ai')).toBeTruthy()
    expect(screen.getAllByText('CIMD 来源').length).toBeGreaterThan(0)
    expect(screen.getByText('CIMD 元数据只能声明自己，不能自行授予资源')).toBeTruthy()
  })

  it('配额：展示来自 GET /platform/oauth-quota 的数值', async () => {
    renderWithApp(<PlatformOAuthQuotaPage />)

    expect(await screen.findByText('CIMD 抓取速率')).toBeTruthy()
    expect(screen.getByText('50 次 / 分钟 · 每 host')).toBeTruthy()
    expect(screen.getByText('5 KB（解压后）')).toBeTruthy()
    expect(screen.getByText('5 秒')).toBeTruthy()
    expect(screen.getByText('200')).toBeTruthy()
    expect(screen.getByText('32')).toBeTruthy()
    expect(apiMock.getOAuthQuota).toHaveBeenCalled()
  })

  it('授权审计：展示记录与动作筛选', async () => {
    renderWithApp(<PlatformOAuthAuditPage />)

    expect(await screen.findByText('授权审计')).toBeTruthy()
    expect(await screen.findByText('Claude Desktop → 订单服务 MCP')).toBeTruthy()
    expect(screen.getAllByText('同意').length).toBeGreaterThan(0)
    expect(apiMock.getOAuthAuditLogs).toHaveBeenCalled()
  })

  it('兜底撤销：空条件内联校验；填写租户后提交并展示命中计数', async () => {
    renderWithApp(<PlatformOAuthRevokePage />)

    expect(await screen.findByText('兜底撤销')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /执行兜底撤销/ }))
    expect(await screen.findByText('请至少填写一个条件')).toBeTruthy()
    expect(screen.getByText(/至少填写一个撤销条件/)).toBeTruthy()
    expect(apiMock.revokePlatformOAuthGrants).not.toHaveBeenCalled()

    fireEvent.change(screen.getByLabelText('租户 ID'), { target: { value: 't_chenxing' } })
    fireEvent.click(screen.getByRole('button', { name: /执行兜底撤销/ }))

    await waitFor(() => expect(apiMock.revokePlatformOAuthGrants).toHaveBeenCalledWith({ tenantID: 't_chenxing' }))
    expect(await screen.findByText('已提交兜底撤销')).toBeTruthy()
    const alert = screen.getByText('已提交兜底撤销').closest('.ant-alert') as HTMLElement
    expect(alert.textContent).toContain('4')
    expect(alert.textContent).toContain('8')
  })
})
