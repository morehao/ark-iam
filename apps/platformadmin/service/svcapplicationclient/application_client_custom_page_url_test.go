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

// 本文件覆盖「无应用准入提示页地址 / 登出落地页地址」两列（T1）的写路径：
//   - validatePageURL 规则对两列同款（合法 https 同源 / 其它 origin / userinfo / fragment /
//     query / 空 ? / 超 2048 / allowed_origins 不算 / post_logout_redirect_uris 不算）；
//   - Create / Update 校验与落库、Detail 回显；
//   - builtin 拒写（各自错误码）；
//   - 改 redirect_uris 时三个非空页面字段都要重新校验（失信托 → 拒）。

// TestValidatePageURLNewFields 三列共用 validatePageURL（表驱动）：两列新字段的价值点
// 与 login_page_url 同款，perfield 用新错误码。
func TestValidatePageURLNewFields(t *testing.T) {
	redirects := []string{"https://app.example.com/callback"}
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "空串=清空配置", raw: "", want: true},
		{name: "合法 https 同源", raw: "https://app.example.com/no-access", want: true},
		{name: "大小写与默认端口归一", raw: "https://APP.example.com:443/no-access", want: true},
		{name: "其它 origin", raw: "https://evil.example.com/no-access", want: false},
		{name: "userinfo", raw: "https://user:pass@app.example.com/no-access", want: false},
		{name: "fragment", raw: "https://app.example.com/no-access#frag", want: false},
		{name: "带 query", raw: "https://app.example.com/no-access?next=/", want: false},
		{name: "空 query 分隔符 ?", raw: "https://app.example.com/no-access?", want: false},
		{name: "空 fragment 分隔符 #", raw: "https://app.example.com/no-access#", want: false},
		{name: "超 2048", raw: "https://app.example.com/" + strings.Repeat("a", 2048), want: false},
		{name: "http 非 dev", raw: "http://app.example.com/no-access", want: false},
		{name: "端口不同", raw: "https://app.example.com:8443/no-access", want: false},
	}
	for _, c := range cases {
		if got := validatePageURL(c.raw, redirects); got != c.want {
			t.Errorf("%s: validatePageURL(%q) = %v, want %v", c.name, c.raw, got, c.want)
		}
	}
}

// TestCreateCustomPageURLsRoundTrip Create 落两列并由 Detail 回显（含 TrimSpace）。
func TestCreateCustomPageURLsRoundTrip(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	resp, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID:              "app1",
		Code:               "iam_client",
		Name:               "接入客户端",
		RedirectURIs:       []string{"https://app.example.com/callback"},
		NoAppAccessPageURL: "  https://app.example.com/no-access  ",
		LoggedOutPageURL:   "https://app.example.com/logged-out",
		Operator:           operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), resp.ApplicationClientID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.NoAppAccessPageURL != "https://app.example.com/no-access" {
		t.Fatalf("stored no_app_access_page_url = %q", got.NoAppAccessPageURL)
	}
	if got.LoggedOutPageURL != "https://app.example.com/logged-out" {
		t.Fatalf("stored logged_out_page_url = %q", got.LoggedOutPageURL)
	}
	detail, err := svc.Detail(requestCtx(ctx), &dtoapplicationclient.ApplicationClientDetailReq{ApplicationClientID: resp.ApplicationClientID})
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if detail.NoAppAccessPageURL != "https://app.example.com/no-access" || detail.LoggedOutPageURL != "https://app.example.com/logged-out" {
		t.Fatalf("detail = %+v", detail)
	}
}

// TestCreateRejectsInvalidCustomPageURLs Create 非法值必须被拦（各自错误码），且不落库。
func TestCreateRejectsInvalidCustomPageURLs(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	invalid := []string{
		"http://app.example.com/no-access",
		"https://evil.example.com/no-access",
		"https://app.example.com:8443/no-access",
		"https://app.example.com/no-access?next=/",
		"https://app.example.com/no-access?",
		"https://app.example.com/no-access#frag",
		"https://user:pass@app.example.com/no-access",
		"https://app.example.com/" + strings.Repeat("a", 2048),
	}
	for i, raw := range invalid {
		_, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
			AppID:              "app1",
			Code:               "iam_client",
			Name:               "接入客户端",
			RedirectURIs:       []string{"https://app.example.com/callback"},
			NoAppAccessPageURL: raw,
			Operator:           operatorOf(ctx),
		})
		if err == nil || gerror.GetCode(err) != int(code.ApplicationClientNoAppAccessPageURLInvalidError) {
			t.Fatalf("noAppAccessPageURL case %d(%q): got %v, want code %d", i, raw, err, code.ApplicationClientNoAppAccessPageURLInvalidError)
		}
		_, err = svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
			AppID:            "app1",
			Code:             "iam_client",
			Name:             "接入客户端",
			RedirectURIs:     []string{"https://app.example.com/callback"},
			LoggedOutPageURL: raw,
			Operator:         operatorOf(ctx),
		})
		if err == nil || gerror.GetCode(err) != int(code.ApplicationClientLoggedOutPageURLInvalidError) {
			t.Fatalf("loggedOutPageURL case %d(%q): got %v, want code %d", i, raw, err, code.ApplicationClientLoggedOutPageURLInvalidError)
		}
	}
}

// TestCreateCustomPageURLDoesNotTrustAllowedOrigins 与 post_logout_redirect_uris：
// 只有 allowed_origins / post_logout_redirect_uris 里有同源，不能作为页面地址的信任来源。
func TestCreateCustomPageURLDoesNotTrustAllowedOrigins(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	base := dtoapplicationclient.ApplicationClientCreateReq{
		AppID:                  "app1",
		Code:                   "iam_client",
		Name:                   "接入客户端",
		RedirectURIs:           []string{"https://other.example.com/callback"},
		AllowedOrigins:         []string{"https://app.example.com"},
		PostLogoutRedirectURIs: []string{"https://app.example.com/post-logout"},
		NoAppAccessPageURL:     "https://app.example.com/no-access",
		Operator:               operatorOf(ctx),
	}
	if _, err := svc.Create(requestCtx(ctx), &base); err == nil ||
		gerror.GetCode(err) != int(code.ApplicationClientNoAppAccessPageURLInvalidError) {
		t.Fatalf("allowed_origins/post_logout_redirect_uris 不能作为信任来源, got %v", err)
	}

	base.NoAppAccessPageURL = ""
	base.LoggedOutPageURL = "https://app.example.com/logged-out"
	if _, err := svc.Create(requestCtx(ctx), &base); err == nil ||
		gerror.GetCode(err) != int(code.ApplicationClientLoggedOutPageURLInvalidError) {
		t.Fatalf("allowed_origins/post_logout_redirect_uris 不能作为信任来源, got %v", err)
	}
}

// TestUpdateCustomPageURLs 更新：合法可写、清空回退、更新用本次请求的 redirectURIs；
// 内置客户端拒写（各自错误码）。
func TestUpdateCustomPageURLs(t *testing.T) {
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

	upd := func(noAppAccess, loggedOut string, redirects []string) error {
		return svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
			ApplicationClientID: created.ApplicationClientID,
			Name:                "接入客户端",
			Status:              model.ApplicationClientStatusEnable,
			RedirectURIs:        redirects,
			NoAppAccessPageURL:  noAppAccess,
			LoggedOutPageURL:    loggedOut,
			Operator:            operatorOf(ctx),
		})
	}

	if err := upd("https://app.example.com/no-access", "https://app.example.com/logged-out", []string{"https://app.example.com/callback"}); err != nil {
		t.Fatalf("合法自定义页面地址应放行: %v", err)
	}
	got, _ := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if got.NoAppAccessPageURL != "https://app.example.com/no-access" || got.LoggedOutPageURL != "https://app.example.com/logged-out" {
		t.Fatalf("页面地址未落库: %q %q", got.NoAppAccessPageURL, got.LoggedOutPageURL)
	}

	// 清空 = 回退默认。
	if err := upd("", "", []string{"https://app.example.com/callback"}); err != nil {
		t.Fatalf("清空应放行: %v", err)
	}
	got, _ = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if got.NoAppAccessPageURL != "" || got.LoggedOutPageURL != "" {
		t.Fatalf("清空未落库: %q %q", got.NoAppAccessPageURL, got.LoggedOutPageURL)
	}

	if err := upd("https://evil.example.com/no-access", "", []string{"https://app.example.com/callback"}); err == nil ||
		gerror.GetCode(err) != int(code.ApplicationClientNoAppAccessPageURLInvalidError) {
		t.Fatalf("非法 noAppAccessPageURL 必须被拒, got %v", err)
	}
	if err := upd("", "https://evil.example.com/logged-out", []string{"https://app.example.com/callback"}); err == nil ||
		gerror.GetCode(err) != int(code.ApplicationClientLoggedOutPageURLInvalidError) {
		t.Fatalf("非法 loggedOutPageURL 必须被拒, got %v", err)
	}
}

// TestUpdateBuiltInClientRejectsCustomPageURLs 内置客户端拒写两个新页地址字段（各自错误码）。
func TestUpdateBuiltInClientRejectsCustomPageURLs(t *testing.T) {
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

	base := dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: builtin.ID,
		Name:                builtin.Name,
		Status:              model.ApplicationClientStatusEnable,
		RedirectURIs:        []string{"https://app.example.com/callback"},
		Operator:            operatorOf(ctx),
	}
	noAccess := base
	noAccess.NoAppAccessPageURL = "https://app.example.com/no-access"
	if err := svc.Update(requestCtx(ctx), &noAccess); err == nil ||
		gerror.GetCode(err) != int(code.ApplicationClientBuiltInNoAppAccessPageURLImmutableError) {
		t.Fatalf("内置客户端写 noAppAccessPageURL 必须被拒, got %v", err)
	}
	loggedOut := base
	loggedOut.LoggedOutPageURL = "https://app.example.com/logged-out"
	if err := svc.Update(requestCtx(ctx), &loggedOut); err == nil ||
		gerror.GetCode(err) != int(code.ApplicationClientBuiltInLoggedOutPageURLImmutableError) {
		t.Fatalf("内置客户端写 loggedOutPageURL 必须被拒, got %v", err)
	}
}

// TestUpdateRedirectURIsRevalidatesAllCustomPageURLs 改 redirect_uris 后：三个非空页面字段
// 都要按新 redirect 列表重新校验 —— 失信托的页面地址必须被拒（同一次更新）。
func TestUpdateRedirectURIsRevalidatesAllCustomPageURLs(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	created, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID:              "app1",
		Code:               "iam_client",
		Name:               "接入客户端",
		RedirectURIs:       []string{"https://app.example.com/callback"},
		LoginPageURL:       "https://app.example.com/login",
		NoAppAccessPageURL: "https://app.example.com/no-access",
		LoggedOutPageURL:   "https://app.example.com/logged-out",
		Operator:           operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// 新 redirect_uris 换成别的 origin，三条页面地址都失信托 → 任一条被拒即可。
	for _, req := range []*dtoapplicationclient.ApplicationClientUpdateReq{
		{LoginPageURL: "https://app.example.com/login"},
		{NoAppAccessPageURL: "https://app.example.com/no-access"},
		{LoggedOutPageURL: "https://app.example.com/logged-out"},
	} {
		req.ApplicationClientID = created.ApplicationClientID
		req.Name = "接入客户端"
		req.Status = model.ApplicationClientStatusEnable
		req.RedirectURIs = []string{"https://new.example.com/callback"}
		req.Operator = operatorOf(ctx)
		if err := svc.Update(requestCtx(ctx), req); err == nil {
			t.Fatalf("改 redirect_uris 后失信托的页面地址必须被拒: %+v", req)
		}
	}

	// 同时把 redirect 换到新 origin 并把三列都改成新的同源地址 → 放行。
	if err := svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: created.ApplicationClientID,
		Name:                "接入客户端",
		Status:              model.ApplicationClientStatusEnable,
		RedirectURIs:        []string{"https://new.example.com/callback"},
		LoginPageURL:        "https://new.example.com/login",
		NoAppAccessPageURL:  "https://new.example.com/no-access",
		LoggedOutPageURL:    "https://new.example.com/logged-out",
		Operator:            operatorOf(ctx),
	}); err != nil {
		t.Fatalf("全部改成新 origin 同源地址应放行: %v", err)
	}
}

// TestUpdateCustomPageURLsDevAllowsHTTP dev 环境按 Server.Env 放行 http（三列同款）。
func TestUpdateCustomPageURLsDevAllowsHTTP(t *testing.T) {
	prev := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{Server: pkgconfig.Server{Env: "dev"}}
	t.Cleanup(func() { appconfig.Conf = prev })

	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	resp, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID:              "app1",
		Code:               "iam_client",
		Name:               "接入客户端",
		RedirectURIs:       []string{"http://localhost:4099/callback"},
		NoAppAccessPageURL: "http://localhost:4099/no-access",
		LoggedOutPageURL:   "http://localhost:4099/logged-out",
		Operator:           operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("dev 环境 http 应放行: %v", err)
	}
	detail, err := svc.Detail(requestCtx(ctx), &dtoapplicationclient.ApplicationClientDetailReq{ApplicationClientID: resp.ApplicationClientID})
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if detail.NoAppAccessPageURL != "http://localhost:4099/no-access" || detail.LoggedOutPageURL != "http://localhost:4099/logged-out" {
		t.Fatalf("detail = %+v", detail)
	}
}
