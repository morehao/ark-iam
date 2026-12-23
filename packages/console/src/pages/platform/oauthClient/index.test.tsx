import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import type { OAuthClientDetail as OAuthClientDetailType, OAuthClientItem } from '@ark-iam/types'
import { OAUTH_CLIENT_DETAIL_ROUTE, OAUTH_CLIENT_LIST_PATH, oauthClientDetailPath } from '../../../routes'

const mockGetOAuthClientPageList = vi.fn()
const mockGetOAuthClientDetail = vi.fn()
const mockListOAuthSecrets = vi.fn()
const mockCreateOAuthClient = vi.fn()
const mockUpdateOAuthClient = vi.fn()
vi.mock('@ark-iam/api', () => ({
  createOAuthClient: (...args: unknown[]) => mockCreateOAuthClient(...args),
  createOAuthSecret: vi.fn(),
  deleteOAuthClient: vi.fn(),
  deleteOAuthSecret: vi.fn(),
  getApplicationPageList: vi.fn(),
  getOAuthClientDetail: (...args: unknown[]) => mockGetOAuthClientDetail(...args),
  getOAuthClientPageList: (...args: unknown[]) => mockGetOAuthClientPageList(...args),
  listOAuthSecrets: (...args: unknown[]) => mockListOAuthSecrets(...args),
  updateOAuthClient: (...args: unknown[]) => mockUpdateOAuthClient(...args),
}))

const OAuthClientList = (await import('./index')).default
const OAuthClientDetail = (await import('./Detail')).default

const createdAt = 1789142400
const updatedAt = 1789228800
/** 内置客户端的客户端编码（= OIDC client_id，种子写入 model.SeedBuiltinClientPlatformAdminWeb）。 */
const clientCode = 'platform_admin_web'
/** 所属应用名称（后端列表/详情回填 appName）。 */
const appName = '平台管理后台'

const clients: OAuthClientItem[] = [
  {
    applicationClientID: '01a09372-0000-7000-8000-00000000f153',
    appID: '01a09372-0000-7000-8000-00000000a2b2',
    appName,
    code: clientCode,
    name: '平台管理后台客户端',
    source: 'builtin',
    status: 'enable',
    grantTypes: ['authorization_code', 'refresh_token'],
    tokenEndpointAuthMethod: 'none',
    createdAt,
    updatedAt,
  },
]

const detail: OAuthClientDetailType = {
  ...clients[0],
  tenantID: '01a09372-0000-7000-8000-00000000c001',
  redirectURIs: ['http://localhost:4001/auth/callback'],
  postLogoutRedirectURIs: ['http://localhost:4001/login'],
  backChannelLogoutURI: 'http://localhost:8100/oidc/bc-logout/platform',
  loginPageURL: '',
  noAppAccessPageURL: '',
  loggedOutPageURL: '',
  responseTypes: ['code'],
  allowedOrigins: [],
  requirePKCE: 'enable',
  requireAuthTime: 'disable',
  defaultScopes: ['openid', 'profile', 'email'],
  accessTokenTTL: 900,
  refreshTokenTTL: 2592000,
}

/** 按真实路由注册列表与详情（path 取自 routes.ts，与 App.tsx 同一真相源）。 */
function renderApp(initialEntry: string) {
  return render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <Routes>
        <Route path={OAUTH_CLIENT_LIST_PATH} element={<OAuthClientList />} />
        <Route path={OAUTH_CLIENT_DETAIL_ROUTE} element={<OAuthClientDetail />} />
      </Routes>
    </MemoryRouter>,
  )
}

beforeEach(() => {
  mockGetOAuthClientPageList.mockReset().mockResolvedValue({ list: clients, total: clients.length })
  mockGetOAuthClientDetail.mockReset().mockResolvedValue(detail)
  mockListOAuthSecrets.mockReset().mockResolvedValue({ total: 0, secrets: [] })
  mockCreateOAuthClient.mockReset().mockResolvedValue({ applicationClientID: 'c-2', code: 'iam_client' })
  mockUpdateOAuthClient.mockReset().mockResolvedValue(undefined)
})

/**
 * 客户端编码即 OIDC client_id，由创建方填写，规则与后端 model.ClientCodePattern 同口径
 * （小写字母开头，仅含小写字母与下划线；禁数字与连字符）。
 * 回归背景：此前创建请求里根本没有 code，编码由服务端随机生成（uuid 带连字符），
 * 库里因此出现连字符 client_id；现在前端必须与后端各校验一份。
 */
describe('新建客户端的编码校验', () => {
  it('编码只接受小写字母与下划线，非法值不发创建请求', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByRole('button', { name: /新建客户端/ }))

    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_client')
    const nameInput = screen.getByPlaceholderText('客户端名称')
    const modal = document.querySelector('.ant-modal') as HTMLElement
    const submit = () => fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    // 连字符 / 数字都不合法：表单层拦下，不发创建请求
    for (const badCode of ['platform-admin-web', 'client1']) {
      fireEvent.change(codeInput, { target: { value: badCode } })
      fireEvent.change(nameInput, { target: { value: '接入客户端' } })
      submit()
      expect(await screen.findByText('以小写字母开头，仅含小写字母与下划线')).toBeInTheDocument()
      expect(mockCreateOAuthClient).not.toHaveBeenCalled()
    }

    // 合法编码不再触发编码校验错误（提交仍会因"未选所属应用"被拦，与本用例无关）
    fireEvent.change(codeInput, { target: { value: 'iam_client' } })
    submit()
    await waitFor(() =>
      expect(screen.queryByText('以小写字母开头，仅含小写字母与下划线')).not.toBeInTheDocument(),
    )
    expect(mockCreateOAuthClient).not.toHaveBeenCalled()
  })
})

/**
 * 客户端编码（= client_id）可改，但**内置客户端保持只读**：它同时是网关 aud 白名单与前端
 * 构建期默认值的取值来源，从控制台改名会当场把该控制台锁死且界面无法自救。
 * 回归背景：编码一度在编辑态完全隐藏（后端 Update 也不收入参），现改为可编辑 + 内置只读。
 */
describe('编辑态客户端编码的可写性', () => {
  it('内置客户端编码置灰且回显当前值', async () => {
    mockGetOAuthClientPageList.mockResolvedValue({ list: clients, total: clients.length })
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_client')
    expect(codeInput).toBeDisabled()
    expect(codeInput).toHaveValue(clientCode)
  })

  it('用户自建客户端编码可改且回显当前值', async () => {
    const custom: OAuthClientItem = {
      ...clients[0], applicationClientID: 'c-custom', code: 'my_client', name: '自建客户端', source: 'third_party',
    }
    mockGetOAuthClientPageList.mockResolvedValue({ list: [custom], total: 1 })
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const codeInput = await screen.findByPlaceholderText('唯一编码，如 iam_client')
    await waitFor(() => expect(codeInput).not.toBeDisabled())
    expect(codeInput).toHaveValue('my_client')
  })
})

describe('OAuth 客户端列表', () => {
  /**
   * 回归：客户端编码列展示的是 OIDC client_id（后端 DTO/DB 字段名都是 `code`，列名与字段名同构）。
   * 曾因前端读 `clientID` 而字段缺失，整列渲染成 '-'（内置客户端的可读 client_id 全部不可见）。
   */
  it('客户端编码 列展示后端 code（OIDC client_id）', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    expect(await screen.findByText(clientCode)).toBeInTheDocument()
    // 表头在 antd 内部会渲染多份（度量行），只断言存在
    expect(screen.getAllByText('客户端编码').length).toBeGreaterThan(0)
  })

  /** 所属应用列展示应用名称（后端回填 appName），不再展示内部 appID。 */
  it('所属应用列展示应用名称', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    expect(await screen.findByText(appName)).toBeInTheDocument()
    expect(screen.queryByText(clients[0].appID)).not.toBeInTheDocument()
  })

  /** 列顺序：名称在客户端编码之前（列表页主键在前、编码其次）。 */
  it('名称列排在客户端编码列之前', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    await screen.findByText(clientCode)
    const headers = screen.getAllByRole('columnheader').map((th) => th.textContent)
    expect(headers.indexOf('名称')).toBeGreaterThanOrEqual(0)
    expect(headers.indexOf('名称')).toBeLessThan(headers.indexOf('客户端编码'))
  })

  /**
   * 回归：点名称必须能进详情。
   * 曾因跳转写成 `/oauthClient/{id}`（驼峰）而 App.tsx 注册的是 `/oauth-client/:id`，
   * 路由不匹配 → 详情渲染空白。本用例用 routes.ts 的真实 path 注册路由并按名称点击跳转。
   */
  it('点击名称进入详情页', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText(clients[0].name))

    // 详情页独有元素（返回列表 + 密钥管理卡片）
    expect(await screen.findByRole('button', { name: /返回列表/ })).toBeInTheDocument()
    expect(mockGetOAuthClientDetail).toHaveBeenCalledWith(clients[0].applicationClientID)
    expect(await screen.findByText('密钥管理')).toBeInTheDocument()
  })
})

describe('OAuth 客户端详情', () => {
  it('客户端编码 展示后端 code（OIDC client_id）', async () => {
    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    expect(await screen.findByText('客户端编码')).toBeInTheDocument()
    expect(await screen.findByText(clientCode)).toBeInTheDocument()
  })

  it('所属应用展示应用名称', async () => {
    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    expect(await screen.findByText('所属应用')).toBeInTheDocument()
    expect(await screen.findByText(appName)).toBeInTheDocument()
  })

  /** 返回列表按钮必须回到列表路由（曾误写为 /oauthClient）。 */
  it('返回列表回到列表页', async () => {
    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    fireEvent.click(await screen.findByRole('button', { name: /返回列表/ }))

    expect(await screen.findByRole('button', { name: /新建客户端/ })).toBeInTheDocument()
  })
})

/**
 * 内置客户端（source=builtin，client_id 是网关 aud 白名单与前端构建期默认值的来源）禁删：
 * 前端把「删除」置灰保留展示（不隐藏），后端 svcapplicationclient.Delete 以
 * ApplicationClientBuiltInErr 兜底。
 */
describe('内置客户端不可删除', () => {
  it('内置客户端行的「删除」置灰不可点', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    expect(await screen.findByText(clientCode)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /删除/ })).toBeDisabled()
  })

  it('第三方客户端行的「删除」可点', async () => {
    const custom: OAuthClientItem = {
      ...clients[0], applicationClientID: 'c-custom', code: 'my_client', name: '自建客户端', source: 'third_party',
    }
    mockGetOAuthClientPageList.mockResolvedValue({ list: [custom], total: 1 })

    renderApp(OAUTH_CLIENT_LIST_PATH)

    expect(await screen.findByText('my_client')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /删除/ })).not.toBeDisabled()
  })
})

/**
 * 协议参数此前在控制台完全无法维护（表单只有 所属应用/编码/名称/认证方式/状态）：
 * 创建出来的客户端是空壳（redirect_uris、grant_types、response_types、default_scopes 全为 []），
 * 授权请求被 OP 以 "The requested redirect_uri is missing in the client configuration" 拒绝；
 * 而编辑接口是全量覆盖，界面回传不了的字段会被再次清空。
 */
describe('客户端协议参数（回调地址 / 授权类型 / Scopes / PKCE）', () => {
  /** 列表行只有摘要字段，协议参数必须从详情接口回填 */
  it('编辑态回显详情里的回调地址、后端登出地址与 PKCE', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))

    expect(await screen.findByDisplayValue('http://localhost:4001/auth/callback')).toBeInTheDocument()
    expect(screen.getByDisplayValue('http://localhost:8100/oidc/bc-logout/platform')).toBeInTheDocument()
    const modal = document.querySelector('.ant-modal') as HTMLElement
    const switches = within(modal).getAllByRole('switch')
    expect(switches[0]).toHaveAttribute('aria-checked', 'true') // 强制 PKCE
    expect(switches[1]).toHaveAttribute('aria-checked', 'false') // 需要 auth_time
  })

  it('提交时把协议参数一并回传，避免全量覆盖把回调地址/Scopes/TTL 清空', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    await screen.findByDisplayValue('http://localhost:4001/auth/callback')
    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() => expect(mockUpdateOAuthClient).toHaveBeenCalledTimes(1))
    const payload = mockUpdateOAuthClient.mock.calls[0][0] as Record<string, unknown>
    expect(payload.applicationClientID).toBe(clients[0].applicationClientID)
    expect(payload.redirectURIs).toEqual(['http://localhost:4001/auth/callback'])
    expect(payload.postLogoutRedirectURIs).toEqual(['http://localhost:4001/login'])
    expect(payload.backChannelLogoutURI).toBe('http://localhost:8100/oidc/bc-logout/platform')
    expect(payload.grantTypes).toEqual(['authorization_code', 'refresh_token'])
    expect(payload.responseTypes).toEqual(['code'])
    expect(payload.defaultScopes).toEqual(['openid', 'profile', 'email'])
    expect(payload.requirePKCE).toBe('enable')
    expect(payload.requireAuthTime).toBe('disable')
    expect(payload.accessTokenTTL).toBe(900)
    expect(payload.refreshTokenTTL).toBe(2592000)
  })

  /** 新建时预填与后端列默认值同口径的缺省值，开箱不会产生空 grant_types/response_types/Scopes */
  it('新建态预填授权类型/响应类型/Scopes 默认值', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByRole('button', { name: /新建客户端/ }))
    const modal = document.querySelector('.ant-modal') as HTMLElement

    expect(await within(modal).findByTitle('authorization_code')).toBeInTheDocument()
    expect(within(modal).getByTitle('code')).toBeInTheDocument()
    expect(within(modal).getByTitle('openid')).toBeInTheDocument()
    expect(within(modal).getByTitle('profile')).toBeInTheDocument()
    expect(within(modal).getByTitle('email')).toBeInTheDocument()
  })
})

/**
 * 自定义登录页（设计稿 D6）：空串 = 使用统一登录页；非空必须与已登记的 HTTPS 回调地址同源。
 * 编辑接口是全量覆盖，initialValues / payload 必须同时带上 loginPageURL，否则保存会把已配置的地址清空。
 */
describe('自定义登录页地址（loginPageURL）', () => {
  const customClient: OAuthClientItem = {
    ...clients[0],
    applicationClientID: 'c-custom',
    code: 'my_client',
    name: '自建客户端',
    source: 'third_party',
  }
  const customDetail: OAuthClientDetailType = {
    ...detail,
    ...customClient,
    redirectURIs: ['https://app.example.com/auth/callback'],
    loginPageURL: 'https://app.example.com/login',
  }
  const loginPageHelp = '留空 = 使用统一登录页；必须与该客户端已登记的 HTTPS 回调地址同源'

  beforeEach(() => {
    mockGetOAuthClientPageList.mockResolvedValue({ list: [customClient], total: 1 })
    mockGetOAuthClientDetail.mockResolvedValue(customDetail)
  })

  it('编辑态回填详情值，提交时原样带回', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const loginPageInput = await screen.findByPlaceholderText('https://app.example.com/login')
    await waitFor(() => expect(loginPageInput).toHaveValue('https://app.example.com/login'))
    expect(screen.getByText('自定义登录页地址')).toBeInTheDocument()
    expect(screen.getByText(loginPageHelp)).toBeInTheDocument()

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() => expect(mockUpdateOAuthClient).toHaveBeenCalledTimes(1))
    const payload = mockUpdateOAuthClient.mock.calls[0][0] as Record<string, unknown>
    expect(payload.loginPageURL).toBe('https://app.example.com/login')
  })

  it('清空后提交空串（回落统一登录页）', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const loginPageInput = await screen.findByPlaceholderText('https://app.example.com/login')
    await waitFor(() => expect(loginPageInput).toHaveValue('https://app.example.com/login'))
    fireEvent.change(loginPageInput, { target: { value: '' } })

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() => expect(mockUpdateOAuthClient).toHaveBeenCalledTimes(1))
    const payload = mockUpdateOAuthClient.mock.calls[0][0] as Record<string, unknown>
    expect(payload.loginPageURL).toBe('')
  })

  it('非法 URL 被表单拦下，不发更新请求', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const loginPageInput = await screen.findByPlaceholderText('https://app.example.com/login')
    await waitFor(() => expect(loginPageInput).toHaveValue('https://app.example.com/login'))
    fireEvent.change(loginPageInput, { target: { value: 'not-a-url' } })

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    expect(await screen.findByText('请输入合法的 URL')).toBeInTheDocument()
    expect(mockUpdateOAuthClient).not.toHaveBeenCalled()
  })

  it('详情页展示自定义登录页地址', async () => {
    mockGetOAuthClientDetail.mockResolvedValue(customDetail)

    renderApp(oauthClientDetailPath(customClient.applicationClientID))

    const label = await screen.findByText('自定义登录页地址')
    const row = label.closest('tr') as HTMLElement
    expect(within(row).getByText('https://app.example.com/login')).toBeInTheDocument()
  })

  it('详情页未配置时显示 -', async () => {
    mockGetOAuthClientDetail.mockResolvedValue({ ...customDetail, loginPageURL: '' })
    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    const label = await screen.findByText('自定义登录页地址')
    const row = label.closest('tr') as HTMLElement
    expect(within(row).getByText('-')).toBeInTheDocument()
  })
})

/**
 * 无应用准入提示页地址 / 登出落地页地址：与 loginPageURL 同款（per-client 独立 URL，空串 = 平台默认页）。
 * 编辑接口是全量覆盖，initialValues / payload 必须同时带上两个字段，否则保存会把已配置的地址清空。
 */
describe('无应用准入提示页地址 / 登出落地页地址', () => {
  const customClient: OAuthClientItem = {
    ...clients[0],
    applicationClientID: 'c-custom',
    code: 'my_client',
    name: '自建客户端',
    source: 'third_party',
  }
  const customDetail: OAuthClientDetailType = {
    ...detail,
    ...customClient,
    redirectURIs: ['https://app.example.com/auth/callback'],
    noAppAccessPageURL: 'https://app.example.com/no-access',
    loggedOutPageURL: 'https://app.example.com/logged-out',
  }
  const pageHelp = '留空 = 使用平台默认页面；须与该客户端已登记的 HTTPS 回调地址同源'

  beforeEach(() => {
    mockGetOAuthClientPageList.mockResolvedValue({ list: [customClient], total: 1 })
    mockGetOAuthClientDetail.mockResolvedValue(customDetail)
  })

  it('编辑态回填详情值，提交时原样带回', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const noAppAccessInput = await screen.findByPlaceholderText('https://app.example.com/no-access')
    const loggedOutInput = screen.getByPlaceholderText('https://app.example.com/logged-out')
    await waitFor(() => expect(noAppAccessInput).toHaveValue('https://app.example.com/no-access'))
    expect(loggedOutInput).toHaveValue('https://app.example.com/logged-out')
    expect(screen.getByText('无应用准入提示页地址')).toBeInTheDocument()
    expect(screen.getByText('登出落地页地址')).toBeInTheDocument()
    expect(screen.getAllByText(pageHelp)).toHaveLength(2)

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() => expect(mockUpdateOAuthClient).toHaveBeenCalledTimes(1))
    const payload = mockUpdateOAuthClient.mock.calls[0][0] as Record<string, unknown>
    expect(payload.noAppAccessPageURL).toBe('https://app.example.com/no-access')
    expect(payload.loggedOutPageURL).toBe('https://app.example.com/logged-out')
  })

  it('清空后提交空串（回落平台默认页）', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const noAppAccessInput = await screen.findByPlaceholderText('https://app.example.com/no-access')
    const loggedOutInput = screen.getByPlaceholderText('https://app.example.com/logged-out')
    await waitFor(() => expect(noAppAccessInput).toHaveValue('https://app.example.com/no-access'))
    fireEvent.change(noAppAccessInput, { target: { value: '' } })
    fireEvent.change(loggedOutInput, { target: { value: '' } })

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    await waitFor(() => expect(mockUpdateOAuthClient).toHaveBeenCalledTimes(1))
    const payload = mockUpdateOAuthClient.mock.calls[0][0] as Record<string, unknown>
    expect(payload.noAppAccessPageURL).toBe('')
    expect(payload.loggedOutPageURL).toBe('')
  })

  it('非法 URL 被表单拦下，不发更新请求', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const noAppAccessInput = await screen.findByPlaceholderText('https://app.example.com/no-access')
    await waitFor(() => expect(noAppAccessInput).toHaveValue('https://app.example.com/no-access'))
    fireEvent.change(noAppAccessInput, { target: { value: 'not-a-url' } })

    const modal = document.querySelector('.ant-modal') as HTMLElement
    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)

    expect(await screen.findByText('请输入合法的 URL')).toBeInTheDocument()
    expect(mockUpdateOAuthClient).not.toHaveBeenCalled()
  })

  it('详情页展示无应用准入提示页地址与登出落地页地址', async () => {
    mockGetOAuthClientDetail.mockResolvedValue(customDetail)

    renderApp(oauthClientDetailPath(customClient.applicationClientID))

    const noAppAccessLabel = await screen.findByText('无应用准入提示页地址')
    // 两字段同处一行 Descriptions（bordered：label 是 th、值是紧邻的 td），按单元格定位
    const noAppAccessCell = noAppAccessLabel.closest('th')?.nextElementSibling as HTMLElement
    expect(noAppAccessCell).toHaveTextContent('https://app.example.com/no-access')

    const loggedOutLabel = screen.getByText('登出落地页地址')
    const loggedOutCell = loggedOutLabel.closest('th')?.nextElementSibling as HTMLElement
    expect(loggedOutCell).toHaveTextContent('https://app.example.com/logged-out')
  })

  it('详情页未配置时显示 -', async () => {
    mockGetOAuthClientDetail.mockResolvedValue({ ...customDetail, noAppAccessPageURL: '', loggedOutPageURL: '' })
    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    const noAppAccessLabel = await screen.findByText('无应用准入提示页地址')
    const noAppAccessCell = noAppAccessLabel.closest('th')?.nextElementSibling as HTMLElement
    expect(noAppAccessCell).toHaveTextContent('-')

    const loggedOutLabel = screen.getByText('登出落地页地址')
    const loggedOutCell = loggedOutLabel.closest('th')?.nextElementSibling as HTMLElement
    expect(loggedOutCell).toHaveTextContent('-')
  })
})

/**
 * D3 回归（P3 枚举契约）：requirePKCE/requireAuthTime 由 Go bool 改为字符串枚举 enable/disable。
 * 详情页若写成 `detail.requirePKCE ? …`，'disable' 是恒真值 → 永远显示"是"；必须判 `=== 'enable'`。
 */
describe('详情页 PKCE 展示', () => {
  it("requirePKCE='enable' 显示\"是\"", async () => {
    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    const label = await screen.findByText('强制 PKCE')
    // bordered 布局下标签是 th、内容是同级 td：按所在行（tr）定位，不能按单元格容器定位
    const row = label.closest('tr') as HTMLElement
    expect(within(row).getByText('是')).toBeInTheDocument()
  })

  it("requirePKCE='disable' 显示\"否\"（枚举真值判断回归）", async () => {
    // 机密客户端按 requirePKCE 策略展示（'disable' 是字符串枚举，须显式判 'enable'）
    mockGetOAuthClientDetail.mockResolvedValue({
      ...detail,
      tokenEndpointAuthMethod: 'client_secret_basic',
      requirePKCE: 'disable',
      requireAuthTime: 'enable',
    })

    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    const pkceRow = (await screen.findByText('强制 PKCE')).closest('tr') as HTMLElement
    expect(within(pkceRow).getByText('否')).toBeInTheDocument()

    const authTimeRow = (await screen.findByText('需要 auth_time')).closest('tr') as HTMLElement
    expect(within(authTimeRow).getByText('是')).toBeInTheDocument()
  })

  it('公共客户端（tokenEndpointAuthMethod=none）即使存量 requirePKCE=disable，详情也显示“是”', async () => {
    mockGetOAuthClientDetail.mockResolvedValue({
      ...detail,
      tokenEndpointAuthMethod: 'none',
      requirePKCE: 'disable',
    })

    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    const pkceRow = (await screen.findByText('强制 PKCE')).closest('tr') as HTMLElement
    expect(within(pkceRow).getByText('是')).toBeInTheDocument()
  })
})

/**
 * 方案 C 的客户端侧交互：
 * - 公共客户端（none）恒强制 PKCE：表单开关固定开启并置灰（与是否内置无关）；
 * - 机密客户端默认开启、允许显式关闭；
 * - 新建表单默认机密客户端 → 强制 PKCE 默认开启且可改。
 */
describe('公共客户端强制 PKCE / 机密客户端可显式关闭', () => {
  it('新建客户端默认机密形态：强制 PKCE 默认开启且可改', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByRole('button', { name: /新建客户端/ }))
    const modal = document.querySelector('.ant-modal') as HTMLElement
    const label = await within(modal).findByText('强制 PKCE')
    const sw = label.closest('.ant-form-item')?.querySelector('.ant-switch') as HTMLElement
    expect(sw).toHaveClass('ant-switch-checked')
    expect(sw).not.toBeDisabled()
  })

  it('第三方公共客户端：强制 PKCE 置灰且开启，认证方式仍可改', async () => {
    const custom: OAuthClientItem = {
      ...clients[0],
      applicationClientID: 'c-public',
      code: 'public_client',
      name: '第三方公共客户端',
      source: 'third_party',
      tokenEndpointAuthMethod: 'none',
    }
    mockGetOAuthClientPageList.mockResolvedValue({ list: [custom], total: 1 })
    mockGetOAuthClientDetail.mockResolvedValue({ ...detail, ...custom })

    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    await screen.findByDisplayValue('http://localhost:4001/auth/callback')
    const modal = document.querySelector('.ant-modal') as HTMLElement
    const label = await within(modal).findByText('强制 PKCE')
    const sw = label.closest('.ant-form-item')?.querySelector('.ant-switch') as HTMLElement
    expect(sw).toHaveClass('ant-switch-checked')
    expect(sw).toBeDisabled()

    const authMethodItem = (await within(modal).findByText('令牌端点认证方式')).closest('.ant-form-item') as HTMLElement
    expect(authMethodItem.querySelector('.ant-select-disabled')).toBeNull()
  })

  it('机密第三方客户端可关闭强制 PKCE，提交 requirePKCE=disable', async () => {
    const custom: OAuthClientItem = {
      ...clients[0],
      applicationClientID: 'c-conf',
      code: 'conf_client',
      name: '机密第三方客户端',
      source: 'third_party',
      tokenEndpointAuthMethod: 'client_secret_basic',
    }
    mockGetOAuthClientPageList.mockResolvedValue({ list: [custom], total: 1 })
    mockGetOAuthClientDetail.mockResolvedValue({
      ...detail,
      ...custom,
      tokenEndpointAuthMethod: 'client_secret_basic',
      requirePKCE: 'enable',
    })

    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    await screen.findByDisplayValue('http://localhost:4001/auth/callback')
    const modal = document.querySelector('.ant-modal') as HTMLElement
    const label = await within(modal).findByText('强制 PKCE')
    const sw = label.closest('.ant-form-item')?.querySelector('.ant-switch') as HTMLElement
    expect(sw).not.toBeDisabled()
    expect(sw).toHaveClass('ant-switch-checked')
    fireEvent.click(sw)

    fireEvent.click(modal.querySelector('.ant-modal-footer .ant-btn-primary') as HTMLElement)
    await waitFor(() => expect(mockUpdateOAuthClient).toHaveBeenCalledTimes(1))
    const payload = mockUpdateOAuthClient.mock.calls[0][0] as Record<string, unknown>
    expect(payload.requirePKCE).toBe('disable')
  })
})

/**
 * 客户端类型不变式的控制台侧收口（后端 svcapplicationclient 同步拒写，报 100825）。
 *
 * 内置控制台是纯浏览器 SPA：必须保持 token_endpoint_auth_method=none + 强制 PKCE。
 * RFC 6749 §10.1 禁止为 user-agent 类客户端签发/要求客户端凭据，RFC 10017 §6.3.3.1 要求
 * 浏览器客户端登记为 public 且授权服务器不得对其要求客户端认证；而在工程上，改成机密客户端
 * 会当场锁死该控制台——前端只传 client_id、不持密钥，token 端点要求认证 → 登录与静默续期
 * 全部 invalid_client，修复入口又恰在被锁死的控制台内部。
 */
describe('内置客户端的认证方式与强制 PKCE 置灰', () => {
  it('编辑内置客户端时「令牌端点认证方式」与「强制 PKCE」均不可改', async () => {
    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const modal = document.querySelector('.ant-modal') as HTMLElement

    const authMethodLabel = await within(modal).findByText('令牌端点认证方式')
    const authMethodItem = authMethodLabel.closest('.ant-form-item') as HTMLElement
    expect(authMethodItem.querySelector('.ant-select-disabled')).not.toBeNull()

    expect(within(modal).getAllByRole('switch')[0]).toBeDisabled() // 强制 PKCE
  })

  it('第三方客户端的认证方式保持可改（收口不得误伤自建客户端）', async () => {
    const custom: OAuthClientItem = {
      ...clients[0],
      applicationClientID: 'c-custom',
      code: 'my_client',
      name: '自建客户端',
      source: 'third_party',
      tokenEndpointAuthMethod: 'client_secret_basic',
    }
    mockGetOAuthClientPageList.mockResolvedValue({ list: [custom], total: 1 })
    mockGetOAuthClientDetail.mockResolvedValue({
      ...detail,
      applicationClientID: 'c-custom',
      source: 'third_party',
      tokenEndpointAuthMethod: 'client_secret_basic',
    })

    renderApp(OAUTH_CLIENT_LIST_PATH)

    fireEvent.click(await screen.findByText('编辑'))
    const modal = document.querySelector('.ant-modal') as HTMLElement

    const authMethodLabel = await within(modal).findByText('令牌端点认证方式')
    const authMethodItem = authMethodLabel.closest('.ant-form-item') as HTMLElement
    expect(authMethodItem.querySelector('.ant-select-disabled')).toBeNull()
    expect(within(modal).getAllByRole('switch')[0]).not.toBeDisabled()
  })
})

/**
 * 公共客户端（none）不签发也不使用客户端密钥（后端 CreateSecret 报 100826）：
 * 这类客户端的代码会下发给每个用户，密钥无处安全保存，且令牌端点不会向其索取认证。
 */
describe('公共客户端不提供密钥入口', () => {
  it('token_endpoint_auth_method=none 时不展示「新建密钥」并给出说明', async () => {
    renderApp(oauthClientDetailPath(clients[0].applicationClientID)) // detail 即内置 public 客户端

    expect(
      await screen.findByText('公共客户端（token_endpoint_auth_method = none）不支持客户端密钥'),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /新建密钥/ })).not.toBeInTheDocument()
  })

  it('机密客户端仍可新建密钥', async () => {
    mockGetOAuthClientDetail.mockResolvedValue({ ...detail, tokenEndpointAuthMethod: 'client_secret_basic' })

    renderApp(oauthClientDetailPath(clients[0].applicationClientID))

    expect(await screen.findByRole('button', { name: /新建密钥/ })).toBeInTheDocument()
    expect(
      screen.queryByText('公共客户端（token_endpoint_auth_method = none）不支持客户端密钥'),
    ).not.toBeInTheDocument()
  })
})
