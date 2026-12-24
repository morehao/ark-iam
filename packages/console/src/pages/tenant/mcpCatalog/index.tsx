import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Input, Space, Table, Tag, message } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { MinusCircleOutlined, PlusOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import type { TenantApiResourceDirectoryItem } from '@ark-iam/types'
import {
  getTenantApiResourceDirectory,
  subscribeTenantApiResource,
  unsubscribeTenantApiResource,
} from '@ark-iam/api'
import {
  actionColumn,
  NAME_COL_WIDTH,
  PageContainer,
  StatCard,
  StatRow,
  STATUS_COL_WIDTH,
  tableScrollX,
  TAG_COL_WIDTH,
  TEXT_COL_WIDTH,
  textColumn,
  timeColumn,
  tokens,
} from '@ark-iam/ui'

/**
 * 租户台 → 授权管理 → 资源目录（/mcp/catalog）。
 *
 * 可订阅的 MCP 资源目录（其他租户 / 平台发布）：订阅只代表「本租户允许成员在这些资源上被授权」，
 * 不授予任何具体 scope；用户仍需在同意页逐项同意。本租户自有的对外资源在「自有资源」维护。
 */
export default function TenantMcpCatalogPage() {
  const [data, setData] = useState<TenantApiResourceDirectoryItem[]>([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getTenantApiResourceDirectory()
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
    if (!kw) return data
    return data.filter(
      (d) =>
        d.name.toLowerCase().includes(kw) ||
        d.audience.toLowerCase().includes(kw) ||
        d.providerName.toLowerCase().includes(kw),
    )
  }, [data, keyword])

  const subscribedCount = data.filter((d) => d.subscribed).length

  const handleSubscribe = async (record: TenantApiResourceDirectoryItem, next: boolean) => {
    try {
      if (next) {
        await subscribeTenantApiResource(record.resourceID)
        message.success('已订阅，本租户成员可在同意流程中授权该资源')
      } else {
        await unsubscribeTenantApiResource(record.resourceID)
        message.success('已取消订阅，本租户在该资源下的授权已同步撤销')
      }
      await load()
    } catch {
      /* 拦截器已提示 */
    }
  }

  const columns: ColumnsType<TenantApiResourceDirectoryItem> = [
    textColumn<TenantApiResourceDirectoryItem>({ title: '资源名称', dataIndex: 'name', width: NAME_COL_WIDTH }),
    textColumn<TenantApiResourceDirectoryItem>({
      title: '资源 URI',
      dataIndex: 'audience',
      width: TEXT_COL_WIDTH,
      monospace: true,
    }),
    textColumn<TenantApiResourceDirectoryItem>({ title: '提供方', dataIndex: 'providerName', width: TAG_COL_WIDTH }),
    {
      title: '可用权限',
      dataIndex: 'scopes',
      key: 'scopes',
      width: TEXT_COL_WIDTH,
      render: (_: unknown, d) => (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
          {(d.scopes || []).map((s) => (
            <Tag key={s.code} title={s.description} style={{ marginInlineEnd: 0 }}>
              {s.code}
            </Tag>
          ))}
        </div>
      ),
    },
    {
      title: '订阅状态',
      dataIndex: 'subscribed',
      key: 'subscribed',
      width: STATUS_COL_WIDTH,
      render: (v: boolean) => (v ? <Tag color="success">已订阅</Tag> : <Tag>未订阅</Tag>),
    },
    timeColumn<TenantApiResourceDirectoryItem>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<TenantApiResourceDirectoryItem>({ title: '更新时间', dataIndex: 'updatedAt' }),
    actionColumn<TenantApiResourceDirectoryItem>({
      max: 1,
      variant: 'icon',
      actions: (d) => [
        {
          key: 'subscribe',
          label: '订阅使用',
          icon: <PlusOutlined />,
          hidden: d.subscribed,
          onClick: () => void handleSubscribe(d, true),
        },
        {
          key: 'unsubscribe',
          label: '取消订阅',
          icon: <MinusCircleOutlined />,
          danger: true,
          hidden: !d.subscribed,
          confirm:
            '取消订阅后，本租户成员不能再对该资源发起新的授权，且本租户在该资源下的全部生效中授权会同时被撤销（刷新令牌立即失效，访问令牌最迟在有效期到期时失效）。确认取消订阅？',
          onClick: () => void handleSubscribe(d, false),
        },
      ],
    }),
  ]

  return (
    <PageContainer
      title="资源目录"
      description="其他租户与平台发布的 MCP 资源目录。订阅后，本租户成员可在这些资源上被授权。服务账号的授权在 服务账号 → 资源权限，不走用户同意。"
      extra={
        <Space>
          <Button icon={<ReloadOutlined />} onClick={() => void load()}>
            刷新
          </Button>
        </Space>
      }
      summary={
        <StatRow>
          <StatCard label="可订阅资源" value={data.length} hint="目录中当前可用的 MCP 资源" />
          <StatCard label="已订阅" value={subscribedCount} hint="可被本租户成员授权使用" accent={tokens.success} />
          <StatCard
            label="未订阅"
            value={data.length - subscribedCount}
            hint="订阅后才会出现在同意流程中"
            accent={tokens.textTertiary}
          />
        </StatRow>
      }
      toolbar={
        <Input
          allowClear
          prefix={<SearchOutlined />}
          placeholder="搜索资源名称 / URI / 提供方"
          style={{ width: 260 }}
          value={keyword}
          onChange={(e) => setKeyword(e.target.value)}
        />
      }
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="目录 ≠ 自有资源"
        description="这里只管理「订阅使用权」：订阅一个资源不会授予任何具体权限，用户仍需在同意页逐项同意。本租户自己对外提供的 MCP 资源，请到「自有资源」登记与维护。"
      />
      <Table<TenantApiResourceDirectoryItem>
        rowKey="resourceID"
        size="middle"
        columns={columns}
        dataSource={filtered}
        loading={loading}
        pagination={false}
        tableLayout="fixed"
        scroll={tableScrollX(columns)}
        locale={{ emptyText: '没有匹配的资源' }}
      />
    </PageContainer>
  )
}
