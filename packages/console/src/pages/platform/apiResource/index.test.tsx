import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App as AntdApp } from 'antd'
import type { PlatformApiResourceItem } from '@ark-iam/types'

const mockGetPlatformApiResourceList = vi.fn()
const mockCreatePlatformApiResource = vi.fn()
const mockUpdatePlatformApiResource = vi.fn()
const mockGetApplicationPageList = vi.fn()
const mockGetPlatformApiResourceScopes = vi.fn()
const mockCreatePlatformApiResourceScope = vi.fn()
const mockUpdatePlatformApiResourceScope = vi.fn()
const mockDeletePlatformApiResourceScope = vi.fn()

vi.mock('@ark-iam/api', () => ({
  createPlatformApiResource: (...args: unknown[]) => mockCreatePlatformApiResource(...args),
  getApplicationPageList: (...args: unknown[]) => mockGetApplicationPageList(...args),
  getPlatformApiResourceList: (...args: unknown[]) => mockGetPlatformApiResourceList(...args),
  updatePlatformApiResource: (...args: unknown[]) => mockUpdatePlatformApiResource(...args),
  getPlatformApiResourceScopes: (...args: unknown[]) => mockGetPlatformApiResourceScopes(...args),
  createPlatformApiResourceScope: (...args: unknown[]) => mockCreatePlatformApiResourceScope(...args),
  updatePlatformApiResourceScope: (...args: unknown[]) => mockUpdatePlatformApiResourceScope(...args),
  deletePlatformApiResourceScope: (...args: unknown[]) => mockDeletePlatformApiResourceScope(...args),
}))

const ApiResourcePage = (await import('./index')).default

const resources: PlatformApiResourceItem[] = [
  {
    apiResourceID: 'res-1',
    name: '只读目录 API',
    audience: 'rpapi',
    appID: '',
    appName: '',
    status: 'enable',
    builtin: true,
    resourceKind: 'api',
    verificationStatus: 'verified',
    createdAt: 1700000000,
    updatedAt: 1700000000,
  },
  {
    apiResourceID: 'res-2',
    name: '订单中心 API',
    audience: 'orders_api',
    appID: 'app-1',
    appName: '订单中心',
    status: 'enable',
    builtin: false,
    resourceKind: 'api',
    verificationStatus: 'verified',
    createdAt: 1700000000,
    updatedAt: 1700000000,
  },
  {
    apiResourceID: 'res-3',
    name: '订单 MCP 资源',
    audience: 'https://mcp.orders.example.com/mcp',
    appID: 'app-1',
    appName: '库存中心',
    status: 'enable',
    builtin: false,
    resourceKind: 'mcp',
    verificationStatus: 'verified',
    createdAt: 1700000000,
    updatedAt: 1700000000,
  },
]

function renderPage() {
  return render(
    <AntdApp>
      <ApiResourcePage />
    </AntdApp>,
  )
}

beforeEach(() => {
  mockGetPlatformApiResourceList.mockReset().mockResolvedValue({ list: resources, total: resources.length })
  mockCreatePlatformApiResource.mockReset().mockResolvedValue({ apiResourceID: 'res-new' })
  mockUpdatePlatformApiResource.mockReset().mockResolvedValue(null)
  mockGetApplicationPageList.mockReset().mockResolvedValue({
    list: [{ appID: 'app-1', name: '订单中心' }],
    total: 1,
  })
  mockGetPlatformApiResourceScopes.mockReset().mockResolvedValue({
    list: [
      {
        scopeID: 'scope-1',
        resourceID: 'res-2',
        code: 'orders:read',
        name: '读取订单',
        description: '只读订单',
        status: 'enable',
        createdAt: 1700000000,
        updatedAt: 1700000000,
      },
    ],
    total: 1,
  })
  mockCreatePlatformApiResourceScope.mockReset().mockResolvedValue({ scopeID: 'scope-new' })
  mockUpdatePlatformApiResourceScope.mockReset().mockResolvedValue(undefined)
  mockDeletePlatformApiResourceScope.mockReset().mockResolvedValue(undefined)
})

describe('平台 API 资源页', () => {
  it('展示资源列表与绑定应用（app-less 显示 内置 · 不绑定）', async () => {
    renderPage()
    expect(await screen.findByText('只读目录 API')).toBeInTheDocument()
    expect(screen.getByText('rpapi')).toBeInTheDocument()
    expect(screen.getByText('内置 · 不绑定')).toBeInTheDocument()
    expect(screen.getByText('订单中心')).toBeInTheDocument()
    expect(screen.getAllByText('audience').length).toBeGreaterThan(0)
  })

  it('新建 API 资源：必填 appID，提交调用 createPlatformApiResource', async () => {
    renderPage()
    await screen.findByText('只读目录 API')

    fireEvent.click(screen.getByRole('button', { name: /新建 API 资源/ }))
    fireEvent.change(await screen.findByPlaceholderText('如：订单中心 API'), { target: { value: '订单 API' } })
    fireEvent.change(screen.getByPlaceholderText('如：orders_api'), { target: { value: 'orders_api' } })
    fireEvent.mouseDown(screen.getByText('选择绑定的应用'))
    fireEvent.click(await screen.findByTitle('订单中心'))
    fireEvent.click(screen.getByRole('button', { name: '创建资源' }))

    await waitFor(() =>
      expect(mockCreatePlatformApiResource).toHaveBeenCalledWith({
        name: '订单 API',
        audience: 'orders_api',
        appID: 'app-1',
      }),
    )
  })

  it('编辑 API 资源：可改 name / status，提交调用 updatePlatformApiResource', async () => {
    renderPage()
    await screen.findByText('只读目录 API')

    fireEvent.click(screen.getAllByRole('button', { name: /编辑/ })[0])
    expect(await screen.findByText('编辑 API 资源')).toBeInTheDocument()
    const nameInput = screen.getByLabelText('名称') as HTMLInputElement
    fireEvent.change(nameInput, { target: { value: '只读目录 API v2' } })
    const submit = document.querySelector('.ant-modal .ant-modal-footer .ant-btn-primary') as HTMLElement
    fireEvent.click(submit)

    await waitFor(() =>
      expect(mockUpdatePlatformApiResource).toHaveBeenCalledWith(
        expect.objectContaining({ apiResourceID: 'res-1', name: '只读目录 API v2', status: 'enable' }),
      ),
    )
  })

  it('scope 入口打开抽屉并展示/新增该资源的 scope 定义', async () => {
    renderPage()
    await screen.findByText('订单中心 API')

    const row = screen.getByText('订单中心 API').closest('tr') as HTMLElement
    fireEvent.click(within(row).getByRole('button', { name: /scope/i }))

    expect(await screen.findByText('订单中心 API · scope 管理')).toBeTruthy()
    expect(await screen.findByText('orders:read')).toBeTruthy()
    expect(mockGetPlatformApiResourceScopes).toHaveBeenCalledWith('res-2')

    // 新增 scope：填写后调用 createPlatformApiResourceScope + 重新拉取列表
    fireEvent.click(screen.getByRole('button', { name: /新增 scope/ }))
    const modal = document.querySelector('.ant-modal') as HTMLElement
    expect(await within(modal).findByText('新增 scope')).toBeTruthy()
    fireEvent.change(within(modal).getByLabelText('scope code'), { target: { value: 'orders:write' } })
    fireEvent.change(within(modal).getByLabelText('展示名'), { target: { value: '修改订单' } })
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() =>
      expect(mockCreatePlatformApiResourceScope).toHaveBeenCalledWith({
        resourceID: 'res-2',
        code: 'orders:write',
        name: '修改订单',
        description: '',
      }),
    )
    await waitFor(() => expect(mockGetPlatformApiResourceScopes).toHaveBeenCalledTimes(2))
  })

  it('状态开关二次确认后调用 updatePlatformApiResource 切换状态', async () => {
    renderPage()
    await screen.findByText('只读目录 API')

    const switches = screen.getAllByRole('switch')
    fireEvent.click(switches[0])
    await waitFor(() => expect(document.querySelector('.ant-modal-confirm')).toBeTruthy())
    fireEvent.click(document.querySelector('.ant-modal-confirm .ant-btn-primary') as HTMLElement)

    await waitFor(() =>
      expect(mockUpdatePlatformApiResource).toHaveBeenCalledWith(
        expect.objectContaining({ apiResourceID: 'res-1', status: 'disable' }),
      ),
    )
  })

  it('展示「资源种类」列（MCP 资源 / API 资源）并可按种类筛选', async () => {
    renderPage()
    expect(await screen.findByText('只读目录 API')).toBeInTheDocument()
    expect(screen.getAllByText('资源种类').length).toBeGreaterThan(0)
    expect(screen.getAllByText('API 资源').length).toBeGreaterThan(0)
    expect(screen.getAllByText('MCP 资源').length).toBeGreaterThan(0)

    fireEvent.mouseDown(screen.getByLabelText('按资源种类筛选'))
    fireEvent.click(await screen.findByText('MCP 资源', { selector: '.ant-select-item-option-content' }))
    expect(screen.getByText('订单 MCP 资源')).toBeInTheDocument()
    expect(screen.queryByText('只读目录 API')).not.toBeInTheDocument()
  })
})
