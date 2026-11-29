package appassembly

import (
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
