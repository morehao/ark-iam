import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { OAuthGrantItem } from '@morehao/ark-iam-react/types'
import { ProfileCenter } from '@morehao/ark-iam-react/ui'

const apiMock = vi.hoisted(() => ({
  getPersonDetail: vi.fn(),
  getSessionList: vi.fn(),
  revokeSession: vi.fn(),
  revokeAllSessions: vi.fn(),
  updatePassword: vi.fn(),
  getMyOAuthGrants: vi.fn(),
  revokeMyOAuthGrant: vi.fn(),
}))

vi.mock('@ark-iam/api', () => apiMock)

const grant = (over: Partial<OAuthGrantItem> = {}): OAuthGrantItem => ({
  grantID: 'g-1',
  issuer: 'https://iam.example.com/oidc',
  clientID: 'https://claude.ai/oauth/mcp-client.json',
  clientKind: 'cimd',
  clientName: 'Claude Desktop',
  clientSource: 'claude.ai',
  personID: 'p-1',
  personName: '林夏',
  personAccount: 'linxia@chenxing.example.com',
  tenantID: 't-chenxing',
  tenantName: '晨星科技',
  tenantMemberID: 'u-1',
  resourceID: 'res-orders',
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
  ...over,
})

beforeEach(() => {
  apiMock.getPersonDetail.mockReset().mockResolvedValue({
    personID: 'p-1',
    username: 'linxia',
    primaryEmail: 'linxia@chenxing.example.com',
    primaryPhone: '',
    name: '林夏',
    avatar: '',
    status: 'active',
    passwordStatus: 'normal',
  })
  apiMock.getSessionList.mockReset().mockResolvedValue({ list: [], total: 0 })
  apiMock.getMyOAuthGrants.mockReset().mockResolvedValue({ list: [grant()], total: 1 })
  apiMock.revokeMyOAuthGrant.mockReset().mockResolvedValue(undefined)
})

describe('个人中心 · 我的授权 Tab', () => {
  it('打开 Tab 才拉取「我的授权」，按租户展示客户端 / 资源 / 权限 / 状态并支持筛选', async () => {
    apiMock.getMyOAuthGrants.mockResolvedValue({
      list: [grant(), grant({ grantID: 'g-2', tenantID: 't-xinghe', tenantName: '星河物流', scopes: ['orders:read', 'orders:write'] })],
      total: 2,
    })
    render(<ProfileCenter open onClose={() => {}} />)

    // 未切到「我的授权」前不触发授权请求
    expect(apiMock.getMyOAuthGrants).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('tab', { name: '我的授权' }))
    await waitFor(() => expect(apiMock.getMyOAuthGrants).toHaveBeenCalledTimes(1))

    expect((await screen.findAllByText('Claude Desktop')).length).toBeGreaterThan(0)
    expect((await screen.findAllByText('订单服务 MCP')).length).toBeGreaterThan(0)
    expect(screen.getByText('星河物流')).toBeTruthy()
    expect(screen.getAllByText('orders:read').length).toBeGreaterThan(0)
    expect(screen.getAllByText('生效中').length).toBe(2)
    // 按租户隔离提示
    expect(screen.getByText(/按租户隔离：同一资源在不同租户的两份授权互相独立/)).toBeTruthy()
  })

  it('撤销：二次确认后调用 revokeMyOAuthGrant(grantID)，刷新后状态变为已撤销', async () => {
    apiMock.getMyOAuthGrants
      .mockResolvedValueOnce({ list: [grant()], total: 1 })
      .mockResolvedValueOnce({
        list: [grant({ status: 'revoked', revokedBy: 'user', revokedAt: 1789200000, version: 2 })],
        total: 1,
      })
    render(<ProfileCenter open onClose={() => {}} />)

    fireEvent.click(screen.getByRole('tab', { name: '我的授权' }))
    expect(await screen.findByText('生效中')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: /撤\s*销/ }))
    // RowAction.confirm → Popconfirm 确认
    fireEvent.click(await screen.findByRole('button', { name: /^(OK|确\s*定)$/ }))

    await waitFor(() => expect(apiMock.revokeMyOAuthGrant).toHaveBeenCalledWith('g-1'))
    await waitFor(() => expect(apiMock.getMyOAuthGrants).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('已撤销')).toBeTruthy()
  })
})
