import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Input, Select, Space, Table, message } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { LockOutlined, PlusOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import {
  actionColumn,
  CODE_COL_WIDTH,
  NAME_COL_WIDTH,
  nameColumn,
  PageContainer,
  StatCard,
  StatRow,
  STATUS_COL_WIDTH,
  tableScrollX,
  TAG_COL_WIDTH,
  textColumn,
  timeColumn,
  tokens,
} from '@ark-iam/ui'
import type { TenantServiceAccountCredentialCreateResp, TenantServiceAccountCredentialItem } from '@ark-iam/types'
import { getMachineUserCredentials, getMachineUserPageList, revokeMachineUserCredential } from '@ark-iam/api'
import { useNavigate } from 'react-router-dom'
import { CreateCredentialModal, CreatedCredentialModal } from './CreateCredentialModal'
import { CredentialStateTag, CredentialTypeTag } from './CredentialTags'
import {
  countExpiringCredentials,
  credentialIdentifier,
  credentialState,
  formatCredentialRemain,
  isCredentialUsable,
  type CredentialState,
} from './credentialState'
import { SERVICE_ACCOUNT_LIST_PATH } from '../../../routes'

type CredentialRow = TenantServiceAccountCredentialItem & {
  serviceAccountName: string
  identifier: string
  remain: string
}

/**
 * 服务账号页内二级入口「凭据总览」（/service-account/credentials，不占一级菜单）。
 *
 * 凭据从属服务账号：没有全局凭据接口，因此先取服务账号列表，再逐个拉取其凭据后聚合展示。
 * 旧凭据页已并入这里（不再有独立菜单/页面）。
 */
export default function TenantServiceAccountCredentialsPage() {
  const navigate = useNavigate()
  const [credentials, setCredentials] = useState<CredentialRow[]>([])
  const [accounts, setAccounts] = useState<{ machineUserID: string; name: string; primaryDepartmentName?: string }[]>([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [accountID, setAccountID] = useState<string | undefined>()
  const [stateFilter, setStateFilter] = useState<CredentialState | undefined>()

  const [createOpen, setCreateOpen] = useState(false)
  const [createdResult, setCreatedResult] = useState<TenantServiceAccountCredentialCreateResp | null>(null)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const accResp = await getMachineUserPageList({ page: 1, pageSize: 100 })
      const list = accResp?.list || []
      setAccounts(list.map((a) => ({ machineUserID: a.machineUserID, name: a.name, primaryDepartmentName: a.primaryDepartmentName })))
      const credentialResp = await Promise.all(
        list.map((a) => getMachineUserCredentials(a.machineUserID).catch(() => null)),
      )
      const rows: CredentialRow[] = []
      list.forEach((a, i) => {
        for (const c of credentialResp[i]?.list || []) {
          rows.push({
            ...c,
            serviceAccountName: a.name,
            identifier: credentialIdentifier(c),
            remain: formatCredentialRemain(c),
          })
        }
      })
      setCredentials(rows)
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const rows = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    return credentials.filter(
      (c) =>
        (!kw || c.name.toLowerCase().includes(kw) || c.identifier.toLowerCase().includes(kw)) &&
        (!accountID || c.serviceAccountID === accountID) &&
        (!stateFilter || credentialState(c) === stateFilter),
    )
  }, [credentials, keyword, accountID, stateFilter])

  const activeCount = credentials.filter((c) => isCredentialUsable(c)).length
  const expiringCount = countExpiringCredentials(credentials)
  const revokedCount = credentials.filter((c) => credentialState(c) === 'revoked').length

  const handleRevoke = async (record: CredentialRow) => {
    try {
      await revokeMachineUserCredential(record.serviceAccountID, record.credentialID)
      message.success('凭据已撤销，不能再用于换取新 token')
      await load()
    } catch {
      /* 拦截器已提示 */
    }
  }

  const columns: ColumnsType<CredentialRow> = [
    textColumn<CredentialRow>({ title: '名称', dataIndex: 'name', width: NAME_COL_WIDTH }),
    nameColumn<CredentialRow>({
      title: '归属服务账号',
      dataIndex: 'serviceAccountName',
      onClick: () => navigate(SERVICE_ACCOUNT_LIST_PATH),
    }),
    {
      title: '类型',
      dataIndex: 'type',
      key: 'type',
      width: TAG_COL_WIDTH,
      render: (type: CredentialRow['type']) => <CredentialTypeTag type={type} />,
    },
    textColumn<CredentialRow>({ title: '凭据前缀 / 指纹', dataIndex: 'identifier', width: CODE_COL_WIDTH, monospace: true }),
    {
      title: '状态',
      key: 'state',
      width: STATUS_COL_WIDTH,
      render: (_, record) => <CredentialStateTag credential={record} />,
    },
    timeColumn<CredentialRow>({ title: '过期时间', dataIndex: 'expiresAt' }),
    timeColumn<CredentialRow>({ title: '最后使用', dataIndex: 'lastUsedAt', relative: true, placeholder: '从未使用' }),
    timeColumn<CredentialRow>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<CredentialRow>({ title: '更新时间', dataIndex: 'updatedAt' }),
    timeColumn<CredentialRow>({ title: '撤销时间', dataIndex: 'revokedAt', placeholder: '未撤销' }),
    actionColumn<CredentialRow>({
      max: 1,
      variant: 'icon',
      actions: (record) => [
        {
          key: 'revoke',
          label: '撤销',
          danger: true,
          icon: <LockOutlined />,
          hidden: !isCredentialUsable(record),
          confirm: '确认撤销该凭据？撤销后不能再换取新 token。',
          onClick: () => void handleRevoke(record),
        },
      ],
    }),
  ]

  return (
    <>
      <PageContainer
        title="凭据总览"
        description="服务账号调用 API 的认证凭据：客户端密钥与公钥断言都可以独立过期和撤销。"
        summary={
          <StatRow>
            <StatCard label="凭据总数" value={credentials.length} hint="当前筛选下返回总数" />
            <StatCard label="可用凭据" value={activeCount} hint="未撤销、未过期" accent={tokens.success} />
            <StatCard
              label="30 天内到期"
              value={expiringCount}
              hint={expiringCount > 0 ? '建议提前轮换' : '暂无到期凭据'}
              accent={tokens.warning}
              danger={expiringCount > 0}
            />
            <StatCard label="已撤销" value={revokedCount} hint="保留审计记录" accent={tokens.textTertiary} />
          </StatRow>
        }
        extra={
          <Space>
            <Button type="link" onClick={() => navigate(SERVICE_ACCOUNT_LIST_PATH)}>
              返回服务账号
            </Button>
            <Button icon={<ReloadOutlined />} onClick={() => void load()}>
              刷新
            </Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>
              新建凭据
            </Button>
          </Space>
        }
        toolbar={
          <Space wrap>
            <Input.Search
              allowClear
              placeholder="搜索名称 / 前缀 / 指纹"
              prefix={<SearchOutlined />}
              style={{ width: 260 }}
              onSearch={(v) => setKeyword(v)}
            />
            <Select
              allowClear
              showSearch
              optionFilterProp="label"
              placeholder="归属服务账号"
              style={{ width: 190 }}
              value={accountID}
              onChange={(v: string | undefined) => setAccountID(v)}
              options={accounts.map((a) => ({ label: a.name, value: a.machineUserID }))}
            />
            <Select
              allowClear
              placeholder="状态"
              style={{ width: 130 }}
              value={stateFilter}
              onChange={(v: CredentialState | undefined) => setStateFilter(v)}
              options={[
                { label: '生效', value: 'active' },
                { label: '30 天内到期', value: 'expiring' },
                { label: '已过期', value: 'expired' },
                { label: '已吊销', value: 'revoked' },
              ]}
            />
          </Space>
        }
      >
        <Alert
          style={{ marginBottom: 16 }}
          type="info"
          showIcon
          message="凭据归属服务账号，不再归属创建人"
          description="轮换时先新建凭据，再撤销旧凭据；撤销后不能换取新 token，已签发 token 最长 15 分钟后失效。"
        />
        <Table<CredentialRow>
          rowKey="credentialID"
          columns={columns}
          dataSource={rows}
          loading={loading}
          tableLayout="fixed"
          scroll={tableScrollX(columns)}
          pagination={{
            current: 1,
            pageSize: 10,
            total: rows.length,
            showSizeChanger: true,
            showTotal: (t) => `共 ${t} 条`,
            onChange: () => undefined,
          }}
        />
      </PageContainer>

      <CreateCredentialModal
        open={createOpen}
        accountOptions={accounts}
        onCancel={() => setCreateOpen(false)}
        onCreated={(result) => {
          setCreateOpen(false)
          setCreatedResult(result)
          void load()
        }}
      />
      <CreatedCredentialModal result={createdResult} onClose={() => setCreatedResult(null)} />
    </>
  )
}
