package model

import (
	"regexp"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameApplicationClient = "iam_application_client"

// ApplicationClientSource 应用客户端来源。取值与语义同 AppSource（见 application.go），
// 独立具名类型以避免跨实体混用常量。
type ApplicationClientSource string

// 应用客户端来源取值（禁止硬编码）。
const (
	ApplicationClientSourceBuiltin    ApplicationClientSource = "builtin"     // 平台内置：种子播种，禁删
	ApplicationClientSourceFirstParty ApplicationClientSource = "first_party" // 平台自建：非内置的第一方客户端
	ApplicationClientSourceThirdParty ApplicationClientSource = "third_party" // 第三方接入：外部/租户接入的客户端
)

// IsBuiltin 判断是否为平台内置客户端（禁删）。
func (s ApplicationClientSource) IsBuiltin() bool { return s == ApplicationClientSourceBuiltin }

// ApplicationClientStatus 应用客户端启停状态（启停语义统一使用 enable/disable）。
type ApplicationClientStatus string

// 客户端状态取值（禁止硬编码）。
const (
	ApplicationClientStatusEnable  ApplicationClientStatus = "enable"  // 启用
	ApplicationClientStatusDisable ApplicationClientStatus = "disable" // 停用
)

// GrantType OAuth 2.0 授权类型（grant_types JSON 数组元素，见 RFC 6749）。
type GrantType string

// 授权类型取值（禁止硬编码），取值为 OAuth2/OIDC 协议标准字面量。
const (
	GrantTypeAuthorizationCode GrantType = "authorization_code"
	GrantTypeClientCredentials GrantType = "client_credentials"
	GrantTypeRefreshToken      GrantType = "refresh_token"
)

// TokenEndpointAuthMethod 令牌端点客户端认证方式（token_endpoint_auth_method，见 RFC 8414）。
type TokenEndpointAuthMethod string

// 令牌端点认证方式取值（禁止硬编码），取值为 OAuth2/OIDC 协议标准字面量。
const (
	TokenEndpointAuthMethodBasic TokenEndpointAuthMethod = "client_secret_basic"
	TokenEndpointAuthMethodPost  TokenEndpointAuthMethod = "client_secret_post"
	TokenEndpointAuthMethodNone  TokenEndpointAuthMethod = "none"
)

// ClientPKCEPolicy application_client.require_pkce。
type ClientPKCEPolicy string

// PKCE 强制开关取值（禁止硬编码）。
const (
	ClientPKCEPolicyEnable  ClientPKCEPolicy = "enable"
	ClientPKCEPolicyDisable ClientPKCEPolicy = "disable"
)

// ClientAuthTimeClaimPolicy application_client.require_auth_time。
type ClientAuthTimeClaimPolicy string

// auth_time 声明开关取值（禁止硬编码）。
const (
	ClientAuthTimeClaimPolicyEnable  ClientAuthTimeClaimPolicy = "enable"
	ClientAuthTimeClaimPolicyDisable ClientAuthTimeClaimPolicy = "disable"
)

// ClientResourceAuthorizationPolicy application_client.allow_resource_authorization：
// 是否显式启用「资源委托授权（resource_delegated）」profile。默认 disable；
// 只有启用且配置满足的预注册客户端才能走资源 profile（CIMD 不受该列控制）。
type ClientResourceAuthorizationPolicy string

// 资源委托授权启用位取值（禁止硬编码）。
const (
	ClientResourceAuthorizationPolicyEnable  ClientResourceAuthorizationPolicy = "enable"
	ClientResourceAuthorizationPolicyDisable ClientResourceAuthorizationPolicy = "disable"
)

// ClientCodePattern 客户端编码（= OIDC client_id）规则：小写字母开头，仅含**小写字母与下划线**
// （如 platform_admin_web、iam_client）。比 AppCodePattern 更严——不出现数字，也禁连字符。
// 由创建方（控制台表单 / 接口调用方）填写，服务端与前端各自校验一份，口径必须一致：
// 后端 model.IsValidClientCode（service 入口拦截），前端见 platform-admin-web 的 CLIENT_CODE_PATTERN。
const ClientCodePattern = `^[a-z][a-z_]*$`

var clientCodeRegexp = regexp.MustCompile(ClientCodePattern)

// IsValidClientCode 判断客户端编码是否符合 ClientCodePattern。
func IsValidClientCode(code string) bool { return clientCodeRegexp.MatchString(code) }

type ApplicationClientEntity struct {
	gormdao.BaseEntity
	TenantID string `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:租户id" json:"tenantID"`
	AppID    string `gorm:"column:app_id;type:varchar(36);not null;default:'';comment:所属应用id" json:"appID"`
	// Code 是客户端编码，即 OIDC 协议里的 client_id（客户端唯一标识）：
	// - 控制台/接口**创建时由调用方填写**（ApplicationClientCreateReq.Code，必填），不再由服务端生成；
	//   内置客户端由种子写入可读值（model.SeedBuiltinClientPlatformAdminWeb 等）。
	// - 必须满足 model.ClientCodePattern（小写字母开头，仅小写字母与下划线，禁数字与连字符）；
	//   取值口径见 docs/design/sso-oidc-concepts.md §3.2；
	// - 与 application_client.id（控制台内部主键，其他表以其为外键）不是一回事。
	Code string `gorm:"column:code;type:varchar(64);not null;default:'';comment:客户端编码(= OIDC client_id)" json:"code"`
	// Issuer 该 client 所属 issuer：平台 client = 平台 issuer，D client = D issuer；创建后不可变。
	// 全局 code 唯一已删除，改由 partial unique 索引 iam_idx_application_client_issuer_code_unique
	// 约束 (issuer, code) WHERE deleted_at IS NULL（见 automigrate.go / redesign §4.4）。
	Issuer string `gorm:"column:issuer;type:varchar(256);not null;default:'';comment:所属issuer(平台client=平台issuer,D client=D issuer);创建后不可变" json:"issuer"`
	Name   string `gorm:"column:name;type:varchar(256);not null;default:'';comment:客户端名称" json:"name"`

	RedirectURIs           RedirectURIList           `gorm:"column:redirect_uris;type:json;serializer:json;not null;default:('[]');comment:授权回调地址" json:"redirectURIs"`
	PostLogoutRedirectURIs PostLogoutRedirectURIList `gorm:"column:post_logout_redirect_uris;type:json;serializer:json;not null;default:('[]');comment:登出回调地址" json:"postLogoutRedirectURIs"`
	BackChannelLogoutURI   string                    `gorm:"column:back_channel_logout_uri;type:varchar(512);not null;default:'';comment:OIDC背信道登出通知地址" json:"backChannelLogoutURI"`
	// LoginPageURL 自定义登录页地址（绝对 URL；空串 = 使用统一登录页）。
	// 只允许与该客户端某条已登记的 HTTPS redirect_uris 同源（不含 allowed_origins）。
	// 写路径校验见 svcapplicationclient；/oidc/sso-login 分流时只读。
	LoginPageURL string `gorm:"column:login_page_url;type:varchar(2048);not null;default:'';comment:自定义登录页地址(空=统一登录页)" json:"loginPageURL"`
	// NoAppAccessPageURL 无应用准入提示页地址（绝对 URL；空串 = 用平台 403 静态页）。
	// 只允许与该客户端某条已登记的 HTTPS redirect_uris 同源（不含 allowed_origins）。
	// 写路径校验见 svcapplicationclient；/oidc/sso-login 的 ErrSilentLoginNoAppAccess 分支只读。
	NoAppAccessPageURL string `gorm:"column:no_app_access_page_url;type:varchar(2048);not null;default:'';comment:无应用准入提示页地址(空=平台默认403页)" json:"noAppAccessPageURL"`
	// LoggedOutPageURL 登出落地页地址（绝对 URL；空串 = 统一登录页）。
	// 只允许与该客户端某条已登记的 HTTPS redirect_uris 同源（不含 allowed_origins）。
	// 写路径校验见 svcapplicationclient；登出分流时只读。
	LoggedOutPageURL        string                    `gorm:"column:logged_out_page_url;type:varchar(2048);not null;default:'';comment:登出落地页地址(空=统一登录页)" json:"loggedOutPageURL"`
	GrantTypes              GrantTypeList             `gorm:"column:grant_types;type:json;serializer:json;not null;default:('[\"authorization_code\"]');comment:授权类型" json:"grantTypes"`
	ResponseTypes           ResponseTypeList          `gorm:"column:response_types;type:json;serializer:json;not null;default:('[\"code\"]');comment:响应类型" json:"responseTypes"`
	TokenEndpointAuthMethod TokenEndpointAuthMethod   `gorm:"column:token_endpoint_auth_method;type:varchar(32);not null;default:'client_secret_basic';comment:令牌端点认证方式" json:"tokenEndpointAuthMethod"`
	AllowedOrigins          AllowedOriginList         `gorm:"column:allowed_origins;type:json;serializer:json;not null;default:('[]');comment:CORS白名单" json:"allowedOrigins"`
	RequirePKCE             ClientPKCEPolicy          `gorm:"column:require_pkce;type:varchar(16);not null;default:'disable';comment:是否强制PKCE(enable/disable)" json:"requirePKCE"`
	RequireAuthTime         ClientAuthTimeClaimPolicy `gorm:"column:require_auth_time;type:varchar(16);not null;default:'disable';comment:是否需要auth_time声明(enable/disable)" json:"requireAuthTime"`
	// AllowResourceAuthorization 资源委托授权显式启用位：默认 disable，旧 OIDC flow 不受该列影响。
	AllowResourceAuthorization ClientResourceAuthorizationPolicy `gorm:"column:allow_resource_authorization;type:varchar(16);not null;default:'disable';comment:是否允许发起资源委托授权(enable/disable)" json:"allowResourceAuthorization"`
	DefaultScopes              DefaultScopeList                  `gorm:"column:default_scopes;type:json;serializer:json;not null;default:('[\"openid\",\"profile\"]');comment:默认权限范围" json:"defaultScopes"`
	AccessTokenTTL             int64                             `gorm:"column:access_token_ttl;type:bigint;not null;default:900;comment:访问令牌有效期(秒)" json:"accessTokenTTL"`
	RefreshTokenTTL            int64                             `gorm:"column:refresh_token_ttl;type:bigint;not null;default:2592000;comment:刷新令牌有效期(秒)" json:"refreshTokenTTL"`
	Source                     ApplicationClientSource           `gorm:"column:source;type:varchar(32);not null;default:'third_party';comment:客户端来源(builtin内置/first_party第一方/third_party第三方)" json:"source"`
	Status                     ApplicationClientStatus           `gorm:"column:status;type:varchar(32);not null;default:'enable';comment:状态" json:"status"`

	CreatedBy string `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy string `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy string `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
}

func (ApplicationClientEntity) TableName() string { return TableNameApplicationClient }

type ApplicationClientEntityList []ApplicationClientEntity

func (l ApplicationClientEntityList) ToMap() map[string]ApplicationClientEntity {
	m := make(map[string]ApplicationClientEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
