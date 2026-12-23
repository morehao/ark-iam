import { useCallback, useEffect, useMemo, useState } from 'react'
import { Button, Checkbox, Empty, Input, Space, Tag, message } from 'antd'
import { WarningOutlined } from '@ant-design/icons'
import { tokens } from '@ark-iam/ui'
import type { TenantServiceAccountScopeItem, TenantUserRoleItem } from '@ark-iam/types'
import { getMachineUserScopes, updateMachineUserScopes } from '@ark-iam/api'

/**
 * 内置 app-less 资源的已知 scope 建议（P0 不做 scope 目录发现：后端只回「已授 scopes」，
 * 这里只为 rpapi / iam_exchange 两个内置资源给出设计文档中约定的常用 scope，其余可手输）。
 */
const BUILTIN_SCOPE_SUGGESTIONS: Record<string, string[]> = {
  rpapi: ['directory.read'],
  iam_exchange: ['external:exchange'],
}

type ScopeDraft = Record<string, string[]>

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

function scopeCandidates(resource: TenantServiceAccountScopeItem, draft: string[]): string[] {
  const out = new Set<string>()
  for (const s of BUILTIN_SCOPE_SUGGESTIONS[resource.audience] || []) out.add(s)
  for (const s of draft) out.add(s)
  return Array.from(out)
}

/**
 * 服务账号详情「API 权限」Tab：按资源卡片勾选 scope，保存 = PUT 全量替换该服务账号的 scope 授权。
 *
 * 后端 GET /v1/tenant/machine-users/{machineUserID}/scopes 直接返回数组
 * （每个可授权资源一条，含已授 scopes，未授权=[]），故这里不再单独拉资源目录。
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
          <div style={{ fontWeight: 600, fontSize: 14 }}>API 权限（scope）</div>
          <div style={{ color: tokens.textSecondary, fontSize: 12, marginTop: 3 }}>
            每次只能请求这里已授予的 scope 子集。绑定应用的资源还需要在该应用内有角色，才可以签发令牌。
          </div>
        </div>
        <Button type="primary" disabled={!dirty} loading={saving} onClick={() => void save()}>
          保存 scope 授权
        </Button>
      </div>

      <div style={{ color: tokens.textSecondary, fontSize: 12 }}>
        当前已选 <b style={{ color: tokens.text }}>{totalSelected}</b> 个 scope · 共 {items?.length ?? 0} 个可授权资源
      </div>

      {items && items.length === 0 ? (
        <Empty description="暂无启用的 API 资源" />
      ) : (
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          {(items || []).map((resource) => {
            const selected = draft[resource.resourceID] ?? []
            const candidates = scopeCandidates(resource, selected)
            const needsRole =
              !!resource.appID &&
              selected.length > 0 &&
              !roles.some((role) => role.appID === resource.appID)
            return (
              <div
                key={resource.resourceID}
                style={{
                  border: `1px solid ${needsRole ? tokens.warningBorder : tokens.border}`,
                  borderRadius: tokens.radiusLg,
                  padding: 16,
                  background: tokens.cardBg,
                }}
              >
                <div style={{ display: 'flex', justifyContent: 'space-between', gap: 12, alignItems: 'flex-start' }}>
                  <div>
                    <Space size={8} wrap>
                      <span style={{ fontWeight: 600 }}>{resource.name}</span>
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
                    </div>
                  </div>
                  <div style={{ color: tokens.textSecondary, fontSize: 12, whiteSpace: 'nowrap' }}>
                    已选 {selected.length}
                  </div>
                </div>
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, marginTop: 12 }}>
                  {candidates.map((scope) => {
                    const checked = selected.includes(scope)
                    return (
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
                          cursor: 'pointer',
                        }}
                      >
                        <Checkbox checked={checked} onChange={(e) => toggle(resource.resourceID, scope, e.target.checked)} />
                        <code style={{ fontSize: 12, color: tokens.text }}>{scope}</code>
                      </label>
                    )
                  })}
                  {candidates.length === 0 ? (
                    <span style={{ color: tokens.textPlaceholder, fontSize: 12 }}>尚未授予 scope，可在下方输入 scope 添加。</span>
                  ) : null}
                </div>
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
              </div>
            )
          })}
        </Space>
      )}
    </Space>
  )
}
