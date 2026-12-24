import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App as AntdApp } from 'antd'
import TenantMcpCatalogPage from '../pages/tenant/mcpCatalog'
import TenantMcpResourcesPage from '../pages/tenant/mcpResource'
import TenantMcpGrantsPage from '../pages/tenant/mcpGrant'
import PlatformOAuthTrustDomainPage from '../pages/platform/oauthTrustDomain'
import PlatformOAuthQuotaPage from '../pages/platform/oauthQuota'
import PlatformOAuthAuditPage from '../pages/platform/oauthAudit'
import PlatformOAuthRevokePage from '../pages/platform/oauthRevoke'
import { resetMcpMockStore } from '../../../api/src/resources/mcpAuth.mock'

function renderWithApp(node: ReactNode) {
  return render(<AntdApp>{node}</AntdApp>)
}

beforeEach(() => {
  resetMcpMockStore()
})

describe('租户台 · 资源目录（/mcp/catalog）', () => {
  it('展示目录、订阅状态与提示；订阅后状态即时变化', async () => {
    renderWithApp(<TenantMcpCatalogPage />)

    expect(await screen.findByText('HR 员工服务 MCP')).toBeTruthy()
    expect(screen.getByText('目录 ≠ 自有资源')).toBeTruthy()
    // HR 已订阅 → 行内「已订阅」；数据分析未订阅 → 有「订阅使用」按钮
    const hrRow = screen.getByText('HR 员工服务 MCP').closest('tr') as HTMLElement
    expect(within(hrRow).getByText('已订阅')).toBeTruthy()

    const analyticsRow = screen.getByText('数据分析平台 MCP').closest('tr') as HTMLElement
    fireEvent.click(within(analyticsRow).getByRole('button', { name: /订阅使用/ }))

    await waitFor(() => {
      const refreshed = screen.getByText('数据分析平台 MCP').closest('tr') as HTMLElement
      expect(within(refreshed).getByText('已订阅')).toBeTruthy()
    })
  })
})

describe('租户台 · 自有资源（/mcp/resources）', () => {
  it('展示自有资源与验证/状态，并打开 scope 管理抽屉', async () => {
    renderWithApp(<TenantMcpResourcesPage />)

    expect(await screen.findByText('订单服务 MCP')).toBeTruthy()
    expect(screen.getByText('文档协作 MCP')).toBeTruthy()
    // 待验证资源展示「待验证」标签
    const docsRow = screen.getByText('文档协作 MCP').closest('tr') as HTMLElement
    expect(within(docsRow).getByText('待验证')).toBeTruthy()

    const ordersRow = screen.getByText('订单服务 MCP').closest('tr') as HTMLElement
    fireEvent.click(within(ordersRow).getByRole('button', { name: /scope/i }))

    expect(await screen.findByText('订单服务 MCP · scope 管理')).toBeTruthy()
    expect(await screen.findByText('orders:read')).toBeTruthy()
    expect(screen.getByText('scope 是资源权限的唯一白名单')).toBeTruthy()
    // 已停用 scope 也存在（orders:export 状态 disable）
    expect(screen.getByText('orders:export')).toBeTruthy()
  })
})

describe('租户台 · 授权记录（/mcp/grants）', () => {
  it('只展示本租户授权（含已撤销），并可打开按资源撤销弹窗', async () => {
    renderWithApp(<TenantMcpGrantsPage />)

    expect(await screen.findByText('授权记录')).toBeTruthy()
    await waitFor(() => expect(screen.getAllByText('周衍').length).toBeGreaterThan(0))
    // 星河物流的授权属于另一个租户，不应出现在本租户记录中
    expect(screen.queryByText('星河物流')).toBeNull()
    expect(screen.getAllByText('已撤销').length).toBeGreaterThan(0)

    fireEvent.click(screen.getByRole('button', { name: /按资源撤销/ }))
    expect(await screen.findByText('按资源撤销本租户授权')).toBeTruthy()
    expect(screen.getByText(/该资源在本租户下的全部生效中授权将被撤销/)).toBeTruthy()
  })
})

describe('平台台 · 信任域（/mcp/trust）', () => {
  it('展示信任域、用途与启用状态', async () => {
    renderWithApp(<PlatformOAuthTrustDomainPage />)

    expect(await screen.findByText('*.example.com')).toBeTruthy()
    expect(screen.getByText('claude.ai')).toBeTruthy()
    expect(screen.getByText('CIMD 元数据只能声明自己，不能自行授予资源')).toBeTruthy()

    const lanRow = screen.getByText('*.internal.lan').closest('tr') as HTMLElement
    expect(within(lanRow).getByRole('switch')).toHaveAttribute('aria-checked', 'false')
  })
})

describe('平台台 · 配额（/mcp/quota）', () => {
  it('展示 CIMD 抓取约束与资源/scope 上限（数值来自 API，不在页面写死）', async () => {
    renderWithApp(<PlatformOAuthQuotaPage />)

    expect(await screen.findByText('CIMD 抓取速率')).toBeTruthy()
    expect(screen.getByText('50 次 / 分钟 · 每 host')).toBeTruthy()
    expect(screen.getByText('5 KB（解压后）')).toBeTruthy()
    expect(screen.getByText('5 秒')).toBeTruthy()
    expect(screen.getByText('200')).toBeTruthy()
    expect(screen.getByText('32')).toBeTruthy()
  })
})

describe('平台台 · 授权审计（/mcp/audit）', () => {
  it('展示审计记录与动作筛选，不含原始凭证提示', async () => {
    renderWithApp(<PlatformOAuthAuditPage />)

    expect(await screen.findByText('授权审计')).toBeTruthy()
    expect((await screen.findAllByText('Claude Desktop → 订单服务 MCP')).length).toBeGreaterThan(0)
    expect(screen.getAllByText('同意').length).toBeGreaterThan(0)
    expect(screen.getByText(/审计只记录动作与对象摘要，禁止记录原始凭证/)).toBeTruthy()
  })
})

describe('平台台 · 兜底撤销（/mcp/revoke）', () => {
  it('未填条件时不提交；填写条件后提交并展示命中计数', async () => {
    renderWithApp(<PlatformOAuthRevokePage />)

    expect(await screen.findByText('兜底撤销')).toBeTruthy()
    // 空条件提交：只给出内联校验提示，不调用 API、不显示成功态
    fireEvent.click(screen.getByRole('button', { name: /执行兜底撤销/ }))
    expect(await screen.findByText('请至少填写一个条件')).toBeTruthy()
    expect(screen.getByText(/至少填写一个撤销条件/)).toBeTruthy()
    expect(screen.queryByText('已提交兜底撤销')).toBeNull()

    fireEvent.change(screen.getByLabelText('租户 ID'), { target: { value: 't_chenxing' } })
    fireEvent.click(screen.getByRole('button', { name: /执行兜底撤销/ }))

    expect(await screen.findByText('已提交兜底撤销')).toBeTruthy()
    const alert = screen.getByText('已提交兜底撤销').closest('.ant-alert') as HTMLElement
    // 晨星科技种子中生效中授权 4 条（g_01/g_02/g_03/g_05）→ 撤销 4 条、刷新令牌 8 个
    expect(alert.textContent).toContain('4')
    expect(alert.textContent).toContain('8')
  })
})
