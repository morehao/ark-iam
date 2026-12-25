package router

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroidc"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/contract"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/sso"
)

// T13 资源 profile 路由接线测试：真实 OIDC provider + 真实 oauthas.Adapter（T7）+ SQLite/miniredis
// + registerRouter 装配（含 InitOIDCWithOptions 与 InitOAuthConsent），覆盖：
//   - resourceProfileEnabled 开/关语义（关：带 resource 不落旧路径、旧 OIDC 仍正常、同意动作 404）；
//   - 资源 authorize 参数错误直接 302 error+state+iss（openid+resource / 空/多/重复 resource）；
//   - 完整 authorize → consent → code → token → refresh → introspect → revoke 路由；
//   - D 专用实例（dedicatedD=true 或 pinnedTenant 非空）不使用平台快照/RFC8414/资源 profile（R10）；
//   - 平台旧 OIDC 路径与受 T1/T6 保护的 metadata/iss 行为不回归。

const (
	tpIssuer          = "https://iam.platform.test/oidc"
	tpHost            = "iam.platform.test"
	tpClientCode      = "mcp_profile_client"
	tpClientSecret    = "mcp-profile-client-secret-0123456789"
	tpRedirectURI     = "https://client.example.test/callback"
	tpResource        = "https://orders.example.test/mcp"
	tpScopeCode       = "orders:read"
	tpOtherResource   = "https://reports.example.test/mcp"
	tpDedicatedHost   = "login.acme.test"
	tpDedicatedIssuer = "https://" + tpDedicatedHost + "/oidc"
)

type profileEnvOptions struct {
	ResourceEnabled bool
	DedicatedD      bool
	PinnedTenant    string
	Issuer          string
	Host            string
	// FrontendLoginURL 非空时写入 OIDC.FrontendLoginURL（资源同意页 URL = 去尾斜杠 + /consent）；
	// 为空时 T7 默认派生 API URL（非浏览器/测试 fallback）。
	FrontendLoginURL string
	// ConsentAllowedOrigins 写入 OIDC.ResourceConsentAllowedOrigins（同意入口跨源白名单）。
	ConsentAllowedOrigins []string
}

type profileEnv struct {
	t      *testing.T
	engine *gin.Engine
	db     *gorm.DB
	ctr    *ctroidc.OIDCCtr

	issuer string
	host   string

	tenantID string
	personID string
	memberID string
	appID    string

	clientID     string
	clientSecret string
	redirectURI  string
	resource     string
	scopeCode    string
}

func tpPKCEPair() (verifier, challenge string) {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func newProfileEnv(t *testing.T, opt profileEnvOptions) *profileEnv {
	t.Helper()
	if opt.Issuer == "" {
		opt.Issuer = tpIssuer
	}
	if opt.Host == "" {
		opt.Host = tpHost
	}

	oldConf := appconfig.Conf
	t.Cleanup(func() { appconfig.Conf = oldConf })

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	appconfig.Conf = &pkgconfig.Config{
		Server: pkgconfig.Server{Env: "dev"},
		OIDC: pkgconfig.OIDC{
			Issuer:                        opt.Issuer,
			AllowInsecure:                 true,
			ResourceProfileEnabled:        opt.ResourceEnabled,
			FrontendLoginURL:              opt.FrontendLoginURL,
			ResourceConsentAllowedOrigins: opt.ConsentAllowedOrigins,
			Keys:                          []pkgconfig.SigningKeyConfig{{PrivateKeyPEM: string(keyPEM), Active: true}},
		},
	}

	oldRedis := dbclient.RedisCli
	mr := miniredis.RunT(t)
	cli := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	dbclient.RedisCli = cli
	t.Cleanup(func() {
		dbclient.RedisCli = oldRedis
		_ = cli.Close()
	})

	db := testutil.SetupSQLite(t, model.AllEntities()...)
	db.Logger = logger.Default.LogMode(logger.Silent)
	require.NoError(t, model.EnsurePartialUniqueIndexes(db))
	dbGetter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }

	e := &profileEnv{
		t: t, db: db, issuer: opt.Issuer, host: opt.Host,
		clientID: tpClientCode, clientSecret: tpClientSecret, redirectURI: tpRedirectURI,
		resource: tpResource, scopeCode: tpScopeCode,
	}
	e.seedFixtures()

	ctr, stop := ctroidc.NewOIDCCtr(dbGetter)
	t.Cleanup(stop)
	e.ctr = ctr

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// 模拟 hostresolve：按请求 Host 写 oidcctx（与 pkg/appassembly.HostResolveMiddleware 同契约）。
	engine.Use(func(ctx *gin.Context) {
		if ctx.Request.Host == opt.Host {
			ctx.Request = ctx.Request.WithContext(oidcctx.WithIssuer(ctx.Request.Context(), opt.Issuer))
		}
		ctx.Next()
	})
	registerRouter(engine.Group("/v1/auth"), engine.Group(""), dbGetter, ctr, Options{
		CoreAuth:     true,
		DedicatedD:   opt.DedicatedD,
		PinnedTenant: opt.PinnedTenant,
	})
	e.engine = engine
	return e
}

func (e *profileEnv) seedFixtures() {
	t := e.t
	db := e.db
	now := time.Now().UTC()

	tenant := &model.TenantEntity{Code: "tenant_profile", Name: "Profile Tenant", Status: model.TenantStatusActive}
	require.NoError(t, db.Create(tenant).Error)
	e.tenantID = tenant.ID

	person := &model.PersonEntity{Username: model.StrPtr("profile-alice"), Name: "Alice", Status: model.PersonStatusActive}
	require.NoError(t, db.Create(person).Error)
	e.personID = person.ID

	member := &model.UserEntity{TenantID: tenant.ID, PersonID: person.ID, UserType: model.UserTypeMember, Name: "Alice", Status: model.UserStatusActive, JoinedAt: &now}
	require.NoError(t, db.Create(member).Error)
	e.memberID = member.ID

	app := &model.ApplicationEntity{
		Code: "mcp_profile_app", Name: "MCP Profile App", Status: model.AppStatusEnable,
		OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: tenant.ID,
		Source: model.AppSourceThirdParty, RoleTemplate: model.RoleTemplateItemList{},
	}
	require.NoError(t, db.Create(app).Error)
	e.appID = app.ID

	require.NoError(t, db.Create(&model.TenantApplicationEntity{TenantID: tenant.ID, AppID: app.ID, Status: model.TenantApplicationStatusEnable}).Error)
	require.NoError(t, db.Create(&model.UserApplicationEntity{
		TenantID: tenant.ID, UserID: member.ID, AppID: app.ID,
		Status: model.UserApplicationStatusEnable, Source: model.UserApplicationSourceManual,
	}).Error)

	res := &model.APIResourceEntity{
		AppID: app.ID, Audience: e.resource, Name: "Orders MCP", Status: model.APIResourceStatusEnable,
		ResourceKind: model.APIResourceKindMCP, OwnerTenantID: tenant.ID, Description: "Orders resource",
		VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	require.NoError(t, db.Create(res).Error)

	scope := &model.APIResourceScopeEntity{
		TenantID: tenant.ID, ResourceID: res.ID, Code: e.scopeCode,
		Name: "Read orders", Description: "read orders", Status: model.APIResourceScopeStatusEnable,
	}
	require.NoError(t, db.Create(scope).Error)

	client := &model.ApplicationClientEntity{
		TenantID:                   tenant.ID,
		AppID:                      app.ID,
		Code:                       e.clientID,
		Issuer:                     e.issuer,
		Name:                       "MCP Profile Client",
		RedirectURIs:               model.RedirectURIList{e.redirectURI},
		PostLogoutRedirectURIs:     model.PostLogoutRedirectURIList{},
		GrantTypes:                 model.GrantTypeList{model.GrantTypeAuthorizationCode, model.GrantTypeRefreshToken},
		ResponseTypes:              model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod:    model.TokenEndpointAuthMethodPost,
		AllowedOrigins:             model.AllowedOriginList{},
		RequirePKCE:                model.ClientPKCEPolicyDisable,
		AllowResourceAuthorization: model.ClientResourceAuthorizationPolicyEnable,
		DefaultScopes:              model.DefaultScopeList{},
		AccessTokenTTL:             900,
		RefreshTokenTTL:            30 * 24 * 3600,
		Source:                     model.ApplicationClientSourceThirdParty,
		Status:                     model.ApplicationClientStatusEnable,
	}
	require.NoError(t, db.Create(client).Error)
	require.NoError(t, db.Create(&model.ApplicationClientSecretEntity{
		ApplicationClientID: client.ID,
		Name:                "default",
		ValueHash:           credential.HashSecret(e.clientSecret),
	}).Error)
}

func (e *profileEnv) request(method, rawURL string, body io.Reader, contentType string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, rawURL, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

func (e *profileEnv) get(rawURL string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return e.request(http.MethodGet, rawURL, nil, "", cookies...)
}

func (e *profileEnv) postForm(rawURL string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return e.request(http.MethodPost, rawURL, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", cookies...)
}

func (e *profileEnv) postJSON(rawURL string, payload any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	body, err := json.Marshal(payload)
	require.NoError(e.t, err)
	return e.request(http.MethodPost, rawURL, bytes.NewReader(body), "application/json", cookies...)
}

func (e *profileEnv) newSessionCookie() *http.Cookie {
	e.t.Helper()
	store := sso.NewSSOSessionStore()
	ctx := dbclient.CurrentTenantContext(context.Background(), e.tenantID)
	sid, err := store.CreateSession(ctx, e.personID, []string{"pwd"})
	require.NoError(e.t, err)
	return &http.Cookie{Name: sso.SessionCookieName, Value: sid}
}

func (e *profileEnv) resourceAuthorizeQuery(state, verifier string) url.Values {
	if verifier == "" {
		verifier, _ = tpPKCEPair()
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return url.Values{
		"response_type":         {"code"},
		"client_id":             {e.clientID},
		"redirect_uri":          {e.redirectURI},
		"state":                 {state},
		"scope":                 {e.scopeCode + " offline_access"},
		"resource":              {e.resource},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
}

func (e *profileEnv) oldOIDCAuthorizeQuery(state string) url.Values {
	return url.Values{
		"response_type": {"code"},
		"client_id":     {e.clientID},
		"redirect_uri":  {e.redirectURI},
		"state":         {state},
		"scope":         {oidc.ScopeOpenID},
	}
}

// oldAuthorizationCode 走旧 OIDC 成功回调拿到授权码（用于验证资源 profile 接线后旧 OIDC 仍走原 handler）。
func (e *profileEnv) oldAuthorizationCode(state string) string {
	e.t.Helper()
	ctx := op.ContextWithIssuer(context.Background(), e.issuer)
	ar, err := e.ctr.Provider().Storage.CreateAuthRequest(ctx, &oidc.AuthRequest{
		ClientID:     e.clientID,
		RedirectURI:  e.redirectURI,
		Scopes:       []string{oidc.ScopeOpenID},
		ResponseType: oidc.ResponseTypeCode,
		ResponseMode: oidc.ResponseModeQuery,
		State:        state,
	}, "")
	require.NoError(e.t, err)
	require.NoError(e.t, e.ctr.Provider().Storage.CompleteAuthRequest(ctx, ar.GetID(), "person:"+e.personID, time.Now(), []string{"pwd"}, "", "", true))
	w := e.get("http://" + e.host + "/oidc/authorize/callback?id=" + url.QueryEscape(ar.GetID()))
	require.Equal(e.t, http.StatusFound, w.Code, w.Body.String())
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(e.t, err)
	code := loc.Query().Get("code")
	require.NotEmpty(e.t, code)
	return code
}

// approveResourceFlow 完成资源 profile 的 authorize（SSO 会话）→ 同意 API approve → 返回授权码与 PKCE verifier。
func (e *profileEnv) approveResourceFlow(cookie *http.Cookie, state string) (code, verifier string) {
	e.t.Helper()
	verifier, _ = tpPKCEPair()
	w := e.get("http://"+e.host+"/oidc/authorize?"+e.resourceAuthorizeQuery(state, verifier).Encode(), cookie)
	require.Equal(e.t, http.StatusFound, w.Code, w.Body.String())
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(e.t, err)
	consentToken := loc.Query().Get("consent_token")
	require.NotEmpty(e.t, consentToken)
	w = e.postJSON("http://"+e.host+"/oauth/resource/consent", map[string]string{
		"consentToken": consentToken, "decision": "approve",
	}, cookie)
	require.Equal(e.t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		ContinueURL string `json:"continueURL"`
	}
	require.NoError(e.t, json.Unmarshal(w.Body.Bytes(), &resp))
	cont, err := url.Parse(resp.ContinueURL)
	require.NoError(e.t, err)
	code = cont.Query().Get("code")
	require.NotEmpty(e.t, code)
	return code, verifier
}

func decodeProfileTokenClaims(t *testing.T, token string) map[string]any {
	t.Helper()
	_, claims := decodeProfileJWTParts(t, token)
	return claims
}

func decodeProfileJWTParts(t *testing.T, token string) (header, claims map[string]any) {
	t.Helper()
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3, "access token 不是 JWT：%q", token)
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	require.NoError(t, err)
	claimsRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(headerRaw, &header))
	require.NoError(t, json.Unmarshal(claimsRaw, &claims))
	return header, claims
}

// TestResourceProfileSwitchOffRejectsResourceAndKeepsOldOIDC 覆盖开关关闭语义：
//   - 带 resource 的 authorize 不再落旧 OIDC 登录页，而是 adapter 的 404 JSON 拒绝；
//   - 旧 OIDC authorize 仍跳登录，旧 code 换码仍成功（200）；
//   - 同意入口在关闭时拒绝（404）；
//   - 平台元数据（两路径一致 + RFC 9207 声明）不随开关撤回。
func TestResourceProfileSwitchOffRejectsResourceAndKeepsOldOIDC(t *testing.T) {
	env := newProfileEnv(t, profileEnvOptions{ResourceEnabled: false})

	// 带 resource（即使参数合法）：由 adapter.Authorize 的 disabled 分支 404 拒绝，不得落旧 OIDC 流程。
	v, _ := tpPKCEPair()
	q := env.resourceAuthorizeQuery("state-off-resource", v)
	w := env.get("http://" + env.host + "/oidc/authorize?" + q.Encode())
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	var disabled struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &disabled))
	require.Equal(t, "invalid_request", disabled.Error)
	require.Contains(t, disabled.ErrorDescription, "disabled")
	require.Empty(t, w.Header().Get("Location"))

	// 旧 OIDC（不带 resource）：正常跳登录页。
	w = env.get("http://" + env.host + "/oidc/authorize?" + env.oldOIDCAuthorizeQuery("state-old").Encode())
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	loc := w.Header().Get("Location")
	require.Contains(t, loc, "/oidc/sso-login?authRequestID=", "开关关闭不得改变旧 OIDC 登录跳转")

	// 旧 OIDC code 换码：仍由旧 provider 处理成功（200 access_token）。
	code := env.oldAuthorizationCode("state-old-exchange")
	w = env.postForm("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {env.redirectURI},
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tok map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	require.NotEmpty(t, tok["access_token"])
	require.NotEmpty(t, tok["id_token"])

	// 同意入口：开关关闭时停止同意动作（T7 disabled adapter → 404）。
	w = env.get("http://"+env.host+"/oauth/resource/consent?consent_token=any", env.newSessionCookie())
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	w = env.postJSON("http://"+env.host+"/oauth/resource/consent", map[string]string{"consentToken": "any", "decision": "approve"}, env.newSessionCookie())
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// 元数据不随开关撤回：两路径仍同一快照字节，issuer 级能力声明仍在。
	oidcW := env.get("http://" + env.host + "/oidc/.well-known/openid-configuration")
	rfcW := env.get("http://" + env.host + issRFC8414Path)
	require.Equal(t, http.StatusOK, oidcW.Code, oidcW.Body.String())
	require.Equal(t, http.StatusOK, rfcW.Code, rfcW.Body.String())
	require.Equal(t, oidcW.Body.String(), rfcW.Body.String())
	var doc map[string]any
	require.NoError(t, json.Unmarshal(oidcW.Body.Bytes(), &doc))
	require.Equal(t, true, doc["authorization_response_iss_parameter_supported"])
	require.Equal(t, true, doc["client_id_metadata_document_supported"])
	require.Equal(t, env.issuer, doc["issuer"])
}

// TestResourceProfileAuthorizeInvalidResourceRequestsCarryIss 覆盖 T13/T4 V4：
// 平台请求带 resource（任何合法性）直接进资源 profile；openid+resource / 空 / 重复 / 多 resource
// 均直接 302 回已登记 redirect_uri，带 error + state + iss，不跳旧登录页。
func TestResourceProfileAuthorizeInvalidResourceRequestsCarryIss(t *testing.T) {
	env := newProfileEnv(t, profileEnvOptions{ResourceEnabled: true})

	cases := []struct {
		name      string
		mutate    func(q url.Values)
		wantError []string
	}{
		{
			name:      "openid with resource",
			mutate:    func(q url.Values) { q.Set("scope", oidc.ScopeOpenID) },
			wantError: []string{"invalid_request"},
		},
		{
			name:      "empty resource",
			mutate:    func(q url.Values) { q["resource"] = []string{""} },
			wantError: []string{"invalid_target", "invalid_request"},
		},
		{
			name:      "duplicate resource",
			mutate:    func(q url.Values) { q["resource"] = []string{env.resource, env.resource} },
			wantError: []string{"invalid_target", "invalid_request"},
		},
		{
			name:      "multiple resources",
			mutate:    func(q url.Values) { q["resource"] = []string{env.resource, tpOtherResource} },
			wantError: []string{"invalid_target", "invalid_request"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, _ := tpPKCEPair()
			q := env.resourceAuthorizeQuery("state-invalid", v)
			tc.mutate(q)
			w := env.get("http://" + env.host + "/oidc/authorize?" + q.Encode())
			// Authelia 的授权错误响应使用 303 See Other（与旧 OIDC 的 302 都是 RFC 9207 授权响应跳转）。
			require.Contains(t, []int{http.StatusFound, http.StatusSeeOther}, w.Code, w.Body.String())
			loc, err := url.Parse(w.Header().Get("Location"))
			require.NoError(t, err)
			require.Equal(t, env.redirectURI, loc.Scheme+"://"+loc.Host+loc.Path, "错误必须回调已登记 redirect_uri")
			got := loc.Query()
			require.Contains(t, tc.wantError, got.Get("error"), "error=%q", got.Get("error"))
			require.Equal(t, "state-invalid", got.Get("state"))
			require.Equal(t, env.issuer, got.Get("iss"), "资源 profile 授权错误必须带平台 issuer 的 RFC 9207 iss")
		})
	}
}

// TestResourceConsentURLPrefersFrontendLoginPage 验证 T15 约定：
// FrontendLoginURL 非空时 authorize 302 指向 login-web 页面 `<FrontendLoginURL>/consent`（带 consent_token）；
// 未配置 FrontendLoginURL 时回落 T7 默认派生的 API URL（仅非浏览器/测试）。
func TestResourceConsentURLPrefersFrontendLoginPage(t *testing.T) {
	t.Run("frontend login consent page preferred", func(t *testing.T) {
		env := newProfileEnv(t, profileEnvOptions{ResourceEnabled: true, FrontendLoginURL: "https://login.example.test/login/"})
		v, _ := tpPKCEPair()
		w := env.get("http://"+env.host+"/oidc/authorize?"+env.resourceAuthorizeQuery("state-consent-page", v).Encode(), env.newSessionCookie())
		require.Equal(t, http.StatusFound, w.Code, w.Body.String())
		loc, err := url.Parse(w.Header().Get("Location"))
		require.NoError(t, err)
		require.Equal(t, "https://login.example.test/login/consent", loc.Scheme+"://"+loc.Host+loc.Path)
		require.NotEmpty(t, loc.Query().Get("consent_token"))
	})

	t.Run("frontend login url empty falls back to T7 derived API URL", func(t *testing.T) {
		env := newProfileEnv(t, profileEnvOptions{ResourceEnabled: true})
		v, _ := tpPKCEPair()
		w := env.get("http://"+env.host+"/oidc/authorize?"+env.resourceAuthorizeQuery("state-consent-api", v).Encode(), env.newSessionCookie())
		require.Equal(t, http.StatusFound, w.Code, w.Body.String())
		loc, err := url.Parse(w.Header().Get("Location"))
		require.NoError(t, err)
		require.Equal(t, "/oauth/resource/consent", loc.Path)
		require.NotEmpty(t, loc.Query().Get("consent_token"))
	})
}

// TestResourceProfileFullFlowRoutesThroughAdapter 覆盖 T13 资源 profile 全链路按 profile 路由：
// authorize（带 resource）→ 同意 API（JSON）→ 授权码 → token（lookup 命中 adapter）→ refresh →
// introspect（access token 行删除后仍按 token_profile 路由）→ revoke → 刷新失效。
func TestResourceProfileFullFlowRoutesThroughAdapter(t *testing.T) {
	env := newProfileEnv(t, profileEnvOptions{ResourceEnabled: true, FrontendLoginURL: "http://localhost:4000/login/"})
	cookie := env.newSessionCookie()
	verifier, _ := tpPKCEPair()
	const state = "state-flow"

	// 1) authorize → 302 到 login-web 同意页（带 consent_token）。
	w := env.get("http://"+env.host+"/oidc/authorize?"+env.resourceAuthorizeQuery(state, verifier).Encode(), cookie)
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "/login/consent", loc.Path)
	consentToken := loc.Query().Get("consent_token")
	require.NotEmpty(t, consentToken)

	// 2) 同意页仍调用独立 JSON API（/oauth/resource/consent）：GET 展示、POST approve。
	w = env.get("http://"+env.host+"/oauth/resource/consent?consent_token="+url.QueryEscape(consentToken), cookie)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = env.postJSON("http://"+env.host+"/oauth/resource/consent", map[string]string{
		"consentToken": consentToken, "decision": "approve",
	}, cookie)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var consentResp struct {
		ContinueURL string `json:"continueURL"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &consentResp))
	require.NotEmpty(t, consentResp.ContinueURL)
	cont, err := url.Parse(consentResp.ContinueURL)
	require.NoError(t, err)
	require.Equal(t, state, cont.Query().Get("state"))
	require.Equal(t, env.issuer, cont.Query().Get("iss"))
	code := cont.Query().Get("code")
	require.NotEmpty(t, code)

	// 3) token：资源 profile code → LookupCredentialProfile 命中 → adapter.Token。
	w = env.postForm("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {env.redirectURI},
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"code_verifier": {verifier},
		"resource":      {env.resource},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tok map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	accessToken, _ := tok["access_token"].(string)
	refreshToken, _ := tok["refresh_token"].(string)
	require.NotEmpty(t, accessToken)
	require.NotEmpty(t, refreshToken)
	header, claims := decodeProfileJWTParts(t, accessToken)
	require.Equal(t, "at+jwt", header["typ"])
	require.Equal(t, "RS256", header["alg"])
	_, activeKID, err := env.ctr.Provider().SigningKey(context.Background())
	require.NoError(t, err)
	require.Equal(t, activeKID, header["kid"], "资源 access token 必须复用既有 OIDC active key/kid（同一 /oidc/keys）")
	require.Equal(t, string(contract.TokenProfileResourceDelegated), claims["token_profile"])
	aud, _ := claims["aud"].([]any)
	require.Len(t, aud, 1)
	require.Equal(t, env.resource, aud[0])
	require.Equal(t, env.issuer, claims["iss"])

	// 4) refresh：资源 profile refresh_token → adapter.Token（轮换）。
	w = env.postForm("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"resource":      {env.resource},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var refreshed map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refreshed))
	accessToken2, _ := refreshed["access_token"].(string)
	refreshToken2, _ := refreshed["refresh_token"].(string)
	require.NotEmpty(t, accessToken2)
	require.NotEmpty(t, refreshToken2)

	// 5) introspect：资源 access token → adapter.Introspect（不是旧 OIDC 内省）。
	w = env.postForm("http://"+env.host+"/oidc/oauth/introspect", url.Values{
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"token":         {accessToken2},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var intro map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &intro))
	require.Equal(t, true, intro["active"])

	// 6) revoke access token → 200；行删除后 introspect 仍按未验签 token_profile 路由到 adapter → active:false。
	w = env.postForm("http://"+env.host+"/oidc/revoke", url.Values{
		"client_id":       {env.clientID},
		"client_secret":   {env.clientSecret},
		"token":           {accessToken2},
		"token_type_hint": {"access_token"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = env.postForm("http://"+env.host+"/oidc/oauth/introspect", url.Values{
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"token":         {accessToken2},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var introAfter map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &introAfter))
	require.Equal(t, false, introAfter["active"], "已撤销/删除的资源 access token 内省必须 active:false（不得回落旧 OIDC 得到 active:true）")

	// 7) revoke refresh token → 之后 refresh 走 adapter 返回 invalid_grant（不复用旧 token）。
	w = env.postForm("http://"+env.host+"/oidc/revoke", url.Values{
		"client_id":       {env.clientID},
		"client_secret":   {env.clientSecret},
		"token":           {refreshToken2},
		"token_type_hint": {"refresh_token"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = env.postForm("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken2},
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"resource":      {env.resource},
	})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var errBody map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errBody))
	require.Equal(t, "invalid_grant", errBody["error"])
}

// TestLegacyOIDCStillOldWhenResourceProfileEnabled 验证资源 profile 开启后旧 OIDC 仍走原路径：
// 不带 resource 的 authorize 仍跳旧 sso-login；旧 code 仍可由旧 provider 换码成功；prompt=none 旧错误仍带 iss。
func TestLegacyOIDCStillOldWhenResourceProfileEnabled(t *testing.T) {
	env := newProfileEnv(t, profileEnvOptions{ResourceEnabled: true})

	w := env.get("http://" + env.host + "/oidc/authorize?" + env.oldOIDCAuthorizeQuery("state-old-on").Encode())
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	require.Contains(t, w.Header().Get("Location"), "/oidc/sso-login?authRequestID=", "无 resource 的旧 OIDC authorize 不得进入资源 profile")

	code := env.oldAuthorizationCode("state-old-on-exchange")
	w = env.postForm("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {env.redirectURI},
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tok map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	require.NotEmpty(t, tok["access_token"], "旧 OIDC code 换码在资源 profile 开启后仍必须成功")

	// client_credentials 无论是否带 resource 仍走既有服务账号处理器，不进入资源 profile。
	w = env.postForm("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"sa_missing"},
		"client_secret": {"not-a-secret"},
		"resource":      {env.resource},
	})
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	var ccErr map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ccErr))
	require.Equal(t, "invalid_client", ccErr["error"], "client_credentials 必须仍由旧服务账号处理器处理")

	q := env.oldOIDCAuthorizeQuery("state-old-prompt-none")
	q.Set("prompt", oidc.PromptNone)
	w = env.get("http://" + env.host + "/oidc/authorize?" + q.Encode())
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "login_required", loc.Query().Get("error"))
	require.Equal(t, env.issuer, loc.Query().Get("iss"))
}

// TestResourceProfileSwitchOffAfterIssuanceStopsResourceRouting 覆盖 V10 回滚语义（进程内等价开关关闭重启）：
// 开关从 true 关闭后资源 profile 凭证不得回落旧 OIDC 签发（code/refresh 均 4xx invalid_grant）、
// 资源 authorize/同意动作停止、旧 OIDC 仍正常；已发资源 access token 不会被旧 OIDC 内省报 active:true。
func TestResourceProfileSwitchOffAfterIssuanceStopsResourceRouting(t *testing.T) {
	env := newProfileEnv(t, profileEnvOptions{ResourceEnabled: true, FrontendLoginURL: "http://localhost:4000/login"})
	cookie := env.newSessionCookie()

	// 开关开启时：生成一个未换码的 resource code，并完成一次全流程拿到 access/refresh。
	codePending, verifierPending := env.approveResourceFlow(cookie, "state-off-flip-pending")
	codeIssued, verifierIssued := env.approveResourceFlow(cookie, "state-off-flip-issued")
	w := env.postForm("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {codeIssued},
		"redirect_uri":  {env.redirectURI},
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"code_verifier": {verifierIssued},
		"resource":      {env.resource},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var issued map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &issued))
	accessIssued, _ := issued["access_token"].(string)
	refreshIssued, _ := issued["refresh_token"].(string)
	require.NotEmpty(t, accessIssued)
	require.NotEmpty(t, refreshIssued)

	// 关闭开关（同一 DB/Redis/ctr 重新装配引擎；等价重启后 adapter Enabled=false）。
	appconfig.Conf.OIDC.ResourceProfileEnabled = false
	engine2 := gin.New()
	engine2.Use(func(ctx *gin.Context) {
		if ctx.Request.Host == env.host {
			ctx.Request = ctx.Request.WithContext(oidcctx.WithIssuer(ctx.Request.Context(), env.issuer))
		}
		ctx.Next()
	})
	dbGetter := func(ctx context.Context) *gorm.DB { return env.db.WithContext(ctx) }
	registerRouter(engine2.Group("/v1/auth"), engine2.Group(""), dbGetter, env.ctr, Options{CoreAuth: true})

	do := func(method, rawURL string, body io.Reader, contentType string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, rawURL, body)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		engine2.ServeHTTP(w, req)
		return w
	}
	postForm2 := func(rawURL string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		return do(http.MethodPost, rawURL, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", cookies...)
	}

	// 未换码的 resource code：开关关闭后不得由旧 OIDC 签发 token。
	w = postForm2("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {codePending},
		"redirect_uri":  {env.redirectURI},
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"code_verifier": {verifierPending},
		"resource":      {env.resource},
	})
	require.GreaterOrEqual(t, w.Code, 400, "开关关闭后资源 code 不得换出 token：%s", w.Body.String())
	require.Less(t, w.Code, 500)
	var codeErr map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &codeErr))
	require.Equal(t, "invalid_grant", codeErr["error"])
	require.Nil(t, codeErr["access_token"])

	// 已发 resource refresh token：开关关闭后不得由旧 OIDC 续签。
	w = postForm2("http://"+env.host+"/oidc/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshIssued},
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"resource":      {env.resource},
	})
	require.GreaterOrEqual(t, w.Code, 400, "开关关闭后资源 refresh 不得续签：%s", w.Body.String())
	require.Less(t, w.Code, 500)
	var refreshErr map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refreshErr))
	require.Equal(t, "invalid_grant", refreshErr["error"])
	require.Nil(t, refreshErr["access_token"])

	// 带 resource 的 authorize 直接 404 拒绝（不落旧 OIDC 登录页）。
	v, _ := tpPKCEPair()
	w = do(http.MethodGet, "http://"+env.host+"/oidc/authorize?"+env.resourceAuthorizeQuery("state-off-flip-auth", v).Encode(), nil, "")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.Empty(t, w.Header().Get("Location"))

	// 同意动作停止。
	w = do(http.MethodGet, "http://"+env.host+"/oauth/resource/consent?consent_token=x", nil, "", cookie)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// 已发资源 access token 交给旧 OIDC 内省：不得被报 active:true。
	w = postForm2("http://"+env.host+"/oidc/oauth/introspect", url.Values{
		"client_id":     {env.clientID},
		"client_secret": {env.clientSecret},
		"token":         {accessIssued},
	})
	var intro map[string]any
	if w.Code == http.StatusOK {
		_ = json.Unmarshal(w.Body.Bytes(), &intro)
	}
	require.NotEqual(t, true, intro["active"], "开关关闭后旧 OIDC 内省不得把资源 token 报 active:true")

	// 旧 OIDC 仍正常（不带 resource → 原登录跳转）。
	w = do(http.MethodGet, "http://"+env.host+"/oidc/authorize?"+env.oldOIDCAuthorizeQuery("state-off-flip-old").Encode(), nil, "")
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	require.Contains(t, w.Header().Get("Location"), "/oidc/sso-login?authRequestID=")
}

// TestDedicatedDDoesNotUsePlatformFacade 覆盖 T11 R10：
// D 专用实例（dedicatedD=true 或 pinnedTenant 非空；其静态 issuer 就是 D issuer）不得构建平台快照/
// 注册 RFC8414/挂 consent/调用资源 profile 路由（即使带 resource）：
//   - OIDC Discovery 回退旧 provider discovery（D issuer，无 client_id_metadata_document_supported）；
//   - RFC8414 404、/oauth/resource/consent 404、/oidc/keys 200；
//   - 带 resource 的 authorize 仍走旧 OIDC（跳旧 sso-login），prompt=none 错误 iss 仍为 D issuer。
func TestDedicatedDDoesNotUsePlatformFacade(t *testing.T) {
	cases := []struct {
		name      string
		dedicated bool
		pinned    string
	}{
		{name: "dedicatedD=true", dedicated: true, pinned: "tenant-pinned"},
		{name: "pinnedTenant only", dedicated: false, pinned: "tenant-pinned"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newProfileEnv(t, profileEnvOptions{
				ResourceEnabled:  true,
				DedicatedD:       tc.dedicated,
				PinnedTenant:     tc.pinned,
				Issuer:           tpDedicatedIssuer,
				Host:             tpDedicatedHost,
				FrontendLoginURL: "http://localhost:4000/login",
			})

			// OIDC Discovery：回退旧 provider discovery（D issuer），不得声明 CIMD。
			w := env.get("http://" + env.host + "/oidc/.well-known/openid-configuration")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			require.Equal(t, tpDedicatedIssuer, raw["issuer"])
			require.Equal(t, tpDedicatedIssuer+"/authorize", raw["authorization_endpoint"])
			require.Equal(t, tpDedicatedIssuer+"/oauth/token", raw["token_endpoint"])
			require.Equal(t, tpDedicatedIssuer+"/keys", raw["jwks_uri"])
			_, hasCIMD := raw["client_id_metadata_document_supported"]
			require.False(t, hasCIMD, "D 专用实例不得声明 CIMD（T11 R10：D discovery 不得复用平台快照）")
			// 旧 provider discovery 的 RFC 9207 能力仍如实为 true（D 响应带 iss=D issuer）。
			require.Equal(t, true, raw["authorization_response_iss_parameter_supported"])

			// 平台专属路由不可用。
			w = env.get("http://" + env.host + issRFC8414Path)
			require.Equal(t, http.StatusNotFound, w.Code, "D 专用实例不得注册 RFC8414")
			w = env.get("http://" + env.host + "/oauth/resource/consent?consent_token=x")
			require.Equal(t, http.StatusNotFound, w.Code, "D 专用实例不得挂资源同意入口")
			w = env.get("http://" + env.host + "/oidc/keys")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())

			// 带 resource 的 prompt=none 无会话：不走资源 profile（否则会是 adapter 的 login_required/
			// 或 consent 跳转），而是旧 OIDCSilentAuth 的 302，iss 仍为 D issuer。
			q := env.oldOIDCAuthorizeQuery("state-d-prompt-none")
			q.Set("prompt", oidc.PromptNone)
			q.Set("resource", env.resource)
			w = env.get("http://" + env.host + "/oidc/authorize?" + q.Encode())
			require.Equal(t, http.StatusFound, w.Code, w.Body.String())
			loc, err := url.Parse(w.Header().Get("Location"))
			require.NoError(t, err)
			require.Equal(t, "login_required", loc.Query().Get("error"))
			require.Equal(t, tpDedicatedIssuer, loc.Query().Get("iss"))
			require.Equal(t, "state-d-prompt-none", loc.Query().Get("state"))

			// 带 resource 的普通 authorize：D 专用实例仍走旧 OIDC（跳旧 sso-login），不进入资源 profile/consent。
			q = env.oldOIDCAuthorizeQuery("state-d-resource")
			q.Set("resource", env.resource)
			w = env.get("http://" + env.host + "/oidc/authorize?" + q.Encode())
			require.Equal(t, http.StatusFound, w.Code, w.Body.String())
			require.Contains(t, w.Header().Get("Location"), "/oidc/sso-login?authRequestID=",
				"D 专用实例带 resource 也不得进入资源 profile（应继续旧 OIDC 登录跳转）")
			require.NotContains(t, w.Header().Get("Location"), "/login/consent")
		})
	}
}

// TestConsentAllowedOriginsWiredFromConfig 验证 OIDC.ResourceConsentAllowedOrigins 经
// buildResourceProfileWiring 传给 oauthas.Adapter：白名单 Origin 得到严格 CORS 回显（带凭证），
// 非白名单 Origin 被 403 拒绝且不回显 ACAO（不继承 /oidc 的动态回显）。
// T15：FrontendLoginURL 的 origin 自动并入白名单（dev 代理 changeOrigin 下浏览器 Origin 为
// login-web 的 http://localhost:4000），配置项去重并统一为 scheme://host。
func TestConsentAllowedOriginsWiredFromConfig(t *testing.T) {
	env := newProfileEnv(t, profileEnvOptions{
		ResourceEnabled:       true,
		FrontendLoginURL:      "http://localhost:4000/login/",
		ConsentAllowedOrigins: []string{"https://console.example.test", "https://CONSOLE.example.test/"},
	})
	doWithOrigin := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://"+env.host+"/oauth/resource/consent", nil)
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		env.engine.ServeHTTP(w, req)
		return w
	}

	w := doWithOrigin("https://console.example.test")
	require.Equal(t, "https://console.example.test", w.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))
	require.NotEqual(t, http.StatusNotFound, w.Code, "同意入口必须已挂载（未带 consent_token 应为 4xx 而非 404）")

	// FrontendLoginURL 的 origin 自动并入白名单（dev changeOrigin：浏览器 Origin=http://localhost:4000）。
	w = doWithOrigin("http://localhost:4000")
	require.Equal(t, "http://localhost:4000", w.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))

	w = doWithOrigin("https://evil.example.test")
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"), "非白名单 Origin 不得回显 ACAO")

	// 去重/规范化：配置项带尾斜杠/大写 + FrontendLoginURL 自动 origin。
	require.Equal(t, []string{
		"https://console.example.test",
		"http://localhost:4000",
	}, consentAllowedOrigins([]string{"https://console.example.test", "https://CONSOLE.example.test/"}, "http://localhost:4000/login/"))
	require.Equal(t, []string{"http://localhost:4000"}, consentAllowedOrigins(nil, "http://localhost:4000/login/"))
	require.Equal(t, []string{"https://only.example.test"}, consentAllowedOrigins([]string{"https://only.example.test"}, ""))
}
