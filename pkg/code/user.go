package code

import "github.com/morehao/golib/gerror"

const (
	UserCreateError             = 100500
	UserDeleteError             = 100501
	UserUpdateError             = 100502
	UserGetDetailError          = 100503
	UserGetPageListError        = 100504
	UserNotExistError           = 100505
	UserDepartmentRequiredError = 100518 // 用户必须从属于至少一个部门
	UserAlreadyInTenantError    = 100516 // 自然人已在本租户内
	UserResetPasswordError      = 100517 // 重置密码失败
	UserContactRequiredError    = 100521 // 邮箱或手机号至少填写一个
	UserOwnerUpdateError        = 100522 // 指派/取消租户拥有者失败
	NotifyDeliverError          = 100523 // 账号已创建但凭据投递失败，请用重置密码接口重试
)

const (
	UserIdentityCreateError      = 105100
	UserIdentityDeleteError      = 105101
	UserIdentityUpdateError      = 105102
	UserIdentityGetDetailError   = 105103
	UserIdentityGetPageListError = 105104
	UserIdentityNotExistError    = 105105
)

const (
	UserLoginLogGetDetailError   = 100800
	UserLoginLogGetPageListError = 100801
	UserLoginLogNotExistError    = 100802
)

const (
	UserRoleCreateError                   = 100750
	UserRoleDeleteError                   = 100751
	UserRoleGetPageListError              = 100752
	UserRoleNotExistError                 = 100753
	UserRoleReplaceError                  = 100754 // 全量替换用户角色失败
	UserRoleRemoveLastAdminForbiddenError = 100755 // 禁止移除最后一个内置管理员角色，防止系统管理能力锁死
)

// 服务账号（租户内机器主体，user_type=machine）领域错误码。
const (
	MachineUserCreateError                    = 100830 // 创建服务账号失败
	MachineUserUpdateError                    = 100831 // 修改服务账号失败
	MachineUserStatusUpdateError              = 100832 // 更新服务账号状态失败
	MachineUserDeleteError                    = 100833 // 删除服务账号失败
	MachineUserGetPageListError               = 100834 // 查看服务账号列表失败
	MachineUserGetDetailError                 = 100835 // 查看服务账号详情失败
	MachineUserRoleReplaceError               = 100836 // 更新服务账号角色失败
	UserAdminRoleAssignForbidden              = 100837 // 禁止将管理员角色授予服务账号
	UserSystemAdminRequiredError              = 100838 // 需要系统管理能力(admin_type=admin)
	MachineUserRoleGetListError               = 100839 // 查看服务账号角色失败
	UserMemberOperationOnlyError              = 100841 // 该操作仅支持对真实用户执行
	MachineUserDepartmentRequiredError        = 100842 // 服务账号必须从属于一个主部门(且至多一个)
	MachineUserDeleteHasValidCredentialsError = 100840 // 删除服务账号前需先撤销其全部有效凭据
)

// 服务账号凭据 / scope / API 资源领域错误码（服务账号 P0；100846-100899 空号段新增）。
const (
	ServiceAccountCredentialCreateError       = 100846 // 创建服务账号凭据失败
	ServiceAccountCredentialListError         = 100847 // 查看服务账号凭据列表失败
	ServiceAccountCredentialRevokeError       = 100848 // 撤销服务账号凭据失败
	ServiceAccountCredentialNotExistError     = 100849 // 服务账号凭据不存在
	ServiceAccountCredentialParamInvalidError = 100850 // 服务账号凭据参数不合法
	ServiceAccountScopeListError              = 100851 // 查看服务账号 scope 授权失败
	ServiceAccountScopeUpdateError            = 100852 // 更新服务账号 scope 授权失败
	ServiceAccountScopeInvalidError           = 100853 // 服务账号 scope 授权不合法
	ServiceAccountScopeResourceInvalidError   = 100854 // 服务账号 scope 授权资源不存在或不可用
	APIResourceCreateError                    = 100860 // 创建 API 资源失败
	APIResourceListError                      = 100861 // 查看 API 资源列表失败
	APIResourceUpdateError                    = 100862 // 修改 API 资源失败
	APIResourceNotExistError                  = 100863 // API 资源不存在
	APIResourceParamInvalidError              = 100864 // API 资源参数不合法
	APIResourceAudienceConflictError          = 100865 // API 资源 audience 已存在
	APIResourceAppRequiredError               = 100866 // API 资源必须绑定应用
	APIResourceImmutableError                 = 100867 // API 资源 audience/appID 创建后不可修改
	APIResourceStatusInvalidError             = 100868 // API 资源状态不合法
)

var userErrorMsgMap = gerror.CodeMsgMap{
	UserCreateError:                           "创建用户失败",
	UserDeleteError:                           "删除用户失败",
	UserUpdateError:                           "修改用户失败",
	UserGetDetailError:                        "查看用户详情失败",
	UserGetPageListError:                      "查看用户列表失败",
	UserNotExistError:                         "用户不存在",
	UserDepartmentRequiredError:               "用户必须从属于至少一个部门",
	UserAlreadyInTenantError:                  "该用户已在本租户内",
	UserResetPasswordError:                    "重置密码失败",
	UserContactRequiredError:                  "邮箱或手机号至少填写一个",
	UserOwnerUpdateError:                      "设置租户拥有者失败",
	NotifyDeliverError:                        "账号已创建，但凭据投递失败，请稍后用「重置密码」重试",
	UserIdentityCreateError:                   "创建用户身份失败",
	UserIdentityDeleteError:                   "删除用户身份失败",
	UserIdentityUpdateError:                   "修改用户身份失败",
	UserIdentityGetDetailError:                "查看用户身份详情失败",
	UserIdentityGetPageListError:              "查看用户身份列表失败",
	UserIdentityNotExistError:                 "用户身份不存在",
	UserLoginLogGetDetailError:                "查看用户登录日志详情失败",
	UserLoginLogGetPageListError:              "查看用户登录日志列表失败",
	UserLoginLogNotExistError:                 "用户登录日志不存在",
	UserRoleCreateError:                       "创建用户角色关联失败",
	UserRoleDeleteError:                       "删除用户角色关联失败",
	UserRoleGetPageListError:                  "查看用户角色关联列表失败",
	UserRoleNotExistError:                     "用户角色关联不存在",
	UserRoleReplaceError:                      "更新用户角色失败",
	UserRoleRemoveLastAdminForbiddenError:     "禁止移除最后一个内置管理员角色，系统管理能力可能锁死",
	MachineUserCreateError:                    "创建服务账号失败",
	MachineUserUpdateError:                    "修改服务账号失败",
	MachineUserStatusUpdateError:              "更新服务账号状态失败",
	MachineUserDeleteError:                    "删除服务账号失败",
	MachineUserGetPageListError:               "查看服务账号列表失败",
	MachineUserGetDetailError:                 "查看服务账号详情失败",
	MachineUserRoleReplaceError:               "更新服务账号角色失败",
	MachineUserRoleGetListError:               "查看服务账号角色失败",
	UserAdminRoleAssignForbidden:              "禁止将管理员角色授予服务账号",
	UserSystemAdminRequiredError:              "需要系统管理能力(admin_type=admin)",
	MachineUserDeleteHasValidCredentialsError: "该服务账号仍有有效凭据，请先撤销全部有效凭据",
	UserMemberOperationOnlyError:              "该操作仅支持对真实用户执行",
	MachineUserDepartmentRequiredError:        "服务账号必须从属于一个主部门(且至多一个)",
	ServiceAccountCredentialCreateError:       "创建服务账号凭据失败",
	ServiceAccountCredentialListError:         "查看服务账号凭据列表失败",
	ServiceAccountCredentialRevokeError:       "撤销服务账号凭据失败",
	ServiceAccountCredentialNotExistError:     "服务账号凭据不存在",
	ServiceAccountCredentialParamInvalidError: "服务账号凭据参数不合法",
	ServiceAccountScopeListError:              "查看服务账号 scope 授权失败",
	ServiceAccountScopeUpdateError:            "更新服务账号 scope 授权失败",
	ServiceAccountScopeInvalidError:           "服务账号 scope 授权不合法",
	ServiceAccountScopeResourceInvalidError:   "服务账号 scope 授权资源不存在或不可用",
	APIResourceCreateError:                    "创建 API 资源失败",
	APIResourceListError:                      "查看 API 资源列表失败",
	APIResourceUpdateError:                    "修改 API 资源失败",
	APIResourceNotExistError:                  "API 资源不存在",
	APIResourceParamInvalidError:              "API 资源参数不合法",
	APIResourceAudienceConflictError:          "API 资源 audience 已存在",
	APIResourceAppRequiredError:               "API 资源必须绑定应用",
	APIResourceImmutableError:                 "API 资源的 audience/appID 创建后不可修改",
	APIResourceStatusInvalidError:             "API 资源状态不合法",
}
