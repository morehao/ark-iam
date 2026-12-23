package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/identity"
)

// newMachineTokenBoundaryRouter 模拟 /v1/auth/* 组的真实挂载顺序：
// 先由 OIDCAuth 写入 OIDC identity（这里用 X-Test-Identity 头模拟），再挂
// RejectMachineTokenUnless 边界中间件，最后是业务路由。
func newMachineTokenBoundaryRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	grp := r.Group("/v1/auth")
	grp.Use(func(ctx *gin.Context) {
		switch ctx.GetHeader("X-Test-Identity") {
		case "machine":
			identity.SetOIDCIdentity(ctx, &contract.Identity{
				IsMachine: true,
				UserID:    "u-1",
				TenantID:  "t-1",
				ClientID:  "sa_u-1",
			})
		case "person":
			identity.SetOIDCIdentity(ctx, &contract.Identity{PersonID: "p-1", TenantID: "t-1"})
		}
		ctx.Next()
	})
	grp.Use(RejectMachineTokenUnless(MachineTokenAllowRule{Method: http.MethodPost, Path: "/v1/auth/external/exchange"}))
	ok := func(ctx *gin.Context) { ctx.Status(http.StatusOK) }
	grp.POST("/external/exchange", ok)
	grp.GET("/external/exchange", ok) // 仅用于断言 method 不匹配时 middleware 仍按 403 拒绝
	grp.GET("/me", ok)
	grp.GET("/me/tenants", ok)
	grp.GET("/me/sessions", ok)
	grp.DELETE("/me/sessions/:sessionID", ok)
	grp.POST("/logout", ok)
	return r
}

// TestRejectMachineTokenUnless 覆盖：machine token 仅命中 method+完整路径的 allowlist
// 才放行（403 而不是 401），person token / 无 OIDC 身份的请求行为不变。
func TestRejectMachineTokenUnless(t *testing.T) {
	r := newMachineTokenBoundaryRouter(t)

	cases := []struct {
		name       string
		method     string
		path       string
		identity   string
		wantStatus int
	}{
		{name: "machine on allowlisted exchange passes", method: http.MethodPost, path: "/v1/auth/external/exchange", identity: "machine", wantStatus: http.StatusOK},
		{name: "machine on me rejected 403", method: http.MethodGet, path: "/v1/auth/me", identity: "machine", wantStatus: http.StatusForbidden},
		{name: "machine on me/tenants rejected 403", method: http.MethodGet, path: "/v1/auth/me/tenants", identity: "machine", wantStatus: http.StatusForbidden},
		{name: "machine on me/sessions rejected 403", method: http.MethodGet, path: "/v1/auth/me/sessions", identity: "machine", wantStatus: http.StatusForbidden},
		{name: "machine on me/sessions/:sessionID rejected 403", method: http.MethodDelete, path: "/v1/auth/me/sessions/sess-1", identity: "machine", wantStatus: http.StatusForbidden},
		{name: "machine on logout rejected 403", method: http.MethodPost, path: "/v1/auth/logout", identity: "machine", wantStatus: http.StatusForbidden},
		{name: "machine with wrong method on exchange rejected 403", method: http.MethodGet, path: "/v1/auth/external/exchange", identity: "machine", wantStatus: http.StatusForbidden},
		{name: "person token unchanged on me", method: http.MethodGet, path: "/v1/auth/me", identity: "person", wantStatus: http.StatusOK},
		{name: "person token unchanged on exchange route", method: http.MethodPost, path: "/v1/auth/external/exchange", identity: "person", wantStatus: http.StatusOK},
		{name: "no oidc identity unchanged", method: http.MethodGet, path: "/v1/auth/me", identity: "", wantStatus: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.identity != "" {
				req.Header.Set("X-Test-Identity", tc.identity)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.wantStatus {
				t.Fatalf("%s %s (%s): status = %d, want %d, body=%s", tc.method, tc.path, tc.identity, w.Code, tc.wantStatus, w.Body.String())
			}
		})
	}
}

// TestRejectMachineTokenUnless_EmptyAllowlistRejectsMachine 验证无 allow 规则时 machine
// token 在 /v1/auth/* 一律 403（fail-closed 默认拒绝），且不是 401。
func TestRejectMachineTokenUnless_EmptyAllowlistRejectsMachine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	grp := r.Group("/v1/auth")
	grp.Use(func(ctx *gin.Context) {
		identity.SetOIDCIdentity(ctx, &contract.Identity{IsMachine: true, UserID: "u-1", TenantID: "t-1"})
		ctx.Next()
	})
	grp.Use(RejectMachineTokenUnless())
	grp.GET("/me", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet, "/v1/auth/me", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("machine token without allowlist: status = %d, want 403, body=%s", w.Code, w.Body.String())
	}
}
