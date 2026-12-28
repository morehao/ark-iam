import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { fmtTime } from '@ark-iam/ui'
import type { ApplicationItem } from '@ark-iam/types'

const mockGetApplicationPageList = vi.fn()
const mockCreateApplication = vi.fn()
const mockUpdateApplication = vi.fn()
const mockGetApplicationDetail = vi.fn()
const mockGetTenantPageList = vi.fn()
vi.mock('@ark-iam/api', () => ({
  createApplication: (...args: unknown[]) => mockCreateApplication(...args),
  deleteApplication: vi.fn(),
  getApplicationDetail: (...args: unknown[]) => mockGetApplicationDetail(...args),
  getApplicationPageList: (...args: unknown[]) => mockGetApplicationPageList(...args),
  getTenantPageList: (...args: unknown[]) => mockGetTenantPageList(...args),
  updateApplication: (...args: unknown[]) => mockUpdateApplication(...args),
}))

const ApplicationList = (await import('./index')).default

const createdAt = 1789142400
const updatedAt = 1789228800

const applications: ApplicationItem[] = [
  {
    appID: 'app-1',
    code: 'platform_admin',
    name: '平台管理后台',
    description: '',
    logoUrl: '',
    homepageUrl: '',
    source: 'third_party',
    status: 'enable',
    sort: 0,
    createdAt,
    updatedAt,
  },
]

// 顶层 beforeEach：所有 describe 共享同一套 mock 重置与默认返回值（含租户列表），
// 否则兄弟 describe 里的用例会拿到 undefined mock 或上一条用例的残留返回值。
beforeEach(() => {
  mockGetApplicationPageList.mockReset().mockResolvedValue({ list: applications, total: applications.length })
  mockCreateApplication.mockReset().mockResolvedValue({ appID: 'app-2', code: 'my_app' })
  mockUpdateApplication.mockReset().mockResolvedValue(undefined)
  mockGetApplicationDetail.mockReset().mockResolvedValue(applications[0])
  mockGetTenantPageList.mockReset().mockResolvedValue({
    list: [{ tenantID: 't-1', name: '测试租户' }],
    total: 1,
  })
})

describe('应用列表', () => {
  it('同时展示创建时间与更新时间两列', async () => {
    render(<ApplicationList />)

    expect(await screen.findByText('平台管理后台')).toBeInTheDocument()
    // 时间列读 createdAt/updatedAt（回归：字段缺失会渲染 '-'）
    expect(screen.getByText(fmtTime(createdAt))).toBeInTheDocument()
    expect(screen.getByText(fmtTime(updatedAt))).toBeInTheDocument()
  })

  /**
   * 应用编码规则为下划线连接（与后端 model.AppCodePattern 同口径）：
   * 连字符/大写等非法编码必须在表单层被拦下，不得发起创建请求；改为下划线形态后放行。
   */
  it('应用编码只接受小写字母、数字与下划线', async () => {
    render(<ApplicationList />)

    fireEvent.click(await screen.findByRole('button', { name: /新建应用/ }))

    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_web')
    const nameInput = screen.getByPlaceholderText('应用名称')
    const modal = document.querySelector('.ant-modal') as HTMLElement
    const submit = () => fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    fireEvent.change(codeInput, { target: { value: 'my-app' } })
    fireEvent.change(nameInput, { target: { value: '测试应用' } })
    // 归属租户为创建必填项，先选中，避免必填校验抢在编码校验前拦下提交
    fireEvent.mouseDown(await screen.findByText('选择归属租户'))
    fireEvent.click(await screen.findByTitle('测试租户'))
    submit()

    expect(await screen.findByText('以小写字母开头，仅含小写字母、数字与下划线')).toBeInTheDocument()
    expect(mockCreateApplication).not.toHaveBeenCalled()

    fireEvent.change(codeInput, { target: { value: 'my_app' } })
    submit()

    await waitFor(() =>
      expect(mockCreateApplication).toHaveBeenCalledWith(expect.objectContaining({ code: 'my_app' })),
    )
  })
})

/**
 * 内置应用（source=builtin）的展示类字段归运维：名称/描述/排序都可改，前端不置灰。
 * 回归背景：名称与描述一度是 reconcile（前端置灰 + 后端拒写），编码一度只读（种子按 code 定位）；
 * 引入 seed_key 后种子不再按 code 认行，名称/描述/排序交还运维。
 * **唯编码仍只读**（见下一组用例）：控制台菜单入口按它定位。
 */
describe('内置应用的字段可编辑', () => {
  it('编辑内置应用时名称、描述与排序均可编辑', async () => {
    mockGetApplicationPageList.mockResolvedValue({
      list: [{ ...applications[0], source: 'builtin' as const }],
      total: 1,
    })
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('编辑'))
    const nameInput = await screen.findByPlaceholderText('应用名称')
    await waitFor(() => expect(nameInput).not.toBeDisabled())
    expect(screen.getByPlaceholderText('选填')).not.toBeDisabled()
    // 排序归运维，仍可编辑
    expect(screen.getByPlaceholderText('数字越小越靠前')).not.toBeDisabled()
  })
})

/**
 * 应用编码可改，但**内置应用保持只读**：`platform_admin` / `tenant_admin` 是控制台菜单入口的
 * 定位值（svcpermission.MyTree 按编码查应用、tenantadmin loadConsoleApps 只保留 tenant_admin），
 * 从控制台改名会当场让对应控制台侧边栏失联且无法从界面恢复。
 * 后端 svcapplication.Update 以 ApplicationBuiltInCodeImmutableError 兜底。
 */
describe('编辑态应用编码的可写性', () => {
  it('内置应用编码置灰且回显当前值', async () => {
    mockGetApplicationPageList.mockResolvedValue({
      list: [{ ...applications[0], appID: 'app-builtin', code: 'platform_admin', source: 'builtin' as const }],
      total: 1,
    })
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('编辑'))
    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_web')
    await waitFor(() => expect(codeInput).toBeDisabled())
    expect(codeInput).toHaveValue('platform_admin')
  })

  it('第三方应用编码可改且回显当前值', async () => {
    mockGetApplicationPageList.mockResolvedValue({
      list: [{ ...applications[0], appID: 'app-custom', code: 'customer_app', name: '客户应用', source: 'third_party' as const }],
      total: 1,
    })
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('编辑'))
    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_web')
    expect(codeInput).not.toBeDisabled()
    expect(codeInput).toHaveValue('customer_app')
  })

  /**
   * 角色模板必须回显：编辑弹窗以列表行的值为初值，缺了它会把"未修改"提交成"清空"，
   * 等于把该应用在各租户已物化的契约角色全部撤下（后端 application.role_template）。
   */
  it('编辑时回显该应用的角色模板', async () => {
    mockGetApplicationPageList.mockResolvedValue({
      list: [
        {
          ...applications[0],
          appID: 'app-store',
          code: 'customer_app',
          roleTemplate: [
            { code: 'storage_admin', name: '存储管理员' },
            { code: 'readonly', name: '只读用户' },
          ],
        },
      ],
      total: 1,
    })
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('编辑'))
    await screen.findByPlaceholderText('唯一编码，如 iam_web')

    // 两行模板项各自回显编码与名称（输入框的 value 不在 textContent 里，需按 placeholder 取）
    await waitFor(() => expect(screen.getAllByPlaceholderText('编码，如 storage_admin')).toHaveLength(2))
    const codes = screen.getAllByPlaceholderText('编码，如 storage_admin') as HTMLInputElement[]
    const names = screen.getAllByPlaceholderText('名称，如 存储管理员') as HTMLInputElement[]
    expect(codes.map((i) => i.value)).toEqual(['storage_admin', 'readonly'])
    expect(names.map((i) => i.value)).toEqual(['存储管理员', '只读用户'])
  })

  /**
   * 从模板移除编码 = 撤权：会在**各租户**删除该角色并级联删除成员/菜单授权，不可从控制台恢复。
   * 必须二次确认才允许提交；取消则不发请求（后端同步逻辑见 pkg/core/tenant.SyncAppRoleTemplateToTenants）。
   */
  it('移除模板项时二次确认，取消则不提交', async () => {
    mockGetApplicationPageList.mockResolvedValue({
      list: [
        {
          ...applications[0],
          appID: 'app-store',
          code: 'customer_app',
          roleTemplate: [
            { code: 'storage_admin', name: '存储管理员' },
            { code: 'readonly', name: '只读用户' },
          ],
        },
      ],
      total: 1,
    })
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('编辑'))
    await waitFor(() => expect(screen.getAllByPlaceholderText('编码，如 storage_admin')).toHaveLength(2))
    // 移除第一行（storage_admin）后提交；按钮节点在确认框出现后仍复用，故先取引用
    fireEvent.click(screen.getAllByText('移除')[0])
    const submitBtn = document
      .querySelector('.ant-modal')!
      .querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement
    const confirmBox = () => document.querySelector('.ant-modal-confirm') as HTMLElement
    const confirmBtn = (selector: string) => confirmBox().querySelector(selector) as HTMLElement

    fireEvent.click(submitBtn)
    // 二次确认出现，且文案点明撤下的是哪个编码
    await waitFor(() => expect(confirmBox()).toBeTruthy())
    expect(confirmBox().textContent).toContain('storage_admin')
    expect(mockUpdateApplication).not.toHaveBeenCalled()

    // 取消 → 不提交
    fireEvent.click(confirmBtn('.ant-btn:not(.ant-btn-primary)'))
    // antd6 + jsdom：静态 Modal.confirm 关闭时会进入 leave 动画（ant-zoom-leave），但 jsdom 不触发
    // transitionend，元素不会真正从 DOM 移除。这里断言已进入 leave 态（等价于"取消关闭"语义），
    // 不再依赖元素被卸载。
    await waitFor(() => expect(document.querySelector('.ant-modal-confirm')).toHaveClass('ant-zoom-leave'))
    expect(mockUpdateApplication).not.toHaveBeenCalled()

    // 再次提交并确认 → 提交的模板已不含被移除的编码
    // antd6 + jsdom 下上一步"取消"的 Modal.confirm 因 leave 动画未移除，会残留并抢占后续查询；
    // 这里手动清理已进入 leave 态的旧 confirm（真实浏览器会自行移除），再触发第二次提交。
    document.querySelectorAll('.ant-modal-root .ant-modal-confirm.ant-zoom-leave').forEach((el) => {
      el.closest('.ant-modal-root')?.remove()
    })
    fireEvent.click(submitBtn)
    await waitFor(() => expect(confirmBox()).toBeTruthy())
    fireEvent.click(confirmBtn('.ant-btn-primary'))
    await waitFor(() => expect(mockUpdateApplication).toHaveBeenCalledTimes(1))
    expect(mockUpdateApplication.mock.calls[0][0]).toMatchObject({
      appID: 'app-store',
      roleTemplate: [{ code: 'readonly', name: '只读用户' }],
    })
  })
})

/**
 * 内置应用（source=builtin，平台管理后台/租户管理后台）禁删：它们由平台版本交付，
 * 删除会让对应控制台失去应用主体。前端把「删除」置灰保留展示（不隐藏），
 * 后端 svcapplication.Delete 以 ApplicationBuiltInErr 兜底。
 */
describe('内置应用不可删除', () => {
  it('内置应用行的「删除」置灰不可点', async () => {
    mockGetApplicationPageList.mockResolvedValue({
      list: [{ ...applications[0], source: 'builtin' as const }],
      total: 1,
    })
    render(<ApplicationList />)

    expect(await screen.findByText('平台管理后台')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /删除/ })).toBeDisabled()
  })

  it('第三方应用行的「删除」可点', async () => {
    mockGetApplicationPageList.mockResolvedValue({ list: applications, total: 1 })
    render(<ApplicationList />)

    expect(await screen.findByText('平台管理后台')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /删除/ })).not.toBeDisabled()
  })
})

/**
 * 归属租户（后端 iam_application.owner_type / owner_tenant_id）为 immutable：
 * 后端已支持创建时指定，但前端表单此前无此字段，导致 UI 建 third_party 应用因 owner_tenant_id
 * 为空被 service 拒（ApplicationOwnerInvalidError）。
 * - 创建态：必选归属租户，提交带上 ownerTenantID（缺省被表单拦下、不发请求）。
 * - 编辑态：只读展示，不提供可选输入，且不提交 owner 字段。
 */
describe('归属租户', () => {
  it('创建时必选归属租户，未选不提交', async () => {
    render(<ApplicationList />)

    fireEvent.click(await screen.findByRole('button', { name: /新建应用/ }))
    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_web')
    const nameInput = screen.getByPlaceholderText('应用名称')
    const modal = document.querySelector('.ant-modal') as HTMLElement
    const submit = () => fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    fireEvent.change(codeInput, { target: { value: 'my_app' } })
    fireEvent.change(nameInput, { target: { value: '测试应用' } })
    submit()

    // 归属租户必填校验拦住创建
    expect(await screen.findByText('请选择归属租户')).toBeInTheDocument()
    expect(mockCreateApplication).not.toHaveBeenCalled()
  })

  it('创建时选择归属租户后提交带上 ownerTenantID', async () => {
    render(<ApplicationList />)

    fireEvent.click(await screen.findByRole('button', { name: /新建应用/ }))
    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_web')
    const nameInput = screen.getByPlaceholderText('应用名称')

    fireEvent.change(codeInput, { target: { value: 'my_app' } })
    fireEvent.change(nameInput, { target: { value: '测试应用' } })

    // 打开归属租户下拉并选中测试租户
    const ownerSelect = await screen.findByText('选择归属租户')
    fireEvent.mouseDown(ownerSelect)
    const option = await screen.findByTitle('测试租户')
    fireEvent.click(option)

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() =>
      expect(mockCreateApplication).toHaveBeenCalledWith(
        expect.objectContaining({ code: 'my_app', ownerTenantID: 't-1' }),
      ),
    )
  })

  it('编辑态归属租户只读展示且不提供可选输入', async () => {
    mockGetApplicationPageList.mockResolvedValue({
      list: [{ ...applications[0], appID: 'app-own', ownerType: 'tenant' as const, ownerTenantID: 't-1' }],
      total: 1,
    })
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('编辑'))
    await screen.findByPlaceholderText('唯一编码，如 iam_web')

    // 只读展示归属租户名称（tenantNameByID 解出），并提示不可修改
    // （列表列也渲染同一租户名，故用 findAllByText 允许多处）
    expect((await screen.findAllByText('测试租户')).length).toBeGreaterThan(0)
    expect(screen.getByText('归属不可修改')).toBeInTheDocument()
    // 编辑态不出现「选择归属租户」占位（无选择器）
    expect(screen.queryByText('选择归属租户')).not.toBeInTheDocument()
  })
})

describe('登录方式配置', () => {
  it('新建应用默认勾选全部三项并随创建提交', async () => {
    render(<ApplicationList />)

    fireEvent.click(await screen.findByRole('button', { name: /新建应用/ }))
    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_web')
    const nameInput = screen.getByPlaceholderText('应用名称')
    fireEvent.change(codeInput, { target: { value: 'my_app' } })
    fireEvent.change(nameInput, { target: { value: '测试应用' } })
    fireEvent.mouseDown(await screen.findByText('选择归属租户'))
    fireEvent.click(await screen.findByTitle('测试租户'))

    expect(screen.getByRole('checkbox', { name: '用户名 + 密码' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: '邮箱 + 密码' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: '手机号 + 密码' })).toBeChecked()

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() =>
      expect(mockCreateApplication).toHaveBeenCalledWith(
        expect.objectContaining({
          code: 'my_app',
          loginMethods: ['username_password', 'email_password', 'phone_password'],
        }),
      ),
    )
  })

  it('编辑时回显 loginMethods 子集，提交按固定顺序归一', async () => {
    mockGetApplicationPageList.mockResolvedValue({
      list: [{ ...applications[0], appID: 'app-mail', loginMethods: ['email_password'] }],
      total: 1,
    })
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('编辑'))
    const usernameCheckbox = (await screen.findByRole('checkbox', { name: '用户名 + 密码' })) as HTMLInputElement
    const emailCheckbox = screen.getByRole('checkbox', { name: '邮箱 + 密码' }) as HTMLInputElement
    const phoneCheckbox = screen.getByRole('checkbox', { name: '手机号 + 密码' }) as HTMLInputElement
    expect(usernameCheckbox).not.toBeChecked()
    expect(emailCheckbox).toBeChecked()
    expect(phoneCheckbox).not.toBeChecked()

    // 再勾选用户名 + 密码，提交时按 username_password → email_password 固定顺序归一
    fireEvent.click(usernameCheckbox)
    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() =>
      expect(mockUpdateApplication).toHaveBeenCalledWith(
        expect.objectContaining({
          appID: 'app-mail',
          loginMethods: ['username_password', 'email_password'],
        }),
      ),
    )
  })

  it('编辑旧后端缺失 loginMethods 的记录时默认全选并提交全部三项', async () => {
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('编辑'))
    expect(await screen.findByRole('checkbox', { name: '用户名 + 密码' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: '邮箱 + 密码' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: '手机号 + 密码' })).toBeChecked()

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() =>
      expect(mockUpdateApplication).toHaveBeenCalledWith(
        expect.objectContaining({
          appID: 'app-1',
          loginMethods: ['username_password', 'email_password', 'phone_password'],
        }),
      ),
    )
  })

  it('详情 Drawer 按中文标签展示登录方式', async () => {
    const appWithMethods: ApplicationItem = {
      ...applications[0],
      appID: 'app-methods',
      loginMethods: ['username_password', 'email_password'],
    }
    mockGetApplicationPageList.mockResolvedValue({ list: [appWithMethods], total: 1 })
    mockGetApplicationDetail.mockResolvedValue(appWithMethods)
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('平台管理后台'))
    expect(await screen.findByText('用户名 + 密码 / 邮箱 + 密码')).toBeInTheDocument()
  })

  it('详情 Drawer 对空登录方式展示「未开放任何登录方式」', async () => {
    const appWithNoMethods: ApplicationItem = {
      ...applications[0],
      appID: 'app-no-methods',
      loginMethods: [],
    }
    mockGetApplicationPageList.mockResolvedValue({ list: [appWithNoMethods], total: 1 })
    mockGetApplicationDetail.mockResolvedValue(appWithNoMethods)
    render(<ApplicationList />)

    fireEvent.click(await screen.findByText('平台管理后台'))
    expect(await screen.findByText('未开放任何登录方式')).toBeInTheDocument()
  })
})
