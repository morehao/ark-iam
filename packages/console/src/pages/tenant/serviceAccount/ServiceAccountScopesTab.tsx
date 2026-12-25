import { useCallback, useEffect, useMemo, useState } from 'react'
import { Button, Checkbox, Empty, Input, Space, Tag, Tooltip, message } from 'antd'
import { CodeOutlined, WarningOutlined } from '@ant-design/icons'
import { tokens } from '@ark-iam/ui'
import type { TenantServiceAccountScopeCatalogItem, TenantServiceAccountScopeItem, TenantUserRoleItem } from '@ark-iam/types'
import { getMachineUserScopes, updateMachineUserScopes } from '@ark-iam/api'
import AccessGuideDrawer from './AccessGuideDrawer'

/**
 * 内置 app-less 资源的已知 scope 建议（仅 API 资源沿用：后端不改 API 资源的 scope 目录口径，
 * 这里只为 rpapi / iam_exchange 两个内置资源给出设计文档中约定的常用 scope，其余可手输）。
 * MCP 资源不走这里——只能从该资源的启用 scope 目录（scopeCatalog）勾选。
 */
const BUILTIN_SCOPE_SUGGESTIONS: Record<string, string[]> = {
  rpapi: ['directory.read'],
  iam_exchange: ['external:exchange'],
}

type ScopeDraft = Record<string, string[]>
type KindFilter = 'all' | 'mcp' | 'api'

const KIND_FILTERS: { key: KindFilter; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'mcp', label: 'MCP 资源' },
  { key: 'api', label: 'API 资源' },
]

function toDraft(items: TenantServiceAccountScopeItem[]): ScopeDraft {
  return Object.fromEntries(items.map((r) => [r.resourceID, [...(r.scopes || [])]]))
}

/** 顺序无关的规范串：用于 dirty 比较。 */
function canonical(map: ScopeDraft): string {
  return JSON.stringify(
    Object.keys(map)
      .sort()
      .map((k) => [k, [...new Set(map[k] || [])].sort()]),
  )
}

function isMcpResource(resource: TenantServiceAccountScopeItem): boolean {
  return resource.resourceKind === 'mcp'
}

/** MCP 资源：只有 verificationStatus=verified 才可选择 scope（待验证 / 验证失败整卡禁用）。 */
function isMcpPending(resource: TenantServiceAccountScopeItem): boolean {
  return isMcpResource(resource) && resource.verificationStatus !== 'verified'
}

/** 该资源的 scope 目录中 status=enable 的项（MCP 资源的可选集合）。 */
function enabledCatalog(resource: TenantServiceAccountScopeItem): TenantServiceAccountScopeCatalogItem[] {
  return (resource.scopeCatalog || []).filter((s) => s.status === 'enable')
}

/**
 * API 资源的可选 scope：内置建议 + 已选（含手输）；MCP 资源只看 scopeCatalog（含停用项，供灰出展示）
 * 与已选（已授但可能已不在目录里的历史值也要能取消）。MCP 资源没有手输未知 scope 的入口。
 */
function scopeCandidates(resource: TenantServiceAccountScopeItem, draft: string[]): string[] {
  if (isMcpResource(resource)) {
    const out = new Set<string>()
    for (const s of resource.scopeCatalog || []) out.add(s.code)
    for (const s of draft) out.add(s)
    return Array.from(out)
  }
  const out = new Set<string>()
  for (const s of BUILTIN_SCOPE_SUGGESTIONS[resource.audience] || []) out.add(s)
  for (const s of draft) out.add(s)
  return Array.from(out)
}

function catalogItemOf(resource: TenantServiceAccountScopeItem, code: string): TenantServiceAccountScopeCatalogItem | undefined {
  return (resource.scopeCatalog || []).find((s) => s.code === code)
}

function KindTag({ kind }: { kind: TenantServiceAccountScopeItem['resourceKind'] }) {
  if (kind === 'mcp') {
    return (
      <Tag color="purple" style={{ marginInlineEnd: 0 }}>
        MCP 资源
      </Tag>
    )
  }
  return <Tag style={{ marginInlineEnd: 0 }}>API 资源</Tag>
}

function VerificationTag({ status }: { status: TenantServiceAccountScopeItem['verificationStatus'] }) {
  if (status === 'verified') return <Tag color="success">已验证</Tag>
  if (status === 'pending') return <Tag color="warning">待验证</Tag>
  if (status === 'failed') return <Tag color="error">验证失败</Tag>
  return null
}

/**
 * 服务账号详情「资源权限」Tab：按资源卡片勾选 scope，保存 = PUT 全量替换该服务账号的 scope 授权。
 *
 * 同一个 iam_api_resource 目录同时装 api / mcp：
 * - MCP 资源：从该资源的启用 scope 目录（scopeCatalog）勾选，无手输；未验证（pending/failed）整卡禁用；
 * - API 资源：保持原样（手输 + 内置建议）。
 *
 * 后端 GET /v1/tenant/machine-users/{machineUserID}/scopes 直接返回数组
 * （每个可授权资源一条，含已授 scopes，未授权=[]），故这里不再单独拉资源目录。
 * 前端只做展示与勾选；真正的准入校验在服务端（同一 ResourceAdmission）。
 */
export default function ServiceAccountScopesTab({
  machineUserID,
  roles,
}: {
  machineUserID: string
  roles: TenantUserRoleItem[]
}) {
  const [items, setItems] = useState<TenantServiceAccountScopeItem[] | null>(null)
  const [saved, setSaved] = useState<ScopeDraft>({})
  const [draft, setDraft] = useState<ScopeDraft>({})
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [newScope, setNewScope] = useState<Record<string, string>>({})
  const [kindFilter, setKindFilter] = useState<KindFilter>('all')
  const [guideOpen, setGuideOpen] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const resp = await getMachineUserScopes(machineUserID)
      const list = Array.isArray(resp) ? resp : []
      setItems(list)
      const d = toDraft(list)
      setSaved(d)
      setDraft(d)
    } catch {
      /* 拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }, [machineUserID])

  useEffect(() => {
    void load()
  }, [load])

  const dirty = useMemo(() => canonical(draft) !== canonical(saved), [draft, saved])
  const totalSelected = useMemo(() => Object.values(draft).reduce((n, list) => n + list.length, 0), [draft])
  const grantedCount = useMemo(() => Object.values(draft).filter((list) => list.length > 0).length, [draft])
  const visibleItems = useMemo(
    () => (items || []).filter((r) => kindFilter === 'all' || r.resourceKind === kindFilter),
    [items, kindFilter],
  )

  const toggle = (resourceID: string, scope: string, checked: boolean) => {
    setDraft((prev) => {
      const current = prev[resourceID] ?? []
      return {
        ...prev,
        [resourceID]: checked ? Array.from(new Set([...current, scope])) : current.filter((s) => s !== scope),
      }
    })
  }

  const addScope = (resourceID: string) => {
    const value = (newScope[resourceID] || '').trim()
    if (!value) return
    if (/\s/.test(value) || value.length > 128) {
      message.warning('scope 不能包含空白，且不超过 128 个字符')
      return
    }
    setDraft((prev) => ({ ...prev, [resourceID]: Array.from(new Set([...(prev[resourceID] ?? []), value])) }))
    setNewScope((prev) => ({ ...prev, [resourceID]: '' }))
  }

  const save = async () => {
    if (!items) return
    setSaving(true)
    try {
      await updateMachineUserScopes(machineUserID, {
        grants: items.map((r) => ({ resourceID: r.resourceID, scopes: draft[r.resourceID] ?? [] })),
      })
      message.success(`已保存 ${totalSelected} 个 scope 授权`)
      await load()
    } catch {
      /* 拦截器已提示 */
    } finally {
      setSaving(false)
    }
  }

  if (loading && items === null) {
    return <div style={{ color: tokens.textPlaceholder, padding: 24, textAlign: 'center' }}>加载中...</div>
  }

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: 16 }}>
        <div>
          <div style={{ fontWeight: 600, fontSize: 14 }}>资源权限（scope）</div>
          <div style={{ color: tokens.textSecondary, fontSize: 12, marginTop: 3, lineHeight: 1.6 }}>
            授予后，服务账号可用 <code>grant_type=client_credentials</code> + <code>resource</code> +{' '}
            <code>scope</code> 换取资源访问令牌（<code>token_profile=resource_client_credentials</code>，aud 唯一等于资源
            URI，≤900 秒，无 refresh）。绑定应用的资源还需该服务账号在应用内有角色（groups）。
          </div>
        </div>
        <Space size={4} style={{ flexShrink: 0 }}>
          <Button type="link" size="small" icon={<CodeOutlined />} onClick={() => setGuideOpen(true)}>
            接入方式
          </Button>
          <Button type="primary" disabled={!dirty} loading={saving} onClick={() => void save()}>
            保存 scope 授权
          </Button>
        </Space>
      </div>

      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
        <div style={{ color: tokens.textSecondary, fontSize: 12 }}>
          当前已选 <b style={{ color: tokens.text }}>{totalSelected}</b> 个 scope · 已授权{' '}
          <b style={{ color: tokens.text }}>{grantedCount}</b> 个资源 / 共 {items?.length ?? 0} 个可授权资源
        </div>
        <Space size={2}>
          {KIND_FILTERS.map((f) => (
            <Button
              key={f.key}
              size="small"
              type={kindFilter === f.key ? 'primary' : 'text'}
              onClick={() => setKindFilter(f.key)}
            >
              {f.label}
            </Button>
          ))}
        </Space>
      </div>

      {items && items.length === 0 ? (
        <Empty description="暂无可授权的资源" />
      ) : visibleItems.length === 0 ? (
        <Empty description="没有匹配的可授权资源" />
      ) : (
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          {visibleItems.map((resource) => {
            const selected = draft[resource.resourceID] ?? []
            const mcp = isMcpResource(resource)
            const pending = isMcpPending(resource)
            const candidates = scopeCandidates(resource, selected)
            const enabledCount = enabledCatalog(resource).length
            const needsRole =
              !!resource.appID &&
              selected.length > 0 &&
              !roles.some((role) => role.appID === resource.appID)
            return (
              <div
                key={resource.resourceID}
                style={{
                  border: `1px solid ${pending || needsRole ? tokens.warningBorder : tokens.border}`,
                  borderRadius: tokens.radiusLg,
                  padding: 16,
                  background: pending ? tokens.warningBg : tokens.cardBg,
                }}
              >
                <div style={{ display: 'flex', justifyContent: 'space-between', gap: 12, alignItems: 'flex-start' }}>
                  <div>
                    <Space size={8} wrap>
                      <span style={{ fontWeight: 600 }}>{resource.name}</span>
                      <KindTag kind={resource.resourceKind} />
                      {mcp ? <VerificationTag status={resource.verificationStatus} /> : null}
                      {resource.appName ? (
                        <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                          {resource.appName}
                        </Tag>
                      ) : (
                        <Tag style={{ marginInlineEnd: 0 }}>租户域 · 不绑定应用</Tag>
                      )}
                      {!resource.appID ? <Tag style={{ marginInlineEnd: 0 }}>内置</Tag> : null}
                    </Space>
                    <div style={{ color: tokens.textSecondary, fontSize: 12, marginTop: 5 }}>
                      audience <code style={{ fontSize: 12 }}>{resource.audience}</code>
                      {mcp ? <span style={{ marginLeft: 8 }}>· scope 目录 {enabledCount} 个启用</span> : null}
                    </div>
                  </div>
                  <div style={{ color: tokens.textSecondary, fontSize: 12, whiteSpace: 'nowrap' }}>
                    已选 {selected.length}
                  </div>
                </div>

                {pending ? (
                  <div
                    style={{
                      marginTop: 12,
                      color: tokens.warning,
                      fontSize: 12,
                      display: 'flex',
                      gap: 6,
                      alignItems: 'flex-start',
                    }}
                  >
                    <WarningOutlined style={{ marginTop: 3 }} />
                    <span>
                      域名控制权尚未通过验证（{resource.verificationStatus === 'pending' ? '待验证' : '验证失败'}
                      ），暂不能授权。验证通过后才可选择 scope。
                    </span>
                  </div>
                ) : (
                  <>
                    <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, marginTop: 12 }}>
                      {candidates.map((scope) => {
                        const checked = selected.includes(scope)
                        const def = mcp ? catalogItemOf(resource, scope) : undefined
                        const disabledScope = mcp && def?.status === 'disable'
                        const label = (
                          <label
                            key={scope}
                            style={{
                              display: 'flex',
                              alignItems: 'center',
                              gap: 8,
                              minWidth: 220,
                              padding: '8px 10px',
                              border: `1px solid ${checked ? tokens.primarySoftBorder : tokens.border}`,
                              borderRadius: tokens.radiusMd,
                              background: checked ? tokens.primarySoft : tokens.cardBg,
                              cursor: disabledScope ? 'not-allowed' : 'pointer',
                              opacity: disabledScope ? 0.5 : 1,
                            }}
                          >
                            <Checkbox
                              checked={checked}
                              disabled={disabledScope}
                              onChange={(e) => toggle(resource.resourceID, scope, e.target.checked)}
                            />
                            <code style={{ fontSize: 12, color: tokens.text }}>{scope}</code>
                            {def?.name ? <span style={{ color: tokens.textSecondary, fontSize: 12 }}>{def.name}</span> : null}
                            {disabledScope ? <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>停用</Tag> : null}
                          </label>
                        )
                        return def?.description ? (
                          <Tooltip key={scope} title={def.description}>
                            {label}
                          </Tooltip>
                        ) : (
                          label
                        )
                      })}
                      {candidates.length === 0 ? (
                        <span style={{ color: tokens.textPlaceholder, fontSize: 12 }}>
                          {mcp ? '该资源暂无可用的启用 scope。' : '尚未授予 scope，可在下方输入 scope 添加。'}
                        </span>
                      ) : null}
                    </div>

                    {mcp ? (
                      <div style={{ color: tokens.textTertiary, fontSize: 12, marginTop: 10 }}>
                        ↑ 选项来自该资源的启用 scope 目录（iam_api_resource_scope），不支持手输未知 scope。
                      </div>
                    ) : (
                      <div style={{ display: 'flex', gap: 8, marginTop: 10 }}>
                        <Input
                          size="small"
                          style={{ width: 260 }}
                          placeholder="新增 scope，回车添加（如 orders.read）"
                          value={newScope[resource.resourceID] || ''}
                          onChange={(e) => setNewScope((prev) => ({ ...prev, [resource.resourceID]: e.target.value }))}
                          onPressEnter={() => addScope(resource.resourceID)}
                          aria-label={`为 ${resource.name} 新增 scope`}
                        />
                        <Button size="small" onClick={() => addScope(resource.resourceID)}>
                          添加
                        </Button>
                      </div>
                    )}

                    {needsRole ? (
                      <div
                        style={{
                          marginTop: 10,
                          color: tokens.warning,
                          fontSize: 12,
                          display: 'flex',
                          gap: 6,
                          alignItems: 'flex-start',
                        }}
                      >
                        <WarningOutlined style={{ marginTop: 3 }} />
                        <span>
                          已授予 scope，但尚未在「{resource.appName}」中授予角色；没有应用准入与角色，仍无法签发该资源的令牌。
                        </span>
                      </div>
                    ) : null}
                  </>
                )}
              </div>
            )
          })}
        </Space>
      )}

      <AccessGuideDrawer open={guideOpen} onClose={() => setGuideOpen(false)} />
    </Space>
  )
}
