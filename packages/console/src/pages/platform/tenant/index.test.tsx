import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { App as AntdApp } from 'antd'
import { EnableTag, TenantStatusTag, fmtTime } from '@ark-iam/ui'
import type { TenantItem } from '@ark-iam/types'

const mockGetTenantPageList = vi.fn()
const mockCreateTenant = vi.fn()
const mockResetTenantAdminPassword = vi.fn()
const mockUpdateTenant = vi.fn()
vi.mock('@ark-iam/api', () => ({
  createTenant: (...args: unknown[]) => mockCreateTenant(...args),
  deleteTenant: vi.fn(),
  getTenantPageList: (...args: unknown[]) => mockGetTenantPageList(...args),
  offboardTenant: vi.fn(),
  resetTenantAdminPassword: (...args: unknown[]) => mockResetTenantAdminPassword(...args),
  updateTenant: (...args: unknown[]) => mockUpdateTenant(...args),
}))

const TenantList = (await import('./index')).default

const createdAt = 1789142400
const updatedAt = 1789228800

const tenants: TenantItem[] = [
  {
    tenantID: 't1',
    code: 't_3f7a9c1d2e4b',
    name: 'Acme Corp',
    status: 'active',
    type: 'customer',
    tag: 'default',
    dbUser: 'acme',
    createdAt,
    updatedAt,
  },
  {
    tenantID: 't2',
    code: 't_000000000002',
    name: 'Globex',
    status: 'suspended',
    type: 'platform',
    tag: 'default',
    dbUser: 'globex',
    createdAt,
    updatedAt,
  },
]

describe('租户列表', () => {
  beforeEach(() => {
    mockGetTenantPageList.mockReset()
    mockCreateTenant.mockReset()
    mockResetTenantAdminPassword.mockReset()
    mockUpdateTenant.mockReset().mockResolvedValue(undefined)
  })

  it('按 status 枚举渲染状态列，并同时展示创建时间与更新时间', async () => {
    mockGetTenantPageList.mockResolvedValue({ list: tenants, total: tenants.length })

    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )

    expect(await screen.findByText('Acme Corp')).toBeInTheDocument()
    expect(screen.getByText('Globex')).toBeInTheDocument()

    // 状态列读 status：挂起租户必须显示「挂起」（回归：读废弃的 isSuspended 会恒显示「正常」）
    expect(screen.getByText('挂起')).toBeInTheDocument()
    expect(screen.getByText('正常')).toBeInTheDocument()

    // 创建时间/更新时间两列都必须渲染秒级时间戳（回归：字段缺失会渲染 '-'）
    expect(screen.getAllByText(fmtTime(createdAt))).toHaveLength(2)
    expect(screen.getAllByText(fmtTime(updatedAt))).toHaveLength(2)

    // 编码列展示服务端生成值
    expect(screen.getByText('t_3f7a9c1d2e4b')).toBeInTheDocument()
  })

  it('状态筛选：选择「挂起」后带 status=suspended 重新请求，并回到第 1 页', async () => {
    mockGetTenantPageList.mockResolvedValue({ list: tenants, total: tenants.length })

    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )
    await screen.findByText('Acme Corp')

    // 默认不筛选：请求不携带 status
    expect(mockGetTenantPageList).toHaveBeenCalledWith(expect.objectContaining({ page: 1, status: undefined }))

    // 页面上还有分页器的下拉，这里按占位文案定位状态筛选下拉
    const statusSelector = screen.getByText('全部状态').closest('.ant-select-content')
    fireEvent.mouseDown(statusSelector as HTMLElement)
    fireEvent.click(await screen.findByTitle('挂起'))

    await waitFor(() => {
      expect(mockGetTenantPageList).toHaveBeenLastCalledWith(
        expect.objectContaining({ page: 1, status: 'suspended' }),
      )
    })
  })
  it('新建租户必填管理员，且初始临时密码只在弹窗中展示一次', async () => {
    mockGetTenantPageList.mockResolvedValue({ list: tenants, total: tenants.length })
    mockCreateTenant.mockResolvedValue({ tenantID: 't9', adminUserID: 'u9', adminInitialPassword: 'Temp1234' })

    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )
    await screen.findByText('Acme Corp')

    fireEvent.click(screen.getByRole('button', { name: /新建租户/ }))
    fireEvent.change(await screen.findByPlaceholderText('租户名称'), { target: { value: 'New Co' } })
    fireEvent.change(screen.getByPlaceholderText('管理员姓名'), { target: { value: '张三' } })
    fireEvent.change(screen.getByPlaceholderText('用于登录与密码交接'), { target: { value: 'admin@new.co' } })
    fireEvent.click(screen.getByRole('button', { name: 'OK' }))

    // 管理员信息随建租户一并提交（不含密码：密码由服务端生成）
    await waitFor(() => {
      expect(mockCreateTenant).toHaveBeenCalledWith(
        expect.objectContaining({
          name: 'New Co',
          admin: expect.objectContaining({ name: '张三', primaryEmail: 'admin@new.co' }),
        }),
      )
    })
    expect(mockCreateTenant.mock.calls[0][0]).not.toHaveProperty('password')
    expect(mockCreateTenant.mock.calls[0][0].admin).not.toHaveProperty('password')
    // shared 租户创建不得提交 loginMethods（后端对 shared 传非 nil 会报错）
    expect(mockCreateTenant.mock.calls[0][0]).not.toHaveProperty('loginMethods')

    // 初始临时密码仅在弹窗中一次性展示
    expect(await screen.findByText('Temp1234')).toBeInTheDocument()
    expect(screen.getByText('请立即保存，关闭后不再显示')).toBeInTheDocument()
  })

  it('重置内置管理员密码：仅展示一次新临时密码，不弹出密码输入框', async () => {
    mockGetTenantPageList.mockResolvedValue({ list: tenants, total: tenants.length })
    mockResetTenantAdminPassword.mockResolvedValue({ userID: 'u1', initialPassword: 'Reset5678' })

    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )
    await screen.findByText('Acme Corp')

    // 「重置管理员密码」是次要危险操作，收在「更多」下拉里（操作列不因长文案被撑宽）
    fireEvent.click(screen.getAllByRole('button', { name: /更多/ })[0])
    fireEvent.click(await screen.findByText('重置管理员密码'))
    // Modal.confirm 的确认按钮（测试环境未注入中文 locale，按钮文案为 OK）
    fireEvent.click(await screen.findByRole('button', { name: 'OK' }))

    await waitFor(() => {
      expect(mockResetTenantAdminPassword).toHaveBeenCalledWith('t1')
    })
    expect(await screen.findByText('Reset5678')).toBeInTheDocument()
  })
})

describe('登录方式配置（仅 dedicated 租户）', () => {
  beforeEach(() => {
    mockGetTenantPageList.mockReset()
    mockCreateTenant.mockReset()
    mockResetTenantAdminPassword.mockReset()
    mockUpdateTenant.mockReset().mockResolvedValue(undefined)
  })

  const dedicatedTenant: TenantItem = {
    tenantID: 'td1',
    code: 't_dedicated001',
    name: 'Dedicated Co',
    // D 租户新建后默认 provisioning；编辑 loginMethods 必须回传原 status 才能通过后端 D 守卫
    status: 'provisioning',
    type: 'customer',
    tag: 'default',
    dbUser: 'dedicated',
    isolationMode: 'dedicated',
    loginMethods: ['email_password'],
    createdAt,
    updatedAt,
  }

  it('编辑 D 租户：回显 loginMethods 并按变更后的子集提交（回传原 status 以通过 D 守卫）', async () => {
    mockGetTenantPageList.mockResolvedValue({ list: [dedicatedTenant], total: 1 })
    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )
    await screen.findByText('Dedicated Co')

    fireEvent.click(screen.getByText('编辑'))
    const usernameCheckbox = (await screen.findByRole('checkbox', { name: '用户名 + 密码' })) as HTMLInputElement
    const emailCheckbox = screen.getByRole('checkbox', { name: '邮箱 + 密码' }) as HTMLInputElement
    const phoneCheckbox = screen.getByRole('checkbox', { name: '手机号 + 密码' }) as HTMLInputElement
    expect(usernameCheckbox).not.toBeChecked()
    expect(emailCheckbox).toBeChecked()
    expect(phoneCheckbox).not.toBeChecked()

    // 勾选用户名 + 密码后提交，应归一为固定顺序 username_password → email_password
    fireEvent.click(usernameCheckbox)
    fireEvent.click(screen.getByRole('button', { name: 'OK' }))

    await waitFor(() =>
      expect(mockUpdateTenant).toHaveBeenCalledWith(
        expect.objectContaining({
          tenantID: 'td1',
          loginMethods: ['username_password', 'email_password'],
        }),
      ),
    )
    const payload = mockUpdateTenant.mock.calls[0][0] as Record<string, unknown>
    expect(payload.status).toBe('provisioning')
  })

  it('编辑旧后端缺失 loginMethods 的 D 租户：默认全选并提交全部三项', async () => {
    const { loginMethods: _omit, ...legacyDedicated } = dedicatedTenant
    void _omit
    mockGetTenantPageList.mockResolvedValue({ list: [legacyDedicated], total: 1 })
    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )
    await screen.findByText('Dedicated Co')

    fireEvent.click(screen.getByText('编辑'))
    expect(await screen.findByRole('checkbox', { name: '用户名 + 密码' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: '邮箱 + 密码' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: '手机号 + 密码' })).toBeChecked()

    fireEvent.click(screen.getByRole('button', { name: 'OK' }))
    await waitFor(() =>
      expect(mockUpdateTenant).toHaveBeenCalledWith(
        expect.objectContaining({
          tenantID: 'td1',
          loginMethods: ['username_password', 'email_password', 'phone_password'],
        }),
      ),
    )
  })

  it('编辑 shared 租户：不显示登录方式且提交 payload 不含 loginMethods', async () => {
    mockGetTenantPageList.mockResolvedValue({ list: [tenants[0]], total: 1 })
    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )
    await screen.findByText('Acme Corp')

    fireEvent.click(screen.getByText('编辑'))
    await screen.findByPlaceholderText('租户名称')
    expect(screen.queryByText('登录方式')).not.toBeInTheDocument()
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'OK' }))
    await waitFor(() => expect(mockUpdateTenant).toHaveBeenCalled())
    const payload = mockUpdateTenant.mock.calls[0][0] as Record<string, unknown>
    expect(payload).not.toHaveProperty('loginMethods')
    expect(payload.tenantID).toBe('t1')
  })

  it('新建 D 租户：默认全选并随创建提交 loginMethods', async () => {
    mockGetTenantPageList.mockResolvedValue({ list: tenants, total: tenants.length })
    mockCreateTenant.mockResolvedValue({ tenantID: 't9', adminUserID: 'u9', adminInitialPassword: 'Temp1234' })

    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )
    await screen.findByText('Acme Corp')

    fireEvent.click(screen.getByRole('button', { name: /新建租户/ }))
    // 默认 shared 不显示登录方式
    expect(screen.queryByText('登录方式')).not.toBeInTheDocument()

    // 切换隔离模式为 dedicated：显示登录方式且默认全选
    const isolationSelector = (await screen.findByText('共享（shared）')).closest('.ant-select-content') as HTMLElement
    fireEvent.mouseDown(isolationSelector)
    fireEvent.click(await screen.findByTitle('专属（dedicated）'))

    expect(await screen.findByText('登录方式')).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: '用户名 + 密码' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: '邮箱 + 密码' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: '手机号 + 密码' })).toBeChecked()

    fireEvent.change(screen.getByPlaceholderText('租户名称'), { target: { value: 'Dedicated New' } })
    fireEvent.change(screen.getByPlaceholderText('如：tenant.example.com'), { target: { value: 'ded.example.com' } })
    fireEvent.change(screen.getByPlaceholderText('管理员姓名'), { target: { value: '李四' } })
    fireEvent.change(screen.getByPlaceholderText('用于登录与密码交接'), { target: { value: 'admin@ded.example.com' } })
    fireEvent.click(screen.getByRole('button', { name: 'OK' }))

    await waitFor(() =>
      expect(mockCreateTenant).toHaveBeenCalledWith(
        expect.objectContaining({
          name: 'Dedicated New',
          isolationMode: 'dedicated',
          primaryDomain: 'ded.example.com',
          loginMethods: ['username_password', 'email_password', 'phone_password'],
        }),
      ),
    )
  })
})

describe('TenantStatusTag 租户状态三值映射', () => {
  it("status 三值：'provisioning' → 建租中，'active' → 正常，'suspended' → 挂起", () => {
    const { rerender } = render(<TenantStatusTag value="provisioning" />)
    expect(screen.getByText('建租中')).toBeInTheDocument()

    rerender(<TenantStatusTag value="active" />)
    expect(screen.getByText('正常')).toBeInTheDocument()

    rerender(<TenantStatusTag value="suspended" />)
    expect(screen.getByText('挂起')).toBeInTheDocument()
  })

  it('未知取值原样回显', () => {
    render(<TenantStatusTag value="unknown" />)
    expect(screen.getByText('unknown')).toBeInTheDocument()
  })
})

describe('EnableTag 启用/停用映射', () => {
  it("只认 enable/disable：'enable' → 启用，'disable' → 停用", () => {
    const { rerender } = render(<EnableTag value="enable" />)
    expect(screen.getByText('启用')).toBeInTheDocument()

    rerender(<EnableTag value="disable" />)
    expect(screen.getByText('停用')).toBeInTheDocument()
  })

  it('不再兼容 active/inactive/1/0 等历史与数字取值，一律原样回显', () => {
    // 这正是本次收敛要消除的能力：把 active 错标成「启用」（应归 SuspendedTag 的「正常」）
    for (const v of ['active', 'inactive', 'enabled', '1', '0', '']) {
      const { unmount } = render(<EnableTag value={v} />)
      expect(screen.queryByText('启用')).not.toBeInTheDocument()
      expect(screen.queryByText('停用')).not.toBeInTheDocument()
      expect(screen.getByText(v || '-')).toBeInTheDocument()
      unmount()
    }
  })
})

/**
 * 平台自运营租户（种子租户 t_platform）不可挂起：它是平台控制台自身所在租户，
 * 挂起后整栈失联；后端 svctenant.Update 会拒写，前端必须同步置灰。
 */
describe('平台租户不可挂起', () => {
  it('编辑平台租户时挂起开关置灰', async () => {
    const platform: TenantItem = {
      tenantID: 't0',
      code: 't_platform',
      name: '平台运营中心',
      status: 'active',
      type: 'platform',
      tag: 'default',
      dbUser: 'default_user',
      createdAt,
      updatedAt,
    }
    mockGetTenantPageList.mockResolvedValue({ list: [platform], total: 1 })

    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )

    fireEvent.click(await screen.findByText('编辑'))
    const suspendSwitch = await screen.findByRole('switch')
    await waitFor(() => expect(suspendSwitch).toBeDisabled())
  })
})

/**
 * 平台自运营租户（种子租户 t_platform）不可删除：删除会让平台控制台整体失联且无恢复路径。
 * 前端按种子编码（而非 type）把「删除」置灰保留展示（不隐藏），
 * 后端 svctenant.Delete 以 TenantBuiltInDeleteForbiddenError 兜底。
 */
describe('平台租户不可删除', () => {
  const platformTenant: TenantItem = {
    tenantID: 't0',
    code: 't_platform',
    name: '平台运营中心',
    status: 'active',
    type: 'platform',
    tag: 'default',
    dbUser: 'default_user',
    createdAt,
    updatedAt,
  }

  it('平台租户行的「删除」置灰不可点', async () => {
    mockGetTenantPageList.mockResolvedValue({ list: [platformTenant], total: 1 })

    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )

    expect(await screen.findByText('平台运营中心')).toBeInTheDocument()
    // 3 个操作（编辑/重置管理员密码/删除）→ 删除收在「更多」下拉中，菜单项置灰
    fireEvent.click(screen.getByRole('button', { name: /更多/ }))
    const deleteItem = await screen.findByRole('menuitem', { name: /删除/ })
    expect(deleteItem).toHaveClass('ant-dropdown-menu-item-disabled')
  })

  it('同 type=platform 但非种子编码的租户「删除」可点', async () => {
    const ordinary: TenantItem = { ...platformTenant, tenantID: 't2', code: 't_000000000002', name: 'Globex' }
    mockGetTenantPageList.mockResolvedValue({ list: [ordinary], total: 1 })

    render(
      <AntdApp>
        <TenantList />
      </AntdApp>,
    )
    expect(await screen.findByText('Globex')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /更多/ }))
    const deleteItem = await screen.findByRole('menuitem', { name: /删除/ })
    expect(deleteItem).not.toHaveClass('ant-dropdown-menu-item-disabled')
  })
})
