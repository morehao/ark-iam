package oidcpage

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/golib/dbaccess/gormdao"
)

const testIssuer = "https://iam.example.com/oidc"

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:oidcpage_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&model.ApplicationClientEntity{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func testDBGetter(db *gorm.DB) gormdao.DBGetter {
	return func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }
}

func seedClient(t *testing.T, db *gorm.DB, id, code, issuer string, mutate func(c *model.ApplicationClientEntity)) {
	t.Helper()
	c := &model.ApplicationClientEntity{
		AppID:          "app-1",
		Code:           code,
		Issuer:         issuer,
		Name:           "test client",
		RedirectURIs:   model.RedirectURIList{"https://app.example.com/callback"},
		GrantTypes:     model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:  model.ResponseTypeList{model.ResponseTypeCode},
		AllowedOrigins: model.AllowedOriginList{},
		DefaultScopes:  model.DefaultScopeList{model.ScopeOpenID},
		Status:         model.ApplicationClientStatusEnable,
		Source:         model.ApplicationClientSourceThirdParty,
	}
	c.ID = id
	if mutate != nil {
		mutate(c)
	}
	if err := db.Create(c).Error; err != nil {
		t.Fatalf("seed application_client: %v", err)
	}
}

func TestPageKindFieldValue(t *testing.T) {
	c := &model.ApplicationClientEntity{
		LoginPageURL:       "https://app.example.com/login",
		NoAppAccessPageURL: "https://app.example.com/no-access",
		LoggedOutPageURL:   "https://app.example.com/logged-out",
	}
	if got := PageKindLoginPage.fieldValue(c); got != c.LoginPageURL {
		t.Fatalf("login page field = %q", got)
	}
	if got := PageKindNoAppAccessPage.fieldValue(c); got != c.NoAppAccessPageURL {
		t.Fatalf("no access page field = %q", got)
	}
	if got := PageKindLoggedOutPage.fieldValue(c); got != c.LoggedOutPageURL {
		t.Fatalf("logged out field = %q", got)
	}
	if got := PageKind("bogus").fieldValue(c); got != "" {
		t.Fatalf("unknown kind must be empty, got %q", got)
	}
	if got := PageKindLoginPage.fieldValue(nil); got != "" {
		t.Fatalf("nil client must be empty, got %q", got)
	}
}

// TestResolve 共用解析的校验链：有效 → 返回已验证 URL；各类失败 → ""。
func TestResolve(t *testing.T) {
	ctx := context.Background()
	policy := Policy{}

	t.Run("valid login page same origin as issuer", func(t *testing.T) {
		db := newTestDB(t)
		seedClient(t, db, "c1", "my_client", testIssuer, func(c *model.ApplicationClientEntity) {
			c.LoginPageURL = "https://iam.example.com/login"
			c.RedirectURIs = model.RedirectURIList{"https://iam.example.com/callback"}
		})
		got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindLoginPage, policy)
		if got != "https://iam.example.com/login" {
			t.Fatalf("Resolve = %q", got)
		}
	})

	t.Run("wrong kind returns empty when field for that kind is empty", func(t *testing.T) {
		db := newTestDB(t)
		seedClient(t, db, "c1", "my_client", testIssuer, func(c *model.ApplicationClientEntity) {
			c.LoginPageURL = "https://iam.example.com/login"
		})
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindNoAppAccessPage, policy); got != "" {
			t.Fatalf("no_app_access not configured → empty, got %q", got)
		}
	})

	t.Run("disabled client", func(t *testing.T) {
		db := newTestDB(t)
		seedClient(t, db, "c1", "my_client", testIssuer, func(c *model.ApplicationClientEntity) {
			c.LoginPageURL = "https://iam.example.com/login"
			c.Status = model.ApplicationClientStatusDisable
		})
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindLoginPage, policy); got != "" {
			t.Fatalf("disabled client must fall back, got %q", got)
		}
	})

	t.Run("builtin client", func(t *testing.T) {
		db := newTestDB(t)
		seedClient(t, db, "c1", "my_client", testIssuer, func(c *model.ApplicationClientEntity) {
			c.LoginPageURL = "https://iam.example.com/login"
			c.Source = model.ApplicationClientSourceBuiltin
		})
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindLoginPage, policy); got != "" {
			t.Fatalf("builtin client must fall back, got %q", got)
		}
	})

	t.Run("issuer mismatch (other issuer client with same code exists)", func(t *testing.T) {
		db := newTestDB(t)
		seedClient(t, db, "c1", "my_client", "https://other.example.com/oidc", func(c *model.ApplicationClientEntity) {
			c.LoginPageURL = "https://other.example.com/login"
		})
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindLoginPage, policy); got != "" {
			t.Fatalf("issuer mismatch must not resolve another issuer's client, got %q", got)
		}
	})

	t.Run("runtime recheck: origin no longer in redirect_uris", func(t *testing.T) {
		db := newTestDB(t)
		seedClient(t, db, "c1", "my_client", testIssuer, func(c *model.ApplicationClientEntity) {
			// 写路径放过时同源，之后 redirect_uris 改掉了 → 运行期必须拒绝。
			c.LoginPageURL = "https://old.example.com/login"
			c.RedirectURIs = model.RedirectURIList{"https://new.example.com/callback"}
		})
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindLoginPage, policy); got != "" {
			t.Fatalf("origin no longer in redirect_uris must fall back, got %q", got)
		}
	})

	t.Run("url structure: query / fragment / userinfo rejected", func(t *testing.T) {
		dirty := []string{
			"https://iam.example.com/login?x=1",
			"https://iam.example.com/login?",
			"https://iam.example.com/login#frag",
			"https://iam.example.com/login#",
			"https://user:pass@iam.example.com/login",
		}
		for _, raw := range dirty {
			db := newTestDB(t)
			seedClient(t, db, "c1", "my_client", testIssuer, func(c *model.ApplicationClientEntity) {
				c.LoginPageURL = raw
			})
			if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindLoginPage, policy); got != "" {
				t.Fatalf("dirty url %q must fall back, got %q", raw, got)
			}
		}
	})

	t.Run("cross origin needs corsAllowOrigins hit", func(t *testing.T) {
		db := newTestDB(t)
		seedClient(t, db, "c1", "my_client", testIssuer, func(c *model.ApplicationClientEntity) {
			c.NoAppAccessPageURL = "https://pages.example.com/no-access"
			c.RedirectURIs = model.RedirectURIList{"https://pages.example.com/callback"}
		})
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindNoAppAccessPage, policy); got != "" {
			t.Fatalf("cross origin not allowed → empty, got %q", got)
		}
		withCORS := Policy{CORSAllowOrigins: []string{"https://pages.example.com"}}
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindNoAppAccessPage, withCORS); got != "https://pages.example.com/no-access" {
			t.Fatalf("cross origin in corsAllowOrigins should pass, got %q", got)
		}
		otherCORS := Policy{CORSAllowOrigins: []string{"https://other.example.com"}}
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "my_client", PageKindNoAppAccessPage, otherCORS); got != "" {
			t.Fatalf("unrelated origin must not pass, got %q", got)
		}
	})

	t.Run("empty issuer or clientID → empty", func(t *testing.T) {
		db := newTestDB(t)
		seedClient(t, db, "c1", "my_client", testIssuer, func(c *model.ApplicationClientEntity) {
			c.LoginPageURL = "https://iam.example.com/login"
		})
		if got := Resolve(ctx, testDBGetter(db), "", "my_client", PageKindLoginPage, policy); got != "" {
			t.Fatalf("empty issuer → empty, got %q", got)
		}
		if got := Resolve(ctx, testDBGetter(db), testIssuer, "", PageKindLoginPage, policy); got != "" {
			t.Fatalf("empty clientID → empty, got %q", got)
		}
	})
}

// TestResolveDualIssuerDoesNotCross 双 issuer 同 client code 各配各的、不串。
func TestResolveDualIssuerDoesNotCross(t *testing.T) {
	db := newTestDB(t)
	const issuerB = "https://tenant-b.example.com/oidc"
	seedClient(t, db, "c-a", "shared_code", testIssuer, func(c *model.ApplicationClientEntity) {
		c.NoAppAccessPageURL = "https://iam.example.com/no-access-a"
		c.RedirectURIs = model.RedirectURIList{"https://iam.example.com/callback"}
	})
	seedClient(t, db, "c-b", "shared_code", issuerB, func(c *model.ApplicationClientEntity) {
		c.NoAppAccessPageURL = "https://tenant-b.example.com/no-access-b"
		c.RedirectURIs = model.RedirectURIList{"https://tenant-b.example.com/callback"}
	})
	if got := Resolve(context.Background(), testDBGetter(db), testIssuer, "shared_code", PageKindNoAppAccessPage, Policy{}); got != "https://iam.example.com/no-access-a" {
		t.Fatalf("issuer A → A's url, got %q", got)
	}
	if got := Resolve(context.Background(), testDBGetter(db), issuerB, "shared_code", PageKindNoAppAccessPage, Policy{}); got != "https://tenant-b.example.com/no-access-b" {
		t.Fatalf("issuer B → B's url, got %q", got)
	}
}

func TestTrustedIssuer(t *testing.T) {
	if got := TrustedIssuer(context.Background(), "https://static.example.com/oidc"); got != "https://static.example.com/oidc" {
		t.Fatalf("fallback static issuer = %q", got)
	}
	cctx := oidcctx.WithIssuer(context.Background(), "https://tenant-a.example.com/oidc")
	if got := TrustedIssuer(cctx, "https://static.example.com/oidc"); got != "https://tenant-a.example.com/oidc" {
		t.Fatalf("oidcctx issuer should win, got %q", got)
	}
	if got := TrustedIssuer(context.Background(), ""); got != "" {
		t.Fatalf("no issuer anywhere → empty (fail-closed), got %q", got)
	}
}

func TestCORSAllowed(t *testing.T) {
	u := func(raw string) *url.URL {
		p, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", raw, err)
		}
		return p
	}
	if !CORSAllowed(u("https://iam.example.com/login"), testIssuer, nil) {
		t.Fatal("same origin as issuer should pass")
	}
	if CORSAllowed(u("https://pages.example.com/login"), testIssuer, nil) {
		t.Fatal("cross origin without whitelist must fail")
	}
	if !CORSAllowed(u("https://pages.example.com/login"), testIssuer, []string{"https://pages.example.com"}) {
		t.Fatal("cross origin in whitelist should pass")
	}
	if CORSAllowed(u("https://pages.example.com/login"), testIssuer, []string{"https://other.example.com"}) {
		t.Fatal("unrelated origin must fail")
	}
	if CORSAllowed(nil, testIssuer, nil) || CORSAllowed(u("https:///"), testIssuer, nil) {
		t.Fatal("nil or host-less URL must fail")
	}
}
