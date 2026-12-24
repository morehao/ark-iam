import { beforeEach, describe, expect, it } from 'vitest'
import {
  createTenantMcpResource,
  createTenantMcpResourceScope,
  deleteTenantMcpResource,
  getMyOAuthGrants,
  getOAuthAuditLogs,
  getOAuthQuota,
  getOAuthTrustDomains,
  getPlatformApiResourceScopes,
  getTenantApiResourceDirectory,
  getTenantMcpResources,
  getTenantMcpResourceScopes,
  getTenantOAuthGrants,
  revokeMyOAuthGrant,
  revokePlatformOAuthGrants,
  revokeTenantOAuthGrantsByResource,
  subscribeTenantApiResource,
  updateTenantMcpResourceScope,
  updateTenantMcpResourceStatus,
} from './mcpAuth'
import { resetMcpMockStore } from './mcpAuth.mock'

/**
 * T5 mock 数据源的行为测试（仅 mock 阶段；T15 接真实 API 后这些用例随 mock 一起移除）。
 * 重点锁住页面依赖的交互语义：撤销、按资源撤销、多租户隔离、停用联动、订阅。
 */
beforeEach(() => {
  resetMcpMockStore()
})

describe('T5 mock · 授权记录', () => {
  it('我的授权只返回当前自然人（跨租户）；租户授权记录只返回当前租户', async () => {
    const mine = await getMyOAuthGrants()
    expect(mine.total).toBe(6)
    expect(mine.list.every((g) => g.personID === 'p_linxia')).toBe(true)
    // 同一资源（订单服务 MCP）在晨星科技 / 星河物流各有一份独立授权
    expect(new Set(mine.list.map((g) => g.tenantName))).toEqual(new Set(['晨星科技', '星河物流']))

    const tenant = await getTenantOAuthGrants()
    expect(tenant.total).toBe(7)
    expect(tenant.list.every((g) => g.tenantID === 't_chenxing')).toBe(true)
    expect(tenant.list.some((g) => g.tenantName === '星河物流')).toBe(false)
  })

  it('撤销我的授权：status=revoked、revokedBy=user、version+1，且不影响其他租户的同一资源授权', async () => {
    await revokeMyOAuthGrant('g_01')
    const mine = await getMyOAuthGrants()
    const g1 = mine.list.find((g) => g.grantID === 'g_01')!
    expect(g1.status).toBe('revoked')
    expect(g1.revokedBy).toBe('user')
    expect(g1.version).toBe(2)
    // 星河物流的同一资源授权（g_04）保持 active
    expect(mine.list.find((g) => g.grantID === 'g_04')?.status).toBe('active')
  })

  it('按资源撤销：只撤销当前租户资源的生效中授权，返回计数', async () => {
    const resp = await revokeTenantOAuthGrantsByResource('res_orders_mcp')
    expect(resp.revokedGrants).toBe(2) // 晨星科技 g_01 / g_05（g_06 已撤销）
    expect(resp.revokedRefreshTokens).toBe(4)
    const tenant = await getTenantOAuthGrants()
    expect(tenant.list.filter((g) => g.resourceID === 'res_orders_mcp' && g.status === 'active')).toHaveLength(0)
    const mine = await getMyOAuthGrants()
    expect(mine.list.find((g) => g.grantID === 'g_04')?.status).toBe('active') // 星河物流不受影响
  })

  it('平台兜底撤销：至少一个条件，否则拒绝；命中后 revokedBy=platform', async () => {
    await expect(revokePlatformOAuthGrants({})).rejects.toThrow(/至少填写一个撤销条件/)
    const resp = await revokePlatformOAuthGrants({ clientID: 'ide_assistant' })
    expect(resp.revokedGrants).toBe(1) // g_03（g_08 已撤销）
    const mine = await getMyOAuthGrants()
    expect(mine.list.find((g) => g.grantID === 'g_03')?.revokedBy).toBe('platform')
  })
})

describe('T5 mock · 租户自有资源与 scope', () => {
  it('资源列表 / scope 列表；停用 scope 会同步收缩已有同意的 scopes', async () => {
    const list = await getTenantMcpResources()
    expect(list.total).toBe(5)
    const scopes = await getTenantMcpResourceScopes('res_orders_mcp')
    expect(scopes.list.map((s) => s.code)).toEqual(['orders:read', 'orders:write', 'orders:export'])

    const read = scopes.list.find((s) => s.code === 'orders:read')!
    await updateTenantMcpResourceScope({
      resourceID: 'res_orders_mcp',
      scopeID: read.scopeID,
      name: read.name,
      description: read.description,
      status: 'disable',
    })
    const mine = await getMyOAuthGrants()
    expect(mine.list.find((g) => g.grantID === 'g_01')?.scopes).not.toContain('orders:read')
  })

  it('新增 scope 后 code 唯一；停用资源会把生效中授权标记为 resource 撤销', async () => {
    await expect(
      createTenantMcpResourceScope({ resourceID: 'res_orders_mcp', code: 'orders:read', name: '重复', description: '' }),
    ).rejects.toThrow(/已存在/)
    const created = await createTenantMcpResourceScope({
      resourceID: 'res_orders_mcp',
      code: 'orders:approve',
      name: '审批订单',
      description: '',
    })
    expect(created.scopeID).toBeTruthy()
    expect((await getTenantMcpResourceScopes('res_orders_mcp')).total).toBe(4)

    await updateTenantMcpResourceStatus({ resourceID: 'res_orders_mcp', status: 'disable' })
    const tenant = await getTenantOAuthGrants()
    const revoked = tenant.list.filter((g) => g.resourceID === 'res_orders_mcp' && g.revokedBy === 'resource')
    expect(revoked.length).toBeGreaterThan(0)
    expect(tenant.list.filter((g) => g.resourceID === 'res_orders_mcp' && g.status === 'active')).toHaveLength(0)
  })

  it('登记资源后为待验证 + 停用，并校验 audience 唯一；删除资源会撤销其生效中授权', async () => {
    await expect(
      createTenantMcpResource({ name: '重复', audience: 'https://orders.example.com/mcp', appID: 'app_orders' }),
    ).rejects.toThrow(/audience 已存在/)

    const created = await createTenantMcpResource({
      name: '新资源 MCP',
      audience: 'https://new.example.com/mcp',
      appID: 'app_orders',
    })
    const list = await getTenantMcpResources()
    const item = list.list.find((r) => r.resourceID === created.resourceID)!
    expect(item.verificationStatus).toBe('pending')
    expect(item.status).toBe('disable')

    await deleteTenantMcpResource('res_orders_mcp')
    const tenant = await getTenantOAuthGrants()
    expect(tenant.list.some((g) => g.resourceID === 'res_orders_mcp' && g.status === 'active')).toBe(false)
  })
})

describe('T5 mock · 租户资源目录与平台治理', () => {
  it('订阅 / 取消订阅改变订阅状态与订阅数', async () => {
    let dir = await getTenantApiResourceDirectory()
    const analytics = dir.list.find((d) => d.resourceID === 'dir_analytics_mcp')!
    expect(analytics.subscribed).toBe(false)

    await subscribeTenantApiResource('dir_analytics_mcp')
    dir = await getTenantApiResourceDirectory()
    const after = dir.list.find((d) => d.resourceID === 'dir_analytics_mcp')!
    expect(after.subscribed).toBe(true)
    expect(after.subscriberCount).toBe(analytics.subscriberCount + 1)
  })

  it('信任域 / 配额 / 审计 / 平台 API 资源 scope mock 可读', async () => {
    const domains = await getOAuthTrustDomains()
    expect(domains.total).toBe(4)
    const quota = await getOAuthQuota()
    expect(quota.maxScopesPerResource).toBe(32)
    const audit = await getOAuthAuditLogs({ actionType: 'deny' })
    expect(audit.total).toBe(2)
    expect(audit.list.every((a) => a.actionType === 'deny')).toBe(true)
    expect((await getPlatformApiResourceScopes('res-x')).total).toBe(0)
  })
})
