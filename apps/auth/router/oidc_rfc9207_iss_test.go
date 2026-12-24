package router

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"gorm.io/gorm"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroidc"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// RFC 9207（授权响应 iss）回归：T1 启用 op.Config.AuthorizationResponseIssParameterSupported 后，
// 既有 OIDC 路径的成功/错误授权响应由 zitadel/oidc 原生生成 iss，并沿用请求上下文中的 issuer
// （平台 Host = 静态平台 issuer；自定义域 Host 经 hostresolve 写入 oidcctx = 该域 issuer）。
// 本文件只覆盖既有 OIDC Discovery；RFC 8414 路由与两份发现文档的一致性由 T6 门面负责。

const (
	issTestPlatformIssuer = "https://iam.platform.test/oidc"
	issTestPlatformHost   = "iam.platform.test"
	issTestDomainIssuer   = "https://login.acme.test/oidc"
	issTestDomainHost     = "login.acme.test"

	issTestPlatformClient   = "iss_platform_client"
	issTestDomainClient     = "iss_domain_client"
	issTestPlatformRedirect = "https://client.example.com/callback"
	issTestDomainRedirect   = "https://login.acme.test/callback"
)

type oidcIssEnv struct {
	t      *testing.T
	db     *gorm.DB
	engine *gin.Engine
	ctr    *ctroidc.OIDCCtr
}

func newOIDCIssEnv(t *testing.T) *oidcIssEnv {
	return newOIDCIssEnvWithOptions(t, IssuerOptions{})
}

func newOIDCIssEnvWithOptions(t *testing.T, opts IssuerOptions) *oidcIssEnv {
	t.Helper()

	oldConf := appconfig.Conf
	t.Cleanup(func() { appconfig.Conf = oldConf })

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	appconfig.Conf = &pkgconfig.Config{
		Server: pkgconfig.Server{Env: "dev"},
		OIDC: pkgconfig.OIDC{
			Issuer:        issTestPlatformIssuer,
			AllowInsecure: true,
			Keys:          []pkgconfig.SigningKeyConfig{{PrivateKeyPEM: string(keyPEM), Active: true}},
		},
	}

	db := testutil.SetupSQLite(t, &model.ApplicationClientEntity{})
	seedIssClient(t, db, "client-iss-platform", issTestPlatformClient, issTestPlatformIssuer, issTestPlatformRedirect)
	seedIssClient(t, db, "client-iss-domain", issTestDomainClient, issTestDomainIssuer, issTestDomainRedirect)
	dbGetter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }

	oldRedis := dbclient.RedisCli
	mr := miniredis.RunT(t)
	cli := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	dbclient.RedisCli = cli
	t.Cleanup(func() {
		dbclient.RedisCli = oldRedis
		_ = cli.Close()
	})

	ctr, stop := ctroidc.NewOIDCCtr(dbGetter)
	t.Cleanup(stop)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// 模拟 pkg/appassembly 的 HostResolveMiddleware：按请求 Host 解析 issuer 并写入 oidcctx，
	// 供 customIssuerFromRequest 在 OP 协议栈内取到每请求 issuer。
	issuerByHost := map[string]string{
		issTestPlatformHost: issTestPlatformIssuer,
		issTestDomainHost:   issTestDomainIssuer,
	}
	engine.Use(func(ctx *gin.Context) {
		if issuer, ok := issuerByHost[ctx.Request.Host]; ok {
			ctx.Request = ctx.Request.WithContext(oidcctx.WithIssuer(ctx.Request.Context(), issuer))
		}
		ctx.Next()
	})
	InitOIDCWithOptions(engine.Group("/"), ctr, opts)

	return &oidcIssEnv{t: t, db: db, engine: engine, ctr: ctr}
}

func seedIssClient(t *testing.T, db *gorm.DB, id, code, issuer, redirectURI string) {
	t.Helper()
	require.NoError(t, db.Create(&model.ApplicationClientEntity{
		BaseEntity:              gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		AppID:                   "app-" + id,
		Code:                    code,
		Issuer:                  issuer,
		Name:                    "rfc9207-" + id,
		RedirectURIs:            model.RedirectURIList{redirectURI},
		PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
		GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodBasic,
		AllowedOrigins:          model.AllowedOriginList{},
		RequirePKCE:             model.ClientPKCEPolicyDisable,
		DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID},
		Status:                  model.ApplicationClientStatusEnable,
	}).Error)
}

func (e *oidcIssEnv) get(rawURL string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, rawURL, nil)
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

// requireFound 断言请求得到 302，并返回解析后的 Location。
func (e *oidcIssEnv) requireFound(rawURL string) *url.URL {
	e.t.Helper()
	w := e.get(rawURL)
	require.Equal(e.t, http.StatusFound, w.Code, w.Body.String())
	loc := w.Header().Get("Location")
	require.NotEmpty(e.t, loc)
	u, err := url.Parse(loc)
	require.NoError(e.t, err)
	return u
}

// finishedAuthRequest 直接构造一条已认证完成的授权请求（等价登录成功后落库的协议态），
// 用于驱动真实 OP 的成功授权回调，而不重复登录页流程。
func (e *oidcIssEnv) finishedAuthRequest(issuer, clientID, redirectURI, state string) string {
	e.t.Helper()
	ctx := op.ContextWithIssuer(context.Background(), issuer)
	authReq, err := e.ctr.Provider().Storage.CreateAuthRequest(ctx, &oidc.AuthRequest{
		ClientID:     clientID,
		RedirectURI:  redirectURI,
		Scopes:       []string{oidc.ScopeOpenID},
		ResponseType: oidc.ResponseTypeCode,
		ResponseMode: oidc.ResponseModeQuery,
		State:        state,
	}, "")
	require.NoError(e.t, err)
	require.NoError(e.t, e.ctr.Provider().Storage.CompleteAuthRequest(ctx, authReq.GetID(), "person:iss", time.Now(), []string{"pwd"}, "", "", true))
	return authReq.GetID()
}

// TestOIDCDiscoveryAdvertisesRFC9207PerRequestIssuer 验证既有 OIDC Discovery：
//   - 如实声明 authorization_response_iss_parameter_supported=true；
//   - issuer 与各端点由请求 Host 解析出的 issuer 生成（自定义域仍为各自 issuer）。
func TestOIDCDiscoveryAdvertisesRFC9207PerRequestIssuer(t *testing.T) {
	env := newOIDCIssEnv(t)

	cases := []struct {
		name   string
		host   string
		issuer string
	}{
		{name: "platform host", host: issTestPlatformHost, issuer: issTestPlatformIssuer},
		{name: "custom domain host", host: issTestDomainHost, issuer: issTestDomainIssuer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := env.get("http://" + tc.host + "/oidc/.well-known/openid-configuration")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())

			var doc oidc.DiscoveryConfiguration
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &doc))
			require.Equal(t, tc.issuer, doc.Issuer)
			require.True(t, doc.AuthorizationResponseIssParameterSupported,
				"discovery 必须声明 authorization_response_iss_parameter_supported=true")
			require.Equal(t, tc.issuer+"/authorize", doc.AuthorizationEndpoint)
			require.Equal(t, tc.issuer+"/oauth/token", doc.TokenEndpoint)
			require.Equal(t, tc.issuer+"/oauth/introspect", doc.IntrospectionEndpoint)
			require.Equal(t, tc.issuer+"/userinfo", doc.UserinfoEndpoint)
			require.Equal(t, tc.issuer+"/revoke", doc.RevocationEndpoint)
			require.Equal(t, tc.issuer+"/end_session", doc.EndSessionEndpoint)
			require.Equal(t, tc.issuer+"/keys", doc.JwksURI)
		})
	}
}

// TestOIDCAuthorizeResponsesCarryRequestIssuer 验证真实 provider 的旧 OIDC 授权响应：
//   - 成功（授权码回调）302 Location 带 code/state 与 iss；
//   - 错误（授权请求校验失败，如 prompt=none login）302 Location 带 error/state 与 iss；
//   - 平台 Host 用平台 issuer，自定义域 Host 用该域 issuer。
func TestOIDCAuthorizeResponsesCarryRequestIssuer(t *testing.T) {
	env := newOIDCIssEnv(t)

	cases := []struct {
		name     string
		host     string
		issuer   string
		clientID string
		redirect string
	}{
		{name: "platform issuer", host: issTestPlatformHost, issuer: issTestPlatformIssuer, clientID: issTestPlatformClient, redirect: issTestPlatformRedirect},
		{name: "custom domain issuer", host: issTestDomainHost, issuer: issTestDomainIssuer, clientID: issTestDomainClient, redirect: issTestDomainRedirect},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/success code response", func(t *testing.T) {
			id := env.finishedAuthRequest(tc.issuer, tc.clientID, tc.redirect, "state-ok")
			u := env.requireFound("http://" + tc.host + "/oidc/authorize/callback?id=" + url.QueryEscape(id))
			require.Equal(t, tc.redirect, u.Scheme+"://"+u.Host+u.Path)
			q := u.Query()
			require.NotEmpty(t, q.Get("code"))
			require.Equal(t, "state-ok", q.Get("state"))
			require.Equal(t, tc.issuer, q.Get("iss"))
		})

		t.Run(tc.name+"/error response", func(t *testing.T) {
			q := url.Values{
				"client_id":     {tc.clientID},
				"redirect_uri":  {tc.redirect},
				"response_type": {string(oidc.ResponseTypeCode)},
				"scope":         {oidc.ScopeOpenID},
				"state":         {"state-err"},
				// prompt=none 必须单独出现；与 login 组合会在重定向校验前被判 invalid_request。
				"prompt": {oidc.PromptNone + " " + oidc.PromptLogin},
			}
			u := env.requireFound("http://" + tc.host + "/oidc/authorize?" + q.Encode())
			require.Equal(t, tc.redirect, u.Scheme+"://"+u.Host+u.Path)
			got := u.Query()
			require.Equal(t, string(oidc.InvalidRequest), got.Get("error"))
			require.Equal(t, "state-err", got.Get("state"))
			require.Equal(t, tc.issuer, got.Get("iss"))
		})
	}
}

// TestOIDCAuthorizeUnregisteredRedirectURINotReflected 记录 RFC 9207 的边界：
// redirect_uri 未注册时库按规范标记为 redirect-disabled，返回 400 且不跳转（不回显未验证回调），
// 因此不存在带 iss 的授权响应；带 iss 的错误响应覆盖见上面的授权错误用例。
func TestOIDCAuthorizeUnregisteredRedirectURINotReflected(t *testing.T) {
	env := newOIDCIssEnv(t)
	q := url.Values{
		"client_id":     {issTestPlatformClient},
		"redirect_uri":  {"https://evil.example/callback"},
		"response_type": {string(oidc.ResponseTypeCode)},
		"scope":         {oidc.ScopeOpenID},
		"state":         {"state-bad"},
	}
	w := env.get("http://" + issTestPlatformHost + "/oidc/authorize?" + q.Encode())
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Empty(t, w.Header().Get("Location"), "未注册 redirect_uri 不得被重定向")
}
