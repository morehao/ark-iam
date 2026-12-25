package oidcop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	o "authelia.com/provider/oauth2"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

const (
	cimdTestIssuer         = "https://iam.platform.test/oidc"
	cimdTestPlatformHost   = "iam.platform.test"
	cimdTestTenantID       = "tenant-cimd"
	cimdTestPersonID       = "person-cimd"
	cimdTestUserID         = "user-cimd"
	cimdTestAppID          = "app-cimd"
	cimdTestBoundClientID  = "bound-client-id"
	cimdTestBoundClientKey = "cimd_bound_client"
	cimdTestBoundRedirectA = "https://bound.example.com/cb-a"
	cimdTestBoundRedirectB = "https://bound.example.com/cb-b"
	cimdTestDocRedirectC   = "https://doc.example.com/cb-c"
)

type cimdBindEnv struct {
	t        *testing.T
	db       *gorm.DB
	ps       *PersistentStore
	docURL   string
	hits     *int32
	bound    *model.ApplicationClientEntity
	tenantID string
	personID string
	userID   string
	appID    string
}

type cimdBindOptions struct {
	mutateDoc  func(doc map[string]any)
	mutateBind func(c *model.ApplicationClientEntity)
	mutateApp  func(a *model.ApplicationEntity)
	noTrust    bool
	noPolicy   bool
	policyOff  bool
}

func newCIMDBindEnv(t *testing.T, opts ...func(*cimdBindOptions)) *cimdBindEnv {
	t.Helper()
	o := &cimdBindOptions{}
	for _, fn := range opts {
		fn(o)
	}
	db := testutil.SetupSQLite(t, model.AllEntities()...)
	db.Logger = logger.Default.LogMode(logger.Silent)
	require.NoError(t, model.EnsurePartialUniqueIndexes(db))
	dbGetter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }
	raw := func() *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(context.Background())) }

	// 基础实体：租户 / 自然人 / 成员 / 应用 / 绑定 client。
	require.NoError(t, raw().Create(&model.TenantEntity{Code: "cimd_tenant", Name: "CIMD Tenant", Status: model.TenantStatusActive}).Error)
	var tenant model.TenantEntity
	require.NoError(t, raw().Where("code = ?", "cimd_tenant").Take(&tenant).Error)
	now := time.Now()
	require.NoError(t, raw().Create(&model.PersonEntity{Username: model.StrPtr("cimd-user"), Name: "CIMD User", Status: model.PersonStatusActive}).Error)
	var person model.PersonEntity
	require.NoError(t, raw().Where("username = ?", "cimd-user").Take(&person).Error)
	require.NoError(t, raw().Create(&model.UserEntity{
		TenantID: tenant.ID, PersonID: person.ID, UserType: model.UserTypeMember,
		Name: "CIMD User", Status: model.UserStatusActive, JoinedAt: &now,
	}).Error)
	var user model.UserEntity
	require.NoError(t, raw().Where("person_id = ?", person.ID).Take(&user).Error)

	app := &model.ApplicationEntity{
		Code: "cimd_app", Name: "CIMD App", Status: model.AppStatusEnable,
		OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: tenant.ID,
		Source: model.AppSourceThirdParty, RoleTemplate: model.RoleTemplateItemList{},
	}
	if o.mutateApp != nil {
		o.mutateApp(app)
	}
	require.NoError(t, raw().Create(app).Error)

	bound := &model.ApplicationClientEntity{
		TenantID:                tenant.ID,
		AppID:                   app.ID,
		Code:                    cimdTestBoundClientKey,
		Issuer:                  cimdTestIssuer,
		Name:                    "Bound Registered Client",
		RedirectURIs:            model.RedirectURIList{cimdTestBoundRedirectA, cimdTestBoundRedirectB},
		PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
		GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode, model.GrantTypeRefreshToken},
		ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
		AllowedOrigins:          model.AllowedOriginList{},
		RequirePKCE:             model.ClientPKCEPolicyDisable,
		DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID, model.ScopeProfile, model.ScopeEmail, oidc.ScopeOfflineAccess},
		AccessTokenTTL:          600,
		RefreshTokenTTL:         3600,
		BackChannelLogoutURI:    "https://bound.example.com/backchannel",
		Source:                  model.ApplicationClientSourceThirdParty,
		Status:                  model.ApplicationClientStatusEnable,
	}
	if o.mutateBind != nil {
		o.mutateBind(bound)
	}
	require.NoError(t, raw().Create(bound).Error)

	// 真实 httptest HTTPS CIMD 文档 + 回环放行的测试 HTTP 客户端。
	var hits int32
	docSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		doc := map[string]any{
			"client_id":                  "https://" + r.Host + r.URL.Path,
			"client_name":                "CIMD URL Client",
			"redirect_uris":              []string{cimdTestBoundRedirectB, cimdTestDocRedirectC},
			"token_endpoint_auth_method": "none",
			"grant_types":                []string{"authorization_code", "refresh_token"},
			"response_types":             []string{"code"},
			"application_type":           "native",
			"scope":                      "openid profile offline_access",
		}
		if o.mutateDoc != nil {
			o.mutateDoc(doc)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	}))
	t.Cleanup(docSrv.Close)
	docURL := docSrv.URL + "/client.json"

	guarded := oauth2NewLoopbackClient(docSrv)
	resolver := oauthclient.NewResolver(oauthclient.Config{DBGetter: dbGetter, HTTPClient: guarded})

	if !o.noTrust {
		require.NoError(t, raw().Create(&model.OAuthTrustDomainEntity{
			Domain: "127.0.0.1", Purpose: model.OAuthTrustDomainPurposeCIMD, Status: model.OAuthTrustDomainStatusEnable,
		}).Error)
	}
	if !o.noPolicy {
		policyStatus := model.OAuthCIMDPolicyStatusEnable
		if o.policyOff {
			policyStatus = model.OAuthCIMDPolicyStatusDisable
		}
		require.NoError(t, raw().Create(&model.OAuthCIMDPolicyEntity{
			ClientID: docURL, ApplicationClientID: bound.ID, Status: policyStatus,
		}).Error)
	}

	ps := NewPersistentStore(WithDB(dbGetter), WithIssuer(cimdTestIssuer), WithCIMDResolver(resolver))
	return &cimdBindEnv{
		t: t, db: db, ps: ps, docURL: docURL, hits: &hits, bound: bound,
		tenantID: tenant.ID, personID: person.ID, userID: user.ID, appID: app.ID,
	}
}

func oauth2NewLoopbackClient(srv *httptest.Server) *http.Client {
	guarded := o.NewSpecialUseAddressGuardedHTTPClient(o.WithSpecialUseAddressGuardAllowLoopback(netip.MustParseAddr("127.0.0.1")))
	guarded.HTTPClient.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	return guarded.StandardClient()
}

func (e *cimdBindEnv) ctx() context.Context {
	return op.ContextWithIssuer(context.Background(), cimdTestIssuer)
}

func (e *cimdBindEnv) rawDB() *gorm.DB {
	return e.db.WithContext(dbclient.CrossTenantContext(context.Background()))
}

// TestV6_V11_CIMDOldOIDCPolicyClientResolution 覆盖 V6/V11 旧 OIDC CIMD 解析核心：
// 策略绑定 + 共享 oauthclient 解析 + 与绑定 client 的策略交集；预注册 / 无策略 / 失效路径拒绝。
func TestV6_V11_CIMDOldOIDCPolicyClientResolution(t *testing.T) {
	e := newCIMDBindEnv(t)

	client, err := e.ps.GetClientByClientID(e.ctx(), e.docURL)
	require.NoError(t, err)
	oc, ok := client.(*OIDCClient)
	require.True(t, ok, "CIMD must resolve to OIDCClient")
	require.True(t, oc.cimd)
	require.Equal(t, e.docURL, client.GetID(), "对外 client_id 仍是 URL")
	require.Equal(t, oidc.AuthMethodNone, client.AuthMethod(), "CIMD 恒为公共客户端 none")
	// redirect_uris 交集：绑定 [A,B] ∩ 文档 [B,C] = [B]。
	require.Equal(t, []string{cimdTestBoundRedirectB}, client.RedirectURIs())
	// scopes 交集：绑定 DefaultScopes∪标准 = {openid,profile,email,phone} ∩ 文档 {openid,profile,offline_access}
	// = {openid, profile}；文档未声明的 email / 绑定未声明的 offline_access 都不可用。
	require.True(t, oc.IsScopeAllowed(model.ScopeOpenID))
	require.True(t, oc.IsScopeAllowed(model.ScopeProfile))
	require.False(t, oc.IsScopeAllowed(model.ScopeEmail), "scope must not exceed CIMD document declaration")
	require.True(t, oc.IsScopeAllowed("offline_access"), "offline_access in both bound policy and CIMD document")
	require.False(t, oc.IsScopeAllowed("admin:all"))
	// grant / response 交集。
	grantSet := map[string]bool{}
	for _, g := range client.GrantTypes() {
		grantSet[string(g)] = true
	}
	require.True(t, grantSet[string(oidc.GrantTypeCode)])
	require.True(t, grantSet[string(oidc.GrantTypeRefreshToken)])
	require.Equal(t, []oidc.ResponseType{oidc.ResponseTypeCode}, client.ResponseTypes())
	// TTL 取绑定策略。
	eff, err := e.ps.effectiveClientFor(e.ctx(), e.docURL)
	require.NoError(t, err)
	require.Equal(t, int64(600), eff.AccessTokenTTL, "access token TTL from bound policy")
	require.Equal(t, int64(3600), eff.RefreshTokenTTL, "refresh token TTL from bound policy")
	require.Equal(t, e.bound.ID, eff.ID, "refresh token application_client_id = bound client id")
	require.Equal(t, "https://bound.example.com/backchannel", eff.BackChannelLogoutURI)
	require.Equal(t, e.docURL, eff.Code)
	require.Equal(t, model.TokenEndpointAuthMethodNone, eff.TokenEndpointAuthMethod)
	require.Equal(t, model.ClientPKCEPolicyEnable, eff.RequirePKCE)
	// 共享缓存落库（iam_oauth_cimd_client）。
	var cache model.OAuthCIMDClientEntity
	require.NoError(t, e.rawDB().Where("client_id = ?", e.docURL).Take(&cache).Error)
	require.Equal(t, "127.0.0.1", cache.SourceHost)
	require.Equal(t, int32(1), atomic.LoadInt32(e.hits))
	// 再次解析命中缓存。
	_, err = e.ps.GetClientByClientID(e.ctx(), e.docURL)
	require.NoError(t, err)
	require.Equal(t, int32(1), atomic.LoadInt32(e.hits), "CIMD cache must be shared")

	// 注册 client 行为不变（预注册优先）。
	regClient, err := e.ps.GetClientByClientID(e.ctx(), cimdTestBoundClientKey)
	require.NoError(t, err)
	regOC, ok := regClient.(*OIDCClient)
	require.True(t, ok)
	require.False(t, regOC.cimd)
	require.Equal(t, cimdTestBoundClientKey, regClient.GetID())
	require.Equal(t, []string{cimdTestBoundRedirectA, cimdTestBoundRedirectB}, regClient.RedirectURIs())
	require.True(t, regOC.IsScopeAllowed(model.ScopeEmail), "registered client scope semantics unchanged")
}

func TestV6_CIMDOldOIDCPolicyRejections(t *testing.T) {
	cases := []struct {
		name string
		opt  func(*cimdBindOptions)
	}{
		{"no_policy", func(o *cimdBindOptions) { o.noPolicy = true }},
		{"policy_disabled", func(o *cimdBindOptions) { o.policyOff = true }},
		{"trust_domain_missing", func(o *cimdBindOptions) { o.noTrust = true }},
		{"bound_client_disabled", func(o *cimdBindOptions) {
			o.mutateBind = func(c *model.ApplicationClientEntity) { c.Status = model.ApplicationClientStatusDisable }
		}},
		{"bound_client_issuer_other", func(o *cimdBindOptions) {
			o.mutateBind = func(c *model.ApplicationClientEntity) { c.Issuer = "https://other.example.com/oidc" }
		}},
		{"bound_client_no_tenant", func(o *cimdBindOptions) {
			o.mutateBind = func(c *model.ApplicationClientEntity) { c.TenantID = "" }
		}},
		{"bound_client_no_app", func(o *cimdBindOptions) {
			o.mutateBind = func(c *model.ApplicationClientEntity) { c.AppID = "" }
		}},
		{"bound_client_app_owner_mismatch", func(o *cimdBindOptions) {
			o.mutateApp = func(a *model.ApplicationEntity) { a.OwnerTenantID = "another-tenant" }
		}},
		{"doc_client_id_mismatch", func(o *cimdBindOptions) {
			o.mutateDoc = func(d map[string]any) { d["client_id"] = "https://other.example.com/client.json" }
		}},
		{"doc_auth_method_secret", func(o *cimdBindOptions) {
			o.mutateDoc = func(d map[string]any) { d["token_endpoint_auth_method"] = "client_secret_basic" }
		}},
		{"doc_redirect_no_intersection", func(o *cimdBindOptions) {
			o.mutateDoc = func(d map[string]any) { d["redirect_uris"] = []string{cimdTestDocRedirectC} }
		}},
		{"doc_no_common_scope", func(o *cimdBindOptions) {
			o.mutateDoc = func(d map[string]any) { d["scope"] = "admin:all" }
		}},
		{"bound_no_auth_code_grant", func(o *cimdBindOptions) {
			o.mutateBind = func(c *model.ApplicationClientEntity) {
				c.GrantTypes = model.GrantTypeList{model.GrantTypeRefreshToken}
			}
		}},
		{"bound_no_code_response", func(o *cimdBindOptions) {
			o.mutateBind = func(c *model.ApplicationClientEntity) {
				c.ResponseTypes = model.ResponseTypeList{model.ResponseTypeIDToken}
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newCIMDBindEnv(t, tc.opt)
			client, err := e.ps.GetClientByClientID(e.ctx(), e.docURL)
			require.Error(t, err, "CIMD must be rejected; got client=%v", client)
			require.Nil(t, client)
			require.Contains(t, err.Error(), "unauthorized_client", "expected unauthorized_client, got: %v", err)
		})
	}

	// 自定义域 issuer：CIMD 只在平台 issuer 生效（V12 隔离）。
	e := newCIMDBindEnv(t)
	customCtx := op.ContextWithIssuer(context.Background(), "https://login.acme.test/oidc")
	_, err := e.ps.GetClientByClientID(customCtx, e.docURL)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unauthorized_client")
}

// TestV6_CIMDOldOIDCRefreshRoundTrip 覆盖 CIMD URL 客户端的 refresh token 归属还原、
// 客户端绑定、TTL、撤销与 policy 失效：不改表结构下 URL client_id 的自描述编码。
func TestV6_CIMDOldOIDCRefreshRoundTrip(t *testing.T) {
	e := newCIMDBindEnv(t)
	ctx := e.ctx()

	// 验证 CIMD client 已可解析（绑定 client 的 TTL 生效）。
	_, err := e.ps.GetClientByClientID(ctx, e.docURL)
	require.NoError(t, err)
	eff, err := e.ps.effectiveClientFor(ctx, e.docURL)
	require.NoError(t, err)
	require.Equal(t, e.bound.ID, eff.ID)

	authReq := &AuthRequest{
		ID:           "auth-req-cimd",
		ClientID:     e.docURL,
		Subject:      BuildSubject(e.personID),
		TenantID:     e.tenantID,
		SessionID:    "sid-cimd",
		Scopes:       []string{oidc.ScopeOpenID, oidc.ScopeProfile},
		AMR:          []string{"pwd"},
		AuthTime:     time.Now(),
		DoneFlag:     true,
		RedirectURI:  cimdTestBoundRedirectB,
		ResponseType: oidc.ResponseTypeCode,
	}

	before := time.Now()
	accessID, refreshValue, expiration, err := e.ps.CreateAccessAndRefreshTokens(ctx, authReq, "")
	require.NoError(t, err)
	require.NotEmpty(t, accessID)
	require.NotEmpty(t, refreshValue)
	// access TTL 取绑定策略 600s。
	require.WithinDuration(t, before.Add(600*time.Second), expiration, 5*time.Second)
	// refresh token 自描述编码 URL client_id。
	require.Contains(t, refreshValue, cimdRefreshTokenMarker)
	base, embedded, ok := splitCIMDRefreshTokenValue(refreshValue)
	require.True(t, ok)
	require.NotEmpty(t, base)
	require.Equal(t, e.docURL, embedded)

	// 刷新行：application_client_id = 绑定 client 主键；refresh TTL = 绑定策略 3600s。
	var row model.RefreshTokenEntity
	require.NoError(t, e.rawDB().Where("session_id = ?", "sid-cimd").Take(&row).Error)
	require.Equal(t, e.bound.ID, row.ApplicationClientID, "refresh row references bound application_client")
	require.WithinDuration(t, before.Add(3600*time.Second), *row.ExpiredAt, 5*time.Second)
	require.Equal(t, e.docURL, embedded)

	// 刷新请求还原 URL client_id / aud；registered 客户端行为保持不变。
	req, err := e.ps.TokenRequestByRefreshToken(ctx, refreshValue)
	require.NoError(t, err)
	require.Equal(t, e.docURL, req.GetClientID(), "refresh must restore URL client_id for client binding")
	require.Equal(t, []string{e.docURL}, req.GetAudience())
	require.ElementsMatch(t, []string{oidc.ScopeOpenID, oidc.ScopeProfile}, req.GetScopes())

	// RFC 7009 撤销归属校验：URL client 匹配绑定 client；错 client 拒绝。
	userID, tokenID, err := e.ps.GetRefreshTokenInfo(ctx, e.docURL, refreshValue)
	require.NoError(t, err)
	require.Equal(t, BuildSubject(e.personID), userID)
	require.NotEmpty(t, tokenID)
	_, _, err = e.ps.GetRefreshTokenInfo(ctx, cimdTestBoundClientKey, refreshValue)
	require.Error(t, err, "bound registered client code must not revoke a URL-client token")
	// 用 URL client 撤销：只撤销绑定 client 的该行。
	e.ps.RevokeToken(ctx, tokenID, userID, e.docURL)
	var revoked model.RefreshTokenEntity
	require.NoError(t, e.rawDB().Where("id = ?", tokenID).Take(&revoked).Error)
	require.NotNil(t, revoked.RevokedAt)

	// 刷新轮换：旧 token → 新 token（仍带 URL）；新 token 仍可还原 URL。
	accessID2, refreshValue2, _, err := e.ps.CreateAccessAndRefreshTokens(ctx, authReq, "")
	require.NoError(t, err)
	require.NotEmpty(t, accessID2)
	rotated, err := e.ps.TokenRequestByRefreshToken(ctx, refreshValue2)
	require.NoError(t, err)
	require.Equal(t, e.docURL, rotated.GetClientID())

	// policy 停用后：刷新不再可用（fail-closed）。
	require.NoError(t, e.rawDB().Model(&model.OAuthCIMDPolicyEntity{}).
		Where("client_id = ?", e.docURL).Update("status", model.OAuthCIMDPolicyStatusDisable).Error)
	_, err = e.ps.TokenRequestByRefreshToken(ctx, refreshValue2)
	require.Error(t, err, "disabled policy must invalidate CIMD refresh token")
	_, _, err = e.ps.GetRefreshTokenInfo(ctx, e.docURL, refreshValue2)
	require.Error(t, err)

	// 绑定 client 停用后：CIMD 解析拒绝。
	require.NoError(t, e.rawDB().Model(&model.OAuthCIMDPolicyEntity{}).
		Where("client_id = ?", e.docURL).Update("status", model.OAuthCIMDPolicyStatusEnable).Error)
	require.NoError(t, e.rawDB().Model(&model.ApplicationClientEntity{}).
		Where("id = ?", e.bound.ID).Update("status", model.ApplicationClientStatusDisable).Error)
	_, err = e.ps.GetClientByClientID(ctx, e.docURL)
	require.Error(t, err)
}

// TestV6_CIMDDoesNotRelaxRegisteredClients 覆盖注册表回归：不存在 / 停用 client 不因 CIMD
// 接入而被接受；无 policy 的 URL 也不被接受；client_credentials 不因 CIMD 放宽。
func TestV6_CIMDDoesNotRelaxRegisteredClients(t *testing.T) {
	e := newCIMDBindEnv(t)
	ctx := e.ctx()

	// 合法 URL（有 policy）可解析，但 client_credentials 路径仍拒绝公共 CIMD 客户端
	// （AuthorizeClientIDSecret 只认注册表 → invalid_client）。
	_, err := e.ps.GetClientByClientID(ctx, e.docURL)
	require.NoError(t, err)
	require.Error(t, e.ps.AuthorizeClientIDSecret(ctx, e.docURL, ""))
	require.Error(t, e.ps.AuthorizeClientIDSecret(ctx, e.docURL, "anything"))

	// 注册表未知 id / CIMD URL 无 policy → 拒绝。
	_, err = e.ps.GetClientByClientID(ctx, "no_such_client")
	require.Error(t, err)
	otherURL := e.docURL + "?other=1"
	_, err = e.ps.GetClientByClientID(ctx, otherURL)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unauthorized_client")

	// 绑定 client 自身（注册身份）仍照常可解析：CIMD 策略不会放宽或替换注册路径。
	_, err = e.ps.GetClientByClientID(ctx, cimdTestBoundClientKey)
	require.NoError(t, err)

	// 停用注册 client：仍拒绝（既有行为）。
	require.NoError(t, e.rawDB().Model(&model.ApplicationClientEntity{}).
		Where("id = ?", e.bound.ID).Update("status", model.ApplicationClientStatusDisable).Error)
	_, err = e.ps.GetClientByClientID(ctx, cimdTestBoundClientKey)
	require.Error(t, err)

	// 清理：确保自定义域 issuer 访问 CIMD 也被拒（V12）。
	require.NoError(t, e.rawDB().Model(&model.ApplicationClientEntity{}).
		Where("id = ?", e.bound.ID).Update("status", model.ApplicationClientStatusEnable).Error)
	_, err = e.ps.GetClientByClientID(op.ContextWithIssuer(context.Background(), "https://custom.example.com/oidc"), e.docURL)
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "unauthorized_client"))
}

var _ = dao.OAuthCIMDPolicyCond{}
