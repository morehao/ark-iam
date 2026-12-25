import { Tag } from 'antd'
import type { ColumnType } from 'antd/es/table'
import type { OAuthGrantItem } from '@ark-iam/types'
import { EllipsisCell, NAME_COL_WIDTH, STATUS_COL_WIDTH, TEXT_COL_WIDTH, tokens } from '@ark-iam/ui'
import { GRANT_CLIENT_KIND_META, OFFLINE_ACCESS_SCOPE } from './constants'
import { GrantStatusTag } from './tags'

type GrantClientLike = Pick<OAuthGrantItem, 'clientName' | 'clientKind' | 'clientSource' | 'clientID'>
type GrantResourceLike = Pick<OAuthGrantItem, 'resourceName' | 'resourceURI'>

/**
 * 授权记录「客户端」列（名称 + 客户端种类 · 来源 host）。
 * 两行内容都用 `EllipsisCell`，避免长 CIMD client_id/域名撑开固定列宽。
 */
export function grantClientColumn<T extends GrantClientLike>(title = '客户端'): ColumnType<T> {
  return {
    title,
    key: 'client',
    width: NAME_COL_WIDTH,
    render: (_: unknown, g: T) => (
      <div style={{ minWidth: 0 }}>
        <EllipsisCell value={g.clientName || g.clientID} />
        <div style={{ display: 'flex', alignItems: 'baseline', gap: 4, fontSize: 12, color: tokens.textTertiary }}>
          <span style={{ flexShrink: 0 }}>{GRANT_CLIENT_KIND_META[g.clientKind]?.label ?? g.clientKind}</span>
          <EllipsisCell value={g.clientSource} />
        </div>
      </div>
    ),
  }
}

/** 授权记录「资源」列（展示名 + 规范 URI / audience）。 */
export function grantResourceColumn<T extends GrantResourceLike>(title = '资源'): ColumnType<T> {
  return {
    title,
    key: 'resource',
    width: NAME_COL_WIDTH,
    render: (_: unknown, g: T) => (
      <div style={{ minWidth: 0 }}>
        <EllipsisCell value={g.resourceName} />
        <EllipsisCell value={g.resourceURI} monospace />
      </div>
    ),
  }
}

/** 授权记录「同意权限」列：scope code 标签（offline_access 高亮）。 */
export function grantScopesColumn<T extends Pick<OAuthGrantItem, 'scopes'>>(title = '同意权限'): ColumnType<T> {
  return {
    title,
    key: 'scopes',
    width: TEXT_COL_WIDTH,
    render: (_: unknown, g: T) => (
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
  }
}

/** 授权记录「状态」列：生效中 / 已撤销（已撤销悬浮显示撤销来源）。 */
export function grantStatusColumn<T extends Pick<OAuthGrantItem, 'status' | 'revokedBy'>>(title = '状态'): ColumnType<T> {
  return {
    title,
    key: 'status',
    width: STATUS_COL_WIDTH,
    render: (_: unknown, g: T) => <GrantStatusTag status={g.status} revokedBy={g.revokedBy} />,
  }
}
