import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Modal, Tabs, Descriptions, Form, Input, Button, Table, Select, message, Space, Avatar, Tag, Tooltip } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { RollbackOutlined } from '@ant-design/icons'
import {
  getMyOAuthGrants,
  getPersonDetail,
  revokeMyOAuthGrant,
  updatePassword,
  getSessionList,
  revokeSession,
  revokeAllSessions,
} from '@ark-iam/api'
import type { OAuthGrantItem, OAuthGrantStatus, PersonDetailResp, SessionResp } from '@ark-iam/types'
import { brand, tokens } from './theme'
import {
  actionColumn,
  NAME_COL_WIDTH,
  STATUS_COL_WIDTH,
  tableScrollX,
  TAG_COL_WIDTH,
  TEXT_COL_WIDTH,
  textColumn,
} from './columns'
import { IDCell } from './IDCell'
import { EllipsisCell } from './EllipsisCell'
import { RowActions } from './RowActions'
import { timeColumn } from './TimeCell'

/** 撤销来源文案（V1 iam_oauth_grant.revoked_by）；与 console 侧常量同口径。 */
const GRANT_REVOKED_BY_LABEL: Record<string, string> = {
  user: '用户本人',
  tenant: '租户管理员',
  platform: '平台兜底',
  resource: '资源停用',
  member_removed: '成员移除',
}

const OFFLINE_ACCESS_SCOPE = 'offline_access'

interface Props {
  open: boolean
  onClose: () => void
}

export function ProfileCenter({ open, onClose }: Props) {
  const [person, setPerson] = useState<PersonDetailResp | null>(null)
  const [sessions, setSessions] = useState<SessionResp[]>([])
  const [loading, setLoading] = useState(false)
  const [form] = Form.useForm()

  // 个人中心 →「我的授权」（V1 A5）：按租户展示客户端 / 资源 / 权限 / 时间，逐条撤销。
  // 数据来源：@ark-iam/api 的 getMyOAuthGrants / revokeMyOAuthGrant（T5 为 mock，T15 接真实 API）。
  const [tab, setTab] = useState('info')
  const [grants, setGrants] = useState<OAuthGrantItem[]>([])
  const [grantsLoading, setGrantsLoading] = useState(false)
  const [grantTenant, setGrantTenant] = useState<string>('all')
  const [grantResource, setGrantResource] = useState<string>('all')
  const [grantStatus, setGrantStatus] = useState<'all' | OAuthGrantStatus>('all')

  const loadPerson = useCallback(async () => {
    try {
      setPerson(await getPersonDetail())
    } catch {
      /* 拦截器已提示 */
    }
  }, [])

  // 会话接口默认 10 条/页，这里拉取前 5 页以便展示更多会话
  const loadSessions = useCallback(async () => {
    setLoading(true)
    try {
      const pages = await Promise.all(
        [1, 2, 3, 4, 5].map((p) => getSessionList({ page: p, pageSize: 10 }).catch(() => ({ list: [], total: 0 }))),
      )
      const seen = new Set<string>()
      const merged: SessionResp[] = []
      for (const resp of pages) {
        for (const s of resp.list || []) {
          if (!seen.has(s.id)) {
            seen.add(s.id)
            merged.push(s)
          }
        }
      }
      setSessions(merged)
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    if (open) {
      void loadPerson()
      void loadSessions()
    }
  }, [open, loadPerson, loadSessions])

  const loadGrants = useCallback(async () => {
    setGrantsLoading(true)
    try {
      const resp = await getMyOAuthGrants()
      setGrants(resp?.list || [])
    } catch {
      /* 拦截器已提示 */
    } finally {
      setGrantsLoading(false)
    }
  }, [])

  // 仅在「我的授权」Tab 激活时拉取，避免打开个人中心就触发无关请求。
  useEffect(() => {
    if (open && tab === 'grants') void loadGrants()
  }, [open, tab, loadGrants])

  const grantTenantOptions = useMemo(() => {
    const seen = new Map<string, string>()
    grants.forEach((g) => seen.set(g.tenantID, g.tenantName))
    return [{ value: 'all', label: '全部租户' }, ...Array.from(seen, ([value, label]) => ({ value, label }))]
  }, [grants])

  const grantResourceOptions = useMemo(() => {
    const seen = new Map<string, string>()
    grants.forEach((g) => seen.set(g.resourceID, g.resourceName))
    return [{ value: 'all', label: '全部资源' }, ...Array.from(seen, ([value, label]) => ({ value, label }))]
  }, [grants])

  const filteredGrants = useMemo(
    () =>
      grants.filter(
        (g) =>
          (grantTenant === 'all' || g.tenantID === grantTenant) &&
          (grantResource === 'all' || g.resourceID === grantResource) &&
          (grantStatus === 'all' || g.status === grantStatus),
      ),
    [grants, grantTenant, grantResource, grantStatus],
  )

  const handleRevokeGrant = async (g: OAuthGrantItem) => {
    try {
      await revokeMyOAuthGrant(g.grantID)
      message.success('授权已撤销：刷新令牌立即失效，已签发的访问令牌最迟在有效期到期时失效')
      await loadGrants()
    } catch {
      /* 拦截器已提示 */
    }
  }

  const submitPassword = async () => {
    try {
      const values = await form.validateFields()
      if (values.newPassword !== values.confirmPassword) {
        message.warning('两次输入的新密码不一致')
        return
      }
      await updatePassword({ oldPassword: values.oldPassword, newPassword: values.newPassword })
      message.success('密码已修改')
      form.resetFields()
    } catch {
      // 校验或请求失败，错误已由拦截器提示
    }
  }

  const columns = [
    { title: '会话ID', dataIndex: 'sessionID', key: 'sessionID', width: 160, render: (v: string) => <IDCell value={v} /> },
    { title: '客户端', dataIndex: 'clientType', key: 'clientType', width: 110 },
    { title: 'IP', dataIndex: 'clientIP', key: 'clientIP', width: 130 },
    {
      title: '状态',
      dataIndex: 'isActive',
      key: 'isActive',
      width: 90,
      render: (v: boolean) => (v ? <Tag color="success">活跃</Tag> : <Tag color="default">已失效</Tag>),
    },
    {
      title: 'UserAgent',
      dataIndex: 'userAgent',
      key: 'userAgent',
      render: (v: string) => <EllipsisCell value={v} />,
    },
    timeColumn<SessionResp>({ title: '创建时间', dataIndex: 'createdAt' }),
    {
      title: '操作',
      key: 'action',
      width: 90,
      render: (_: unknown, record: SessionResp) => (
        <RowActions
          actions={[
            {
              key: 'revoke',
              label: '撤销',
              danger: true,
              confirm: '确认撤销该会话？',
              onClick: () => {
                void revokeSession(record.id)
                  .then(() => {
                    message.success('已撤销')
                    void loadSessions()
                  })
                  .catch(() => message.error('撤销会话失败'))
              },
            },
          ]}
        />
      ),
    },
  ]

  const grantColumns: ColumnsType<OAuthGrantItem> = [
    {
      title: '客户端',
      key: 'client',
      width: NAME_COL_WIDTH,
      render: (_: unknown, g: OAuthGrantItem) => (
        <div style={{ minWidth: 0 }}>
          <EllipsisCell value={g.clientName || g.clientID} />
          <div style={{ display: 'flex', alignItems: 'baseline', gap: 4, fontSize: 12, color: tokens.textTertiary }}>
            <span style={{ flexShrink: 0 }}>{g.clientKind === 'cimd' ? 'CIMD 自声明' : '预注册客户端'}</span>
            <EllipsisCell value={g.clientSource} />
          </div>
        </div>
      ),
    },
    {
      title: '资源',
      key: 'resource',
      width: NAME_COL_WIDTH,
      render: (_: unknown, g: OAuthGrantItem) => (
        <div style={{ minWidth: 0 }}>
          <EllipsisCell value={g.resourceName} />
          <EllipsisCell value={g.resourceURI} monospace />
        </div>
      ),
    },
    textColumn<OAuthGrantItem>({ title: '租户', dataIndex: 'tenantName', width: TAG_COL_WIDTH }),
    {
      title: '权限',
      key: 'scopes',
      width: TEXT_COL_WIDTH,
      render: (_: unknown, g: OAuthGrantItem) => (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
          {(g.scopes || []).map((scope) => (
            <Tag
              key={scope}
              color={scope === OFFLINE_ACCESS_SCOPE ? 'gold' : 'blue'}
              style={{ marginInlineEnd: 0, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}
            >
              {scope}
            </Tag>
          ))}
        </div>
      ),
    },
    {
      title: '状态',
      key: 'status',
      width: STATUS_COL_WIDTH,
      render: (_: unknown, g: OAuthGrantItem) => {
        const meta = g.status === 'active' ? { label: '生效中', color: 'success' as const } : { label: '已撤销', color: 'error' as const }
        const tag = <Tag color={meta.color}>{meta.label}</Tag>
        return g.status === 'revoked' && g.revokedBy ? (
          <Tooltip title={`撤销来源：${GRANT_REVOKED_BY_LABEL[g.revokedBy] ?? g.revokedBy}`}>{tag}</Tooltip>
        ) : (
          tag
        )
      },
    },
    timeColumn<OAuthGrantItem>({ title: '授权时间', dataIndex: 'lastGrantedAt' }),
    actionColumn<OAuthGrantItem>({
      max: 1,
      variant: 'icon',
      actions: (g) => [
        {
          key: 'revoke',
          label: '撤销',
          icon: <RollbackOutlined />,
          danger: true,
          hidden: g.status !== 'active',
          confirm: '撤销后该客户端将立即失去访问权限，刷新令牌同时失效（已签发的访问令牌最迟在有效期到期时失效）。确认撤销？',
          onClick: () => void handleRevokeGrant(g),
        },
      ],
    }),
  ]

  return (
    <Modal
      title="个人中心"
      open={open}
      onCancel={onClose}
      footer={null}
      width={tab === 'grants' ? 1100 : 760}
      styles={{ body: { paddingTop: 12 } }}
    >
      <Tabs
        activeKey={tab}
        onChange={setTab}
        items={[
          {
            key: 'info',
            label: '个人信息',
            children: (
              <div>
                <Space size={20} align="center" style={{ marginBottom: 20 }}>
                  <Avatar size={56} style={{ background: brand.gradient, fontSize: 22 }}>
                    {person?.name?.charAt(0)?.toUpperCase() || 'U'}
                  </Avatar>
                  <div>
                    <div style={{ fontSize: 18, fontWeight: 700 }}>
                      {person?.name || '-'}
                      {person?.status === 'suspended' && <Tag color="error" style={{ marginLeft: 8 }}>已挂起</Tag>}
                    </div>
                    <div style={{ color: brand.textSecondary }}>@{person?.username || '-'}</div>
                  </div>
                </Space>
                <Descriptions column={1} bordered size="small">
                  <Descriptions.Item label="账号">{person?.username ?? '-'}</Descriptions.Item>
                  <Descriptions.Item label="姓名">{person?.name ?? '-'}</Descriptions.Item>
                  <Descriptions.Item label="邮箱">{person?.primaryEmail ?? '-'}</Descriptions.Item>
                  <Descriptions.Item label="手机号">{person?.primaryPhone ?? '-'}</Descriptions.Item>
                </Descriptions>
              </div>
            ),
          },
          {
            key: 'password',
            label: '修改密码',
            children: (
              <Form form={form} layout="vertical" style={{ maxWidth: 420 }}>
                <Form.Item name="oldPassword" label="原密码" rules={[{ required: true, message: '请输入原密码' }]}>
                  <Input.Password />
                </Form.Item>
                <Form.Item
                  name="newPassword"
                  label="新密码"
                  rules={[
                    { required: true, message: '请输入新密码' },
                    { min: 8, message: '至少 8 位，需含大小写字母和数字' },
                  ]}
                >
                  <Input.Password />
                </Form.Item>
                <Form.Item
                  name="confirmPassword"
                  label="确认新密码"
                  rules={[{ required: true, message: '请再次输入新密码' }]}
                >
                  <Input.Password />
                </Form.Item>
                <Button type="primary" onClick={() => void submitPassword()}>
                  确认修改
                </Button>
              </Form>
            ),
          },
          {
            key: 'session',
            label: '会话管理',
            children: (
              <>
                <Space style={{ marginBottom: 12 }}>
                  <Button
                    danger
                    onClick={() =>
                      void revokeAllSessions()
                        .then(() => {
                          message.success('已撤销全部会话')
                          void loadSessions()
                        })
                        .catch(() => message.error('撤销全部会话失败'))
                    }
                  >
                    撤销全部会话
                  </Button>
                  <span style={{ color: brand.textSecondary, fontSize: 12 }}>共 {sessions.length} 条（含历史失效会话）</span>
                </Space>
                <Table<SessionResp>
                  rowKey="id"
                  columns={columns}
                  dataSource={sessions}
                  loading={loading}
                  pagination={{ pageSize: 10, showSizeChanger: false, showTotal: (t) => `共 ${t} 条` }}
                  scroll={{ x: 820 }}
                />
              </>
            ),
          },
          {
            key: 'grants',
            label: '我的授权',
            children: (
              <>
                <Alert
                  type="info"
                  showIcon
                  style={{ marginBottom: 12 }}
                  message="这里列出「你本人」通过第三方客户端授权过的资源"
                  description="一个授权只对它的租户、资源和权限范围有效。撤销后：刷新立即被拒，已签发的访问令牌最迟在有效期（≤15 分钟）到期失效。按租户隔离：同一资源在不同租户的两份授权互相独立。"
                />
                <Space wrap style={{ marginBottom: 12 }}>
                  <Select
                    value={grantTenant}
                    onChange={setGrantTenant}
                    options={grantTenantOptions}
                    style={{ width: 150 }}
                    aria-label="按租户筛选"
                  />
                  <Select
                    value={grantResource}
                    onChange={setGrantResource}
                    options={grantResourceOptions}
                    style={{ width: 180 }}
                    aria-label="按资源筛选"
                  />
                  <Select
                    value={grantStatus}
                    onChange={(v: 'all' | OAuthGrantStatus) => setGrantStatus(v)}
                    options={[
                      { value: 'all', label: '全部状态' },
                      { value: 'active', label: '生效中' },
                      { value: 'revoked', label: '已撤销' },
                    ]}
                    style={{ width: 120 }}
                    aria-label="按状态筛选"
                  />
                </Space>
                <Table<OAuthGrantItem>
                  rowKey="grantID"
                  size="middle"
                  columns={grantColumns}
                  dataSource={filteredGrants}
                  loading={grantsLoading}
                  pagination={{ pageSize: 8, showSizeChanger: false, showTotal: (t) => `共 ${t} 条` }}
                  tableLayout="fixed"
                  scroll={tableScrollX(grantColumns)}
                  locale={{ emptyText: '没有符合条件的授权' }}
                />
                <div style={{ marginTop: 10, fontSize: 12, color: tokens.textTertiary }}>
                  共 {filteredGrants.length} 条授权（含已撤销）。授权时间取最近一次同意；点「撤销」立刻生效。
                </div>
              </>
            ),
          },
        ]}
      />
    </Modal>
  )
}
