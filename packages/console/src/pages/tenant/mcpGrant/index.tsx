import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Input, Modal, Select, Space, Table, message } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { RollbackOutlined, SearchOutlined } from '@ant-design/icons'
import type { OAuthGrantItem, OAuthGrantStatus } from '@ark-iam/types'
import {
  getTenantOAuthGrants,
  revokeTenantOAuthGrant,
  revokeTenantOAuthGrantsByResource,
} from '@ark-iam/api'
import {
  actionColumn,
  PageContainer,
  StatCard,
  StatRow,
  tableScrollX,
  TAG_COL_WIDTH,
  textColumn,
  timeColumn,
  tokens,
} from '@ark-iam/ui'
import { GRANT_STATUS_FILTER_OPTIONS } from '../../../mcp/constants'
import { grantClientColumn, grantResourceColumn, grantScopesColumn, grantStatusColumn } from '../../../mcp/columns'

type StatusFilter = 'all' | OAuthGrantStatus

/**
 * 租户台 → 授权管理 → 授权记录（/mcp/grants）。
 *
 * 本租户内 MCP 用户委托授权的记录：谁（person）、哪个客户端、哪个资源、同意了哪些权限。
 * 支持按条撤销，以及按资源整体撤销本租户的授权（停用资源、成员离职、取消订阅会触发同类清理）。
 *
 * 边界：本页只显示用户委托（OAuth 授权码 / iam_oauth_grant）；服务账号授权（iam_service_account_scope）
 * 不走用户同意，在「服务账号 → 资源权限」。
 */
export default function TenantMcpGrantsPage() {
  const [data, setData] = useState<OAuthGrantItem[]>([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [resourceFilter, setResourceFilter] = useState<string>('all')
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all')

  const [revokeByResourceOpen, setRevokeByResourceOpen] = useState(false)
  const [revokeResourceID, setRevokeResourceID] = useState<string>('')
  const [revoking, setRevoking] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getTenantOAuthGrants()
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

  const resourceOptions = useMemo(() => {
    const seen = new Map<string, string>()
    data.forEach((g) => seen.set(g.resourceID, g.resourceName))
    return Array.from(seen, ([value, label]) => ({ value, label }))
  }, [data])

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    return data.filter((g) => {
      if (resourceFilter !== 'all' && g.resourceID !== resourceFilter) return false
      if (statusFilter !== 'all' && g.status !== statusFilter) return false
      if (!kw) return true
      const haystack = `${g.personName} ${g.clientName} ${g.clientID} ${g.resourceName} ${g.resourceURI}`.toLowerCase()
      return haystack.includes(kw)
    })
  }, [data, keyword, resourceFilter, statusFilter])

  const activeCount = data.filter((g) => g.status === 'active').length
  const revokedCount = data.filter((g) => g.status === 'revoked').length

  const handleRevoke = async (record: OAuthGrantItem) => {
    try {
      await revokeTenantOAuthGrant(record.grantID)
      message.success('已撤销该授权：刷新令牌立即失效，访问令牌最迟在有效期到期时失效')
      await load()
    } catch {
      /* 拦截器已提示 */
    }
  }

  const handleRevokeByResource = async () => {
    if (!revokeResourceID) {
      message.warning('请选择要按资源撤销的资源')
      return
    }
    setRevoking(true)
    try {
      const resp = await revokeTenantOAuthGrantsByResource(revokeResourceID)
      message.success(
        `已按资源撤销：${resp?.revokedGrants ?? 0} 条授权、${resp?.revokedRefreshTokens ?? 0} 个刷新令牌失效`,
      )
      setRevokeByResourceOpen(false)
      setRevokeResourceID('')
      await load()
    } catch {
      /* 拦截器已提示 */
    } finally {
      setRevoking(false)
    }
  }

  const columns: ColumnsType<OAuthGrantItem> = [
    textColumn<OAuthGrantItem>({ title: '用户', dataIndex: 'personName', width: TAG_COL_WIDTH }),
    grantClientColumn<OAuthGrantItem>(),
    grantResourceColumn<OAuthGrantItem>(),
    grantScopesColumn<OAuthGrantItem>(),
    grantStatusColumn<OAuthGrantItem>(),
    timeColumn<OAuthGrantItem>({ title: '授权时间', dataIndex: 'lastGrantedAt' }),
    timeColumn<OAuthGrantItem>({ title: '最近使用', dataIndex: 'lastUsedAt', relative: true, placeholder: '未使用' }),
    actionColumn<OAuthGrantItem>({
      max: 1,
      variant: 'icon',
      actions: (g) => [
        {
          key: 'revoke',
          label: '撤销授权',
          icon: <RollbackOutlined />,
          danger: true,
          hidden: g.status !== 'active',
          confirm:
            '撤销该授权后：关联的刷新族立即失效，已签发的访问令牌最迟在有效期到期时失效；用户需重新发起授权并重新同意。确认撤销？',
          onClick: () => void handleRevoke(g),
        },
      ],
    }),
  ]

  const activeResourceOptions = useMemo(() => {
    const seen = new Map<string, string>()
    data.forEach((g) => {
      if (g.status === 'active') seen.set(g.resourceID, g.resourceName)
    })
    return Array.from(seen, ([value, label]) => ({ value, label }))
  }, [data])

  return (
    <>
      <PageContainer
        title="授权记录"
        description="本租户内 MCP 用户委托授权的记录：谁（person）、哪个客户端、哪个资源、同意了哪些权限。可在此按条撤销。本页仅显示用户委托（OAuth 授权码）；服务账号授权在 服务账号 → 资源权限。"
        extra={
          <Space>
            <Button
              danger
              icon={<RollbackOutlined />}
              disabled={activeResourceOptions.length === 0}
              onClick={() => setRevokeByResourceOpen(true)}
            >
              按资源撤销
            </Button>
          </Space>
        }
        summary={
          <StatRow>
            <StatCard label="授权总数" value={data.length} hint="含已撤销" />
            <StatCard label="生效中" value={activeCount} hint="当前有效的同意记录" accent={tokens.success} />
            <StatCard label="已撤销" value={revokedCount} hint="用户 / 管理员 / 资源停用" accent={tokens.textTertiary} />
          </StatRow>
        }
        toolbar={
          <Space wrap>
            <Input
              allowClear
              prefix={<SearchOutlined />}
              placeholder="搜索用户 / 资源 / 客户端"
              style={{ width: 240 }}
              value={keyword}
              onChange={(e) => setKeyword(e.target.value)}
            />
            <Select
              style={{ width: 180 }}
              value={resourceFilter}
              onChange={setResourceFilter}
              options={[{ value: 'all', label: '全部资源' }, ...resourceOptions]}
              aria-label="按资源筛选"
            />
            <Select
              style={{ width: 120 }}
              value={statusFilter}
              onChange={setStatusFilter}
              options={[{ value: 'all', label: '全部状态' }, ...GRANT_STATUS_FILTER_OPTIONS]}
              aria-label="按状态筛选"
            />
            <span style={{ fontSize: 12, color: tokens.textSecondary }}>共 {filtered.length} 条记录</span>
          </Space>
        }
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message="可由租户管理员按资源整体撤销本租户的授权"
          description="停用资源、成员离职、取消订阅都会触发同类清理。按资源撤销会一次性撤销该资源的全部生效中授权及其刷新族；已签发的访问令牌最迟在有效期到期时失效。"
        />
        <Table<OAuthGrantItem>
          rowKey="grantID"
          size="middle"
          columns={columns}
          dataSource={filtered}
          loading={loading}
          pagination={false}
          tableLayout="fixed"
          scroll={tableScrollX(columns)}
          locale={{ emptyText: '没有符合条件的授权记录' }}
        />
      </PageContainer>

      <Modal
        open={revokeByResourceOpen}
        title="按资源撤销本租户授权"
        onCancel={() => {
          setRevokeByResourceOpen(false)
          setRevokeResourceID('')
        }}
        onOk={() => void handleRevokeByResource()}
        confirmLoading={revoking}
        okText="确认撤销"
        okButtonProps={{ danger: true, disabled: !revokeResourceID }}
        cancelText="取消"
        width={520}
        destroyOnClose
      >
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="高风险操作：该资源在本租户下的全部生效中授权将被撤销"
          description="刷新令牌立即失效；已签发的访问令牌最迟在有效期（≤15 分钟）到期失效。用户需重新发起授权并重新同意。"
        />
        <Select
          style={{ width: '100%' }}
          placeholder="选择要撤销的资源"
          value={revokeResourceID || undefined}
          onChange={setRevokeResourceID}
          options={activeResourceOptions}
          aria-label="按资源撤销选择资源"
        />
      </Modal>
    </>
  )
}
