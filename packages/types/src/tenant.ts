// tenantadmin 领域类型（与 apps/tenantadmin/internal/dto/dtotenant 对齐）

import type { UserDepartmentItem } from './department'
import type { ApiResourceKind, ApiResourceStatus, AppStatus, MenuItem, ResourceVerificationStatus, SysAdminType } from './platform'

/**
 * 租户成员可用性（后端具名类型 model.UserStatus）：active-正常 / suspended-已挂起。
 * 与 person 的 PersonStatus（auth.ts）刻意分列：两者是不同实体的生命周期。
 */
export type UserStatus = 'active' | 'suspended'

/** 租户拥有者类型（后端具名类型 model.OwnerType）：owner-租户拥有者 / normal-普通成员。 */
export type OwnerType = 'owner' | 'normal'

// ---------- 租户用户 ----------
export interface TenantUserItem {
  userID: string
  tenantID: string
  username: string
  primaryEmail: string
  primaryPhone: string
  name: string
  avatar: string
  status: UserStatus
  primaryDepartmentName: string
  roleCount: number
  createdAt?: number
  updatedAt?: number
}

/**
 * 建成员入参。不含密码：初始临时密码由服务端生成、仅在创建响应返回一次，
 * 且该成员首次登录必须改密（见 docs/design/system-design.md §5.8）。
 */
export interface TenantUserCreateReq {
  personID?: string
  username?: string
  primaryEmail?: string
  primaryPhone?: string
  name: string
  avatar?: string
  /** 初始状态（后端 model.UserStatus）：缺省/空串按 active 落库。 */
  status?: UserStatus
  primaryDepartmentID: string // 行政主部门ID（primary，单值，必填：用户必须从属部门）
  secondaryDepartmentIDs?: string[]
  leaderDepartmentIDs?: string[]
}

/**
 * 建成员响应。initialPassword 为空表示邮箱/手机命中了已存在的自然人（其密码未被改动），
 * 此时不会回显任何凭据。
 */
export interface TenantUserCreateResp {
  userID: string
  initialPassword: string
  /** 临时密码是否已通过邮件/短信投递（true 时 initialPassword 为空）。 */
  delivered: boolean
}

/** 重置成员密码响应：新临时密码仅此一次返回，成员下次登录必须改密。 */
export interface TenantUserResetPasswordResp {
  userID: string
  initialPassword: string
  delivered: boolean
}

// TenantUserDepartmentUpdate 编辑成员时的信息更新（PATCH 局部更新；字段省略=不改变）。
export interface TenantUserDepartmentUpdate {
  username?: string
  primaryEmail?: string
  primaryPhone?: string
  primaryDepartmentID?: string
  secondaryDepartmentIDs?: string[]
  leaderDepartmentIDs?: string[]
}

export interface TenantUserDetail extends TenantUserItem {
  departments: UserDepartmentItem[]
  roles: TenantUserRoleItem[]
}

export interface TenantUserRoleItem {
  roleID: string
  appID: string
  appName: string
  name: string
  description: string
}

// ---------- 租户用户第三方身份（用户子资源） ----------
// 身份按自然人归属，租户维度由后端从登录上下文取得，入参不传 tenantID。
export interface TenantUserIdentityItem {
  userIdentityID: string
  issuer: string
  identityID: string
  detail?: unknown
  createdAt: number
  updatedAt: number
}

export interface TenantUserIdentityCreateReq {
  userID: string
  issuer: string
  identityID: string
  detail?: unknown
}

// ---------- 租户用户登录日志（用户子资源） ----------
export interface TenantUserLoginLogItem {
  userLoginLogID: string
  loginIP: string
  userAgent: string
  loginTime: number
}

// ---------- 租户订阅应用 ----------
/**
 * 租户已订阅且启用的应用（角色归属 / 菜单授权 / 应用准入的应用候选）。
 * 接口：`GET /v1/tenant/applications`（原 `/tenant/apps` 已下线）。
 */
export interface TenantSubscribedApplicationItem {
  appID: string
  code: string
  name: string
}

// ---------- 用户应用准入（准入层：用户 × 应用） ----------
/** 准入状态（后端具名类型 model.UserApplicationStatus）：撤销用 disable，行保留以备审计 */
export type UserApplicationStatus = 'enable' | 'disable'
/** 准入来源（后端具名类型 model.UserApplicationSource）：manual-手工分配 / role-角色授予自动补 / provision-引导写入 */
export type UserApplicationSource = 'manual' | 'role' | 'provision'

/**
 * 用户视角的单个应用准入行。清单是「本租户订阅行 ∪ 该成员准入行」的并集：
 * `subscribed`（租户已订阅且启用）/ `granted`（该成员已准入且启用）是两道门槛，
 * 二者为真且 `appStatus === 'enable'` 才真正可用（后端判定式 CanUseApp）。
 */
export interface TenantUserApplicationItem {
  appID: string
  code: string
  name: string
  appStatus: AppStatus
  subscribed: boolean
  granted: boolean
  /** 无准入行时为空串 */
  status: UserApplicationStatus | ''
  /** 无准入行时为空串 */
  source: UserApplicationSource | ''
  /** 该成员在此应用下的角色数：撤销准入会级联撤销这些角色绑定，用于二次确认文案 */
  roleCount: number
  updatedAt: number
}

/** 用户应用准入清单（含未准入的订阅应用，供 UI 呈现全集与选中态） */
export interface TenantUserApplicationsListResp {
  list: TenantUserApplicationItem[]
}

/** 应用视角的被准入成员行（仅含已准入成员） */
export interface TenantApplicationUserItem {
  userID: string
  /** 账号类型（后端具名类型 model.UserType）：member-真实用户 / machine-服务账号 */
  userType: 'member' | 'machine'
  name: string
  username: string
  primaryEmail: string
  status: UserStatus
  source: UserApplicationSource
  roleCount: number
  updatedAt: number
}

export interface TenantApplicationUsersListResp {
  list: TenantApplicationUserItem[]
  total: number
}

// ---------- 租户角色 ----------
// 角色来源（后端具名类型 model.RoleSource）：builtin-内置（禁删）/ custom-租户自建。
export type RoleSource = 'builtin' | 'custom'

export interface TenantRoleItem {
  roleID: string
  appID: string
  appName: string
  /**
   * 角色编码（后端具名类型 model.RoleCode）：跨系统授权契约值，即 OIDC ID token 的 `groups` 声明，
   * 下游系统按「前缀 + 编码」认策略名，形状 `^[a-z][a-z0-9_]*$`。
   *
   * **只读**：取值来自应用角色模板（开通应用时物化到本租户，见 `ApplicationItem.roleTemplate`）或产品锚点；
   * 租户自建角色不参与跨系统契约，该字段为空串。
   */
  code: string
  name: string
  description: string
  source?: RoleSource
  adminType: SysAdminType
  memberCount: number
  menuCount: number
  createdAt?: number
  updatedAt?: number
}

export interface TenantRoleCreateReq {
  appID: string
  name: string
  description?: string
}

/** 角色全量更新入参（PUT，body 不含 roleID，path 是 ID 唯一来源）。 */
export interface TenantRoleUpdateReq {
  roleID: string
  name: string
  description?: string
}

export interface TenantRoleMenuResp {
  list: MenuItem[]
  menuIDs: string[]
}

// ---------- 服务账号（租户内机器主体，user_type=machine） ----------
// 服务账号与真实用户一致：必须从属主部门（primary，唯一）；可有多条参与部门（secondary）。
export interface TenantMachineUserItem {
  machineUserID: string
  tenantID: string
  /** 服务账号的 OAuth client_id（= sa_<machineUserID>），不随凭据轮换变化 */
  clientID?: string
  name: string
  description: string
  primaryDepartmentID: string // 主部门ID（服务账号必有主部门）
  primaryDepartmentName: string // 主部门名称
  status: UserStatus
  createdAt?: number
  updatedAt?: number
}

// 服务账号部门归属条目（详情用）：primary=主部门（唯一），secondary=参与部门（可多条）。
export interface TenantMachineUserDepartment {
  departmentID: string
  departmentName: string
  relationType: 'primary' | 'secondary'
}

export interface TenantMachineUserDetail extends TenantMachineUserItem {
  departments: TenantMachineUserDepartment[]
  roles: TenantUserRoleItem[]
}

export interface TenantMachineUserCreateReq {
  name: string
  description?: string
  primaryDepartmentID: string // 主部门ID（primary，单值，必填：服务账号必须从属部门）
  secondaryDepartmentIDs?: string[] // 参与部门ID数组（secondary，可多条，可选）
}

// 全量更新服务账号；可空字段语义：
// primaryDepartmentID：不传/null=不变；传值=替换主部门（禁止传空串清空）
// secondaryDepartmentIDs：不传/null=不变；传[]=清空参与部门；传值=全量替换参与部门
export interface TenantMachineUserUpdateReq {
  machineUserID: string
  name: string
  description?: string
  primaryDepartmentID?: string | null
  secondaryDepartmentIDs?: string[] | null
}

// ---------- 服务账号凭据（OAuth client_credentials 的认证材料） ----------
/** 凭据类型（后端具名类型 model.ServiceAccountCredentialType）。 */
export type ServiceAccountCredentialType = 'client_secret' | 'public_key'
/** public_key 凭据的签名算法（后端具名类型 model.ServiceAccountKeyAlgorithm）。 */
export type ServiceAccountKeyAlgorithm = 'RS256' | 'ES256'

/**
 * public_key 凭据的公开 JWK 载具（后端 model.ServiceAccountPublicKeyJWK 的白名单字段）。
 * 只允许公开字段；携带 d/p/q/dp/dq/qi/oth/k 等私钥成员会被服务端拒绝。
 */
export interface ServiceAccountPublicKeyJWK {
  kty: string
  crv?: string
  n?: string
  e?: string
  x?: string
  y?: string
  alg?: string
  use?: string
  key_ops?: string[]
  [key: string]: unknown
}

/**
 * 服务账号凭据列表项（GET /v1/tenant/machine-users/{machineUserID}/credentials）。
 * 时间均为秒级 int64；lastUsedAt / revokedAt 可空。
 * 可用性由派生状态表达：deletedAt 无接口暴露，判定 = revokedAt 非空 → 已吊销 > expiresAt 已过 → 已过期。
 */
export interface TenantServiceAccountCredentialItem {
  credentialID: string
  serviceAccountID: string
  name: string
  type: ServiceAccountCredentialType
  /** client_secret 的展示前缀（仅 client_secret 有值，不参与认证） */
  secretPrefix: string
  /** public_key 的公钥指纹（sha256(canonical JSON) 前 16 位 hex，仅 public_key 有值） */
  publicKeyFingerprint: string
  /** public_key 的签名算法；client_secret 为空串 */
  keyAlgorithm: ServiceAccountKeyAlgorithm | ''
  lastUsedAt: number | null
  expiresAt: number
  revokedAt: number | null
  createdAt: number
  updatedAt: number
}

/** 创建服务账号凭据：expiresAt 缺省/0 = now+90d，最大 now+365d。 */
export interface TenantServiceAccountCredentialCreateReq {
  name: string
  type: ServiceAccountCredentialType
  /** 秒级 int64；缺省 = 90 天后 */
  expiresAt?: number
  /** 仅 type=public_key：公开 JWK（JSON 对象） */
  publicKeyJWK?: ServiceAccountPublicKeyJWK
  /** 仅 type=public_key：必填，RS256 / ES256 */
  keyAlgorithm?: ServiceAccountKeyAlgorithm
}

/**
 * 创建凭据响应。`secret` 仅 client_secret 且仅此一次返回；public_key 不回私钥材料。
 * `clientID` = sa_<machineUserID>（换取令牌时的 OAuth client_id）。
 */
export interface TenantServiceAccountCredentialCreateResp {
  credentialID: string
  clientID: string
  name: string
  type: ServiceAccountCredentialType
  secret?: string
  secretPrefix?: string
  keyAlgorithm?: ServiceAccountKeyAlgorithm | ''
  expiresAt: number
}

/**
 * 服务账号「资源权限」Tab 的 scope 目录项（MCP 资源来自 iam_api_resource_scope）。
 * 前端只把 status=enable 的作为可选项；status=disable 灰出并标「停用」。
 */
export interface TenantServiceAccountScopeCatalogItem {
  code: string
  name: string
  description?: string
  status: ApiResourceStatus
}

/**
 * 服务账号「资源权限」（scope）授权项：一个可授权资源 + 已授 scope 集合（GET scopes 直接返回数组）。
 * resourceKind / verificationStatus / scopeCatalog 是给 UI 用的读字段（非授权事实源，真正的准入校验在服务端）。
 */
export interface TenantServiceAccountScopeItem {
  resourceID: string
  /** 资源名称 */
  name: string
  audience: string
  appID: string
  appName: string
  /** 该资源上已授予的 scope（未授权 = []） */
  scopes: string[]
  /** 资源种类（iam_api_resource.resource_kind）：api-服务账号 audience / mcp-可被用户委托授权 */
  resourceKind: ApiResourceKind
  /** 域名控制权验证状态（仅 MCP 资源有意义；api 可为 verified，UI 只对 MCP 展示） */
  verificationStatus: ResourceVerificationStatus
  /** MCP 资源：该资源的 iam_api_resource_scope 目录（含 status）；api 资源为空，沿用旧手输+内置建议 */
  scopeCatalog: TenantServiceAccountScopeCatalogItem[]
}

/** PUT scopes 的单个资源授权（全量替换语义）。 */
export interface TenantServiceAccountScopeGrant {
  resourceID: string
  scopes: string[]
}

/** PUT scopes 请求体：全量替换该服务账号的 scope 授权。 */
export interface TenantServiceAccountScopesUpdateReq {
  grants: TenantServiceAccountScopeGrant[]
}

/** 租户端可授权 API 资源目录项（GET /v1/tenant/api-resources）。 */
export interface TenantApiResourceItem {
  resourceID: string
  name: string
  audience: string
  appID: string
  appName: string
  status: ApiResourceStatus
  /** 是否内置（app-less 内置资源，如 rpapi / iam_exchange） */
  builtin: boolean
  /** 资源种类（api / mcp）；T10 由 tenant_api_resource 列表回传，缺省未知 */
  resourceKind?: ApiResourceKind
  /** 域名控制权验证状态（仅 MCP 资源有意义）；缺省未知 */
  verificationStatus?: ResourceVerificationStatus
}

export interface TenantApiResourceListResp {
  list: TenantApiResourceItem[]
  total: number
}

/** 租户端域名/证书只读展示项（v3 T9；不出证书私钥/令牌等敏感字段） */
export interface TenantDomainItem {
  id: string
  domain: string
  domainRole: string // primary / alias / discovery
  domainUsage: string // login / email / both
  status: string // draft/verified/tls_ready/active/disabled/retired/released
  certStatus: string // none/pending/ready/failed/expiring（边缘证书状态镜像）
  certNotAfter: number | null // 证书到期（unix秒）
  verifiedAt: number | null
  tlsReadyAt: number | null
  createdAt: number
  updatedAt: number
}
