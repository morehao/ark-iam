package ctroidc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/dto/dtooidc"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/sso"
)

type fakeOIDCAuthSvc struct {
	completeLogin          func(ctx context.Context, req *dtooidc.OIDCLoginReq) (*dtooidc.OIDCLoginResp, error)
	selectTenant           func(ctx context.Context, authRequestID string, tenantID string) (*dtooidc.OIDCLoginResp, error)
	completeLoginBySession func(ctx context.Context, authRequestID string, sessionID string) (string, error)
	registerPerson         func(ctx context.Context, req *dtooidc.RegisterPersonReq) (*dtooidc.RegisterPersonResp, error)
	createTenant           func(ctx context.Context, req *dtooidc.CreateTenantReq) (*dtooidc.CreateTenantResp, error)
	changePassword         func(ctx context.Context, req *dtooidc.OIDCChangePasswordReq) error
	loginConfig            func(ctx context.Context, authRequestID string) (*dtooidc.OIDCLoginConfigResp, error)
	resolveLoginPageURL    func(ctx context.Context, authRequestID string) string
	// resolveNoAppAccessPageURL 对应 svcoidc.OIDCAuthSvc.ResolveNoAppAccessPageURL；
	// 未设置 → 返回 ""（等价于未配置自定义 403 页 → 原 403 + noAppAccessHTML）。
	resolveNoAppAccessPageURL func(ctx context.Context, authRequestID string) string
}

func (f *fakeOIDCAuthSvc) CompleteLogin(ctx context.Context, req *dtooidc.OIDCLoginReq) (*dtooidc.OIDCLoginResp, error) {
	return f.completeLogin(ctx, req)
}

func (f *fakeOIDCAuthSvc) SelectTenant(ctx context.Context, operator objidentity.Operator, authRequestID string, tenantID string) (*dtooidc.OIDCLoginResp, error) {
	if f.selectTenant != nil {
		return f.selectTenant(ctx, authRequestID, tenantID)
	}
	return nil, errors.New("selectTenant not implemented in fake")
}

func (f *fakeOIDCAuthSvc) CompleteLoginBySession(ctx context.Context, operator objidentity.Operator, authRequestID string, sessionID string) (string, error) {
	if f.completeLoginBySession != nil {
		return f.completeLoginBySession(ctx, authRequestID, sessionID)
	}
	return "", nil
}

func (f *fakeOIDCAuthSvc) RegisterPerson(ctx context.Context, req *dtooidc.RegisterPersonReq) (*dtooidc.RegisterPersonResp, error) {
	if f.registerPerson != nil {
		return f.registerPerson(ctx, req)
	}
	return nil, errors.New("registerPerson not implemented in fake")
}

func (f *fakeOIDCAuthSvc) CreateTenant(ctx context.Context, req *dtooidc.CreateTenantReq) (*dtooidc.CreateTenantResp, error) {
	if f.createTenant != nil {
		return f.createTenant(ctx, req)
	}
	return nil, errors.New("createTenant not implemented in fake")
}

func (f *fakeOIDCAuthSvc) ChangePassword(ctx context.Context, req *dtooidc.OIDCChangePasswordReq) error {
	if f.changePassword != nil {
		return f.changePassword(ctx, req)
	}
	return errors.New("changePassword not implemented in fake")
}

func (f *fakeOIDCAuthSvc) LoginConfig(ctx context.Context, authRequestID string) (*dtooidc.OIDCLoginConfigResp, error) {
	if f.loginConfig != nil {
		return f.loginConfig(ctx, authRequestID)
	}
	return nil, errors.New("loginConfig not implemented in fake")
}

func (f *fakeOIDCAuthSvc) ResolveLoginPageURL(ctx context.Context, authRequestID string) string {
	if f.resolveLoginPageURL != nil {
		return f.resolveLoginPageURL(ctx, authRequestID)
	}
	return ""
}

func (f *fakeOIDCAuthSvc) ResolveNoAppAccessPageURL(ctx context.Context, authRequestID string) string {
	if f.resolveNoAppAccessPageURL != nil {
		return f.resolveNoAppAccessPageURL(ctx, authRequestID)
	}
	return ""
}

func TestLoginReturnsContinueURLOnSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{completeLogin: func(ctx context.Context, req *dtooidc.OIDCLoginReq) (*dtooidc.OIDCLoginResp, error) {
		return &dtooidc.OIDCLoginResp{ContinueURL: "http://localhost:8099/oidc/authorize/callback?id=ar-1"}, nil
	}}}
	engine.POST("/oidc/login", ctr.Login)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login", bytes.NewReader([]byte(`{"authRequestID":"ar-1","identifier":"person@example.com","password":"Password1"}`)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	var body struct {
		Code int `json:"code"`
		Data struct {
			ContinueURL string `json:"continueURL"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code != 0 {
		t.Fatalf("expected success, got code %d body=%s", body.Code, resp.Body.String())
	}
	if body.Data.ContinueURL != "http://localhost:8099/oidc/authorize/callback?id=ar-1" {
		t.Fatalf("unexpected continueURL: %q", body.Data.ContinueURL)
	}
}

func TestLoginReturnsErrorOnServiceFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{completeLogin: func(ctx context.Context, req *dtooidc.OIDCLoginReq) (*dtooidc.OIDCLoginResp, error) {
		return nil, errors.New("login failed")
	}}}
	engine.POST("/oidc/login", ctr.Login)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login", bytes.NewReader([]byte(`{"authRequestID":"ar-1","identifier":"person@example.com","password":"Password1"}`)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code != -1 {
		t.Fatalf("expected fail code -1, got %d body=%s", body.Code, resp.Body.String())
	}
}

func TestSelectTenantReturnsContinueURLOnSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{selectTenant: func(ctx context.Context, authRequestID string, tenantID string) (*dtooidc.OIDCLoginResp, error) {
		if authRequestID != "ar-1" || tenantID != "7" {
			t.Fatalf("unexpected args authRequestID=%q tenantID=%s", authRequestID, tenantID)
		}
		return &dtooidc.OIDCLoginResp{ContinueURL: "http://localhost:8099/oidc/authorize/callback?id=ar-1", TenantID: "7"}, nil
	}}}
	engine.POST("/oidc/login/selectTenant", ctr.SelectTenant)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login/selectTenant", bytes.NewReader([]byte(`{"authRequestID":"ar-1","tenantID":"7"}`)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	var body struct {
		Code int `json:"code"`
		Data struct {
			ContinueURL string `json:"continueURL"`
			TenantID    string `json:"tenantID"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code != 0 {
		t.Fatalf("expected success, got code %d body=%s", body.Code, resp.Body.String())
	}
	if body.Data.ContinueURL != "http://localhost:8099/oidc/authorize/callback?id=ar-1" {
		t.Fatalf("unexpected continueURL: %q", body.Data.ContinueURL)
	}
	if body.Data.TenantID != "7" {
		t.Fatalf("expected tenantID 7, got %s", body.Data.TenantID)
	}
}

func TestSelectTenantSetsSSOCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{}
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{selectTenant: func(ctx context.Context, authRequestID string, tenantID string) (*dtooidc.OIDCLoginResp, error) {
		return &dtooidc.OIDCLoginResp{ContinueURL: "http://localhost:8099/oidc/authorize/callback?id=ar-1", TenantID: "7", SessionID: "session-1"}, nil
	}}}
	engine.POST("/oidc/login/selectTenant", ctr.SelectTenant)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login/selectTenant", bytes.NewReader([]byte(`{"authRequestID":"ar-1","tenantID":"7"}`)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	setCookie := resp.Header().Get("Set-Cookie")
	if !strings.Contains(setCookie, "iam_sso_session=session-1") {
		t.Fatalf("expected iam_sso_session cookie on SelectTenant, got %q", setCookie)
	}
}

func TestSelectTenantReturnsErrorOnInvalidTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{selectTenant: func(ctx context.Context, authRequestID string, tenantID string) (*dtooidc.OIDCLoginResp, error) {
		return nil, errors.New("tenant not allowed")
	}}}
	engine.POST("/oidc/login/selectTenant", ctr.SelectTenant)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login/selectTenant", bytes.NewReader([]byte(`{"authRequestID":"ar-1","tenantID":99}`)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code == 0 {
		t.Fatalf("expected fail code, got body=%s", resp.Body.String())
	}
}

func TestLoginSetsSSOCookieWithoutDomainByDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{}
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{completeLogin: func(ctx context.Context, req *dtooidc.OIDCLoginReq) (*dtooidc.OIDCLoginResp, error) {
		return &dtooidc.OIDCLoginResp{ContinueURL: "http://localhost:8099/oidc/authorize/callback?id=ar-1", SessionID: "session-1"}, nil
	}}}
	engine.POST("/oidc/login", ctr.Login)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login", bytes.NewReader([]byte(`{"authRequestID":"ar-1","identifier":"person@example.com","password":"Password1"}`)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	setCookie := resp.Header().Get("Set-Cookie")
	if !strings.Contains(setCookie, "iam_sso_session=session-1") {
		t.Fatalf("expected iam_sso_session cookie, got %q", setCookie)
	}
	if strings.Contains(setCookie, "Domain=") {
		t.Fatalf("expected host-only cookie without Domain by default, got %q", setCookie)
	}
}

func TestLoginSetsSSOCookieWithConfiguredDomain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{CookieDomain: "example.com"}}
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{completeLogin: func(ctx context.Context, req *dtooidc.OIDCLoginReq) (*dtooidc.OIDCLoginResp, error) {
		return &dtooidc.OIDCLoginResp{ContinueURL: "http://localhost:8099/oidc/authorize/callback?id=ar-1", SessionID: "session-1"}, nil
	}}}
	engine.POST("/login", ctr.Login)

	reqBody := strings.NewReader(`{"authRequestID":"ar-1","identifier":"demo","password":"pass"}`)
	req := httptest.NewRequest(http.MethodPost, "/login", reqBody)
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	engine.ServeHTTP(resp, req)

	setCookie := resp.Header().Get("Set-Cookie")
	if !strings.Contains(setCookie, "Domain=example.com") {
		t.Fatalf("expected cookie to use configured domain, got %q", setCookie)
	}
}

func TestLoginSetsSSOCookieWhenConfigIsNil(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = nil
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{completeLogin: func(ctx context.Context, req *dtooidc.OIDCLoginReq) (*dtooidc.OIDCLoginResp, error) {
		return &dtooidc.OIDCLoginResp{ContinueURL: "http://localhost:8099/oidc/authorize/callback?id=ar-1", SessionID: "session-1"}, nil
	}}}
	engine.POST("/login", ctr.Login)

	reqBody := strings.NewReader(`{"authRequestID":"ar-1","identifier":"demo","password":"pass"}`)
	req := httptest.NewRequest(http.MethodPost, "/login", reqBody)
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("expected status 200 without config panic, got %d", resp.Code)
	}
	setCookie := resp.Header().Get("Set-Cookie")
	if !strings.Contains(setCookie, "iam_sso_session=session-1") {
		t.Fatalf("expected iam_sso_session cookie, got %q", setCookie)
	}
	if strings.Contains(setCookie, "Domain=") {
		t.Fatalf("expected host-only cookie when config is nil, got %q", setCookie)
	}
}

func TestLoginConfigReturnsAllowPersonCreateTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{loginConfig: func(ctx context.Context, authRequestID string) (*dtooidc.OIDCLoginConfigResp, error) {
		return &dtooidc.OIDCLoginConfigResp{AllowPersonCreateTenant: true}, nil
	}}}
	engine.POST("/oidc/login-config", ctr.LoginConfig)

	reqBody := strings.NewReader(`{"authRequestID":"ar-1"}`)
	req := httptest.NewRequest(http.MethodPost, "/oidc/login-config", reqBody)
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	engine.ServeHTTP(resp, req)

	var body struct {
		Code int `json:"code"`
		Data struct {
			AllowPersonCreateTenant bool `json:"allowPersonCreateTenant"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code != 0 {
		t.Fatalf("expected code 0, got %d", body.Code)
	}
	if !body.Data.AllowPersonCreateTenant {
		t.Fatal("expected allowPersonCreateTenant=true in response")
	}
}

func TestLoginConfigMissingAuthRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{}}
	engine.POST("/oidc/login-config", ctr.LoginConfig)

	reqBody := strings.NewReader(`{}`)
	req := httptest.NewRequest(http.MethodPost, "/oidc/login-config", reqBody)
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	engine.ServeHTTP(resp, req)

	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code == 0 {
		t.Fatal("expected non-zero code for missing authRequestID")
	}
}

// TestSSOLoginRendersNoAppAccessPage 无应用准入（AC-5）：
// 静默登录因「本客户端应用下没有任何有准入的租户」被拒时，必须直接渲染无权限页（403），
// **不得**清 cookie 跳回登录页——重新登录仍是同一结论，会形成登录死循环。
func TestSSOLoginRendersNoAppAccessPage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{completeLoginBySession: func(ctx context.Context, authRequestID string, sessionID string) (string, error) {
		return "", svcoidc.ErrSilentLoginNoAppAccess
	}}}
	engine.GET("/oidc/sso", ctr.SSOLogin)

	req := httptest.NewRequest(http.MethodGet, "/oidc/sso?authRequestID=ar-1", nil)
	req.AddCookie(&http.Cookie{Name: sso.SessionCookieName, Value: "session-1"})
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 no-permission page, got %d body=%s", resp.Code, resp.Body.String())
	}
	if ct := resp.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("expected html content type, got %q", ct)
	}
	if !strings.Contains(resp.Body.String(), "你暂无该应用的访问权限") {
		t.Fatalf("expected no-permission copy, got %s", resp.Body.String())
	}
	if loc := resp.Header().Get("Location"); loc != "" {
		t.Fatalf("must not redirect to login page (login loop), got Location=%q", loc)
	}
	if sc := resp.Header().Get("Set-Cookie"); strings.Contains(sc, sso.SessionCookieName) {
		t.Fatalf("must keep SSO session cookie untouched, got Set-Cookie=%q", sc)
	}
}

// TestSSOLoginRedirectsToLoginOnOtherSilentLoginFailures 对照用例：
// 其它静默登录失败（prompt=login / max_age 超期 / 会话失效）仍走「清 cookie 回登录页」——
// 那是正确处置（重新认证可能通过），不能被无权限页的分支吞掉。
func TestSSOLoginRedirectsToLoginOnOtherSilentLoginFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{
		OIDC: pkgconfig.OIDC{FrontendLoginURL: "http://localhost:4000/oidc/login"},
	}
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{completeLoginBySession: func(ctx context.Context, authRequestID string, sessionID string) (string, error) {
		return "", errors.New("silent login not allowed")
	}}}
	engine.GET("/oidc/sso", ctr.SSOLogin)

	req := httptest.NewRequest(http.MethodGet, "/oidc/sso?authRequestID=ar-1", nil)
	req.AddCookie(&http.Cookie{Name: sso.SessionCookieName, Value: "session-1"})
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302 back to login page, got %d", resp.Code)
	}
	if loc := resp.Header().Get("Location"); !strings.Contains(loc, "http://localhost:4000/oidc/login") {
		t.Fatalf("expected redirect to login page, got %q", loc)
	}
	if sc := resp.Header().Get("Set-Cookie"); !strings.Contains(sc, sso.SessionCookieName) {
		t.Fatalf("expected SSO session cookie to be cleared, got Set-Cookie=%q", sc)
	}
}

// TestLoginPageURLFollowsRequestIssuer 多 issuer：登录页地址必须跟随请求 Host 的 issuer（D 域），
// 否则 D 域登录被弹到中央登录页 → 回调 issuer=中央 → client not found。
func TestLoginPageURLFollowsRequestIssuer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{FrontendLoginURL: "https://iam.example.com/login"}}

	// 无 issuer 上下文（平台中央/单 issuer）→ 回落全局 frontendLoginURL
	ctx0, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx0.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	if got := loginPageURL(ctx0); got != "https://iam.example.com/login" {
		t.Fatalf("无 issuer 应回落 frontendLoginURL，got %q", got)
	}

	// 携带 D 域 issuer 上下文 → 派生 {D 域}/login
	ctxD, _ := gin.CreateTestContext(httptest.NewRecorder())
	reqD := httptest.NewRequest(http.MethodGet, "/", nil)
	reqD = reqD.WithContext(oidcctx.WithIssuer(reqD.Context(), "https://tenant-a.example.com/oidc"))
	ctxD.Request = reqD
	if got := loginPageURL(ctxD); got != "https://tenant-a.example.com/login" {
		t.Fatalf("D 域 issuer 应派生自身域 /login，got %q", got)
	}

	// 中央（静态）issuer：登录门户是独立部署的 login-web，必须用 oidc.frontendLoginURL，
	// 不能按 issuer 派生（本地 dev 的 issuer 在 :8100、login-web 在 :4000 —— #143 后的回归）。
	config.Conf.OIDC.Issuer = "https://iam.example.com/oidc"
	ctxC, _ := gin.CreateTestContext(httptest.NewRecorder())
	reqC := httptest.NewRequest(http.MethodGet, "/", nil)
	reqC = reqC.WithContext(oidcctx.WithIssuer(reqC.Context(), "https://iam.example.com/oidc"))
	ctxC.Request = reqC
	if got := loginPageURL(ctxC); got != "https://iam.example.com/login" {
		t.Fatalf("中央 issuer 应走 frontendLoginURL，got %q", got)
	}
}

// TestSSOLoginNoCookieUsesCustomLoginPageURL 无 Cookie 分支：client 配了自定义登录页 →
// 302 到 ResolveLoginPageURL 返回的地址（已带 authRequestID），不再走统一登录页。
func TestSSOLoginNoCookieUsesCustomLoginPageURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{FrontendLoginURL: "http://localhost:4000/oidc/login"}}
	var gotAuthRequestID string
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{resolveLoginPageURL: func(ctx context.Context, authRequestID string) string {
		gotAuthRequestID = authRequestID
		return "https://custom.example.com/login?authRequestID=" + authRequestID
	}}}
	engine.GET("/oidc/sso", ctr.SSOLogin)

	req := httptest.NewRequest(http.MethodGet, "/oidc/sso?authRequestID=ar-1", nil)
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.Code)
	}
	if loc := resp.Header().Get("Location"); loc != "https://custom.example.com/login?authRequestID=ar-1" {
		t.Fatalf("expected custom login page, got %q", loc)
	}
	if gotAuthRequestID != "ar-1" {
		t.Fatalf("resolver got authRequestID %q", gotAuthRequestID)
	}
}

// TestSSOLoginSilentLoginFailureUsesCustomLoginPageURL 静默续登失败（prompt=login / max_age 超期等）
// 分支同样要用自定义登录页（不然品牌不一致、逻辑分裂）。
func TestSSOLoginSilentLoginFailureUsesCustomLoginPageURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{FrontendLoginURL: "http://localhost:4000/oidc/login"}}
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{
		completeLoginBySession: func(ctx context.Context, authRequestID string, sessionID string) (string, error) {
			return "", errors.New("silent login not allowed")
		},
		resolveLoginPageURL: func(ctx context.Context, authRequestID string) string {
			return "https://custom.example.com/login?authRequestID=" + authRequestID
		},
	}}
	engine.GET("/oidc/sso", ctr.SSOLogin)

	req := httptest.NewRequest(http.MethodGet, "/oidc/sso?authRequestID=ar-1", nil)
	req.AddCookie(&http.Cookie{Name: sso.SessionCookieName, Value: "session-1"})
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.Code)
	}
	if loc := resp.Header().Get("Location"); loc != "https://custom.example.com/login?authRequestID=ar-1" {
		t.Fatalf("expected custom login page, got %q", loc)
	}
}

// TestSSOLoginSilentLoginSuccessNeverResolvesCustomLoginPage 有有效 Cookie 可静默续登时，
// 直接回 continueURL，绝不能先跳自定义登录页。
func TestSSOLoginSilentLoginSuccessNeverResolvesCustomLoginPage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{FrontendLoginURL: "http://localhost:4000/oidc/login"}}
	resolved := false
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{
		completeLoginBySession: func(ctx context.Context, authRequestID string, sessionID string) (string, error) {
			return "http://localhost:8099/oidc/authorize/callback?id=ar-1", nil
		},
		resolveLoginPageURL: func(ctx context.Context, authRequestID string) string {
			resolved = true
			return "https://custom.example.com/login?authRequestID=" + authRequestID
		},
	}}
	engine.GET("/oidc/sso", ctr.SSOLogin)

	req := httptest.NewRequest(http.MethodGet, "/oidc/sso?authRequestID=ar-1", nil)
	req.AddCookie(&http.Cookie{Name: sso.SessionCookieName, Value: "session-1"})
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.Code)
	}
	if loc := resp.Header().Get("Location"); loc != "http://localhost:8099/oidc/authorize/callback?id=ar-1" {
		t.Fatalf("expected continueURL, got %q", loc)
	}
	if resolved {
		t.Fatal("静默续登成功分支不得调用 ResolveLoginPageURL（会绕过 SSO 续登）")
	}
}

// TestSSOLoginNoAuthRequestIDKeepsUnifiedLoginPage authRequestID 为空时没有票据可解析 client，
// 仍走统一登录页 loginPageURL(ctx)，且不调用 resolver。
func TestSSOLoginNoAuthRequestIDKeepsUnifiedLoginPage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{FrontendLoginURL: "http://localhost:4000/oidc/login"}}
	resolved := false
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{resolveLoginPageURL: func(ctx context.Context, authRequestID string) string {
		resolved = true
		return "https://custom.example.com/login"
	}}}
	engine.GET("/oidc/sso", ctr.SSOLogin)

	req := httptest.NewRequest(http.MethodGet, "/oidc/sso", nil)
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.Code)
	}
	if loc := resp.Header().Get("Location"); loc != "http://localhost:4000/oidc/login" {
		t.Fatalf("expected unified login page, got %q", loc)
	}
	if resolved {
		t.Fatal("authRequestID 为空时不应调用 ResolveLoginPageURL")
	}
}

// TestSSOLoginNoCookieFallsBackToUnifiedLoginPage resolver 返回空（无配置/校验不过）→
// 回落既有 loginPageURL(ctx) + ?authRequestID=…（与现状逐字节一致）。
func TestSSOLoginNoCookieFallsBackToUnifiedLoginPage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{FrontendLoginURL: "http://localhost:4000/oidc/login"}}
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{}}
	engine.GET("/oidc/sso", ctr.SSOLogin)

	req := httptest.NewRequest(http.MethodGet, "/oidc/sso?authRequestID=ar-1", nil)
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.Code)
	}
	if loc := resp.Header().Get("Location"); loc != "http://localhost:4000/oidc/login?authRequestID=ar-1" {
		t.Fatalf("expected unified login page fallback, got %q", loc)
	}
}
