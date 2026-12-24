package svcoidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"gorm.io/gorm"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/zitadel/oidc/v3/pkg/op"
	"golang.org/x/text/language"
)

const (
	// defaultIssuerPort 未配置 issuer 时推导本地 OP 地址使用的端口。
	defaultIssuerPort = "8099"
)

type OIDCProvider struct {
	Provider *op.Provider
	Storage  *oidcop.OIDCStorage
	issuer   string
}

// isDevEnv 判断当前环境是否为开发环境（dev/空）。
// 密钥 fail-closed 规则仅对非 dev 环境生效：生产必须显式配置签名/加密密钥。
func isDevEnv() bool {
	if appconfig.Conf == nil {
		return true
	}
	return appconfig.Conf.Server.Env == "" || appconfig.Conf.Server.Env == "dev"
}

// isSupportedRSAPrivateKeyBlock 判断 PEM 块是否为受支持的 RSA 私钥编码：
// PKCS#1（"RSA PRIVATE KEY"）或 PKCS#8（"PRIVATE KEY"）。两者后续均由
// ParsePKCS8PrivateKey 优先解析、ParsePKCS1PrivateKey 兜底，与 RP 侧
// pkg/oidckit 的宽容解析保持一致。
func isSupportedRSAPrivateKeyBlock(blockType string) bool {
	return blockType == "RSA PRIVATE KEY" || blockType == "PRIVATE KEY"
}

// LoadedSigningKeys 是一次加载结果：当前 active 私钥 + 需对外发布的全部公钥。
type LoadedSigningKeys struct {
	// ActiveKey / ActiveKeyID 为当前签发用密钥（恰好一个）。
	ActiveKey   *rsa.PrivateKey
	ActiveKeyID string
	// Published 是需经 /oidc/keys 发布的全部公钥（kid → 公钥），含过渡期旧 key。
	Published map[string]*rsa.PublicKey
}

// loadSigningKeys 加载**全部**配置的签名密钥（最小多 key）。
//
// 配置来源：`oidc.keys` 列表（kid + privateKeyPath/PEM + active）；未配置列表时
// 回退到单 key 三元组（等价于只有一项且 active），保证零破坏迁移。
//
// 规则：
//   - 列表内 kid 必须唯一且非空（空 kid 由公钥派生 thumbprint 补齐），
//     否则"换 key 忘改 kid"会让校验方按 kid 取到错误公钥；
//   - 恰好一个 active；0 个或多个都视为配置错误（fail-closed，不猜测）；
//   - 非 dev 环境缺 key 一律 fail-closed，不自动生成（避免重启导致 token 全量失效）。
func loadSigningKeys() (*LoadedSigningKeys, error) {
	if appconfig.Conf == nil {
		privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		kid := DeriveKeyID(&privateKey.PublicKey)
		return &LoadedSigningKeys{
			ActiveKey:   privateKey,
			ActiveKeyID: kid,
			Published:   map[string]*rsa.PublicKey{kid: &privateKey.PublicKey},
		}, nil
	}
	return loadSigningKeysFromConfig(&appconfig.Conf.OIDC)
}

func loadSigningKeysFromConfig(cfg *config.OIDC) (*LoadedSigningKeys, error) {
	configured := cfg.EffectiveSigningKeys()
	if len(configured) == 0 {
		if !isDevEnv() {
			return nil, fmt.Errorf("oidc signing key not configured (set oidc.keys or signingPrivateKeyPath/signingPrivateKeyPEM)")
		}
		privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		kid := DeriveKeyID(&privateKey.PublicKey)
		return &LoadedSigningKeys{
			ActiveKey:   privateKey,
			ActiveKeyID: kid,
			Published:   map[string]*rsa.PublicKey{kid: &privateKey.PublicKey},
		}, nil
	}
	result := &LoadedSigningKeys{Published: make(map[string]*rsa.PublicKey, len(configured))}
	for i := range configured {
		item := configured[i]
		privateKey, err := loadSingleSigningKey(cfg, &item, i)
		if err != nil {
			return nil, err
		}
		kid := item.Kid
		if kid == "" {
			kid = DeriveKeyID(&privateKey.PublicKey)
		}
		if _, dup := result.Published[kid]; dup {
			return nil, fmt.Errorf("oidc.keys[%d]: duplicate kid %q (kid 必须唯一，否则验签方会取到错误公钥)", i, kid)
		}
		result.Published[kid] = &privateKey.PublicKey
		if item.Active {
			if result.ActiveKey != nil {
				return nil, fmt.Errorf("oidc.keys: multiple active keys (kid %q and %q)", result.ActiveKeyID, kid)
			}
			result.ActiveKey = privateKey
			result.ActiveKeyID = kid
		}
	}
	if result.ActiveKey == nil {
		return nil, fmt.Errorf("oidc.keys: no active signing key (exactly one entry must set active: true)")
	}
	return result, nil
}

// loadSingleSigningKey 解析单个 key 条目；keyIndex 仅用于报错定位。
func loadSingleSigningKey(cfg *config.OIDC, item *config.SigningKeyConfig, keyIndex int) (*rsa.PrivateKey, error) {
	switch {
	case item.PrivateKeyPEM != "":
		return parseRSAPrivateKeyPEM([]byte(item.PrivateKeyPEM), fmt.Sprintf("oidc.keys[%d].privateKeyPEM", keyIndex))
	case item.PrivateKeyPath != "":
		pemData, err := os.ReadFile(item.PrivateKeyPath)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, err
			}
			// H4：非 dev 环境显式配置了路径但文件缺失时 fail-closed——
			// 自动生成新密钥会静默更换 kid，导致所有已签发 token 失效且各 RP 公钥失同步。
			if !isDevEnv() {
				return nil, fmt.Errorf("signing private key file not found: %s (refusing to auto-generate in non-dev)", item.PrivateKeyPath)
			}
			privateKey, genErr := rsa.GenerateKey(rand.Reader, 2048)
			if genErr != nil {
				return nil, fmt.Errorf("failed to generate signing key: %w", genErr)
			}
			encoded := pem.EncodeToMemory(&pem.Block{
				Type:  "RSA PRIVATE KEY",
				Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
			})
			if keyDir := filepath.Dir(item.PrivateKeyPath); keyDir != "." {
				if mkErr := os.MkdirAll(keyDir, 0755); mkErr != nil {
					return nil, fmt.Errorf("failed to create key directory: %w", mkErr)
				}
			}
			if wErr := os.WriteFile(item.PrivateKeyPath, encoded, 0600); wErr != nil {
				return nil, fmt.Errorf("failed to write signing key: %w", wErr)
			}
			return privateKey, nil
		}
		return parseRSAPrivateKeyPEM(pemData, item.PrivateKeyPath)
	default:
		return nil, fmt.Errorf("oidc.keys[%d]: neither privateKeyPath nor privateKeyPEM set", keyIndex)
	}
}

// parseRSAPrivateKeyPEM 宽容解析 RSA 私钥 PEM（PKCS#8 优先、PKCS#1 兜底）。
func parseRSAPrivateKeyPEM(pemData []byte, source string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemData)
	if block == nil || !isSupportedRSAPrivateKeyBlock(block.Type) {
		return nil, fmt.Errorf("invalid RSA private key PEM: %s", source)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		parsed, err = x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("failed to parse RSA private key: %w", err)
		}
	}
	rsaKey, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("key is not RSA: %T", parsed)
	}
	return rsaKey, nil
}

// DeriveKeyID 由公钥派生稳定的 kid（RFC 7638 JWK thumbprint 风格，base64url(sha256(n || e))）。
// 供"未显式配置 kid"时使用，避免换 key 忘改 kid。
func DeriveKeyID(pub *rsa.PublicKey) string {
	if pub == nil {
		return ""
	}
	sum := sha256.Sum256(pub.N.Bytes())
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

func loadEncryptionKey() ([32]byte, string, error) {
	if appconfig.Conf == nil {
		return sha256.Sum256([]byte("test-key-32-bytes-for-oidc-encrp")), "enc-key-1", nil
	}
	cfg := &appconfig.Conf.OIDC
	encKeyStr := cfg.EncryptionKey
	encKeyID := cfg.EncryptionKeyID
	if encKeyID == "" {
		encKeyID = "enc-key-1"
	}
	// H4：非 dev 环境必须显式配置 encryptionKey；
	// 缺省测试密钥是公开常量，生产使用等于 auth code 可被伪造。
	if encKeyStr == "" {
		if !isDevEnv() {
			return [32]byte{}, "", fmt.Errorf("oidc encryptionKey not configured (required in non-dev)")
		}
		encKeyStr = "test-key-32-bytes-for-oidc-encrp"
	}
	return sha256.Sum256([]byte(encKeyStr)), encKeyID, nil
}

// protocolStateTTLOptions 将应用配置的协议态 TTL 转为 oidcop 选项；未配置时使用 oidcop 默认值。
func protocolStateTTLOptions() []oidcop.ProtocolStateOption {
	if appconfig.Conf == nil {
		return nil
	}
	var opts []oidcop.ProtocolStateOption
	if v := appconfig.Conf.OIDC.AuthRequestTTL; v > 0 {
		opts = append(opts, oidcop.WithAuthRequestTTL(time.Duration(v)*time.Second))
	}
	if v := appconfig.Conf.OIDC.AuthCodeTTL; v > 0 {
		opts = append(opts, oidcop.WithAuthCodeTTL(time.Duration(v)*time.Second))
	}
	if v := appconfig.Conf.OIDC.SpentCodeTTL; v > 0 {
		opts = append(opts, oidcop.WithSpentCodeTTL(time.Duration(v)*time.Second))
	}
	return opts
}

// resolveIssuer 从应用配置解析 OP issuer；未配置时按本地端口推导（缺省 8099）。
func resolveIssuer() string {
	if appconfig.Conf == nil {
		return fmt.Sprintf("http://localhost:%s/oidc", defaultIssuerPort)
	}
	if issuer := appconfig.Conf.OIDC.Issuer; issuer != "" {
		return issuer
	}
	port := appconfig.Conf.Server.Port
	if port == "" {
		port = defaultIssuerPort
	}
	return fmt.Sprintf("http://localhost:%s/oidc", port)
}

// customIssuerFromRequest 返回一个按请求解析 issuer 的 op IssuerFromRequest（多 issuer）：
// 优先取入口 Host 解析中间件写入 request ctx 的 pkg/oidcctx 值（每个 D Host 各自 issuer）；
// 未命中（平台中央 / 未启用 binding 解析）回退静态 issuer。这样 op.IssuerFromContext 在
// /oidc/* 协议栈内（authorize/token/refresh/end_session）得到的是**请求 Host 的 issuer**，
// 使 (issuer, code) client 查询、授权码 issuer 命名空间、会话 issuer 等真正按 Host 生效。
// 见 docs/design/system-design.md §2.4 / pkg/appassembly/hostresolve.go。
func customIssuerFromRequest(staticIssuer string) func(bool) (op.IssuerFromRequest, error) {
	return func(_ bool) (op.IssuerFromRequest, error) {
		return func(r *http.Request) string {
			if v, ok := oidcctx.IssuerFromContext(r.Context()); ok && v != "" {
				return v
			}
			return staticIssuer
		}, nil
	}
}

// SetupOIDCProvider 按应用配置自装配 OP provider：issuer 解析、签名/加密密钥、
// 协议态 storage 与 op.Provider。
func SetupOIDCProvider() (*OIDCProvider, error) {
	return SetupOIDCProviderWithDB(nil)
}

// SetupOIDCProviderWithDB 同 SetupOIDCProvider，但注入数据访问器（可嵌入 IAM 库用；nil 回退全局）。
func SetupOIDCProviderWithDB(db func(ctx context.Context) *gorm.DB) (*OIDCProvider, error) {
	return setupOIDCProvider(db)
}

// SetupOIDCProviderWithDBAndOptions 同 SetupOIDCProviderWithDB，并透传额外的 PersistentStore
// 选项（如 oidcop.WithCIMDResolver，仅测试注入测试 CA / 回环 CIMD 解析器用）。生产装配
// 不需要传：NewPersistentStore 会自动构造默认的共享 CIMD 解析器（信任域/缓存/SSRF）。
func SetupOIDCProviderWithDBAndOptions(db func(ctx context.Context) *gorm.DB, extra ...oidcop.PersistentStoreOption) (*OIDCProvider, error) {
	return setupOIDCProvider(db, extra...)
}

func setupOIDCProvider(db func(ctx context.Context) *gorm.DB, extra ...oidcop.PersistentStoreOption) (*OIDCProvider, error) {
	issuer := resolveIssuer()
	keys, err := loadSigningKeys()
	if err != nil {
		return nil, fmt.Errorf("failed to load OIDC signing key: %w", err)
	}

	psOpts := []oidcop.PersistentStoreOption{
		oidcop.WithDB(db),
		oidcop.WithIssuer(issuer),
		// 应用准入门禁（默认关）：配置项 oidc.enforceAppAccess 三步上线的第三阶段才打开
		oidcop.WithAppAccessEnforcement(appconfig.Conf != nil && appconfig.Conf.OIDC.EnforceAppAccess),
	}
	psOpts = append(psOpts, extra...)
	storage := oidcop.NewOIDCStorage(
		oidcop.NewRedisProtocolStateStore(protocolStateTTLOptions()...),
		oidcop.NewPersistentStore(psOpts...),
		keys.ActiveKey, keys.ActiveKeyID, keys.Published,
	)

	encKey, encKeyID, err := loadEncryptionKey()
	if err != nil {
		return nil, fmt.Errorf("failed to load OIDC encryption key: %w", err)
	}

	// DefaultLogoutRedirectURI 用共享协议常量 oidcop.PathLoggedOut：oidcop 判定「OP 返回的
	// RedirectURI 是否属默认登出路径」与本处 op.Config 共用同一份，禁止两处各写字面量。
	opConfig := &op.Config{
		CryptoKey:                         encKey,
		CryptoKeyId:                       encKeyID,
		DefaultLogoutRedirectURI:          oidcop.PathLoggedOut,
		CodeMethodS256:                    true,
		AuthMethodPost:                    true,
		GrantTypeRefreshToken:             true,
		BackChannelLogoutSupported:        true,
		BackChannelLogoutSessionSupported: true,
		// RFC 9207：由 zitadel/oidc 在成功/错误授权响应中生成 iss，并在现有 OIDC Discovery
		// 声明 authorization_response_iss_parameter_supported=true。iss 取请求上下文 issuer
		// （customIssuerFromRequest：oidcctx 的 Host issuer 优先，否则静态 issuer），禁止手写。
		AuthorizationResponseIssParameterSupported: true,
		SupportedUILocales:                         []language.Tag{language.Chinese, language.English},
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	opts := []op.Option{
		op.WithCustomAuthEndpoint(op.NewEndpoint("authorize")),
		op.WithLogger(logger.WithGroup("op")),
	}
	allowInsecure := false
	if appconfig.Conf != nil {
		allowInsecure = appconfig.Conf.OIDC.AllowInsecure || appconfig.Conf.Server.Env == "dev"
	}
	if allowInsecure {
		opts = append(opts, op.WithAllowInsecure())
	}

	provider, err := op.NewProvider(opConfig, storage, customIssuerFromRequest(issuer), opts...)
	if err != nil {
		return nil, err
	}

	return &OIDCProvider{
		Provider: provider,
		Storage:  storage,
		issuer:   issuer,
	}, nil
}

// SigningKey 返回 OP 的签名私钥与 keyID（供 back-channel logout 发送器使用）。
func (p *OIDCProvider) SigningKey(ctx context.Context) (*rsa.PrivateKey, string, error) {
	if p == nil || p.Storage == nil {
		return nil, "", fmt.Errorf("oidc provider storage not initialized")
	}
	signingKey, err := p.Storage.SigningKey(ctx)
	if err != nil {
		return nil, "", err
	}
	privKey, ok := signingKey.Key().(*rsa.PrivateKey)
	if !ok {
		return nil, "", fmt.Errorf("oidc signing key is not RSA private key: %T", signingKey.Key())
	}
	return privKey, signingKey.ID(), nil
}

// Issuer 返回本进程解析出的静态 OP issuer（供已迁入 middleware 的令牌端点 handler 回退）。
func (p *OIDCProvider) Issuer() string {
	if p == nil {
		return ""
	}
	return p.issuer
}

// StartLogoutWorker 启动 back-channel logout 发送器（异步消费登出队列，发送 logout_token）。
func (p *OIDCProvider) StartLogoutWorker(ctx context.Context) (func(), error) {
	privKey, keyID, err := p.SigningKey(ctx)
	if err != nil {
		return nil, err
	}
	worker := oidcop.NewLogoutWorker(privKey, keyID, p.issuer)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}, nil
}

// PublicKey 返回 OP 签名公钥，供业务路由鉴权中间件校验本 OP 签发的 token。
func (p *OIDCProvider) PublicKey() (*rsa.PublicKey, error) {
	privKey, _, err := p.SigningKey(context.Background())
	if err != nil {
		return nil, err
	}
	return &privKey.PublicKey, nil
}

func (p *OIDCProvider) BuildAuthCallbackURL(ctx context.Context, authRequestID string) string {
	// 多 issuer：authorize/callback 必须落在**请求 Host 的 issuer**，而不是进程静态 issuer。
	// 先前强制 op.ContextWithIssuer(ctx, p.issuer) 会把 continueURL 固定到中央域；D 域登录完成后
	// 回调在中央域执行，请求 issuer=中央，反查 D 的 client 报 "client not found"（运行态实测 bug）。
	// 优先取入口 Host 中间件写入 oidcctx 的请求 issuer；未命中（平台中央/未启用 binding）回退静态 issuer。
	issuer := p.issuer
	if v, ok := oidcctx.IssuerFromContext(ctx); ok && v != "" {
		issuer = v
	}
	return op.AuthCallbackURL(p.Provider)(op.ContextWithIssuer(ctx, issuer), authRequestID)
}

// RedirectURIVerifier 返回基于 provider 客户端注册的回调地址校验器，
// 供静默登录中间件在 prompt=none 失败跳回 redirect_uri 前校验其确为该 client 注册的回调地址（L1）。
// provider 或其存储不可用（如单元测试中的空 provider）时返回 nil，跳过校验保持兼容。
func (p *OIDCProvider) RedirectURIVerifier() func(ctx context.Context, clientID, redirectURI string) bool {
	if p == nil || p.Storage == nil {
		return nil
	}
	storage := p.Storage
	return func(ctx context.Context, clientID, redirectURI string) bool {
		if clientID == "" || redirectURI == "" {
			return false
		}
		// 多 issuer：(issuer, code) 才唯一。本校验发生在 provider 的 IssuerFromRequest 拦截器
		// 之前（prompt=none 由中间件短路），必须按请求 issuer 显式补齐 op ctx：
		// oidcctx 的 Host issuer 优先，未命中回落静态 issuer；否则会按空 issuer 跨域匹配
		// 同名 client（自定义域 prompt=none 可能借平台 client 的 redirect_uri 跳转）。
		issuer := p.issuer
		if v, ok := oidcctx.IssuerFromContext(ctx); ok && v != "" {
			issuer = v
		}
		ctx = op.ContextWithIssuer(ctx, issuer)
		// 本校验发生在「租户确定之前」的授权请求入口：必须显式声明「全租户」作用域，
		// 跨租户可见性不能来自缺失作用域。
		client, err := storage.GetClientByClientID(dbclient.CrossTenantContext(ctx), clientID)
		if err != nil {
			return false
		}
		for _, u := range client.RedirectURIs() {
			if u == redirectURI {
				return true
			}
		}
		return false
	}
}
