import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Select, Space, Table, Tag, message } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import {
  EditOutlined,
  PlusOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
} from '@ant-design/icons'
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
import type { ApiResourceKind, PlatformApiResourceItem } from '@ark-iam/types'
import {
  createPlatformApiResource,
  createPlatformApiResourceScope,
  deletePlatformApiResourceScope,
  getApplicationPageList,
  getPlatformApiResourceList,
  getPlatformApiResourceScopes,
  updatePlatformApiResource,
  updatePlatformApiResourceScope,
} from '@ark-iam/api'
import { ScopeDrawer } from '../../../mcp/ScopeDrawer'

type ResourceStatus = 'enable' | 'disable'

interface ResourceFormValues {
  name: string
  audience?: string
  appID?: string
  status?: ResourceStatus
}

/**
 * 平台管理 → API 资源（/api-resources）：维护服务账号可请求的 resource audience 目录，
 * 并提供每个资源的 scope 定义入口（V1 iam_api_resource_scope）。
 * audience 大小写敏感、按字节精确匹配，创建后不可改；新资源必须绑定应用（app-less 仅内置种子可写）。
 * MCP 资源的日常登记归租户台「自有资源」；本页保留内置资源与平台兜底。
 * 本页的 iam_api_resource 目录同时装 api / mcp 两种资源：列表展示「资源种类」列并可按种类筛选。
 */
export default function ApiResourcePage() {
  const [data, setData] = useState<PlatformApiResourceItem[]>([])
  const [loading, setLoading] = useState(false)
  const [total, setTotal] = useState(0)
  const [keyword, setKeyword] = useState('')
  const [statusFilter, setStatusFilter] = useState<ResourceStatus | undefined>()
  const [kindFilter, setKindFilter] = useState<ApiResourceKind | undefined>()
  const [scopeTarget, setScopeTarget] = useState<PlatformApiResourceItem | null>(null)

  const fetchData = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getPlatformApiResourceList({
        name: keyword || undefined,
        status: statusFilter,
      })
      setData(resp?.list || [])
      setTotal(resp?.total || 0)
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }, [keyword, statusFilter])

  useEffect(() => {
    void fetchData()
  }, [fetchData])

  // 新建资源时的「绑定应用」候选项（新资源必须 bind app，不允许 app-less）。
  const [apps, setApps] = useState<{ appID: string; name: string }[]>([])
  useEffect(() => {
    getApplicationPageList({ page: 1, pageSize: 100 })
      .then((resp) => setApps((resp?.list || []).map((a) => ({ appID: a.appID, name: a.name }))))
      .catch(() => {})
  }, [])

  // ==================== 新建 / 编辑 ====================
  const [createOpen, setCreateOpen] = useState(false)
  const [createForm] = Form.useForm<ResourceFormValues>()
  const [editTarget, setEditTarget] = useState<PlatformApiResourceItem | null>(null)
  const [editForm] = Form.useForm<ResourceFormValues>()
  const [submitting, setSubmitting] = useState(false)

  const openCreate = () => {
    createForm.resetFields()
    setCreateOpen(true)
  }

  const submitCreate = async () => {
    let values: ResourceFormValues
    try {
      values = await createForm.validateFields()
    } catch {
      return
    }
    if (!values.appID) return
    setSubmitting(true)
    try {
      await createPlatformApiResource({ name: values.name, audience: values.audience || '', appID: values.appID })
      message.success('API 资源已创建')
      setCreateOpen(false)
      void fetchData()
    } catch {
      /* 拦截器已提示 */
    } finally {
      setSubmitting(false)
    }
  }

  const openEdit = (record: PlatformApiResourceItem) => {
    setEditTarget(record)
    editForm.setFieldsValue({ name: record.name, status: record.status })
  }

  const submitEdit = async () => {
    if (!editTarget) return
    let values: ResourceFormValues
    try {
      values = await editForm.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      await updatePlatformApiResource({
        apiResourceID: editTarget.apiResourceID,
        name: values.name,
        status: values.status || editTarget.status,
      })
      message.success('保存成功')
      setEditTarget(null)
      void fetchData()
    } catch {
      /* 拦截器已提示 */
    } finally {
      setSubmitting(false)
    }
  }

  const toggleStatus = async (record: PlatformApiResourceItem, next: boolean) => {
    await updatePlatformApiResource({
      apiResourceID: record.apiResourceID,
      name: record.name,
      status: next ? 'enable' : 'disable',
    })
    await fetchData()
  }

  const columns: ColumnsType<PlatformApiResourceItem> = [
    textColumn<PlatformApiResourceItem>({ title: '名称', dataIndex: 'name', width: NAME_COL_WIDTH }),
    {
      title: '资源种类',
      dataIndex: 'resourceKind',
      key: 'resourceKind',
      width: TAG_COL_WIDTH,
      render: (v: ApiResourceKind | undefined) =>
        v === 'mcp' ? (
          <Tag color="purple" style={{ marginInlineEnd: 0 }}>
            MCP 资源
          </Tag>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>API 资源</Tag>
        ),
    },
    textColumn<PlatformApiResourceItem>({ title: 'audience', dataIndex: 'audience', width: TEXT_COL_WIDTH, monospace: true }),
    {
      title: '绑定应用',
      dataIndex: 'appName',
      key: 'appName',
      width: TAG_COL_WIDTH,
      render: (_: string, record) =>
        record.appName ? <Tag color="blue">{record.appName}</Tag> : <Tag>内置 · 不绑定</Tag>,
    },
    {
      title: 'scope 定义',
      dataIndex: 'scopeCount',
      key: 'scopeCount',
      width: COUNT_COL_WIDTH,
      render: (v: number | undefined) => <span>{v == null ? '-' : `${v} 个`}</span>,
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: STATUS_COL_WIDTH,
      render: (v: ResourceStatus, record) => (
        <StatusSwitch
          checked={v === 'enable'}
          checkedChildren="启用"
          unCheckedChildren="停用"
          confirmTitle={v === 'enable' ? '停用该 API 资源？' : '启用该 API 资源？'}
          confirmContent={
            v === 'enable'
              ? '停用后新的令牌不能再用这个 audience；已签发令牌仍有效到 exp（最长 15 分钟）。'
              : '启用后，已授予 scope 的服务账号可以重新请求该 audience。'
          }
          onConfirmChange={(next) => toggleStatus(record, next)}
        />
      ),
    },
    timeColumn<PlatformApiResourceItem>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<PlatformApiResourceItem>({ title: '更新时间', dataIndex: 'updatedAt' }),
    actionColumn<PlatformApiResourceItem>({
      max: 2,
      variant: 'icon',
      actions: (record) => [
        { key: 'scope', label: 'scope', icon: <SafetyCertificateOutlined />, onClick: () => setScopeTarget(record) },
        { key: 'edit', label: '编辑', icon: <EditOutlined />, onClick: () => openEdit(record) },
      ],
    }),
  ]

  const enableCount = useMemo(() => data.filter((r) => r.status === 'enable').length, [data])
  const disableCount = useMemo(() => data.filter((r) => r.status === 'disable').length, [data])
  const appLessCount = useMemo(() => data.filter((r) => r.builtin && !r.appID).length, [data])
  // 资源种类筛选（后端 list 不支持按 kind 过滤，前端按当前页过滤；缺省视作 api）
  const visibleData = useMemo(
    () => (kindFilter ? data.filter((r) => (r.resourceKind ?? 'api') === kindFilter) : data),
    [data, kindFilter],
  )

  return (
    <>
      <PageContainer
        title="API 资源"
        description="登记服务账号可以请求的 resource audience（同时包含 API 资源与 MCP 资源）。audience 大小写敏感、按字节精确匹配，创建后不可修改。"
        summary={
          <StatRow>
            <StatCard label="资源总数" value={total} hint="当前筛选下返回总数" />
            <StatCard label="启用" value={enableCount} hint="可被服务账号请求" accent={tokens.success} />
            <StatCard label="停用" value={disableCount} hint="新令牌不可请求" accent={tokens.textTertiary} />
            <StatCard label="app-less 内置资源" value={appLessCount} hint="仅 seed 可写" />
          </StatRow>
        }
        extra={
          <Space>
            <Button icon={<ReloadOutlined />} onClick={() => void fetchData()}>
              刷新
            </Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
              新建 API 资源
            </Button>
          </Space>
        }
        toolbar={
          <Space wrap>
            <Input.Search
              allowClear
              placeholder="搜索名称 / audience"
              prefix={<SearchOutlined />}
              style={{ width: 260 }}
              onSearch={(v) => setKeyword(v)}
            />
            <Select
              allowClear
              placeholder="状态"
              style={{ width: 110 }}
              value={statusFilter}
              onChange={(v: ResourceStatus | undefined) => setStatusFilter(v)}
              options={[
                { label: '启用', value: 'enable' },
                { label: '停用', value: 'disable' },
              ]}
            />
            <Select
              allowClear
              placeholder="全部种类"
              style={{ width: 120 }}
              value={kindFilter}
              onChange={(v: ApiResourceKind | undefined) => setKindFilter(v)}
              aria-label="按资源种类筛选"
              options={[
                { label: 'API 资源', value: 'api' },
                { label: 'MCP 资源', value: 'mcp' },
              ]}
            />
          </Space>
        }
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message="scope 定义是资源权限的唯一白名单"
          description="「scope」入口维护该资源的 scope 定义（code / 展示名 / 描述 / 状态）。MCP 资源的日常登记归租户台「自有资源」；平台台保留内置资源与兜底。停用 scope 会同步收缩已有同意。"
        />
        <Table<PlatformApiResourceItem>
          rowKey="apiResourceID"
          columns={columns}
          dataSource={visibleData}
          loading={loading}
          tableLayout="fixed"
          scroll={tableScrollX(columns)}
          pagination={{
            current: 1,
            pageSize: 10,
            total,
            showSizeChanger: true,
            showTotal: (t) => `共 ${t} 条`,
            onChange: () => undefined,
          }}
        />
      </PageContainer>

      <Modal
        title="新建 API 资源"
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        width={600}
        okText="创建资源"
        cancelText="取消"
        onOk={() => void submitCreate()}
        confirmLoading={submitting}
        destroyOnClose
      >
        <Alert
          style={{ marginBottom: 16 }}
          type="info"
          showIcon
          message="新资源必须绑定应用"
          description="app-less 资源只能由内置种子写入（如 rpapi / iam_exchange），本页不能创建。audience 创建后不可修改；比较大小写敏感、按字节精确匹配。"
        />
        <Form form={createForm} layout="vertical">
          <Form.Item name="name" label="名称" rules={[{ required: true, message: '请输入资源名称' }]}>
            <Input placeholder="如：订单中心 API" />
          </Form.Item>
          <Form.Item
            name="audience"
            label="audience"
            rules={[
              { required: true, message: '请输入 audience' },
              { max: 255, message: '最长 255 个字符' },
            ]}
            extra="服务账号在 token 端点请求 resource 时使用的值，大小写敏感。"
          >
            <Input placeholder="如：orders_api" style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }} />
          </Form.Item>
          <Form.Item
            name="appID"
            label="绑定应用"
            rules={[{ required: true, message: '请选择绑定应用（新资源不允许 app-less）' }]}
          >
            <Select
              showSearch
              optionFilterProp="label"
              placeholder="选择绑定的应用"
              options={apps.map((a) => ({ label: a.name, value: a.appID }))}
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title="编辑 API 资源"
        open={!!editTarget}
        onCancel={() => setEditTarget(null)}
        width={560}
        okText="保存"
        cancelText="取消"
        onOk={() => void submitEdit()}
        confirmLoading={submitting}
        destroyOnClose
      >
        <Form form={editForm} layout="vertical">
          <Form.Item label="audience">
            <Input value={editTarget?.audience} disabled />
          </Form.Item>
          <Form.Item label="绑定应用">
            <Input value={editTarget?.appName || '内置 · 不绑定'} disabled />
          </Form.Item>
          <Form.Item name="name" label="名称" rules={[{ required: true, message: '请输入资源名称' }]}>
            <Input />
          </Form.Item>
          <Form.Item name="status" label="状态">
            <Select
              options={[
                { label: '启用', value: 'enable' },
                { label: '停用', value: 'disable' },
              ]}
            />
          </Form.Item>
          <div style={{ color: tokens.textSecondary, fontSize: 12 }}>audience 与绑定应用创建后不可修改。</div>
        </Form>
      </Modal>
      <ScopeDrawer
        open={!!scopeTarget}
        resourceKey={scopeTarget?.apiResourceID ?? ''}
        resourceName={scopeTarget?.name ?? ''}
        resourceAudience={scopeTarget?.audience ?? ''}
        onClose={() => setScopeTarget(null)}
        loadScopes={() => getPlatformApiResourceScopes(scopeTarget?.apiResourceID ?? '')}
        createScope={async (input) => {
          await createPlatformApiResourceScope({ resourceID: scopeTarget?.apiResourceID ?? '', ...input })
          await fetchData()
        }}
        updateScope={async (input) => {
          await updatePlatformApiResourceScope({ resourceID: scopeTarget?.apiResourceID ?? '', ...input })
          await fetchData()
        }}
        deleteScope={async (scopeID) => {
          await deletePlatformApiResourceScope(scopeTarget?.apiResourceID ?? '', scopeID)
          await fetchData()
        }}
      />
    </>
  )
}
