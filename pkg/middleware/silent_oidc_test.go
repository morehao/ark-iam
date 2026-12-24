package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSilentSSORequired_NoCookie_ReturnsLoginRequired(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var nextCalled bool
	r.Use(SilentSSORequired("iam_sso_session", WithRedirectURIVerifier(allowAllRedirectURIVerifier)))
	r.GET("/authorize", func(ctx *gin.Context) {
		nextCalled = true
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet,
		"/authorize?prompt=none&redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fcallback&state=abc",
		nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if nextCalled {
		t.Fatal("next handler should not be called when SSO cookie is missing")
	}
	if w.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if loc != "http://localhost:3000/auth/callback?error=login_required&state=abc" {
		t.Fatalf("unexpected Location: %s", loc)
	}
}

func TestSilentSSORequired_HasCookie_CallsNext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var nextCalled bool
	r.Use(SilentSSORequired("iam_sso_session"))
	r.GET("/authorize", func(ctx *gin.Context) {
		nextCalled = true
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet,
		"/authorize?prompt=none&redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fcallback",
		nil)
	req.AddCookie(&http.Cookie{Name: "iam_sso_session", Value: "valid-session-id"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if !nextCalled {
		t.Fatal("next handler should be called when SSO cookie is present")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestSilentSSORequired_NonSilentPrompt_CallsNext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var nextCalled bool
	r.Use(SilentSSORequired("iam_sso_session"))
	r.GET("/authorize", func(ctx *gin.Context) {
		nextCalled = true
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet,
		"/authorize?prompt=login&redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fcallback",
		nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if !nextCalled {
		t.Fatal("next handler should be called for non-silent prompt")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestSilentSSORequired_NoRedirectURI_Returns400(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var nextCalled bool
	r.Use(SilentSSORequired("iam_sso_session"))
	r.GET("/authorize", func(ctx *gin.Context) {
		nextCalled = true
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/authorize?prompt=none", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if nextCalled {
		t.Fatal("next handler should not be called when redirect_uri is missing")
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestSilentSSORequired_NoState_OmitsStateParam(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(SilentSSORequired("iam_sso_session", WithRedirectURIVerifier(allowAllRedirectURIVerifier)))
	r.GET("/authorize", func(ctx *gin.Context) {
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet,
		"/authorize?prompt=none&redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fcallback",
		nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if loc != "http://localhost:3000/auth/callback?error=login_required" {
		t.Fatalf("unexpected Location: %s", loc)
	}
}

func allowAllRedirectURIVerifier(ctx context.Context, clientID, redirectURI string) bool {
	return true
}

func TestSilentSSORequired_ValidatorInvalidSession_ReturnsLoginRequired(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var nextCalled bool
	r.Use(SilentSSORequired("iam_sso_session",
		WithSessionValidator(func(ctx *gin.Context, sessionID string) error {
			return errors.New("session revoked")
		}),
		WithRedirectURIVerifier(allowAllRedirectURIVerifier)))
	r.GET("/authorize", func(ctx *gin.Context) {
		nextCalled = true
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet,
		"/authorize?prompt=none&redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fcallback&state=def",
		nil)
	req.AddCookie(&http.Cookie{Name: "iam_sso_session", Value: "revoked-session-id"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if nextCalled {
		t.Fatal("next handler should not be called when SSO session is invalid")
	}
	if w.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if loc != "http://localhost:3000/auth/callback?error=login_required&state=def" {
		t.Fatalf("unexpected Location: %s", loc)
	}
}

func TestSilentSSORequired_ValidatorValidSession_CallsNext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var nextCalled bool
	r.Use(SilentSSORequired("iam_sso_session", WithSessionValidator(func(ctx *gin.Context, sessionID string) error {
		if sessionID != "valid-session-id" {
			return errors.New("unknown session")
		}
		return nil
	})))
	r.GET("/authorize", func(ctx *gin.Context) {
		nextCalled = true
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet,
		"/authorize?prompt=none&redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fcallback",
		nil)
	req.AddCookie(&http.Cookie{Name: "iam_sso_session", Value: "valid-session-id"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if !nextCalled {
		t.Fatal("next handler should be called when SSO session is valid")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestSilentSSORequired_RejectsUnregisteredRedirectURI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var nextCalled bool
	// L1：redirect_uri 不在 client 注册列表时拒绝跳转（防开放重定向）
	r.Use(SilentSSORequired("iam_sso_session", WithRedirectURIVerifier(func(ctx context.Context, clientID, redirectURI string) bool {
		return redirectURI == "https://rp.example.com/callback"
	})))
	r.GET("/authorize", func(ctx *gin.Context) {
		nextCalled = true
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet,
		"/authorize?prompt=none&client_id=client-1&redirect_uri=https%3A%2F%2Fevil.example.com%2Fcallback",
		nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if nextCalled {
		t.Fatal("next handler should not be called for unregistered redirect_uri")
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unregistered redirect_uri, got %d", w.Code)
	}
}

// RFC 9207：prompt=none 无会话的错误 302 由 SilentSSORequired 短路，必须按注入的
// issuer 解析器附带 iss，同时保留 error/state。
func TestSilentSSORequired_WithAuthorizationResponseIssuer_AppendsIss(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const wantIss = "https://iam.example.com/oidc"
	r := gin.New()
	r.Use(SilentSSORequired("iam_sso_session",
		WithRedirectURIVerifier(allowAllRedirectURIVerifier),
		WithAuthorizationResponseIssuer(func(ctx *gin.Context) string { return wantIss }),
	))
	r.GET("/authorize", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet,
		"/authorize?prompt=none&redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fcallback&state=abc",
		nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	q := loc.Query()
	if q.Get("error") != "login_required" || q.Get("state") != "abc" {
		t.Fatalf("error/state 必须保留：%s", loc.String())
	}
	if q.Get("iss") != wantIss {
		t.Fatalf("iss = %q, want %q（Location=%s）", q.Get("iss"), wantIss, loc.String())
	}
}

// 解析器返回空串（或未注入）时不附带 iss，保持旧行为；redirect_uri 自带的 iss 不得被信任，
// 注入解析器后必须被覆盖为服务端 issuer。
func TestSilentSSORequired_AuthorizationResponseIssuerEmptyAndOverridesExisting(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("resolver returns empty keeps old response", func(t *testing.T) {
		r := gin.New()
		r.Use(SilentSSORequired("iam_sso_session",
			WithRedirectURIVerifier(allowAllRedirectURIVerifier),
			WithAuthorizationResponseIssuer(func(ctx *gin.Context) string { return "" }),
		))
		r.GET("/authorize", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

		req := httptest.NewRequest(http.MethodGet,
			"/authorize?prompt=none&redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fcallback&state=abc", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if got := w.Header().Get("Location"); got != "http://localhost:3000/auth/callback?error=login_required&state=abc" {
			t.Fatalf("unexpected Location: %s", got)
		}
	})

	t.Run("server issuer overrides redirect_uri supplied iss", func(t *testing.T) {
		const wantIss = "https://iam.example.com/oidc"
		r := gin.New()
		r.Use(SilentSSORequired("iam_sso_session",
			WithRedirectURIVerifier(allowAllRedirectURIVerifier),
			WithAuthorizationResponseIssuer(func(ctx *gin.Context) string { return wantIss }),
		))
		r.GET("/authorize", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

		redirect := "http://localhost:3000/auth/callback?keep=1&iss=https%3A%2F%2Fevil.example.com"
		req := httptest.NewRequest(http.MethodGet,
			"/authorize?prompt=none&redirect_uri="+url.QueryEscape(redirect)+"&state=abc", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound {
			t.Fatalf("expected 302, got %d", w.Code)
		}
		loc, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatalf("parse Location: %v", err)
		}
		q := loc.Query()
		if q.Get("iss") != wantIss {
			t.Fatalf("iss = %q, want server issuer %q", q.Get("iss"), wantIss)
		}
		if q.Get("keep") != "1" {
			t.Fatalf("redirect_uri 原有参数被误删：%s", loc.String())
		}
	})
}
