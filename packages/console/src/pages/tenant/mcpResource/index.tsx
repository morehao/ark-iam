import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Input, Space, Table, Tag, message } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import {
  DeleteOutlined,
  EditOutlined,
  PlusOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
} from '@ant-design/icons'
import type { McpBindableAppItem, TenantMcpResourceItem } from '@ark-iam/types'
import {
  createTenantMcpResourceScope,
  deleteTenantMcpResource,
  deleteTenantMcpResourceScope,
  getMcpBindableApps,
  getTenantMcpResources,
  getTenantMcpResourceScopes,
  updateTenantMcpResourceScope,
  updateTenantMcpResourceStatus,
} from '@ark-iam/api'
import {
  actionColumn,
  COUNT_COL_WIDTH,
  NAME_COL_WIDTH,
  PageContainer,
  StatCard,
  StatRow,
  STATUS_COL_WIDTH,
  StatusSwitch,
  tableScrollX,
  TAG_COL_WIDTH,
  TEXT_COL_WIDTH,
  textColumn,
  timeColumn,
  tokens,
} from '@ark-iam/ui'
import { ScopeDrawer } from '../../../mcp/ScopeDrawer'
import { VerificationStatusTag } from '../../../mcp/tags'
import ResourceFormModal from './ResourceFormModal'

/**
 * 租户台 → 授权管理 → 自有资源（/mcp/resources）。
 *
 * 本租户自己的 MCP 资源：登记规范 URI、绑定应用、维护 scope 目录并启停。
 * 登记（创建）后为「待验证 + 停用」；域名控制权通过前不会进入同意流程。
 */
export default function TenantMcpResourcesPage() {
  const [data, setData] = useState<TenantMcpResourceItem[]>([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [apps, setApps] = useState<McpBindableAppItem[]>([])

  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<TenantMcpResourceItem | null>(null)
  const [scopeTarget, setScopeTarget] = useState<TenantMcpResourceItem | null>(null)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getTenantMcpResources()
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

  // 登记资源时可绑定应用（复用租户归属应用列表；失败不阻塞页面）
  useEffect(() => {
    getMcpBindableApps()
      .then((resp) => setApps(resp?.list || []))
      .catch(() => {})
  }, [])

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    if (!kw) return data
    return data.filter((r) => r.name.toLowerCase().includes(kw) || r.audience.toLowerCase().includes(kw))
  }, [data, keyword])

  const enabledCount = data.filter((r) => r.status === 'enable').length
  const pendingCount = data.filter((r) => r.verificationStatus !== 'verified').length
  const totalScopes = data.reduce((n, r) => n + (r.scopes?.length || 0), 0)

  const openCreate = () => {
    setEditing(null)
    setFormOpen(true)
  }

  const openEdit = (record: TenantMcpResourceItem) => {
    setEditing(record)
    setFormOpen(true)
  }

  const handleToggleStatus = async (record: TenantMcpResourceItem, next: boolean) => {
    await updateTenantMcpResourceStatus({ resourceID: record.resourceID, status: next ? 'enable' : 'disable' })
    await load()
  }

  const handleDelete = async (record: TenantMcpResourceItem) => {
    try {
      await deleteTenantMcpResource(record.resourceID)
      message.success('资源已删除，关联授权与刷新令牌同时失效')
      await load()
    } catch {
      /* 拦截器已提示 */
    }
  }

  const columns: ColumnsType<TenantMcpResourceItem> = [
    textColumn<TenantMcpResourceItem>({ title: '资源名称', dataIndex: 'name', width: NAME_COL_WIDTH }),
    textColumn<TenantMcpResourceItem>({
      title: '规范 URI（audience）',
      dataIndex: 'audience',
      width: TEXT_COL_WIDTH,
      monospace: true,
    }),
    {
      title: '绑定应用',
      dataIndex: 'appName',
      key: 'appName',
      width: TAG_COL_WIDTH,
      render: (v: string) => (v ? <Tag color="blue">{v}</Tag> : <Tag>-</Tag>),
    },
    {
      title: 'scope',
      dataIndex: 'scopes',
      key: 'scopes',
      width: COUNT_COL_WIDTH,
      render: (_: unknown, r) => <span>{r.scopes?.length || 0} 个</span>,
    },
    {
      title: '验证',
      dataIndex: 'verificationStatus',
      key: 'verificationStatus',
      width: STATUS_COL_WIDTH,
      render: (v: TenantMcpResourceItem['verificationStatus']) => <VerificationStatusTag status={v} />,
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: STATUS_COL_WIDTH,
      render: (v: TenantMcpResourceItem['status'], record) => (
        <StatusSwitch
          checked={v === 'enable'}
          checkedChildren="启用"
          unCheckedChildren="停用"
          confirmTitle={v === 'enable' ? '停用该 MCP 资源？' : '启用该 MCP 资源？'}
          confirmContent={
            v === 'enable'
              ? '停用后 IAM 先在准入层拒绝，随后异步清理副本与授权；已签发的访问令牌最迟在有效期到期时失效。旧授权不会在重新启用后自动恢复。'
              : '启用后资源可重新被用户同意授权；此前被清理的授权需要重新同意。'
          }
          onConfirmChange={(next) => handleToggleStatus(record, next)}
        />
      ),
    },
    timeColumn<TenantMcpResourceItem>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<TenantMcpResourceItem>({ title: '更新时间', dataIndex: 'updatedAt' }),
    actionColumn<TenantMcpResourceItem>({
      max: 2,
      variant: 'icon',
      actions: (record) => [
        {
          key: 'scopes',
          label: 'scope',
          icon: <SafetyCertificateOutlined />,
          onClick: () => setScopeTarget(record),
        },
        { key: 'edit', label: '编辑', icon: <EditOutlined />, onClick: () => openEdit(record) },
        {
          key: 'delete',
          label: '删除',
          icon: <DeleteOutlined />,
          danger: true,
          confirm: '删除后资源将下线，关联授权与刷新令牌同时失效，且不可恢复。确认删除？',
          onClick: () => void handleDelete(record),
        },
      ],
    }),
  ]

  const scopeResourceID = scopeTarget?.resourceID ?? ''

  return (
    <>
      <PageContainer
        title="自有资源"
        description="本租户自己的 MCP 资源：登记规范 URI、绑定应用、维护 scope 目录并启停。资源必须绑定本租户应用，URI 的域名控制权会被校验。服务账号的授权在 服务账号 → 资源权限，不走用户同意。"
        extra={
          <Space>
            <Button icon={<ReloadOutlined />} onClick={() => void load()}>
              刷新
            </Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
              登记资源
            </Button>
          </Space>
        }
        summary={
          <StatRow>
            <StatCard label="自有资源" value={data.length} hint="归属本租户应用的 MCP 资源" />
            <StatCard label="启用" value={enabledCount} hint="用户可对其发起授权" accent={tokens.success} />
            <StatCard
              label="待验证 / 失败"
              value={pendingCount}
              hint="域名控制权未通过前不开放"
              accent={tokens.warning}
              danger={pendingCount > 0}
            />
            <StatCard label="scope 定义" value={totalScopes} hint="按资源与 code 唯一" />
          </StatRow>
        }
        toolbar={
          <Input
            allowClear
            prefix={<SearchOutlined />}
            placeholder="搜索资源名称 / URI"
            style={{ width: 240 }}
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
          />
        }
      >
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="登记时校验规范 URI、域名控制权与共享域路径分配"
          description="域名验证不等于取得共享域下所有路径：共享域（如 *.example.com）需按路径分配。校验未通过、或未绑定本租户应用的资源不会进入同意流程。"
        />
        <Table<TenantMcpResourceItem>
          rowKey="resourceID"
          size="middle"
          columns={columns}
          dataSource={filtered}
          loading={loading}
          pagination={false}
          tableLayout="fixed"
          scroll={tableScrollX(columns)}
          locale={{ emptyText: '还没有自有 MCP 资源，点右上角「登记资源」开始' }}
        />
      </PageContainer>

      <ResourceFormModal
        open={formOpen}
        resource={editing}
        apps={apps}
        onCancel={() => setFormOpen(false)}
        onSubmitted={load}
      />

      <ScopeDrawer
        open={!!scopeTarget}
        resourceKey={scopeResourceID}
        resourceName={scopeTarget?.name ?? ''}
        resourceAudience={scopeTarget?.audience ?? ''}
        onClose={() => setScopeTarget(null)}
        loadScopes={() => getTenantMcpResourceScopes(scopeResourceID)}
        createScope={async (input) => {
          await createTenantMcpResourceScope({ resourceID: scopeResourceID, ...input })
          await load()
        }}
        updateScope={async (input) => {
          await updateTenantMcpResourceScope({ resourceID: scopeResourceID, ...input })
          await load()
        }}
        deleteScope={async (scopeID) => {
          await deleteTenantMcpResourceScope(scopeResourceID, scopeID)
          await load()
        }}
      />
    </>
  )
}
