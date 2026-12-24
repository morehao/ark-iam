package dtoapplicationclient

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
)

// ApplicationClientCreateReq 创建 OAuth 客户端。
// 来源（source）不由控制台决定：控制台创建的客户端恒为 model.ApplicationClientSourceThirdParty，
// builtin / first_party 只能由种子与运维产生。
type ApplicationClientCreateReq struct {
	AppID string `json:"appID" binding:"required"` // 所属应用ID
	// Code 即 OIDC client_id，由调用方填写（不再由服务端生成）：
	// 小写字母开头，仅含小写字母与下划线（model.ClientCodePattern），非法值由 service 拦截。
	// 与前端表单 platform-admin-web 的 CLIENT_CODE_PATTERN 同口径。
	Code string `json:"code" binding:"required"` // 客户端编码（= OIDC client_id）
	Name string `json:"name" binding:"required"` // 客户端名称

	RedirectURIs            []string                        `json:"redirectURIs"`            // 授权回调地址
	PostLogoutRedirectURIs  []string                        `json:"postLogoutRedirectURIs"`  // 登出回调地址
	BackChannelLogoutURI    string                          `json:"backChannelLogoutURI"`    // OIDC背信道登出通知地址
	LoginPageURL            string                          `json:"loginPageURL"`            // 自定义登录页地址（留空 = 统一登录页；须与已登记 HTTPS redirect_uris 同源）
	NoAppAccessPageURL      string                          `json:"noAppAccessPageURL"`      // 无应用准入提示页地址（留空 = 平台默认 403 页；须与已登记 HTTPS redirect_uris 同源）
	LoggedOutPageURL        string                          `json:"loggedOutPageURL"`        // 登出落地页地址（留空 = 统一登录页；须与已登记 HTTPS redirect_uris 同源）
	GrantTypes              []model.GrantType               `json:"grantTypes"`              // 授权类型
	ResponseTypes           []string                        `json:"responseTypes"`           // 响应类型
	TokenEndpointAuthMethod model.TokenEndpointAuthMethod   `json:"tokenEndpointAuthMethod"` // 令牌端点认证方式
	AllowedOrigins          []string                        `json:"allowedOrigins"`          // CORS白名单
	RequirePKCE             model.ClientPKCEPolicy          `json:"requirePKCE"`             // 是否强制PKCE(enable/disable，留空按 disable)
	RequireAuthTime         model.ClientAuthTimeClaimPolicy `json:"requireAuthTime"`         // 是否需要auth_time声明(enable/disable，留空按 disable)
	// AllowResourceAuthorization 是否允许发起 MCP 资源委托授权（enable/disable，留空按 disable）。
	// 字段落 iam_application_client.allow_resource_authorization；旧 OIDC flow 不受该列影响。
	AllowResourceAuthorization model.ClientResourceAuthorizationPolicy `json:"allowResourceAuthorization"`
	DefaultScopes              []string                                `json:"defaultScopes"`   // 默认权限范围
	AccessTokenTTL             int64                                   `json:"accessTokenTTL"`  // 访问令牌有效期(秒)
	RefreshTokenTTL            int64                                   `json:"refreshTokenTTL"` // 刷新令牌有效期(秒)
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

// ApplicationClientUpdateReq 修改 OAuth 客户端。source 不可改。
type ApplicationClientUpdateReq struct {
	ApplicationClientID string `json:"-" uri:"applicationClientID" binding:"required"` // OAuth客户端ID
	// Code 客户端编码（= OIDC client_id）：可改（留空表示不修改），规则与创建一致（model.ClientCodePattern）。
	// **内置客户端**（source=builtin）拒改——它是控制台自身的 OIDC 身份，网关 audience 白名单与
	// 前端构建期默认值都按它取值，改了会当场把该控制台锁死且无法从界面恢复。
	Code   string                        `json:"code"`   // 客户端编码（留空不修改）
	Name   string                        `json:"name"`   // 客户端名称
	Status model.ApplicationClientStatus `json:"status"` // 状态: enable-启用, disable-停用

	RedirectURIs            []string                        `json:"redirectURIs"`            // 授权回调地址
	PostLogoutRedirectURIs  []string                        `json:"postLogoutRedirectURIs"`  // 登出回调地址
	BackChannelLogoutURI    string                          `json:"backChannelLogoutURI"`    // OIDC背信道登出通知地址
	LoginPageURL            string                          `json:"loginPageURL"`            // 自定义登录页地址（留空 = 统一登录页；须与已登记 HTTPS redirect_uris 同源）
	NoAppAccessPageURL      string                          `json:"noAppAccessPageURL"`      // 无应用准入提示页地址（留空 = 平台默认 403 页；须与已登记 HTTPS redirect_uris 同源）
	LoggedOutPageURL        string                          `json:"loggedOutPageURL"`        // 登出落地页地址（留空 = 统一登录页；须与已登记 HTTPS redirect_uris 同源）
	GrantTypes              []model.GrantType               `json:"grantTypes"`              // 授权类型
	ResponseTypes           []string                        `json:"responseTypes"`           // 响应类型
	TokenEndpointAuthMethod model.TokenEndpointAuthMethod   `json:"tokenEndpointAuthMethod"` // 令牌端点认证方式
	AllowedOrigins          []string                        `json:"allowedOrigins"`          // CORS白名单
	RequirePKCE             model.ClientPKCEPolicy          `json:"requirePKCE"`             // 是否强制PKCE(enable/disable，留空按 disable)
	RequireAuthTime         model.ClientAuthTimeClaimPolicy `json:"requireAuthTime"`         // 是否需要auth_time声明(enable/disable，留空按 disable)
	// AllowResourceAuthorization 是否允许发起 MCP 资源委托授权（enable/disable，留空表示不修改）。
	AllowResourceAuthorization model.ClientResourceAuthorizationPolicy `json:"allowResourceAuthorization"`
	DefaultScopes              []string                                `json:"defaultScopes"`   // 默认权限范围
	AccessTokenTTL             int64                                   `json:"accessTokenTTL"`  // 访问令牌有效期(秒)
	RefreshTokenTTL            int64                                   `json:"refreshTokenTTL"` // 刷新令牌有效期(秒)
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type ApplicationClientDeleteReq struct {
	ApplicationClientID string `json:"-" uri:"applicationClientID" binding:"required"` // OAuth客户端ID
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type ApplicationClientDetailReq struct {
	ApplicationClientID string `json:"-" uri:"applicationClientID" binding:"required"` // OAuth客户端ID
}

type ApplicationClientPageListReq struct {
	Page     int                           `json:"page" form:"page"`         // 页码
	PageSize int                           `json:"pageSize" form:"pageSize"` // 每页条数
	Name     string                        `json:"name" form:"name"`         // 客户端名称（模糊搜索）
	Source   model.ApplicationClientSource `json:"source" form:"source"`     // 客户端来源: builtin-内置, first_party-第一方, third_party-第三方
	Status   model.ApplicationClientStatus `json:"status" form:"status"`     // 状态
}

type SecretListReq struct {
	ApplicationClientID string `json:"-" uri:"applicationClientID" binding:"required"` // OAuth客户端ID
}

type SecretCreateReq struct {
	ApplicationClientID string `json:"-" uri:"applicationClientID" binding:"required"` // OAuth客户端ID
	Name                string `json:"name" binding:"required"`                        // 密钥名称
	ExpiredAt           int64  `json:"expiresAt"`                                      // 过期时间(unix 秒)
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type SecretDeleteReq struct {
	ApplicationClientID string `json:"-" uri:"applicationClientID" binding:"required"` // OAuth客户端ID
	SecretID            string `json:"-" uri:"secretID" binding:"required"`            // 密钥ID
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}
