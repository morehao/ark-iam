/**
 * 登录协议层的对外类型（与后端 dtooidc 同名同形）。
 *
 * 本包为自足模块，不依赖 `@ark-iam/types`，故在此按后端同名同形定义一份，
 * 供 api.ts / LoginPage / 宿主消费方引用。
 */

/**
 * 租户拥有者类型（后端具名类型 model.OwnerType）：owner-拥有者 / normal-普通成员。
 * login-web 不依赖 @ark-iam/types，故在此按后端同名同形定义一份。
 */
export type OwnerType = 'owner' | 'normal'

/** 租户选择项（登录/注册响应回传，ownerType 标识该租户内的归属） */
export interface TenantSelectionItem {
  tenantID: string
  name: string
  tag?: string
  userID?: string
  ownerType?: OwnerType
}

export interface OIDCLoginReq {
  authRequestID: string
  identifier: string
  password: string
}

export interface ApiResponse<T> {
  code: number
  msg: string
  data: T
}

export interface OIDCLoginResp {
  continueURL: string
  requiresTenantSelection?: boolean
  /** 该账号持临时密码，必须先用 changePassword 设置新密码后才能继续登录 */
  requiresPasswordChange?: boolean
  tenants?: TenantSelectionItem[]
  personID?: string
  /** 计算结果（应用策略 ∧ 零租户），后端 dtooidc 为 bool，非字典列 */
  allowPersonCreateTenant?: boolean
}

export interface OIDCChangePasswordReq {
  authRequestID: string
  currentPassword: string
  newPassword: string
}

export interface OIDCSelectTenantReq {
  authRequestID: string
  tenantID: string
}

export interface RegisterPersonReq {
  authRequestID: string
  username?: string
  primaryEmail?: string
  primaryPhone?: string
  password: string
  name?: string
}

export interface RegisterPersonResp {
  personID: string
  requiresPasswordLogin?: boolean
  requiresTenantSelection: boolean
  tenants?: TenantSelectionItem[]
  /** 计算结果（应用策略 ∧ 零租户），后端 dtooidc 为 bool，非字典列 */
  allowPersonCreateTenant: boolean
}

export interface CreateTenantReq {
  authRequestID: string
  tenantName: string
  tenantCode?: string
}

export interface CreateTenantResp {
  tenantID: string
  personID: string
}

export interface OIDCLoginConfigReq {
  authRequestID: string
}

/**
 * 登录方式（「标识类型 × 凭证方式」组合键，后端具名类型 model.LoginMethod）：
 * username_password-用户名 + 密码 / email_password-邮箱 + 密码 / phone_password-手机号 + 密码。
 * 固定顺序 username_password → email_password → phone_password；当前仅实现密码组合，
 * 后续验证码登录以 email_otp / phone_otp 独立扩展（当前后端不接受、前端不展示/不提交）。
 */
export type LoginMethod = 'username_password' | 'email_password' | 'phone_password'

export interface OIDCLoginConfigResp {
  /** 计算结果（应用策略），后端 dtooidc 为 bool，非字典列 */
  allowPersonCreateTenant: boolean
  /**
   * 当前生效的登录方式（组合键；应用级与 D 租户级策略取交集；固定顺序，空数组表示不允许任何登录方式）。
   * 旧后端可能不下发，缺失时按全部三项密码组合兼容。
   */
  loginMethods?: LoginMethod[]
  /** 应用品牌素材（供接入方自定义登录页渲染；旧后端可能不下发） */
  appName?: string
  appLogoURL?: string
  appHomepageURL?: string
}

// ==================== 资源委托授权 · 同意页（T5 草案） ====================
// 说明：与 `@ark-iam/types/src/mcpAuth.ts` 的 `ResourceConsent*` DTO 字段同名同形。
// 按本包既有约定（见文件头），`@ark-iam/login` 是自足模块、不依赖 `@ark-iam/types`，
// 故在此保留一份结构定义；T15 若收敛为共享类型，需同时调整 package.json 依赖与 lockfile。

/** 同意决定（POST /oauth/resource/consent）：approve-同意 / deny-拒绝。 */
export type ResourceConsentDecision = 'approve' | 'deny'

/** 同意形态：first-首次同意 / expand-范围变化（新增权限）再确认。 */
export type ResourceConsentMode = 'first' | 'expand'

/** 授权记录的客户端种类：registered-预注册 / cimd-CIMD 自声明。 */
export type ResourceConsentClientKind = 'registered' | 'cimd'

/** 同意页 scope 行（请求范围只能来自服务端授权事务）。 */
export interface ResourceConsentScopeItem {
  code: string
  name: string
  description: string
  /** 本次授权请求是否请求该 scope；未请求的置灰展示、不参与同意 */
  requested: boolean
  /** 既有同意里是否已包含（expand 时标「已授权」） */
  alreadyGranted: boolean
}

/** GET /oauth/resource/consent 下发的只读授权事务快照。 */
export interface ResourceConsentContext {
  /** 一次性同意令牌：POST 原样回传；绑定会话 / 授权请求 / scope / 过期时间 */
  consentToken: string
  clientID: string
  clientKind: ResourceConsentClientKind
  clientName: string
  /** 客户端来源 host（CIMD 文档 host / 预注册来源；仅展示，不可信） */
  clientSource: string
  tenantID: string
  tenantName: string
  personID: string
  personName: string
  personAccount: string
  resourceID: string
  resourceName: string
  /** 规范 URI（audience） */
  resourceURI: string
  resourceOwner: string
  /** 同意页品牌字段（空串 = 回落 IAM 默认） */
  resourceDescription: string
  resourceLogoURL: string
  resourceTermsURL: string
  resourcePrivacyURL: string
  scopes: ResourceConsentScopeItem[]
  mode: ResourceConsentMode
}

export interface ResourceConsentSubmitReq {
  consentToken: string
  /** 页面只能提交同意/拒绝决定；scope 以服务端授权事务为准，不能扩大授权 */
  decision: ResourceConsentDecision
}

export interface ResourceConsentSubmitResp {
  /** 继续授权流程的跳转 URL（成功带 code + iss，拒绝/错误带 OAuth error） */
  continueURL: string
}
