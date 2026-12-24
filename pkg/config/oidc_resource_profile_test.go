package config

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestOIDCResourceProfileConfig 覆盖 T13 新增的资源 profile 开关与同意入口 CORS 白名单字段：
// 默认零值关闭；yaml 键名为 resourceProfileEnabled / resourceConsentAllowedOrigins。
func TestOIDCResourceProfileConfig(t *testing.T) {
	var zero OIDC
	require.False(t, zero.ResourceProfileEnabled, "资源 profile 开关默认必须为 false")
	require.Empty(t, zero.ResourceConsentAllowedOrigins, "同意入口默认只允许同源")

	var oidc OIDC
	require.NoError(t, yaml.Unmarshal([]byte(`
resourceProfileEnabled: true
resourceConsentAllowedOrigins:
  - https://console.example.com
  - https://admin.example.com
`), &oidc))
	require.True(t, oidc.ResourceProfileEnabled)
	require.Equal(t, []string{"https://console.example.com", "https://admin.example.com"}, oidc.ResourceConsentAllowedOrigins)

	var disabled OIDC
	require.NoError(t, yaml.Unmarshal([]byte("resourceProfileEnabled: false\n"), &disabled))
	require.False(t, disabled.ResourceProfileEnabled)
}
