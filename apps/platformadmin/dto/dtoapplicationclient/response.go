package dtoapplicationclient

import "github.com/morehao/ark-iam/pkg/model"

type ApplicationClientCreateResp struct {
	ApplicationClientID string `json:"applicationClientID"` // OAuth客户端ID
	Code                string `json:"code"`                // 客户端编码（= OIDC client_id，客户端唯一标识）
}

type ApplicationClientDetailResp struct {
	ApplicationClientID     string                          `json:"applicationClientID"`     // OAuth客户端ID
	TenantID                string                          `json:"tenantID"`                // 租户ID
	AppID                   string                          `json:"appID"`                   // 所属应用ID
	AppName                 string                          `json:"appName"`                 // 所属应用名称
	Code                    string                          `json:"code"`                    // 客户端编码（= OIDC client_id，客户端唯一标识）
	Name                    string                          `json:"name"`                    // 客户端名称
	RedirectURIs            []string                        `json:"redirectURIs"`            // 授权回调地址
	PostLogoutRedirectURIs  []string                        `json:"postLogoutRedirectURIs"`  // 登出回调地址
	BackChannelLogoutURI    string                          `json:"backChannelLogoutURI"`    // OIDC背信道登出通知地址
	LoginPageURL            string                          `json:"loginPageURL"`            // 自定义登录页地址（空 = 统一登录页）
	NoAppAccessPageURL      string                          `json:"noAppAccessPageURL"`      // 无应用准入提示页地址（空 = 平台默认 403 页）
	LoggedOutPageURL        string                          `json:"loggedOutPageURL"`        // 登出落地页地址（空 = 统一登录页）
	GrantTypes              []model.GrantType               `json:"grantTypes"`              // 授权类型
	ResponseTypes           []string                        `json:"responseTypes"`           // 响应类型
	TokenEndpointAuthMethod model.TokenEndpointAuthMethod   `json:"tokenEndpointAuthMethod"` // 令牌端点认证方式
	AllowedOrigins          []string                        `json:"allowedOrigins"`          // CORS白名单
	RequirePKCE             model.ClientPKCEPolicy          `json:"requirePKCE"`             // 是否强制PKCE(enable/disable)
	RequireAuthTime         model.ClientAuthTimeClaimPolicy `json:"requireAuthTime"`         // 是否需要auth_time声明(enable/disable)
	// AllowResourceAuthorization 是否允许发起 MCP 资源委托授权（enable/disable）
	AllowResourceAuthorization model.ClientResourceAuthorizationPolicy `json:"allowResourceAuthorization"`
	DefaultScopes              []string                                `json:"defaultScopes"`   // 默认权限范围
	AccessTokenTTL             int64                                   `json:"accessTokenTTL"`  // 访问令牌有效期(秒)
	RefreshTokenTTL            int64                                   `json:"refreshTokenTTL"` // 刷新令牌有效期(秒)
	Source                     model.ApplicationClientSource           `json:"source"`          // 客户端来源
	Status                     model.ApplicationClientStatus           `json:"status"`          // 状态
	CreatedAt                  int64                                   `json:"createdAt"`       // 创建时间(unix 秒)
}

type ApplicationClientPageListResp struct {
	List  []PageListItem `json:"list"`  // 列表数据
	Total int64          `json:"total"` // 总数
}

type PageListItem struct {
	ApplicationClientID        string                                  `json:"applicationClientID"`        // OAuth客户端ID
	AppID                      string                                  `json:"appID"`                      // 所属应用ID
	AppName                    string                                  `json:"appName"`                    // 所属应用名称
	Code                       string                                  `json:"code"`                       // 客户端编码（= OIDC client_id，客户端唯一标识）
	Name                       string                                  `json:"name"`                       // 客户端名称
	Source                     model.ApplicationClientSource           `json:"source"`                     // 客户端来源
	Status                     model.ApplicationClientStatus           `json:"status"`                     // 状态
	GrantTypes                 []model.GrantType                       `json:"grantTypes"`                 // 授权类型
	TokenEndpointAuthMethod    model.TokenEndpointAuthMethod           `json:"tokenEndpointAuthMethod"`    // 令牌端点认证方式
	AllowResourceAuthorization model.ClientResourceAuthorizationPolicy `json:"allowResourceAuthorization"` // 是否允许发起 MCP 资源委托授权
	CreatedAt                  int64                                   `json:"createdAt"`                  // 创建时间(unix 秒)
	UpdatedAt                  int64                                   `json:"updatedAt"`                  // 更新时间(unix 秒)
}

type SecretResp struct {
	ID                  string `json:"id"`                  // 密钥ID
	ApplicationClientID string `json:"applicationClientID"` // OAuth客户端ID
	Name                string `json:"name"`                // 密钥名称
	ValuePrefix         string `json:"valuePrefix"`         // 密钥前缀
	ExpiredAt           *int64 `json:"expiresAt"`           // 过期时间(unix 秒)
	CreatedAt           int64  `json:"createdAt"`           // 创建时间(unix 秒)
}

type SecretListResp struct {
	Total   int64        `json:"total"`   // 总数
	Secrets []SecretResp `json:"secrets"` // 密钥列表
}

type SecretCreateResp struct {
	ID          string `json:"id"`          // 密钥ID
	Name        string `json:"name"`        // 密钥名称
	ValuePrefix string `json:"valuePrefix"` // 密钥前缀
	Secret      string `json:"secret"`      // 密钥明文（仅创建时返回）
}
