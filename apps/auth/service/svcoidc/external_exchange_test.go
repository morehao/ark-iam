// SPDX-License-Identifier: AGPL-3.0-only

package svcoidc

import (
	"context"
	"testing"

	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidckit"
	"github.com/morehao/ark-iam/sdk/rp"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestExchangeIssuesVerifiableToken 是 task-3 验收核心：
// 用真实 OP provider 经 svc.Exchange 签发 token，再用 sdk/rp.NewVerifier(...).Verify()
// 断言 Identity.PersonID / UserID / TenantID 均非空。
func TestExchangeIssuesVerifiableToken(t *testing.T) {
	svc, gdb, provider, tenantID := setupExchangeFixture(t)
	ctx := context.Background()

	resp, err := svc.Exchange(ctx, newExchangeReq("wechat_miniapp", "openid-abc-123"))
	if err != nil {
		t.Fatalf("Exchange failed: %v", err)
	}
	if resp.AccessToken == "" {
		t.Fatal("expected non-empty accessToken")
	}
	if resp.PersonID == "" {
		t.Fatal("expected non-empty personId")
	}
	if resp.TokenType != "Bearer" {
		t.Fatalf("expected tokenType Bearer, got %q", resp.TokenType)
	}
	if resp.ExpiresIn <= 0 {
		t.Fatalf("expected positive expiresIn, got %d", resp.ExpiresIn)
	}

	// 用进程内已发布公钥构造 KeySource 验签（与真实 sdk/rp 同一实现）。
	ks := oidckit.NewKeysFromSet(provider.Storage.PublishedKeys())
	verifier := rp.NewVerifier(ks, rp.WithIssuer(provider.issuer), rp.WithAudiences(exchangeAudience))

	ident, err := verifier.Verify(ctx, resp.AccessToken)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if ident.PersonID == "" {
		t.Fatal("Identity.PersonID must be non-empty")
	}
	if ident.UserID == "" {
		t.Fatal("Identity.UserID must be non-empty")
	}
	if ident.TenantID == "" {
		t.Fatal("Identity.TenantID must be non-empty")
	}
	if ident.PersonID != resp.PersonID {
		t.Fatalf("Identity.PersonID(%s) != resp.personId(%s)", ident.PersonID, resp.PersonID)
	}
	if ident.TenantID != tenantID {
		t.Fatalf("Identity.TenantID(%s) != target tenant(%s)", ident.TenantID, tenantID)
	}
	_ = gdb

	// 幂等/命中：同一 (issuer, subject) 第二次调用应命中已建 person，不新建。
	resp2, err := svc.Exchange(ctx, newExchangeReq("wechat_miniapp", "openid-abc-123"))
	if err != nil {
		t.Fatalf("second Exchange failed: %v", err)
	}
	if resp2.PersonID != resp.PersonID {
		t.Fatalf("expected same person on repeat exchange, got %s vs %s", resp2.PersonID, resp.PersonID)
	}
}

// TestExchangeForbiddenForNonMachineSubject 验证：调用方机器主体非目标租户 machine（如自然人）→ 403。
func TestExchangeForbiddenForNonMachineSubject(t *testing.T) {
	svc, gdb, _, tenantID := setupExchangeFixture(t)
	ctx := context.Background()

	// 建一个 member（自然人）用户作为 API Key 归属主体。
	member := &model.UserEntity{TenantID: tenantID, PersonID: "person-member", UserType: model.UserTypeMember, Status: model.UserStatusActive, Name: "human"}
	if err := gdb.Create(member).Error; err != nil {
		t.Fatalf("create member user: %v", err)
	}

	req := newExchangeReq("wechat_miniapp", "openid-forbidden")
	req.Operator.UserID = member.ID
	_, err := svc.Exchange(ctx, req)
	if err == nil {
		t.Fatal("expected forbidden error for non-machine subject")
	}
	if err.Error() != codeAuthForbidden().Error() {
		t.Fatalf("expected forbidden error, got: %v", err)
	}
}

// TestExchangeConnectorNotFound 验证：issuer 无对应 connector → ConnectorNotExistError。
func TestExchangeConnectorNotFound(t *testing.T) {
	svc, _, _, _ := setupExchangeFixture(t)
	_, err := svc.Exchange(context.Background(), newExchangeReq("unknown_issuer", "openid-x"))
	if err == nil {
		t.Fatal("expected connector not exist error")
	}
}

// TestExchangeSucceedsUnderAppAccessGate 回归 P1：exchange 客户端 app_id 为空、且开启
// enforceAppAccess 时，Exchange 仍应成功签发（SystemIssued 豁免应用准入门禁）。
func TestExchangeSucceedsUnderAppAccessGate(t *testing.T) {
	svc, _, provider, tenantID := setupExchangeFixtureWithAppGate(t)
	ctx := context.Background()

	resp, err := svc.Exchange(ctx, newExchangeReq("wechat_miniapp", "openid-gate-ok"))
	if err != nil {
		t.Fatalf("Exchange under app-access gate failed: %v", err)
	}
	if resp.AccessToken == "" || resp.PersonID == "" {
		t.Fatal("expected non-empty accessToken/personId under gate")
	}
	// 签发出来的 token 仍应可验签且三元组非空（豁免门禁不影响 claim 生成）。
	ks := oidckit.NewKeysFromSet(provider.Storage.PublishedKeys())
	verifier := rp.NewVerifier(ks, rp.WithIssuer(provider.issuer), rp.WithAudiences(exchangeAudience))
	ident, err := verifier.Verify(ctx, resp.AccessToken)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if ident.PersonID == "" || ident.UserID == "" || ident.TenantID == "" {
		t.Fatalf("expected non-empty person/user/tenant claims, got %+v", ident)
	}
	if ident.TenantID != tenantID {
		t.Fatalf("tenant mismatch: got %s want %s", ident.TenantID, tenantID)
	}
}

// --- helpers ---

// setupExchangeFixture 起一个内存 SQLite + 真实 OP provider，播种租户/machine 用户/
// exchange application_client/wechat_miniapp connector，返回组装好的 exchange 服务。
func setupExchangeFixture(t *testing.T) (*externalExchangeSvc, *gorm.DB, *OIDCProvider, string) {
	t.Helper()

	gdb := openExchangeTestDB(t)
	setExchangeTestConf(t)
	provider := setupExchangeProvider(t, gdb)
	bindExchangeDB(t, gdb)

	tenantID := "tenant-om"
	seedTenant(t, gdb, tenantID)
	seedExchangeClient(t, gdb, exchangeClientID)
	seedMachineUser(t, gdb, tenantID, machineOwnerUserID)
	seedWechatConnector(t, gdb, tenantID)

	svc := &externalExchangeSvc{
		db:       func(ctx context.Context) *gorm.DB { return gdb.WithContext(ctx) },
		provider: provider,
	}
	svc.identity = newExchangeIdentitySvc(gdb)
	return svc, gdb, provider, tenantID
}

// setupExchangeFixtureWithAppGate 与 setupExchangeFixture 相同，但开启应用准入门禁
// （enforceAppAccess=true）。用于回归「exchange 客户端 app_id 为空时仍能签发」：
// exchange 是系统级静默签发，以 SystemIssued 豁免门禁，不因「client 未绑定应用」失败。
func setupExchangeFixtureWithAppGate(t *testing.T) (*externalExchangeSvc, *gorm.DB, *OIDCProvider, string) {
	t.Helper()

	gdb := openExchangeTestDB(t)
	setExchangeTestConf(t)
	provider := setupExchangeProvider(t, gdb, oidcop.WithAppAccessEnforcement(true))
	bindExchangeDB(t, gdb)

	tenantID := "tenant-om"
	seedTenant(t, gdb, tenantID)
	seedExchangeClient(t, gdb, exchangeClientID) // app_id 为空
	seedMachineUser(t, gdb, tenantID, machineOwnerUserID)
	seedWechatConnector(t, gdb, tenantID)

	svc := &externalExchangeSvc{
		db:       func(ctx context.Context) *gorm.DB { return gdb.WithContext(ctx) },
		provider: provider,
	}
	svc.identity = newExchangeIdentitySvc(gdb)
	return svc, gdb, provider, tenantID
}

func openExchangeTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:exchange_" + t.Name() + "?mode=memory&cache=shared"
	gdb, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := gdb.AutoMigrate(
		&model.TenantEntity{},
		&model.PersonEntity{},
		&model.UserEntity{},
		&model.UserIdentityEntity{},
		&model.ApplicationClientEntity{},
		&model.ConnectorEntity{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return gdb
}

func seedTenant(t *testing.T, gdb *gorm.DB, tenantID string) {
	t.Helper()
	tenant := &model.TenantEntity{Status: model.TenantStatusActive, Name: "om"}
	tenant.ID = tenantID
	if err := gdb.Create(tenant).Error; err != nil {
		t.Fatalf("create tenant: %v", err)
	}
}

func seedExchangeClient(t *testing.T, gdb *gorm.DB, clientID string) {
	t.Helper()
	client := &model.ApplicationClientEntity{
		TenantID:                "tenant-om",
		Code:                    clientID,
		Issuer:                  exchangeTestIssuer,
		Name:                    "om server",
		RedirectURIs:            model.RedirectURIList{},
		PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
		GrantTypes:              model.GrantTypeList{model.GrantTypeClientCredentials},
		ResponseTypes:           model.ResponseTypeList{},
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodBasic,
		AllowedOrigins:          model.AllowedOriginList{},
		DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID},
		Status:                  model.ApplicationClientStatusEnable,
		Source:                  model.ApplicationClientSourceFirstParty,
	}
	client.ID = "client-om-server"
	if err := gdb.Create(client).Error; err != nil {
		t.Fatalf("create application_client: %v", err)
	}
}

func seedMachineUser(t *testing.T, gdb *gorm.DB, tenantID, userID string) {
	t.Helper()
	user := &model.UserEntity{
		TenantID: tenantID,
		UserType: model.UserTypeMachine,
		Status:   model.UserStatusActive,
		Name:     "om_server",
	}
	user.ID = userID
	if err := gdb.Create(user).Error; err != nil {
		t.Fatalf("create machine user: %v", err)
	}
}

func seedWechatConnector(t *testing.T, gdb *gorm.DB, tenantID string) {
	t.Helper()
	conn := &model.ConnectorEntity{
		DefaultTenantID:     tenantID,
		Name:                "wechat_miniapp",
		DisplayName:         "微信小程序",
		Protocol:            model.ConnectorProtocolExternal,
		Provider:            model.ConnectorProvider("wechat_miniapp"),
		Status:              model.ConnectorStatusEnable,
		AllowAutoCreateUser: model.ConnectorAutoCreateUserFlagEnable,
		Config:              model.ConnectorConfig{},
		ClaimMapping:        model.ConnectorClaimMapping{},
		DomainPolicy:        model.ConnectorDomainPolicy{},
	}
	conn.ID = "conn-wechat-miniapp"
	if err := gdb.Create(conn).Error; err != nil {
		t.Fatalf("create connector: %v", err)
	}
}

// bindExchangeDB 让 svcdb.DB / dbclient 全局库都指向测试 sqlite（自动开户 & dao 查询落测试库）。
func bindExchangeDB(t *testing.T, gdb *gorm.DB) {
	t.Helper()
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, gdb)
	t.Cleanup(func() { dbclient.ClearDBForTest(dbclient.ServiceNameIam) })
	// svcdb.DB 供 identityMapper 默认 DBProvider 使用。
	setSvcdbGetter(func(ctx context.Context) *gorm.DB { return gdb.WithContext(ctx) })
	t.Cleanup(func() { setSvcdbGetter(nil) })
}
