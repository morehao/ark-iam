package appassembly

import (
	"testing"

	"github.com/stretchr/testify/require"

	pkconfig "github.com/morehao/ark-iam/pkg/config"
)

// TestAuthMountOptionsUseEffectiveDedicatedD 覆盖 T13/T11 R10 的装配传参：
// auth/router 不能只看 appconfig.Conf.OIDC.DedicatedD；appassembly 必须把
// FromPkgConfig 计算后的**有效** DedicatedD / PinnedTenant（含 IAM_DEDICATED_D /
// IAM_PINNED_TENANT env 覆盖）通过 auth.Options 传给 router。
func TestAuthMountOptionsUseEffectiveDedicatedD(t *testing.T) {
	keep := map[Domain]bool{DomainCoreAuth: true}

	t.Run("env overrides conf", func(t *testing.T) {
		t.Setenv("IAM_DEDICATED_D", "true")
		t.Setenv("IAM_PINNED_TENANT", "tenant-env")
		raw := &pkconfig.Config{OIDC: pkconfig.OIDC{
			Issuer:       "https://iam.example.com/oidc",
			DedicatedD:   false,
			PinnedTenant: "tenant-cfg",
		}}
		cfg := FromPkgConfig(raw, []Domain{DomainCoreAuth}, "", "")
		require.True(t, cfg.DedicatedD, "env IAM_DEDICATED_D 应覆盖 conf")
		require.Equal(t, "tenant-env", cfg.PinnedTenant, "env IAM_PINNED_TENANT 应覆盖 conf")

		opts := (&App{cfg: cfg}).authMountOptions(keep)
		require.True(t, opts.DedicatedD, "auth.Options 必须带有效 dedicatedD")
		require.Equal(t, "tenant-env", opts.PinnedTenant, "auth.Options 必须带有效 pinnedTenant")
	})

	t.Run("conf values used when env absent", func(t *testing.T) {
		t.Setenv("IAM_DEDICATED_D", "")
		t.Setenv("IAM_PINNED_TENANT", "")
		raw := &pkconfig.Config{OIDC: pkconfig.OIDC{
			Issuer:       "https://iam.example.com/oidc",
			DedicatedD:   true,
			PinnedTenant: "tenant-cfg",
		}}
		cfg := FromPkgConfig(raw, []Domain{DomainCoreAuth}, "", "")
		opts := (&App{cfg: cfg}).authMountOptions(keep)
		require.True(t, opts.DedicatedD)
		require.Equal(t, "tenant-cfg", opts.PinnedTenant)
	})

	t.Run("env false overrides conf dedicatedD back to platform", func(t *testing.T) {
		t.Setenv("IAM_DEDICATED_D", "false")
		t.Setenv("IAM_PINNED_TENANT", "")
		raw := &pkconfig.Config{OIDC: pkconfig.OIDC{
			Issuer:     "https://iam.example.com/oidc",
			DedicatedD: true,
		}}
		cfg := FromPkgConfig(raw, []Domain{DomainCoreAuth}, "", "")
		require.False(t, cfg.DedicatedD, "env IAM_DEDICATED_D=false 应覆盖 conf=true")
		require.Empty(t, cfg.PinnedTenant)
		opts := (&App{cfg: cfg}).authMountOptions(keep)
		require.False(t, opts.DedicatedD, "有效值回到平台实例时 auth.Options 不得残留 D 标记")
		require.Empty(t, opts.PinnedTenant)
	})
}
