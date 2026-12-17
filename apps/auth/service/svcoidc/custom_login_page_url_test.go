// 文件名按字典序有意排在 login_log_test.go 之前：login_log_test 里
// TestRecordOIDCLoginLogSurvivesUnavailableDB 做过 Done+Initialize，会把 testsetup 的
// sync.Once 留在「已消费」状态；本文件用 testutil.SetupSQLite 且 Cleanup 会清掉全局
// iam db 注册，若排在它后面，会让后续 testsetup.Initialize 变成 no-op（dbclient.IamDB nil）。
// 挪文件时请保持这个相对顺序，或把该用例改成不依赖残留全局状态。
package svcoidc

import (
	"context"
	"errors"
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

const loginPageTestIssuer = "https://iam.example.com/oidc"

// loginPageTestStore 只覆盖 AuthRequestByID：按 id 返回预置票据（其余方法走包内 stub 的空实现）。
type loginPageTestStore struct {
	stubProtocolStateStore
	byID map[string]op.AuthRequest
}

func (s *loginPageTestStore) AuthRequestByID(ctx context.Context, id string) (op.AuthRequest, error) {
	if r, ok := s.byID[id]; ok {
		return r, nil
	}
	return nil, errors.New("auth request not found")
}

func setLoginPageURLTestConf(t *testing.T, cors []string) {
	t.Helper()
	prev := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{
		Issuer:           loginPageTestIssuer,
		FrontendLoginURL: "http://localhost:4000/login",
		CORSAllowOrigins: cors,
	}}
	t.Cleanup(func() { appconfig.Conf = prev })
}

// newLoginPageURLTestSvc 起 sqlite 库 + 一个只用内存协议态的 provider（不依赖 Redis）。
func newLoginPageURLTestSvc(t *testing.T, store *loginPageTestStore) *oidcAuthSvc {
	t.Helper()
	testutil.SetupSQLite(t, &model.ApplicationClientEntity{})
	storage := oidcop.NewOIDCStorage(store, nil, nil, "")
	return &oidcAuthSvc{db: dbclient.IamDB, provider: &OIDCProvider{Storage: storage}}
}

// loginPageTestRedirectURIs 返回夹具 client 的 redirect_uris：写路径的信任来源就是
// 「同源 redirect_uri」（login_page_url 的 origin 必须属于某条 redirect_uris），运行期
// oidcpage.Resolve 现在会复查这条同源约束，所以夹具必须按同款口径登记。
func loginPageTestRedirectURIs(loginPageURL string) model.RedirectURIList {
	uris := model.RedirectURIList{"https://app.example.com/callback"}
	if u, err := url.Parse(loginPageURL); err == nil && u.Scheme != "" && u.Host != "" {
		sameOrigin := u.Scheme + "://" + u.Host + "/callback"
		if sameOrigin != uris[0] {
			uris = append(uris, sameOrigin)
		}
	}
	return uris
}

func seedLoginPageTestClient(t *testing.T, loginPageURL string, source model.ApplicationClientSource, status model.ApplicationClientStatus) {
	t.Helper()
	client := &model.ApplicationClientEntity{
		AppID:                  "app-1",
		Code:                   "my_client",
		Issuer:                 loginPageTestIssuer,
		Name:                   "自定义登录页客户端",
		LoginPageURL:           loginPageURL,
		RedirectURIs:           loginPageTestRedirectURIs(loginPageURL),
		PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes:             model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:          model.ResponseTypeList{model.ResponseTypeCode},
		AllowedOrigins:         model.AllowedOriginList{},
		DefaultScopes:          model.DefaultScopeList{model.ScopeOpenID},
		Status:                 status,
		Source:                 source,
	}
	client.ID = "client-1"
	if err := dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).Create(client).Error; err != nil {
		t.Fatalf("seed application_client: %v", err)
	}
}

func loginPageTestAuthReq(issuer string) *oidcop.AuthRequest {
	return &oidcop.AuthRequest{
		ID:           "ar-1",
		ClientID:     "my_client",
		Issuer:       issuer,
		RedirectURI:  "https://app.example.com/callback",
		ResponseType: "code",
		ExpiresAt:    time.Now().Add(time.Hour),
	}
}

func TestResolveLoginPageURLSameOriginWithIssuerReturnsCustomURL(t *testing.T) {
	setLoginPageURLTestConf(t, nil)
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": loginPageTestAuthReq(loginPageTestIssuer)}}
	svc := newLoginPageURLTestSvc(t, store)
	// 与 issuer 同源 → 同源请求无需 CORS（corsAllowOrigins 为空也放行）。
	seedLoginPageTestClient(t, "https://iam.example.com/login", model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)

	ctx := oidcctx.WithIssuer(context.Background(), loginPageTestIssuer)
	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "https://iam.example.com/login?authRequestID=ar-1" {
		t.Fatalf("ResolveLoginPageURL = %q", got)
	}
}

func TestResolveLoginPageURLNoConfigReturnsEmpty(t *testing.T) {
	setLoginPageURLTestConf(t, nil)
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": loginPageTestAuthReq(loginPageTestIssuer)}}
	svc := newLoginPageURLTestSvc(t, store)
	seedLoginPageTestClient(t, "", model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
	ctx := oidcctx.WithIssuer(context.Background(), loginPageTestIssuer)
	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "" {
		t.Fatalf("未配置 login_page_url 应回落 = %q", got)
	}
}

func TestResolveLoginPageURLRejectsIssuerMismatch(t *testing.T) {
	setLoginPageURLTestConf(t, nil)
	// A issuer 的票据送到 B issuer：即使 client_id 相同（同 client 行），也不得外跳自定义页。
	otherIssuer := "https://tenant-a.example.com/oidc"
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": loginPageTestAuthReq(otherIssuer)}}
	svc := newLoginPageURLTestSvc(t, store)
	seedLoginPageTestClient(t, "https://app.example.com/login", model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
	ctx := oidcctx.WithIssuer(context.Background(), loginPageTestIssuer)

	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "" {
		t.Fatalf("issuer 不匹配必须不跳自定义页, got %q", got)
	}

	// 票据 issuer 为空同样不得外跳。
	store.byID["ar-1"] = loginPageTestAuthReq("")
	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "" {
		t.Fatalf("issuer 为空必须不跳自定义页, got %q", got)
	}

	// 请求上下文没有 issuer（未经过 hostresolve）：单 issuer 部署回落静态 issuer；
	// 此时票据 issuer 也是空 → 不匹配 → 仍不得跳自定义页。
	if got := svc.ResolveLoginPageURL(context.Background(), "ar-1"); got != "" {
		t.Fatalf("票据 issuer 与静态 issuer 不匹配必须回落, got %q", got)
	}
}

// TestResolveLoginPageURLFallsBackToStaticIssuerForSingleIssuerDeployment
// 独立 auth（单 issuer、未挂 Host 解析中间件）没有 oidcctx：回落静态 issuer 后仍能解析。
func TestResolveLoginPageURLFallsBackToStaticIssuerForSingleIssuerDeployment(t *testing.T) {
	setLoginPageURLTestConf(t, nil) // 含 OIDC.Issuer = loginPageTestIssuer
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": loginPageTestAuthReq(loginPageTestIssuer)}}
	svc := newLoginPageURLTestSvc(t, store)
	seedLoginPageTestClient(t, "https://iam.example.com/login", model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)

	// 无 oidcctx（单 issuer 部署）→ 静态 issuer 兜底，同源登录页照样可解析。
	if got := svc.ResolveLoginPageURL(context.Background(), "ar-1"); got != "https://iam.example.com/login?authRequestID=ar-1" {
		t.Fatalf("单 issuer 回落解析 = %q", got)
	}
}

func TestResolveLoginPageURLBuiltinClientAlwaysFallsBack(t *testing.T) {
	setLoginPageURLTestConf(t, nil)
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": loginPageTestAuthReq(loginPageTestIssuer)}}
	svc := newLoginPageURLTestSvc(t, store)
	// 即使库里被绕过写入了 login_page_url，builtin 行也一律回落统一页。
	seedLoginPageTestClient(t, "https://app.example.com/login", model.ApplicationClientSourceBuiltin, model.ApplicationClientStatusEnable)
	ctx := oidcctx.WithIssuer(context.Background(), loginPageTestIssuer)
	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "" {
		t.Fatalf("builtin 客户端必须回落, got %q", got)
	}
}

func TestResolveLoginPageURLCrossOriginRequiresCORSAllowList(t *testing.T) {
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": loginPageTestAuthReq(loginPageTestIssuer)}}
	svc := newLoginPageURLTestSvc(t, store)
	seedLoginPageTestClient(t, "https://pages.example.com/login", model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
	ctx := oidcctx.WithIssuer(context.Background(), loginPageTestIssuer)

	// 白名单为空 → 跨源不回跳（不接受「动态回显任意 Origin」的旧兜底）。
	setLoginPageURLTestConf(t, nil)
	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "" {
		t.Fatalf("跨源未列 CORS 白名单必须回落, got %q", got)
	}

	// 精确列入该 origin → 放行。
	setLoginPageURLTestConf(t, []string{"https://pages.example.com"})
	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "https://pages.example.com/login?authRequestID=ar-1" {
		t.Fatalf("跨源已列 CORS 白名单应放行, got %q", got)
	}

	// 其它 origin 不匹配 → 回落。
	setLoginPageURLTestConf(t, []string{"https://other.example.com"})
	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "" {
		t.Fatalf("无关 origin 不得放行, got %q", got)
	}
}

func TestResolveLoginPageURLEdgeCases(t *testing.T) {
	setLoginPageURLTestConf(t, nil)
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": loginPageTestAuthReq(loginPageTestIssuer)}}
	svc := newLoginPageURLTestSvc(t, store)
	seedLoginPageTestClient(t, "https://app.example.com/login", model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusEnable)
	ctx := oidcctx.WithIssuer(context.Background(), loginPageTestIssuer)

	if got := svc.ResolveLoginPageURL(ctx, ""); got != "" {
		t.Fatalf("空 authRequestID 应返回空, got %q", got)
	}
	if got := svc.ResolveLoginPageURL(ctx, "ar-missing"); got != "" {
		t.Fatalf("未知票据应返回空, got %q", got)
	}
}

func TestResolveLoginPageURLDisabledClientFallsBack(t *testing.T) {
	setLoginPageURLTestConf(t, nil)
	store := &loginPageTestStore{byID: map[string]op.AuthRequest{"ar-1": loginPageTestAuthReq(loginPageTestIssuer)}}
	svc := newLoginPageURLTestSvc(t, store)
	seedLoginPageTestClient(t, "https://app.example.com/login", model.ApplicationClientSourceThirdParty, model.ApplicationClientStatusDisable)
	ctx := oidcctx.WithIssuer(context.Background(), loginPageTestIssuer)
	if got := svc.ResolveLoginPageURL(ctx, "ar-1"); got != "" {
		t.Fatalf("停用客户端应回落, got %q", got)
	}
}
