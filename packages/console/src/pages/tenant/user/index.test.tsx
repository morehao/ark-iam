import { describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'

vi.mock('@ark-iam/api', () => ({
  createTenantUser: vi.fn(),
  getTenantUserDetail: vi.fn(),
  getTenantUserPageList: vi.fn().mockResolvedValue({ list: [], total: 0 }),
  resetTenantUserPassword: vi.fn(),
  updateTenantUser: vi.fn(),
  getDepartmentTree: vi.fn().mockResolvedValue({ list: [] }),
  getTenantUserApplications: vi.fn().mockResolvedValue({ list: [] }),
  updateTenantUserApplications: vi.fn(),
  getTenantUserRoles: vi.fn().mockResolvedValue({ list: [] }),
  updateTenantUserRoles: vi.fn(),
  getMachineUserRoles: vi.fn().mockResolvedValue({ list: [] }),
  updateMachineUserRoles: vi.fn(),
  getTenantApps: vi.fn().mockResolvedValue({ list: [] }),
  getTenantRolePageList: vi.fn().mockResolvedValue({ list: [], total: 0 }),
  createTenantUserIdentity: vi.fn(),
  deleteTenantUserIdentity: vi.fn(),
  getTenantUserIdentities: vi.fn().mockResolvedValue({ list: [], total: 0 }),
  getTenantUserLoginLogs: vi.fn().mockResolvedValue({ list: [], total: 0 }),
}))

const TenantUserPage = (await import('./index')).default

/**
 * 服务账号 P0：原「用户管理」里的服务账号 Tab 整体迁出到一级菜单「服务账号」，
 * 用户管理只保留真实用户——不再渲染「服务账号」Tab。
 */
describe('用户管理（只保留真实用户）', () => {
  it('不渲染服务账号 Tab', async () => {
    render(<TenantUserPage />)
    expect(await screen.findByText('用户管理')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('tab', { name: '服务账号' })).toBeNull())
  })
})
