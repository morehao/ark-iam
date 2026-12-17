package svcapplicationclient

import (
	"strings"
	"testing"

	appconfig "github.com/morehao/ark-iam/apps/platformadmin/config"
	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapplicationclient"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/gerror"
)

// TestValidateLoginPageURL 表驱动覆盖写路径校验（设计稿 D3 / C2）：
// 空串合法；https 绝对 URL；无 userinfo / fragment / query；≤2048；
// origin 必须等于某条已登记 HTTPS redirect_uris 的 origin。
func TestValidateLoginPageURL(t *testing.T) {
	redirects := []string{"https://app.example.com/callback", "https://other.example.com/cb"}
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "空串=清空配置", raw: "", want: true},
		{name: "同源合法", raw: "https://app.example.com/login", want: true},
		{name: "同源合法-大小写与默认端口归一", raw: "https://APP.example.com:443/login", want: true},
		{name: "同源合法-另一条 redirect", raw: "https://other.example.com/x/y", want: true},
		{name: "http 不行", raw: "http://app.example.com/login", want: false},
		{name: "别的 origin", raw: "https://evil.example.com/login", want: false},
		{name: "端口不同", raw: "https://app.example.com:8443/login", want: false},
		{name: "带 query", raw: "https://app.example.com/login?next=/", want: false},
		{name: "带 fragment", raw: "https://app.example.com/login#frag", want: false},
		{name: "带 userinfo", raw: "https://user:pass@app.example.com/login", want: false},
		{name: "相对路径", raw: "/login", want: false},
		{name: "后缀骗术域名", raw: "https://app.example.com.evil.com/login", want: false},
		{name: "超长", raw: "https://app.example.com/" + strings.Repeat("a", 2048), want: false},
	}
	for _, c := range cases {
		if got := validateLoginPageURL(c.raw, redirects); got != c.want {
			t.Errorf("%s: validateLoginPageURL(%q) = %v, want %v", c.name, c.raw, got, c.want)
		}
	}

	// 只把 redirect 绑成 http 则不能构成 https 登录页的信任来源（非 dev）。
	if validateLoginPageURL("https://dev.example.com/login", []string{"http://dev.example.com/callback"}) {
		t.Error("http redirect_uri 的 origin 不应成为登录页信任来源")
	}
}

// TestValidateLoginPageURLDevAllowsHTTP 设计稿：dev 环境可按 Server.Env 放行 http（本机联调 / e2e）；
// 生产只收 https。与 pkg/config 对 oidc.consoles.* 的 allowHTTP 判定同口径。
func TestValidateLoginPageURLDevAllowsHTTP(t *testing.T) {
	prev := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{Server: pkgconfig.Server{Env: "dev"}}
	t.Cleanup(func() { appconfig.Conf = prev })

	redirects := []string{"http://localhost:4099/callback"}
	if !validateLoginPageURL("http://localhost:4099/login", redirects) {
		t.Fatal("dev 环境应允许 http 登录页地址（与 http redirect_uris 同源）")
	}
	if validateLoginPageURL("http://localhost:4099:8443/login", redirects) {
		t.Fatal("端口不同仍应被拒")
	}

	appconfig.Conf = &pkgconfig.Config{Server: pkgconfig.Server{Env: "prod"}}
	// 非 dev 的非 loopback http 必须被拒（loopback 例外见下一个测试）。
	if validateLoginPageURL("http://app.example.com/login", []string{"http://app.example.com/callback"}) {
		t.Fatal("非 dev 环境非 loopback 的 http 必须被拒")
	}
}

// TestValidateLoginPageURLLoopbackHTTPAlwaysAllowed 生产（甚至无 dev config）也允许 loopback http：
// gateway 聚合部署下 svcapplicationclient 拿不到 platformadmin 的 config.Conf，本地 e2e 只有
// http://localhost:*。loopback 上的 http 不是公网可利用的信任面，且仍须与已登记 redirect_uris 同源。
func TestValidateLoginPageURLLoopbackHTTPAlwaysAllowed(t *testing.T) {
	prev := appconfig.Conf
	appconfig.Conf = nil // 模拟 gateway 聚合部署：platformadmin config 未加载
	t.Cleanup(func() { appconfig.Conf = prev })

	if !validateLoginPageURL("http://localhost:4099/login", []string{"http://localhost:4099/callback"}) {
		t.Fatal("loopback http 应被允许（与同源 http redirect_uris 匹配）")
	}
	if !validateLoginPageURL("http://127.0.0.1:4099/login", []string{"http://127.0.0.1:4099/callback"}) {
		t.Fatal("127.0.0.1 loopback http 应被允许")
	}
	if validateLoginPageURL("http://app.example.com/login", []string{"http://app.example.com/callback"}) {
		t.Fatal("非 loopback 的 http 仍必须被拒（即使 redirect_uris 有 http 同源）")
	}
}

// TestCreateLoginPageURLAcceptedAndReturned 合法值落库并可由 Detail 读回。
func TestCreateLoginPageURLAcceptedAndReturned(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	resp, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID:        "app1",
		Code:         "iam_client",
		Name:         "接入客户端",
		RedirectURIs: []string{"https://app.example.com/callback"},
		LoginPageURL: "https://app.example.com/login",
		Operator:     operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), resp.ApplicationClientID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.LoginPageURL != "https://app.example.com/login" {
		t.Fatalf("stored login_page_url = %q", got.LoginPageURL)
	}
	detail, err := svc.Detail(requestCtx(ctx), &dtoapplicationclient.ApplicationClientDetailReq{ApplicationClientID: resp.ApplicationClientID})
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if detail.LoginPageURL != "https://app.example.com/login" {
		t.Fatalf("detail.loginPageURL = %q", detail.LoginPageURL)
	}
}

// TestCreateRejectsInvalidLoginPageURL 非法登录页地址必须被 service 入口拦下（不落库）。
func TestCreateRejectsInvalidLoginPageURL(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	invalid := []string{
		"http://app.example.com/login",
		"https://evil.example.com/login",
		"https://app.example.com:8443/login",
		"https://app.example.com/login?next=/",
		"https://app.example.com/login#frag",
		"https://user:pass@app.example.com/login",
		"https://app.example.com/" + strings.Repeat("a", 2048),
	}
	for i, raw := range invalid {
		_, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
			AppID:        "app1",
			Code:         "iam_client",
			Name:         "接入客户端",
			RedirectURIs: []string{"https://app.example.com/callback"},
			LoginPageURL: raw,
			Operator:     operatorOf(ctx),
		})
		if err == nil {
			t.Fatalf("case %d: Create(loginPageURL=%q) 必须被拒绝", i, raw)
		}
		if gerror.GetCode(err) != int(code.ApplicationClientLoginPageURLInvalidError) {
			t.Fatalf("case %d: err code = %d, want %d", i, gerror.GetCode(err), code.ApplicationClientLoginPageURLInvalidError)
		}
	}
}

// TestCreateLoginPageURLDoesNotTrustAllowedOrigins allowed_origins 是 CORS 白名单语义，
// 不是登录信任授权：origin 只在 allowedOrigins 里出现过（没绑定 redirect_uris）必须被拒。
func TestCreateLoginPageURLDoesNotTrustAllowedOrigins(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	_, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID:          "app1",
		Code:           "iam_client",
		Name:           "接入客户端",
		RedirectURIs:   []string{"https://other.example.com/callback"},
		AllowedOrigins: []string{"https://app.example.com"},
		LoginPageURL:   "https://app.example.com/login",
		Operator:       operatorOf(ctx),
	})
	if err == nil || gerror.GetCode(err) != int(code.ApplicationClientLoginPageURLInvalidError) {
		t.Fatalf("allowed_origins 不能作为登录信任来源, got %v", err)
	}
}

// TestUpdateLoginPageURL 更新：同源合法可写；清空回退；更新用本次请求的 redirectURIs；
// 内置客户端拒写。
func TestUpdateLoginPageURL(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	created, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID:        "app1",
		Code:         "iam_client",
		Name:         "接入客户端",
		RedirectURIs: []string{"https://app.example.com/callback"},
		Operator:     operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	upd := func(loginPageURL string, redirects []string) error {
		return svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
			ApplicationClientID: created.ApplicationClientID,
			Name:                "接入客户端",
			Status:              model.ApplicationClientStatusEnable,
			RedirectURIs:        redirects,
			LoginPageURL:        loginPageURL,
			Operator:            operatorOf(ctx),
		})
	}

	if err := upd("https://app.example.com/login", []string{"https://app.example.com/callback"}); err != nil {
		t.Fatalf("合法登录页地址应放行: %v", err)
	}
	got, _ := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if got.LoginPageURL != "https://app.example.com/login" {
		t.Fatalf("login_page_url 未落库: %q", got.LoginPageURL)
	}

	// 更新用「本次请求」的 redirectURIs：换成新 origin 的 redirect 后，新 origin 的登录页也合法。
	if err := upd("https://new.example.com/login", []string{"https://new.example.com/callback"}); err != nil {
		t.Fatalf("新 redirect origin 应放行: %v", err)
	}

	// 清空 = 回退统一页。
	if err := upd("", []string{"https://new.example.com/callback"}); err != nil {
		t.Fatalf("清空登录页地址应放行: %v", err)
	}
	got, _ = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if got.LoginPageURL != "" {
		t.Fatalf("清空未落库: %q", got.LoginPageURL)
	}

	// 非法值被拒（且不落库）。
	if err := upd("https://evil.example.com/login", []string{"https://new.example.com/callback"}); err == nil ||
		gerror.GetCode(err) != int(code.ApplicationClientLoginPageURLInvalidError) {
		t.Fatalf("非法登录页地址必须被拒, got %v", err)
	}
}

// TestUpdateBuiltInClientRejectsLoginPageURL 内置客户端是控制台登录入口，拒写登录页地址。
func TestUpdateBuiltInClientRejectsLoginPageURL(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	builtin := &model.ApplicationClientEntity{
		TenantID: "1", AppID: "app1", Code: model.SeedBuiltinClientPlatformAdminWeb, Name: "平台管理后台",
		Source: model.ApplicationClientSourceBuiltin, Status: model.ApplicationClientStatusEnable,
		RedirectURIs: model.RedirectURIList{"https://app.example.com/callback"},
	}
	if err := dao.NewApplicationClientDao().Insert(ctx, builtin); err != nil {
		t.Fatalf("seed builtin client: %v", err)
	}

	err := svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: builtin.ID,
		Name:                builtin.Name,
		Status:              model.ApplicationClientStatusEnable,
		RedirectURIs:        []string{"https://app.example.com/callback"},
		LoginPageURL:        "https://app.example.com/login",
		Operator:            operatorOf(ctx),
	})
	if err == nil || gerror.GetCode(err) != int(code.ApplicationClientBuiltInLoginPageURLImmutableError) {
		t.Fatalf("内置客户端写登录页地址必须被拒, got %v", err)
	}
}
