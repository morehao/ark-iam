package svcinstall

import (
	"testing"

	"github.com/morehao/ark-iam/apps/auth/config"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
)

// TestConsolesFromConfigForStatusUsesInitiateLoginURI 验证初始化页回显的"稍后从哪登录"
// 取自 oidc.consoles.*.initiateLoginURI，而不是登出回跳地址。
//
// 回归背景（2026-12-02 线上）：曾返回 `<origin>/login`，运维照着打开只会看到
// "缺少认证请求 ID"，入口不可用。控制台的正确入口是其根地址（打开即 signinRedirect）。
func TestConsolesFromConfigForStatusUsesInitiateLoginURI(t *testing.T) {
	prev := config.Conf
	t.Cleanup(func() { config.Conf = prev })

	config.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{Consoles: pkgconfig.ConsolesDeployConfig{
		PlatformAdminWeb: pkgconfig.ConsoleDeployConfig{
			InitiateLoginURI:       "https://iam-platform.example.com",
			RedirectURIs:           []string{"https://iam-platform.example.com/auth/callback"},
			PostLogoutRedirectURIs: []string{"https://iam-platform.example.com/login"},
		},
		TenantAdminWeb: pkgconfig.ConsoleDeployConfig{
			RedirectURIs:           []string{"https://iam-tenant.example.com/auth/callback"},
			PostLogoutRedirectURIs: []string{"https://iam-tenant.example.com/login"},
		},
	}}}

	got := consolesFromConfigForStatus()
	if got.PlatformAdminWeb != "https://iam-platform.example.com" {
		t.Errorf("PlatformAdminWeb = %q, want 显式 initiateLoginURI", got.PlatformAdminWeb)
	}
	if got.TenantAdminWeb != "https://iam-tenant.example.com" {
		t.Errorf("TenantAdminWeb = %q, want 回调 origin 兜底（不含 /login）", got.TenantAdminWeb)
	}
}
