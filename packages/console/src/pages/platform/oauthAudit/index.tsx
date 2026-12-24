import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Input, Select, Space, Table } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import type { OAuthAuditActionType, OAuthAuditLogItem } from '@ark-iam/types'
import { getOAuthAuditLogs } from '@ark-iam/api'
import {
  PageContainer,
  tableScrollX,
  TAG_COL_WIDTH,
  TEXT_COL_WIDTH,
  textColumn,
  timeColumn,
  STATUS_COL_WIDTH,
  tokens,
} from '@ark-iam/ui'
import { AUDIT_ACTION_META } from '../../../mcp/constants'
import { AuditActionTag, AuditActorRoleTag } from '../../../mcp/tags'

type ActionFilter = 'all' | OAuthAuditActionType

const ACTION_FILTER_OPTIONS: { value: ActionFilter; label: string }[] = [
  { value: 'all', label: '全部动作' },
  ...(Object.keys(AUDIT_ACTION_META) as OAuthAuditActionType[]).map((key) => ({
    value: key,
    label: AUDIT_ACTION_META[key].label,
  })),
]

/**
 * 平台台 → 授权治理 → 授权审计（/mcp/audit）。
 *
 * 记录授权、拒绝、撤销与管理操作；不含任何原始凭证（token / code / secret 等）。
 */
export default function PlatformOAuthAuditPage() {
  const [data, setData] = useState<OAuthAuditLogItem[]>([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [actionType, setActionType] = useState<ActionFilter>('all')

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getOAuthAuditLogs()
      setData(resp?.list || [])
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    return data.filter((a) => {
      if (actionType !== 'all' && a.actionType !== actionType) return false
      if (!kw) return true
      const haystack = `${a.actorName} ${a.target} ${a.detail} ${a.tenantName}`.toLowerCase()
      return haystack.includes(kw)
    })
  }, [data, keyword, actionType])

  const columns: ColumnsType<OAuthAuditLogItem> = [
    timeColumn<OAuthAuditLogItem>({ title: '时间', dataIndex: 'createdAt' }),
    textColumn<OAuthAuditLogItem>({ title: '操作者', dataIndex: 'actorName', width: TAG_COL_WIDTH }),
    {
      title: '角色',
      dataIndex: 'actorRole',
      key: 'actorRole',
      width: TAG_COL_WIDTH,
      render: (_: unknown, a) => <AuditActorRoleTag role={a.actorRole} />,
    },
    {
      title: '动作',
      dataIndex: 'actionType',
      key: 'actionType',
      width: STATUS_COL_WIDTH,
      render: (_: unknown, a) => <AuditActionTag actionType={a.actionType} />,
    },
    textColumn<OAuthAuditLogItem>({ title: '对象', dataIndex: 'target', width: TEXT_COL_WIDTH }),
    textColumn<OAuthAuditLogItem>({ title: '租户', dataIndex: 'tenantName', width: TAG_COL_WIDTH }),
    textColumn<OAuthAuditLogItem>({ title: '详情', dataIndex: 'detail', width: TEXT_COL_WIDTH }),
  ]

  return (
    <PageContainer
      title="授权审计"
      description="记录授权、拒绝、撤销与管理操作；不含任何原始凭证。"
      extra={
        <Space>
          <Button icon={<ReloadOutlined />} onClick={() => void load()}>
            刷新
          </Button>
        </Space>
      }
      toolbar={
        <Space wrap>
          <Input
            allowClear
            prefix={<SearchOutlined />}
            placeholder="搜索操作者 / 对象 / 详情"
            style={{ width: 240 }}
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
          />
          <Select
            style={{ width: 130 }}
            value={actionType}
            onChange={setActionType}
            options={ACTION_FILTER_OPTIONS}
            aria-label="按动作筛选"
          />
          <span style={{ fontSize: 12, color: tokens.textSecondary }}>共 {filtered.length} 条记录</span>
        </Space>
      }
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 14 }}
        message="审计只记录动作与对象摘要，禁止记录原始凭证"
        description="token、授权码、refresh token、client secret 等原始凭证不会出现在审计记录中；授权、拒绝、撤销与管理操作均留痕。"
      />
      <Table<OAuthAuditLogItem>
        rowKey="auditLogID"
        size="middle"
        columns={columns}
        dataSource={filtered}
        loading={loading}
        pagination={{ pageSize: 10, showSizeChanger: false, showTotal: (t) => `共 ${t} 条` }}
        tableLayout="fixed"
        scroll={tableScrollX(columns)}
        locale={{ emptyText: '没有符合条件的审计记录' }}
      />
    </PageContainer>
  )
}
