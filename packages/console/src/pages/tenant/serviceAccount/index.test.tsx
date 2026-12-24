import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { App as AntdApp } from 'antd'
import { MemoryRouter } from 'react-router-dom'
import type {
  TenantMachineUserDetail,
  TenantMachineUserItem,
  TenantServiceAccountCredentialItem,
  TenantServiceAccountScopeItem,
} from '@ark-iam/types'

const mockGetMachineUserPageList = vi.fn()
const mockGetMachineUserDetail = vi.fn()
const mockGetMachineUserCredentials = vi.fn()
const mockCreateMachineUserCredential = vi.fn()
const mockRevokeMachineUserCredential = vi.fn()
const mockGetMachineUserScopes = vi.fn()
const mockUpdateMachineUserScopes = vi.fn()

vi.mock('@ark-iam/api', () => ({
  createMachineUser: vi.fn(),
  createMachineUserCredential: (...args: unknown[]) => mockCreateMachineUserCredential(...args),
  deleteMachineUser: vi.fn(),
  getDepartmentTree: vi.fn().mockResolvedValue({ list: [] }),
  getMachineUserCredentials: (...args: unknown[]) => mockGetMachineUserCredentials(...args),
  getMachineUserDetail: (...args: unknown[]) => mockGetMachineUserDetail(...args),
  getMachineUserPageList: (...args: unknown[]) => mockGetMachineUserPageList(...args),
  getMachineUserScopes: (...args: unknown[]) => mockGetMachineUserScopes(...args),
  getMachineUserRoles: vi.fn().mockResolvedValue({ list: [] }),
  getTenantApps: vi.fn().mockResolvedValue({ list: [] }),
  getTenantRolePageList: vi.fn().mockResolvedValue({ list: [], total: 0 }),
  getTenantUserRoles: vi.fn().mockResolvedValue({ list: [] }),
  revokeMachineUserCredential: (...args: unknown[]) => mockRevokeMachineUserCredential(...args),
  updateMachineUser: vi.fn(),
  updateMachineUserStatus: vi.fn(),
  updateMachineUserRoles: vi.fn(),
  updateMachineUserScopes: (...args: unknown[]) => mockUpdateMachineUserScopes(...args),
  updateTenantUserRoles: vi.fn(),
}))

const TenantServiceAccountPage = (await import('./index')).default

const machineUser: TenantMachineUserItem = {
  machineUserID: 'mu-1',
  tenantID: 't1',
  clientID: 'sa_mu-1',
  name: 'CI 构建服务',
  description: '持续集成与发布流水线',
  primaryDepartmentID: 'd1',
  primaryDepartmentName: '研发平台部',
  status: 'active',
  createdAt: 1700000000,
  updatedAt: 1700000000,
}

const machineDetail: TenantMachineUserDetail = {
  ...machineUser,
  departments: [{ departmentID: 'd1', departmentName: '研发平台部', relationType: 'primary' }],
  roles: [],
}

const secretCredential: TenantServiceAccountCredentialItem = {
  credentialID: 'cred-1',
  serviceAccountID: 'mu-1',
  name: 'ci-prod-deploy',
  type: 'client_secret',
  secretPrefix: 'c8f3a1b2',
  publicKeyFingerprint: '',
  keyAlgorithm: '',
  lastUsedAt: null,
  expiresAt: 4102444800,
  revokedAt: null,
  createdAt: 1700000000,
  updatedAt: 1700000000,
}

const scopeItems: TenantServiceAccountScopeItem[] = [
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
  {
    resourceID: 'res-orders',
    name: '订单中心 API',
    audience: 'orders_api',
    appID: 'app-orders',
    appName: '订单中心',
    scopes: [],
    resourceKind: 'api',
    verificationStatus: 'verified',
    scopeCatalog: [],
  },
]

function renderPage() {
  return render(
    <AntdApp>
      <MemoryRouter>
        <TenantServiceAccountPage />
      </MemoryRouter>
    </AntdApp>,
  )
}

async function openDetail() {
  renderPage()
  fireEvent.click(await screen.findByText('CI 构建服务'))
  await waitFor(() => expect(mockGetMachineUserDetail).toHaveBeenCalledWith('mu-1'))
}

beforeEach(() => {
  mockGetMachineUserPageList.mockReset().mockResolvedValue({ list: [machineUser], total: 1 })
  mockGetMachineUserDetail.mockReset().mockResolvedValue(machineDetail)
  mockGetMachineUserCredentials.mockReset().mockResolvedValue({ list: [secretCredential], total: 1 })
  mockCreateMachineUserCredential.mockReset()
  mockRevokeMachineUserCredential.mockReset().mockResolvedValue(null)
  mockGetMachineUserScopes.mockReset().mockResolvedValue(scopeItems)
  mockUpdateMachineUserScopes.mockReset().mockResolvedValue(null)
})

describe('服务账号列表 + 详情五 Tab', () => {
  it('名称为详情入口，详情展示 凭据 / 资源权限 / 角色 / 部门 / 基础信息 五个 Tab', async () => {
    await openDetail()

    expect(await screen.findByText('ci-prod-deploy')).toBeInTheDocument()
    for (const name of ['凭据', '资源权限', '角色', '部门', '基础信息']) {
      expect(screen.getByRole('tab', { name })).toBeInTheDocument()
    }
  })

  it('凭据 Tab 展示凭据状态、过期时间与最后使用', async () => {
    await openDetail()
    expect(await screen.findByText('ci-prod-deploy')).toBeInTheDocument()
    expect(screen.getByText('客户端密钥')).toBeInTheDocument()
    expect(screen.getByText('生效')).toBeInTheDocument()
    expect(screen.getAllByText('过期时间').length).toBeGreaterThan(0)
    expect(screen.getAllByText('最后使用').length).toBeGreaterThan(0)
  })
})

describe('凭据创建', () => {
  it('client_secret 创建成功后展示一次性 secret 弹窗', async () => {
    mockCreateMachineUserCredential.mockResolvedValue({
      credentialID: 'cred-new',
      clientID: 'sa_mu-1',
      name: 'ci-new',
      type: 'client_secret',
      secret: 'abc123secret',
      secretPrefix: 'abc123',
      keyAlgorithm: '',
      expiresAt: 4102444800,
    })
    await openDetail()
    await screen.findByText('ci-prod-deploy')

    fireEvent.click(screen.getByRole('button', { name: /新建凭据/ }))
    const nameInput = await screen.findByPlaceholderText('如：ci-prod-deploy')
    fireEvent.change(nameInput, { target: { value: 'ci-new' } })
    fireEvent.click(screen.getByRole('button', { name: '创建凭据' }))

    await waitFor(() =>
      expect(mockCreateMachineUserCredential).toHaveBeenCalledWith(
        'mu-1',
        expect.objectContaining({ name: 'ci-new', type: 'client_secret' }),
      ),
    )
    expect(await screen.findByText('凭据创建成功')).toBeInTheDocument()
    expect(screen.getByText('abc123secret')).toBeInTheDocument()
    expect(screen.getByText('请立即保存，关闭后不再显示')).toBeInTheDocument()
  })

  it('public_key 展示公开 JWK + 签名算法字段，提交带 publicKeyJWK 与 keyAlgorithm', async () => {
    mockCreateMachineUserCredential.mockResolvedValue({
      credentialID: 'cred-pub',
      clientID: 'sa_mu-1',
      name: 'ci-runner-public',
      type: 'public_key',
      keyAlgorithm: 'RS256',
      expiresAt: 4102444800,
    })
    await openDetail()
    await screen.findByText('ci-prod-deploy')

    fireEvent.click(screen.getByRole('button', { name: /新建凭据/ }))
    await screen.findByPlaceholderText('如：ci-prod-deploy')
    fireEvent.click(screen.getByText('公钥断言（private_key_jwt）'))

    const area = await screen.findByLabelText('公开 JWK')
    fireEvent.change(area, { target: { value: '{"kty":"RSA","n":"abc","e":"AQAB"}' } })
    fireEvent.change(screen.getByPlaceholderText('如：ci-runner-public'), { target: { value: 'ci-runner-public' } })
    fireEvent.click(screen.getByRole('button', { name: '创建凭据' }))

    await waitFor(() => expect(mockCreateMachineUserCredential).toHaveBeenCalled())
    const payload = mockCreateMachineUserCredential.mock.calls[0][1] as Record<string, unknown>
    expect(payload.type).toBe('public_key')
    expect(payload.publicKeyJWK).toMatchObject({ kty: 'RSA', n: 'abc', e: 'AQAB' })
    expect(payload.keyAlgorithm).toBe('RS256')
    expect(await screen.findByText('公钥已登记')).toBeInTheDocument()
  })
})

describe('凭据撤销与 scope 授权', () => {
  it('撤销凭据前二次确认，确认后调用 revoke', async () => {
    await openDetail()
    await screen.findByText('ci-prod-deploy')

    fireEvent.click(screen.getByRole('button', { name: /撤销/ }))
    fireEvent.click(await screen.findByRole('button', { name: 'OK' }))
    await waitFor(() => expect(mockRevokeMachineUserCredential).toHaveBeenCalledWith('mu-1', 'cred-1'))
  })

  it('资源权限 Tab 勾选 scope 后保存 = PUT 全量替换 grants', async () => {
    await openDetail()
    await screen.findByText('ci-prod-deploy')

    fireEvent.click(screen.getByRole('tab', { name: '资源权限' }))
    expect(await screen.findByText('只读目录 API')).toBeInTheDocument()
    expect(screen.getByText('订单中心 API')).toBeInTheDocument()

    // rpapi 的内置建议 scope：directory.read
    fireEvent.click(screen.getByText('directory.read'))
    const saveButton = screen.getByRole('button', { name: '保存 scope 授权' })
    await waitFor(() => expect(saveButton).not.toBeDisabled())
    fireEvent.click(saveButton)

    await waitFor(() =>
      expect(mockUpdateMachineUserScopes).toHaveBeenCalledWith('mu-1', {
        grants: [
          { resourceID: 'res-rpapi', scopes: ['directory.read'] },
          { resourceID: 'res-orders', scopes: [] },
        ],
      }),
    )
  })
})
