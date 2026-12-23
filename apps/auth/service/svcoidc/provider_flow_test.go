package svcoidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/dto/dtooidc"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objauth"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/testsetup"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

func TestFullOIDCCodeFlow(t *testing.T) {
	testsetup.Initialize(testsetup.AppNameAuth)
	defer testsetup.Done(testsetup.AppNameAuth)
	seedOIDCClientDB(t, "client-1")

	issuer := "http://localhost:8099/oidc"
	appconfig.Conf = &pkgconfig.Config{
		JWT: pkgconfig.JWT{SignKey: "test-sign-key"},
		OIDC: pkgconfig.OIDC{
			Issuer:        issuer,
			AllowInsecure: true,
		},
	}

	provider, err := SetupOIDCProvider()
	if err != nil {
		t.Fatalf("SetupOIDCProvider failed: %v", err)
	}

	ctx := t.Context()

	authReq, err := provider.Storage.CreateAuthRequest(ctx, &oidc.AuthRequest{
		ClientID:            "client-1",
		RedirectURI:         "https://client.example.com/callback",
		State:               "state-test",
		Scopes:              []string{oidc.ScopeOpenID, oidc.ScopeProfile},
		ResponseType:        oidc.ResponseTypeCode,
		ResponseMode:        oidc.ResponseModeQuery,
		CodeChallenge:       testPKCEChallenge,
		CodeChallengeMethod: oidc.CodeChallengeMethodS256,
		Nonce:               "nonce-test",
	}, "")
	if err != nil {
		t.Fatalf("CreateAuthRequest failed: %v", err)
	}

	svc := &oidcAuthSvc{
		provider: provider,
		authSvc: &fakePasswordAuthenticator{authenticate: func(ctx context.Context, identifier, password string) (*model.PersonEntity, *model.UserEntity, []objauth.TenantOption, error) {
			return &model.PersonEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "88"}}}, &model.UserEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "66"}}, TenantID: "1", PersonID: "88"}, nil, nil
		}},
	}

	ginCtx, _ := gin.CreateTestContext(nil)

	if ginCtx.Request == nil {

		ginCtx.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	}
	ginCtx.Request, _ = http.NewRequest(http.MethodPost, "/oidc/login", nil)
	res, err := svc.CompleteLogin(requestCtx(ginCtx), &dtooidc.OIDCLoginReq{
		AuthRequestID: authReq.GetID(),
		Identifier:    "person@example.com",
		Password:      "Password1",

		Operator: operatorOf(ginCtx)})
	if err != nil {
		t.Fatalf("CompleteLogin failed: %v", err)
	}

	expectedSuffix := "/authorize/callback?id=" + authReq.GetID()
	if !strings.HasSuffix(res.ContinueURL, expectedSuffix) {
		t.Fatalf("continueURL %q does not end with %q", res.ContinueURL, expectedSuffix)
	}

	code, err := op.CreateAuthRequestCode(ctx, authReq, provider.Storage, provider.Provider.Crypto())
	if err != nil {
		t.Fatalf("CreateAuthRequestCode failed: %v", err)
	}
	if code == "" {
		t.Fatal("expected non-empty authorization code")
	}

	foundReq, err := provider.Storage.AuthRequestByCode(ctx, code)
	if err != nil {
		t.Fatalf("AuthRequestByCode failed: %v", err)
	}
	if foundReq.GetID() != authReq.GetID() {
		t.Fatalf("expected auth request ID %s, got %s", authReq.GetID(), foundReq.GetID())
	}

	if !foundReq.Done() {
		t.Fatal("expected auth request to remain completed after code generation")
	}
	if foundReq.GetSubject() != "person:88" {
		t.Fatalf("expected subject person:88, got %q", foundReq.GetSubject())
	}
}

// TestBuildAuthCallbackURLUsesRequestIssuer 覆盖多 issuer 回归：continueURL 必须落在
// 请求 Host 的 issuer（oidcctx 值），而不是进程静态 issuer。否则 D 域登录完成后回调在中央域
// 执行，按 (issuer, code) 反查 D 的 client 报 client not found（运行态实测 bug）。
func TestBuildAuthCallbackURLUsesRequestIssuer(t *testing.T) {
	testsetup.Initialize(testsetup.AppNameAuth)
	defer testsetup.Done(testsetup.AppNameAuth)

	staticIssuer := "https://iam.example.com/oidc"
	appconfig.Conf = &pkgconfig.Config{
		JWT:  pkgconfig.JWT{SignKey: "test-sign-key"},
		OIDC: pkgconfig.OIDC{Issuer: staticIssuer, AllowInsecure: true},
	}
	provider, err := SetupOIDCProvider()
	if err != nil {
		t.Fatalf("SetupOIDCProvider failed: %v", err)
	}

	// 请求上下文携带 D 域 issuer（模拟 Host 中间件写入 oidcctx）。
	dIssuer := "https://tenant-a.example.com/oidc"
	ctxD := oidcctx.WithIssuer(context.Background(), dIssuer)
	got := provider.BuildAuthCallbackURL(ctxD, "ar-x")
	if !strings.HasPrefix(got, dIssuer+"/authorize/callback") {
		t.Fatalf("continueURL 应落在请求 issuer，got %q", got)
	}

	// 无 oidcctx（平台中央/未启用 binding）回退静态 issuer。
	gotStatic := provider.BuildAuthCallbackURL(context.Background(), "ar-y")
	if !strings.HasPrefix(gotStatic, staticIssuer+"/authorize/callback") {
		t.Fatalf("无请求 issuer 时应回退静态 issuer，got %q", gotStatic)
	}
}
