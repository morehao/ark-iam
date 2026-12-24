import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Select, Space, Table, message } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { EditOutlined, PlusOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import type { OAuthTrustDomainItem, OAuthTrustDomainPurpose } from '@ark-iam/types'
import {
  createOAuthTrustDomain,
  getOAuthTrustDomains,
  updateOAuthTrustDomain,
  updateOAuthTrustDomainStatus,
} from '@ark-iam/api'
import {
  actionColumn,
  CODE_COL_WIDTH,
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
import { TrustDomainPurposeTag } from '../../../mcp/tags'

interface TrustDomainFormValues {
  domain: string
  purpose: OAuthTrustDomainPurpose
  note?: string
}

/**
 * 平台台 → 授权治理 → 信任域（/mcp/trust）。
 *
 * 平台级全局策略：允许 CIMD 客户端来源（client_id 是 HTTPS URL 的自声明客户端）与资源可登记的共享域。
 * 「CIMD 元数据只能声明自己，不能自行授予资源」。
 */
export default function PlatformOAuthTrustDomainPage() {
  const [data, setData] = useState<OAuthTrustDomainItem[]>([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')

  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<OAuthTrustDomainItem | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm<TrustDomainFormValues>()

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getOAuthTrustDomains()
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
    return kw ? data.filter((d) => d.domain.toLowerCase().includes(kw)) : data
  }, [data, keyword])

  const enabledCount = data.filter((d) => d.status === 'enable').length

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    setModalOpen(true)
  }

  const openEdit = (record: OAuthTrustDomainItem) => {
    setEditing(record)
    form.setFieldsValue({ domain: record.domain, purpose: record.purpose, note: record.note })
    setModalOpen(true)
  }

  const submit = async () => {
    let values: TrustDomainFormValues
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    const domain = values.domain.trim()
    const duplicated = data.some(
      (d) =>
        d.domain === domain &&
        d.purpose === values.purpose &&
        (!editing || d.trustDomainID !== editing.trustDomainID),
    )
    if (duplicated) {
      message.warning('该用途下信任域已存在')
      return
    }
    setSubmitting(true)
    try {
      if (editing) {
        await updateOAuthTrustDomain({
          trustDomainID: editing.trustDomainID,
          domain,
          purpose: values.purpose,
          // 编辑弹窗不改「验证方式」；后端 Update 会把空串写回，故必须回传现值（T8 的 PATCH 只覆盖全部字段）
          verifiedBy: editing.verifiedBy,
          note: values.note ?? '',
        })
        message.success('信任域已更新')
      } else {
        await createOAuthTrustDomain({ domain, purpose: values.purpose, note: values.note ?? '' })
        message.success('信任域已新增')
      }
      setModalOpen(false)
      setEditing(null)
      await load()
    } catch {
      /* 拦截器已提示 */
    } finally {
      setSubmitting(false)
    }
  }

  const toggleStatus = async (record: OAuthTrustDomainItem, next: boolean) => {
    await updateOAuthTrustDomainStatus({ trustDomainID: record.trustDomainID, status: next ? 'enable' : 'disable' })
    await load()
  }

  const columns: ColumnsType<OAuthTrustDomainItem> = [
    textColumn<OAuthTrustDomainItem>({ title: '信任域', dataIndex: 'domain', width: NAME_COL_WIDTH, monospace: true }),
    {
      title: '用途',
      dataIndex: 'purpose',
      key: 'purpose',
      width: TAG_COL_WIDTH,
      render: (v: OAuthTrustDomainPurpose) => <TrustDomainPurposeTag purpose={v} />,
    },
    textColumn<OAuthTrustDomainItem>({ title: '验证方式', dataIndex: 'verifiedBy', width: CODE_COL_WIDTH }),
    textColumn<OAuthTrustDomainItem>({ title: '说明', dataIndex: 'note', width: TEXT_COL_WIDTH }),
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: STATUS_COL_WIDTH,
      render: (v: OAuthTrustDomainItem['status'], record) => (
        <StatusSwitch
          checked={v === 'enable'}
          checkedChildren="启用"
          unCheckedChildren="停用"
          confirmTitle={v === 'enable' ? '停用该信任域？' : '启用该信任域？'}
          confirmContent={
            v === 'enable'
              ? '停用后，该来源的 CIMD 客户端元数据将不再被解析；已同意的授权不变。'
              : '启用后，该来源的客户端可再次被解析；CIMD 仍须通过信任域 + 用户同意。'
          }
          onConfirmChange={(next) => toggleStatus(record, next)}
        />
      ),
    },
    timeColumn<OAuthTrustDomainItem>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<OAuthTrustDomainItem>({ title: '更新时间', dataIndex: 'updatedAt', placeholder: '-' }),
    actionColumn<OAuthTrustDomainItem>({
      max: 1,
      variant: 'icon',
      actions: (record) => [
        { key: 'edit', label: '编辑', icon: <EditOutlined />, onClick: () => openEdit(record) },
      ],
    }),
  ]

  return (
    <>
      <PageContainer
        title="信任域"
        description="平台侧全局策略：允许 CIMD 客户端来源（client_id 是 HTTPS URL 的自声明客户端）与资源可登记的共享域。"
        extra={
          <Space>
            <Button icon={<ReloadOutlined />} onClick={() => void load()}>
              刷新
            </Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
              新增信任域
            </Button>
          </Space>
        }
        summary={
          <StatRow>
            <StatCard label="信任域" value={data.length} hint="CIMD 来源与共享域" />
            <StatCard label="启用" value={enabledCount} hint="当前生效" accent={tokens.success} />
            <StatCard label="停用" value={data.length - enabledCount} hint="拒绝解析" accent={tokens.textTertiary} />
          </StatRow>
        }
        toolbar={
          <Input
            allowClear
            prefix={<SearchOutlined />}
            placeholder="搜索信任域"
            style={{ width: 240 }}
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
          />
        }
      >
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 14 }}
          message="CIMD 元数据只能声明自己，不能自行授予资源"
          description="CIMD 客户端可提供的只是「我是谁」；可访问的资源和 scope 一律来自 IAM 目录与用户的明确同意。抓取只允许公网 HTTPS，禁止重定向与内网地址。"
        />
        <Table<OAuthTrustDomainItem>
          rowKey="trustDomainID"
          size="middle"
          columns={columns}
          dataSource={filtered}
          loading={loading}
          pagination={false}
          tableLayout="fixed"
          scroll={tableScrollX(columns)}
          locale={{ emptyText: '暂无信任域' }}
        />
      </PageContainer>

      <Modal
        open={modalOpen}
        title={editing ? '编辑信任域' : '新增信任域'}
        onCancel={() => {
          setModalOpen(false)
          setEditing(null)
        }}
        onOk={() => void submit()}
        confirmLoading={submitting}
        okText={editing ? '保存' : '新增'}
        cancelText="取消"
        width={480}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Form.Item
            name="domain"
            label="域名 / 通配域"
            rules={[{ required: true, message: '请输入域名' }, { max: 256, message: '最长 256 个字符' }]}
            extra="只允许公网 HTTPS 来源；如 *.example.com 或 claude.ai。"
          >
            <Input placeholder="如 *.example.com 或 claude.ai" />
          </Form.Item>
          <Form.Item name="purpose" label="用途" rules={[{ required: true, message: '请选择用途' }]}>
            <Select
              options={[
                { value: 'cimd', label: 'CIMD 客户端来源' },
                { value: 'resource', label: '资源共享域' },
              ]}
            />
          </Form.Item>
          <Form.Item name="note" label="说明" rules={[{ max: 256, message: '最长 256 个字符' }]}>
            <Input.TextArea rows={2} placeholder="备注用途 / 依据（可选）" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}
