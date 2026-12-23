import { useMemo } from 'react'
import { Alert, Button, Empty, Table } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { LockOutlined, PlusOutlined } from '@ant-design/icons'
import {
  actionColumn,
  CODE_COL_WIDTH,
  NAME_COL_WIDTH,
  STATUS_COL_WIDTH,
  tableScrollX,
  TAG_COL_WIDTH,
  textColumn,
  timeColumn,
  tokens,
} from '@ark-iam/ui'
import type { TenantServiceAccountCredentialItem } from '@ark-iam/types'
import { CredentialStateTag, CredentialTypeTag } from './CredentialTags'
import { countExpiringCredentials, credentialIdentifier, isCredentialUsable } from './credentialState'

type CredentialRow = TenantServiceAccountCredentialItem & { identifier: string }

export interface ServiceAccountCredentialsTabProps {
  credentials: TenantServiceAccountCredentialItem[]
  loading?: boolean
  onCreate: () => void
  onRevoke: (credential: TenantServiceAccountCredentialItem) => void
}

/** 服务账号详情「凭据」Tab：凭据列表 + 新建凭据 + 撤销 + 轮换提示。 */
export default function ServiceAccountCredentialsTab({
  credentials,
  loading,
  onCreate,
  onRevoke,
}: ServiceAccountCredentialsTabProps) {
  const rows = useMemo<CredentialRow[]>(
    () => credentials.map((c) => ({ ...c, identifier: credentialIdentifier(c) })),
    [credentials],
  )
  const active = credentials.filter((c) => isCredentialUsable(c)).length
  const expiring = countExpiringCredentials(credentials)

  const columns: ColumnsType<CredentialRow> = [
    textColumn<CredentialRow>({ title: '名称', dataIndex: 'name', width: NAME_COL_WIDTH }),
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
          confirm: '确认撤销该凭据？撤销后不能再用它换取新 token。',
          onClick: () => onRevoke(record),
        },
      ],
    }),
  ]

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: 16 }}>
        <div>
          <div style={{ fontWeight: 600, fontSize: 14 }}>凭据</div>
          <div style={{ color: tokens.textSecondary, fontSize: 12, marginTop: 3 }}>
            共 {credentials.length} 条，{active} 条可用
            {expiring > 0 ? ` · ${expiring} 条将在 30 天内到期` : ''}。轮换时先新建下一把，再撤销旧凭据。
          </div>
        </div>
        <Button type="primary" icon={<PlusOutlined />} onClick={onCreate}>
          新建凭据
        </Button>
      </div>
      <Alert
        type="info"
        showIcon
        message="撤销或过期只阻止换取新令牌"
        description="已签发的令牌仍有效至 exp，最长 15 分钟。停用服务账号后，新的令牌请求立即被拒绝。"
      />
      {credentials.length === 0 ? (
        <Empty description="还没有凭据。创建第一把凭据后，服务账号才能换取访问令牌。">
          <Button type="primary" icon={<PlusOutlined />} onClick={onCreate}>
            新建凭据
          </Button>
        </Empty>
      ) : (
        <Table<CredentialRow>
          rowKey="credentialID"
          columns={columns}
          dataSource={rows}
          loading={loading}
          pagination={false}
          tableLayout="fixed"
          scroll={tableScrollX(columns)}
          size="small"
        />
      )}
    </div>
  )
}
