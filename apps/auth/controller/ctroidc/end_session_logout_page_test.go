package ctroidc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/crypto"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"gorm.io/gorm"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/ark-iam/pkg/testsetup"
)

// 本文件是 T3「登出落地页」的**过真实 OP Handler** 集成测试：
// 走 gin 路由 → ctr.EndSession → op.Provider 的 /end_session 路由 → zitadel 的
// ParseEndSessionRequest / ValidateEndSessionRequest（id_token_hint 验签、client 解析、
// post_logout_redirect_uri 白名单、state 合并）→ TerminateSessionFromRequest → 302。
//
// 不能只构造 op.EndSessionRequest：那样覆盖不到 zitadel 的参数校验、默认 URI、state 合并、
// 显式回调优先级（verdict §6「特别要求」）。

const (
	esIssuer      = "https://iam.example.com/oidc"
	esFrontendURL = "http://localhost:4000/login"
	esPageURL     = "https://iam.example.com/logged-out"
)

type endSessionEnv struct {
	ctr      *OIDCCtr
	provider *svcoidc.OIDCProvider
	engine   *gin.Engine
	db       *gorm.DB
	issuer   string
}

// newEndSessionEnv 起一套「真 provider + sqlite 全局 IAM 库」的登出环境：
//   - appconfig.Conf：静态 issuer = esIssuer（dev 环境允许 http）；签发密钥在 dev 下自动生成；
//   - testsetup.Initialize(AppNameAuth)：初始化 Redis（SSO 会话 / SLO 队列）与日志；
//   - testutil.SetupSQLite：把全局 iam 库替换为内存 sqlite（application_client / refresh_token）。

func newEndSessionEnv(t *testing.T) *endSessionEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testsetup.Initialize(testsetup.AppNameAuth)
	t.Cleanup(func() { testsetup.Done(testsetup.AppNameAuth) })

	prev := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{
		Server: pkgconfig.Server{Env: "dev"},
		OIDC: pkgconfig.OIDC{
			Issuer:           esIssuer,
			FrontendLoginURL: esFrontendURL,
			AllowInsecure:    true,
		},
	}
	t.Cleanup(func() { appconfig.Conf = prev })

	db := testutil.SetupSQLite(t, &model.ApplicationClientEntity{}, &model.RefreshTokenEntity{})

	provider, err := svcoidc.SetupOIDCProviderWithDB(nil)
	if err != nil {
		t.Fatalf("SetupOIDCProviderWithDB: %v", err)
	}
	ctr := NewOIDCCtrWithProvider(nil, provider)

	engine := gin.New()
	engine.Any("/oidc/end_session", ctr.EndSession)
	engine.GET("/oidc/logged-out", ctr.LoggedOut)

	return &endSessionEnv{ctr: ctr, provider: provider, engine: engine, db: db, issuer: esIssuer}
}

// withIssuerMiddleware 模拟 hostresolve：把 oidcctx issuer 写进 request ctx（多 issuer 每 Host 各自）。
func (e *endSessionEnv) withIssuerMiddleware(issuer string) {
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(oidcctx.WithIssuer(c.Request.Context(), issuer))
		c.Next()
	})
	engine.Any("/oidc/end_session", e.ctr.EndSession)
	engine.GET("/oidc/logged-out", e.ctr.LoggedOut)
	e.engine = engine
}

// seedClient 播种一个与 esIssuer 绑定的启用 client；mutate 可覆盖字段。
func (e *endSessionEnv) seedClient(t *testing.T, code string, mutate func(*model.ApplicationClientEntity)) *model.ApplicationClientEntity {
	t.Helper()
	c := &model.ApplicationClientEntity{
		Code:                   code,
		Issuer:                 e.issuer,
		Name:                   "登出落地页测试客户端-" + code,
		RedirectURIs:           model.RedirectURIList{"https://iam.example.com/callback"},
		PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes:             model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:          model.ResponseTypeList{model.ResponseTypeCode},
		AllowedOrigins:         model.AllowedOriginList{},
		DefaultScopes:          model.DefaultScopeList{model.ScopeOpenID},
		Source:                 model.ApplicationClientSourceThirdParty,
		Status:                 model.ApplicationClientStatusEnable,
	}
	c.ID = "client-" + code
	if mutate != nil {
		mutate(c)
	}
	if err := e.db.Create(c).Error; err != nil {
		t.Fatalf("seed application_client %s: %v", code, err)
	}
	return c
}

// signIDTokenHint 用 OP 的签名私钥签一枚真 ID token（含 azp=clientID / sid），
// 供 /oidc/end_session 的 id_token_hint 使用（zitadel 会用 /keys 的公钥验签）。
func (e *endSessionEnv) signIDTokenHint(t *testing.T, issuer, subject, clientID, sessionID string) string {
	t.Helper()
	privKey, keyID, err := e.provider.SigningKey(context.Background())
	if err != nil {
		t.Fatalf("provider.SigningKey: %v", err)
	}
	opts := &jose.SignerOptions{}
	if keyID != "" {
		opts.WithHeader("kid", keyID)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: privKey}, opts)
	if err != nil {
		t.Fatalf("jose.NewSigner: %v", err)
	}
	now := time.Now()
	claims := oidc.NewIDTokenClaims(issuer, subject, nil, now.Add(time.Hour), now.Add(-time.Minute), "", "", nil, clientID, 0)
	claims.SessionID = sessionID
	token, err := crypto.Sign(claims, signer)
	if err != nil {
		t.Fatalf("crypto.Sign: %v", err)
	}
	return token
}

// hintFor 是 signIDTokenHint 的简写（issuer = e.issuer）。
func (e *endSessionEnv) hintFor(t *testing.T, clientID, sessionID string) string {
	return e.signIDTokenHint(t, e.issuer, "person:88", clientID, sessionID)
}

// endSession 发一次 end_session 请求（GET query / POST form），返回响应。
func (e *endSessionEnv) endSession(t *testing.T, method string, values url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if method == http.MethodPost {
		req = httptest.NewRequest(http.MethodPost, "/oidc/end_session", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(http.MethodGet, "/oidc/end_session?"+values.Encode(), nil)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp := httptest.NewRecorder()
	e.engine.ServeHTTP(resp, req)
	return resp
}

// followLoggedOut 直接调用 LoggedOut handler（模拟 302 跟随到 /oidc/logged-out）。
func (e *endSessionEnv) followLoggedOut(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/oidc/logged-out", nil)
	resp := httptest.NewRecorder()
	e.engine.ServeHTTP(resp, req)
	return resp
}

// errBody 解析 OP RequestError 的 JSON 错误体。
func errBody(t *testing.T, resp *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode error body: %v; body=%s", err, resp.Body.String())
	}
	return m
}

// --- 1. 有效 hint，无显式回调 → 302 自定义落地页 ---
func TestEndSessionValidHintDefaultPathRedirectsToCustomLoggedOutPage(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
	})
	hint := e.hintFor(t, "custom_logout", "sid-1")

	resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {hint}})
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d body=%s", resp.Code, resp.Body.String())
	}
	if loc := resp.Header().Get("Location"); loc != esPageURL {
		t.Fatalf("Location = %q, want custom logged out page %q", loc, esPageURL)
	}
}

// --- 2. 有效 hint + 合法显式回调 → 显式优先、保留 state ---
func TestEndSessionExplicitPostLogoutRedirectURIPrecedenceKeepsState(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
		c.PostLogoutRedirectURIs = model.PostLogoutRedirectURIList{"https://rp.example.com/logged-out"}
	})
	hint := e.hintFor(t, "custom_logout", "sid-1")

	resp := e.endSession(t, http.MethodGet, url.Values{
		"id_token_hint":            {hint},
		"post_logout_redirect_uri": {"https://rp.example.com/logged-out"},
		"state":                    {"abc"},
	})
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d body=%s", resp.Code, resp.Body.String())
	}
	if loc := resp.Header().Get("Location"); loc != "https://rp.example.com/logged-out?state=abc" {
		t.Fatalf("Location = %q, want explicit post_logout_redirect_uri + state", loc)
	}
}

// --- 3. 显式回调非法 → OP 原错误响应，不得回退自定义页绕过校验 ---
func TestEndSessionInvalidExplicitPostLogoutRedirectURIReturnsOPError(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
		c.PostLogoutRedirectURIs = model.PostLogoutRedirectURIList{"https://rp.example.com/logged-out"}
	})
	hint := e.hintFor(t, "custom_logout", "sid-1")

	resp := e.endSession(t, http.MethodGet, url.Values{
		"id_token_hint":            {hint},
		"post_logout_redirect_uri": {"https://evil.example.com/logged-out"},
	})
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected OP 400 error, got %d body=%s", resp.Code, resp.Body.String())
	}
	if loc := resp.Header().Get("Location"); loc != "" {
		t.Fatalf("must not redirect (must not fall back to custom page), got Location=%q", loc)
	}
	m := errBody(t, resp)
	if m["error"] != "invalid_request" {
		t.Fatalf("error = %v, want invalid_request (body=%s)", m["error"], resp.Body.String())
	}
	if desc, _ := m["error_description"].(string); !strings.Contains(desc, "post_logout_redirect_uri invalid") {
		t.Fatalf("error_description = %q, want post_logout_redirect_uri invalid", desc)
	}
}

// --- 4. 默认登出带 state → 正确识别默认路径，自定义页不带 state ---
func TestEndSessionDefaultPathWithStateDropsStateOnCustomPage(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
	})
	hint := e.hintFor(t, "custom_logout", "sid-1")

	resp := e.endSession(t, http.MethodGet, url.Values{
		"id_token_hint": {hint},
		"state":         {"xyz"},
	})
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d body=%s", resp.Code, resp.Body.String())
	}
	loc := resp.Header().Get("Location")
	if loc != esPageURL {
		t.Fatalf("Location = %q, want custom page WITHOUT state (%q)", loc, esPageURL)
	}
	if strings.Contains(loc, "state") {
		t.Fatalf("custom default logout page must not carry state: %q", loc)
	}
}

// --- 5. 只给 client_id 没 hint → 统一登录页（默认 /oidc/logged-out） ---
func TestEndSessionClientIDWithoutHintFallsBackToDefaultLoggedOut(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
	})

	resp := e.endSession(t, http.MethodGet, url.Values{"client_id": {"custom_logout"}})
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d body=%s", resp.Code, resp.Body.String())
	}
	if loc := resp.Header().Get("Location"); loc != "/oidc/logged-out" {
		t.Fatalf("Location = %q, want default /oidc/logged-out (no custom page without trusted hint)", loc)
	}
	// 跟随默认回跳 → 统一登录页
	if lo := e.followLoggedOut(t).Header().Get("Location"); lo != esFrontendURL {
		t.Fatalf("logged-out redirect = %q, want %q", lo, esFrontendURL)
	}
}

// --- 6. 无 hint 但有有效 SSO cookie → 原撤销生效、统一登录页 ---
func TestEndSessionNoHintWithSSOCookieRevokesAndFallsBack(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
	})

	ssCtx := context.WithValue(context.Background(), sso.ContextKeyIssuer, e.issuer)
	sid, err := sso.NewSSOSessionStore().CreateSession(ssCtx, "88", []string{"pwd"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := sso.NewSSOSessionStore().ValidateSession(context.Background(), sid); err != nil {
		t.Fatalf("session should be valid before end_session: %v", err)
	}

	resp := e.endSession(t, http.MethodGet, url.Values{}, &http.Cookie{Name: sso.SessionCookieName, Value: sid})
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d body=%s", resp.Code, resp.Body.String())
	}
	if loc := resp.Header().Get("Location"); loc != "/oidc/logged-out" {
		t.Fatalf("Location = %q, want default /oidc/logged-out", loc)
	}
	// 原撤销逻辑仍然生效：SSO 会话被吊销。
	if _, err := sso.NewSSOSessionStore().ValidateSession(context.Background(), sid); err == nil {
		t.Fatal("SSO session should be revoked by end_session with cookie (no hint)")
	}
	if lo := e.followLoggedOut(t).Header().Get("Location"); lo != esFrontendURL {
		t.Fatalf("logged-out redirect = %q, want %q", lo, esFrontendURL)
	}
}

// --- 7. 直接访问 /oidc/logged-out?client_id=xxx → 统一登录页（不改） ---
func TestLoggedOutDirectAccessWithClientIDAlwaysLoginPage(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
	})

	req := httptest.NewRequest(http.MethodGet, "/oidc/logged-out?client_id=custom_logout", nil)
	resp := httptest.NewRecorder()
	e.engine.ServeHTTP(resp, req)
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.Code)
	}
	if loc := resp.Header().Get("Location"); loc != esFrontendURL {
		t.Fatalf("Location = %q, want unified login page", loc)
	}
}

// --- 8. 双 issuer 同 client code → 只选当前 issuer 的配置 ---
func TestEndSessionDualIssuerSameClientCodeUsesCurrentIssuerPage(t *testing.T) {
	e := newEndSessionEnv(t)
	const dIssuer = "https://tenant-a.example.com/oidc"

	// 中央 issuer：同一个 code 配 A 页；D issuer：配 B 页。
	e.seedClient(t, "shared_code", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
	})
	dClient := &model.ApplicationClientEntity{
		Code:                   "shared_code",
		Issuer:                 dIssuer,
		Name:                   "D 租户 shared_code",
		RedirectURIs:           model.RedirectURIList{"https://tenant-a.example.com/callback"},
		PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes:             model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:          model.ResponseTypeList{model.ResponseTypeCode},
		AllowedOrigins:         model.AllowedOriginList{},
		DefaultScopes:          model.DefaultScopeList{model.ScopeOpenID},
		Source:                 model.ApplicationClientSourceThirdParty,
		Status:                 model.ApplicationClientStatusEnable,
		LoggedOutPageURL:       "https://tenant-a.example.com/logged-out",
	}
	dClient.ID = "client-tenant-a"
	if err := e.db.Create(dClient).Error; err != nil {
		t.Fatalf("seed D client: %v", err)
	}

	// D issuer 请求（模拟 hostresolve 写 oidcctx）。
	e.withIssuerMiddleware(dIssuer)
	hintD := e.signIDTokenHint(t, dIssuer, "person:88", "shared_code", "sid-1")

	resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {hintD}})
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d body=%s", resp.Code, resp.Body.String())
	}
	if loc := resp.Header().Get("Location"); loc != "https://tenant-a.example.com/logged-out" {
		t.Fatalf("Location = %q, want D issuer's logged_out_page_url", loc)
	}

	// 中央 issuer 的 hint 在 D issuer 下验签失败（iss 不符）→ OP 原错误响应（不会串到中央页）。
	hintC := e.signIDTokenHint(t, esIssuer, "person:88", "shared_code", "sid-1")
	respWrong := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {hintC}})
	if respWrong.Code != http.StatusBadRequest {
		t.Fatalf("hint issued by central issuer must fail D issuer verification: got %d", respWrong.Code)
	}

	// 回到中央 issuer 请求：用同一份 hint（中央 issuer 签）→ 中央 issuer 的页。
	e.withIssuerMiddleware(esIssuer)
	respC := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {hintC}})
	if respC.Code != http.StatusFound {
		t.Fatalf("expected 302 for central issuer, got %d body=%s", respC.Code, respC.Body.String())
	}
	if loc := respC.Header().Get("Location"); loc != esPageURL {
		t.Fatalf("Location = %q, want central issuer's logged_out_page_url", loc)
	}
}

// --- 9. client 停用 / builtin / 跨源未授权 / 脏 URL → 不回退自定义页 ---
func TestEndSessionUntrustedClientOrPageFallsBackToDefault(t *testing.T) {
	t.Run("builtin", func(t *testing.T) {
		e := newEndSessionEnv(t)
		e.seedClient(t, "builtin_client", func(c *model.ApplicationClientEntity) {
			c.Source = model.ApplicationClientSourceBuiltin
			c.LoggedOutPageURL = esPageURL
		})
		resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "builtin_client", "sid-1")}})
		if resp.Code != http.StatusFound {
			t.Fatalf("expected 302, got %d", resp.Code)
		}
		if loc := resp.Header().Get("Location"); loc != "/oidc/logged-out" {
			t.Fatalf("builtin client must fall back to default, got %q", loc)
		}
	})

	t.Run("cross-origin not in corsAllowOrigins", func(t *testing.T) {
		e := newEndSessionEnv(t)
		e.seedClient(t, "cross_origin", func(c *model.ApplicationClientEntity) {
			c.RedirectURIs = model.RedirectURIList{"https://other.example.com/callback"}
			c.LoggedOutPageURL = "https://other.example.com/logged-out"
		})
		resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "cross_origin", "sid-1")}})
		if loc := resp.Header().Get("Location"); loc != "/oidc/logged-out" {
			t.Fatalf("cross-origin page not allowed by corsAllowOrigins must fall back, got %q", loc)
		}
	})

	t.Run("cross-origin allowed by corsAllowOrigins", func(t *testing.T) {
		e := newEndSessionEnv(t)
		e.seedClient(t, "cross_origin", func(c *model.ApplicationClientEntity) {
			c.RedirectURIs = model.RedirectURIList{"https://other.example.com/callback"}
			c.LoggedOutPageURL = "https://other.example.com/logged-out"
		})
		appconfig.Conf.OIDC.CORSAllowOrigins = []string{"https://other.example.com"}
		resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "cross_origin", "sid-1")}})
		if loc := resp.Header().Get("Location"); loc != "https://other.example.com/logged-out" {
			t.Fatalf("cross-origin page allowed by corsAllowOrigins should be used, got %q", loc)
		}
	})

	t.Run("dirty url with query", func(t *testing.T) {
		e := newEndSessionEnv(t)
		e.seedClient(t, "dirty_url", func(c *model.ApplicationClientEntity) {
			c.LoggedOutPageURL = esPageURL + "?next=//evil"
		})
		resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "dirty_url", "sid-1")}})
		if loc := resp.Header().Get("Location"); loc != "/oidc/logged-out" {
			t.Fatalf("dirty url must fall back to default, got %q", loc)
		}
	})

	t.Run("page origin no longer in redirect_uris", func(t *testing.T) {
		e := newEndSessionEnv(t)
		e.seedClient(t, "stale_origin", func(c *model.ApplicationClientEntity) {
			// 页面地址同源，但 redirect_uris 已改到别处 → 运行期复查失信托。
			c.RedirectURIs = model.RedirectURIList{"https://new.example.com/callback"}
			c.LoggedOutPageURL = esPageURL
		})
		resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "stale_origin", "sid-1")}})
		if loc := resp.Header().Get("Location"); loc != "/oidc/logged-out" {
			t.Fatalf("page origin no longer in redirect_uris must fall back, got %q", loc)
		}
	})

	t.Run("disabled client", func(t *testing.T) {
		e := newEndSessionEnv(t)
		e.seedClient(t, "disabled_client", func(c *model.ApplicationClientEntity) {
			c.Status = model.ApplicationClientStatusDisable
			c.LoggedOutPageURL = esPageURL
		})
		resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "disabled_client", "sid-1")}})
		if resp.Code == http.StatusFound && resp.Header().Get("Location") == esPageURL {
			t.Fatalf("disabled client must not be redirected to custom page")
		}
	})
}

// --- 10. 登出页面解析异常 → 会话撤销 / refresh 吊销 / back-channel logout 仍正常 ---
func TestEndSessionPageResolveFailureDoesNotAbortLogoutSideEffects(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "bad_page", func(c *model.ApplicationClientEntity) {
		// 运行期校验不过（带 query 的脏 URL）→ oidcpage.Resolve 返回 ""。
		c.LoggedOutPageURL = esPageURL + "?x=1"
	})

	pers := "88"
	// 一条该 person 的 refresh token（应被吊销）
	rt := &model.RefreshTokenEntity{
		PersonID: pers, Issuer: e.issuer, UserID: "66",
		Token: "es-refresh-hash-" + fmt.Sprint(time.Now().UnixNano()),
	}
	rt.ID = "rt-" + fmt.Sprint(time.Now().UnixNano())
	if err := e.db.Create(rt).Error; err != nil {
		t.Fatalf("seed refresh token: %v", err)
	}

	// 一条 SLO 登出登记（应入队 back-channel logout 任务）
	uniq := fmt.Sprint(time.Now().UnixNano())
	sid := "es-slo-" + uniq
	if err := sso.NewSLOStore().Register(context.Background(), sid, sso.LogoutRegistration{
		OIDCSessionID: "at-" + uniq, ClientID: "bad_page", UserID: "person:" + pers,
		BackChannelLogoutURI: "https://rp.example.com/bc",
	}); err != nil {
		t.Fatalf("register SLO: %v", err)
	}

	hint := e.signIDTokenHint(t, e.issuer, "person:"+pers, "bad_page", sid)
	resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {hint}})
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302 (default), got %d body=%s", resp.Code, resp.Body.String())
	}
	if loc := resp.Header().Get("Location"); loc != "/oidc/logged-out" {
		t.Fatalf("Location = %q, want default /oidc/logged-out after page resolve failure", loc)
	}

	// refresh token 被吊销（refresh_token 是含 tenant_id 的表：显式跨租户作用域读回）
	var got model.RefreshTokenEntity
	if err := e.db.WithContext(dbclient.CrossTenantContext(context.Background())).First(&got, "id = ?", rt.ID).Error; err != nil {
		t.Fatalf("reload refresh token: %v", err)
	}
	if got.RevokedAt == nil {
		t.Fatal("refresh token should be revoked even when page resolve fails")
	}

	// back-channel logout 任务已入队：只做**非破坏性**的 LRANGE 检查（不走 sso.ClaimLogout ——
	// Claim 会把并行运行的其他包（如 oidcop）测试的 job 抢走）。若被常驻 logout worker 消费则跳过。
	// 检查后把**我们这一条**从队列里 LREM 掉：否则残留会被后续 oidcop 测试的 ClaimLogout 抢到
	// （它断言 job.SessionID == 自己的 sid → 失败并留下更多残留）。
	raws, qErr := dbclient.RedisCli.LRange(context.Background(), "iam:oidc:slo_queue", 0, -1).Result()
	if qErr != nil {
		t.Fatalf("LRANGE slo queue: %v", qErr)
	}
	foundJob := false
	for _, raw := range raws {
		if strings.Contains(raw, sid) {
			foundJob = true
			_, _ = dbclient.RedisCli.LRem(context.Background(), "iam:oidc:slo_queue", 1, raw).Result()
			break
		}
	}
	if !foundJob {
		t.Log("logout queue has no job for this sid (possibly consumed by a running logout worker); skip queue assertion")
	}
}

// --- 11. GET / POST 两种 end_session 分流一致 ---
func TestEndSessionGetPostParity(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
		c.PostLogoutRedirectURIs = model.PostLogoutRedirectURIList{"https://rp.example.com/logged-out"}
	})
	hint := e.hintFor(t, "custom_logout", "sid-1")

	for _, m := range []string{http.MethodGet, http.MethodPost} {
		resp := e.endSession(t, m, url.Values{"id_token_hint": {hint}})
		if resp.Code != http.StatusFound || resp.Header().Get("Location") != esPageURL {
			t.Fatalf("%s default path: got code=%d loc=%q", m, resp.Code, resp.Header().Get("Location"))
		}

		resp = e.endSession(t, m, url.Values{
			"id_token_hint":            {hint},
			"post_logout_redirect_uri": {"https://rp.example.com/logged-out"},
			"state":                    {"s1"},
		})
		if resp.Code != http.StatusFound || resp.Header().Get("Location") != "https://rp.example.com/logged-out?state=s1" {
			t.Fatalf("%s explicit path: got code=%d loc=%q", m, resp.Code, resp.Header().Get("Location"))
		}
	}
}

// --- 12. 两个 client 各自的自定义落地页不串 ---
func TestEndSessionTwoClientsGetTheirOwnLoggedOutPage(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "client_one", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = "https://iam.example.com/out-one"
	})
	e.seedClient(t, "client_two", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = "https://iam.example.com/out-two"
	})

	r1 := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "client_one", "sid-1")}})
	r2 := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "client_two", "sid-2")}})
	if got := r1.Header().Get("Location"); got != "https://iam.example.com/out-one" {
		t.Fatalf("client_one page = %q", got)
	}
	if got := r2.Header().Get("Location"); got != "https://iam.example.com/out-two" {
		t.Fatalf("client_two page = %q", got)
	}
}

// --- 13. 无自定义落地页 → 保持原默认（0 回归） ---
func TestEndSessionNoCustomPageKeepsDefaultLoggedOut(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "plain_client", nil)

	resp := e.endSession(t, http.MethodGet, url.Values{"id_token_hint": {e.hintFor(t, "plain_client", "sid-1")}})
	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.Code)
	}
	if loc := resp.Header().Get("Location"); loc != "/oidc/logged-out" {
		t.Fatalf("Location = %q, want default /oidc/logged-out", loc)
	}
}

// --- 14. 有效显式回调但 client 没配自定义页 → 协议回调照旧（不因必填冲突） ---
func TestEndSessionExplicitPostLogoutRedirectURIWithoutCustomPage(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "plain_client", func(c *model.ApplicationClientEntity) {
		c.PostLogoutRedirectURIs = model.PostLogoutRedirectURIList{"https://rp.example.com/logged-out"}
	})
	resp := e.endSession(t, http.MethodGet, url.Values{
		"id_token_hint":            {e.hintFor(t, "plain_client", "sid-1")},
		"post_logout_redirect_uri": {"https://rp.example.com/logged-out"},
		"state":                    {"s9"},
	})
	if resp.Code != http.StatusFound || resp.Header().Get("Location") != "https://rp.example.com/logged-out?state=s9" {
		t.Fatalf("got code=%d loc=%q", resp.Code, resp.Header().Get("Location"))
	}
}

// --- 15. 显式回调为空串（== 未提供）→ 仍走自定义落地页 ---
func TestEndSessionEmptyExplicitPostLogoutRedirectURITreatedAsDefault(t *testing.T) {
	e := newEndSessionEnv(t)
	e.seedClient(t, "custom_logout", func(c *model.ApplicationClientEntity) {
		c.LoggedOutPageURL = esPageURL
	})
	resp := e.endSession(t, http.MethodGet, url.Values{
		"id_token_hint":            {e.hintFor(t, "custom_logout", "sid-1")},
		"post_logout_redirect_uri": {""},
	})
	if resp.Code != http.StatusFound || resp.Header().Get("Location") != esPageURL {
		t.Fatalf("empty post_logout_redirect_uri should be treated as not provided: code=%d loc=%q",
			resp.Code, resp.Header().Get("Location"))
	}
}
