import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  Alert,
  Avatar,
  Button,
  Descriptions,
  Drawer,
  Form,
  Input,
  Modal,
  Select,
  Space,
  Table,
  Tabs,
  Tag,
  TreeSelect,
  Typography,
  message,
} from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { DeleteOutlined, EditOutlined, KeyOutlined, PlusOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import {
  actionColumn,
  fmtTime,
  NAME_COL_WIDTH,
  nameColumn,
  PageContainer,
  StatCard,
  StatRow,
  STATUS_COL_WIDTH,
  StatusSwitch,
  tableScrollX,
  textColumn,
  TEXT_COL_WIDTH,
  timeColumn,
  tokens,
} from '@ark-iam/ui'
import type {
  DepartmentItem,
  TenantMachineUserDetail,
  TenantMachineUserItem,
  TenantMachineUserUpdateReq,
  TenantServiceAccountCredentialItem,
  TenantServiceAccountCredentialCreateResp,
  UserStatus,
} from '@ark-iam/types'
import {
  createMachineUser,
  deleteMachineUser,
  getDepartmentTree,
  getMachineUserCredentials,
  getMachineUserDetail,
  getMachineUserPageList,
  revokeMachineUserCredential,
  updateMachineUser,
  updateMachineUserStatus,
} from '@ark-iam/api'
import { useNavigate } from 'react-router-dom'
import RoleAssignEditor from '../../../components/RoleAssignEditor'
import ServiceAccountCredentialsTab from './ServiceAccountCredentialsTab'
import ServiceAccountScopesTab from './ServiceAccountScopesTab'
import { CreateCredentialModal, CreatedCredentialModal } from './CreateCredentialModal'
import { credentialState } from './credentialState'
import { SERVICE_ACCOUNT_CREDENTIALS_PATH } from '../../../routes'

type DetailTab = 'credentials' | 'scopes' | 'roles' | 'departments' | 'info'

function pickDepts<T extends { relationType: string }>(depts: T[], type: string): T[] {
  return (depts || []).filter((o) => o.relationType === type)
}

function toTreeSelect(list: DepartmentItem[]): any[] {
  return list.map((n) => ({
    title: n.name,
    value: n.departmentID,
    children: n.children?.length ? toTreeSelect(n.children) : undefined,
  }))
}

function sameSet(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false
  const set = new Set(b)
  return a.every((v) => set.has(v))
}

function DepartmentsTab({ detail, onEdit }: { detail: TenantMachineUserDetail; onEdit: () => void }) {
  const primary = pickDepts(detail.departments, 'primary')
  const secondary = pickDepts(detail.departments, 'secondary')
  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Descriptions size="small" column={1} bordered>
        <Descriptions.Item label="主部门">
          {primary.length ? (
            <Space wrap>
              {primary.map((d) => (
                <Tag key={d.departmentID} color="blue">
                  {d.departmentName || '-'}
                </Tag>
              ))}
            </Space>
          ) : (
            <span style={{ color: tokens.textPlaceholder }}>-</span>
          )}
        </Descriptions.Item>
        <Descriptions.Item label="参与部门">
          {secondary.length ? (
            <Space wrap>
              {secondary.map((d) => (
                <Tag key={d.departmentID}>{d.departmentName || '-'}</Tag>
              ))}
            </Space>
          ) : (
            <span style={{ color: tokens.textPlaceholder }}>未设置</span>
          )}
        </Descriptions.Item>
      </Descriptions>
      <div style={{ color: tokens.textSecondary, fontSize: 12 }}>
        主部门唯一且必填；参与部门可多条。部门归属用于主体归口，不代表任何 API 权限。
      </div>
      <Button type="primary" onClick={onEdit} style={{ alignSelf: 'flex-start' }}>
        编辑
      </Button>
    </Space>
  )
}

function InfoTab({ detail }: { detail: TenantMachineUserDetail }) {
  const clientID = detail.clientID || `sa_${detail.machineUserID}`
  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Descriptions size="small" column={1} bordered>
        <Descriptions.Item label="名称">{detail.name}</Descriptions.Item>
        <Descriptions.Item label="描述">{detail.description || '-'}</Descriptions.Item>
        <Descriptions.Item label="服务账号 ID">
          <Typography.Text copyable style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 12 }}>
            {detail.machineUserID}
          </Typography.Text>
        </Descriptions.Item>
        <Descriptions.Item label="OAuth client_id">
          <Space direction="vertical" size={2}>
            <Typography.Text copyable style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 12 }}>
              {clientID}
            </Typography.Text>
            <span style={{ color: tokens.textSecondary, fontSize: 12 }}>
              换取令牌时使用这个 client_id 与凭据；它不随凭据轮换而变化。
            </span>
          </Space>
        </Descriptions.Item>
        <Descriptions.Item label="状态">{detail.status === 'active' ? '启用' : '已挂起'}</Descriptions.Item>
        <Descriptions.Item label="创建时间">{fmtTime(detail.createdAt)}</Descriptions.Item>
        <Descriptions.Item label="更新时间">{fmtTime(detail.updatedAt)}</Descriptions.Item>
      </Descriptions>
    </Space>
  )
}

/**
 * 租户控制台一级菜单「服务账号」页面（/service-account）。
 *
 * 原「用户管理」里的服务账号 Tab 整体迁出到这里；服务账号详情五个 Tab：
 * 凭据 / API 权限 / 角色 / 部门 / 基础信息。凭据总览是同页内二级入口（/service-account/credentials），
 * 不占一级菜单。
 */
export default function TenantServiceAccountPage() {
  const navigate = useNavigate()

  // ==================== 列表 ====================
  const [data, setData] = useState<TenantMachineUserItem[]>([])
  const [loading, setLoading] = useState(false)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(10)
  const [total, setTotal] = useState(0)
  const [keyword, setKeyword] = useState('')
  const [status, setStatus] = useState<UserStatus | undefined>()

  const fetchData = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getMachineUserPageList({
        page,
        pageSize,
        name: keyword || undefined,
        status,
      })
      setData(resp?.list || [])
      setTotal(resp?.total || 0)
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }, [page, pageSize, keyword, status])

  useEffect(() => {
    void fetchData()
  }, [fetchData])

  // 摘要卡：启用/挂起取当前页数据；30 天内到期凭据需要按当前页服务账号拉凭据汇总。
  const activeCount = useMemo(() => data.filter((a) => a.status === 'active').length, [data])
  const suspendedCount = useMemo(() => data.filter((a) => a.status === 'suspended').length, [data])
  const [expiringCount, setExpiringCount] = useState(0)
  useEffect(() => {
    let alive = true
    if (data.length === 0) {
      setExpiringCount(0)
      return
    }
    Promise.all(data.map((a) => getMachineUserCredentials(a.machineUserID).catch(() => null)))
      .then((resps) => {
        if (!alive) return
        const all = resps.flatMap((r) => r?.list ?? [])
        setExpiringCount(all.filter((c) => credentialState(c) === 'expiring').length)
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [data])

  // ==================== 创建 / 编辑服务账号 ====================
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<TenantMachineUserItem | null>(null)
  const [form] = Form.useForm()
  const [submitLoading, setSubmitLoading] = useState(false)
  const [deptBefore, setDeptBefore] = useState<{ primaryDepartmentID?: string; secondaryDepartmentIDs: string[] }>({
    secondaryDepartmentIDs: [],
  })
  const [deptTree, setDeptTree] = useState<DepartmentItem[]>([])

  useEffect(() => {
    getDepartmentTree()
      .then((resp) => setDeptTree(resp?.list || []))
      .catch(() => {})
  }, [])

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    setModalOpen(true)
  }

  const openEdit = async (record: TenantMachineUserItem) => {
    const detail = await getMachineUserDetail(record.machineUserID).catch(() => null)
    if (!detail) return
    const nextPrimary = pickDepts(detail.departments, 'primary')[0]?.departmentID || detail.primaryDepartmentID || ''
    const nextSecondary = pickDepts(detail.departments, 'secondary').map((o) => o.departmentID)
    setDeptBefore({ primaryDepartmentID: nextPrimary || undefined, secondaryDepartmentIDs: nextSecondary })
    setEditing(record)
    form.setFieldsValue({
      name: detail.name,
      description: detail.description,
      primaryDepartmentID: nextPrimary || undefined,
      secondaryDepartmentIDs: nextSecondary,
    })
    setModalOpen(true)
  }

  const submitMachine = async () => {
    try {
      const values = await form.validateFields()
      setSubmitLoading(true)
      if (editing) {
        const secondary = values.secondaryDepartmentIDs || []
        const req: TenantMachineUserUpdateReq = {
          machineUserID: editing.machineUserID,
          name: values.name,
          description: values.description || '',
        }
        if (values.primaryDepartmentID !== deptBefore.primaryDepartmentID) req.primaryDepartmentID = values.primaryDepartmentID
        if (!sameSet(secondary, deptBefore.secondaryDepartmentIDs)) req.secondaryDepartmentIDs = secondary
        await updateMachineUser(req)
        message.success('保存成功')
      } else {
        await createMachineUser({
          name: values.name,
          description: values.description || '',
          primaryDepartmentID: values.primaryDepartmentID,
          secondaryDepartmentIDs: values.secondaryDepartmentIDs || [],
        })
        message.success('创建成功')
      }
      setModalOpen(false)
      void fetchData()
      if (detailOpen && editing && detail && detail.machineUserID === editing.machineUserID) {
        getMachineUserDetail(editing.machineUserID)
          .then(setDetail)
          .catch(() => {})
      }
    } catch {
      /* 校验或请求失败 */
    } finally {
      setSubmitLoading(false)
    }
  }

  const toggleSuspended = async (record: TenantMachineUserItem, next: UserStatus) => {
    await updateMachineUserStatus(record.machineUserID, next)
    await fetchData()
  }

  const handleDelete = async (record: TenantMachineUserItem) => {
    try {
      await deleteMachineUser(record.machineUserID)
      message.success('删除成功')
      void fetchData()
    } catch {
      /* 仍有有效凭据等错误由拦截器提示 */
    }
  }

  // ==================== 详情抽屉 ====================
  const [detailOpen, setDetailOpen] = useState(false)
  const [detail, setDetail] = useState<TenantMachineUserDetail | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailTab, setDetailTab] = useState<DetailTab>('credentials')
  const [credentials, setCredentials] = useState<TenantServiceAccountCredentialItem[]>([])
  const [credentialsLoading, setCredentialsLoading] = useState(false)

  const loadCredentials = useCallback(async (machineUserID: string) => {
    setCredentialsLoading(true)
    try {
      const resp = await getMachineUserCredentials(machineUserID)
      setCredentials(resp?.list || [])
    } catch {
      /* 拦截器已提示 */
    } finally {
      setCredentialsLoading(false)
    }
  }, [])

  const openDetail = async (record: TenantMachineUserItem) => {
    setDetailOpen(true)
    setDetailTab('credentials')
    setDetail(null)
    setCredentials([])
    setDetailLoading(true)
    try {
      const d = await getMachineUserDetail(record.machineUserID)
      setDetail(d)
    } catch {
      /* 拦截器已提示 */
    } finally {
      setDetailLoading(false)
    }
    void loadCredentials(record.machineUserID)
  }

  const closeDetail = () => {
    setDetailOpen(false)
    setDetail(null)
    setCredentials([])
  }

  const refreshDetail = useCallback(async (machineUserID: string) => {
    const d = await getMachineUserDetail(machineUserID).catch(() => null)
    if (d) setDetail(d)
  }, [])

  const handleRevokeCredential = async (credential: TenantServiceAccountCredentialItem) => {
    if (!detail) return
    try {
      await revokeMachineUserCredential(detail.machineUserID, credential.credentialID)
      message.success('凭据已撤销，不能再用于换取新 token')
      await loadCredentials(detail.machineUserID)
    } catch {
      /* 拦截器已提示 */
    }
  }

  // ==================== 凭据创建 ====================
  const [createCredentialOpen, setCreateCredentialOpen] = useState(false)
  const [createdCredential, setCreatedCredential] = useState<TenantServiceAccountCredentialCreateResp | null>(null)

  const handleCredentialCreated = (result: TenantServiceAccountCredentialCreateResp) => {
    setCreateCredentialOpen(false)
    setCreatedCredential(result)
    if (detail) void loadCredentials(detail.machineUserID)
  }

  // ==================== 列表列定义 ====================
  const columns: ColumnsType<TenantMachineUserItem> = [
    nameColumn<TenantMachineUserItem>({
      title: '名称',
      dataIndex: 'name',
      onClick: (r) => void openDetail(r),
    }),
    textColumn<TenantMachineUserItem>({ title: '主部门', dataIndex: 'primaryDepartmentName', width: NAME_COL_WIDTH }),
    textColumn<TenantMachineUserItem>({ title: '描述', dataIndex: 'description', width: TEXT_COL_WIDTH }),
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: STATUS_COL_WIDTH,
      render: (v: UserStatus, r) => (
        <StatusSwitch
          checked={v === 'active'}
          checkedChildren="启用"
          unCheckedChildren="挂起"
          confirmTitle={v === 'active' ? '挂起该服务账号？' : '启用该服务账号？'}
          confirmContent={
            v === 'active'
              ? '挂起后，新令牌请求立即被拒绝；已签发令牌最长 15 分钟后失效。'
              : '启用后，该服务账号可以继续用有效凭据换取访问令牌。'
          }
          onConfirmChange={(next) => toggleSuspended(r, next ? 'active' : 'suspended')}
        />
      ),
    },
    timeColumn<TenantMachineUserItem>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<TenantMachineUserItem>({ title: '更新时间', dataIndex: 'updatedAt' }),
    actionColumn<TenantMachineUserItem>({
      max: 2,
      variant: 'icon',
      actions: (r) => [
        { key: 'edit', label: '编辑', icon: <EditOutlined />, onClick: () => void openEdit(r) },
        {
          key: 'delete',
          label: '删除',
          danger: true,
          icon: <DeleteOutlined />,
          confirm: '确认删除该服务账号？删除前须先撤销全部有效凭据。',
          onClick: () => void handleDelete(r),
        },
      ],
    }),
  ]

  return (
    <>
      <PageContainer
        title="服务账号"
        description="租户内的机器主体：不可登录，通过凭据换取访问令牌；按应用角色与 API scope 授权。"
        summary={
          <StatRow>
            <StatCard label="服务账号总数" value={total} hint="当前筛选下返回总数" />
            <StatCard label="启用" value={activeCount} hint="当前页 · 可换取访问令牌" accent={tokens.success} />
            <StatCard label="挂起" value={suspendedCount} hint="当前页 · 新令牌立即被拒" accent={tokens.warning} />
            <StatCard
              label="30 天内到期凭据"
              value={expiringCount}
              hint={expiringCount > 0 ? '建议提前轮换' : '暂无到期凭据'}
              accent={tokens.warning}
              danger={expiringCount > 0}
            />
          </StatRow>
        }
        toolbar={
          <Space wrap>
            <Input.Search
              allowClear
              placeholder="按名称搜索"
              prefix={<SearchOutlined />}
              style={{ width: 260 }}
              onSearch={(v) => {
                setKeyword(v)
                setPage(1)
              }}
            />
            <Select
              allowClear
              placeholder="状态"
              style={{ width: 110 }}
              value={status}
              onChange={(v: UserStatus | undefined) => {
                setStatus(v)
                setPage(1)
              }}
              options={[
                { label: '启用', value: 'active' },
                { label: '挂起', value: 'suspended' },
              ]}
            />
          </Space>
        }
        extra={
          <Space>
            <Button type="link" icon={<KeyOutlined />} onClick={() => navigate(SERVICE_ACCOUNT_CREDENTIALS_PATH)}>
              凭据总览
            </Button>
            <Button icon={<ReloadOutlined />} onClick={() => void fetchData()}>
              刷新
            </Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
              新建服务账号
            </Button>
          </Space>
        }
      >
        <Table<TenantMachineUserItem>
          rowKey="machineUserID"
          columns={columns}
          dataSource={data}
          loading={loading}
          tableLayout="fixed"
          scroll={tableScrollX(columns)}
          pagination={{
            current: page,
            pageSize,
            total,
            showSizeChanger: true,
            showTotal: (t) => `共 ${t} 条`,
            onChange: (p, ps) => {
              setPage(p)
              setPageSize(ps)
            },
          }}
        />
      </PageContainer>

      {/* 新建 / 编辑服务账号 */}
      <Modal
        title={editing ? '编辑服务账号' : '新建服务账号'}
        open={modalOpen}
        onOk={() => void submitMachine()}
        onCancel={() => setModalOpen(false)}
        confirmLoading={submitLoading}
        destroyOnClose
        width={560}
      >
        <Form form={form} layout="vertical">
          <Form.Item name="name" label="名称" rules={[{ required: true, message: '请输入名称' }]}>
            <Input placeholder="如：CI 构建服务" />
          </Form.Item>
          <Form.Item name="primaryDepartmentID" label="主部门" rules={[{ required: true, message: '请选择主部门' }]}>
            <TreeSelect
              treeData={toTreeSelect(deptTree)}
              treeDefaultExpandAll
              placeholder="选择主部门（行政归属，唯一；服务账号必须从属部门）"
            />
          </Form.Item>
          <Form.Item name="secondaryDepartmentIDs" label="参与部门">
            <TreeSelect treeData={toTreeSelect(deptTree)} treeDefaultExpandAll multiple allowClear placeholder="选择参与部门（可多个，可留空）" />
          </Form.Item>
          <Form.Item name="description" label="描述">
            <Input.TextArea rows={3} placeholder="选填" />
          </Form.Item>
          <div style={{ color: tokens.textPlaceholder, fontSize: 12 }}>
            服务账号不可登录；必须从属主部门（可多条参与部门）；仅可被授予普通角色。
          </div>
        </Form>
      </Modal>

      {/* 服务账号详情抽屉：五个 Tab（凭据 / API 权限 / 角色 / 部门 / 基础信息） */}
      <Drawer
        title="服务账号详情"
        width={980}
        open={detailOpen}
        onClose={closeDetail}
        destroyOnClose={false}
        styles={{ body: { paddingTop: 16 } }}
      >
        {detailLoading ? (
          <div style={{ padding: 60, textAlign: 'center', color: tokens.textPlaceholder }}>加载中...</div>
        ) : detail ? (
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            <div style={{ display: 'flex', gap: 12, alignItems: 'flex-start', width: '100%' }}>
              <Avatar size={48} style={{ background: tokens.primarySoft, color: tokens.primaryStrong, fontWeight: 600 }}>
                {detail.name?.charAt(0)?.toUpperCase() || 'S'}
              </Avatar>
              <div style={{ flex: 1, minWidth: 0 }}>
                <Space size={8} wrap style={{ marginBottom: 2 }}>
                  <span style={{ fontWeight: 600, fontSize: 16 }}>{detail.name}</span>
                  <Tag color={detail.status === 'active' ? 'success' : 'warning'}>
                    {detail.status === 'active' ? '启用' : '已挂起'}
                  </Tag>
                  <Tag>服务账号</Tag>
                </Space>
                <div style={{ color: tokens.textSecondary, fontSize: 12 }}>
                  {detail.description || '-'} · 主部门：{detail.primaryDepartmentName || '-'}
                </div>
                <div style={{ color: tokens.textTertiary, fontSize: 12, marginTop: 3 }}>
                  <code style={{ fontSize: 12 }}>{detail.clientID || `sa_${detail.machineUserID}`}</code>
                  <span style={{ marginLeft: 8 }}>ID：{detail.machineUserID}</span>
                </div>
              </div>
            </div>
            <Alert
              type="info"
              showIcon
              message="服务账号不可登录，也不能担任部门负责人。"
              description="它通过凭据换取短时访问令牌；停用服务账号后，新令牌请求立即失败，已签发令牌最长 15 分钟后失效。"
            />
            <Tabs
              activeKey={detailTab}
              onChange={(k) => setDetailTab(k as DetailTab)}
              items={[
                {
                  key: 'credentials',
                  label: '凭据',
                  children: (
                    <ServiceAccountCredentialsTab
                      credentials={credentials}
                      loading={credentialsLoading}
                      onCreate={() => setCreateCredentialOpen(true)}
                      onRevoke={(c) => void handleRevokeCredential(c)}
                    />
                  ),
                },
                {
                  key: 'scopes',
                  label: 'API 权限',
                  children: <ServiceAccountScopesTab machineUserID={detail.machineUserID} roles={detail.roles || []} />,
                },
                {
                  key: 'roles',
                  label: '角色',
                  children: (
                    <Space direction="vertical" size={12} style={{ width: '100%' }}>
                      <div style={{ color: tokens.textSecondary, fontSize: 12 }}>
                        角色决定签发到该应用令牌里的 <code>groups</code>；为 app-bound 资源授予角色时，会同时补应用准入。
                      </div>
                      <RoleAssignEditor
                        kind="machine"
                        subjectID={detail.machineUserID}
                        onSaved={() => void refreshDetail(detail.machineUserID)}
                      />
                      <div style={{ color: tokens.textSecondary, fontSize: 12 }}>
                        角色只能授予普通角色，服务账号永远不能获得管理员角色。角色变更后，已签发令牌中的 groups 最长在 15 分钟后生效。
                      </div>
                    </Space>
                  ),
                },
                {
                  key: 'departments',
                  label: '部门',
                  children: (
                    <DepartmentsTab
                      detail={detail}
                      onEdit={() => void openEdit(detail)}
                    />
                  ),
                },
                { key: 'info', label: '基础信息', children: <InfoTab detail={detail} /> },
              ]}
            />
          </Space>
        ) : null}
      </Drawer>

      <CreateCredentialModal
        open={createCredentialOpen}
        serviceAccountID={detail?.machineUserID}
        serviceAccountName={detail?.name}
        serviceAccountDeptName={detail?.primaryDepartmentName}
        onCancel={() => setCreateCredentialOpen(false)}
        onCreated={handleCredentialCreated}
      />
      <CreatedCredentialModal result={createdCredential} onClose={() => setCreatedCredential(null)} />
    </>
  )
}
