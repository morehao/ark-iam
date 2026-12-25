import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { App as AntdApp } from 'antd'
import type { TenantServiceAccountScopeItem } from '@ark-iam/types'

const mockGetMachineUserScopes = vi.fn()
const mockUpdateMachineUserScopes = vi.fn()

vi.mock('@ark-iam/api', () => ({
  getMachineUserScopes: (...args: unknown[]) => mockGetMachineUserScopes(...args),
  updateMachineUserScopes: (...args: unknown[]) => mockUpdateMachineUserScopes(...args),
}))

const ServiceAccountScopesTab = (await import('./ServiceAccountScopesTab')).default

const scopeItems: TenantServiceAccountScopeItem[] = [
  {
    resourceID: 'res-orders-mcp',
    name: '订单 MCP 资源',
    audience: 'https://mcp.orders.example.com/mcp',
    appID: 'app-orders',
    appName: '订单中心',
    scopes: ['orders:read'],
    resourceKind: 'mcp',
    verificationStatus: 'verified',
    scopeCatalog: [
      { code: 'orders:read', name: '读取订单', description: '查看订单列表与订单明细', status: 'enable' },
      { code: 'orders:write', name: '写入订单', description: '创建与修改订单', status: 'enable' },
      { code: 'orders:legacy', name: '旧版访问', description: '已停用的旧权限', status: 'disable' },
    ],
  },
  {
    resourceID: 'res-stock-mcp',
    name: '库存 MCP 资源',
    audience: 'https://mcp.stock.example.com/mcp',
    appID: 'app-stock',
    appName: '库存中心',
    scopes: [],
    resourceKind: 'mcp',
    verificationStatus: 'pending',
    scopeCatalog: [{ code: 'stock:read', name: '读取库存', description: '查询库存与仓位', status: 'enable' }],
  },
  {
    resourceID: 'res-rpapi',
    name: '只读目录 API',
    audience: 'rpapi',
    appID: '',
    appName: '',
    scopes: [],
    resourceKind: 'api',
    verificationStatus: 'verified',
    scopeCatalog: [],
  },
]

function renderTab(roles: { appID: string }[] = []) {
  return render(
    <AntdApp>
      <ServiceAccountScopesTab machineUserID="mu-1" roles={roles as never[]} />
    </AntdApp>,
  )
}

beforeEach(() => {
  mockGetMachineUserScopes.mockReset().mockResolvedValue(scopeItems)
  mockUpdateMachineUserScopes.mockReset().mockResolvedValue(null)
})

describe('服务账号 · 资源权限 Tab（resourceKind / verificationStatus / scopeCatalog）', () => {
  it('MCP 资源展示 资源种类 Tag + 已验证 Tag + scope 目录勾选（停用灰出），且没有手输框', async () => {
    renderTab()

    expect(await screen.findByText('订单 MCP 资源')).toBeInTheDocument()
    expect(screen.getAllByText('MCP 资源').length).toBeGreaterThan(0)
    expect(screen.getAllByText('已验证').length).toBeGreaterThan(0)
    // scope 目录：启用项可选，带展示名；停用项标「停用」且 disabled
    expect(screen.getByText('读取订单')).toBeInTheDocument()
    expect(screen.getByText('写入订单')).toBeInTheDocument()
    expect(screen.getByText('停用')).toBeInTheDocument()
    expect(
      screen.getAllByText((_content, el) => el?.tagName === 'SPAN' && (el.textContent ?? '').includes('scope 目录 2 个启用')).length,
    ).toBeGreaterThan(0)
    // MCP 资源没有手输框（全页只有 API 资源 rpapi 一个手输框）
    expect(screen.getAllByPlaceholderText('新增 scope，回车添加（如 orders.read）')).toHaveLength(1)
    expect(screen.getByText(/选项来自该资源的启用 scope 目录/)).toBeInTheDocument()
  })

  it('MCP 资源按 scopeCatalog 勾选后保存 = PUT 全量替换 grants', async () => {
    renderTab()

    const writeCheckbox = (await screen.findByText('orders:write')).closest('label')?.querySelector('input') as HTMLInputElement
    fireEvent.click(writeCheckbox)
    const saveButton = screen.getByRole('button', { name: '保存 scope 授权' })
    await waitFor(() => expect(saveButton).not.toBeDisabled())
    fireEvent.click(saveButton)

    await waitFor(() =>
      expect(mockUpdateMachineUserScopes).toHaveBeenCalledWith('mu-1', {
        grants: [
          { resourceID: 'res-orders-mcp', scopes: ['orders:read', 'orders:write'] },
          { resourceID: 'res-stock-mcp', scopes: [] },
          { resourceID: 'res-rpapi', scopes: [] },
        ],
      }),
    )
  })

  it('待验证 MCP 资源整卡禁用并给出原因（不渲染可选 scope）', async () => {
    renderTab()

    expect(await screen.findByText('库存 MCP 资源')).toBeInTheDocument()
    expect(screen.getByText('待验证')).toBeInTheDocument()
    expect(screen.getByText(/域名控制权尚未通过验证（待验证），暂不能授权/)).toBeInTheDocument()
    // 该卡不渲染 scope 勾选（stock:read 不在页面）
    expect(screen.queryByText('stock:read')).not.toBeInTheDocument()
  })

  it('资源种类筛选：MCP 资源 / API 资源 / 全部', async () => {
    renderTab()
    expect(await screen.findByText('订单 MCP 资源')).toBeInTheDocument()
    expect(screen.getByText('只读目录 API')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'MCP 资源' }))
    expect(screen.getByText('订单 MCP 资源')).toBeInTheDocument()
    expect(screen.queryByText('只读目录 API')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'API 资源' }))
    expect(screen.getByText('只读目录 API')).toBeInTheDocument()
    expect(screen.queryByText('订单 MCP 资源')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '全部' }))
    expect(screen.getByText('订单 MCP 资源')).toBeInTheDocument()
    expect(screen.getByText('只读目录 API')).toBeInTheDocument()
  })

  it('API 资源保持现状：内置建议 + 手输 scope 可用', async () => {
    renderTab()

    expect(await screen.findByText('只读目录 API')).toBeInTheDocument()
    expect(screen.getByText('directory.read')).toBeInTheDocument()
    expect(screen.getByPlaceholderText('新增 scope，回车添加（如 orders.read）')).toBeInTheDocument()
  })

  it('「接入方式」打开只读抽屉，展示 client_credentials 三步与关键 claims', async () => {
    renderTab()
    await screen.findByText('订单 MCP 资源')

    fireEvent.click(screen.getByRole('button', { name: /接入方式/ }))
    expect(await screen.findByText('服务账号接入 MCP 资源')).toBeInTheDocument()
    expect(screen.getByText('resource_client_credentials')).toBeInTheDocument()
    expect(screen.getByText('1 · 取得 client 凭据')).toBeInTheDocument()
  })
})
