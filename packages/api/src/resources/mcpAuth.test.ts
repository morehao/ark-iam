import { beforeEach, describe, expect, it, vi } from 'vitest'
import type {
  OAuthGrantDetail,
  OAuthGrantItem,
  OAuthTrustDomainItem,
  PageListResp,
  TenantApiResourceDirectoryItem,
  TenantMcpResourceItem,
} from '@ark-iam/types'

const reqMock = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  put: vi.fn(),
  patch: vi.fn(),
  delete: vi.fn(),
}))

vi.mock('../request', () => ({ default: reqMock }))

const api = await import('./mcpAuth')
const { MCP_AUTH_API_ENDPOINTS } = api

beforeEach(() => {
  Object.values(reqMock).forEach((fn) => fn.mockReset())
})

describe('MCP 管理 API · 端点与请求体（真实 request 客户端）', () => {
  it('个人中心：列表/详情/撤销走 /auth/me/oauth-grants*，params 原样透传', async () => {
    const list: PageListResp<OAuthGrantItem> = { list: [], total: 0 }
    reqMock.get.mockResolvedValueOnce(list)

    const resp = await api.getMyOAuthGrants({ status: 'active', tenantID: 't1', resourceID: 'r1', keyword: 'k' })
    expect(resp).toBe(list)
    expect(reqMock.get).toHaveBeenCalledWith(MCP_AUTH_API_ENDPOINTS.myGrants, {
      params: { status: 'active', tenantID: 't1', resourceID: 'r1', keyword: 'k' },
    })

    reqMock.get.mockResolvedValueOnce({ grantID: 'g1' } as OAuthGrantDetail)
    await api.getMyOAuthGrantDetail('g1')
    expect(reqMock.get).toHaveBeenLastCalledWith('/auth/me/oauth-grants/g1')

    reqMock.post.mockResolvedValueOnce({ revokedGrants: 1, revokedRefreshTokens: 2 })
    const revokeResp = await api.revokeMyOAuthGrant('g1')
    expect(reqMock.post).toHaveBeenCalledWith('/auth/me/oauth-grants/g1/revoke')
    expect(revokeResp).toEqual({ revokedGrants: 1, revokedRefreshTokens: 2 })
  })

  it('租户授权记录：列表/详情/按条撤销/按资源撤销（body 仅 resourceID）', async () => {
    await api.getTenantOAuthGrants({ status: 'revoked', keyword: 'lin' })
    expect(reqMock.get).toHaveBeenCalledWith('/tenant/oauth-grants', {
      params: { status: 'revoked', keyword: 'lin' },
    })

    await api.getTenantOAuthGrantDetail('g2')
    expect(reqMock.get).toHaveBeenLastCalledWith('/tenant/oauth-grants/g2')

    await api.revokeTenantOAuthGrant('g2')
    expect(reqMock.post).toHaveBeenCalledWith('/tenant/oauth-grants/g2/revoke')

    reqMock.post.mockResolvedValueOnce({ revokedGrants: 3, revokedRefreshTokens: 6 })
    const resp = await api.revokeTenantOAuthGrantsByResource('res1')
    expect(reqMock.post).toHaveBeenLastCalledWith('/tenant/oauth-grants/revoke-by-resource', { resourceID: 'res1' })
    expect(resp).toEqual({ revokedGrants: 3, revokedRefreshTokens: 6 })
  })

  it('租户资源目录：空分页取全部；订阅 POST {resourceID}；取消订阅 DELETE 路径参数', async () => {
    const dir: PageListResp<TenantApiResourceDirectoryItem> = { list: [], total: 0 }
    reqMock.get.mockResolvedValueOnce(dir)
    expect(await api.getTenantApiResourceDirectory()).toBe(dir)
    expect(reqMock.get).toHaveBeenCalledWith('/tenant/api-resource-subscriptions', { params: undefined })

    await api.subscribeTenantApiResource('dir_1')
    expect(reqMock.post).toHaveBeenCalledWith('/tenant/api-resource-subscriptions', { resourceID: 'dir_1' })

    await api.unsubscribeTenantApiResource('dir_1')
    expect(reqMock.delete).toHaveBeenCalledWith('/tenant/api-resource-subscriptions/dir_1')
  })

  it('租户自有资源：列表/创建/更新（ID 只走 path）/状态/删除', async () => {
    const resources: PageListResp<TenantMcpResourceItem> = { list: [], total: 0 }
    reqMock.get.mockResolvedValueOnce(resources)
    expect(await api.getTenantMcpResources()).toBe(resources)
    expect(reqMock.get).toHaveBeenCalledWith('/tenant/mcp-resources', { params: undefined })

    reqMock.post.mockResolvedValueOnce({ resourceID: 'res_new' })
    expect(
      await api.createTenantMcpResource({ name: '资源', audience: 'https://x.example.com/mcp', appID: 'app1' }),
    ).toEqual({ resourceID: 'res_new' })
    expect(reqMock.post).toHaveBeenCalledWith('/tenant/mcp-resources', {
      name: '资源',
      audience: 'https://x.example.com/mcp',
      appID: 'app1',
    })

    await api.updateTenantMcpResource({
      resourceID: 'res1',
      name: '改名',
      description: '说明',
      logoURL: 'https://x/logo.svg',
      termsURL: '',
      privacyURL: '',
    })
    expect(reqMock.put).toHaveBeenCalledWith('/tenant/mcp-resources/res1', {
      name: '改名',
      description: '说明',
      logoURL: 'https://x/logo.svg',
      termsURL: '',
      privacyURL: '',
    })

    await api.updateTenantMcpResourceStatus({ resourceID: 'res1', status: 'disable' })
    expect(reqMock.patch).toHaveBeenCalledWith('/tenant/mcp-resources/res1/status', { status: 'disable' })

    await api.deleteTenantMcpResource('res1')
    expect(reqMock.delete).toHaveBeenCalledWith('/tenant/mcp-resources/res1')
  })

  it('租户 scope：列表/创建/编辑（ID 只走 path）/删除', async () => {
    reqMock.get.mockResolvedValueOnce({ list: [], total: 0 })
    await api.getTenantMcpResourceScopes('res1')
    expect(reqMock.get).toHaveBeenCalledWith('/tenant/mcp-resources/res1/scopes')

    reqMock.post.mockResolvedValueOnce({ scopeID: 's_new' })
    await api.createTenantMcpResourceScope({ resourceID: 'res1', code: 'orders:read', name: '读订单', description: '' })
    expect(reqMock.post).toHaveBeenCalledWith('/tenant/mcp-resources/res1/scopes', {
      code: 'orders:read',
      name: '读订单',
      description: '',
    })

    await api.updateTenantMcpResourceScope({
      resourceID: 'res1',
      scopeID: 's1',
      name: '读订单v2',
      description: '',
      status: 'disable',
    })
    expect(reqMock.put).toHaveBeenCalledWith('/tenant/mcp-resources/res1/scopes/s1', {
      name: '读订单v2',
      description: '',
      status: 'disable',
    })

    await api.deleteTenantMcpResourceScope('res1', 's1')
    expect(reqMock.delete).toHaveBeenCalledWith('/tenant/mcp-resources/res1/scopes/s1')
  })

  it('getMcpBindableApps 复用 GET /tenant/applications/owned 并映射 {appID,name}（过滤无 appID 行）', async () => {
    reqMock.get.mockResolvedValueOnce({
      list: [
        { appID: 'app1', code: 'app_one', name: '应用一' },
        { appID: '', code: 'bad', name: '无 ID' },
        { appID: 'app2', code: 'app_two', name: '应用二' },
      ],
    })
    expect(await api.getMcpBindableApps()).toEqual({
      list: [
        { appID: 'app1', name: '应用一' },
        { appID: 'app2', name: '应用二' },
      ],
    })
    expect(reqMock.get).toHaveBeenCalledWith('/tenant/applications/owned')
  })

  it('平台信任域：列表/创建/编辑（保留 verifiedBy，ID 只走 path）/启停', async () => {
    const domains: PageListResp<OAuthTrustDomainItem> = { list: [], total: 0 }
    reqMock.get.mockResolvedValueOnce(domains)
    expect(await api.getOAuthTrustDomains()).toBe(domains)

    reqMock.post.mockResolvedValueOnce({ trustDomainID: 'td_new' })
    await api.createOAuthTrustDomain({ domain: '*.example.com', purpose: 'resource', note: 'n' })
    expect(reqMock.post).toHaveBeenCalledWith('/platform/oauth-trust-domains', {
      domain: '*.example.com',
      purpose: 'resource',
      note: 'n',
    })

    await api.updateOAuthTrustDomain({
      trustDomainID: 'td1',
      domain: '*.example.com',
      purpose: 'resource',
      verifiedBy: '平台登记',
      note: '新说明',
    })
    expect(reqMock.put).toHaveBeenCalledWith('/platform/oauth-trust-domains/td1', {
      domain: '*.example.com',
      purpose: 'resource',
      verifiedBy: '平台登记',
      note: '新说明',
    })

    await api.updateOAuthTrustDomainStatus({ trustDomainID: 'td1', status: 'disable' })
    expect(reqMock.patch).toHaveBeenCalledWith('/platform/oauth-trust-domains/td1/status', { status: 'disable' })
  })

  it('平台配额 / 审计 / 兜底撤销 / CIMD 策略', async () => {
    reqMock.get.mockResolvedValueOnce({ cimdFetchRatePerMinute: 50 })
    await api.getOAuthQuota()
    expect(reqMock.get).toHaveBeenCalledWith('/platform/oauth-quota')

    await api.getOAuthAuditLogs({ actionType: 'deny', keyword: 'lin' })
    expect(reqMock.get).toHaveBeenLastCalledWith('/platform/oauth-audit-logs', {
      params: { actionType: 'deny', keyword: 'lin' },
    })

    reqMock.post.mockResolvedValueOnce({ revokedGrants: 2, revokedRefreshTokens: 4 })
    expect(await api.revokePlatformOAuthGrants({ tenantID: 't1', clientID: 'c1' })).toEqual({
      revokedGrants: 2,
      revokedRefreshTokens: 4,
    })
    expect(reqMock.post).toHaveBeenCalledWith('/platform/oauth-grants/revoke', { tenantID: 't1', clientID: 'c1' })

    await api.getOAuthCimdPolicies({ keyword: 'chat' })
    expect(reqMock.get).toHaveBeenLastCalledWith('/platform/oauth-cimd-policies', { params: { keyword: 'chat' } })

    reqMock.post.mockResolvedValueOnce({ policyID: 'p_new' })
    await api.createOAuthCimdPolicy({ clientID: 'https://x/client.json', applicationClientID: 'ac1' })
    expect(reqMock.post).toHaveBeenLastCalledWith('/platform/oauth-cimd-policies', {
      clientID: 'https://x/client.json',
      applicationClientID: 'ac1',
    })

    await api.updateOAuthCimdPolicyStatus({ policyID: 'p1', status: 'disable' })
    expect(reqMock.patch).toHaveBeenLastCalledWith('/platform/oauth-cimd-policies/p1/status', { status: 'disable' })

    await api.deleteOAuthCimdPolicy('p1')
    expect(reqMock.delete).toHaveBeenLastCalledWith('/platform/oauth-cimd-policies/p1')
  })

  it('平台 API 资源 scope：列表/创建/编辑/删除（apiResourceID 只走 path）', async () => {
    reqMock.get.mockResolvedValueOnce({ list: [], total: 0 })
    await api.getPlatformApiResourceScopes('res1')
    expect(reqMock.get).toHaveBeenCalledWith('/platform/api-resources/res1/scopes')

    reqMock.post.mockResolvedValueOnce({ scopeID: 's1' })
    await api.createPlatformApiResourceScope({ resourceID: 'res1', code: 'c', name: 'n', description: '' })
    expect(reqMock.post).toHaveBeenCalledWith('/platform/api-resources/res1/scopes', {
      code: 'c',
      name: 'n',
      description: '',
    })

    await api.updatePlatformApiResourceScope({
      resourceID: 'res1',
      scopeID: 's1',
      name: 'n2',
      description: 'd',
      status: 'enable',
    })
    expect(reqMock.put).toHaveBeenCalledWith('/platform/api-resources/res1/scopes/s1', {
      name: 'n2',
      description: 'd',
      status: 'enable',
    })

    await api.deletePlatformApiResourceScope('res1', 's1')
    expect(reqMock.delete).toHaveBeenCalledWith('/platform/api-resources/res1/scopes/s1')
  })
})
