package appassembly

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
)

// TestAuthMiddlewareForGroupMultiIssuerVerifiesRequestIssuer 回归：authMiddlewareForGroup 必须注入
// VerifierBuilder，使多 issuer 下按请求 issuer（Host binding）动态构造验签器。
//
// 缺失 builder 时（历史 bug）：WithRequestIssuerAudience 解析出的 D issuer 拿不到 builder，回退到
// "平台 issuer 静态验签器"校验 D token → bad issuer → D 域 /v1/* 全 401（D 域登录后死循环）。
// 本用例：静态 issuer=平台、请求 issuer=D，用 D issuer 签的 token 打受保护路由，期望 200。
func TestAuthMiddlewareForGroupMultiIssuerVerifiesRequestIssuer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newOIDCAuthTestDB(t) // 注册 iam 库（setOIDCContext 会做 legacy 用户查找，需表存在）
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	const (
		staticIssuer  = "https://iam.example.com/oidc"      // 平台/中央 issuer
		requestIssuer = "https://tenant-a.example.com/oidc" // D 域请求 issuer（binding 解析结果）
		audience      = "tenant_console"
	)
	app := &App{
		keySource: testKeySource(&key.PublicKey),
		cfg:       Config{VerifierBuilder: rpBuilder},
	}
	conf := &pkgconfig.Config{}
	conf.OIDC.Issuer = staticIssuer // 静态平台 issuer：若无 builder，D token 会因 iss≠静态被拒
	conf.OIDC.EnableSSOSessionValidation = false

	mws := app.authMiddlewareForGroup(conf, audience)

	r := gin.New()
	// 模拟 HostResolveMiddleware 写入 resolveFromContext（请求 issuer = D 域）
	r.Use(func(c *gin.Context) {
		c.Set(resolveKey, &resolveResult{Issuer: requestIssuer, Audience: audience})
		c.Next()
	})
	r.Use(mws...)
	r.GET("/v1/test", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	tok := signTestToken(t, key, jwt.MapClaims{
		"sub":       "person:1",
		"user_id":   "user-1",
		"tenant_id": "1",
		"aud":       audience,
		"iss":       requestIssuer,
		"exp":       time.Now().Add(time.Hour).Unix(),
		"iat":       time.Now().Unix(),
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/test", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code,
		"多 issuer：D issuer 签发的 token 应被按请求 issuer 构造的验签器接受，got %d body=%s", w.Code, w.Body.String())
}

// TestAuthMiddlewareForGroupPlatformBindingDoesNotOverrideAudience 锁定 e2e 暴露的回归：
// dev 代理 changeOrigin 把 Host 改写成 issuer 域（:8100）→ platform kind binding 的 audience 是
// platform_admin_web；租户组（audience=tenant_admin_web）不能照搬 binding 的 audience，否则
// tenant_admin_web 令牌被判 bad audience（租户控制台 /v1/tenant/* 全 401 → 登录死循环）。
func TestAuthMiddlewareForGroupPlatformBindingDoesNotOverrideAudience(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newOIDCAuthTestDB(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	const (
		staticIssuer = "https://iam.example.com/oidc"
		audience     = "tenant_admin_web" // 租户组的 audience
	)
	app := &App{keySource: testKeySource(&key.PublicKey), cfg: Config{VerifierBuilder: rpBuilder}}
	conf := &pkgconfig.Config{}
	conf.OIDC.Issuer = staticIssuer
	conf.OIDC.EnableSSOSessionValidation = false
	mws := app.authMiddlewareForGroup(conf, audience)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		// 模拟 changeOrigin：Host=8100 的 platform binding（audience=platform_admin_web）
		c.Set(resolveKey, &resolveResult{Issuer: staticIssuer, Audience: "platform_admin_web", Kind: model.ConsoleBindingKindPlatform})
		c.Next()
	})
	r.Use(mws...)
	r.GET("/v1/test", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	tok := signTestToken(t, key, jwt.MapClaims{
		"sub":       "person:1",
		"user_id":   "user-1",
		"tenant_id": "1",
		"aud":       audience,
		"iss":       staticIssuer,
		"exp":       time.Now().Add(time.Hour).Unix(),
		"iat":       time.Now().Unix(),
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/test", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code,
		"platform binding 不得覆盖租户组 audience: got %d body=%s", w.Code, w.Body.String())
}
