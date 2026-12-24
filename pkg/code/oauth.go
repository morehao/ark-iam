package code

import "github.com/morehao/golib/gerror"

// MCP 用户委托授权管理面领域错误码段（1110XX）。
//
// 协议端的 invalid_target / invalid_grant 等不是业务错误码（由 oauthas 返回 OAuth error），
// 本段只覆盖个人/租户/平台管理 API（grant / 订阅 / scope / 信任域 / CIMD 策略 / 配额 / 审计）。
const (
	// 授权记录（个人 / 租户 / 平台共用）
	OAuthGrantGetPageListError             = 111000
	OAuthGrantGetDetailError               = 111001
	OAuthGrantRevokeError                  = 111002
	OAuthGrantNotExistError                = 111003
	OAuthGrantParamInvalidError            = 111004
	OAuthGrantRevokeConditionRequiredError = 111005

	// 租户资源订阅 / 可订阅目录
	OAuthSubscriptionGetPageListError         = 111010
	OAuthSubscriptionSubscribeError           = 111011
	OAuthSubscriptionUnsubscribeError         = 111012
	OAuthSubscriptionParamInvalidError        = 111013
	OAuthSubscriptionResourceUnavailableError = 111014

	// 资源 scope 定义
	OAuthScopeGetListError       = 111020
	OAuthScopeCreateError        = 111021
	OAuthScopeUpdateError        = 111022
	OAuthScopeDeleteError        = 111023
	OAuthScopeNotExistError      = 111024
	OAuthScopeParamInvalidError  = 111025
	OAuthScopeCodeConflictError  = 111026
	OAuthScopeQuotaExceededError = 111027

	// 平台信任域
	OAuthTrustDomainGetPageListError  = 111030
	OAuthTrustDomainCreateError       = 111031
	OAuthTrustDomainUpdateError       = 111032
	OAuthTrustDomainStatusUpdateError = 111033
	OAuthTrustDomainDeleteError       = 111034
	OAuthTrustDomainNotExistError     = 111035
	OAuthTrustDomainParamInvalidError = 111036
	OAuthTrustDomainConflictError     = 111037

	// CIMD → 旧 OIDC 策略绑定
	OAuthCIMDPolicyGetPageListError  = 111040
	OAuthCIMDPolicyGetDetailError    = 111041
	OAuthCIMDPolicyCreateError       = 111042
	OAuthCIMDPolicyUpdateError       = 111043
	OAuthCIMDPolicyStatusUpdateError = 111044
	OAuthCIMDPolicyDeleteError       = 111045
	OAuthCIMDPolicyNotExistError     = 111046
	OAuthCIMDPolicyParamInvalidError = 111047
	OAuthCIMDPolicyConflictError     = 111048

	// 平台配额
	OAuthQuotaGetError = 111050

	// 授权审计查询
	OAuthAuditLogGetPageListError  = 111060
	OAuthAuditLogParamInvalidError = 111061

	// 租户自有 MCP 资源（api_resource 的 MCP 扩展）
	OAuthResourceGetPageListError      = 111070
	OAuthResourceGetDetailError        = 111071
	OAuthResourceCreateError           = 111072
	OAuthResourceUpdateError           = 111073
	OAuthResourceStatusUpdateError     = 111074
	OAuthResourceDeleteError           = 111075
	OAuthResourceNotExistError         = 111076
	OAuthResourceParamInvalidError     = 111077
	OAuthResourceAudienceConflictError = 111078
	OAuthResourceImmutableError        = 111079
	OAuthResourceQuotaExceededError    = 111080
	OAuthResourceAppInvalidError       = 111081
)

func init() {
	registerError(oauthErrorMsgMap)
}

var oauthErrorMsgMap = gerror.CodeMsgMap{
	OAuthGrantGetPageListError:                "查看授权记录列表失败",
	OAuthGrantGetDetailError:                  "查看授权记录详情失败",
	OAuthGrantRevokeError:                     "撤销授权失败",
	OAuthGrantNotExistError:                   "授权记录不存在",
	OAuthGrantParamInvalidError:               "授权记录参数不合法",
	OAuthGrantRevokeConditionRequiredError:    "至少填写一个撤销条件（租户 / 用户 / 客户端 / 资源）",
	OAuthSubscriptionGetPageListError:         "查看可订阅资源目录失败",
	OAuthSubscriptionSubscribeError:           "订阅资源失败",
	OAuthSubscriptionUnsubscribeError:         "取消订阅失败",
	OAuthSubscriptionParamInvalidError:        "订阅参数不合法",
	OAuthSubscriptionResourceUnavailableError: "目标资源不可订阅（不存在 / 未验证 / 已停用 / 不可订阅）",
	OAuthScopeGetListError:                    "查看资源 scope 失败",
	OAuthScopeCreateError:                     "创建资源 scope 失败",
	OAuthScopeUpdateError:                     "修改资源 scope 失败",
	OAuthScopeDeleteError:                     "删除资源 scope 失败",
	OAuthScopeNotExistError:                   "资源 scope 不存在",
	OAuthScopeParamInvalidError:               "资源 scope 参数不合法",
	OAuthScopeCodeConflictError:               "该资源下 scope code 已存在",
	OAuthScopeQuotaExceededError:              "资源 scope 数量已达上限",
	OAuthTrustDomainGetPageListError:          "查看信任域列表失败",
	OAuthTrustDomainCreateError:               "创建信任域失败",
	OAuthTrustDomainUpdateError:               "修改信任域失败",
	OAuthTrustDomainStatusUpdateError:         "修改信任域状态失败",
	OAuthTrustDomainDeleteError:               "删除信任域失败",
	OAuthTrustDomainNotExistError:             "信任域不存在",
	OAuthTrustDomainParamInvalidError:         "信任域参数不合法",
	OAuthTrustDomainConflictError:             "该用途下信任域已存在",
	OAuthCIMDPolicyGetPageListError:           "查看 CIMD 策略绑定列表失败",
	OAuthCIMDPolicyGetDetailError:             "查看 CIMD 策略绑定详情失败",
	OAuthCIMDPolicyCreateError:                "创建 CIMD 策略绑定失败",
	OAuthCIMDPolicyUpdateError:                "修改 CIMD 策略绑定失败",
	OAuthCIMDPolicyStatusUpdateError:          "修改 CIMD 策略绑定状态失败",
	OAuthCIMDPolicyDeleteError:                "删除 CIMD 策略绑定失败",
	OAuthCIMDPolicyNotExistError:              "CIMD 策略绑定不存在",
	OAuthCIMDPolicyParamInvalidError:          "CIMD 策略绑定参数不合法",
	OAuthCIMDPolicyConflictError:              "该 CIMD client_id 已绑定策略",
	OAuthQuotaGetError:                        "查看授权配额失败",
	OAuthAuditLogGetPageListError:             "查看授权审计日志失败",
	OAuthAuditLogParamInvalidError:            "授权审计查询条件不合法",
	OAuthResourceGetPageListError:             "查看 MCP 资源列表失败",
	OAuthResourceGetDetailError:               "查看 MCP 资源详情失败",
	OAuthResourceCreateError:                  "登记 MCP 资源失败",
	OAuthResourceUpdateError:                  "修改 MCP 资源失败",
	OAuthResourceStatusUpdateError:            "修改 MCP 资源状态失败",
	OAuthResourceDeleteError:                  "删除 MCP 资源失败",
	OAuthResourceNotExistError:                "MCP 资源不存在",
	OAuthResourceParamInvalidError:            "MCP 资源参数不合法",
	OAuthResourceAudienceConflictError:        "MCP 资源 audience 已存在",
	OAuthResourceImmutableError:               "MCP 资源的 audience / appID 创建后不可修改",
	OAuthResourceQuotaExceededError:           "本租户 MCP 资源数量已达上限",
	OAuthResourceAppInvalidError:              "绑定应用不存在或不属于本租户",
}
