import { Tag, Tooltip } from 'antd'
import type {
  OAuthAuditActionType,
  OAuthAuditActorRole,
  OAuthGrantItem,
  OAuthGrantStatus,
  OAuthTrustDomainPurpose,
  ResourceVerificationStatus,
} from '@ark-iam/types'
import {
  AUDIT_ACTION_META,
  AUDIT_ACTOR_ROLE_LABEL,
  GRANT_REVOKED_BY_LABEL,
  GRANT_STATUS_META,
  TRUST_DOMAIN_PURPOSE_META,
  VERIFICATION_STATUS_META,
} from './constants'

/** 授权状态标签：生效中 / 已撤销；已撤销时悬浮展示撤销来源。 */
export function GrantStatusTag({ status, revokedBy }: { status: OAuthGrantStatus; revokedBy?: OAuthGrantItem['revokedBy'] }) {
  const meta = GRANT_STATUS_META[status] ?? { label: status || '-', color: 'default' as const }
  const tag = <Tag color={meta.color}>{meta.label}</Tag>
  if (status === 'revoked' && revokedBy) {
    return <Tooltip title={`撤销来源：${GRANT_REVOKED_BY_LABEL[revokedBy] ?? revokedBy}`}>{tag}</Tooltip>
  }
  return tag
}

/** 域名控制权验证状态标签：已验证 / 待验证 / 验证失败。 */
export function VerificationStatusTag({ status }: { status: ResourceVerificationStatus }) {
  const meta = VERIFICATION_STATUS_META[status] ?? { label: status || '-', color: 'default' as const }
  return <Tag color={meta.color}>{meta.label}</Tag>
}

/** 信任域用途标签：CIMD 来源 / 资源共享域（分类标识，非状态语义）。 */
export function TrustDomainPurposeTag({ purpose }: { purpose: OAuthTrustDomainPurpose }) {
  const meta = TRUST_DOMAIN_PURPOSE_META[purpose] ?? { label: purpose || '-', color: 'default' as const }
  return <Tag color={meta.color}>{meta.label}</Tag>
}

/** 授权审计动作标签：同意 / 拒绝 / 撤销 / 管理操作。 */
export function AuditActionTag({ actionType }: { actionType: OAuthAuditActionType }) {
  const meta = AUDIT_ACTION_META[actionType] ?? { label: actionType || '-', color: 'default' as const }
  return <Tag color={meta.color}>{meta.label}</Tag>
}

/** 授权审计操作者角色标签（分类标识）。 */
export function AuditActorRoleTag({ role }: { role: OAuthAuditActorRole }) {
  return <Tag>{AUDIT_ACTOR_ROLE_LABEL[role] ?? role ?? '-'}</Tag>
}
