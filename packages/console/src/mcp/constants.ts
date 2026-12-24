import type {
  OAuthAuditActionType,
  OAuthAuditActorRole,
  OAuthGrantClientKind,
  OAuthGrantRevokedBy,
  OAuthGrantStatus,
  OAuthTrustDomainPurpose,
  ResourceVerificationStatus,
} from '@ark-iam/types'

/** 个人中心 / 租户台共用的离线刷新 scope 字面量（同意范围并集里含它时高亮）。 */
export const OFFLINE_ACCESS_SCOPE = 'offline_access'

/** 授权状态 → 文案 + 语义 Tag 色（对齐原型：生效中 success / 已撤销 error）。 */
export const GRANT_STATUS_META: Record<OAuthGrantStatus, { label: string; color: 'success' | 'error' }> = {
  active: { label: '生效中', color: 'success' },
  revoked: { label: '已撤销', color: 'error' },
}

/** 撤销来源文案（V1 iam_oauth_grant.revoked_by）。 */
export const GRANT_REVOKED_BY_LABEL: Record<OAuthGrantRevokedBy, string> = {
  user: '用户本人',
  tenant: '租户管理员',
  platform: '平台兜底',
  resource: '资源停用',
  member_removed: '成员移除',
}

/** 授权记录客户端种类标签（分类色，非状态语义）。 */
export const GRANT_CLIENT_KIND_META: Record<OAuthGrantClientKind, { label: string; color: 'blue' | 'purple' }> = {
  cimd: { label: 'CIMD 自声明', color: 'blue' },
  registered: { label: '预注册客户端', color: 'purple' },
}

/** 域名控制权验证状态 → 文案 + 语义 Tag 色。 */
export const VERIFICATION_STATUS_META: Record<
  ResourceVerificationStatus,
  { label: string; color: 'success' | 'warning' | 'error' }
> = {
  verified: { label: '已验证', color: 'success' },
  pending: { label: '待验证', color: 'warning' },
  failed: { label: '验证失败', color: 'error' },
}

/** 信任域用途标签（分类色）。 */
export const TRUST_DOMAIN_PURPOSE_META: Record<OAuthTrustDomainPurpose, { label: string; color: 'blue' | 'purple' }> = {
  cimd: { label: 'CIMD 来源', color: 'blue' },
  resource: { label: '资源共享域', color: 'purple' },
}

/** 授权审计动作（V1 §审计留痕）→ 文案 + 语义色。 */
export const AUDIT_ACTION_META: Record<OAuthAuditActionType, { label: string; color: 'success' | 'default' | 'error' | 'blue' }> = {
  consent: { label: '同意', color: 'success' },
  deny: { label: '拒绝', color: 'default' },
  revoke: { label: '撤销', color: 'error' },
  admin: { label: '管理操作', color: 'blue' },
}

/** 授权审计操作者角色 → 文案。 */
export const AUDIT_ACTOR_ROLE_LABEL: Record<OAuthAuditActorRole, string> = {
  user: '用户',
  tenant_admin: '租户管理员',
  platform_admin: '平台管理员',
  system: '系统',
}

/** 授权状态过滤下拉（个人中心 / 租户台共用）。 */
export const GRANT_STATUS_FILTER_OPTIONS: { value: OAuthGrantStatus; label: string }[] = [
  { value: 'active', label: '生效中' },
  { value: 'revoked', label: '已撤销' },
]

/** 资源 scope 状态过滤 / 表单下拉。 */
export const SCOPE_STATUS_OPTIONS = [
  { value: 'enable', label: '启用' },
  { value: 'disable', label: '停用' },
]
