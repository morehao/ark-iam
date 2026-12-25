// Package oauthas 是 MCP 用户委托授权（resource_delegated profile）的协议适配器。
//
// 它基于 authelia.com/provider/oauth2 v0.4.8 装配 authorization_code / refresh_token /
// revocation / PKCE / introspection 处理器，只负责资源 profile 的授权码、刷新、撤销与
// 令牌签发；issuer 身份、发现元数据与 JWKS 由 apps/auth/core/oauthissuer 门面统一持有，
// 本包不发布独立 issuer / discovery / JWKS。
//
// 数据所有权：
//   - 协议状态表 iam_oauth_auth_code / iam_oauth_access_token / iam_oauth_refresh_token
//     由本包 store 独占写；
//   - iam_oauth_grant / iam_oauth_grant_request 同意与授权版本由本包在同意/换码事务内写
//     （T8/T12 管理服务可复用相同的表与 Adapter.RevokeGrantTokens 协议态清理）；
//   - iam_oauth_cimd_client 客户端元数据缓存由 apps/auth/core/oauthclient 共享解析层写。
package oauthas

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"authelia.com/provider/jose"
	o "authelia.com/provider/oauth2"
	"authelia.com/provider/oauth2/compose"
	h "authelia.com/provider/oauth2/handler/oauth2"
	"authelia.com/provider/oauth2/token/jwt"

	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	// DefaultAccessTokenTTL 是资源 access token 的默认有效期，也是硬上限（≤900s）。
	DefaultAccessTokenTTL = 900 * time.Second
	// DefaultRefreshTokenTTL 是 refresh token 的默认有效期（30 天）。
	DefaultRefreshTokenTTL = 30 * 24 * time.Hour
	// DefaultAuthorizeCodeTTL 是授权码有效期。
	DefaultAuthorizeCodeTTL = 10 * time.Minute
	// DefaultConsentTokenTTL 是一次性同意令牌有效期（5 分钟，沿用 V1）。
	DefaultConsentTokenTTL = 5 * time.Minute
	// DefaultAuthRequestTTL 是待同意授权事务在 Redis 中的有效期。
	DefaultAuthRequestTTL = 10 * time.Minute

	// consentPath 是独立同意入口路径（不进入发现元数据、不继承 /oidc 的宽 CORS）。
	consentPath = "/oauth/resource/consent"
)

// Config 是资源授权适配器的装配配置。
type Config struct {
	// Enabled 是资源 profile 开关。关闭时不装配 Authelia provider：本适配器的
	// Authorize/Token/Revoke/Introspect/Consent 一律拒绝，且不影响既有 OIDC。
	Enabled bool

	// Issuer 是平台 issuer（与既有 OIDC 相同，如 https://iam.example.com/oidc）。
	Issuer string
	// SigningKey 是复用既有 OIDC 签名密钥环的 active RSA 私钥（同一 /oidc/keys 发布其公钥）。
	SigningKey *rsa.PrivateKey
	// SigningKeyID 是该密钥在 JWKS 中的 kid（与既有 OIDC 一致；空则回退 "default"）。
	SigningKeyID string
	// GlobalSecret 是 opaque code / refresh token 的 HMAC 密钥（多副本必须一致）。
	// 为空时从 SigningKey 确定性派生（相同密钥 / issuer / kid 的副本得到同一值）。
	GlobalSecret []byte

	// DB 覆盖默认 iam 库；nil 时使用 dbclient.IamDB(ctx)。
	DB *gorm.DB
	// Redis 覆盖默认 Redis 客户端；nil 时使用 dbclient.RedisCli。
	// 启用资源 profile 时必须可用（同意令牌与 PKCE challenge 复用检测依赖共享 Redis）。
	Redis *redis.Client

	// AccessTokenTTL 资源 access token 有效期（默认 900s，超过 900s 会被钳制）。
	AccessTokenTTL time.Duration
	// RefreshTokenTTL refresh token 有效期（默认 30 天）。
	RefreshTokenTTL time.Duration
	// AuthorizeCodeTTL 授权码有效期（默认 10 分钟）。
	AuthorizeCodeTTL time.Duration
	// ConsentTokenTTL 一次性 consentToken 有效期（默认 5 分钟）。
	ConsentTokenTTL time.Duration
	// AuthRequestTTL 待同意授权事务在 Redis 的有效期（默认 10 分钟）。
	AuthRequestTTL time.Duration

	// SessionResolver 解析浏览器请求的登录会话（必须已验证 SSO cookie，并由服务端选定
	// 使用租户 / 租户成员）。nil 时使用 SSOSessionResolver：校验 pkg/sso 会话 cookie，
	// 并通过 TenantSelector（默认单成员租户自动选定；多租户返回 ErrTenantSelectionRequired）。
	SessionResolver SessionResolver
	// TenantSelector 是默认 SSOSessionResolver 使用的服务端租户选择器。
	// 多租户真实登录态由 T12/T13 注入「已选租户」来源；绝不接受客户端 tenant 参数定身份。
	TenantSelector TenantSelector

	// ConsentAllowedOrigins 是同意入口额外允许的跨源 Origin 白名单（完整 origin，如
	// https://admin.example.com）。同源始终允许；不配置时只允许同源。
	ConsentAllowedOrigins []string
	// ConsentURL 覆盖同意页 URL（默认从 Issuer 的 origin + 挂载前缀派生）。
	ConsentURL string
	// LoginURL 可选：Authorize 发现无登录会话时跳转的登录页地址（带 return_to 参数）。
	// 为空时以 RFC 9207 错误响应 login_required 结束（登录接线由 T12/T13 负责）。
	LoginURL string

	// CIMD 覆盖共享 CIMD 解析器配置；nil 时使用默认（公网 HTTPS + SSRF 防护 + DB 缓存）。
	CIMD *oauthclient.Config

	// Now 时钟（测试注入），默认 time.Now。
	Now func() time.Time
}

// Adapter 是资源委托授权适配器，持有 Authelia provider 与全部路由支撑接口。
type Adapter struct {
	cfg        Config
	enabled    bool
	issuer     string
	now        func() time.Time
	accessTTL  time.Duration
	refreshTTL time.Duration
	codeTTL    time.Duration
	consentTTL time.Duration
	authTTL    time.Duration

	signingKey *rsa.PrivateKey
	signingID  string
	provider   o.Provider
	oauthCfg   *o.Config
	store      *dbStore

	hmacStrategy   *h.HMACCoreStrategy
	jwtStrategy    *jwt.DefaultStrategy
	jwtProfileCore *h.JWTProfileCoreStrategy

	db    *gorm.DB
	redis *redis.Client

	cimd            *oauthclient.Resolver
	sessionResolver SessionResolver
	consentURL      string
	loginURL        string
	allowedOrigins  []string
}

var _ = (*Adapter)(nil)

// Enabled 报告资源 profile 是否启用。
func (a *Adapter) Enabled() bool { return a != nil && a.enabled }

// Issuer 返回平台 issuer（未启用时也可能是配置值）。
func (a *Adapter) Issuer() string {
	if a == nil {
		return ""
	}
	return a.issuer
}

// ConsentAllowedOrigins 返回同意入口额外允许的跨源 Origin 白名单副本。
func (a *Adapter) ConsentAllowedOrigins() []string {
	if a == nil {
		return nil
	}
	return append([]string(nil), a.allowedOrigins...)
}

// NewAdapter 装配资源授权适配器。Enabled=false 时允许其余配置为空并返回未启用适配器；
// Enabled=true 时校验 issuer / 签名密钥 / Redis（缺失即返回错误，fail-closed）。
func NewAdapter(cfg Config) (*Adapter, error) {
	a := &Adapter{cfg: cfg, enabled: cfg.Enabled, now: cfg.Now}
	if a.now == nil {
		a.now = time.Now
	}
	a.issuer = strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	a.accessTTL = cfg.AccessTokenTTL
	a.refreshTTL = cfg.RefreshTokenTTL
	a.codeTTL = cfg.AuthorizeCodeTTL
	a.consentTTL = cfg.ConsentTokenTTL
	a.authTTL = cfg.AuthRequestTTL
	if a.accessTTL <= 0 || a.accessTTL > DefaultAccessTokenTTL {
		a.accessTTL = DefaultAccessTokenTTL
	}
	if a.refreshTTL <= 0 {
		a.refreshTTL = DefaultRefreshTokenTTL
	}
	if a.codeTTL <= 0 {
		a.codeTTL = DefaultAuthorizeCodeTTL
	}
	if a.consentTTL <= 0 {
		a.consentTTL = DefaultConsentTokenTTL
	}
	if a.authTTL <= 0 {
		a.authTTL = DefaultAuthRequestTTL
	}
	a.allowedOrigins = normalizeOrigins(cfg.ConsentAllowedOrigins)
	a.loginURL = strings.TrimSpace(cfg.LoginURL)

	if !cfg.Enabled {
		return a, nil
	}

	if a.issuer == "" {
		return nil, errors.New("oauthas: issuer is required when resource profile is enabled")
	}
	issuerURL, err := url.Parse(a.issuer)
	if err != nil || issuerURL.Scheme == "" || issuerURL.Host == "" {
		return nil, fmt.Errorf("oauthas: invalid issuer %q", a.issuer)
	}
	if cfg.SigningKey == nil {
		return nil, errors.New("oauthas: signing key is required when resource profile is enabled")
	}
	if cfg.SigningKey.Size() < 256 {
		return nil, errors.New("oauthas: signing key must be RSA >= 2048 bits")
	}
	a.signingKey = cfg.SigningKey
	a.signingID = strings.TrimSpace(cfg.SigningKeyID)
	if a.signingID == "" {
		a.signingID = "default"
	}

	a.db = cfg.DB
	a.redis = cfg.Redis
	if a.redis == nil {
		a.redis = dbclient.RedisCli
	}
	if a.redis == nil {
		return nil, errors.New("oauthas: redis client is required when resource profile is enabled")
	}

	// 同意页 URL：默认从 issuer 的 origin + 去掉 /oidc 后的挂载前缀派生。
	a.consentURL = strings.TrimSpace(cfg.ConsentURL)
	if a.consentURL == "" {
		a.consentURL = deriveConsentURL(issuerURL)
	}

	secret := cfg.GlobalSecret
	if len(secret) == 0 {
		secret = deriveGlobalSecret(a.issuer, a.signingID, cfg.SigningKey)
	}
	if len(secret) < 32 {
		return nil, errors.New("oauthas: global secret must be at least 32 bytes")
	}

	cimdCfg := oauthclient.Config{}
	if cfg.CIMD != nil {
		cimdCfg = *cfg.CIMD
	}
	if cimdCfg.DB == nil {
		cimdCfg.DB = cfg.DB
	}
	if cimdCfg.Now == nil {
		cimdCfg.Now = a.now
	}
	a.cimd = oauthclient.NewResolver(cimdCfg)

	a.sessionResolver = cfg.SessionResolver
	if a.sessionResolver == nil {
		a.sessionResolver = NewSSOSessionResolver(a.issuer, cfg.TenantSelector)
	}

	joseKey := jose.JSONWebKey{
		Key:       cfg.SigningKey,
		KeyID:     a.signingID,
		Algorithm: string(jose.RS256),
		Use:       jwt.JSONWebTokenUseSignature,
	}
	jwtIssuer, err := jwt.NewDefaultIssuer(joseKey)
	if err != nil {
		return nil, fmt.Errorf("oauthas: build issuer key: %w", err)
	}

	ocfg := &o.Config{
		Issuer:                         a.issuer,
		GlobalSecret:                   secret,
		EnforceJWTProfileAccessTokens:  true,
		EnforcePKCE:                    true,
		EnablePKCEPlainChallengeMethod: false,
		JWTScopeClaimKey:               jwt.JWTScopeFieldString,
		RefreshTokenScopes:             []string{"offline_access"},
		AccessTokenLifespan:            a.accessTTL,
		RefreshTokenLifespan:           a.refreshTTL,
		AuthorizeCodeLifespan:          a.codeTTL,
		EndpointURLs: o.EndpointURLs{
			Authorization: a.issuer + "/authorize",
			Token:         a.issuer + "/oauth/token",
			JWKS:          a.issuer + "/keys",
			Revocation:    a.issuer + "/revoke",
			Introspection: a.issuer + "/oauth/introspect",
		},
		// 资源 profile 客户端（预注册 / CIMD）的授权错误一律作为 OAuth 响应回传；
		// 重定向地址已在进入协议引擎前按严格规则（含 loopback 仅资源 profile）校验。
		AuthorizeErrorRedirectPolicy: trustValidatedClientRedirectPolicy{},
	}
	a.oauthCfg = ocfg

	jwtStrategy := &jwt.DefaultStrategy{Config: ocfg, Issuer: jwtIssuer}
	ocfg.JWTStrategy = jwtStrategy
	a.jwtStrategy = jwtStrategy

	hmacStrategy := compose.NewOAuth2HMACStrategy(ocfg)
	a.hmacStrategy = hmacStrategy
	jwtProfileCore := compose.NewOAuth2JWTStrategy(jwtStrategy, hmacStrategy, ocfg)
	a.jwtProfileCore = jwtProfileCore

	a.store = newDBStore(a)

	provider := compose.Compose(
		ocfg,
		a.store,
		&compose.CommonStrategy{
			CoreStrategy: jwtProfileCore,
			Strategy:     jwtStrategy,
		},
		compose.OAuth2AuthorizeExplicitFactory,
		compose.OAuth2RefreshTokenGrantFactory,
		compose.OAuth2PKCEFactory,
		compose.OAuth2TokenRevocationFactory,
		compose.OAuth2TokenIntrospectionFactory,
	)
	a.provider = provider
	return a, nil
}

// trustValidatedClientRedirectPolicy 信任已由本适配器严格校验 redirect_uri 的客户端
// （含 CIMD：其 redirect_uris 已在信任域内解析并逐条校验）。未通过校验的 redirect
// 不会构造 AuthorizeRequest 交给 WriteAuthorizeError，因此不会开放重定向。
type trustValidatedClientRedirectPolicy struct{}

func (trustValidatedClientRedirectPolicy) TrustAuthorizeErrorRedirectURI(_ context.Context, _ o.AuthorizeRequester, _ error) bool {
	return true
}

func deriveConsentURL(issuer *url.URL) string {
	u := *issuer
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/oidc") + consentPath
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func deriveGlobalSecret(issuer, kid string, key *rsa.PrivateKey) []byte {
	// 仅当部署方未显式提供 GlobalSecret 时使用：由签名私钥 + issuer + kid 确定性派生，
	// 使共享同一签名密钥的多个副本得到一致的 HMAC 密钥；不落盘、不外泄。
	h := sha256.New()
	h.Write([]byte("ark-iam/oauthas/global-secret/v1\x00"))
	h.Write([]byte(issuer + "\x00" + kid + "\x00"))
	if key != nil {
		h.Write(key.D.Bytes())
	}
	sum := h.Sum(nil)
	out := make([]byte, 32)
	copy(out, sum)
	return out
}

func normalizeOrigins(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		o := strings.TrimRight(strings.TrimSpace(raw), "/")
		if o == "" {
			continue
		}
		u, err := url.Parse(o)
		if err != nil || u.Scheme == "" || u.Host == "" || u.Path != "" {
			continue
		}
		key := strings.ToLower(u.Scheme + "://" + u.Host)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out
}

// randomToken 生成高熵 URL-safe 随机串。
func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// baseDB 返回不携带 storage 事务的 *gorm.DB。
func (a *Adapter) baseDB(ctx context.Context) *gorm.DB {
	if a.db != nil {
		return a.db.WithContext(ctx)
	}
	return dbclient.IamDB(ctx)
}
