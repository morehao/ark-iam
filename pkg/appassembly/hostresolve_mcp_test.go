package appassembly

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/pkg/model"
)

// TestMCPPathIsProtocolPrefixNotDHostAllowed：/mcp/ 归协议路径（不可 alias 302），
// 且 dHostAllowedPrefixes 不含它（D Host fail-closed 404）。
func TestMCPPathIsProtocolPrefixNotDHostAllowed(t *testing.T) {
	if isBrowserEntryPath("/mcp/v1/tenant-directory") {
		t.Fatal("/mcp/ must be a protocol path prefix (no alias 302)")
	}
	if !isBrowserEntryPath("/v1/tenant/anything") {
		t.Fatal("non-protocol path should remain a browser entry path (sanity)")
	}
	if isDHostAllowedPath("/mcp/v1/tenant-directory") {
		t.Fatal("/mcp/ must NOT be in dHostAllowedPrefixes (D Host fail-closed 404)")
	}
}

// TestHostResolveAliasMCPPathNoRedirect：active alias Host 上的 /mcp/v1/* 不 302，返回 404。
func TestHostResolveAliasMCPPathNoRedirect(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	p := &model.DomainEntity{TenantID: "t1", Domain: "login.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive}
	seedDomain(t, db, p)
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")
	a := &model.DomainEntity{TenantID: "t1", Domain: "sso.acme.com", DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin, TargetDomainID: p.ID, Status: model.DomainStatusActive}
	seedDomain(t, db, a)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/mcp/v1/tenant-directory", func(c *gin.Context) { c.String(200, "ok") })

	req := httptest.NewRequest(http.MethodGet, "http://sso.acme.com/mcp/v1/tenant-directory", nil)
	req.Host = "sso.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatalf("/mcp/ on alias must not 302, got %d Location=%s", rec.Code, rec.Header().Get("Location"))
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/mcp/ on alias should 404 (protocol path, no redirect), got %d", rec.Code)
	}
}

// TestHostResolveDHostRejectsMCPPath：D 租户 Host 访问 /mcp/v1/* → 404（不在允许前缀内）。
func TestHostResolveDHostRejectsMCPPath(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.POST("/mcp/v1/tenant-directory", func(c *gin.Context) { c.String(200, "ok") })

	req := httptest.NewRequest(http.MethodPost, "http://login.acme.com/mcp/v1/tenant-directory", nil)
	req.Host = "login.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("D host /mcp/ should 404 (fail-closed), got %d", rec.Code)
	}
}

// TestHostResolvePlatformHostAllowsMCPPath：平台 Host 的 /mcp/v1/* 不被 hostresolve 拦（交 handler 401）。
func TestHostResolvePlatformHostAllowsMCPPath(t *testing.T) {
	app, db := newResolveTestApp(t)
	seedBinding(t, db, "platform.example.com", model.ConsoleBindingKindPlatform, model.ConsoleBindingStatusEnable, "tp", "https://platform.example.com/oidc")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.POST("/mcp/v1/tenant-directory", func(c *gin.Context) { c.String(401, "no token") })

	req := httptest.NewRequest(http.MethodPost, "http://platform.example.com/mcp/v1/tenant-directory", nil)
	req.Host = "platform.example.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("platform host /mcp/ should reach handler (401), got %d", rec.Code)
	}
}
