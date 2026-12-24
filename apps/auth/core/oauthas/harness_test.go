package oauthas_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"authelia.com/provider/jose"
	o "authelia.com/provider/oauth2"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/apps/auth/router"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/sso"
)

const (
	testKID         = "adapter-test-kid"
	testClientID    = "mcp_client"
	testState       = "ark-state-123"
	testResourceA   = "https://orders.example.com/mcp"
	testResourceB   = "https://reports.example.com/mcp"
	testRedirectURI = "https://client.example.org/callback"
	testScopeRead   = "orders:read"
	testScopeWrite  = "orders:write"
	testScopeReport = "reports:read"
)

var (
	sharedKeyOnce sync.Once
	sharedKey     *rsa.PrivateKey
)

func testSigningKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	sharedKeyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		sharedKey = k
	})
	return sharedKey
}

type env struct {
	t *testing.T

	db     *gorm.DB
	mr     *miniredis.Miniredis
	rdb    *redis.Client
	http   *http.Client
	engine *gin.Engine
	ts     *httptest.Server

	adapter *oauthas.Adapter
	issuer  string
	now     time.Time

	// fixtures
	tenantA, tenantB      *model.TenantEntity
	person                *model.PersonEntity
	memberA, memberB      *model.UserEntity
	app                   *model.ApplicationEntity
	client                *model.ApplicationClientEntity
	loopbackClient        *model.ApplicationClientEntity
	disabledOptInClient   *model.ApplicationClientEntity
	confidentialClient    *model.ApplicationClientEntity
	confidentialSecret    string
	resourceA, resourceB  *model.APIResourceEntity
	scopeRead, scopeWrite *model.APIResourceScopeEntity
	scopeReport           *model.APIResourceScopeEntity

	sessionTenants map[string]string

	cleanup []func()
}

// newTestEnv 建立真实装配：SQLite(全部实体+部分唯一索引) + miniredis + 真实 Authelia provider
// + 真实 router/中间件 + httptest server（issuer 指向该 server 的 /oidc）。
func newTestEnv(t *testing.T, mutate func(*oauthas.Config)) *env {
	t.Helper()
	gin.SetMode(gin.TestMode)
	e := &env{t: t, now: time.Now().UTC(), sessionTenants: map[string]string{}}

	oldRedis := dbclient.RedisCli
	e.mr = miniredis.RunT(t)
	e.rdb = redis.NewClient(&redis.Options{Addr: e.mr.Addr()})
	dbclient.SetRedis(e.rdb)
	t.Cleanup(func() {
		dbclient.SetRedis(oldRedis)
		_ = e.rdb.Close()
	})

	e.db = testutil.SetupSQLite(t, model.AllEntities()...)
	e.db.Logger = logger.Default.LogMode(logger.Silent)
	if err := model.EnsurePartialUniqueIndexes(e.db); err != nil {
		t.Fatalf("ensure partial unique indexes: %v", err)
	}

	// 预留监听地址以先确定 issuer（issuer 必须与令牌 iss / 测试 server 一致）。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	e.issuer = "http://" + ln.Addr().String() + "/oidc"

	e.seedBase()

	cfg := oauthas.Config{
		Enabled:          true,
		Issuer:           e.issuer,
		SigningKey:       testSigningKey(t),
		SigningKeyID:     testKID,
		DB:               e.db,
		Redis:            e.rdb,
		AccessTokenTTL:   900 * time.Second,
		RefreshTokenTTL:  30 * 24 * time.Hour,
		AuthorizeCodeTTL: 5 * time.Minute,
		ConsentTokenTTL:  5 * time.Minute,
		AuthRequestTTL:   10 * time.Minute,
		TenantSelector: oauthas.TenantSelectorFunc(func(_ context.Context, personID, sessionID string) (string, error) {
			if tid, ok := e.sessionTenants[sessionID]; ok {
				return tid, nil
			}
			return "", oauthas.ErrTenantSelectionRequired
		}),
		Now: func() time.Time { return e.now },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	adapter, err := oauthas.NewAdapter(cfg)
	require.NoError(t, err)
	e.adapter = adapter

	e.engine = gin.New()
	e.engine.GET("/oidc/authorize", e.adapter.Authorize)
	e.engine.POST("/oidc/oauth/token", e.adapter.Token)
	e.engine.POST("/oidc/revoke", e.adapter.Revoke)
	e.engine.POST("/oidc/oauth/introspect", e.adapter.Introspect)
	e.engine.GET("/oidc/keys", func(c *gin.Context) {
		pub := testSigningKey(t).PublicKey
		c.JSON(http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
			Key: &pub, KeyID: testKID, Algorithm: string(jose.RS256), Use: "sig",
		}}})
	})
	// 真实同意入口：独立路由 + 严格 CORS/Origin/安全头中间件（engine 根组）。
	router.InitOAuthConsent(e.engine.Group(""), e.adapter)

	e.ts = httptest.NewUnstartedServer(e.engine)
	e.ts.Listener = ln
	e.ts.Start()
	t.Cleanup(e.ts.Close)

	plain := *e.ts.Client()
	plain.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	e.http = &plain

	for _, fn := range e.cleanup {
		t.Cleanup(fn)
	}
	return e
}

// rawDB 返回显式跨租户作用域的 *gorm.DB，供测试直接改表（含 tenant_id 列的表也必须
// 显式声明作用域，否则租户插件 fail-closed）。
func (e *env) rawDB() *gorm.DB {
	return e.db.WithContext(dbclient.CrossTenantContext(context.Background()))
}

// requireRedirect 接受 302 或 303（Authelia 的错误授权响应使用 303 See Other；
// 本适配器的同意页跳转固定 302）。两者都属于 3xx 重定向语义。
func requireRedirect(t *testing.T, out authOutcome) {
	t.Helper()
	require.True(t, out.status == http.StatusFound || out.status == http.StatusSeeOther,
		"expected redirect (302/303), got %d body=%s location=%v", out.status, string(out.body), out.location)
	require.NotNil(t, out.location)
}

func splitFields(raw string) []string {
	return strings.Fields(raw)
}

func parseURL(raw string) (*url.URL, error) { return url.Parse(raw) }

func (e *env) seedBase() {
	t := e.t
	now := time.Now().UTC()

	// 两个租户 A / B；资源归属租户 A；同一个人 P 在两个租户各有成员行。
	e.tenantA = &model.TenantEntity{Code: "tenant_a", Name: "Tenant A", Status: model.TenantStatusActive}
	require.NoError(t, e.db.Create(e.tenantA).Error)
	e.tenantB = &model.TenantEntity{Code: "tenant_b", Name: "Tenant B", Status: model.TenantStatusActive}
	require.NoError(t, e.db.Create(e.tenantB).Error)

	e.person = &model.PersonEntity{
		Username: model.StrPtr("alice"),
		Name:     "Alice",
		Status:   model.PersonStatusActive,
	}
	require.NoError(t, e.db.Create(e.person).Error)

	e.memberA = &model.UserEntity{
		TenantID: e.tenantA.ID, PersonID: e.person.ID, UserType: model.UserTypeMember,
		Name: "Alice", Status: model.UserStatusActive, JoinedAt: &now,
	}
	require.NoError(t, e.db.Create(e.memberA).Error)
	e.memberB = &model.UserEntity{
		TenantID: e.tenantB.ID, PersonID: e.person.ID, UserType: model.UserTypeMember,
		Name: "Alice B", Status: model.UserStatusActive, JoinedAt: &now,
	}
	require.NoError(t, e.db.Create(e.memberB).Error)

	// 绑定应用（tenant-owned，归属租户 A）。
	e.app = &model.ApplicationEntity{
		Code: "mcp_app", Name: "MCP App", Status: model.AppStatusEnable,
		OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: e.tenantA.ID,
		Source: model.AppSourceThirdParty, RoleTemplate: model.RoleTemplateItemList{},
	}
	require.NoError(t, e.db.Create(e.app).Error)

	// 应用准入：租户订阅 + 用户准入（A 与 B 各一份）。
	for _, pair := range []struct {
		tenantID string
		memberID string
	}{{e.tenantA.ID, e.memberA.ID}, {e.tenantB.ID, e.memberB.ID}} {
		require.NoError(t, e.db.Create(&model.TenantApplicationEntity{
			TenantID: pair.tenantID, AppID: e.app.ID, Status: model.TenantApplicationStatusEnable,
		}).Error)
		require.NoError(t, e.db.Create(&model.UserApplicationEntity{
			TenantID: pair.tenantID, UserID: pair.memberID, AppID: e.app.ID,
			Status: model.UserApplicationStatusEnable, Source: model.UserApplicationSourceManual,
		}).Error)
	}

	// 资源 A / B（owner tenant = A；status=enable；verified；kind=mcp）。
	e.resourceA = &model.APIResourceEntity{
		AppID: e.app.ID, Audience: testResourceA, Name: "Orders MCP", Status: model.APIResourceStatusEnable,
		ResourceKind: model.APIResourceKindMCP, OwnerTenantID: e.tenantA.ID,
		Description: "Orders resource", VerificationStatus: model.APIResourceVerificationStatusVerified,
		LogoURL: "https://orders.example.com/logo.png",
	}
	require.NoError(t, e.db.Create(e.resourceA).Error)
	e.resourceB = &model.APIResourceEntity{
		AppID: e.app.ID, Audience: testResourceB, Name: "Reports MCP", Status: model.APIResourceStatusEnable,
		ResourceKind: model.APIResourceKindMCP, OwnerTenantID: e.tenantA.ID,
		Description: "Reports resource", VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	require.NoError(t, e.db.Create(e.resourceB).Error)

	e.scopeRead = &model.APIResourceScopeEntity{
		TenantID: e.tenantA.ID, ResourceID: e.resourceA.ID, Code: testScopeRead,
		Name: "读取订单", Description: "read orders", Status: model.APIResourceScopeStatusEnable,
	}
	require.NoError(t, e.db.Create(e.scopeRead).Error)
	e.scopeWrite = &model.APIResourceScopeEntity{
		TenantID: e.tenantA.ID, ResourceID: e.resourceA.ID, Code: testScopeWrite,
		Name: "写入订单", Description: "write orders", Status: model.APIResourceScopeStatusEnable,
	}
	require.NoError(t, e.db.Create(e.scopeWrite).Error)
	e.scopeReport = &model.APIResourceScopeEntity{
		TenantID: e.tenantA.ID, ResourceID: e.resourceB.ID, Code: testScopeReport,
		Name: "读取报表", Description: "read reports", Status: model.APIResourceScopeStatusEnable,
	}
	require.NoError(t, e.db.Create(e.scopeReport).Error)

	// 租户 B 订阅资源 A / B（资源归属 A；B 作为使用租户必须订阅）。
	for _, rid := range []string{e.resourceA.ID, e.resourceB.ID} {
		require.NoError(t, e.db.Create(&model.TenantAPIResourceEntity{
			TenantID: e.tenantB.ID, ResourceID: rid, Status: model.TenantAPIResourceStatusEnable,
		}).Error)
	}

	// 预注册公共客户端（opt-in 开启）。
	e.client = e.createClient(testClientID, func(c *model.ApplicationClientEntity) {
		c.Name = "MCP Test Client"
		c.RedirectURIs = model.RedirectURIList{testRedirectURI}
	})
	e.loopbackClient = e.createClient("loopback_client", func(c *model.ApplicationClientEntity) {
		c.Name = "Loopback Native Client"
		c.RedirectURIs = model.RedirectURIList{"http://127.0.0.1:9999/cb"}
	})
	e.disabledOptInClient = e.createClient("no_optin_client", func(c *model.ApplicationClientEntity) {
		c.Name = "Not Opted In"
		c.AllowResourceAuthorization = model.ClientResourceAuthorizationPolicyDisable
	})
	e.confidentialSecret = "confidential-client-secret-0123456789"
	e.confidentialClient = e.createClient("confidential_client", func(c *model.ApplicationClientEntity) {
		c.Name = "Confidential Client"
		c.TokenEndpointAuthMethod = model.TokenEndpointAuthMethodPost
	})
	require.NoError(t, e.db.Create(&model.ApplicationClientSecretEntity{
		ApplicationClientID: e.confidentialClient.ID,
		Name:                "default",
		ValueHash:           credential.HashSecret(e.confidentialSecret),
	}).Error)
}

func (e *env) createClient(code string, mutate func(*model.ApplicationClientEntity)) *model.ApplicationClientEntity {
	e.t.Helper()
	c := &model.ApplicationClientEntity{
		TenantID:                   e.tenantA.ID,
		AppID:                      e.app.ID,
		Code:                       code,
		Issuer:                     e.issuer,
		Name:                       code,
		RedirectURIs:               model.RedirectURIList{testRedirectURI},
		PostLogoutRedirectURIs:     model.PostLogoutRedirectURIList{},
		GrantTypes:                 model.GrantTypeList{model.GrantTypeAuthorizationCode, model.GrantTypeRefreshToken},
		ResponseTypes:              model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod:    model.TokenEndpointAuthMethodNone,
		AllowedOrigins:             model.AllowedOriginList{},
		RequirePKCE:                model.ClientPKCEPolicyEnable,
		AllowResourceAuthorization: model.ClientResourceAuthorizationPolicyEnable,
		DefaultScopes:              model.DefaultScopeList{},
		AccessTokenTTL:             900,
		RefreshTokenTTL:            30 * 24 * 3600,
		Source:                     model.ApplicationClientSourceThirdParty,
		Status:                     model.ApplicationClientStatusEnable,
	}
	if mutate != nil {
		mutate(c)
	}
	require.NoError(e.t, e.db.Create(c).Error)
	return c
}

// newSession 在 miniredis 中创建真实 SSO 会话（pkg/sso），并登记服务端租户选择。
func (e *env) newSession(tenantID string) *http.Cookie {
	e.t.Helper()
	store := sso.NewSSOSessionStore()
	ctx := dbclient.CurrentTenantContext(context.Background(), tenantID)
	sid, err := store.CreateSession(ctx, e.person.ID, []string{"pwd"})
	require.NoError(e.t, err)
	e.sessionTenants[sid] = tenantID
	return &http.Cookie{Name: sso.SessionCookieName, Value: sid}
}

type authOutcome struct {
	status   int
	location *url.URL
	body     []byte
}

func (e *env) authorize(q url.Values, cookie *http.Cookie) authOutcome {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.ts.URL+"/oidc/authorize?"+q.Encode(), nil)
	require.NoError(e.t, err)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := e.http.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	out := authOutcome{status: resp.StatusCode, body: body}
	if loc := resp.Header.Get("Location"); loc != "" {
		u, pErr := url.Parse(loc)
		require.NoError(e.t, pErr)
		out.location = u
	}
	return out
}

func newPKCE() (verifier, challenge string) {
	buf := make([]byte, 48)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return
}

func (e *env) authorizeQuery(clientID, redirectURI, resource, scope, state, verifier string) url.Values {
	_, challenge := newPKCE()
	if verifier != "" {
		sum := sha256.Sum256([]byte(verifier))
		challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"state":                 {state},
		"scope":                 {scope},
		"resource":              {resource},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	return q
}

func (e *env) consentURLFor(q url.Values, cookie *http.Cookie) (string, authOutcome) {
	e.t.Helper()
	out := e.authorize(q, cookie)
	require.Equal(e.t, http.StatusFound, out.status, "authorize body: %s location: %v", string(out.body), out.location)
	require.NotNil(e.t, out.location)
	require.Equal(e.t, "/oauth/resource/consent", out.location.Path)
	token := out.location.Query().Get("consent_token")
	require.NotEmpty(e.t, token)
	return token, out
}

func (e *env) getConsent(token string, cookie *http.Cookie) (int, map[string]any, http.Header) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.ts.URL+"/oauth/resource/consent?consent_token="+url.QueryEscape(token), nil)
	require.NoError(e.t, err)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := e.http.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	return resp.StatusCode, m, resp.Header
}

func (e *env) postConsent(token, decision string, cookie *http.Cookie, headers map[string]string) (int, map[string]any, http.Header) {
	e.t.Helper()
	payload, _ := json.Marshal(map[string]any{"consentToken": token, "decision": decision})
	return e.postJSON("/oauth/resource/consent", payload, cookie, headers)
}

func (e *env) postJSON(path string, payload []byte, cookie *http.Cookie, headers map[string]string) (int, map[string]any, http.Header) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.ts.URL+path, bytes.NewReader(payload))
	require.NoError(e.t, err)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := e.http.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	return resp.StatusCode, m, resp.Header
}

func (e *env) postForm(path string, form url.Values, cookie *http.Cookie) (int, map[string]any) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.ts.URL+path, strings.NewReader(form.Encode()))
	require.NoError(e.t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := e.http.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	return resp.StatusCode, m
}

type approvedFlow struct {
	code     string
	verifier string
	location *url.URL
	cookie   *http.Cookie
}

// approve 完成 authorize → consent GET → consent POST approve，返回授权码与重定向 URL。
func (e *env) approve(clientID, resource, scope, state string, cookie *http.Cookie) approvedFlow {
	e.t.Helper()
	verifier, _ := newPKCE()
	q := e.authorizeQuery(clientID, testRedirectURI, resource, scope, state, verifier)
	return e.approveWithQuery(q, verifier, cookie)
}

func (e *env) approveWithQuery(q url.Values, verifier string, cookie *http.Cookie) approvedFlow {
	e.t.Helper()
	token, _ := e.consentURLFor(q, cookie)
	status, ctxBody, _ := e.getConsent(token, cookie)
	require.Equal(e.t, http.StatusOK, status, "consent get body: %v", ctxBody)
	status, body, _ := e.postConsent(token, "approve", cookie, nil)
	require.Equal(e.t, http.StatusOK, status, "consent post body: %v", body)
	continueURL, _ := body["continueURL"].(string)
	require.NotEmpty(e.t, continueURL)
	loc, err := url.Parse(continueURL)
	require.NoError(e.t, err)
	require.NotEmpty(e.t, loc.Query().Get("code"), "continue URL missing code: %s", continueURL)
	return approvedFlow{code: loc.Query().Get("code"), verifier: verifier, location: loc, cookie: cookie}
}

func (e *env) exchange(clientID, code, verifier, redirectURI, resource string) (int, map[string]any) {
	e.t.Helper()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
		"resource":      {resource},
	}
	return e.postForm("/oidc/oauth/token", form, nil)
}

func (e *env) refresh(clientID, refreshToken, resource string) (int, map[string]any) {
	e.t.Helper()
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {refreshToken},
		"resource":      {resource},
	}
	return e.postForm("/oidc/oauth/token", form, nil)
}

func (e *env) revoke(clientID, token, hint string) (int, map[string]any) {
	e.t.Helper()
	form := url.Values{
		"client_id":       {clientID},
		"token":           {token},
		"token_type_hint": {hint},
	}
	return e.postForm("/oidc/revoke", form, nil)
}

func (e *env) introspect(clientID, secret, token string) (int, map[string]any) {
	e.t.Helper()
	form := url.Values{"token": {token}}
	if clientID != "" {
		form.Set("client_id", clientID)
	}
	if secret != "" {
		form.Set("client_secret", secret)
	}
	return e.postForm("/oidc/oauth/introspect", form, nil)
}

func claimsOf(t *testing.T, raw string) (map[string]any, map[string]any) {
	t.Helper()
	parts := strings.Split(raw, ".")
	require.Len(t, parts, 3, "access token must be a compact JWS")
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	require.NoError(t, err)
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var header, payload map[string]any
	require.NoError(t, json.Unmarshal(headerRaw, &header))
	require.NoError(t, json.Unmarshal(payloadRaw, &payload))
	return header, payload
}

func (e *env) grantRow(grantID string) *model.OAuthGrantEntity {
	e.t.Helper()
	g, err := dao.NewOAuthGrantDao(dao.WithDBGetter(func(c context.Context) *gorm.DB { return e.db.WithContext(c) })).
		GetByID(dbclient.CrossTenantContext(context.Background()), grantID)
	require.NoError(e.t, err)
	return g
}

func (e *env) currentGrantFor(tenantID, personID string, clientKind model.OAuthClientKind, clientID, resourceID string) *model.OAuthGrantEntity {
	e.t.Helper()
	g, err := dao.NewOAuthGrantDao(dao.WithDBGetter(func(c context.Context) *gorm.DB { return e.db.WithContext(c) })).
		GetByUnique(dbclient.ExplicitTenantContext(context.Background(), tenantID), e.issuer, tenantID, personID,
			clientKind, clientID, resourceID)
	require.NoError(e.t, err)
	return g
}

func (e *env) updateGrantFields(grantID string, fields map[string]any) {
	e.t.Helper()
	require.NotEmpty(e.t, fields)
	require.NoError(e.t, e.rawDB().Model(&model.OAuthGrantEntity{}).Where("id = ?", grantID).Updates(fields).Error)
}

// seedCIMDServer 准备一个 TLS CIMD 文档服务器，返回文档 URL 与「允许回环的 SSRF 防护客户端」。
// 仅测试使用：生产默认 HTTPClient 不含 loopback 放行。
func seedCIMDServer(t *testing.T, hits *int32, mutate func(host string, doc map[string]any)) (string, *http.Client) {
	t.Helper()
	var mu sync.Mutex
	var handlerURL string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			mu.Lock()
			*hits++
			mu.Unlock()
		}
		doc := map[string]any{
			"client_id":                  "https://" + r.Host + r.URL.Path,
			"client_name":                "CIMD Test Client",
			"redirect_uris":              []string{"https://cimd-client.example/callback"},
			"token_endpoint_auth_method": "none",
			"grant_types":                []string{"authorization_code", "refresh_token"},
			"response_types":             []string{"code"},
			"application_type":           "native",
			"scope":                      "orders:read offline_access",
		}
		if mutate != nil {
			mutate(r.Host, doc)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	}))
	t.Cleanup(srv.Close)
	handlerURL = srv.URL + "/client.json"

	guarded := o.NewSpecialUseAddressGuardedHTTPClient(o.WithSpecialUseAddressGuardAllowLoopback(netip.MustParseAddr("127.0.0.1")))
	guarded.HTTPClient.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	return handlerURL, guarded.StandardClient()
}

func hostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// mustCIMDConfig 供 CIMD 测试注入 oauthclient.Config。
func mustCIMDConfig(t *testing.T, e *env, hc *http.Client) *oauthclient.Config {
	t.Helper()
	return &oauthclient.Config{DB: e.db, HTTPClient: hc, Now: func() time.Time { return e.now }}
}
