import { useCallback, useEffect, useState } from 'react'
import { Alert, Button, Drawer, Form, Input, Modal, Table, message } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons'
import type { ApiResourceScopeItem, ApiResourceScopeListResp, ApiResourceStatus } from '@ark-iam/types'
import {
  actionColumn,
  CODE_COL_WIDTH,
  NAME_COL_WIDTH,
  StatusSwitch,
  tableScrollX,
  TEXT_COL_WIDTH,
  textColumn,
  timeColumn,
  tokens,
} from '@ark-iam/ui'

export interface ScopeDrawerProps {
  open: boolean
  /** 资源标识；变化时重新拉取 scope（租户台=resourceID，平台台=apiResourceID） */
  resourceKey: string
  resourceName: string
  resourceAudience: string
  onClose: () => void
  /** 拉取该资源当前 scope 定义（GET .../scopes） */
  loadScopes: () => Promise<ApiResourceScopeListResp>
  /** 新增 scope（POST .../scopes） */
  createScope: (input: { code: string; name: string; description: string }) => Promise<void>
  /** 编辑 / 启停 scope（PUT .../scopes/{scopeID}） */
  updateScope: (input: { scopeID: string; name: string; description: string; status: ApiResourceStatus }) => Promise<void>
  /** 删除 scope（DELETE .../scopes/{scopeID}） */
  deleteScope: (scopeID: string) => Promise<void>
}

interface ScopeFormValues {
  code: string
  name: string
  description?: string
}

/**
 * 资源 scope 管理抽屉（租户台「自有资源」与平台台「API 资源」共用）。
 *
 * 交互：新增 / 编辑（展示名、描述）/ 启停（StatusSwitch 双向确认，停用会同步收缩已有同意）/
 * 删除（二次确认）。写操作成功后重新拉取列表，开关保持受控。
 */
export function ScopeDrawer(props: ScopeDrawerProps) {
  const { open, resourceKey, resourceName, resourceAudience, onClose, loadScopes, createScope, updateScope, deleteScope } = props
  const [rows, setRows] = useState<ApiResourceScopeItem[]>([])
  const [loading, setLoading] = useState(false)
  const [editing, setEditing] = useState<ApiResourceScopeItem | null>(null)
  const [creating, setCreating] = useState(false)
  const [saving, setSaving] = useState(false)
  const [form] = Form.useForm<ScopeFormValues>()

  const reload = useCallback(async () => {
    if (!resourceKey) return
    setLoading(true)
    try {
      const resp = await loadScopes()
      setRows(resp?.list || [])
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
    // 仅在打开 / 资源变化时重拉；loadScopes 由父组件按 resourceKey 捕获，避免每次渲染都触发
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [resourceKey])

  useEffect(() => {
    if (!open) return
    setEditing(null)
    setCreating(false)
    void reload()
  }, [open, reload])

  const openCreate = () => {
    setCreating(true)
    setEditing(null)
    form.resetFields()
  }

  const openEdit = (scope: ApiResourceScopeItem) => {
    setCreating(false)
    setEditing(scope)
    form.setFieldsValue({ code: scope.code, name: scope.name, description: scope.description })
  }

  const closeScopeModal = () => {
    setCreating(false)
    setEditing(null)
    form.resetFields()
  }

  const submitScopeModal = async () => {
    let values: ScopeFormValues
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    setSaving(true)
    try {
      if (editing) {
        await updateScope({
          scopeID: editing.scopeID,
          name: values.name,
          description: values.description ?? '',
          status: editing.status,
        })
        message.success('scope 已更新')
      } else {
        await createScope({ code: values.code.trim(), name: values.name, description: values.description ?? '' })
        message.success('scope 已新增')
      }
      closeScopeModal()
      await reload()
    } catch {
      /* 拦截器已提示（如 code 重复） */
    } finally {
      setSaving(false)
    }
  }

  const toggleScope = async (scope: ApiResourceScopeItem, next: boolean) => {
    try {
      await updateScope({
        scopeID: scope.scopeID,
        name: scope.name,
        description: scope.description,
        status: next ? 'enable' : 'disable',
      })
      await reload()
    } catch {
      /* 拦截器已提示；受控开关自动回退 */
    }
  }

  const handleDelete = async (scope: ApiResourceScopeItem) => {
    try {
      await deleteScope(scope.scopeID)
      message.success('scope 已删除')
      await reload()
    } catch {
      /* 拦截器已提示 */
    }
  }

  const columns: ColumnsType<ApiResourceScopeItem> = [
    textColumn<ApiResourceScopeItem>({ title: 'code', dataIndex: 'code', width: CODE_COL_WIDTH, monospace: true }),
    textColumn<ApiResourceScopeItem>({ title: '展示名', dataIndex: 'name', width: NAME_COL_WIDTH }),
    textColumn<ApiResourceScopeItem>({ title: '描述', dataIndex: 'description', width: TEXT_COL_WIDTH }),
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: 100,
      render: (v: ApiResourceStatus, scope) => (
        <StatusSwitch
          checked={v === 'enable'}
          checkedChildren="启用"
          unCheckedChildren="停用"
          confirmTitle={v === 'enable' ? '停用该 scope？' : '启用该 scope？'}
          confirmContent={
            v === 'enable'
              ? '停用后：已有同意里该 scope 不再生效（同步收缩），旧 grant 不能恢复已停用权限。'
              : '启用后：用户后续同意时才会包含该 scope；此前已撤销的授权不会自动恢复。'
          }
          onConfirmChange={(next) => toggleScope(scope, next)}
        />
      ),
    },
    timeColumn<ApiResourceScopeItem>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<ApiResourceScopeItem>({ title: '更新时间', dataIndex: 'updatedAt', placeholder: '-' }),
    actionColumn<ApiResourceScopeItem>({
      max: 2,
      variant: 'icon',
      actions: (scope) => [
        { key: 'edit', label: '编辑', icon: <EditOutlined />, onClick: () => openEdit(scope) },
        {
          key: 'delete',
          label: '删除',
          icon: <DeleteOutlined />,
          danger: true,
          confirm: '删除后该 scope 从同意范围白名单移除，且不可恢复。确认删除？',
          onClick: () => void handleDelete(scope),
        },
      ],
    }),
  ]

  return (
    <>
      <Drawer
        open={open}
        onClose={onClose}
        width={1180}
        destroyOnClose
        title={
          <div>
            <div style={{ fontSize: 16, fontWeight: 600 }}>{resourceName} · scope 管理</div>
            <div
              style={{
                fontSize: 12,
                color: tokens.textSecondary,
                fontWeight: 400,
                fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
              }}
            >
              {resourceAudience}
            </div>
          </div>
        }
        extra={
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新增 scope
          </Button>
        }
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message="scope 是资源权限的唯一白名单"
          description="授权时用户同意的只能是这里启用的 scope。停用一个 scope 会同步收缩：已有同意里该 scope 不再生效，旧 grant 不能恢复已停用权限。停用整个资源则先在 IAM 拒绝，再异步清理副本与授权。"
        />
        <Table<ApiResourceScopeItem>
          rowKey="scopeID"
          size="small"
          columns={columns}
          dataSource={rows}
          loading={loading}
          pagination={false}
          tableLayout="fixed"
          scroll={tableScrollX(columns)}
          locale={{ emptyText: '还没有 scope 定义，点右上角「新增 scope」开始' }}
        />
      </Drawer>

      <Modal
        open={creating || !!editing}
        title={editing ? '编辑 scope' : '新增 scope'}
        onCancel={closeScopeModal}
        onOk={() => void submitScopeModal()}
        confirmLoading={saving}
        okText="保存"
        cancelText="取消"
        width={520}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Form.Item
            name="code"
            label="scope code"
            rules={[
              { required: true, message: '请输入 scope code' },
              { max: 128, message: '最长 128 个字符' },
            ]}
            extra="按资源 + code 唯一；如 orders:read。创建后不可修改。"
          >
            <Input placeholder="如 orders:read" disabled={!!editing} style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }} />
          </Form.Item>
          <Form.Item name="name" label="展示名" rules={[{ required: true, message: '请输入展示名' }, { max: 64, message: '最长 64 个字符' }]}>
            <Input placeholder="如 读取订单" />
          </Form.Item>
          <Form.Item name="description" label="描述" rules={[{ max: 256, message: '最长 256 个字符' }]}>
            <Input.TextArea rows={2} placeholder="展示在同意页上的说明" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}
