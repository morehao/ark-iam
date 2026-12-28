package loginmethod

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.ApplicationEntity{}, &model.ApplicationClientEntity{}, &model.TenantEntity{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func dbGetter(db *gorm.DB) func(context.Context) *gorm.DB {
	return func(context.Context) *gorm.DB { return db }
}

func seedApp(t *testing.T, db *gorm.DB, clientCode, issuer string, methods model.LoginMethodList) {
	t.Helper()
	app := &model.ApplicationEntity{Code: "app_" + clientCode}
	app.SetLoginMethods(methods)
	if err := db.Create(app).Error; err != nil {
		t.Fatalf("seed app: %v", err)
	}
	client := &model.ApplicationClientEntity{
		Code:                   clientCode,
		Issuer:                 issuer,
		AppID:                  app.ID,
		RedirectURIs:           model.RedirectURIList{},
		PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes:             model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:          model.ResponseTypeList{model.ResponseTypeCode},
		AllowedOrigins:         model.AllowedOriginList{},
		DefaultScopes:          model.DefaultScopeList{model.ScopeOpenID},
	}
	if err := db.Create(client).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
}

func seedTenant(t *testing.T, db *gorm.DB, issuer, mode string, methods model.LoginMethodList) {
	t.Helper()
	tenant := &model.TenantEntity{Code: "t_" + t.Name(), IsolationMode: model.TenantIsolationMode(mode), Issuer: issuer}
	tenant.SetLoginMethods(methods)
	if err := db.Create(tenant).Error; err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
}

func TestClassifyIdentifier(t *testing.T) {
	cases := []struct {
		identifier string
		want       model.LoginIdentifierType
	}{
		{identifier: "", want: ""},
		{identifier: "  ", want: ""},
		{identifier: "alice", want: model.LoginIdentifierUsername},
		{identifier: "  alice  ", want: model.LoginIdentifierUsername},
		{identifier: "alice@example.com", want: model.LoginIdentifierEmail},
		{identifier: "13800138000", want: model.LoginIdentifierPhone},
		{identifier: "1380013800", want: model.LoginIdentifierUsername},  // 10 位按用户名
		{identifier: "23800138000", want: model.LoginIdentifierUsername}, // 非 1 开头按用户名
		{identifier: "13800138000@example.com", want: model.LoginIdentifierEmail},
	}
	for _, c := range cases {
		if got := ClassifyIdentifier(c.identifier); got != c.want {
			t.Errorf("ClassifyIdentifier(%q) = %q, want %q", c.identifier, got, c.want)
		}
	}
}

func TestResolveApplicationPolicy(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	seedApp(t, db, "mail_only", "https://iam.example.com/oidc", model.LoginMethodList{model.LoginMethodEmailPassword})

	policy, err := Resolve(ctx, dbGetter(db), "https://iam.example.com/oidc", "mail_only")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !reflect.DeepEqual(policy.Allowed, model.LoginMethodList{model.LoginMethodEmailPassword}) {
		t.Fatalf("Allowed = %v, want [email_password]", policy.Allowed)
	}
	if policy.Application == nil || policy.Tenant != nil {
		t.Fatalf("unexpected policy targets: app=%v tenant=%v", policy.Application, policy.Tenant)
	}
}

func TestResolveUnknownClientOrIssuerMismatchIsUnrestricted(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	seedApp(t, db, "mail_only", "https://iam.example.com/oidc", model.LoginMethodList{model.LoginMethodEmailPassword})

	for _, c := range []struct {
		name, issuer, clientID string
	}{
		{name: "client not found", issuer: "https://iam.example.com/oidc", clientID: "missing"},
		{name: "client on another issuer", issuer: "https://other.example.com/oidc", clientID: "mail_only"},
		{name: "empty client", issuer: "", clientID: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			policy, err := Resolve(ctx, dbGetter(db), c.issuer, c.clientID)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if !reflect.DeepEqual(policy.Allowed, model.AllLoginMethods()) {
				t.Fatalf("Allowed = %v, want all", policy.Allowed)
			}
			if policy.Application != nil || policy.Tenant != nil {
				t.Fatalf("expected no app/tenant, got app=%v tenant=%v", policy.Application, policy.Tenant)
			}
		})
	}
}

func TestResolveDedicatedTenantPolicyAndIntersection(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	dIssuer := "https://login.acme.example.com/oidc"
	seedApp(t, db, "d_client", dIssuer, model.LoginMethodList{model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword})
	seedTenant(t, db, dIssuer, string(model.TenantIsolationDedicated), model.LoginMethodList{model.LoginMethodEmailPassword, model.LoginMethodPhonePassword})

	policy, err := Resolve(ctx, dbGetter(db), dIssuer, "d_client")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !reflect.DeepEqual(policy.Allowed, model.LoginMethodList{model.LoginMethodEmailPassword}) {
		t.Fatalf("Allowed = %v, want intersection [email_password]", policy.Allowed)
	}
	if policy.Application == nil || policy.Tenant == nil {
		t.Fatalf("expected app and tenant resolved, got app=%v tenant=%v", policy.Application, policy.Tenant)
	}
}

func TestResolveTenantOnlyAndEmptyIntersection(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	dIssuer := "https://login.acme.example.com/oidc"
	seedTenant(t, db, dIssuer, string(model.TenantIsolationDedicated), model.LoginMethodList{model.LoginMethodPhonePassword})

	policy, err := Resolve(ctx, dbGetter(db), dIssuer, "no_client_row")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !reflect.DeepEqual(policy.Allowed, model.LoginMethodList{model.LoginMethodPhonePassword}) {
		t.Fatalf("Allowed = %v, want [phone_password]", policy.Allowed)
	}

	seedApp(t, db, "user_only", dIssuer, model.LoginMethodList{model.LoginMethodUsernamePassword})
	policy, err = Resolve(ctx, dbGetter(db), dIssuer, "user_only")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(policy.Allowed) != 0 {
		t.Fatalf("Allowed = %v, want empty intersection", policy.Allowed)
	}
}

func TestResolveSharedTenantDoesNotApplyTenantLayer(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	// 共享租户不使用 issuer（空串），即使配置了手机号关闭，也不影响中央 issuer 请求。
	seedTenant(t, db, "", string(model.TenantIsolationShared), model.LoginMethodList{model.LoginMethodEmailPassword})

	policy, err := Resolve(ctx, dbGetter(db), "https://iam.example.com/oidc", "any_client")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if policy.Tenant != nil {
		t.Fatalf("shared tenant must not be resolved as D tenant: %+v", policy.Tenant)
	}
	if !reflect.DeepEqual(policy.Allowed, model.AllLoginMethods()) {
		t.Fatalf("Allowed = %v, want all", policy.Allowed)
	}
}

func TestResolveWithApplicationResolver(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	dIssuer := "https://login.acme.example.com/oidc"
	seedTenant(t, db, dIssuer, string(model.TenantIsolationDedicated), model.LoginMethodList{model.LoginMethodPhonePassword})

	app := &model.ApplicationEntity{Code: "app_cimd"}
	app.SetLoginMethods(model.LoginMethodList{model.LoginMethodUsernamePassword, model.LoginMethodPhonePassword})
	if err := db.Create(app).Error; err != nil {
		t.Fatalf("seed app: %v", err)
	}

	called := 0
	resolver := func(_ context.Context, issuer, clientID string) (*model.ApplicationEntity, error) {
		called++
		if issuer != dIssuer || clientID != "https://client.example.com/meta.json" {
			t.Fatalf("resolver got issuer=%q clientID=%q", issuer, clientID)
		}
		return app, nil
	}
	policy, err := ResolveWithApplicationResolver(ctx, dbGetter(db), dIssuer, "https://client.example.com/meta.json", resolver)
	if err != nil {
		t.Fatalf("ResolveWithApplicationResolver: %v", err)
	}
	if called != 1 {
		t.Fatalf("resolver called %d times, want 1", called)
	}
	if !reflect.DeepEqual(policy.Allowed, model.LoginMethodList{model.LoginMethodPhonePassword}) {
		t.Fatalf("Allowed = %v, want app ∩ tenant = [phone_password]", policy.Allowed)
	}

	resolverErr := errors.New("resolve binding failed")
	_, err = ResolveWithApplicationResolver(ctx, dbGetter(db), dIssuer, "https://client.example.com/meta.json",
		func(context.Context, string, string) (*model.ApplicationEntity, error) { return nil, resolverErr })
	if !errors.Is(err, resolverErr) {
		t.Fatalf("error = %v, want resolverErr", err)
	}
}

func TestResolveInvalidStoredPolicyFailsClosed(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	app := &model.ApplicationEntity{
		Code:                       "app_bad",
		AllowUsernamePasswordLogin: model.AppUsernamePasswordLoginPolicy("unexpected"),
		AllowEmailPasswordLogin:    model.AppEmailPasswordLoginPolicyEnable,
		AllowPhonePasswordLogin:    model.AppPhonePasswordLoginPolicyEnable,
	}
	if err := db.Create(app).Error; err != nil {
		t.Fatalf("seed app: %v", err)
	}
	client := &model.ApplicationClientEntity{
		Code: "bad_client", Issuer: "iss", AppID: app.ID,
		RedirectURIs: model.RedirectURIList{}, PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes: model.GrantTypeList{model.GrantTypeAuthorizationCode}, ResponseTypes: model.ResponseTypeList{model.ResponseTypeCode},
		AllowedOrigins: model.AllowedOriginList{}, DefaultScopes: model.DefaultScopeList{model.ScopeOpenID},
	}
	if err := db.Create(client).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
	policy, err := Resolve(ctx, dbGetter(db), "iss", "bad_client")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !reflect.DeepEqual(policy.Allowed, model.LoginMethodList{model.LoginMethodEmailPassword, model.LoginMethodPhonePassword}) {
		t.Fatalf("Allowed = %v, want only explicitly enabled methods", policy.Allowed)
	}
}
