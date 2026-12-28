package code

import "github.com/morehao/golib/gerror"

const (
	MenuCreateError      = 100600
	MenuDeleteError      = 100601
	MenuUpdateError      = 100602
	MenuGetDetailError   = 100603
	MenuGetPageListError = 100604
	MenuNotExistError    = 100605
	// MenuAppNotOwnedError 目标应用不属于当前租户（或不存在/未订阅），归属校验失败。
	// 语义等同"不存在"，不回显其它租户应用存在性。
	MenuAppNotOwnedError = 100606
)

const (
	RoleCreateError                 = 100700
	RoleDeleteError                 = 100701
	RoleUpdateError                 = 100702
	RoleGetDetailError              = 100703
	RoleGetPageListError            = 100704
	RoleNotExistError               = 100705
	RoleDeleteBuiltinForbiddenError = 100706
	// 100707 / 100708 / 100710 已随「租户可写角色编码」下线（契约值收归应用角色模板，见
	// docs/design/system-design.md §5.4）：编号一律退役、不得复用。
	RoleUpdateBuiltinForbiddenError = 100709 // 内置角色整体只读：编码由应用角色模板下发、名称同属应用方定义
)

const (
	ApplicationCreateError      = 100730
	ApplicationDeleteError      = 100731
	ApplicationUpdateError      = 100732
	ApplicationGetDetailError   = 100733
	ApplicationGetPageListError = 100734
	ApplicationNotExistError    = 100735
	ApplicationCodeInvalidError = 100748 // 应用编码须为小写字母开头，仅含小写字母/数字/下划线
	ApplicationBuiltInErr       = 100746
	// ApplicationBuiltInCodeImmutableError 内置应用的编码由平台版本定义：控制台菜单入口仍按该编码定位
	// （svcpermission.MyTree 查 platform_admin、tenantadmin loadConsoleApps 留 tenant_admin），改名即自锁。
	ApplicationBuiltInCodeImmutableError = 100749
	// ApplicationRoleTemplateInvalidError 应用角色模板非法：条目数超限、code 形状非法或模板内重复、
	// 名称为空或超长、或声明了产品锚点编码（锚点由开通链路按常量写入，模板不得占用同名 code）。
	// 编码取 role/菜单段尾部下一个空位（100758/100759/100752 历史上已分配给其它错误，不得复用）。
	ApplicationRoleTemplateInvalidError = 100765
	// ApplicationOwnerInvalidError 应用归属非法：owner_type 取值不在白名单、或 owner_type=tenant 时
	// owner_tenant_id 为空、或该归属租户不存在。归属是写菜单权（§5）的唯一依据，非法一律拒绝。
	ApplicationOwnerInvalidError = 100766
	// ApplicationLoginMethodsInvalidError 应用登录方式配置非法：只允许当前已实现的登录方式组合
	// （username_password / email_password / phone_password）；未实现的验证码组合暂不接纳。
	ApplicationLoginMethodsInvalidError = 100767
	ApplicationSecretCreateError        = 100736
	ApplicationSecretGetListError       = 100737
	ApplicationSecretDeleteError        = 100738
	ApplicationSecretNotExistError      = 100739
)

// 租户应用订阅（tenant_application）
const (
	TenantApplicationCreateError      = 100740
	TenantApplicationUpdateError      = 100741
	TenantApplicationDeleteError      = 100742
	TenantApplicationGetDetailError   = 100743
	TenantApplicationGetPageListError = 100744
	TenantApplicationNotExistError    = 100745
	TenantApplicationExistError       = 100747 // 该租户已订阅该应用
	TenantApplicationBuiltInErr       = 100756 // 订阅的是内置应用（application.source=builtin）：系统开通的订阅不可删除
)

const (
	ApplicationClientCreateError               = 100810
	ApplicationClientDeleteError               = 100811
	ApplicationClientUpdateError               = 100812
	ApplicationClientGetDetailError            = 100813
	ApplicationClientGetPageListError          = 100814
	ApplicationClientNotExistError             = 100815
	ApplicationClientBuiltInErr                = 100820
	ApplicationClientCodeInvalidError          = 100822 // 客户端编码须为小写字母开头，仅含小写字母与下划线
	ApplicationClientBuiltInCodeImmutableError = 100823 // 内置客户端的编码(= OIDC client_id)不可修改
	// ApplicationClientAuthMethodInvalidError 令牌端点认证方式不在白名单（只允许 client_secret_basic/post/none）。
	ApplicationClientAuthMethodInvalidError = 100824
	// ApplicationClientBuiltInAuthMethodImmutableError 内置客户端是浏览器公共客户端，其认证方式与强制 PKCE
	// 属安全不变式（RFC 6749 §10.1 / RFC 10017 §6.3.3.1），控制台拒写；改动会当场锁死对应控制台。
	ApplicationClientBuiltInAuthMethodImmutableError = 100825
	// ApplicationClientPublicClientSecretForbiddenError 公共客户端（token_endpoint_auth_method=none）
	// 不得签发客户端密钥：密钥随产物下发给用户即公开，且令牌端点不校验它（RFC 6749 §10.1）。
	ApplicationClientPublicClientSecretForbiddenError = 100826
	// ApplicationClientLoginPageURLInvalidError 自定义登录页地址非法：必须是 HTTPS 绝对 URL，
	// 且与该客户端已登记的 HTTPS redirect_uris 同源（allowed_origins 不算）。
	ApplicationClientLoginPageURLInvalidError = 100827
	// ApplicationClientBuiltInLoginPageURLImmutableError 内置客户端的登录页地址不可修改：
	// 内置客户端是控制台的登录入口，改错会把控制台锁死。
	ApplicationClientBuiltInLoginPageURLImmutableError = 100828
	// 编号说明：100830-100832 已被 MachineUser* 占用（pkg/code/user.go），故本组 4 个
	// 新码取 application client 段尾的空位（100829 与 100843-100845）。
	// ApplicationClientNoAppAccessPageURLInvalidError 无应用准入提示页地址非法：必须是 HTTPS 绝对 URL，
	// 且与该客户端已登记的 HTTPS redirect_uris 同源（allowed_origins 不算）。
	ApplicationClientNoAppAccessPageURLInvalidError = 100829
	// ApplicationClientBuiltInNoAppAccessPageURLImmutableError 内置客户端的无应用准入提示页地址不可修改。
	ApplicationClientBuiltInNoAppAccessPageURLImmutableError = 100843
	// ApplicationClientLoggedOutPageURLInvalidError 登出落地页地址非法：必须是 HTTPS 绝对 URL，
	// 且与该客户端已登记的 HTTPS redirect_uris 同源（allowed_origins 不算）。
	ApplicationClientLoggedOutPageURLInvalidError = 100844
	// ApplicationClientBuiltInLoggedOutPageURLImmutableError 内置客户端的登出落地页地址不可修改。
	ApplicationClientBuiltInLoggedOutPageURLImmutableError = 100845
	ApplicationClientSecretCreateError                     = 100816
	ApplicationClientSecretGetListError                    = 100817
	ApplicationClientSecretDeleteError                     = 100818
	ApplicationClientSecretNotExistError                   = 100819
)

const (
	RoleMenuCreateError                   = 100760
	RoleMenuDeleteError                   = 100761
	RoleMenuGetPageListError              = 100762
	RoleMenuNotExistError                 = 100763
	RoleMenuAdminVisibilityForbiddenError = 100764 // 普通角色禁止授权管理员可见性（visibility=admin）菜单
)

const (
	RoleUserCreateError          = 100770
	RoleUserDeleteError          = 100771
	RoleUserGetListError         = 100772
	RoleUserNotExistError        = 100773
	RoleApplicationCreateError   = 100780
	RoleApplicationGetListError  = 100781
	RoleApplicationDeleteError   = 100782
	RoleApplicationNotExistError = 100783
)

const (
	// 用户应用准入（租户端「成员 × 应用」准入集合，准入层的唯一写入口）
	UserApplicationReplaceError            = 100784 // 全量替换用户应用准入失败
	UserApplicationGetListError            = 100785 // 查看用户应用准入清单失败
	UserApplicationNotSubscribedError      = 100786 // 目标应用未订阅或已停用，不可准入
	UserApplicationLastAdminForbiddenError = 100787 // 撤销后租户将失去最后一个内置管理员（防自锁）
)

var permissionErrorMsgMap = gerror.CodeMsgMap{
	MenuCreateError:                                          "创建菜单失败",
	MenuDeleteError:                                          "删除菜单失败",
	MenuUpdateError:                                          "修改菜单失败",
	MenuGetDetailError:                                       "查看菜单详情失败",
	MenuGetPageListError:                                     "查看菜单列表失败",
	MenuNotExistError:                                        "菜单不存在",
	MenuAppNotOwnedError:                                     "无权维护该应用的菜单（应用不归属当前租户或不存在）",
	RoleCreateError:                                          "创建角色失败",
	RoleDeleteError:                                          "删除角色失败",
	RoleUpdateError:                                          "修改角色失败",
	RoleGetDetailError:                                       "查看角色详情失败",
	RoleGetPageListError:                                     "查看角色列表失败",
	RoleNotExistError:                                        "角色不存在",
	RoleDeleteBuiltinForbiddenError:                          "内置角色禁止删除",
	RoleUpdateBuiltinForbiddenError:                          "内置角色禁止编辑",
	ApplicationCreateError:                                   "创建应用失败",
	ApplicationDeleteError:                                   "删除应用失败",
	ApplicationUpdateError:                                   "修改应用失败",
	ApplicationGetDetailError:                                "查看应用详情失败",
	ApplicationGetPageListError:                              "查看应用列表失败",
	ApplicationNotExistError:                                 "应用不存在",
	ApplicationCodeInvalidError:                              "应用编码格式不正确（以小写字母开头，仅含小写字母、数字与下划线）",
	TenantApplicationCreateError:                             "创建租户应用订阅失败",
	TenantApplicationUpdateError:                             "修改租户应用订阅失败",
	TenantApplicationDeleteError:                             "删除租户应用订阅失败",
	TenantApplicationGetDetailError:                          "查看租户应用订阅详情失败",
	TenantApplicationGetPageListError:                        "查看租户应用订阅列表失败",
	TenantApplicationNotExistError:                           "租户应用订阅不存在",
	TenantApplicationExistError:                              "该租户已订阅该应用",
	TenantApplicationBuiltInErr:                              "内置应用的订阅由系统开通，不可删除（可改为「停用」）",
	ApplicationBuiltInErr:                                    "内置应用不可删除",
	ApplicationBuiltInCodeImmutableError:                     "内置应用的编码由平台版本定义，不可修改",
	ApplicationRoleTemplateInvalidError:                      "应用角色模板不合法（编码需小写字母开头且模板内唯一、名称非空且不超长、不得使用产品锚点编码）",
	ApplicationOwnerInvalidError:                             "应用归属非法（ownerType 只能为 platform/tenant；ownerType=tenant 时须指定存在且非空的 ownerTenantID）",
	ApplicationLoginMethodsInvalidError:                      "登录方式配置不合法（当前仅支持 username_password/email_password/phone_password）",
	ApplicationSecretCreateError:                             "创建应用密钥失败",
	ApplicationSecretGetListError:                            "查看应用密钥列表失败",
	ApplicationSecretDeleteError:                             "删除应用密钥失败",
	ApplicationSecretNotExistError:                           "应用密钥不存在",
	ApplicationClientCreateError:                             "创建OAuth客户端失败",
	ApplicationClientDeleteError:                             "删除OAuth客户端失败",
	ApplicationClientUpdateError:                             "修改OAuth客户端失败",
	ApplicationClientGetDetailError:                          "查看OAuth客户端详情失败",
	ApplicationClientGetPageListError:                        "查看OAuth客户端列表失败",
	ApplicationClientNotExistError:                           "OAuth客户端不存在",
	ApplicationClientBuiltInErr:                              "内置OAuth客户端不可删除",
	ApplicationClientBuiltInCodeImmutableError:               "内置OAuth客户端的编码（= OIDC client_id）由平台版本定义，不可修改",
	ApplicationClientAuthMethodInvalidError:                  "令牌端点认证方式不合法（仅支持 client_secret_basic / client_secret_post / none）",
	ApplicationClientBuiltInAuthMethodImmutableError:         "内置OAuth客户端是浏览器公共客户端，其令牌端点认证方式与强制 PKCE 由平台版本定义，不可修改",
	ApplicationClientPublicClientSecretForbiddenError:        "公共客户端（token_endpoint_auth_method=none）不支持客户端密钥",
	ApplicationClientCodeInvalidError:                        "客户端编码格式不正确（以小写字母开头，仅含小写字母与下划线）",
	ApplicationClientLoginPageURLInvalidError:                "自定义登录页地址不合法（须为 HTTPS 绝对 URL，且与该客户端已登记的 HTTPS 回调地址同源，不带参数）",
	ApplicationClientBuiltInLoginPageURLImmutableError:       "内置OAuth客户端的登录页地址由平台版本定义，不可修改",
	ApplicationClientNoAppAccessPageURLInvalidError:          "无应用准入提示页地址不合法（须为 HTTPS 绝对 URL，且与该客户端已登记的 HTTPS 回调地址同源，不带参数）",
	ApplicationClientBuiltInNoAppAccessPageURLImmutableError: "内置OAuth客户端的无应用准入提示页地址由平台版本定义，不可修改",
	ApplicationClientLoggedOutPageURLInvalidError:            "登出落地页地址不合法（须为 HTTPS 绝对 URL，且与该客户端已登记的 HTTPS 回调地址同源，不带参数）",
	ApplicationClientBuiltInLoggedOutPageURLImmutableError:   "内置OAuth客户端的登出落地页地址由平台版本定义，不可修改",
	ApplicationClientSecretCreateError:                       "创建OAuth客户端密钥失败",
	ApplicationClientSecretGetListError:                      "查看OAuth客户端密钥列表失败",
	ApplicationClientSecretDeleteError:                       "删除OAuth客户端密钥失败",
	ApplicationClientSecretNotExistError:                     "OAuth客户端密钥不存在",
	RoleMenuCreateError:                                      "创建角色菜单关联失败",
	RoleMenuDeleteError:                                      "删除角色菜单关联失败",
	RoleMenuGetPageListError:                                 "查看角色菜单关联列表失败",
	RoleMenuNotExistError:                                    "角色菜单关联不存在",
	RoleMenuAdminVisibilityForbiddenError:                    "普通角色无法授权管理员可见性菜单",
	RoleUserCreateError:                                      "创建角色用户关联失败",
	RoleUserDeleteError:                                      "删除角色用户关联失败",
	RoleUserGetListError:                                     "查看角色用户列表失败",
	RoleUserNotExistError:                                    "角色用户不存在",
	UserApplicationReplaceError:                              "更新用户应用准入失败",
	UserApplicationGetListError:                              "查看用户应用准入清单失败",
	UserApplicationNotSubscribedError:                        "目标应用未订阅或已停用，不可准入",
	UserApplicationLastAdminForbiddenError:                   "撤销该准入会使租户失去最后一个内置管理员，已拒绝",
	RoleApplicationCreateError:                               "创建角色应用关联失败",
	RoleApplicationGetListError:                              "查看角色应用列表失败",
	RoleApplicationDeleteError:                               "删除角色应用关联失败",
	RoleApplicationNotExistError:                             "角色应用关联不存在",
}
