import { useEffect, useState } from 'react'
import { Alert, Form, Input, Modal, Select, message } from 'antd'
import type { McpBindableAppItem, TenantMcpResourceItem } from '@ark-iam/types'
import { createTenantMcpResource, updateTenantMcpResource } from '@ark-iam/api'

interface ResourceFormValues {
  name: string
  audience?: string
  appID?: string
  description?: string
  termsURL?: string
  privacyURL?: string
  logoURL?: string
}

export interface ResourceFormModalProps {
  open: boolean
  /** null = 登记新资源；非空 = 编辑该资源（audience / appID 不可改） */
  resource: TenantMcpResourceItem | null
  apps: McpBindableAppItem[]
  onCancel: () => void
  onSubmitted: () => void | Promise<void>
}

/**
 * 登记 / 编辑 MCP 资源 Modal。
 *
 * 登记时校验规范 URI（audience 全局唯一、创建后不可改）与绑定应用（必填，限本租户应用）；
 * 「同意页展示（可选）」维护资源说明 / 使用条款 / 隐私政策 / Logo，空则回落 IAM 默认。
 */
export default function ResourceFormModal({ open, resource, apps, onCancel, onSubmitted }: ResourceFormModalProps) {
  const [form] = Form.useForm<ResourceFormValues>()
  const [submitting, setSubmitting] = useState(false)
  const editing = !!resource

  useEffect(() => {
    if (!open) return
    form.resetFields()
    if (resource) {
      form.setFieldsValue({
        name: resource.name,
        audience: resource.audience,
        appID: resource.appID,
        description: resource.description,
        termsURL: resource.termsURL,
        privacyURL: resource.privacyURL,
        logoURL: resource.logoURL,
      })
    }
  }, [open, resource, form])

  const submit = async () => {
    let values: ResourceFormValues
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      if (editing && resource) {
        await updateTenantMcpResource({
          resourceID: resource.resourceID,
          name: values.name,
          description: values.description ?? '',
          termsURL: values.termsURL ?? '',
          privacyURL: values.privacyURL ?? '',
          logoURL: values.logoURL ?? '',
        })
        message.success('资源已保存')
      } else {
        await createTenantMcpResource({
          name: values.name,
          audience: (values.audience ?? '').trim(),
          appID: values.appID ?? '',
          description: values.description ?? '',
          termsURL: values.termsURL ?? '',
          privacyURL: values.privacyURL ?? '',
          logoURL: values.logoURL ?? '',
        })
        message.success('已登记，等待域名控制权验证通过后开放')
      }
      onCancel()
      await onSubmitted()
    } catch {
      /* 拦截器已提示（如 audience 已存在） */
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Modal
      open={open}
      title={editing ? '编辑 MCP 资源' : '登记 MCP 资源'}
      onCancel={onCancel}
      onOk={() => void submit()}
      confirmLoading={submitting}
      okText={editing ? '保存' : '登记并验证'}
      cancelText="取消"
      width={600}
      destroyOnClose
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="登记后会校验域名控制权"
        description="资源 URI 必须为规范 URI（创建后不可修改），域名须通过本租户已验证域 / 应用站点所有权校验；共享域按路径分配。通过验证后才会开放。"
      />
      <Form form={form} layout="vertical">
        <Form.Item name="name" label="资源名称" rules={[{ required: true, message: '请输入资源名称' }, { max: 128, message: '最长 128 个字符' }]}>
          <Input placeholder="如 订单服务 MCP" />
        </Form.Item>
        <Form.Item
          name="audience"
          label="规范 URI（audience）"
          rules={[
            { required: true, message: '请输入资源 URI' },
            { max: 255, message: '最长 255 个字符' },
            { pattern: /^https?:\/\/\S+$/i, message: '请输入以 http(s):// 开头的规范 URI' },
          ]}
          extra={
            editing
              ? 'audience 创建后不可修改：token aud 与之按字节精确匹配。'
              : '全局唯一，按字节精确匹配；登记后不可修改。必须与资源端 PRM 的 resource 完全一致。'
          }
        >
          <Input
            placeholder="https://orders.example.com/mcp"
            disabled={editing}
            style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}
          />
        </Form.Item>
        <Form.Item
          name="appID"
          label="绑定应用"
          rules={[{ required: true, message: '请选择绑定应用' }]}
          extra={editing ? '绑定应用创建后不可修改。' : 'MCP 资源必须绑定本租户归属的应用。'}
        >
          <Select
            showSearch
            optionFilterProp="label"
            placeholder="选择本租户的应用"
            disabled={editing}
            options={apps.map((a) => ({ value: a.appID, label: a.name }))}
          />
        </Form.Item>

        <div style={{ fontWeight: 600, fontSize: 13, marginBottom: 8 }}>同意页展示（可选，空则回落 IAM 默认）</div>
        <Form.Item name="description" label="资源说明" rules={[{ max: 512, message: '最长 512 个字符' }]}>
          <Input placeholder="展示在同意页「将获得的资源」下方的一句话说明" />
        </Form.Item>
        <Form.Item
          name="termsURL"
          label="使用条款 URL"
          rules={[{ type: 'url', message: '请输入合法的 URL' }, { max: 1024, message: '最长 1024 个字符' }]}
        >
          <Input placeholder="https://…/terms" />
        </Form.Item>
        <Form.Item
          name="privacyURL"
          label="隐私政策 URL"
          rules={[{ type: 'url', message: '请输入合法的 URL' }, { max: 1024, message: '最长 1024 个字符' }]}
        >
          <Input placeholder="https://…/privacy" />
        </Form.Item>
        <Form.Item
          name="logoURL"
          label="Logo URL"
          rules={[{ type: 'url', message: '请输入合法的 URL' }, { max: 1024, message: '最长 1024 个字符' }]}
        >
          <Input placeholder="https://…/logo.svg" />
        </Form.Item>
      </Form>
    </Modal>
  )
}
