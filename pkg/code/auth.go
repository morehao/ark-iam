package code

import "github.com/morehao/golib/gerror"

const (
	AuthIdentifierRequiredError       = 110010
	AuthLoginFailedError              = 110011
	AuthRegisterFailedError           = 110012
	AuthJoinNotAllowedError           = 110013
	AuthTenantRegisterNotAllowedError = 110014
	AuthJoinPolicyCheckError          = 110015
	// AuthAppAccessDeniedError 登录期或请求期应用准入被拒：该成员在当前租户下未被授权使用本应用。
	// 判定式唯一实现在 application.Usable（应用启用 ∧ 租户订阅启用 ∧ 用户准入启用）：
	// 登录期由登录链路把拒绝提前，请求期由 pkg/middleware.RequireAppAccess 对控制台整组拦截，
	// 令牌签发期再兜底——三处同源，故文案与码值统一（码值 110016 已对接前端，不得变更）。
	AuthAppAccessDeniedError = 110016
	// AuthLogoutAllDisabledError D 租户 Host 不支持 /logoutAll（不做 D 跨 issuer 全局登出，返回业务码 110017）。
	AuthLogoutAllDisabledError = 110017
	// AuthExternalExchangeForbiddenError 调外部主体换取接口(external/exchange)的机器主体未获 external:exchange 授权
	// （非目标租户 machine 服务账号 / 非 API Key 通道）。HTTP 403，om 侧按"登录失败"处理。
	AuthExternalExchangeForbiddenError = 110018
	// AuthLoginMethodNotAllowedError 登录标识类型未在当前应用/D 租户允许的登录方式内
	// （生效集合 = 应用级 ∩ D 租户级）。在密码校验前拒绝，不建会话、不发授权码。
	AuthLoginMethodNotAllowedError = 110019
	InviteGetDetailError           = 110030
	InviteInvalidError             = 110031
	InviteExpiredError             = 110032
	InviteCreateError              = 110033
	InviteRevokeError              = 110034
	InviteGetPageListError         = 110035
	// 可信邮箱验证（S10 前置 B1）：发起验证 / 回调确认。
	EmailVerificationSendError      = 110040 // 发起验证失败（无邮箱/发信异常等）
	EmailVerificationNoPrimaryEmail = 110041 // 当前账号未设置 primary_email，无法验证
	EmailVerificationTokenInvalid   = 110042 // 验证 token 无效/已使用
	EmailVerificationTokenExpired   = 110043 // 验证 token 已过期
	EmailVerificationConfirmError   = 110044 // 回调确认失败（存储错误等）
)

const (
	UserSuspendedError         = 100506
	PasswordNotSetError        = 100507
	PasswordMismatchError      = 100508
	PasswordTooShortError      = 100509
	PasswordHashError          = 100510
	UsernameAlreadyExistsError = 100511
	EmailAlreadyExistsError    = 100512
	PhoneAlreadyExistsError    = 100513
	PasswordValidationError    = 100514
	LoginLockedError           = 100515
	LoginRateLimitedError      = 100519
)

const (
	TokenGenerateError        = 110020
	RefreshTokenRequiredError = 110021
	RefreshTokenInvalidError  = 110022
	SessionGetListError       = 110023
	SessionRevokeError        = 110024
	AlreadyJoinedError        = 110025
	SessionNotExistError      = 110026
)

// 连接器管理面错误码已迁至平台段（pkg/code/platform_connector.go，100920~），
// 原 auth 段 101000~101005 随管理面迁出 platformadmin 而废弃；auth 运行时登录链路沿用认证类错误码。

var authErrorMsgMap = gerror.CodeMsgMap{
	AuthIdentifierRequiredError:        "用户标识不能为空",
	AuthLoginFailedError:               "登录失败",
	AuthRegisterFailedError:            "注册失败",
	AuthJoinNotAllowedError:            "无权加入该租户",
	AuthTenantRegisterNotAllowedError:  "该应用未开放注册",
	AuthJoinPolicyCheckError:           "加入租户策略校验失败",
	AuthLogoutAllDisabledError:         "D 租户不支持全局登出",
	AuthExternalExchangeForbiddenError: "无权调用外部身份换取接口",
	AuthAppAccessDeniedError:           "你未被授权使用该应用，请联系所在租户的管理员分配",
	AuthLoginMethodNotAllowedError:     "当前登录方式未开放，请更换登录方式或联系管理员",
	InviteGetDetailError:               "获取邀请信息失败",
	InviteInvalidError:                 "邀请码无效",
	InviteExpiredError:                 "邀请码已过期",
	InviteCreateError:                  "创建邀请失败",
	InviteRevokeError:                  "撤销邀请失败",
	InviteGetPageListError:             "获取邀请列表失败",
	EmailVerificationSendError:         "发送验证邮件失败",
	EmailVerificationNoPrimaryEmail:    "当前账号未设置主邮箱，无法发起验证",
	EmailVerificationTokenInvalid:      "验证链接无效或已使用",
	EmailVerificationTokenExpired:      "验证链接已过期",
	EmailVerificationConfirmError:      "邮箱验证确认失败",
}

var userAuthErrorMsgMap = gerror.CodeMsgMap{
	UserSuspendedError:         "用户已被停用",
	PasswordNotSetError:        "密码未设置",
	PasswordMismatchError:      "密码错误",
	PasswordTooShortError:      "密码长度不足",
	PasswordHashError:          "密码加密失败",
	UsernameAlreadyExistsError: "用户名已存在",
	EmailAlreadyExistsError:    "邮箱已存在",
	PhoneAlreadyExistsError:    "手机号已存在",
	PasswordValidationError:    "密码不符合要求",
	LoginLockedError:           "登录尝试次数过多，已临时锁定",
	LoginRateLimitedError:      "登录请求过于频繁，请稍后再试",
}

var tokenErrorMsgMap = gerror.CodeMsgMap{
	TokenGenerateError:        "生成令牌失败",
	RefreshTokenRequiredError: "刷新令牌不能为空",
	RefreshTokenInvalidError:  "刷新令牌无效",
	SessionGetListError:       "获取会话列表失败",
	SessionRevokeError:        "撤销会话失败",
	AlreadyJoinedError:        "已加入该租户",
	SessionNotExistError:      "会话不存在或无权撤销",
}

func init() {
	registerError(tokenErrorMsgMap)
}
