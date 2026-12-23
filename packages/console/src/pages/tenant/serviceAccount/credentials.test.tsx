import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { App as AntdApp } from 'antd'
import { MemoryRouter } from 'react-router-dom'
import type { TenantServiceAccountCredentialItem } from '@ark-iam/types'

const mockGetMachineUserPageList = vi.fn()
const mockGetMachineUserCredentials = vi.fn()
const mockRevokeMachineUserCredential = vi.fn()

vi.mock('@ark-iam/api', () => ({
  createMachineUserCredential: vi.fn(),
  getMachineUserCredentials: (...args: unknown[]) => mockGetMachineUserCredentials(...args),
  getMachineUserPageList: (...args: unknown[]) => mockGetMachineUserPageList(...args),
  revokeMachineUserCredential: (...args: unknown[]) => mockRevokeMachineUserCredential(...args),
}))

const CredentialsPage = (await import('./credentials')).default

const credential: TenantServiceAccountCredentialItem = {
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

beforeEach(() => {
  mockGetMachineUserPageList.mockReset().mockResolvedValue({
    list: [{ machineUserID: 'mu-1', tenantID: 't1', name: 'CI 构建服务', primaryDepartmentName: '研发平台部' }],
    total: 1,
  })
  mockGetMachineUserCredentials.mockReset().mockResolvedValue({ list: [credential], total: 1 })
  mockRevokeMachineUserCredential.mockReset().mockResolvedValue(null)
})

describe('凭据总览（服务账号页内二级入口）', () => {
  it('聚合展示各服务账号凭据，并含 过期时间 / 最后使用 / 创建时间 / 撤销时间 列', async () => {
    render(
      <AntdApp>
        <MemoryRouter>
          <CredentialsPage />
        </MemoryRouter>
      </AntdApp>,
    )
    expect(await screen.findByText('凭据总览')).toBeInTheDocument()
    expect(await screen.findByText('ci-prod-deploy')).toBeInTheDocument()
    expect(screen.getByText('CI 构建服务')).toBeInTheDocument()
    for (const title of ['过期时间', '最后使用', '创建时间', '撤销时间']) {
      expect(screen.getAllByText(title).length).toBeGreaterThan(0)
    }
    await waitFor(() => expect(mockGetMachineUserCredentials).toHaveBeenCalledWith('mu-1'))
  })
})
