package appassembly

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	dbgormsqlite "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
)

func newResolveTestApp(t *testing.T) (*App, *gorm.DB) {
	t.Helper()
	dsn := fmt.Sprintf("sqlite://file:hostresolve_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(dbgormsqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.ConsoleBindingEntity{}, &model.DomainEntity{}, &model.TenantEntity{}, &model.DomainIssuerRetirementEntity{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	app := &App{dbGetter: gormdao.DBGetter(func(context.Context) *gorm.DB { return db })}
	return app, db
}

// newResolveTestAppPinned 构造 D 专用实例（pin=tenantID）的测试 App，共享同一个新建 DB。
func newResolveTestAppPinned(t *testing.T, tenantID string) (*App, *gorm.DB) {
	t.Helper()
	app, db := newResolveTestApp(t)
	app.cfg = Config{PinnedTenant: tenantID, DedicatedD: true}
	return app, db
}

func seedBinding(t *testing.T, db *gorm.DB, host string, kind model.ConsoleBindingKind, status model.ConsoleBindingStatus, tenantID, issuer string) {
	t.Helper()
	b := &model.ConsoleBindingEntity{Host: host, TenantID: tenantID, Issuer: issuer, ClientID: "tenant_console", Audience: "tenant_admin_web", Kind: kind, Status: status}
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(b).Error; err != nil {
		t.Fatalf("seed binding: %v", err)
	}
}

// TestHostResolvePlatformBinding：平台 binding enable → 解析出 platform issuer/audience。
func TestHostResolvePlatformBinding(t *testing.T) {
	app, db := newResolveTestApp(t)
	seedBinding(t, db, "platform.example.com", model.ConsoleBindingKindPlatform, model.ConsoleBindingStatusEnable, "tp", "https://platform.example.com/oidc")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/v1/platform/ping", func(c *gin.Context) { c.String(200, "ok") })

	req := httptest.NewRequest(http.MethodGet, "http://platform.example.com/v1/platform/ping", nil)
	req.Host = "platform.example.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("platform binding should allow /v1/platform, got %d", rec.Code)
	}
}

// TestHostResolveDHostRejectsPlatformPath：D Host（tenant）访问 /v1/platform → 404。
func TestHostResolveDHostRejectsPlatformPath(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/v1/platform/ping", func(c *gin.Context) { c.String(200, "ok") })

	req := httptest.NewRequest(http.MethodGet, "http://login.acme.com/v1/platform/ping", nil)
	req.Host = "login.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("D host should reject platform path, got %d", rec.Code)
	}
}

// TestHostResolveUnknown404：未知 Host → 404（不回退中央）。
func TestHostResolveUnknown404(t *testing.T) {
	app, _ := newResolveTestApp(t)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/v1/auth/x", func(c *gin.Context) { c.String(200, "ok") })
	req := httptest.NewRequest(http.MethodGet, "http://unknown.example.com/v1/auth/x", nil)
	req.Host = "unknown.example.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("unknown host should be 404, got %d", rec.Code)
	}
}

// TestHostResolveAlias302：active alias（无 binding）→ GET 302 到 primary，保留 path+query。
func TestHostResolveAlias302(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	// primary 行（供 alias target 解析）
	p := &model.DomainEntity{TenantID: "t1", Domain: "login.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive}
	if err := db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Create(p).Error; err != nil {
		t.Fatalf("seed primary: %v", err)
	}
	a := &model.DomainEntity{TenantID: "t1", Domain: "sso.acme.com", DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin, TargetDomainID: p.ID, Status: model.DomainStatusActive}
	if err := db.WithContext(dbclient.ExplicitTenantContext(context.Background(), "t1")).Create(a).Error; err != nil {
		t.Fatalf("seed alias: %v", err)
	}
	// G2：alias target 必须有可用(enable) binding 才允许 302（active primary 提供登录必有 binding）。
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/x", func(c *gin.Context) { c.String(200, "ok") })

	req := httptest.NewRequest(http.MethodGet, "http://sso.acme.com/x?a=1", nil)
	req.Host = "sso.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("alias should 302, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "https://login.acme.com/x?a=1" {
		t.Fatalf("alias Location = %q", loc)
	}
}

var _ = dao.NewConsoleBindingDao

// seedDomain 直接播种一条 iam_domain 行（指定租户作用域）。
func seedDomain(t *testing.T, db *gorm.DB, dom *model.DomainEntity) {
	t.Helper()
	if err := db.WithContext(dbclient.ExplicitTenantContext(context.Background(), dom.TenantID)).Create(dom).Error; err != nil {
		t.Fatalf("seed domain: %v", err)
	}
}

// TestGetByDomainCrossTenantG1 覆盖 G1：
//   - released 旧行不参与反查（与唯一索引 status<>'released' 对齐），新登记 active 行单独命中；
//   - 命中多行 → 返回 ErrDomainHostAmbiguous（fail-closed），不随便挑一行。
func TestGetByDomainCrossTenantG1(t *testing.T) {
	_, db := newResolveTestApp(t)
	d := dao.NewDomainDao(dao.WithDBGetter(gormdao.DBGetter(func(context.Context) *gorm.DB { return db })))
	ctx := context.Background()

	// 旧租户 released 行 + 新租户 active 行同名共存（released 释放了 host）。
	released := &model.DomainEntity{TenantID: "old", Domain: "reuse.example.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusReleased}
	released.ID = "old_released"
	seedDomain(t, db, released)
	fresh := &model.DomainEntity{TenantID: "new", Domain: "reuse.example.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive}
	fresh.ID = "new_active"
	seedDomain(t, db, fresh)

	got, err := d.GetByDomainCrossTenant(ctx, "reuse.example.com")
	if err != nil {
		t.Fatalf("want hit fresh active row, got err %v", err)
	}
	if got == nil || got.ID != "new_active" || got.TenantID != "new" {
		t.Fatalf("G1: should resolve fresh active row not released, got %+v", got)
	}

	// 构造多行未释放（绕过唯一索引直接写：模拟历史脏数据）→ 必须 fail-closed。
	dup := &model.DomainEntity{TenantID: "t3", Domain: "dup.example.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive}
	dup.ID = "dup_1"
	seedDomain(t, db, dup)
	dup2 := &model.DomainEntity{TenantID: "t4", Domain: "dup.example.com", DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDraft}
	dup2.ID = "dup_2"
	seedDomain(t, db, dup2)

	if _, err := d.GetByDomainCrossTenant(ctx, "dup.example.com"); err != dao.ErrDomainHostAmbiguous {
		t.Fatalf("G1: multi-row should return ErrDomainHostAmbiguous, got %v", err)
	}
}

// TestHostResolveAliasInvalidTargetG2 覆盖 G2：alias target 非 active/跨租户/已软删 → 404（不 302）。
func TestHostResolveAliasInvalidTargetG2(t *testing.T) {
	cases := []struct {
		name   string
		target model.DomainStatus
	}{
		{"target_disabled", model.DomainStatusDisabled},
		{"target_retired", model.DomainStatusRetired},
		{"target_draft", model.DomainStatusDraft},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, db := newResolveTestAppPinned(t, "t1")
			p := &model.DomainEntity{TenantID: "t1", Domain: "login.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: tc.target}
			seedDomain(t, db, p)
			a := &model.DomainEntity{TenantID: "t1", Domain: "sso.acme.com", DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin, TargetDomainID: p.ID, Status: model.DomainStatusActive}
			seedDomain(t, db, a)

			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.Use(app.HostResolveMiddleware())
			r.GET("/x", func(c *gin.Context) { c.String(200, "ok") })
			req := httptest.NewRequest(http.MethodGet, "http://sso.acme.com/x", nil)
			req.Host = "sso.acme.com"
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("alias to non-active primary should 404, got %d", rec.Code)
			}
		})
	}
}

// TestHostResolveAliasCrossTenantG2：alias target 属别的租户 → 404（越权防护）。
func TestHostResolveAliasCrossTenantG2(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	// target 属 t2，alias 属 t1。
	p := &model.DomainEntity{TenantID: "t2", Domain: "victim.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive}
	seedDomain(t, db, p)
	a := &model.DomainEntity{TenantID: "t1", Domain: "sso.acme.com", DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin, TargetDomainID: p.ID, Status: model.DomainStatusActive}
	seedDomain(t, db, a)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/x", func(c *gin.Context) { c.String(200, "ok") })
	req := httptest.NewRequest(http.MethodGet, "http://sso.acme.com/x", nil)
	req.Host = "sso.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant alias target should 404, got %d", rec.Code)
	}
}

// TestHostResolveAliasProtocolPathNoRedirectG2：alias 命中协议路径(/oidc/*)不 302，返回 404。
func TestHostResolveAliasProtocolPathNoRedirectG2(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	p := &model.DomainEntity{TenantID: "t1", Domain: "login.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive}
	seedDomain(t, db, p)
	// target primary 有 enable binding（确保只有协议路径这一条拒绝理由）。
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")
	a := &model.DomainEntity{TenantID: "t1", Domain: "sso.acme.com", DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin, TargetDomainID: p.ID, Status: model.DomainStatusActive}
	seedDomain(t, db, a)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/oidc/auth", func(c *gin.Context) { c.String(200, "ok") })
	req := httptest.NewRequest(http.MethodGet, "http://sso.acme.com/oidc/auth", nil)
	req.Host = "sso.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatalf("protocol path on alias must not 302, got %d Location=%s", rec.Code, rec.Header().Get("Location"))
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("protocol path on alias should 404, got %d", rec.Code)
	}
}

// TestHostResolveAliasTargetMissingBindingG2：target primary 无 enable binding → 404。
func TestHostResolveAliasTargetMissingBindingG2(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	p := &model.DomainEntity{TenantID: "t1", Domain: "login.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive}
	seedDomain(t, db, p) // 无 binding
	a := &model.DomainEntity{TenantID: "t1", Domain: "sso.acme.com", DomainRole: model.DomainRoleAlias, DomainUsage: model.DomainUsageLogin, TargetDomainID: p.ID, Status: model.DomainStatusActive}
	seedDomain(t, db, a)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/x", func(c *gin.Context) { c.String(200, "ok") })
	req := httptest.NewRequest(http.MethodGet, "http://sso.acme.com/x", nil)
	req.Host = "sso.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("alias to primary without enabled binding should 404, got %d", rec.Code)
	}
}

// TestHostResolveDHostAllowList：D Host 只放行显式清单（/v1/auth、/oidc、/v1/tenant、/config.json），
// 其余（/v1/platform、/v1/rp、/install、未知路径）默认 404。
func TestHostResolveDHostAllowList(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	for _, p := range []string{"/v1/auth/ping", "/oidc/x", "/v1/tenant/x", "/config.json"} {
		r.GET(p, func(c *gin.Context) { c.String(200, "ok") })
	}
	for _, p := range []string{"/v1/platform/ping", "/v1/rp/directory/x", "/install/initialize", "/unknown/path"} {
		r.GET(p, func(c *gin.Context) { c.String(200, "ok") })
	}
	check := func(path string, want int) {
		req := httptest.NewRequest(http.MethodGet, "http://login.acme.com"+path, nil)
		req.Host = "login.acme.com"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("D host %s = %d, want %d", path, rec.Code, want)
		}
	}
	for _, p := range []string{"/v1/auth/ping", "/oidc/x", "/v1/tenant/x", "/config.json"} {
		check(p, http.StatusOK)
	}
	for _, p := range []string{"/v1/platform/ping", "/v1/rp/directory/x", "/install/initialize", "/unknown/path"} {
		check(p, http.StatusNotFound)
	}
}

// TestPublicGatewayRejectsDHost：公共 gateway（无 pin）收到 D Host（binding kind=tenant）→ 404。
func TestPublicGatewayRejectsDHost(t *testing.T) {
	app, db := newResolveTestApp(t) // 无 pin = 公共
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/config.json", func(c *gin.Context) { c.String(200, "ok") })
	r.GET("/v1/auth/ping", func(c *gin.Context) { c.String(200, "ok") })
	for _, p := range []string{"/config.json", "/v1/auth/ping"} {
		req := httptest.NewRequest(http.MethodGet, "http://login.acme.com"+p, nil)
		req.Host = "login.acme.com"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("public gateway should 404 D host %s, got %d", p, rec.Code)
		}
	}
}

// TestDedicatedDRejectsOtherTenantAndPlatform：D 专用实例（pin=t1）拒绝他租户 D Host 与平台 Host → 404。
func TestDedicatedDRejectsOtherTenantAndPlatform(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	seedBinding(t, db, "login.t2.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t2", "https://login.t2.com/oidc")
	seedBinding(t, db, "platform.test", model.ConsoleBindingKindPlatform, model.ConsoleBindingStatusEnable, "tp", "https://platform.test/oidc")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/config.json", func(c *gin.Context) { c.String(200, "ok") })
	for _, h := range []string{"login.t2.com", "platform.test"} {
		req := httptest.NewRequest(http.MethodGet, "http://"+h+"/config.json", nil)
		req.Host = h
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("D instance should 404 host %s, got %d", h, rec.Code)
		}
	}
}

// TestDedicatedDKillSwitch：kill-switch 只摘 D 流量返 503（不跳 resolver）。
func TestDedicatedDKillSwitch(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	app.cfg.HostBindingKillSwitch = true
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/v1/auth/ping", func(c *gin.Context) { c.String(200, "ok") })
	req := httptest.NewRequest(http.MethodGet, "http://login.acme.com/v1/auth/ping", nil)
	req.Host = "login.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("kill-switch should 503 D traffic, got %d", rec.Code)
	}
}

// TestResolveOldIssuerReadOnly 覆盖 S11 旧 issuer 只读验签态：
// 窗口内 discovery/JWKS GET → 放行(旧 issuer)；协议端点 → 410；窗口已过 → discovery 也 410。
func TestResolveOldIssuerReadOnly(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	now := time.Now()
	// 旧 primary 已被切换退下（disabled）。
	seedDomain(t, db, &model.DomainEntity{TenantID: "t1", Domain: "old.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDisabled})
	seedRetirement(t, db, "t1", "old.acme.com", "https://old.acme.com/oidc", now.Add(-time.Minute), now.Add(time.Hour))

	gin.SetMode(gin.TestMode)
	// 记录 oidcctx 里的 issuer，验证 discovery 返回旧 issuer。
	var seenIssuer string
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	handle := func(c *gin.Context) {
		seenIssuer, _ = oidcctx.IssuerFromContext(c.Request.Context())
		c.String(200, "ok")
	}
	r.GET("/oidc/.well-known/openid-configuration", handle)
	r.GET("/oidc/keys", handle)
	r.POST("/oidc/token", handle)
	r.GET("/oidc/authorize", handle)

	// 窗口内 discovery GET → 200 且 issuer=旧 issuer。
	req := httptest.NewRequest(http.MethodGet, "http://old.acme.com/oidc/.well-known/openid-configuration", nil)
	req.Host = "old.acme.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("in-window discovery should 200, got %d", rec.Code)
	}
	if seenIssuer != "https://old.acme.com/oidc" {
		t.Fatalf("discovery issuer = %q, want old issuer", seenIssuer)
	}

	// 窗口内协议端点 token POST → 410。
	req = httptest.NewRequest(http.MethodPost, "http://old.acme.com/oidc/token", nil)
	req.Host = "old.acme.com"
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusGone {
		t.Fatalf("in-window token should 410, got %d", rec.Code)
	}

	// 窗口已过：discovery 也 410。
	seedRetirement(t, db, "t1", "old2.acme.com", "https://old2.acme.com/oidc", now.Add(-2*time.Hour), now.Add(-time.Hour))
	seedDomain(t, db, &model.DomainEntity{TenantID: "t1", Domain: "old2.acme.com", DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusDisabled})
	req = httptest.NewRequest(http.MethodGet, "http://old2.acme.com/oidc/keys", nil)
	req.Host = "old2.acme.com"
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusGone {
		t.Fatalf("expired-window discovery should 410, got %d", rec.Code)
	}
}

func seedRetirement(t *testing.T, db *gorm.DB, tenant, host, issuer string, t0, tend time.Time) {
	t.Helper()
	row := &model.DomainIssuerRetirementEntity{TenantID: tenant, OldHost: host, OldIssuer: issuer, T0: t0, Tend: tend, EmaxExp: tend.Add(-30 * time.Second).Unix()}
	if err := db.WithContext(dbclient.ExplicitTenantContext(context.Background(), tenant)).Create(row).Error; err != nil {
		t.Fatalf("seed retirement: %v", err)
	}
}

// TestBootstrapInstallPassthroughWhenUninitialized：空库（无平台租户行）时，
// 精确安装入口（GET /install/status、POST /install/initialize）在任意 Host 上放行（不打 404/409），
// 以便完成首启自举；非安装路径仍 404；已初始化后安装入口在未知 Host 上仍 404（fail-closed）。
func TestBootstrapInstallPassthroughWhenUninitialized(t *testing.T) {
	app, db := newResolveTestApp(t)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	ok := func(c *gin.Context) { c.String(200, "ok") }
	r.GET("/install/status", ok)
	r.POST("/install/initialize", ok)
	r.GET("/v1/auth/x", ok)

	do := func(method, path string) int {
		req := httptest.NewRequest(method, "http://127.0.0.1"+path, nil)
		req.Host = "127.0.0.1:8200"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code
	}

	// 空库：安装入口放行。
	if c := do(http.MethodGet, "/install/status"); c != 200 {
		t.Fatalf("未初始化 GET /install/status 应放行(200)，实际 %d", c)
	}
	if c := do(http.MethodPost, "/install/initialize"); c != 200 {
		t.Fatalf("未初始化 POST /install/initialize 应放行(200)，实际 %d", c)
	}
	// 非安装路径仍 404。
	if c := do(http.MethodGet, "/v1/auth/x"); c != 404 {
		t.Fatalf("非安装路径应 404，实际 %d", c)
	}

	// 初始化平台租户后：未知 Host 的安装入口应 404（fail-closed，不放行任意 Host）。
	seedPlatformTenant(t, db)
	if c := do(http.MethodGet, "/install/status"); c != 404 {
		t.Fatalf("已初始化后未知 Host 安装入口应 404，实际 %d", c)
	}
}

// seedPlatformTenant 写入一行平台租户（使 IsInitialized 判定为真）。
func seedPlatformTenant(t *testing.T, db *gorm.DB) {
	t.Helper()
	tn := &model.TenantEntity{Code: model.SeedPlatformTenantCode, Name: "平台", Type: model.TenantTypePlatform, Status: model.TenantStatusActive}
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(tn).Error; err != nil {
		t.Fatalf("seed platform tenant: %v", err)
	}
}

// TestHostResolveBindingMatchesHostWithPort dev 的 console_binding.host 带端口（seed 用
// url(oidc.issuer).Host / redirect_uri 的 Host：localhost:8100 / :4001 / :4002），而
// NormalizeHost 会去端口（#146）。修复前：请求 Host localhost:8100 → 归一化 "localhost"
// → 查不到任何 binding → 404（/install/status 都 404）。现在先按保留端口精确匹配。
func TestHostResolveBindingMatchesHostWithPort(t *testing.T) {
	app, db := newResolveTestApp(t)
	seedBinding(t, db, "localhost:8100", model.ConsoleBindingKindPlatform, model.ConsoleBindingStatusEnable,
		"tp", "http://localhost:8100/oidc")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/v1/platform/ping", func(c *gin.Context) { c.String(200, "ok") })

	req := httptest.NewRequest(http.MethodGet, "http://localhost:8100/v1/platform/ping", nil)
	req.Host = "localhost:8100"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("host with port should match console binding exactly, got %d", rec.Code)
	}
}

// TestHostResolveBindingFallsBackToNormalizedHost 兼容旧写法：binding.host 是去端口的
// 归一化 host 时，请求带端口仍应命中（端口剥离后的回退）。
func TestHostResolveBindingFallsBackToNormalizedHost(t *testing.T) {
	app, db := newResolveTestApp(t)
	seedBinding(t, db, "platform.example.com", model.ConsoleBindingKindPlatform, model.ConsoleBindingStatusEnable,
		"tp", "https://platform.example.com/oidc")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/v1/platform/ping", func(c *gin.Context) { c.String(200, "ok") })

	req := httptest.NewRequest(http.MethodGet, "http://platform.example.com:8443/v1/platform/ping", nil)
	req.Host = "platform.example.com:8443"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("normalized host fallback should match binding without port, got %d", rec.Code)
	}
}
