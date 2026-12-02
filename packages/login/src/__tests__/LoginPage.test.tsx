import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, fireEvent, cleanup } from '@testing-library/react'
import { LoginPage } from '../LoginPage'
import type { OIDCLoginResp, OIDCLoginConfigResp } from '../types'

// 被 mock 的 API 层：LoginPage 只通过 ../api 与 ../config 触达外部世界。
const apiMock = vi.hoisted(() => ({
  oidcLogin: vi.fn(),
  oidcSelectTenant: vi.fn(),
  oidcChangePassword: vi.fn(),
  registerPerson: vi.fn(),
  createTenant: vi.fn(),
  getLoginConfig: vi.fn(),
  installRedirectForError: vi.fn(() => null as string | null),
}))

vi.mock('../api', () => apiMock)
const configMock = vi.hoisted(() => ({
  ensureRuntimeConfig: vi.fn(async () => ({})),
  // 缺 authRequestID 时 LoginPage 依据它决定跳转目标，默认不配（走"显示说明"分支）。
  getRuntimeConfig: vi.fn((): unknown => null),
  setAppBase: vi.fn(),
  appPath: (p: string) => p,
}))

vi.mock('../config', () => configMock)

/** 设置当前 URL 的查询串（authRequestID 读取来源）。 */
function setSearch(search: string) {
  window.history.replaceState({}, '', `/${search ? '?' + search : ''}`)
}

beforeEach(() => {
  Object.values(apiMock).forEach((fn) => {
    if (typeof fn === 'function' && 'mockReset' in fn) (fn as ReturnType<typeof vi.fn>).mockReset()
  })
  apiMock.installRedirectForError.mockReturnValue(null)
  apiMock.getLoginConfig.mockResolvedValue({ allowPersonCreateTenant: false } as OIDCLoginConfigResp)
  configMock.getRuntimeConfig.mockReset()
  configMock.getRuntimeConfig.mockReturnValue(null)
})

afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
})

describe('LoginPage', () => {
  // ① 无 authRequestID（直接打开 /login）是**死路**，2026-12-02 修正为自动跳控制台入口。
  // 未下发入口时给一句说明，不再同时弹"缺少 ID"和"请求无效"两条互相矛盾的红框。
  it('①a 无 authRequestID 且未配置控制台入口 → 单条说明，不出现旧的双红框文案', async () => {
    setSearch('')
    render(<LoginPage />)
    await waitFor(() =>
      expect(screen.getAllByText(/登录需要由应用发起授权请求，请从管理控制台重新进入/).length).toBeGreaterThan(0),
    )
    expect(screen.queryByText(/认证请求无效/)).toBeNull()
    expect(screen.queryByText(/缺少认证请求 ID/)).toBeNull()
  })

  it('①b 无 authRequestID 且下发了控制台入口 → 自动整页跳转到入口', async () => {
    setSearch('')
    configMock.getRuntimeConfig.mockReturnValue({
      consoles: { platformAdminWeb: 'https://iam-platform.example.com' },
    } as never)
    const replace = vi.fn()
    const original = window.location
    // jsdom 不允许直接改 location；测试用一个可写影子对象只为断言跳转目标。
    delete (window as unknown as { location?: unknown }).location
    window.location = { ...original, replace, search: '', pathname: '/' }
    try {
      render(<LoginPage />)
      await waitFor(() => expect(replace).toHaveBeenCalledWith('https://iam-platform.example.com'))
    } finally {
      window.location = original
    }
  })

  it('② 登录成功 → 走 onLoggedIn(continueURL)', async () => {
    setSearch('authRequestID=req-1')
    apiMock.oidcLogin.mockResolvedValue({ continueURL: 'https://app/callback?code=abc' } as OIDCLoginResp)
    const onLoggedIn = vi.fn()
    render(<LoginPage onLoggedIn={onLoggedIn} />)

    fireEvent.change(screen.getByPlaceholderText('请输入用户名'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByPlaceholderText('请输入密码'), { target: { value: 'secret' } })
    fireEvent.click(screen.getByRole('button', { name: /登\s*录/ }))

    await waitFor(() => expect(onLoggedIn).toHaveBeenCalledWith('https://app/callback?code=abc'))
    expect(apiMock.oidcLogin).toHaveBeenCalledWith({ authRequestID: 'req-1', identifier: 'admin', password: 'secret' })
  })

  it('③ 登录失败时展示后端错误文案', async () => {
    setSearch('authRequestID=req-1')
    apiMock.oidcLogin.mockRejectedValue(new Error('账号或密码错误'))
    render(<LoginPage />)

    fireEvent.change(screen.getByPlaceholderText('请输入用户名'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByPlaceholderText('请输入密码'), { target: { value: 'bad' } })
    fireEvent.click(screen.getByRole('button', { name: /登\s*录/ }))

    await waitFor(() => expect(screen.getByText('账号或密码错误')).toBeTruthy())
  })

  it('④a 临时密码 → 进入改密分支（显示「设置新密码」）', async () => {
    setSearch('authRequestID=req-1')
    apiMock.oidcLogin.mockResolvedValue({ requiresPasswordChange: true } as OIDCLoginResp)
    render(<LoginPage />)

    fireEvent.change(screen.getByPlaceholderText('请输入用户名'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByPlaceholderText('请输入密码'), { target: { value: 'temp' } })
    fireEvent.click(screen.getByRole('button', { name: /登\s*录/ }))

    await waitFor(() => expect(screen.getByRole('button', { name: /设置新密码/ })).toBeTruthy())
    expect(screen.getByText(/首次登录需修改初始密码/)).toBeTruthy()
  })

  it('④b requiresTenantSelection → 进入选租户分支', async () => {
    setSearch('authRequestID=req-1')
    apiMock.oidcLogin.mockResolvedValue({
      requiresTenantSelection: true,
      tenants: [
        { tenantID: 't1', name: 'Acme 公司' },
        { tenantID: 't2', name: 'Globex 集团' },
      ],
    } as OIDCLoginResp)
    render(<LoginPage />)

    fireEvent.change(screen.getByPlaceholderText('请输入用户名'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByPlaceholderText('请输入密码'), { target: { value: 'secret' } })
    fireEvent.click(screen.getByRole('button', { name: /登\s*录/ }))

    await waitFor(() => expect(screen.getByText('请选择要登录的组织/租户')).toBeTruthy())
    expect(screen.getByText('Acme 公司')).toBeTruthy()
    expect(screen.getByText('Globex 集团')).toBeTruthy()
  })

  it('④c personID 零租户且允许建租户 → 进入建租户分支', async () => {
    setSearch('authRequestID=req-1')
    apiMock.oidcLogin.mockResolvedValue({
      continueURL: '',
      personID: 'p1',
      allowPersonCreateTenant: true,
      tenants: [],
    } as OIDCLoginResp)
    render(<LoginPage />)

    fireEvent.change(screen.getByPlaceholderText('请输入用户名'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByPlaceholderText('请输入密码'), { target: { value: 'secret' } })
    fireEvent.click(screen.getByRole('button', { name: /登\s*录/ }))

    await waitFor(() => expect(screen.getByPlaceholderText('例如：Acme 公司')).toBeTruthy())
    expect(screen.getByRole('button', { name: /创建租户/ })).toBeTruthy()
  })

  it('辅助：选中租户后点击「进入」→ 走 onLoggedIn', async () => {
    setSearch('authRequestID=req-1')
    apiMock.oidcLogin.mockResolvedValue({
      requiresTenantSelection: true,
      tenants: [{ tenantID: 't1', name: 'Acme 公司' }],
    } as OIDCLoginResp)
    apiMock.oidcSelectTenant.mockResolvedValue({ continueURL: 'https://app/cb?code=xyz' } as OIDCLoginResp)
    const onLoggedIn = vi.fn()
    render(<LoginPage onLoggedIn={onLoggedIn} />)

    fireEvent.change(screen.getByPlaceholderText('请输入用户名'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByPlaceholderText('请输入密码'), { target: { value: 'secret' } })
    fireEvent.click(screen.getByRole('button', { name: /登\s*录/ }))

    await waitFor(() => expect(screen.getByText('Acme 公司')).toBeTruthy())
    fireEvent.click(screen.getByRole('radio'))
    fireEvent.click(screen.getByRole('button', { name: /进\s*入/ }))

    await waitFor(() => expect(onLoggedIn).toHaveBeenCalledWith('https://app/cb?code=xyz'))
    expect(apiMock.oidcSelectTenant).toHaveBeenCalledWith({ authRequestID: 'req-1', tenantID: 't1' })
  })
})
