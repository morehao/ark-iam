import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react'
import {
  Avatar,
  Button,
  Drawer,
  Form,
  Input,
  Modal,
  Select,
  Space,
  Switch,
  Table,
  Tabs,
  Tag,
  TreeSelect,
  message,
} from 'antd'
import { AppstoreOutlined, EditOutlined, PlusOutlined, ReloadOutlined, RollbackOutlined, SafetyCertificateOutlined, SearchOutlined } from '@ant-design/icons'
import type { ColumnsType } from 'antd/es/table'
import { actionColumn, CODE_COL_WIDTH, COUNT_COL_WIDTH, fmtTime, InitialPasswordModal, NAME_COL_WIDTH, NameLink, PageContainer, StatCard, StatRow, STATUS_COL_WIDTH, StatusSwitch, SuspendedTag, tableScrollX, textColumn, TEXT_COL_WIDTH, timeColumn, tokens } from '@ark-iam/ui'
import type {
  DepartmentItem,
  TenantUserDetail,
  TenantUserItem,
  UserStatus,
} from '@ark-iam/types'
import {
  createTenantUser,
  getTenantUserDetail,
  getTenantUserPageList,
  resetTenantUserPassword,
  updateTenantUser,
} from '@ark-iam/api'
import { getDepartmentTree } from '@ark-iam/api'
import AppAccessEditor from '../../../components/AppAccessEditor'
import RoleAssignEditor from '../../../components/RoleAssignEditor'
import UserIdentityTab from '../../../components/UserIdentityTab'
import UserLoginLogTab from '../../../components/UserLoginLogTab'

// 部门关系类型 -> 展示标签
const RELATION_TAG: Record<string, { color: string; label: string }> = {
  primary: { color: 'gold', label: '主部门' },
  secondary: { color: 'blue', label: '参与部门' },
  leader: { color: 'green', label: '负责部门' },
}

/**
 * 用户状态已为字符串枚举 active/suspended（后端 model.UserStatus）：Switch 需要 boolean，
 * 回显用 getValueProps 把 'suspended' 显式转成 checked，提交用 getValueFromEvent 转回字符串枚举
 * （P3 前是 isSuspended 布尔，不得残留）。
 */
const SUSPENDED_FLAG_FORM_PROPS = {
  valuePropName: 'checked' as const,
  getValueProps: (value: unknown) => ({ checked: value === 'suspended' }),
  getValueFromEvent: (checked: boolean) => (checked ? 'suspended' : 'active'),
}

// ==================== Tab：用户（真实用户，保持原逻辑不变） ====================
// 数据与筛选状态集中在 Provider（见下方 ServiceAccountsProvider 同款思路），
// 让 summary（指标条）/ toolbar（搜索筛选）在 PageContainer 中读同一份列表数据，不改接口/筛选。
interface UsersState {
  data: TenantUserItem[]
  loading: boolean
  page: number
  setPage: (v: number) => void
  pageSize: number
  setPageSize: (v: number) => void
  total: number
  keyword: string
  setKeyword: (v: string) => void
  status: UserStatus | undefined
  setStatus: (v: UserStatus | undefined) => void
  departmentID: string | undefined
  setDepartmentID: (v: string | undefined) => void
  deptTree: DepartmentItem[]
  fetchData: () => Promise<void>
  /** 顶部「新建用户」按钮触发的自增信号 */
  createSignal: number
  /** 顶部「新建用户」按钮点击：递增信号唤起 pane 内创建弹窗 */
  triggerCreate: () => void
}

function UsersProvider({ children }: { children: ReactNode }) {
  const [data, setData] = useState<TenantUserItem[]>([])
  const [loading, setLoading] = useState(false)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(10)
  const [total, setTotal] = useState(0)
  const [keyword, setKeyword] = useState('')
  const [status, setStatus] = useState<UserStatus | undefined>()
  const [departmentID, setDepartmentID] = useState<string>()
  const [deptTree, setDeptTree] = useState<DepartmentItem[]>([])
  const [createSignal, setCreateSignal] = useState(0)

  const fetchData = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getTenantUserPageList({
        page,
        pageSize,
        keyword: keyword || undefined,
        status,
        departmentID: departmentID || undefined,
      })
      setData(resp?.list || [])
      setTotal(resp?.total || 0)
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }, [page, pageSize, keyword, status, departmentID])

  useEffect(() => {
    void fetchData()
  }, [fetchData])

  // 部门树（创建/编辑表单部门下拉）
  useEffect(() => {
    getDepartmentTree().then((resp) => setDeptTree(resp?.list || [])).catch(() => {})
  }, [])

  const state: UsersState = {
    data,
    loading,
    page,
    setPage,
    pageSize,
    setPageSize,
    total,
    keyword,
    setKeyword,
    status,
    setStatus,
    departmentID,
    setDepartmentID,
    deptTree,
    fetchData,
    createSignal,
    triggerCreate: () => setCreateSignal((n) => n + 1),
  }
  return <UsersStateContext.Provider value={state}>{children}</UsersStateContext.Provider>
}

const UsersStateContext = createContext<UsersState | null>(null)
function useUsersState(): UsersState {
  const ctx = useContext(UsersStateContext)
  if (!ctx) throw new Error('useUsersState must be used within UsersProvider')
  return ctx
}

function UsersPane() {
  const { data, loading, page, setPage, pageSize, setPageSize, total, deptTree, fetchData, createSignal } = useUsersState()

  // 创建 / 编辑
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<TenantUserItem | null>(null)
  const [form] = Form.useForm()
  const [submitLoading, setSubmitLoading] = useState(false)
  // 编辑前的部门关系快照：仅在部门关系变化时才随 PATCH 提交，避免无谓地重置 joined_at
  const [deptBefore, setDeptBefore] = useState<{ primaryDepartmentID?: string; secondaryDepartmentIDs: string[]; leaderDepartmentIDs: string[] }>({
    secondaryDepartmentIDs: [],
    leaderDepartmentIDs: [],
  })

  // 详情 Drawer
  const [detailOpen, setDetailOpen] = useState(false)
  const [detail, setDetail] = useState<TenantUserDetail | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)

  // 授权角色（列表行操作 Modal：按应用授权，逻辑收敛于共享组件 RoleAssignEditor）
  const [roleTarget, setRoleTarget] = useState<TenantUserItem | null>(null)

  // 应用准入（列表行操作 Modal：准入层「用户 × 应用」，撤销会级联撤销该应用角色）
  const [appAccessTarget, setAppAccessTarget] = useState<TenantUserItem | null>(null)

  // 一次性初始/临时密码（建成员或重置密码后展示，关闭即不可再查）
  const [initialPassword, setInitialPassword] = useState('')

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    setModalOpen(true)
  }

  // 顶部「新建用户」按钮（在 PageContainer extra）通过 createSignal 唤起本 pane 的创建弹窗
  useEffect(() => {
    if (createSignal > 0) openCreate()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [createSignal])

  // 编辑：先取详情回填（部门关系在编辑弹窗中一并维护：主/参与/负责部门）
  const openEdit = async (record: TenantUserItem) => {
    const detail = await getTenantUserDetail(record.userID).catch(() => null)
    if (!detail) return
    const nextPrimary = pickDepts(detail.departments, 'primary')[0]?.departmentID
    const nextSecondary = pickDepts(detail.departments, 'secondary').map((o) => o.departmentID)
    const nextLeader = pickDepts(detail.departments, 'leader').map((o) => o.departmentID)
    setDeptBefore({ primaryDepartmentID: nextPrimary, secondaryDepartmentIDs: nextSecondary, leaderDepartmentIDs: nextLeader })
    setEditing(record)
    form.setFieldsValue({
      name: detail.name,
      username: detail.username,
      primaryEmail: detail.primaryEmail,
      primaryPhone: detail.primaryPhone,
      avatar: detail.avatar,
      status: detail.status,
      primaryDepartmentID: nextPrimary,
      secondaryDepartmentIDs: nextSecondary,
      leaderDepartmentIDs: nextLeader,
    })
    setModalOpen(true)
  }

  const submitUser = async () => {
    try {
      const values = await form.validateFields()
      setSubmitLoading(true)
      if (editing) {
        const patch: {
          userID: string
          name: string
          username: string
          primaryEmail: string
          primaryPhone: string
          avatar: string
          status: UserStatus
          primaryDepartmentID?: string
          secondaryDepartmentIDs?: string[]
          leaderDepartmentIDs?: string[]
        } = {
          userID: editing.userID,
          name: values.name,
          username: values.username || '',
          primaryEmail: values.primaryEmail || '',
          primaryPhone: values.primaryPhone || '',
          avatar: values.avatar,
          status: values.status,
        }
        // 部门关系仅在变化时提交（PATCH 局部更新语义：不传=不变），避免无谓重写归属行
        const secondary = values.secondaryDepartmentIDs || []
        const leader = values.leaderDepartmentIDs || []
        if (values.primaryDepartmentID !== deptBefore.primaryDepartmentID) patch.primaryDepartmentID = values.primaryDepartmentID
        if (!sameSet(secondary, deptBefore.secondaryDepartmentIDs)) patch.secondaryDepartmentIDs = secondary
        if (!sameSet(leader, deptBefore.leaderDepartmentIDs)) patch.leaderDepartmentIDs = leader
        await updateTenantUser(patch)
        message.success('保存成功')
      } else {
        const created = await createTenantUser({
          name: values.name,
          username: values.username,
          primaryEmail: values.primaryEmail,
          primaryPhone: values.primaryPhone,
          status: values.status,
          primaryDepartmentID: values.primaryDepartmentID,
          secondaryDepartmentIDs: values.secondaryDepartmentIDs || [],
          leaderDepartmentIDs: values.leaderDepartmentIDs || [],
        })
        setModalOpen(false)
        void fetchData()
        if (created.delivered) {
          // 通道启用且投递成功：管理员不经手明文，仅提示已发送。
          message.success('创建成功')
          Modal.success({
            title: '成员已创建',
            content: '初始密码已通过邮件/短信发送至成员本人，首次登录必须修改密码。若对方未收到，可对该成员执行「重置密码」重发。',
          })
        } else if (created.initialPassword) {
          // 通道未启用或投递失败回退：初始临时密码仅在创建响应返回一次；该成员首次登录必须改密
          message.success('创建成功')
          setInitialPassword(created.initialPassword)
        } else {
          Modal.info({
            title: '成员已创建',
            content: '该邮箱/手机已存在统一身份账号，密码未被改动；如需登录凭据，可对该成员执行「重置密码」。',
          })
        }
        return
      }
      setModalOpen(false)
      void fetchData()
    } catch {
      /* 校验或请求失败 */
    } finally {
      setSubmitLoading(false)
    }
  }

  // 供 StatusSwitch 使用：await 接口成功后再刷新；失败向上抛（StatusSwitch 捕获后不翻转 checked）。
  // 成功提示由 StatusSwitch 统一给出，此处不再重复 message.success。
  const toggleSuspended = async (record: TenantUserItem, next: UserStatus) => {
    await updateTenantUser({ userID: record.userID, status: next })
    await fetchData()
  }

  const openDetail = async (record: TenantUserItem) => {
    setDetailOpen(true)
    setDetailLoading(true)
    setDetail(null)
    try {
      const d = await getTenantUserDetail(record.userID)
      setDetail(d)
    } catch {
      /* 拦截器已提示 */
    } finally {
      setDetailLoading(false)
    }
  }

  /** 重置成员密码：二次确认由 RowActions 的行内确认承担；成功后一次性展示新临时密码 */
  const resetPassword = async (record: TenantUserItem) => {
    try {
      const resp = await resetTenantUserPassword(record.userID)
      if (resp.delivered) {
        Modal.success({
          title: '重置成功',
          content: '新密码已通过邮件/短信发送至成员本人，下次登录必须修改密码。',
        })
      } else {
        // 通道未启用或投递失败回退：明文仅此一次展示
        setInitialPassword(resp.initialPassword)
      }
    } catch {
      /* 拦截器已提示 */
    }
  }

  const columns: ColumnsType<TenantUserItem> = [
    {
      title: '用户',
      key: 'user',
      // 复合单元格（头像 + 名称 + @用户名 双行），比普通名称列更宽
      width: 200,
      render: (_, r) => (
        <Space>
          <Avatar size={30}>{r.name?.charAt(0)?.toUpperCase() || 'U'}</Avatar>
          <Space direction="vertical" size={0}>
            <NameLink value={r.name || '-'} onClick={() => void openDetail(r)} />
            <span style={{ fontSize: 12, color: tokens.textPlaceholder }}>@{r.username || '-'}</span>
          </Space>
        </Space>
      ),
    },
    textColumn<TenantUserItem>({ title: '邮箱', dataIndex: 'primaryEmail', width: TEXT_COL_WIDTH }),
    textColumn<TenantUserItem>({ title: '手机号', dataIndex: 'primaryPhone', width: CODE_COL_WIDTH, monospace: true }),
    textColumn<TenantUserItem>({ title: '主部门', dataIndex: 'primaryDepartmentName', width: NAME_COL_WIDTH }),
    { title: '角色数', dataIndex: 'roleCount', key: 'roleCount', width: COUNT_COL_WIDTH, render: (v: number) => v || 0 },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: STATUS_COL_WIDTH,
      render: (v: UserStatus, r) => (
        <StatusSwitch
          checked={v === 'active'}
          checkedChildren="正常"
          unCheckedChildren="挂起"
          confirmTitle={v === 'active' ? '挂起该用户？' : '恢复该用户？'}
          confirmContent={
            v === 'active'
              ? '挂起后该用户无法登录，已签发的会话会立即失效。'
              : '恢复后该用户可重新登录。'
          }
          onConfirmChange={(next) => toggleSuspended(r, next ? 'active' : 'suspended')}
        />
      ),
    },
    timeColumn<TenantUserItem>({ title: '创建时间', dataIndex: 'createdAt' }),
    timeColumn<TenantUserItem>({ title: '更新时间', dataIndex: 'updatedAt' }),
    actionColumn<TenantUserItem>({
      max: 3,
      variant: 'icon',
      actions: (r) => [
        { key: 'edit', label: '编辑', icon: <EditOutlined />, onClick: () => void openEdit(r) },
        { key: 'roles', label: '授权角色', icon: <SafetyCertificateOutlined />, onClick: () => setRoleTarget(r) },
        { key: 'apps', label: '应用准入', icon: <AppstoreOutlined />, onClick: () => setAppAccessTarget(r) },
        { key: 'resetPwd', label: '重置密码', icon: <RollbackOutlined />, confirm: '重置后系统生成新的临时密码并仅展示一次，该成员既有会话将失效。确认重置？', onClick: () => void resetPassword(r) },
      ],
    }),
  ]

  return (
    <>
      <Table<TenantUserItem>
        rowKey="userID"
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

      {/* 新建 / 编辑用户：基础信息 + 部门关系（主/参与/负责部门） + 账号状态 */}
      <Modal
        title={editing ? '编辑用户' : '新建用户'}
        open={modalOpen}
        onOk={() => void submitUser()}
        onCancel={() => setModalOpen(false)}
        confirmLoading={submitLoading}
        destroyOnClose
        width={620}
      >
        <Form form={form} layout="vertical">
          <Form.Item name="name" label="姓名" rules={[{ required: true, message: '请输入姓名' }]}>
            <Input placeholder="如：张三（无匹配自然人时按此姓名创建）" />
          </Form.Item>
          <Form.Item name="primaryDepartmentID" label="主部门" rules={[{ required: true, message: '请选择主部门' }]}>
            <TreeSelect
              treeData={toTreeSelect(deptTree)}
              treeDefaultExpandAll
              placeholder="选择主部门（行政归属，唯一；同时建立部门归属）"
            />
          </Form.Item>
          <Form.Item name="secondaryDepartmentIDs" label="参与部门">
            <TreeSelect
              treeData={toTreeSelect(deptTree)}
              treeDefaultExpandAll
              multiple
              allowClear
              placeholder="选择参与部门（可多个，跨部门协作）"
            />
          </Form.Item>
          <Form.Item name="leaderDepartmentIDs" label="负责部门">
            <TreeSelect
              treeData={toTreeSelect(deptTree)}
              treeDefaultExpandAll
              multiple
              allowClear
              placeholder="选择负责部门（可多个，但每部门至多一位负责人）"
            />
          </Form.Item>
          <Form.Item
            name="primaryEmail"
            label="邮箱"
            dependencies={['primaryPhone']}
            rules={[
              {
                validator: (_, v) => {
                  const phone = form.getFieldValue('primaryPhone')
                  if ((!v || v === '') && (!phone || phone === '')) {
                    return Promise.reject(new Error('邮箱和手机号至少填写一个'))
                  }
                  return Promise.resolve()
                },
              },
            ]}
          >
            <Input placeholder="邮箱" />
          </Form.Item>
          <Form.Item name="primaryPhone" label="手机号" dependencies={['primaryEmail']}>
            <Input placeholder="手机号" />
          </Form.Item>
          <Form.Item name="username" label="用户名">
            <Input placeholder="可空，全局用户名" />
          </Form.Item>
          {!editing && (
            <Form.Item label="初始密码" extra="由系统生成临时密码，创建后仅在弹窗中展示一次；该成员首次登录必须修改密码">
              <Input value="创建后自动生成" disabled />
            </Form.Item>
          )}
          {editing && (
            <Form.Item name="avatar" label="头像URL">
              <Input placeholder="可空" />
            </Form.Item>
          )}
          <Form.Item name="status" label="状态" {...SUSPENDED_FLAG_FORM_PROPS} initialValue="active">
            <Switch checkedChildren="挂起" unCheckedChildren="正常" />
          </Form.Item>
        </Form>
      </Modal>

      {/* 详情 Drawer：基础信息 / 部门关系 / 角色 */}
      <Drawer title="用户详情" width={560} open={detailOpen} onClose={() => setDetailOpen(false)} destroyOnClose={false}>
        {detailLoading ? (
          <div style={{ padding: 60, textAlign: 'center', color: tokens.textPlaceholder }}>加载中...</div>
        ) : detail ? (
          <Tabs
            items={[
              {
                key: 'info',
                label: '基础信息',
                children: (
                  <Space direction="vertical" size={12} style={{ width: '100%' }}>
                    <Space>
                      <Avatar size={48}>{detail.name?.charAt(0)?.toUpperCase() || 'U'}</Avatar>
                      <Space direction="vertical" size={0}>
                        <span style={{ fontWeight: 600, fontSize: 16 }}>{detail.name || '-'}</span>
                        <span style={{ color: tokens.textPlaceholder }}>@{detail.username || '-'}</span>
                      </Space>
                    </Space>
                    <div>
                      <SuspendedTag value={detail.status} />
                      <span style={{ marginLeft: 8 }}>用户ID：{detail.userID}</span>
                    </div>
                    <div>邮箱：{detail.primaryEmail || '-'}</div>
                    <div>手机号：{detail.primaryPhone || '-'}</div>
                    <div>创建时间：{fmtTime(detail.createdAt)}</div>
                  </Space>
                ),
              },
              {
                key: 'dept',
                label: '部门关系',
                children: (
                  <Space direction="vertical" size={12} style={{ width: '100%' }}>
                    <DeptRow label="主部门" relation="primary" depts={pickDepts(detail.departments, 'primary')} />
                    <DeptRow label="参与部门" relation="secondary" depts={pickDepts(detail.departments, 'secondary')} />
                    <DeptRow label="负责部门" relation="leader" depts={pickDepts(detail.departments, 'leader')} />
                    <div style={{ color: tokens.textPlaceholder, fontSize: 12 }}>
                      部门关系的调整请使用「编辑」：主/参与/负责部门在编辑弹窗中全量维护
                    </div>
                  </Space>
                ),
              },
              {
                key: 'role',
                label: '角色',
                children: <RoleAssignEditor kind="user" subjectID={detail.userID} onSaved={() => void fetchData()} />,
              },
              {
                key: 'identity',
                label: '第三方身份',
                children: <UserIdentityTab userID={detail.userID} />,
              },
              {
                key: 'loginLog',
                label: '登录日志',
                children: <UserLoginLogTab userID={detail.userID} />,
              },
            ]}
          />
        ) : null}
      </Drawer>

      {/* 一次性初始/临时密码（建成员、重置密码共用同一交互） */}
      <InitialPasswordModal
        password={initialPassword}
        description="该成员首次登录必须修改密码；其既有会话已失效。"
        onClose={() => setInitialPassword('')}
      />



      {/* 应用准入（列表行操作）：准入层「用户 × 应用」的唯一写入口 */}
      <Modal
        title={`应用准入 - ${appAccessTarget?.name || ''}`}
        open={!!appAccessTarget}
        onCancel={() => setAppAccessTarget(null)}
        footer={null}
        destroyOnClose
        width={560}
      >
        {appAccessTarget && (
          <AppAccessEditor
            userID={appAccessTarget.userID}
            userName={appAccessTarget.name}
            onSaved={() => {
              void fetchData()
            }}
          />
        )}
      </Modal>

      {/* 授权角色（列表行操作）：按应用授权，内容收敛于共享组件 */}
      <Modal
        title={`授权角色 - ${roleTarget?.name || ''}`}
        open={!!roleTarget}
        onCancel={() => setRoleTarget(null)}
        footer={null}
        destroyOnClose
        width={560}
      >
        {roleTarget && (
          <RoleAssignEditor
            kind="user"
            subjectID={roleTarget.userID}
            onSaved={() => {
              setRoleTarget(null)
              void fetchData()
            }}
          />
        )}
      </Modal>
    </>
  )
}

function UsersToolbar() {
  const { departmentID, setDepartmentID, status, setStatus, setKeyword, setPage, deptTree } = useUsersState()
  return (
    <Space wrap>
      <TreeSelect
        allowClear
        treeData={toTreeSelect(deptTree)}
        treeDefaultExpandAll
        placeholder="按部门筛选（恰在该部门）"
        style={{ width: 220 }}
        value={departmentID}
        onChange={(v) => {
          setDepartmentID(v)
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
          { label: '正常', value: 'active' },
          { label: '挂起', value: 'suspended' },
        ]}
      />
      <Input.Search
        allowClear
        placeholder="姓名/用户名/邮箱/手机"
        prefix={<SearchOutlined />}
        style={{ width: 260 }}
        onSearch={(v) => {
          setKeyword(v)
          setPage(1)
        }}
      />
    </Space>
  )
}

function UsersSummary() {
  const { total, data, page, pageSize, status, departmentID, keyword } = useUsersState()
  const filters = [departmentID ? '指定部门' : '', status ? (status === 'active' ? '正常' : '挂起') : '', keyword ? `关键词：${keyword}` : ''].filter(Boolean)
  return (
    <StatRow>
      <StatCard label="用户总数" value={total} hint="当前筛选下返回总数" />
      <StatCard label="本页数量" value={data.length} hint={`第 ${page} 页 · 每页 ${pageSize} 条`} />
      <StatCard label="当前筛选" value={filters.length ? '已设置筛选' : '全部'} hint={filters.join(' · ') || '未设置筛选条件'} />
    </StatRow>
  )
}

function UsersExtra() {
  const { triggerCreate, fetchData } = useUsersState()
  return (
    <Space>
      <Button icon={<ReloadOutlined />} onClick={() => void fetchData()}>
        刷新
      </Button>
      <Button type="primary" icon={<PlusOutlined />} onClick={triggerCreate}>
        新建用户
      </Button>
    </Space>
  )
}

function UsersPaneContainer() {
  return <UsersPane />
}

// ==================== 页面容器：用户管理（仅真实用户） ====================
// 原「服务账号」Tab 已整体迁出为一级菜单「服务账号」（/service-account），用户管理只保留真实用户。
export default function TenantUserPage() {
  return (
    <UsersProvider>
      <PageContainer
        title="用户管理"
        description="租户内的真实用户：部门归属、角色分配与账号状态"
        summary={<UsersSummary />}
        extra={<UsersExtra />}
      >
        <UsersToolbar />
        <UsersPaneContainer />
      </PageContainer>
    </UsersProvider>
  )
}

// pickDepts 按关系类型筛出部门列表。
function pickDepts<T extends { relationType: string }>(depts: T[], type: string): T[] {
  return (depts || []).filter((o) => o.relationType === type)
}

// DeptRow 详情中的部门关系行（主/参与/负责）。
function DeptRow({ label, relation, depts }: { label: string; relation: string; depts: { departmentID: string; departmentName?: string }[] }) {
  const tag = RELATION_TAG[relation]
  return (
    <div>
      <div style={{ color: tokens.textPlaceholder, fontSize: 12, marginBottom: 4 }}>{label}</div>
      {depts.length ? (
        <Space size={4} wrap>
          {depts.map((o) => (
            <Tag key={o.departmentID} color={tag?.color}>
              {o.departmentName || '-'}
            </Tag>
          ))}
        </Space>
      ) : (
        <span style={{ color: tokens.textPlaceholder }}>-</span>
      )}
    </div>
  )
}

// toTreeSelect 部门树 -> TreeSelect 数据
function toTreeSelect(list: DepartmentItem[]): any[] {
  return list.map((n) => ({
    title: n.name,
    value: n.departmentID,
    children: n.children?.length ? toTreeSelect(n.children) : undefined,
  }))
}

// sameSet 两个数组按集合语义比较（忽略顺序与重复）。
function sameSet(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false
  const set = new Set(b)
  return a.every((v) => set.has(v))
}
