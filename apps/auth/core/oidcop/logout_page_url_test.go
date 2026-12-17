package oidcop

import (
	"context"
	"testing"

	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"gorm.io/gorm"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
)

const logoutPageTestIssuer = "https://iam.example.com/oidc"

func setLogoutPageTestConf(t *testing.T, cors []string) {
	t.Helper()
	prev := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{
		OIDC: pkgconfig.OIDC{Issuer: logoutPageTestIssuer, CORSAllowOrigins: cors},
	}
	t.Cleanup(func() { appconfig.Conf = prev })
}

func seedLogoutPageClient(t *testing.T, db *gorm.DB, code, issuer string, mutate func(*model.ApplicationClientEntity)) {
	t.Helper()
	c := &model.ApplicationClientEntity{
		Code:                   code,
		Issuer:                 issuer,
		Name:                   "logout-page unit client",
		RedirectURIs:           model.RedirectURIList{"https://iam.example.com/callback"},
		PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		Status:                 model.ApplicationClientStatusEnable,
		Source:                 model.ApplicationClientSourceThirdParty,
		LoggedOutPageURL:       "https://iam.example.com/logged-out",
	}
	c.ID = "client-" + code
	if mutate != nil {
		mutate(c)
	}
	if err := db.Create(c).Error; err != nil {
		t.Fatalf("seed application_client: %v", err)
	}
}

func TestIsDefaultLoggedOutRedirectURI(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{PathLoggedOut, true},
		{PathLoggedOut + "?state=abc", true},
		{PathLoggedOut + "?state=", true},
		{"https://iam.example.com/oidc/logged-out", false},
		{"/oidc/logged-out?x=1", false},
		{"/oidc/logged-out/", false},
		{"/oidc/logged-out2", false},
		{"", false},
		{"//evil.example.com/oidc/logged-out", false},
	}
	for _, c := range cases {
		if got := isDefaultLoggedOutRedirectURI(c.raw); got != c.want {
			t.Errorf("isDefaultLoggedOutRedirectURI(%q) = %v, want %v", c.raw, got, c.want)
		}
	}
}

// TestFinalLogoutRedirectURIDecision 覆盖 finalLogoutRedirectURI 的全部判定分支（不走 HTTP）。
func TestFinalLogoutRedirectURIDecision(t *testing.T) {
	setLogoutPageTestConf(t, nil)
	db := testutil.SetupSQLite(t, &model.ApplicationClientEntity{})
	seedLogoutPageClient(t, db, "custom_logout", logoutPageTestIssuer, nil)

	claimsFor := func(issuer, azp string) *oidc.IDTokenClaims {
		return &oidc.IDTokenClaims{TokenClaims: oidc.TokenClaims{Issuer: issuer, AuthorizedParty: azp}}
	}
	ctx := op.ContextWithIssuer(context.Background(), logoutPageTestIssuer)

	base := func() *op.EndSessionRequest {
		return &op.EndSessionRequest{
			UserID:            "person:88",
			ClientID:          "custom_logout",
			IDTokenHintClaims: claimsFor(logoutPageTestIssuer, "custom_logout"),
			RedirectURI:       PathLoggedOut,
		}
	}

	t.Run("valid hint default path -> custom page", func(t *testing.T) {
		if got := finalLogoutRedirectURI(ctx, base()); got != "https://iam.example.com/logged-out" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("explicit metadata always wins", func(t *testing.T) {
		r := base()
		r.RedirectURI = "https://rp.example.com/logged-out?state=s"
		e := context.WithValue(ctx, ExplicitPostLogoutRedirectKey, true)
		if got := finalLogoutRedirectURI(e, r); got != r.RedirectURI {
			t.Fatalf("explicit must win, got %q", got)
		}
	})

	t.Run("no trusted hint (nil claims) -> fallback", func(t *testing.T) {
		r := base()
		r.IDTokenHintClaims = nil
		if got := finalLogoutRedirectURI(ctx, r); got != PathLoggedOut {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("azp mismatch -> fallback", func(t *testing.T) {
		r := base()
		r.IDTokenHintClaims = claimsFor(logoutPageTestIssuer, "other_client")
		if got := finalLogoutRedirectURI(ctx, r); got != PathLoggedOut {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("empty azp -> fallback", func(t *testing.T) {
		r := base()
		r.IDTokenHintClaims = claimsFor(logoutPageTestIssuer, "")
		if got := finalLogoutRedirectURI(ctx, r); got != PathLoggedOut {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("non-default redirect URI -> fallback", func(t *testing.T) {
		r := base()
		r.RedirectURI = "https://rp.example.com/logged-out"
		if got := finalLogoutRedirectURI(ctx, r); got != r.RedirectURI {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("default path with state still recognised", func(t *testing.T) {
		r := base()
		r.RedirectURI = PathLoggedOut + "?state=xyz"
		if got := finalLogoutRedirectURI(ctx, r); got != "https://iam.example.com/logged-out" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("issuer mismatch -> fallback", func(t *testing.T) {
		r := base()
		r.IDTokenHintClaims = claimsFor("https://other.example.com/oidc", "custom_logout")
		if got := finalLogoutRedirectURI(ctx, r); got != PathLoggedOut {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("no trusted issuer -> fallback", func(t *testing.T) {
		r := base()
		prev := appconfig.Conf
		appconfig.Conf = nil // 无 oidcctx 也无 config issuer 也无 op issuer 上下文 → fail-closed
		defer func() { appconfig.Conf = prev }()
		if got := finalLogoutRedirectURI(context.Background(), r); got != PathLoggedOut {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("trusted issuer via oidcctx", func(t *testing.T) {
		c := oidcctx.WithIssuer(context.Background(), logoutPageTestIssuer)
		if got := finalLogoutRedirectURI(c, base()); got != "https://iam.example.com/logged-out" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("disabled client -> fallback", func(t *testing.T) {
		seedLogoutPageClient(t, db, "disabled_client", logoutPageTestIssuer, func(c *model.ApplicationClientEntity) {
			c.Status = model.ApplicationClientStatusDisable
		})
		r := base()
		r.ClientID = "disabled_client"
		r.IDTokenHintClaims = claimsFor(logoutPageTestIssuer, "disabled_client")
		if got := finalLogoutRedirectURI(ctx, r); got != PathLoggedOut {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("builtin client -> fallback", func(t *testing.T) {
		seedLogoutPageClient(t, db, "builtin_client", logoutPageTestIssuer, func(c *model.ApplicationClientEntity) {
			c.Source = model.ApplicationClientSourceBuiltin
		})
		r := base()
		r.ClientID = "builtin_client"
		r.IDTokenHintClaims = claimsFor(logoutPageTestIssuer, "builtin_client")
		if got := finalLogoutRedirectURI(ctx, r); got != PathLoggedOut {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("no logged_out_page_url -> fallback", func(t *testing.T) {
		seedLogoutPageClient(t, db, "no_page", logoutPageTestIssuer, func(c *model.ApplicationClientEntity) {
			c.LoggedOutPageURL = ""
		})
		r := base()
		r.ClientID = "no_page"
		r.IDTokenHintClaims = claimsFor(logoutPageTestIssuer, "no_page")
		if got := finalLogoutRedirectURI(ctx, r); got != PathLoggedOut {
			t.Fatalf("got %q", got)
		}
	})
}
