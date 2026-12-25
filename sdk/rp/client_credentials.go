package rp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ClientCredentialsConfig 是 M2M（client_credentials）服务账号凭据配置。
//
// 用途：目录 API、introspect、external/exchange 等需要"服务账号自身身份"的调用。
// 服务账号令牌由 OP 签发，token_profile=resource_client_credentials（Identity.IsMachine
// 由已验证 profile 推导）；token_usage 不再是判据。
//
// 客户端认证二选一：
//   - client_secret：填 ClientSecret，token 请求走 HTTP Basic（client_secret_basic）；
//   - private_key_jwt：填 PrivateKeyPEM + KeyID + SigningAlgorithm，token 请求发送
//     client_assertion_type + client_assertion（不发送 client_secret）。
type ClientCredentialsConfig struct {
	// TokenURL 是 OP 的 token 端点（如 http://iam:8081/oidc/oauth/token）。
	TokenURL string
	// ClientID 是服务账号的 OAuth client_id（sa_<iam_user.id>）；不要复用前端 PKCE 客户端。
	ClientID string
	// ClientSecret 是 client_secret 凭据的明文（client_secret 认证模式）。
	// 与 PrivateKeyPEM 二选一。
	ClientSecret string
	// PrivateKeyPEM 是 private_key_jwt 断言签名私钥的 PEM（RSA 或 P-256 EC）。
	// 与 ClientSecret 二选一；填了它即进入断言模式。
	PrivateKeyPEM string
	// KeyID 是凭据 ID（credential.id），作为 client_assertion 的 JWT 头 kid。
	KeyID string
	// SigningAlgorithm 是断言签名算法：RS256（RSA 私钥）或 ES256（P-256 EC 私钥）。
	SigningAlgorithm string
	// Scopes 是请求的 scope（可选；目录 API 需 directory.read）。
	Scopes []string
	// Resource 是 RFC 8707 resource 参数（**必填**）：必须是已登记的 iam_api_resource
	// audience，决定令牌 aud。留空在 NewTokenClient 构造时即报错（不再留到请求时）。
	Resource string
}

// TokenClient 是 client_credentials 令牌的自动续期客户端。
//
// 续期策略与主流客户端一致：距 exp 不足 60s 即视为过期并换新，
// 避免边界时刻 401。
type TokenClient struct {
	cfg        ClientCredentialsConfig
	httpClient *http.Client

	// assertionKey / assertionMethod 是 private_key_jwt 模式的签名材料（构造时解析校验）。
	assertionKey    any
	assertionMethod jwt.SigningMethod

	mu          sync.Mutex
	accessToken string
	expiresAt   time.Time
	now         func() time.Time
}

// tokenExpiryLeeway 是 M2M 令牌的提前续期窗口。
const tokenExpiryLeeway = 60 * time.Second

// NewTokenClient 构造 M2M 令牌客户端。
//
// 构造时 fast-fail：TokenURL、ClientID、Resource 必填；认证配置必须且只能是
// ClientSecret 或 private_key_jwt 断言模式之一（PrivateKeyPEM + KeyID + SigningAlgorithm），
// 断言模式的私钥与算法不匹配也在此报错。
func NewTokenClient(cfg ClientCredentialsConfig, hc *http.Client) (*TokenClient, error) {
	if strings.TrimSpace(cfg.TokenURL) == "" || strings.TrimSpace(cfg.ClientID) == "" {
		return nil, errors.New("rp: token client requires tokenURL and clientID")
	}
	if strings.TrimSpace(cfg.Resource) == "" {
		return nil, errors.New("rp: token client requires resource")
	}
	assertionMode := cfg.PrivateKeyPEM != "" || cfg.KeyID != "" || cfg.SigningAlgorithm != ""
	if cfg.ClientSecret != "" && assertionMode {
		return nil, errors.New("rp: clientSecret and private_key_jwt config are mutually exclusive")
	}
	if cfg.ClientSecret == "" && cfg.PrivateKeyPEM == "" {
		return nil, errors.New("rp: token client requires clientSecret or privateKeyPEM")
	}
	tc := &TokenClient{cfg: cfg, httpClient: hc, now: time.Now}
	if cfg.PrivateKeyPEM != "" {
		if strings.TrimSpace(cfg.KeyID) == "" {
			return nil, errors.New("rp: private_key_jwt requires keyID")
		}
		if strings.TrimSpace(cfg.SigningAlgorithm) == "" {
			return nil, errors.New("rp: private_key_jwt requires signingAlgorithm")
		}
		key, method, err := parseClientAssertionKey(cfg.PrivateKeyPEM, cfg.SigningAlgorithm)
		if err != nil {
			return nil, err
		}
		tc.assertionKey = key
		tc.assertionMethod = method
	}
	if hc == nil {
		hc = &http.Client{Timeout: DefaultHTTPTimeout}
	}
	tc.httpClient = hc
	return tc, nil
}

// Token 返回可用令牌，必要时自动续期。
func (c *TokenClient) Token(ctx context.Context) (string, error) {
	if c == nil {
		return "", errors.New("rp: nil token client")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accessToken != "" && c.now().Add(tokenExpiryLeeway).Before(c.expiresAt) {
		return c.accessToken, nil
	}
	token, expiresIn, err := c.fetch(ctx)
	if err != nil {
		return "", err
	}
	c.accessToken = token
	c.expiresAt = c.now().Add(expiresIn)
	return token, nil
}

// Invalidate 丢弃缓存令牌（调用方收到 401 时可主动失效后重取）。
func (c *TokenClient) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.accessToken = ""
	c.expiresAt = time.Time{}
	c.mu.Unlock()
}

func (c *TokenClient) fetch(ctx context.Context) (string, time.Duration, error) {
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	if len(c.cfg.Scopes) > 0 {
		form.Set("scope", strings.Join(c.cfg.Scopes, " "))
	}
	form.Set("resource", c.cfg.Resource)
	if c.cfg.ClientSecret == "" {
		assertion, err := c.newClientAssertion()
		if err != nil {
			return "", 0, err
		}
		form.Set("client_id", c.cfg.ClientID)
		form.Set("client_assertion_type", ClientAssertionTypeJWTBearer)
		form.Set("client_assertion", assertion)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.cfg.ClientSecret != "" {
		// 与 introspect / revoke 客户端一致：传原始凭证。SetBasicAuth 内部按 RFC 7617 处理编码，
		// 若在此再 QueryEscape 会被 OP 侧再 Unescape 一次，含 + / = % 或空格的密钥即被双重转义而失配。
		req.SetBasicAuth(c.cfg.ClientID, c.cfg.ClientSecret)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("rp: token endpoint returned %d: %s", resp.StatusCode, truncate(string(body), 256))
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", 0, fmt.Errorf("rp: decode token response: %w", err)
	}
	if payload.AccessToken == "" {
		return "", 0, errors.New("rp: token response has no access_token")
	}
	ttl := time.Duration(payload.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return payload.AccessToken, ttl, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
