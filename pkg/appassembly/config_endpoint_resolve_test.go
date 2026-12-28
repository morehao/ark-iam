package appassembly

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	pkconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/model"
)

// consoleCtx 构造带指定请求头的 gin 上下文（不启动引擎，直接调用纯函数）。
func consoleCtx(origin, referer string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/config.json", nil)
	if origin != "" {
		c.Request.Header.Set("Origin", origin)
	}
	if referer != "" {
		c.Request.Header.Set("Referer", referer)
	}
	return c
}

// consoleConf 构造带两个控制台回调白名单的配置。
func consoleConf(platformURIs, tenantURIs []string) *pkconfig.Config {
	conf := &pkconfig.Config{}
	conf.OIDC.Consoles.PlatformAdminWeb.RedirectURIs = platformURIs
	conf.OIDC.Consoles.TenantAdminWeb.RedirectURIs = tenantURIs
	return conf
}

// TestResolveConsoleClientID 纯函数级覆盖 /config.json 按 Origin/Referer 选控制台 client_id 的判定矩阵（H-5）：
//   - 命中租户控制台 host → tenant_admin_web；
//   - 命中平台控制台 host → platform_admin_web；
//   - Origin 优先于 Referer；
//   - 都不命中 / 无来源 / 配置为空 → 回退 platform_admin_web（历史行为）；
//   - 非法 URL / 缺 scheme-host → 忽略该项。
func TestResolveConsoleClientID(t *testing.T) {
	conf := consoleConf(
		[]string{"https://admin.example.com/auth/callback"},
		[]string{"https://tenant.example.com/auth/callback"},
	)

	cases := []struct {
		name    string
		origin  string
		referer string
		want    string
	}{
		{
			name:   "租户控制台 Origin 命中",
			origin: "https://tenant.example.com",
			want:   model.SeedBuiltinClientTenantAdminWeb,
		},
		{
			name:    "租户控制台 Referer 命中（带路径）",
			referer: "https://tenant.example.com/dashboard?x=1",
			want:    model.SeedBuiltinClientTenantAdminWeb,
		},
		{
			name:   "平台控制台 Origin 命中",
			origin: "https://admin.example.com",
			want:   model.SeedBuiltinClientPlatformAdminWeb,
		},
		{
			name:    "平台控制台 Referer 命中（带路径）",
			referer: "https://admin.example.com/v1/users",
			want:    model.SeedBuiltinClientPlatformAdminWeb,
		},
		{
			name:    "Origin 空时用 Referer 命中租户",
			referer: "https://tenant.example.com/x",
			want:    model.SeedBuiltinClientTenantAdminWeb,
		},
		{
			name:    "Origin 优先于 Referer（Origin 租户、Referer 平台 → 租户）",
			origin:  "https://tenant.example.com",
			referer: "https://admin.example.com/x",
			want:    model.SeedBuiltinClientTenantAdminWeb,
		},
		{
			name:   "来源 host 不命中 → 回退平台",
			origin: "https://other.example.com",
			want:   model.SeedBuiltinClientPlatformAdminWeb,
		},
		{
			name: "无任何来源 → 回退平台",
			want: model.SeedBuiltinClientPlatformAdminWeb,
		},
		{
			name:   "非法 Origin（无 scheme/host）→ 回退平台",
			origin: "not-a-url",
			want:   model.SeedBuiltinClientPlatformAdminWeb,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveConsoleClientID(consoleCtx(tc.origin, tc.referer), conf)
			if got != tc.want {
				t.Fatalf("resolveConsoleClientID = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestResolveConsoleClientID_HostOnlyMatchIgnoresPath 断言匹配的是 scheme://host，
// 与回调 URL 的具体 path 无关（回调白名单 path 与页面实际 path 不同也应命中）。
func TestResolveConsoleClientID_HostOnlyMatchIgnoresPath(t *testing.T) {
	conf := consoleConf(nil, []string{"https://tenant.example.com/auth/callback"})
	// 来源 path 与白名单 path 完全不同，但 host 一致 → 仍命中租户。
	got := resolveConsoleClientID(consoleCtx("", "https://tenant.example.com/some/other/page"), conf)
	if got != model.SeedBuiltinClientTenantAdminWeb {
		t.Fatalf("host-only match should select tenant client, got %q", got)
	}
}

// TestResolveConsoleClientID_NilOrEmptyConfigFallsBack 断言配置缺失（nil / 空白名单）恒回退平台 client。
func TestResolveConsoleClientID_NilOrEmptyConfigFallsBack(t *testing.T) {
	if got := resolveConsoleClientID(consoleCtx("https://tenant.example.com", ""), nil); got != model.SeedBuiltinClientPlatformAdminWeb {
		t.Fatalf("nil config should fall back to platform client, got %q", got)
	}
	empty := consoleConf(nil, nil)
	if got := resolveConsoleClientID(consoleCtx("https://tenant.example.com", ""), empty); got != model.SeedBuiltinClientPlatformAdminWeb {
		t.Fatalf("empty whitelist should fall back to platform client, got %q", got)
	}
}

// TestResolveConsoleClientID_SameHostBothConsolesPrefersTenant 锁定同 host 双控制台边界：
// 平台与租户控制台部署在同一 origin 时，判定顺序租户优先（tenant 先比对），返回 tenant_admin_web。
// 这是「合并 Host」场景下的确定性口径，避免同 host 时结果随配置顺序漂移。
func TestResolveConsoleClientID_SameHostBothConsolesPrefersTenant(t *testing.T) {
	const shared = "https://console.example.com"
	conf := consoleConf(
		[]string{shared + "/auth/callback"},
		[]string{shared + "/auth/callback"},
	)
	if got := resolveConsoleClientID(consoleCtx(shared, ""), conf); got != model.SeedBuiltinClientTenantAdminWeb {
		t.Fatalf("same-host both consoles should prefer tenant client, got %q", got)
	}
}

// TestConfigJSON_SourceRefererWinsOverPlatformBindingClientID 锁定 e2e 暴露的回归：
// dev 的 vite proxy / 生产反代 changeOrigin 会把 Host 改写成 issuer 域（:8100），该 Host 的
// platform binding 的 client_id 恒 platform_admin_web —— 此前这段 binding 的 client_id 会覆盖
// 「来源命中租户控制台」的结果，租户控制台（:4002）拿到平台 client 后授权报 redirect_uri 不在白名单。
// 现口径：来源（Origin/Referer）明确命中内置控制台时以来源为准；binding 只在未命中时兜底。
func TestConfigJSON_SourceRefererWinsOverPlatformBindingClientID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	conf := consoleConf(
		[]string{"http://localhost:4001/auth/callback"},
		[]string{"http://localhost:4002/auth/callback"},
	)
	conf.OIDC.Issuer = "http://localhost:8100/oidc"
	app := &App{cfg: Config{Raw: conf}}
	e := gin.New()
	// 模拟 Host=localhost:8100 的 platform binding（changeOrigin 后的 Host 解析结果）。
	e.Use(func(c *gin.Context) {
		c.Set(resolveKey, &resolveResult{
			Kind:     model.ConsoleBindingKindPlatform,
			ClientID: model.SeedBuiltinClientPlatformAdminWeb,
			Issuer:   conf.OIDC.Issuer,
		})
		c.Next()
	})
	if err := app.MountConfig(e, ""); err != nil {
		t.Fatalf("MountConfig: %v", err)
	}

	cases := []struct {
		name    string
		referer string
		want    string
	}{
		{"来源命中租户控制台 → tenant_admin_web", "http://localhost:4002/dashboard", model.SeedBuiltinClientTenantAdminWeb},
		{"来源命中平台控制台 → platform_admin_web", "http://localhost:4001/", model.SeedBuiltinClientPlatformAdminWeb},
		{"无来源 → 回退 binding 的 platform_admin_web", "", model.SeedBuiltinClientPlatformAdminWeb},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "http://localhost:8100/config.json", nil)
			if tc.referer != "" {
				req.Header.Set("Referer", tc.referer)
			}
			e.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
			}
			var out map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got, _ := out["clientId"].(string); got != tc.want {
				t.Fatalf("clientId = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestConfigJSON_TenantKindBindingClientAlwaysWins 锁定 D 域（kind=tenant）边界：
// D 域 binding 的 client_id 就是该域唯一 client（tenant_console），不受来源命中影响。
func TestConfigJSON_TenantKindBindingClientAlwaysWins(t *testing.T) {
	gin.SetMode(gin.TestMode)
	conf := consoleConf(
		[]string{"http://localhost:4001/auth/callback"},
		[]string{"http://localhost:4002/auth/callback"},
	)
	conf.OIDC.Issuer = "http://localhost:8100/oidc"
	app := &App{cfg: Config{Raw: conf}}
	e := gin.New()
	e.Use(func(c *gin.Context) {
		c.Set(resolveKey, &resolveResult{
			Kind:     model.ConsoleBindingKindTenant,
			Host:     "login.acme.test",
			ClientID: model.SeedDedicatedConsoleClientCode,
			Issuer:   "https://login.acme.test/oidc",
		})
		c.Next()
	})
	if err := app.MountConfig(e, ""); err != nil {
		t.Fatalf("MountConfig: %v", err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://login.acme.test/config.json", nil)
	req.Header.Set("Referer", "http://localhost:4002/dashboard")
	e.ServeHTTP(w, req)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got, _ := out["clientId"].(string); got != model.SeedDedicatedConsoleClientCode {
		t.Fatalf("D 域 clientId = %q, want %q", got, model.SeedDedicatedConsoleClientCode)
	}
}
