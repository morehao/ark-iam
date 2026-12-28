package config

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/morehao/golib/dbaccess/dbes"
	"github.com/morehao/golib/dbaccess/dbgorm"
	"github.com/morehao/golib/dbaccess/dbredis"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gtrace"
	"github.com/morehao/golib/protocol/ghttp"
)

type Config struct {
	Server      Server                    `yaml:"server"`
	DB          DBConfig                  `yaml:"db"`
	Log         map[string]glog.LogConfig `yaml:"log"`
	Trace       gtrace.TraceConfig        `yaml:"trace"`
	DBConfigs   []dbgorm.Config           `yaml:"db_configs"`
	RedisConfig dbredis.RedisConfig       `yaml:"redis_config"`
	ESConfigs   []dbes.ESConfig           `yaml:"es_configs"`
	Client      Client                    `yaml:"client"`
	JWT         JWT                       `yaml:"jwt"`
	OIDC        OIDC                      `yaml:"oidc"`
	Security    SecurityConfig            `yaml:"security"`
	Install     InstallConfig             `yaml:"install"`
	MasterKey   string                    `yaml:"masterKey"`
	Notify      NotifyConfig              `yaml:"notify"`
	Directory   DirectoryConfig           `yaml:"directory"`
}

// DirectoryConfig 是只读目录在线搜索（/v1/rp/directory/*/search）的服务端配置。
//
//   - AllowedAppIDs 是「角色可见应用集合」的服务端授权来源（设计 §7.2）：
//     未配置时默认空集（空集 ⇒ 角色条件/展开匹配零行，绝不放行全部）。
//   - CursorSecret 是分页游标的 HMAC 密钥（不配时由 OIDC.EncryptionKey 派生）。
type DirectoryConfig struct {
	AllowedAppIDs []string `yaml:"allowedAppIDs"`
	CursorSecret  string   `yaml:"cursorSecret"`
	// ContactLookupPerMinute 是含联系方式（email/phone）搜索的限流：
	// 每(租户, 客户端)每分钟的叶子计费上限；0 用默认 600。
	ContactLookupPerMinute int `yaml:"contactLookupPerMinute"`
}

// NotifyConfig 是临时凭据投递（邮件/短信）配置（对应 pkg/notify.Config）。
//
// 三层开关语义见执行计划 2026-11-14-notify-delivery-channel-plan.md §1.2bis：
//   - enabled 总闸（出厂 false，仅首启灰度验证；验证通道可用后应置 true 成为目标默认）；
//   - mail.enabled / sms.enabled 渠道开关；
//   - requireDelivery 失败语义（true=报错 / false=回退回显）。
//
// 敏感字段（password/accessKeySecret）**优先从环境变量读**（NOTIFY_MAIL_PASSWORD 等），
// 配置仅作回落；生产建议用密钥管理。
type NotifyConfig struct {
	Enabled         bool           `yaml:"enabled"`
	RequireDelivery bool           `yaml:"requireDelivery"`
	Mail            NotifyMailConf `yaml:"mail"`
	SMS             NotifySMSConf  `yaml:"sms"`
}

// NotifyMailConf 是 SMTP 邮件渠道配置。
type NotifyMailConf struct {
	Enabled  bool   `yaml:"enabled"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	From     string `yaml:"from"`
	TLS      bool   `yaml:"tls"`
}

// NotifySMSConf 是短信渠道配置（本期单供应商，可插拔）。
type NotifySMSConf struct {
	Enabled         bool   `yaml:"enabled"`
	Provider        string `yaml:"provider"` // tencent | 空=不启用
	AccessKeyID     string `yaml:"accessKeyID"`
	AccessKeySecret string `yaml:"accessKeySecret"`
	SignName        string `yaml:"signName"`
	// SdkAppID 腾讯云短信应用 SDKAppID（官方 SDK 必填）。
	SdkAppID     string `yaml:"sdkAppId"`
	TemplateCode string `yaml:"templateCode"`
	Region       string `yaml:"region"`
}

// InstallConfig 首次初始化（引导）相关配置。
type InstallConfig struct {
	// BootstrapToken 是引导写接口（`POST /install/initialize`）的门禁令牌。
	//
	// **环境变量 `BOOTSTRAP_TOKEN` 优先**，本字段是它的配置文件回落：
	// 本地开发省得每次 export，也让 `make dev-all` 这类"直接起进程"的场景能带上令牌。
	//
	// 生产仍建议只用环境变量或密钥管理：配置文件通常会被提交、复制、打进镜像层，
	// 而这个令牌等价于"创建平台管理员"的权限（见 svcinstall.CheckBootstrapToken 的
	// fail-closed 说明）。无论从哪来，初始化完成后都应移除。
	//
	// 首尾空白会在读取时归一（部署脚本注入的值常带尾随换行）。
	BootstrapToken string `yaml:"bootstrapToken"`
}

type SecurityConfig struct {
	Login LoginGuardConfig `yaml:"login"`
}

type LoginGuardConfig struct {
	MaxFailures int `yaml:"maxFailures"`
	WindowSec   int `yaml:"windowSec"`
	LockSec     int `yaml:"lockSec"`
	// RateLimit 登录接口频率限流（按 IP），每分钟允许的请求数与突发容量。
	// 未配置时使用默认值（如 30/min、burst 10），见 middleware.LoginRateLimit。
	RatePerMinute int `yaml:"ratePerMinute"`
	Burst         int `yaml:"burst"`
}

// SigningKeyConfig 是 OP 的一把签名密钥配置（最小多 key：列表 + active 标记）。
//
// 语义（见设计文档关键决策五）：
//   - BackChannelLogoutURI 之外的全部公钥都会经 /oidc/keys 发布，SDK 侧按 kid 取键，
//     因此"追加 → 切 active → 等 ≥2×TTL → 摘除"可实现例行零中断轮换；
//   - 紧急轮换（疑似泄露）= 追加新 key + 切 active + **立即删除旧 key 条目**。
type ExternalExchangeConfig struct {
	// ClientID 是签发 exchange token 时写入 AuthRequest.ClientID 的应用客户端编码
	// （= OIDC client_id），同时用于取该 client 的 AccessTokenTTL 与 aud 明细。
	// 可留空：留空时 Audience 仍按 Audiences 签发，client 侧仅用于缩短有效期。
	ClientID string `yaml:"clientID"`
	// Audiences 是签发 exchange token 时写入 AuthRequest.Audience 的值，必须与 RP（om）
	// 的 NewVerifier(WithAudiences(...)) 配置一致，否则 RP 以 ErrBadAudience 拒。
	// 留空表示不设 aud（RP 也未配 aud 时成立）。
	Audiences []string `yaml:"audiences"`
	// Scopes 是签发 exchange token 时写入 AuthRequest.Scopes 的 scope 集合（可选，
	// 仅影响 userinfo 等按 scope 派生的下行，不影响 person_id/user_id/tenant_id 私有 claim）。
	Scopes []string `yaml:"scopes"`
}

type SigningKeyConfig struct {
	// Kid 是密钥标识（JWKS 的 kid）。留空时按公钥派生（RFC 7638 风格 thumbprint），
	// 避免"换 key 忘改 kid"导致验签方拿到错误公钥。
	Kid string `yaml:"kid"`
	// PrivateKeyPath 是 RSA 私钥 PEM 文件路径（PKCS#1 或 PKCS#8）。
	PrivateKeyPath string `yaml:"privateKeyPath"`
	// PrivateKeyPEM 是内联的 RSA 私钥 PEM（与 PrivateKeyPath 二选一，PEM 优先）。
	PrivateKeyPEM string `yaml:"privateKeyPEM"`
	// Active 标记该 key 是否为当前签发用 key；同一时刻必须恰好一个 active。
	Active bool `yaml:"active"`
}

// ConsoleDeployConfig 是单个内置控制台的部署地址（完整 URL，配置驱动，不做 origin 派生）。
//
// 为什么必须是完整地址而不是"控制台根地址 + 代码拼路径"：分体部署与反向代理下，
// 控制台的对外地址与 issuer、与浏览器实际访问地址三者都可能不同源，任何按 origin 拼接的
// 派生规则都会在某个拓扑下算错；而回调地址错一个字符就是该控制台整体登录不可用，
// 且失败现象（回调被拒/跳错域名）比配置错误本身难定位得多。
type ConsoleDeployConfig struct {
	// RedirectURIs 是该控制台的 OAuth 授权码回调白名单（完整 URL，可多个）。
	RedirectURIs []string `yaml:"redirectURIs"`
	// PostLogoutRedirectURIs 是登出后允许跳回的地址白名单（完整 URL，可多个）。
	PostLogoutRedirectURIs []string `yaml:"postLogoutRedirectURIs"`
	// BackChannelLogoutURI 是 OP 主动回调该控制台的登出通知地址。留空时按
	// issuer + 标准路径派生（见 pkg/model.SeedBackChannelLogoutPath*）——只有
	// "控制台与 issuer 不同源"（反向代理把 /oidc 与业务前端分到不同域名）时才需要显式配置。
	BackChannelLogoutURI string `yaml:"backChannelLogoutURI"`
	// InitiateLoginURI 是该控制台的**浏览器入口**（RFC 7591 `initiate_login_uri`：
	// "a URI using the https scheme that a third party can use to initiate a login by the RP"）。
	//
	// 例：https://iam-platform.nohowlab.top —— 打开即由 SPA 发起 signinRedirect 进入授权流程。
	//
	// 为什么必须独立建模、不能从回调地址反推：回调地址（redirectURIs）是**安全白名单**，
	// 入口地址是**产品/运维语义**，后者推不出前者。历史实现取 postLogoutRedirectURIs[0]
	// 当入口，而那个值通常是 `<origin>/login`——它单独打开时缺 authRequestID，是死路
	// （2026-12-02 线上实际踩到）。
	//
	// 留空时按 EffectiveInitiateLoginURI 兜底推导（兼容存量配置），启动期会告警。
	InitiateLoginURI string `yaml:"initiateLoginURI"`
}

// EffectiveInitiateLoginURI 返回控制台的浏览器入口地址。
//
// 优先级：显式 InitiateLoginURI → redirectURIs[0] 的 origin → postLogoutRedirectURIs[0] 兜底。
// 后两级只为兼容存量配置（未显式配置入口的老部署）；启动期 ValidateConsoles 会给出告警/报错，
// 新部署应显式配置 InitiateLoginURI。
func (c ConsoleDeployConfig) EffectiveInitiateLoginURI() string {
	if v := strings.TrimSpace(c.InitiateLoginURI); v != "" {
		return v
	}
	if len(c.RedirectURIs) > 0 {
		if u, err := url.Parse(c.RedirectURIs[0]); err == nil && u.Scheme != "" && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	if len(c.PostLogoutRedirectURIs) > 0 {
		return c.PostLogoutRedirectURIs[0]
	}
	return ""
}

// origin 返回 URL 的 scheme://host（解析失败返回空串）。
func origin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// ConsolesDeployConfig 是两个内置控制台的部署地址。
//
// 用途：初始化页面（/install）与 L1 引导共用同一份地址——页面回显给运维"稍后从哪登录"，
// 引导把同样的值写进 application_client 的回调白名单，因此"页面看到的"与"落库的"必然一致。
// 留空时取内置缺省值（本地开发端口 4001/4002），与历史硬编码值逐字节相同。
type ConsolesDeployConfig struct {
	PlatformAdminWeb ConsoleDeployConfig `yaml:"platformAdminWeb"`
	TenantAdminWeb   ConsoleDeployConfig `yaml:"tenantAdminWeb"`
}

// ValidateConsoles 校验两个内置控制台的部署地址（fail-closed）。
//
// 断言（未配置该控制台时整段跳过，便于 dev 与"只上平台台"的部署）：
//  1. redirectURIs 非空；
//  2. 每条 redirectURI 可解析，且生产环境必须 https；
//  3. 入口地址可解析，且与每条 redirectURI **同源**（跨源会导致登录后 SSO Cookie 落在错域，
//     表现为"跳转成功但没有登录态"，极难排查）；
//  4. 至少一条 redirectURI 以 /auth/callback 结尾（callbackPath 是 /config.json 下发的前端常量；
//     配错的现象是回调 404，比配置错误本身更难定位）。
func (c *Config) ValidateConsoles() error {
	if c == nil {
		return nil
	}
	allowHTTP := c.Server.Env == "dev" || c.Server.Env == ""
	for name, console := range map[string]ConsoleDeployConfig{
		"platformAdminWeb": c.OIDC.Consoles.PlatformAdminWeb,
		"tenantAdminWeb":   c.OIDC.Consoles.TenantAdminWeb,
	} {
		if console.RedirectURIs == nil && console.PostLogoutRedirectURIs == nil && console.InitiateLoginURI == "" {
			continue
		}
		if err := validateOneConsole(name, console, allowHTTP); err != nil {
			return err
		}
	}
	return nil
}

func validateOneConsole(name string, console ConsoleDeployConfig, allowHTTP bool) error {
	if len(console.RedirectURIs) == 0 {
		return fmt.Errorf("pkg/config: oidc.consoles.%s.redirectURIs must not be empty", name)
	}
	entry := console.EffectiveInitiateLoginURI()
	entryOrigin := origin(entry)
	if entryOrigin == "" {
		return fmt.Errorf("pkg/config: oidc.consoles.%s.initiateLoginURI is not a valid absolute URL (got %q)", name, entry)
	}
	if !allowHTTP && !strings.HasPrefix(entryOrigin, "https://") {
		return fmt.Errorf("pkg/config: oidc.consoles.%s.initiateLoginURI must be https in non-dev environment (got %q)", name, entry)
	}
	hasCallback := false
	for _, raw := range console.RedirectURIs {
		ro := origin(raw)
		if ro == "" {
			return fmt.Errorf("pkg/config: oidc.consoles.%s.redirectURIs contains invalid URL %q", name, raw)
		}
		if !allowHTTP && !strings.HasPrefix(ro, "https://") {
			return fmt.Errorf("pkg/config: oidc.consoles.%s.redirectURIs must be https in non-dev environment (got %q)", name, raw)
		}
		if ro != entryOrigin {
			return fmt.Errorf("pkg/config: oidc.consoles.%s.redirectURIs %q is not same-origin with initiateLoginURI %q", name, raw, entry)
		}
		if strings.HasSuffix(strings.TrimSuffix(raw, "/"), "/auth/callback") {
			hasCallback = true
		}
	}
	if !hasCallback {
		return fmt.Errorf("pkg/config: oidc.consoles.%s.redirectURIs must contain a /auth/callback entry (got %v)", name, console.RedirectURIs)
	}
	return nil
}

type OIDC struct {
	Issuer           string `yaml:"issuer"`
	FrontendLoginURL string `yaml:"frontendLoginURL"`
	// Consoles 是内置控制台的部署地址（见 ConsolesDeployConfig）。
	Consoles     ConsolesDeployConfig `yaml:"consoles"`
	CookieDomain string               `yaml:"cookieDomain"`
	// CookieSecure 控制 SSO 会话 cookie 的 Secure 标志。生产环境（HTTPS）必须为 true。
	CookieSecure bool `yaml:"cookieSecure"`
	// CookieSameSite 控制 SSO 会话 cookie 的 SameSite 属性，取值 lax/strict/none。
	// 默认 lax；跨站（不同站点间 SSO）场景需 none（且 CookieSecure 必须为 true）。
	CookieSameSite        string `yaml:"cookieSameSite"`
	SigningKeyID          string `yaml:"signingKeyID"`
	SigningPrivateKeyPath string `yaml:"signingPrivateKeyPath"`
	SigningPrivateKeyPEM  string `yaml:"signingPrivateKeyPEM"`
	// Keys 是签名密钥列表（最小多 key）。配置后优先于上面三个单 key 字段；
	// 单 key 字段保留是为了零破坏迁移（等价于 Keys 只有一项且 Active=true）。
	Keys            []SigningKeyConfig `yaml:"keys"`
	EncryptionKey   string             `yaml:"encryptionKey"`
	EncryptionKeyID string             `yaml:"encryptionKeyID"`
	AllowInsecure   bool               `yaml:"allowInsecure"`
	AuthRequestTTL  int                `yaml:"authRequestTTL"`
	AuthCodeTTL     int                `yaml:"authCodeTTL"`
	SpentCodeTTL    int                `yaml:"spentCodeTTL"`
	SessionTTL      int                `yaml:"sessionTTL"`
	// EnableSSOSessionValidation 控制业务应用（RP）是否在每次请求时校验
	// 用户的 SSO 中心会话活性（HasActiveSession）。开启后"一处登出、处处登出"
	// 在请求粒度即时生效；要求业务应用与 auth 共享同一认证 Redis。
	EnableSSOSessionValidation bool `yaml:"enableSSOSessionValidation"`
	// HostBindingKillSwitch 是「D 流量 kill-switch」（v3 §5.4 B7）：仅对**受影响的 D 专用实例**
	// 摘除 D 流量并返 503，**不关闭 resolver、不回退公共 gateway、不跳过 Host/pin/路径/issuer 检查**
	// （全局跳过 resolver 会顺带关掉 D 路径隔离，不是安全回滚）。经核验的旧 issuer 只读验签流量
	// 与 D 登录流量分开控制，不受本开关影响。
	// **默认 false = 常开**（Host 解析恒挂载）；env `OIDC_HOST_BINDING_KILL_SWITCH=true` 时摘 D 流量。
	HostBindingKillSwitch bool `yaml:"hostBindingKillSwitch"`
	// PinnedTenant 是 D 专用实例绑定的租户 id（v3 §5.4 B7）；空表示公共/中央实例。
	// D 专用实例必填、缺 pin 拒绝启动；公共 gateway 应为空。也可用 env IAM_PINNED_TENANT 覆盖。
	PinnedTenant string `yaml:"pinnedTenant"`
	// DedicatedD 标记本进程是 D 专用实例（PinnedTenant 必填）。也可用 env IAM_DEDICATED_D 覆盖。
	DedicatedD bool `yaml:"dedicatedD"`
	// EnforceAppAccess 控制是否启用「应用准入门禁」（user_application）：
	// 登录期（CompleteLogin/SelectTenant/静默登录）与令牌签发兜底（personPrivateClaims）
	// 都会按判定式 application.Usable 校验，失败 fail-closed。
	// **默认 false**：本能力分三步上线（铺数据 → 观察 → 开门禁），关闭时 user_application
	// 照常写入但读取点不生效，行为等价于现状（AC-13）；回滚只需改回 false（秒级）。
	// 长期残留开关属技术债，仅作上线期临时手段。
	EnforceAppAccess bool `yaml:"enforceAppAccess"`
	// ResourceProfileEnabled 是 MCP 资源委托授权（resource_delegated profile）总开关。
	// **默认 false**：关闭时 /oidc 上资源 profile 的授权/换码/撤销/内省路由与同意动作停止
	// （带 resource 的授权请求与同意入口返回拒绝，不回落旧 OIDC 签发），旧 OIDC 行为不变；
	// issuer 级元数据能力（RFC 9207 等）不随本开关撤回。数据保留，重新开启即恢复。
	ResourceProfileEnabled bool `yaml:"resourceProfileEnabled"`
	// ResourceConsentAllowedOrigins 是资源同意入口 /oauth/resource/consent 额外允许的跨源
	// Origin 白名单（完整 origin，如 https://admin.example.com）。留空 = 仅允许同源；
	// 同意入口不继承 /oidc/* 的动态回显 CORS。
	ResourceConsentAllowedOrigins []string `yaml:"resourceConsentAllowedOrigins"`
	// BackChannelLogoutPath 是本应用挂载 back-channel logout 接收端的基础路径
	// （默认 /oidc/bc-logout）。
	BackChannelLogoutPath string `yaml:"backChannelLogoutPath"`
	// JWKSURL 是 RP 侧（含内置应用）获取 OP 公钥的**显式端点**（末段为 keys/jwks
	// 或以 .json 结尾）。留空时按 issuer 解析：标准 discovery 的 jwks_uri →
	// `{issuer}/keys` → `{issuer}/.well-known/jwks.json`（本仓 OP 发布在 `{issuer}/keys`）；
	// gateway 单体部署下由 auth 注入进程内 key set，完全不产生网络调用。
	JWKSURL string `yaml:"jwksURL"`
	// Audiences 是本应用接受的 aud 白名单（按应用声明，不硬编码 client_id）。
	// 留空表示不校验 aud（如 auth 的 /v1/auth/*：它服务的是多个内置控制台客户端）。
	// 注意是 per-app 的：gateway 聚合某应用时，gateway 配置也须为该应用声明同样的白名单。
	Audiences []string `yaml:"audiences"`
	// ExternalExchange 是外部主体换取入口(POST /v1/auth/external/exchange)签发 token 的签名参数：
	// 调用方(RP，如 om)用 sdk/rp.NewVerifier 验签时以其自身配置的 issuer/audience 为准，
	// 因此本端签发必须与之一致——audience 由 RP 提供、在本端此处配置，禁止硬编码。
	ExternalExchange ExternalExchangeConfig `yaml:"externalExchange"`
	// CORSAllowOrigins 是 /oidc/* 协议端点允许的跨域来源白名单（完整 origin，如
	// "https://login.example.com"）。/oidc/* 需读写 SSO 会话 cookie（iam_sso_session），
	// golib v1.36.2 起 CORS 默认不再下发 Access-Control-Allow-Credentials，故这里显式
	// 开启凭证并回显白名单内 Origin；**跨站部署**（cookieSameSite=none）必须配置，
	// 否则浏览器不会携带该 cookie。留空时按「动态回显请求 Origin」处理：兼容同站部署，
	// 同时不破坏跨站场景（等价于允许任意来源带凭证，适合内网/单租户；公网多租户建议显式配置）。
	CORSAllowOrigins []string `yaml:"corsAllowOrigins"`
}

// EffectiveSigningKeys 返回生效的签名密钥列表：
// 配置了 keys 时用它；否则把单 key 三元组归一为"只有一项且 active"的列表。
func (o OIDC) EffectiveSigningKeys() []SigningKeyConfig {
	if len(o.Keys) > 0 {
		out := make([]SigningKeyConfig, len(o.Keys))
		copy(out, o.Keys)
		return out
	}
	if o.SigningPrivateKeyPath == "" && o.SigningPrivateKeyPEM == "" {
		return nil
	}
	return []SigningKeyConfig{{
		Kid:            o.SigningKeyID,
		PrivateKeyPath: o.SigningPrivateKeyPath,
		PrivateKeyPEM:  o.SigningPrivateKeyPEM,
		Active:         true,
	}}
}

// ActiveSigningKey 返回 active 密钥；未配置或没有 active 时返回 nil。
func (o OIDC) ActiveSigningKey() *SigningKeyConfig {
	keys := o.EffectiveSigningKeys()
	for i := range keys {
		if keys[i].Active {
			return &keys[i]
		}
	}
	return nil
}

func (o OIDC) SSOCookieDomain() string {
	return o.CookieDomain
}

// CookieSameSiteMode 把配置字符串转换为 http.SameSite；未配置或非法值默认 Lax。
func (o OIDC) CookieSameSiteMode() http.SameSite {
	switch strings.ToLower(o.CookieSameSite) {
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteLaxMode
	}
}

type JWT struct {
	SignKey string `yaml:"signKey"`
}

type Server struct {
	Name string `yaml:"name"` // 服务名称
	Port string `yaml:"port"` // 服务端口
	Env  string `yaml:"env"`  // 环境变量
	// TrustedProxies 是可信反向代理的 CIDR 列表（如 ["10.0.0.0/8"]）。
	// 配置后 gin 仅从这些代理透传的 X-Forwarded-For 取客户端 IP；
	// 未配置时默认不信任任何代理（直接使用 RemoteAddr），
	// 防止客户端伪造 X-Forwarded-For 绕过按 IP 维度的限流/登录锁定。
	TrustedProxies []string `yaml:"trustedProxies"`
}

// DBConfig 数据库启动行为配置。
type DBConfig struct {
	// AutoMigrate 是否在启动时基于 GORM AutoMigrate 自动创建/同步数据表（幂等）。
	//
	// 注意：**没有对应的 seed 开关**。启动期只建表、不写任何数据——内置数据由初始化页面
	// （POST /install/initialize → pkg/seed.Bootstrap）一次性写入，且写入后永久自锁。
	// 关闭 AutoMigrate 时表结构需由部署方自行准备，否则 /install/status 会报 schemaReady=false。
	AutoMigrate bool `yaml:"auto_migrate"`
}

type Client struct {
	HTTPBingo *ghttp.Client `yaml:"httpbingo"`
}
