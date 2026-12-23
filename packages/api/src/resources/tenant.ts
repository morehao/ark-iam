import request from '../request'
import type {
  DepartmentChildrenResp,
  DepartmentItem,
  DepartmentTreeResp,
  DepartmentUserItem,
  DeptNodeStatus,
  MenuTreeResp,
  PageListResp,
  TenantApiResourceListResp,
  TenantDomainItem,
  TenantApplicationUsersListResp,
  TenantMachineUserCreateReq,
  TenantMachineUserDetail,
  TenantMachineUserItem,
  TenantMachineUserUpdateReq,
  TenantServiceAccountCredentialCreateReq,
  TenantServiceAccountCredentialCreateResp,
  TenantServiceAccountCredentialItem,
  TenantServiceAccountScopeItem,
  TenantServiceAccountScopesUpdateReq,
  TenantRoleCreateReq,
  TenantRoleItem,
  TenantRoleMenuResp,
  TenantRoleUpdateReq,
  TenantSubscribedApplicationItem,
  TenantUserApplicationsListResp,
  TenantUserCreateReq,
  TenantUserCreateResp,
  TenantUserDepartmentUpdate,
  TenantUserDetail,
  TenantUserIdentityCreateReq,
  TenantUserIdentityItem,
  TenantUserItem,
  TenantUserLoginLogItem,
  TenantUserResetPasswordResp,
  MenuItem,
  TenantUserRoleItem,
  UserStatus,
} from '@ark-iam/types'

/** 获取当前租户内的用户目录（分页，关键词=姓名/用户名/邮箱/手机；status=状态过滤，空串=不过滤；departmentID=仅筛选恰在该部门的用户） */
export const getTenantUserPageList = (params?: {
  page?: number
  pageSize?: number
  keyword?: string
  status?: UserStatus
  departmentID?: string
}) => request.get<any, PageListResp<TenantUserItem>>('/tenant/users', { params })

/** 创建租户用户（person 不存在则先创建；含行政主部门[primary,单] + 参与部门[secondary] + 负责部门[leader]） */
export const createTenantUser = (data: TenantUserCreateReq) => request.post<any, TenantUserCreateResp>('/tenant/users', data)

/** 用户详情（基础信息 + 部门归属 + 角色） */
export const getTenantUserDetail = (userID: string) => request.get<any, TenantUserDetail>(`/tenant/users/${userID}`)

/** 局部更新用户（姓名/头像/状态 + 主/参与/负责部门；status 省略=不变） */
export const updateTenantUser = (data: { userID: string } & TenantUserDepartmentUpdate & { name?: string; avatar?: string; status?: UserStatus }) => {
  const { userID, ...body } = data
  return request.patch<any, string>(`/tenant/users/${userID}`, body)
}

/** 重置成员密码：新临时密码由服务端生成并仅此一次返回，成员下次登录必须改密 */
export const resetTenantUserPassword = (userID: string) =>
  request.post<any, TenantUserResetPasswordResp>(`/tenant/users/${userID}/reset-password`)

/** 用户已分配角色 */
export const getTenantUserRoles = (userID: string) => request.get<any, { list: TenantUserRoleItem[] }>(`/tenant/users/${userID}/roles`)

/** 按应用全量替换用户角色（appID 空串=系统/未归属应用组；仅替换该应用下授权，不影响其它应用） */
export const updateTenantUserRoles = (userID: string, appID: string, roleIDs: string[]) =>
  request.put<any, string>(`/tenant/users/${userID}/roles`, { appID, roleIDs })

/**
 * 用户的应用准入清单：返回「本租户订阅应用 ∪ 该用户准入行」的全集，
 * 每行带 subscribed/granted/roleCount，供抽屉呈现选中态与撤销确认文案。
 */
export const getTenantUserApplications = (userID: string) =>
  request.get<any, TenantUserApplicationsListResp>(`/tenant/users/${userID}/applications`)

/**
 * 全量替换用户的应用准入（`appIDs` 即"最终应被准入的应用集合"）。
 * 必须显式传 `appIDs`：缺字段会被服务端拒绝（防"漏传即清空"），传 `[]` 表示清空全部准入。
 * 撤销某应用准入会在同一事务内级联撤销该应用下的角色绑定，故前端需按 roleCount 二次确认。
 */
export const updateTenantUserApplications = (userID: string, appIDs: string[]) =>
  request.put<any, string>(`/tenant/users/${userID}/applications`, { appIDs })

/** 某应用下被准入的成员列表（应用视角；撤销前的影响面核对） */
export const getTenantApplicationUsers = (appID: string) =>
  request.get<any, TenantApplicationUsersListResp>(`/tenant/applications/${appID}/users`)

/** 用户已绑定的第三方身份 */
export const getTenantUserIdentities = (userID: string) =>
  request.get<any, PageListResp<TenantUserIdentityItem>>(`/tenant/users/${userID}/identities`)

/** 为用户绑定第三方身份（租户取自登录上下文，不传 tenantID） */
export const createTenantUserIdentity = (data: TenantUserIdentityCreateReq) => {
  const { userID, ...body } = data
  return request.post<any, { userIdentityID: string }>(`/tenant/users/${userID}/identities`, body)
}

/** 解绑用户的第三方身份 */
export const deleteTenantUserIdentity = (userID: string, userIdentityID: string) =>
  request.delete<any, string>(`/tenant/users/${userID}/identities/${userIdentityID}`)

/** 用户登录日志 */
export const getTenantUserLoginLogs = (userID: string) =>
  request.get<any, PageListResp<TenantUserLoginLogItem>>(`/tenant/users/${userID}/login-logs`)

/** 租户角色分页列表（`unassigned=true` 只查未归属应用的系统角色） */
export const getTenantRolePageList = (params?: {
  page?: number
  pageSize?: number
  appID?: string
  keyword?: string
  unassigned?: boolean
}) => request.get<any, PageListResp<TenantRoleItem>>('/tenant/roles', { params })

/** 创建租户角色 */
export const createTenantRole = (data: TenantRoleCreateReq) => request.post<any, { roleID: string }>('/tenant/roles', data)

/** 更新租户角色（全量更新，code 必填：它是对下游系统的授权契约值） */
export const updateTenantRole = (data: TenantRoleUpdateReq) => {
  const { roleID, ...body } = data
  return request.put<any, string>(`/tenant/roles/${roleID}`, body)
}

/** 删除租户角色（级联清理成员/菜单关联） */
export const deleteTenantRole = (roleID: string) => request.delete<any, string>(`/tenant/roles/${roleID}`)

/** 角色菜单授权回显（菜单树 + 已授权ID） */
export const getTenantRoleMenus = (roleID: string) => request.get<any, TenantRoleMenuResp>(`/tenant/roles/${roleID}/menus`)

/** 全量替换角色菜单授权 */
export const updateTenantRoleMenus = (roleID: string, menuIDs: string[]) =>
  request.put<any, string>(`/tenant/roles/${roleID}/menus`, { menuIDs })

// ---------- 部门树 ----------
export const getDepartmentTree = (params?: { name?: string; status?: DeptNodeStatus }) =>
  request.get<any, DepartmentTreeResp>('/tenant/departments/tree', { params })
export const getDepartmentChildren = (
  departmentID: string,
  params?: { page?: number; pageSize?: number; name?: string; status?: DeptNodeStatus },
) => request.get<any, DepartmentChildrenResp>(`/tenant/departments/${departmentID}/children`, { params })
export const createDepartment = (data: { parentID?: string; name: string; sort?: number; status?: DeptNodeStatus }) =>
  request.post<any, { departmentID: string }>('/tenant/departments', data)
export const updateDepartment = (data: { departmentID: string; parentID?: string; name?: string; sort?: number; status?: DeptNodeStatus }) => {
  const { departmentID, ...body } = data
  return request.put<any, string>(`/tenant/departments/${departmentID}`, body)
}
export const updateDepartmentStatus = (departmentID: string, status: DeptNodeStatus) =>
  request.patch<any, string>(`/tenant/departments/${departmentID}`, { status })
export const deleteDepartment = (id: string, cascade = false) =>
  request.delete<any, string>(`/tenant/departments/${id}`, { params: { cascade } })

// ---------- 部门关系 ----------
export const getDepartmentUserPage = (departmentID: string, params?: { page?: number; pageSize?: number; relationType?: string; keyword?: string }) =>
  request.get<any, PageListResp<DepartmentUserItem>>(`/tenant/departments/${departmentID}/users`, { params })
export const createDepartmentUser = (departmentID: string, data: { userID: string; relationType?: string }) =>
  request.post<any, void>(`/tenant/departments/${departmentID}/users`, data)
export const updateDepartmentUser = (departmentID: string, userID: string, data: { relationType?: string }) =>
  request.put<any, string>(`/tenant/departments/${departmentID}/users/${userID}`, data)
export const deleteDepartmentUser = (departmentID: string, userID: string) =>
  request.delete<any, string>(`/tenant/departments/${departmentID}/users/${userID}`)

export type { DepartmentItem }

// ---------- 服务账号凭据（凭据只归属服务账号） ----------

/** 某服务账号的凭据列表（不分页，按 createdAt 倒序；不返回 secret/hash）。 */
export const getMachineUserCredentials = (machineUserID: string) =>
  request.get<any, { list: TenantServiceAccountCredentialItem[]; total: number }>(
    `/tenant/machine-users/${machineUserID}/credentials`,
  )

/** 创建服务账号凭据：client_secret 的 secret 仅本次响应返回；public_key 传公开 JWK + keyAlgorithm。 */
export const createMachineUserCredential = (machineUserID: string, data: TenantServiceAccountCredentialCreateReq) =>
  request.post<any, TenantServiceAccountCredentialCreateResp>(
    `/tenant/machine-users/${machineUserID}/credentials`,
    data,
  )

/** 撤销服务账号凭据（幂等：已撤销再次调用仍成功；不删行，保留审计）。 */
export const revokeMachineUserCredential = (machineUserID: string, credentialID: string) =>
  request.post<any, null>(`/tenant/machine-users/${machineUserID}/credentials/${credentialID}/revoke`)

/** 服务账号的 API 权限（scope）授权：直接返回数组（含全部可授权资源，未授权 scopes=[]）。 */
export const getMachineUserScopes = (machineUserID: string) =>
  request.get<any, TenantServiceAccountScopeItem[]>(`/tenant/machine-users/${machineUserID}/scopes`)

/** 全量替换服务账号的 scope 授权（PUT：空 scopes 等价于不授该资源）。 */
export const updateMachineUserScopes = (machineUserID: string, data: TenantServiceAccountScopesUpdateReq) =>
  request.put<any, null>(`/tenant/machine-users/${machineUserID}/scopes`, data)

/** 租户端可授权 API 资源目录（启用、本租户可用；app-less 仅内置租户域资源）。 */
export const getTenantApiResources = () =>
  request.get<any, TenantApiResourceListResp>('/tenant/api-resources')

/** 服务账号分页列表（租户内机器主体，user_type=machine；name=名称模糊，status=状态过滤（空串=不过滤）；条目含主部门 primaryDepartmentID/primaryDepartmentName） */
export const getMachineUserPageList = (params?: {
  page?: number
  pageSize?: number
  name?: string
  status?: UserStatus
}) => request.get<any, PageListResp<TenantMachineUserItem>>('/tenant/machine-users', { params })

/** 创建服务账号（需系统管理能力 super）：primaryDepartmentID=主部门ID(primary,单值,必填)，secondaryDepartmentIDs=参与部门(secondary,可多条,可选) */
export const createMachineUser = (data: TenantMachineUserCreateReq) =>
  request.post<any, { machineUserID: string }>('/tenant/machine-users', data)

/** 服务账号详情（基础信息含主部门 + 部门归属 departments + 已分配角色） */
export const getMachineUserDetail = (machineUserID: string) =>
  request.get<any, TenantMachineUserDetail>(`/tenant/machine-users/${machineUserID}`)

/**
 * 全量更新服务账号（需系统管理能力 super，name 必填）。
 * primaryDepartmentID/secondaryDepartmentIDs 可空字段语义：不传=不变；传 primaryDepartmentID=替换主部门；
 * 传 secondaryDepartmentIDs=全量替换参与部门（[] 表示清空）。
 */
export const updateMachineUser = (data: TenantMachineUserUpdateReq) => {
  const { machineUserID, ...body } = data
  return request.put<any, string>(`/tenant/machine-users/${machineUserID}`, body)
}

/** 局部更新服务账号状态（status：active=启用 / suspended=挂起） */
export const updateMachineUserStatus = (machineUserID: string, status: UserStatus) =>
  request.patch<any, string>(`/tenant/machine-users/${machineUserID}`, { status })

/** 删除服务账号（仍有未撤销且未过期的凭据时被拒：请先撤销全部有效凭据） */
export const deleteMachineUser = (machineUserID: string) =>
  request.delete<any, string>(`/tenant/machine-users/${machineUserID}`)

/** 服务账号已分配角色 */
export const getMachineUserRoles = (machineUserID: string) =>
  request.get<any, { list: TenantUserRoleItem[] }>(`/tenant/machine-users/${machineUserID}/roles`)

/** 按应用全量替换服务账号角色（appID 空串=系统/未归属应用组；仅替换该应用下授权，不影响其它应用；禁授管理员角色） */
export const updateMachineUserRoles = (machineUserID: string, appID: string, roleIDs: string[]) =>
  request.put<any, string>(`/tenant/machine-users/${machineUserID}/roles`, { appID, roleIDs })

/** 获取当前租户的菜单树（租户自服务控制台侧边栏动态菜单） */
export const getTenantMenuTree = () => request.get<any, MenuTreeResp>('/tenant/menus/tree')

/**
 * 获取当前租户的应用列表（角色归属 / 菜单授权 / 应用准入的应用选项）。
 *
 * 注：当前后端 GET /v1/tenant/applications 返回的是「本租户订阅且启用的应用」口径
 * （loadSubscribedApps），并非「归属当前租户（owner_tenant_id==当前租户）的应用」。
 * 菜单维护页的应用选择器按后端规划后续应切到 loadOwnedApps / 归属口径接口；
 * 前端先沿用本接口，待后端补齐「归属应用列表」后替换（见 S6 备注）。
 */
export const getTenantApps = () => request.get<any, { list: TenantSubscribedApplicationItem[] }>('/tenant/applications')

/**
 * 归属当前租户的应用列表（owner_tenant_id==当前租户），供「菜单管理」页的应用选择器：
 * 只有归属租户能维护该应用菜单，故菜单页只列这一口径。
 * 与 getTenantApps（订阅口径，供角色/准入）刻意区分。
 */
export const getOwnedApps = () => request.get<any, { list: TenantSubscribedApplicationItem[] }>('/tenant/applications/owned')

// ---------- 应用菜单维护（租户侧，归属当前租户的应用） ----------
// 菜单写接口已从平台侧（/platform/menus）下放到租户侧应用子资源：
//   POST   /v1/tenant/applications/{appID}/menus
//   PUT    /v1/tenant/applications/{appID}/menus/{menuID}
//   DELETE /v1/tenant/applications/{appID}/menus/{menuID}
//   GET    /v1/tenant/applications/{appID}/menus/tree
/** 获取指定应用（归属当前租户）的菜单树（管理视图） */
export const getAppMenuTree = (appID: string) =>
  request.get<any, MenuTreeResp>(`/tenant/applications/${appID}/menus/tree`)

/** 在指定应用下创建菜单 */
export const createAppMenu = (data: Partial<MenuItem> & { appID: string }) => {
  const { appID, ...body } = data
  return request.post<any, { menuID: string }>(`/tenant/applications/${appID}/menus`, body)
}

/** 更新指定应用下的菜单（appID 只来自路径，不可改归属） */
export const updateAppMenu = (data: Partial<MenuItem> & { appID: string; menuID: string }) => {
  const { appID, menuID, ...body } = data
  return request.put<any, string>(`/tenant/applications/${appID}/menus/${menuID}`, body)
}

/** 删除指定应用下的菜单 */
export const deleteAppMenu = (appID: string, menuID: string) =>
  request.delete<any, string>(`/tenant/applications/${appID}/menus/${menuID}`)

/** 租户端域名/证书只读分页查询（v3 T9；只读展示，不做自助建域） */
export const getTenantDomainPageList = (params?: { page?: number; pageSize?: number; status?: string }) =>
  request.get<any, PageListResp<TenantDomainItem>>('/tenant/domains', { params })
