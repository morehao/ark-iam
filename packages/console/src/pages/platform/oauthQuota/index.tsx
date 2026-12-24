import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Space, Table } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { ReloadOutlined } from '@ant-design/icons'
import type { OAuthQuotaResp } from '@ark-iam/types'
import { getOAuthQuota } from '@ark-iam/api'
import {
  CODE_COL_WIDTH,
  PageContainer,
  tableScrollX,
  TEXT_COL_WIDTH,
  textColumn,
  tokens,
} from '@ark-iam/ui'

interface QuotaRow {
  key: string
  label: string
  value: string
  hint: string
}

/** 将平台配额响应映射为只读展示行（文案对齐原型；数值全部来自服务端，不在页面写死）。 */
function toQuotaRows(quota: OAuthQuotaResp | null): QuotaRow[] {
  if (!quota) return []
  return [
    {
      key: 'cimdFetchRatePerMinute',
      label: 'CIMD 抓取速率',
      value: `${quota.cimdFetchRatePerMinute} 次 / 分钟 · 每 host`,
      hint: '按来源域名限速',
    },
    {
      key: 'cimdMaxDocumentBytes',
      label: 'CIMD 文档大小上限',
      value: `${Math.round(quota.cimdMaxDocumentBytes / 1024)} KB（解压后）`,
      hint: '超限拒绝解析',
    },
    {
      key: 'cimdFetchTimeoutSeconds',
      label: 'CIMD 抓取超时',
      value: `${quota.cimdFetchTimeoutSeconds} 秒`,
      hint: '禁止重定向、禁止内网地址',
    },
    {
      key: 'maxResourcesPerTenant',
      label: '每租户 MCP 资源上限',
      value: String(quota.maxResourcesPerTenant),
      hint: '租户自有资源配额',
    },
    {
      key: 'maxScopesPerResource',
      label: '每资源 scope 上限',
      value: String(quota.maxScopesPerResource),
      hint: '按资源和 code 唯一',
    },
  ]
}

/**
 * 平台台 → 授权治理 → 配额（/mcp/quota）。
 *
 * 平台级配额与限额：CIMD 抓取约束、每租户可登记的 MCP 资源数与 scope 上限。
 * 超限即拒绝，不会降低安全校验。只读展示（由平台配置统一维护，租户不可自行放宽）。
 */
export default function PlatformOAuthQuotaPage() {
  const [quota, setQuota] = useState<OAuthQuotaResp | null>(null)
  const [loading, setLoading] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      setQuota(await getOAuthQuota())
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const rows = useMemo(() => toQuotaRows(quota), [quota])

  const columns: ColumnsType<QuotaRow> = [
    textColumn<QuotaRow>({ title: '配额项', dataIndex: 'label', width: CODE_COL_WIDTH }),
    {
      title: '当前值',
      dataIndex: 'value',
      key: 'value',
      width: TEXT_COL_WIDTH,
      render: (v: string) => <strong>{v}</strong>,
    },
    {
      title: '说明',
      dataIndex: 'hint',
      key: 'hint',
      width: TEXT_COL_WIDTH,
      render: (v: string) => <span style={{ color: tokens.textSecondary }}>{v}</span>,
    },
  ]

  return (
    <PageContainer
      title="配额"
      description="平台级配额与限额：CIMD 抓取约束、每租户可登记的 MCP 资源数与 scope 上限。"
      extra={
        <Space>
          <Button icon={<ReloadOutlined />} onClick={() => void load()}>
            刷新
          </Button>
        </Space>
      }
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 14 }}
        message="超限即拒绝，不会降低安全校验"
        description="CIMD 抓取超时 / 超过文档大小上限 / 指向内网地址都会被直接拒绝。配额与信任域同属平台级全局策略，租户不可自行放宽。"
      />
      <Table<QuotaRow>
        rowKey="key"
        size="middle"
        columns={columns}
        dataSource={rows}
        loading={loading}
        pagination={false}
        tableLayout="fixed"
        scroll={tableScrollX(columns)}
        locale={{ emptyText: '暂无配额配置' }}
      />
    </PageContainer>
  )
}
