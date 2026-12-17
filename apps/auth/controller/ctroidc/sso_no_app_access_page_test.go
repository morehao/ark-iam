package ctroidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/morehao/ark-iam/pkg/sso"
)

// newNoAppAccessSSOEngine 构造一个 SSOLogin 引擎：completeLoginBySession 固定返回
// ErrSilentLoginNoAppAccess（静默登录被拒：本客户端应用下无任何有准入的租户）。
func newNoAppAccessSSOEngine(resolveNoAppAccessPageURL func(ctx context.Context, authRequestID string) string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{
		completeLoginBySession: func(ctx context.Context, authRequestID string, sessionID string) (string, error) {
			return "", svcoidc.ErrSilentLoginNoAppAccess
		},
		resolveNoAppAccessPageURL: resolveNoAppAccessPageURL,
	}}
	engine.GET("/oidc/sso", ctr.SSOLogin)
	return engine
}

// TestSSOLoginNoAppAccessCustomPageRedirectsWithFixedErrorCode 403 自定义页有效 →
// 302 到自定义 URL，Location 只有 ?error=no_app_access 这一个参数（常量，不能从请求
// 参数复制），且带 Referrer-Policy: no-referrer（防 authRequestID 经 Referer 泄露）。
func TestSSOLoginNoAppAccessCustomPageRedirectsWithFixedErrorCode(t *testing.T) {
	var gotAuthRequestID string
	engine := newNoAppAccessSSOEngine(func(ctx context.Context, authRequestID string) string {
		gotAuthRequestID = authRequestID
		return "https://rp.example.com/no-access"
	})

	// 请求里塞满参数：都不能被透传到 Location（只允许 error=no_app_access）。
	q := url.Values{}
	q.Set("authRequestID", "ar-1")
	q.Set("client_id", "leak-client")
	q.Set("state", "leak-state")
	q.Set("tenantID", "leak-tenant")
	q.Set("personID", "leak-person")
	q.Set("redirect_uri", "https://evil.example.com/cb")
	q.Set("error", "attacker-controlled")
	req := httptest.NewRequest(http.MethodGet, "/oidc/sso?"+q.Encode(), nil)
	req.AddCookie(&http.Cookie{Name: sso.SessionCookieName, Value: "session-1"})
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusFound {
		t.Fatalf("expected 302 to custom no-app-access page, got %d body=%s", resp.Code, resp.Body.String())
	}
	loc := resp.Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse Location: %v (%q)", err, loc)
	}
	if u.Scheme != "https" || u.Host != "rp.example.com" || u.Path != "/no-access" {
		t.Fatalf("unexpected custom page target: %q", loc)
	}
	if got := u.Query().Get("error"); got != noAppAccessErrorCode {
		t.Fatalf("expected error=%s, got %q", noAppAccessErrorCode, got)
	}
	if len(u.Query()) != 1 {
		t.Fatalf("Location must carry exactly one query param, got %q", u.RawQuery)
	}
	if strings.Contains(loc, "authRequestID") || strings.Contains(loc, "ar-1") {
		t.Fatalf("Location must not leak authRequestID, got %q", loc)
	}
	if rp := resp.Header().Get("Referrer-Policy"); rp != "no-referrer" {
		t.Fatalf("expected Referrer-Policy: no-referrer, got %q", rp)
	}
	if gotAuthRequestID != "ar-1" {
		t.Fatalf("resolver got authRequestID %q", gotAuthRequestID)
	}
	if sc := resp.Header().Get("Set-Cookie"); strings.Contains(sc, sso.SessionCookieName) {
		t.Fatalf("must keep SSO session cookie untouched, got Set-Cookie=%q", sc)
	}
}

// TestSSOLoginNoAppAccessCustomPageFallsBackTo403WhenResolveFails 403 自定义页解析失败
// （空/非法/client 停用/issuer 不匹配/builtin/跨源未列/查询错）→ 原 403 + noAppAccessHTML
// （逐字节），且不得带 Referrer-Policy / Location / 清 cookie。
func TestSSOLoginNoAppAccessCustomPageFallsBackTo403WhenResolveFails(t *testing.T) {
	engine := newNoAppAccessSSOEngine(func(ctx context.Context, authRequestID string) string {
		return ""
	})

	req := httptest.NewRequest(http.MethodGet, "/oidc/sso?authRequestID=ar-1", nil)
	req.AddCookie(&http.Cookie{Name: sso.SessionCookieName, Value: "session-1"})
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 fallback, got %d", resp.Code)
	}
	if resp.Body.String() != noAppAccessHTML {
		t.Fatalf("403 body must be byte-identical to noAppAccessHTML, got %s", resp.Body.String())
	}
	if ct := resp.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("expected html content type, got %q", ct)
	}
	if loc := resp.Header().Get("Location"); loc != "" {
		t.Fatalf("fallback must not set Location, got %q", loc)
	}
	if rp := resp.Header().Get("Referrer-Policy"); rp != "" {
		t.Fatalf("403 fallback must not set Referrer-Policy, got %q", rp)
	}
	if sc := resp.Header().Get("Set-Cookie"); strings.Contains(sc, sso.SessionCookieName) {
		t.Fatalf("must keep SSO session cookie untouched, got Set-Cookie=%q", sc)
	}
}

// TestSSOLoginNoAppAccessNoCustomConfigKeepsLegacy403 未配置（resolver 未设置 → 返回 ""）
// 时既有行为不变：原 403 + noAppAccessHTML。
func TestSSOLoginNoAppAccessNoCustomConfigKeepsLegacy403(t *testing.T) {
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
		t.Fatalf("expected 403, got %d", resp.Code)
	}
	if resp.Body.String() != noAppAccessHTML {
		t.Fatal("未配置自定义 403 页时 body 必须逐字节等于 noAppAccessHTML")
	}
}
