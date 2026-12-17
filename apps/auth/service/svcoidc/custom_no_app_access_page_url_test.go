// 文件名按字典序有意排在 login_log_test.go 之前（原因同 custom_login_page_url_test.go 头注）。
package svcoidc

import (
	"context"
	"net/url"
	"testing"
	"time"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/zitadel/oidc/v3/pkg/op"
)

const noAppAccessTestIssuer = "https://iam.example.com/oidc"

// seedNoAppAccessPageTestClient 播种一个带 no_app_access_page_url 的 client。
// redirectURIs 传 nil 时用与 noAppAccessPageURL 同源的 /callback 兜底（运行期要复查同源）。
func seedNoAppAccessPageTestClient(t *testing.T, id, code, issuer, noAppAccessPageURL string, redirectURIs []string, source model.ApplicationClientSource, status model.ApplicationClientStatus) {
	t.Helper()
	if redirectURIs == nil && noAppAccessPageURL != "" {
		if u, err := url.Parse(noAppAccessPageURL); err == nil && u.Scheme != "" && u.Host != "" {
			redirectURIs = []string{u.Scheme + "://" + u.Host + "/callback"}
		}
	}
	client := &model.ApplicationClientEntity{
		AppID:                  "app-1",
		Code:                   code,
		Issuer:                 issuer,
		Name:                   "无应用准入提示页客户端",
		NoAppAccessPageURL:     noAppAccessPageURL,
		RedirectURIs:           model.RedirectURIList(redirectURIs),
		PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes:             model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:          model.ResponseTypeList{model.ResponseTypeCode},
		AllowedOrigins:         model.AllowedOriginList{},
		DefaultScopes:          model.DefaultScopeList{model.ScopeOpenID},
		Status:                 status,
		Source:                 source,
	}
	client.ID = id
	if err := dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).Create(client).Error; err != nil {
		t.Fatalf("seed application_client: %v", err)
	}
}

func noAppAccessTestAuthReq(id, clientID, issuer string) *oidcop.AuthRequest {
	return &oidcop.AuthRequest{
		ID:           id,
		ClientID:     clientID,
		Issuer:       issuer,
		RedirectURI:  "https://app.example.com/callback",
		ResponseType: "code",
		ExpiresAt:    time.Now().Add(time.Hour),
	}
}

func newNoAppAccessPageTestSvc(t *testing.T, store *loginPageTestStore) *oidcAuthSvc {
	t.Helper()
	testutil.SetupSQLite(t, &model.ApplicationClientEntity{})
	storage := oidcop.NewOIDCStorage(store, nil, nil, "")
	return &oidcAuthSvc{db: dbclient.IamDB, provider: &OIDCProvider{Storage: storage}}
}

func setNoAppAccessPageTestConf(t *testing.T, cors []string) {
	t.Helper()
	prev := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{
		Issuer:           noAppAccessTestIssuer,
		FrontendLoginURL: "http://localhost:4000/login",
		CORSAllowOrigins: cors,
	}}
	t.Cleanup(func() { appconfig.Conf = prev })
}

// TestResolveNoAppAccessPageURLReturnsCustomURL 配置有效且与 issuer 同源 → 返回原 URL
// （不带任何参数；?error=no_app_access 由 ctroidc 固定拼接）。
func TestResolveNoAppAccessPageURLReturnsCustomURL(t *testing.T) {
	setNoAppAccessPageTestConf(t, nil)
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{
		"ar-1": noAppAccessTestAuthReq("ar-1", "no_app_client", noAppAccessTestIssuer),
	}}
	svc := newNoAppAccessPageTestSvc(t, store)
	seedNoAppAccessPageTestClient(t, "client-n1", "no_app_client", noAppAccessTestIssuer,
		"https://iam.example.com/no-access", []string{"https://iam.example.com/callback"},
		model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)

	ctx := oidcctx.WithIssuer(context.Background(), noAppAccessTestIssuer)
	if got := svc.ResolveNoAppAccessPageURL(ctx, "ar-1"); got != "https://iam.example.com/no-access" {
		t.Fatalf("ResolveNoAppAccessPageURL = %q", got)
	}
}

// TestResolveNoAppAccessPageURLNotConfiguredFallsBack 未配置 → ""（调用方保持原 403）。
func TestResolveNoAppAccessPageURLNotConfiguredFallsBack(t *testing.T) {
	setNoAppAccessPageTestConf(t, nil)
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{
		"ar-1": noAppAccessTestAuthReq("ar-1", "no_app_client", noAppAccessTestIssuer),
	}}
	svc := newNoAppAccessPageTestSvc(t, store)
	seedNoAppAccessPageTestClient(t, "client-n1", "no_app_client", noAppAccessTestIssuer,
		"", nil, model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)

	ctx := oidcctx.WithIssuer(context.Background(), noAppAccessTestIssuer)
	if got := svc.ResolveNoAppAccessPageURL(ctx, "ar-1"); got != "" {
		t.Fatalf("未配置 no_app_access_page_url 应回落, got %q", got)
	}
}

// TestResolveNoAppAccessPageURLRejectsInvalidConfig 各类失败 → ""：
// 非法 URL 结构 / 与 redirect_uris 不同源 / builtin / client 停用 / issuer 不匹配 / 未知票据。
func TestResolveNoAppAccessPageURLRejectsInvalidConfig(t *testing.T) {
	ctxWithIssuer := oidcctx.WithIssuer(context.Background(), noAppAccessTestIssuer)

	t.Run("dirty url (query)", func(t *testing.T) {
		setNoAppAccessPageTestConf(t, nil)
		store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": noAppAccessTestAuthReq("ar-1", "c1", noAppAccessTestIssuer)}}
		svc := newNoAppAccessPageTestSvc(t, store)
		seedNoAppAccessPageTestClient(t, "client-1", "c1", noAppAccessTestIssuer,
			"https://iam.example.com/no-access?x=1", []string{"https://iam.example.com/callback"},
			model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, "ar-1"); got != "" {
			t.Fatalf("带 query 的脏 URL 必须回落, got %q", got)
		}
	})

	t.Run("origin not in redirect_uris", func(t *testing.T) {
		setNoAppAccessPageTestConf(t, []string{"https://other.example.com"})
		store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": noAppAccessTestAuthReq("ar-1", "c1", noAppAccessTestIssuer)}}
		svc := newNoAppAccessPageTestSvc(t, store)
		seedNoAppAccessPageTestClient(t, "client-1", "c1", noAppAccessTestIssuer,
			"https://pages.example.com/no-access", []string{"https://app.example.com/callback"},
			model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, "ar-1"); got != "" {
			t.Fatalf("origin 不在 redirect_uris 必须回落, got %q", got)
		}
	})

	t.Run("builtin", func(t *testing.T) {
		setNoAppAccessPageTestConf(t, nil)
		store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": noAppAccessTestAuthReq("ar-1", "c1", noAppAccessTestIssuer)}}
		svc := newNoAppAccessPageTestSvc(t, store)
		seedNoAppAccessPageTestClient(t, "client-1", "c1", noAppAccessTestIssuer,
			"https://iam.example.com/no-access", []string{"https://iam.example.com/callback"},
			model.ApplicationClientSourceBuiltin, model.ApplicationClientStatusEnable)
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, "ar-1"); got != "" {
			t.Fatalf("builtin 必须回落, got %q", got)
		}
	})

	t.Run("disabled client", func(t *testing.T) {
		setNoAppAccessPageTestConf(t, nil)
		store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": noAppAccessTestAuthReq("ar-1", "c1", noAppAccessTestIssuer)}}
		svc := newNoAppAccessPageTestSvc(t, store)
		seedNoAppAccessPageTestClient(t, "client-1", "c1", noAppAccessTestIssuer,
			"https://iam.example.com/no-access", []string{"https://iam.example.com/callback"},
			model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusDisable)
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, "ar-1"); got != "" {
			t.Fatalf("停用客户端必须回落, got %q", got)
		}
	})

	t.Run("issuer mismatch", func(t *testing.T) {
		setNoAppAccessPageTestConf(t, nil)
		store := &loginPageTestStore{byID: map[string]op.AuthRequest{
			"ar-1": noAppAccessTestAuthReq("ar-1", "c1", "https://tenant-a.example.com/oidc"),
		}}
		svc := newNoAppAccessPageTestSvc(t, store)
		seedNoAppAccessPageTestClient(t, "client-1", "c1", noAppAccessTestIssuer,
			"https://iam.example.com/no-access", []string{"https://iam.example.com/callback"},
			model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, "ar-1"); got != "" {
			t.Fatalf("issuer 不匹配必须回落, got %q", got)
		}
	})

	t.Run("cross origin not in cors allow list", func(t *testing.T) {
		setNoAppAccessPageTestConf(t, nil)
		store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": noAppAccessTestAuthReq("ar-1", "c1", noAppAccessTestIssuer)}}
		svc := newNoAppAccessPageTestSvc(t, store)
		seedNoAppAccessPageTestClient(t, "client-1", "c1", noAppAccessTestIssuer,
			"https://pages.example.com/no-access", []string{"https://pages.example.com/callback"},
			model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, "ar-1"); got != "" {
			t.Fatalf("跨源未列 corsAllowOrigins 必须回落, got %q", got)
		}
		// 精确列入该 origin → 放行。
		setNoAppAccessPageTestConf(t, []string{"https://pages.example.com"})
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, "ar-1"); got != "https://pages.example.com/no-access" {
			t.Fatalf("跨源已列 corsAllowOrigins 应放行, got %q", got)
		}
	})

	t.Run("unknown auth request and empty id", func(t *testing.T) {
		setNoAppAccessPageTestConf(t, nil)
		store := &loginPageTestStore{byID: map[string]op.AuthRequest{}}
		svc := newNoAppAccessPageTestSvc(t, store)
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, "ar-missing"); got != "" {
			t.Fatalf("未知票据必须回落, got %q", got)
		}
		if got := svc.ResolveNoAppAccessPageURL(ctxWithIssuer, ""); got != "" {
			t.Fatalf("空 authRequestID 必须回落, got %q", got)
		}
	})
}

// TestResolveNoAppAccessPageURLIsolatedByIssuer 双 issuer 同 client code → 各配各的、不串。
func TestResolveNoAppAccessPageURLIsolatedByIssuer(t *testing.T) {
	setNoAppAccessPageTestConf(t, nil)
	const issuerB = "https://tenant-b.example.com/oidc"
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{
		"ar-a": noAppAccessTestAuthReq("ar-a", "shared_code", noAppAccessTestIssuer),
		"ar-b": noAppAccessTestAuthReq("ar-b", "shared_code", issuerB),
	}}
	svc := newNoAppAccessPageTestSvc(t, store)
	seedNoAppAccessPageTestClient(t, "client-a", "shared_code", noAppAccessTestIssuer,
		"https://iam.example.com/no-access-a", []string{"https://iam.example.com/callback"},
		model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
	seedNoAppAccessPageTestClient(t, "client-b", "shared_code", issuerB,
		"https://tenant-b.example.com/no-access-b", []string{"https://tenant-b.example.com/callback"},
		model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)

	ctxA := oidcctx.WithIssuer(context.Background(), noAppAccessTestIssuer)
	ctxB := oidcctx.WithIssuer(context.Background(), issuerB)
	if got := svc.ResolveNoAppAccessPageURL(ctxA, "ar-a"); got != "https://iam.example.com/no-access-a" {
		t.Fatalf("issuer A 应得 A 的地址, got %q", got)
	}
	if got := svc.ResolveNoAppAccessPageURL(ctxB, "ar-b"); got != "https://tenant-b.example.com/no-access-b" {
		t.Fatalf("issuer B 应得 B 的地址, got %q", got)
	}
	// 交叉：A 的票据配 B 的请求 issuer → 不匹配（ar-a.Issuer=A != ctxB）→ 回落。
	if got := svc.ResolveNoAppAccessPageURL(ctxB, "ar-a"); got != "" {
		t.Fatalf("跨 issuer 不得串, got %q", got)
	}
}
