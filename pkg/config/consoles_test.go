package config

import (
	"strings"
	"testing"
)

// TestEffectiveInitiateLoginURI 覆盖入口地址的三级优先级：
// 显式 initiateLoginURI → redirectURIs[0] 的 origin → postLogoutRedirectURIs[0] 兜底。
//
// 回归背景（2026-12-02）：历史实现直接拿 postLogoutRedirectURIs[0] 当"登录入口"，
// 而它是 `<origin>/login`，单独打开缺 authRequestID 是死路。第三级只为兼容存量配置。
func TestEffectiveInitiateLoginURI(t *testing.T) {
	cases := []struct {
		name   string
		cfg    ConsoleDeployConfig
		expect string
	}{
		{
			name:   "显式配置优先",
			cfg:    ConsoleDeployConfig{InitiateLoginURI: "https://iam.example.com", RedirectURIs: []string{"https://other.example.com/auth/callback"}},
			expect: "https://iam.example.com",
		},
		{
			name:   "未配置时取回调地址的 origin（不带 /login）",
			cfg:    ConsoleDeployConfig{RedirectURIs: []string{"https://iam-platform.example.com/auth/callback"}, PostLogoutRedirectURIs: []string{"https://iam-platform.example.com/login"}},
			expect: "https://iam-platform.example.com",
		},
		{
			name:   "只有登出白名单时回落到它",
			cfg:    ConsoleDeployConfig{PostLogoutRedirectURIs: []string{"https://iam-platform.example.com/login"}},
			expect: "https://iam-platform.example.com/login",
		},
		{
			name:   "全空返回空串",
			cfg:    ConsoleDeployConfig{},
			expect: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.cfg.EffectiveInitiateLoginURI(); got != c.expect {
				t.Fatalf("EffectiveInitiateLoginURI() = %q, want %q", got, c.expect)
			}
		})
	}
}

// TestValidateConsoles 覆盖启动期 fail-closed 校验的四类断言。
func TestValidateConsoles(t *testing.T) {
	valid := func() ConsoleDeployConfig {
		return ConsoleDeployConfig{
			InitiateLoginURI:       "https://iam-platform.example.com",
			RedirectURIs:           []string{"https://iam-platform.example.com/auth/callback"},
			PostLogoutRedirectURIs: []string{"https://iam-platform.example.com/login"},
		}
	}
	wrap := func(env string, c ConsoleDeployConfig) *Config {
		return &Config{Server: Server{Env: env}, OIDC: OIDC{Consoles: ConsolesDeployConfig{PlatformAdminWeb: c}}}
	}

	cases := []struct {
		name    string
		cfg     *Config
		wantErr string // 期望错误包含的子串；空表示期望通过
	}{
		{name: "两个控制台都未配置（dev 允许）", cfg: &Config{Server: Server{Env: "dev"}}, wantErr: ""},
		{name: "合法生产配置", cfg: wrap("prod", valid()), wantErr: ""},
		{name: "dev 允许 http", cfg: wrap("dev", ConsoleDeployConfig{
			InitiateLoginURI: "http://localhost:4001",
			RedirectURIs:     []string{"http://localhost:4001/auth/callback"},
		}), wantErr: ""},
		{name: "redirectURIs 为空", cfg: wrap("prod", ConsoleDeployConfig{InitiateLoginURI: "https://x.example.com"}), wantErr: "redirectURIs must not be empty"},
		{name: "入口不是绝对地址", cfg: wrap("prod", ConsoleDeployConfig{
			InitiateLoginURI: "/console",
			RedirectURIs:     []string{"https://x.example.com/auth/callback"},
		}), wantErr: "not a valid absolute URL"},
		{name: "生产环境入口必须是 https", cfg: wrap("prod", ConsoleDeployConfig{
			InitiateLoginURI: "http://x.example.com",
			RedirectURIs:     []string{"http://x.example.com/auth/callback"},
		}), wantErr: "must be https"},
		{name: "回调与入口跨源", cfg: wrap("prod", ConsoleDeployConfig{
			InitiateLoginURI: "https://console.example.com",
			RedirectURIs:     []string{"https://iam.example.com/auth/callback"},
		}), wantErr: "not same-origin"},
		{name: "缺少 /auth/callback", cfg: wrap("prod", ConsoleDeployConfig{
			InitiateLoginURI: "https://x.example.com",
			RedirectURIs:     []string{"https://x.example.com/callback"},
		}), wantErr: "/auth/callback"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.cfg.ValidateConsoles()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateConsoles() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateConsoles() = nil, want error containing %q", c.wantErr)
			}
			if !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("ValidateConsoles() = %q, want substring %q", err.Error(), c.wantErr)
			}
		})
	}
}
