package svcoidc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	o "authelia.com/provider/oauth2"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/op"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objauth"
)

const cimdAppAccessIssuer = "https://iam.platform.test/oidc"

// TestV6_CIMDLoginAppAccessUsesBoundApplication 覆盖登录期应用准入门禁（svcoidc.canUseClientApp）：
// CIMD URL client 经 iam_oauth_cimd_policy 映射到绑定 application_client 的 app_id，
// 与注册 client 走同一 CheckUsable 判定（订阅 ∧ 应用 ∧ 用户准入）；无 policy / 无准入拒绝。
func TestV6_CIMDLoginAppAccessUsesBoundApplication(t *testing.T) {
	db := testutil.SetupSQLite(t, model.AllEntities()...)
	db.Logger = logger.Default.LogMode(logger.Silent)
	require.NoError(t, model.EnsurePartialUniqueIndexes(db))
	dbGetter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }
	raw := func() *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(context.Background())) }

	tenant := &model.TenantEntity{Code: "cimd_access_tenant", Name: "CIMD Access Tenant", Status: model.TenantStatusActive}
	require.NoError(t, raw().Create(tenant).Error)
	now := time.Now()
	person := &model.PersonEntity{Username: model.StrPtr("cimd-access-user"), Name: "CIMD Access User", Status: model.PersonStatusActive}
	require.NoError(t, raw().Create(person).Error)
	user := &model.UserEntity{TenantID: tenant.ID, PersonID: person.ID, UserType: model.UserTypeMember, Name: "CIMD Access User", Status: model.UserStatusActive, JoinedAt: &now}
	require.NoError(t, raw().Create(user).Error)
	app := &model.ApplicationEntity{
		Code: "cimd_access_app", Name: "CIMD Access App", Status: model.AppStatusEnable,
		OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: tenant.ID, Source: model.AppSourceThirdParty, RoleTemplate: model.RoleTemplateItemList{},
	}
	require.NoError(t, raw().Create(app).Error)
	bound := &model.ApplicationClientEntity{
		TenantID: tenant.ID, AppID: app.ID, Code: "cimd_access_bound", Issuer: cimdAppAccessIssuer,
		Name: "CIMD Access Bound", RedirectURIs: model.RedirectURIList{"https://bound.example.com/cb"},
		PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
		GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
		AllowedOrigins:          model.AllowedOriginList{}, RequirePKCE: model.ClientPKCEPolicyDisable,
		DefaultScopes: model.DefaultScopeList{model.ScopeOpenID}, AccessTokenTTL: 600, RefreshTokenTTL: 3600,
		Source: model.ApplicationClientSourceThirdParty, Status: model.ApplicationClientStatusEnable,
	}
	require.NoError(t, raw().Create(bound).Error)

	var hits int
	docSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_id":                  "https://" + r.Host + r.URL.Path,
			"client_name":                "CIMD Access Client",
			"redirect_uris":              []string{"https://bound.example.com/cb"},
			"token_endpoint_auth_method": "none",
			"grant_types":                []string{"authorization_code"},
			"response_types":             []string{"code"},
			"application_type":           "web",
			"scope":                      "openid",
		})
	}))
	defer docSrv.Close()
	docURL := docSrv.URL + "/client.json"

	guarded := o.NewSpecialUseAddressGuardedHTTPClient(o.WithSpecialUseAddressGuardAllowLoopback(netip.MustParseAddr("127.0.0.1")))
	guarded.HTTPClient.Transport.(*http.Transport).TLSClientConfig = docSrv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	resolver := oauthclient.NewResolver(oauthclient.Config{DBGetter: dbGetter, HTTPClient: guarded.StandardClient()})

	require.NoError(t, raw().Create(&model.OAuthTrustDomainEntity{Domain: "127.0.0.1", Purpose: model.OAuthTrustDomainPurposeCIMD, Status: model.OAuthTrustDomainStatusEnable}).Error)
	require.NoError(t, raw().Create(&model.OAuthCIMDPolicyEntity{ClientID: docURL, ApplicationClientID: bound.ID, Status: model.OAuthCIMDPolicyStatusEnable}).Error)

	ps := oidcop.NewPersistentStore(
		oidcop.WithDB(dbGetter),
		oidcop.WithIssuer(cimdAppAccessIssuer),
		oidcop.WithAppAccessEnforcement(true),
		oidcop.WithCIMDResolver(resolver),
	)
	storage := oidcop.NewOIDCStorage(nil, ps, nil, "")
	svc := &oidcAuthSvc{db: dbGetter, provider: &OIDCProvider{Storage: storage}}
	ctx := op.ContextWithIssuer(context.Background(), cimdAppAccessIssuer)
	option := objauth.TenantOption{TenantID: tenant.ID, UserID: user.ID}

	// 未订阅应用 / 无用户准入：CIMD 与注册 client 一样拒绝（CheckUsable 同一判定）。
	allowed, err := svc.canUseClientApp(ctx, docURL, option)
	require.NoError(t, err)
	require.False(t, allowed, "CIMD login must be denied without app access")
	allowed, err = svc.canUseClientApp(ctx, bound.Code, option)
	require.NoError(t, err)
	require.False(t, allowed, "registered client baseline also denied")

	// 补齐租户订阅 + 用户准入 → CIMD 经绑定 app 判为可用。
	require.NoError(t, raw().Create(&model.TenantApplicationEntity{TenantID: tenant.ID, AppID: app.ID, Status: model.TenantApplicationStatusEnable}).Error)
	require.NoError(t, raw().Create(&model.UserApplicationEntity{TenantID: tenant.ID, UserID: user.ID, AppID: app.ID, Status: model.UserApplicationStatusEnable, Source: model.UserApplicationSourceManual}).Error)
	allowed, err = svc.canUseClientApp(ctx, docURL, option)
	require.NoError(t, err)
	require.True(t, allowed, "CIMD login must use bound application for app access")
	allowed, err = svc.canUseClientApp(ctx, bound.Code, option)
	require.NoError(t, err)
	require.True(t, allowed)

	// 登录方式应用级策略同样通过 CIMD 绑定应用生效（不能被 CIMD URL client_id 绕过）：
	// 应用仅开放邮箱登录时，CIMD 与预注册 client 解析出的应用级允许集合一致。
	app.SetLoginMethods(model.LoginMethodList{model.LoginMethodEmailPassword})
	require.NoError(t, raw().Save(app).Error)
	policy, err := svc.resolveLoginPolicy(ctx, docURL)
	require.NoError(t, err)
	require.NotNil(t, policy.Application)
	require.Equal(t, app.ID, policy.Application.ID)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, policy.Allowed)
	policy, err = svc.resolveLoginPolicy(ctx, bound.Code)
	require.NoError(t, err)
	require.NotNil(t, policy.Application)
	require.Equal(t, app.ID, policy.Application.ID)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, policy.Allowed)

	// policy 停用 → 解析失败（fail-closed；不回落）。
	require.NoError(t, raw().Model(&model.OAuthCIMDPolicyEntity{}).Where("client_id = ?", docURL).Update("status", model.OAuthCIMDPolicyStatusDisable).Error)
	allowed, err = svc.canUseClientApp(ctx, docURL, option)
	require.Error(t, err)
	require.False(t, allowed)

	// CIMD 缓存：CIMD 文档解析走共享缓存（第一次成功解析后命中）。
	require.NoError(t, raw().Model(&model.OAuthCIMDPolicyEntity{}).Where("client_id = ?", docURL).Update("status", model.OAuthCIMDPolicyStatusEnable).Error)
	allowed, err = svc.canUseClientApp(ctx, docURL, option)
	require.NoError(t, err)
	require.True(t, allowed)
	require.Equal(t, 1, hits, "second resolution must hit shared CIMD cache")
}
