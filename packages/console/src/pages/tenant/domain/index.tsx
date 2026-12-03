import { useCallback, useEffect, useState } from 'react'
import { Alert, Table, Tag } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { DomainStatusTag, PageContainer, STATUS_COL_WIDTH, TEXT_COL_WIDTH, tableScrollX, textColumn, timeColumn } from '@ark-iam/ui'
import type { TenantDomainItem } from '@ark-iam/types'
import { getTenantDomainPageList } from '@ark-iam/api'

// 域名/证书只读展示（v3 T9）：本期只读，不做自助建域（对齐 §5.6）。
// 状态与证书状态均为后端只读镜像；敏感字段（私钥/令牌）后端不下发。

const CERT_STATUS_TEXT: Record<string, { text: string; color: string }> = {
  none: { text: '无', color: 'default' },
  pending: { text: '签发中', color: 'processing' },
  ready: { text: '就绪', color: 'green' },
  failed: { text: '失败', color: 'red' },
  expiring: { text: '即将到期', color: 'orange' },
}

const ROLE_TEXT: Record<string, string> = {
  primary: '主域',
  alias: '别名',
  discovery: '邮箱发现',
}

export default function TenantDomainList() {
  const [list, setList] = useState<TenantDomainItem[]>([])
  const [total, setTotal] = useState(0)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(10)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string>('')

  const load = useCallback(async (p: number, ps: number) => {
    setLoading(true)
    setError('')
    try {
      const resp = await getTenantDomainPageList({ page: p, pageSize: ps })
      setList(resp.list ?? [])
      setTotal(resp.total ?? 0)
    } catch {
      setError('加载域名列表失败')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load(page, pageSize)
  }, [load, page, pageSize])

  const columns: ColumnsType<TenantDomainItem> = [
    textColumn<TenantDomainItem>({ title: '域名', dataIndex: 'domain', width: TEXT_COL_WIDTH, monospace: true }),
    {
      title: '角色',
      dataIndex: 'domainRole',
      width: STATUS_COL_WIDTH,
      render: (v: string) => ROLE_TEXT[v] ?? v,
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: STATUS_COL_WIDTH,
      render: (v: string) => <DomainStatusTag value={v} />,
    },
    {
      title: '证书',
      dataIndex: 'certStatus',
      width: STATUS_COL_WIDTH,
      render: (v: string) => {
        const s = CERT_STATUS_TEXT[v] ?? { text: v, color: 'default' }
        return <Tag color={s.color}>{s.text}</Tag>
      },
    },
    timeColumn<TenantDomainItem>({ title: '证书到期', dataIndex: 'certNotAfter', placeholder: '—' }),
    timeColumn<TenantDomainItem>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<TenantDomainItem>({ title: '更新时间', dataIndex: 'updatedAt' }),
  ]

  return (
    <PageContainer title="域名与证书">
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="此处仅展示本租户域名与边缘证书状态（只读）。如需新增或变更域名，请联系平台管理员。"
      />
      {error ? <Alert type="error" showIcon message={error} style={{ marginBottom: 16 }} /> : null}
      <Table<TenantDomainItem>
        rowKey="id"
        loading={loading}
        columns={columns}
        dataSource={list}
        tableLayout="fixed"
        scroll={tableScrollX(columns)}
        pagination={{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          onChange: (p, ps) => {
            setPage(p)
            setPageSize(ps)
          },
        }}
      />
    </PageContainer>
  )
}
