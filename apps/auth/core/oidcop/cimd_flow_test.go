package oidcop_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"authelia.com/provider/oauth2"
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
	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
)

const (
	flowIssuer        = "https://iam.platform.test/oidc"
	flowHost          = "iam.platform.test"
	flowBoundCode     = "cimd_flow_bound"
	flowBoundRedirect = "https://bound.example.com/cb-a"
	flowCIMDRedirect  = "https://bound.example.com/cb-b"
	flowDocRedirect   = "https://doc.example.com/cb-c"
)

type flowOpts struct {
	mutateDoc        func(doc map[string]any)
	mutateBind       func(c *model.ApplicationClientEntity)
	noPolicy         bool
	policyOff        bool
	noTrust          bool
	enforceAppAccess bool
}

type flowEnv struct {
	t        *testing.T
	db       *gorm.DB
	ctr      *ctroidc.OIDCCtr
	provider *svcoidc.OIDCProvider
	engine   *gin.Engine
	docURL   string
	docHits  *int32
	tenantID string
	personID string
	userID   string
	boundID  string
	client   *model.ApplicationClientEntity
}

func newFlowEnv(t *testing.T, opt flowOpts) *flowEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)

	// 配置（签名密钥 / issuer / dev allow insecure），与既有 RFC9207 测试同一装配方式。
	oldConf := appconfig.Conf
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	appconfig.Conf = &pkgconfig.Config{
		Server: pkgconfig.Server{Env: "dev"},
		OIDC: pkgconfig.OIDC{
			Issuer:           flowIssuer,
			AllowInsecure:    true,
			EnforceAppAccess: opt.enforceAppAccess,
			Keys:             []pkgconfig.SigningKeyConfig{{PrivateKeyPEM: string(keyPEM), Active: true}},
		},
	}
	t.Cleanup(func() { appconfig.Conf = oldConf })

	db := testutil.SetupSQLite(t, model.AllEntities()...)
	db.Logger = logger.Default.LogMode(logger.Silent)
	require.NoError(t, model.EnsurePartialUniqueIndexes(db))
	dbGetter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }
	raw := func() *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(context.Background())) }

	oldRedis := dbclient.RedisCli
	mr := miniredis.RunT(t)
	cli := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	dbclient.RedisCli = cli
	t.Cleanup(func() {
		dbclient.RedisCli = oldRedis
		_ = cli.Close()
	})

	// 基础实体。
	now := time.Now()
	tenant := &model.TenantEntity{Code: "flow_tenant", Name: "Flow Tenant", Status: model.TenantStatusActive}
	require.NoError(t, raw().Create(tenant).Error)
	person := &model.PersonEntity{Username: model.StrPtr("flow-user"), Name: "Flow User", Status: model.PersonStatusActive}
	require.NoError(t, raw().Create(person).Error)
	user := &model.UserEntity{
		TenantID: tenant.ID, PersonID: person.ID, UserType: model.UserTypeMember,
		Name: "Flow User", Status: model.UserStatusActive, JoinedAt: &now,
	}
	require.NoError(t, raw().Create(user).Error)
	app := &model.ApplicationEntity{
		Code: "flow_app", Name: "Flow App", Status: model.AppStatusEnable,
		OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: tenant.ID,
		Source: model.AppSourceThirdParty, RoleTemplate: model.RoleTemplateItemList{},
	}
	require.NoError(t, raw().Create(app).Error)

	bound := &model.ApplicationClientEntity{
		TenantID:                tenant.ID,
		AppID:                   app.ID,
		Code:                    flowBoundCode,
		Issuer:                  flowIssuer,
		Name:                    "Flow Bound Client",
		RedirectURIs:            model.RedirectURIList{flowBoundRedirect, flowCIMDRedirect},
		PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
		GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode, model.GrantTypeRefreshToken},
		ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
		AllowedOrigins:          model.AllowedOriginList{},
		RequirePKCE:             model.ClientPKCEPolicyDisable,
		DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID, model.ScopeProfile, model.ScopeEmail, oidc.ScopeOfflineAccess},
		AccessTokenTTL:          600,
		RefreshTokenTTL:         3600,
		Source:                  model.ApplicationClientSourceThirdParty,
		Status:                  model.ApplicationClientStatusEnable,
	}
	if opt.mutateBind != nil {
		opt.mutateBind(bound)
	}
	require.NoError(t, raw().Create(bound).Error)
	if opt.enforceAppAccess {
		require.NoError(t, raw().Create(&model.TenantApplicationEntity{TenantID: tenant.ID, AppID: app.ID, Status: model.TenantApplicationStatusEnable}).Error)
		require.NoError(t, raw().Create(&model.UserApplicationEntity{TenantID: tenant.ID, UserID: user.ID, AppID: app.ID, Status: model.UserApplicationStatusEnable, Source: model.UserApplicationSourceManual}).Error)
	}

	// 真实 HTTPS CIMD 文档站点（仅测试允许回环；生产默认解析器不放行回环）。
	var hits int32
	docSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		doc := map[string]any{
			"client_id":                  "https://" + r.Host + r.URL.Path,
			"client_name":                "CIMD Flow Client",
			"redirect_uris":              []string{flowCIMDRedirect, flowDocRedirect},
			"token_endpoint_auth_method": "none",
			"grant_types":                []string{"authorization_code", "refresh_token"},
			"response_types":             []string{"code"},
			"application_type":           "native",
			"scope":                      "openid profile offline_access",
		}
		if opt.mutateDoc != nil {
			opt.mutateDoc(doc)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	}))
	t.Cleanup(docSrv.Close)
	docURL := docSrv.URL + "/client.json"

	guarded := oauth2.NewSpecialUseAddressGuardedHTTPClient(oauth2.WithSpecialUseAddressGuardAllowLoopback(netip.MustParseAddr("127.0.0.1")))
	guarded.HTTPClient.Transport.(*http.Transport).TLSClientConfig = docSrv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	resolver := oauthclient.NewResolver(oauthclient.Config{DBGetter: dbGetter, HTTPClient: guarded.StandardClient()})

	if !opt.noTrust {
		require.NoError(t, raw().Create(&model.OAuthTrustDomainEntity{
			Domain: "127.0.0.1", Purpose: model.OAuthTrustDomainPurposeCIMD, Status: model.OAuthTrustDomainStatusEnable,
		}).Error)
	}
	if !opt.noPolicy {
		status := model.OAuthCIMDPolicyStatusEnable
		if opt.policyOff {
			status = model.OAuthCIMDPolicyStatusDisable
		}
		require.NoError(t, raw().Create(&model.OAuthCIMDPolicyEntity{
			ClientID: docURL, ApplicationClientID: bound.ID, Status: status,
		}).Error)
	}

	provider, err := svcoidc.SetupOIDCProviderWithDBAndOptions(dbGetter, oidcop.WithCIMDResolver(resolver))
	require.NoError(t, err)
	ctr := ctroidc.NewOIDCCtrWithProvider(dbGetter, provider)

	engine := gin.New()
	// 模拟 appassembly HostResolve：把请求 issuer 写入 oidcctx（op 层由此取请求 issuer）。
	engine.Use(func(ctx *gin.Context) {
		ctx.Request = ctx.Request.WithContext(oidcctx.WithIssuer(ctx.Request.Context(), flowIssuer))
		ctx.Next()
	})
	h := ctr.ProviderHandler()
	engine.GET("/oidc/authorize", h)
	engine.GET("/oidc/authorize/callback", h)
	engine.POST("/oidc/oauth/token", h)
	engine.POST("/oidc/revoke", h)
	engine.GET("/oidc/keys", h)

	return &flowEnv{
		t: t, db: db, ctr: ctr, provider: provider, engine: engine,
		docURL: docURL, docHits: &hits,
		tenantID: tenant.ID, personID: person.ID, userID: user.ID, boundID: bound.ID, client: bound,
	}
}

func (e *flowEnv) get(rawURL string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, rawURL, nil)
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

func (e *flowEnv) postForm(path string, form url.Values) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://"+flowHost+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func newFlowPKCE() (verifier, challenge string) {
	b := make([]byte, 48)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func (e *flowEnv) authorizeURL(clientID, redirectURI, scope, state, verifier string) string {
	_, challenge := newFlowPKCE()
	if verifier != "" {
		sum := sha256.Sum256([]byte(verifier))
		challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {scope},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	return "http://" + flowHost + "/oidc/authorize?" + q.Encode()
}

// completeLogin 驱动真实 provider：authorize（302 到登录页）→ 直接完成 AuthRequest（等价
// 登录成功）→ 回调换授权码 → 返回 code 与 state。
func (e *flowEnv) completeLogin(clientID, redirectURI, scope, state string) (code, verifier string) {
	e.t.Helper()
	verifier, _ = newFlowPKCE()
	w := e.get(e.authorizeURL(clientID, redirectURI, scope, state, verifier))
	require.True(e.t, w.Code == http.StatusFound || w.Code == http.StatusSeeOther, "authorize should redirect to login, got %d: %s", w.Code, w.Body.String())
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(e.t, err)
	authRequestID := loc.Query().Get("authRequestID")
	require.NotEmpty(e.t, authRequestID, "login redirect missing authRequestID: %s", loc.String())

	ctx := op.ContextWithIssuer(context.Background(), flowIssuer)
	require.NoError(e.t, e.provider.Storage.CompleteAuthRequest(ctx, authRequestID,
		oidcop.BuildSubject(e.personID), time.Now(), []string{"pwd"}, "", e.tenantID, true))

	cb := e.get("http://" + flowHost + "/oidc/authorize/callback?id=" + url.QueryEscape(authRequestID))
	require.Equal(e.t, http.StatusFound, cb.Code, "callback body: %s", cb.Body.String())
	cbLoc, err := url.Parse(cb.Header().Get("Location"))
	require.NoError(e.t, err)
	require.Equal(e.t, "code", cbLoc.Query().Get("response_type")+"code")
	require.Equal(e.t, state, cbLoc.Query().Get("state"))
	require.Equal(e.t, flowIssuer, cbLoc.Query().Get("iss"))
	code = cbLoc.Query().Get("code")
	require.NotEmpty(e.t, code)
	return code, verifier
}

func (e *flowEnv) exchangeCode(clientID, redirectURI, code, verifier string) (int, map[string]any) {
	e.t.Helper()
	return e.postForm("/oidc/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	})
}

func decodeJWTClaims(t *testing.T, raw string) map[string]any {
	t.Helper()
	parts := strings.Split(raw, ".")
	require.Len(t, parts, 3)
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(payload, &m))
	return m
}

func audList(m map[string]any) []string {
	switch v := m["aud"].(type) {
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func scopeSet(raw string) map[string]bool {
	out := map[string]bool{}
	for _, s := range strings.Fields(raw) {
		out[s] = true
	}
	return out
}

func (e *flowEnv) refresh(clientID, refreshToken string) (int, map[string]any) {
	e.t.Helper()
	return e.postForm("/oidc/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {refreshToken},
	})
}

// TestV6_V11_OldOIDCCIMDFullFlow 覆盖 V6/V11 旧 OIDC 的 CIMD 策略绑定完整 HTTP 链路：
// authorize → 登录完成 → code → token（ID Token aud=URL / iss=平台 issuer）→ refresh → revoke；
// 以及 scope / grant / redirect / TTL 交集与全部默认拒绝路径。
func TestV6_V11_OldOIDCCIMDFullFlow(t *testing.T) {
	e := newFlowEnv(t, flowOpts{})
	const scope = "openid profile offline_access"

	code, verifier := e.completeLogin(e.docURL, flowCIMDRedirect, scope, "flow-state")
	status, tok := e.exchangeCode(e.docURL, flowCIMDRedirect, code, verifier)
	require.Equal(t, http.StatusOK, status, "token response: %v", tok)
	accessToken, _ := tok["access_token"].(string)
	idToken, _ := tok["id_token"].(string)
	refreshToken, _ := tok["refresh_token"].(string)
	require.NotEmpty(t, accessToken)
	require.NotEmpty(t, idToken)
	require.NotEmpty(t, refreshToken, "offline_access + refresh_token grant must issue refresh token")

	// ID Token：aud = URL client_id；iss = 平台 issuer；sub = person:<id>。
	idClaims := decodeJWTClaims(t, idToken)
	require.Equal(t, []string{e.docURL}, audList(idClaims), "ID Token aud must be the URL client_id")
	require.Equal(t, flowIssuer, idClaims["iss"])
	require.Equal(t, oidcop.BuildSubject(e.personID), idClaims["sub"])
	// Access Token：iss / aud / scope / TTL（绑定策略 600s）。
	atClaims := decodeJWTClaims(t, accessToken)
	require.Equal(t, []string{e.docURL}, audList(atClaims), "access token aud must remain URL client_id")
	require.Equal(t, flowIssuer, atClaims["iss"])
	// 旧 OIDC access token 不携带 scope claim（既有行为）；scope 交集由 authorize 拒绝
	// email（文档未声明）与 offline_access 触发 refresh token 共同验证。
	require.Equal(t, e.tenantID, atClaims["tenant_id"])
	require.Equal(t, e.personID, atClaims["person_id"])
	require.Equal(t, e.userID, atClaims["user_id"])
	exp := int64(atClaims["exp"].(float64))
	iat := int64(atClaims["iat"].(float64))
	require.LessOrEqual(t, exp-iat, int64(600), "access token TTL must follow bound policy")
	require.Greater(t, exp-iat, int64(500))
	// Refresh token 落库：application_client_id = 绑定 client 主键，TTL 绑定策略 3600s。
	var row model.RefreshTokenEntity
	require.NoError(t, e.db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Where("application_client_id = ?", e.boundID).Take(&row).Error)
	require.WithinDuration(t, time.Now().Add(3600*time.Second), *row.ExpiredAt, 2*time.Minute)
	require.Equal(t, e.docURL, atClaims["aud"].([]any)[0])

	// 刷新：同一 URL client_id 认证，ID Token aud 仍为 URL。
	status, tok2 := e.refresh(e.docURL, refreshToken)
	require.Equal(t, http.StatusOK, status, "refresh response: %v", tok2)
	id2, _ := tok2["id_token"].(string)
	require.NotEmpty(t, id2)
	require.Equal(t, []string{e.docURL}, audList(decodeJWTClaims(t, id2)), "refreshed ID Token aud must stay URL")
	require.Equal(t, flowIssuer, decodeJWTClaims(t, id2)["iss"])
	rotatedRefresh, _ := tok2["refresh_token"].(string)
	require.NotEmpty(t, rotatedRefresh)
	require.NotEqual(t, refreshToken, rotatedRefresh)

	// 撤销最新 refresh（client_id=URL）→ 再次刷新失败。
	status, _ = e.postForm("/oidc/revoke", url.Values{
		"client_id": {e.docURL}, "token": {rotatedRefresh}, "token_type_hint": {"refresh_token"},
	})
	require.Equal(t, http.StatusOK, status)
	status, body := e.refresh(e.docURL, rotatedRefresh)
	require.GreaterOrEqual(t, status, 400)
	require.NotEmpty(t, body["error"])

	// --- scope 交集：文档未声明的 email 不得授权 ---
	verifier, _ = newFlowPKCE()
	w := e.get(e.authorizeURL(e.docURL, flowCIMDRedirect, "openid email", "scope-state", verifier))
	require.Equal(t, http.StatusFound, w.Code, "body: %s", w.Body.String())
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "invalid_scope", loc.Query().Get("error"), "email not declared by CIMD document must be rejected")
	require.Equal(t, "scope-state", loc.Query().Get("state"))
	require.Equal(t, flowIssuer, loc.Query().Get("iss"))

	// --- redirect 交集：仅 [B]（绑定 [A,B] ∩ 文档 [B,C]）---
	for _, bad := range []string{flowBoundRedirect, flowDocRedirect} {
		w = e.get(e.authorizeURL(e.docURL, bad, "openid", "redirect-state", ""))
		require.GreaterOrEqual(t, w.Code, 400, "redirect %s outside intersection must be rejected, got %d", bad, w.Code)
		require.Empty(t, w.Header().Get("Location"))
	}
}

// TestV6_OldOIDCCIMDGrantIntersection 覆盖 grant_types 交集：任一方不含 refresh_token 都不发 refresh token。
func TestV6_OldOIDCCIMDGrantIntersection(t *testing.T) {
	cases := []struct {
		name string
		opt  flowOpts
	}{
		{"doc_without_refresh", flowOpts{mutateDoc: func(d map[string]any) {
			d["grant_types"] = []string{"authorization_code"}
		}}},
		{"bound_without_refresh", flowOpts{mutateBind: func(c *model.ApplicationClientEntity) {
			c.GrantTypes = model.GrantTypeList{model.GrantTypeAuthorizationCode}
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newFlowEnv(t, tc.opt)
			code, verifier := e.completeLogin(e.docURL, flowCIMDRedirect, "openid profile offline_access", "grant-state")
			status, tok := e.exchangeCode(e.docURL, flowCIMDRedirect, code, verifier)
			require.Equal(t, http.StatusOK, status, "token response: %v", tok)
			require.NotEmpty(t, tok["id_token"])
			require.Empty(t, tok["refresh_token"], "refresh_token must not be issued when grant_types intersection lacks refresh_token")
		})
	}
}

// TestV6_OldOIDCCIMDPolicyRejects 在 HTTP 层验证无策略 / 停用 / 绑定 client 停用 / 信任域缺失 /
// 非法文档都被拒绝（不回退注册表、不放宽），且 client_credentials 不因 CIMD 放宽。
func TestV6_OldOIDCCIMDPolicyRejects(t *testing.T) {
	cases := []struct {
		name string
		opt  flowOpts
	}{
		{"no_policy", flowOpts{noPolicy: true}},
		{"policy_disabled", flowOpts{policyOff: true}},
		{"trust_domain_missing", flowOpts{noTrust: true}},
		{"bound_client_disabled", flowOpts{mutateBind: func(c *model.ApplicationClientEntity) {
			c.Status = model.ApplicationClientStatusDisable
		}}},
		{"doc_client_id_mismatch", flowOpts{mutateDoc: func(d map[string]any) {
			d["client_id"] = "https://other.example.com/client.json"
		}}},
		{"doc_auth_method_secret", flowOpts{mutateDoc: func(d map[string]any) {
			d["token_endpoint_auth_method"] = "client_secret_basic"
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newFlowEnv(t, tc.opt)
			w := e.get(e.authorizeURL(e.docURL, flowCIMDRedirect, "openid profile", "reject-state", ""))
			require.GreaterOrEqual(t, w.Code, 400, "authorize must reject, got %d location=%s", w.Code, w.Header().Get("Location"))
			require.Empty(t, w.Header().Get("Location"), "unknown/untrusted CIMD client must not receive a redirect")
		})
	}

	// client_credentials 不因 CIMD 放宽：URL client 无 client_secret → invalid_client。
	e := newFlowEnv(t, flowOpts{})
	status, body := e.postForm("/oidc/oauth/token", url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {e.docURL},
		"client_secret": {"not-a-secret"},
	})
	require.GreaterOrEqual(t, status, 400)
	require.NotEmpty(t, body["error"])
	require.Empty(t, body["access_token"])
}

// TestV6_OldOIDCCIMDPKCEEnforced 覆盖 CIMD 旧 OIDC 强制 S256 PKCE（即使绑定的注册 client
// 自身 require_pkce=disable）。
func TestV6_OldOIDCCIMDPKCEEnforced(t *testing.T) {
	e := newFlowEnv(t, flowOpts{})

	// 缺 code_challenge → invalid_request。
	q := url.Values{
		"response_type": {"code"}, "client_id": {e.docURL}, "redirect_uri": {flowCIMDRedirect},
		"scope": {"openid"}, "state": {"pkce-missing"},
	}
	w := e.get("http://" + flowHost + "/oidc/authorize?" + q.Encode())
	require.True(t, w.Code == http.StatusFound || w.Code == http.StatusBadRequest || w.Code == http.StatusSeeOther, "status: %d body:%s", w.Code, w.Body.String())
	if loc := w.Header().Get("Location"); loc != "" {
		u, err := url.Parse(loc)
		require.NoError(t, err)
		require.Equal(t, "invalid_request", u.Query().Get("error"))
	}

	// plain method → invalid_request。
	verifier, _ := newFlowPKCE()
	q.Set("code_challenge", verifier)
	q.Set("code_challenge_method", "plain")
	w = e.get("http://" + flowHost + "/oidc/authorize?" + q.Encode())
	if loc := w.Header().Get("Location"); loc != "" {
		u, err := url.Parse(loc)
		require.NoError(t, err)
		require.Equal(t, "invalid_request", u.Query().Get("error"))
	} else {
		require.GreaterOrEqual(t, w.Code, 400)
	}

	// 错误 code_verifier → invalid_grant。
	code, goodVerifier := e.completeLogin(e.docURL, flowCIMDRedirect, "openid profile", "pkce-verifier")
	status, body := e.exchangeCode(e.docURL, flowCIMDRedirect, code, goodVerifier+"x")
	require.GreaterOrEqual(t, status, 400)
	require.Equal(t, "invalid_grant", body["error"])
}

// TestV6_OldOIDCRegisteredClientRegression 覆盖接入 CIMD 后预注册 client 的旧 OIDC 行为不变。
func TestV6_OldOIDCRegisteredClientRegression(t *testing.T) {
	e := newFlowEnv(t, flowOpts{})
	// 直接用绑定的注册 client 身份（code=flowBoundCode；redirect A；AllowEmail 等既有语义）。
	code, verifier := e.completeLogin(flowBoundCode, flowBoundRedirect, "openid profile email offline_access", "reg-state")
	status, tok := e.exchangeCode(flowBoundCode, flowBoundRedirect, code, verifier)
	require.Equal(t, http.StatusOK, status, "registered token response: %v", tok)
	idToken := tok["id_token"].(string)
	require.Equal(t, []string{flowBoundCode}, audList(decodeJWTClaims(t, idToken)), "registered ID Token aud = registered client_id")
	require.NotEmpty(t, tok["refresh_token"])
}

// TestV6_OldOIDCCIMDTokenAppAccessGate 覆盖 appAccessTokenGate：开启 enforceAppAccess 后，
// CIMD URL client 的令牌签发按绑定 client 的 app_id 校验成员应用准入（与注册 client 同判定）。
func TestV6_OldOIDCCIMDTokenAppAccessGate(t *testing.T) {
	e := newFlowEnv(t, flowOpts{enforceAppAccess: true})

	// 准入存在：CIMD 流程成功（appAccessTokenGate 经 resolveClientAppID → 绑定 app → CheckUsable）。
	code, verifier := e.completeLogin(e.docURL, flowCIMDRedirect, "openid profile offline_access", "gate-ok")
	status, tok := e.exchangeCode(e.docURL, flowCIMDRedirect, code, verifier)
	require.Equal(t, http.StatusOK, status, "token response: %v", tok)
	refreshToken := tok["refresh_token"].(string)

	// 撤销用户应用准入：刷新令牌的实时准入拒绝（invalid_grant）。
	require.NoError(t, e.db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Model(&model.UserApplicationEntity{}).
		Where("tenant_id = ? AND user_id = ? AND app_id = ?", e.tenantID, e.userID, e.client.AppID).
		Update("status", model.UserApplicationStatusDisable).Error)
	status, body := e.refresh(e.docURL, refreshToken)
	require.GreaterOrEqual(t, status, 400, "body: %v", body)
	require.NotEmpty(t, body["error"])

	// 重新准入后，新授权码换码成功（appAccessTokenGate 使用绑定 app）。
	require.NoError(t, e.db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Model(&model.UserApplicationEntity{}).
		Where("tenant_id = ? AND user_id = ? AND app_id = ?", e.tenantID, e.userID, e.client.AppID).
		Update("status", model.UserApplicationStatusEnable).Error)
	code2, verifier2 := e.completeLogin(e.docURL, flowCIMDRedirect, "openid profile", "gate-ok-2")
	status, tok2 := e.exchangeCode(e.docURL, flowCIMDRedirect, code2, verifier2)
	require.Equal(t, http.StatusOK, status, "token response after re-grant: %v", tok2)
}
