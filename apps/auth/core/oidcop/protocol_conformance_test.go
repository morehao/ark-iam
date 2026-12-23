package oidcop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/testsetup"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// newProtocolConformanceStore 构造带 SQLite person/user/refresh/client DAO 的 persistent store。
func newProtocolConformanceStore(t *testing.T, migrate ...any) (*PersistentStore, *gorm.DB) {
	t.Helper()
	dsn := fmt.Sprintf("file:conformance_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	entities := append([]any{&model.PersonEntity{}, &model.UserEntity{}, &model.RefreshTokenEntity{}, &model.ApplicationClientEntity{}}, migrate...)
	if err := db.AutoMigrate(entities...); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	ps := NewPersistentStore()
	ps.personDao = func(opts ...dao.DaoOption) *dao.PersonDao {
		return dao.NewPersonDao(dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(ctx)) }))
	}
	ps.userDao = func(opts ...dao.DaoOption) *dao.UserDao {
		return dao.NewUserDao(dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(ctx)) }))
	}
	ps.refreshTokenDao = func(opts ...dao.DaoOption) *dao.RefreshTokenDao {
		return dao.NewRefreshTokenDao(dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(ctx)) }))
	}
	ps.applicationClientDao = func(opts ...dao.DaoOption) *dao.ApplicationClientDao {
		return dao.NewApplicationClientDao(dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(ctx)) }))
	}
	ps.applicationClientSecretDao = func(opts ...dao.DaoOption) *dao.ApplicationClientSecretDao {
		return dao.NewApplicationClientSecretDao(dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(ctx)) }))
	}
	ps.db = func(ctx context.Context) *gorm.DB { return db.WithContext(dbclient.CrossTenantContext(ctx)) }
	return ps, db
}

func seedPerson(t *testing.T, db *gorm.DB, id string, email string) {
	t.Helper()
	emailPtr := model.StrPtr(email)
	if err := db.Create(&model.PersonEntity{
		BaseEntity:        gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		Name:              "test-user",
		Username:          model.StrPtr("user-" + fmt.Sprint(id)),
		PrimaryEmail:      emailPtr,
		PasswordEncrypted: "hash",
	}).Error; err != nil {
		t.Fatalf("seed person: %v", err)
	}
}

func seedUser(t *testing.T, db *gorm.DB, id, personID, tenantID string) {
	t.Helper()
	now := time.Now()
	if err := db.Create(&model.UserEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		TenantID:   tenantID,
		PersonID:   personID,
		JoinedAt:   &now,
	}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
}

// TestRefreshTokenPersistsAndRestoresScopeAMRAuthTime 覆盖 H2：
// refresh token 必须持久化授权 scope/amr/auth_time，刷新时原样还原（RFC 6749 §6）。
func TestRefreshTokenPersistsAndRestoresScopeAMRAuthTime(t *testing.T) {
	ps, db := newProtocolConformanceStore(t)
	seedPerson(t, db, "88", "person@example.com")
	seedUser(t, db, "21", "88", "7")

	authTime := time.Unix(1710000000, 0)
	authReq := &AuthRequest{
		Subject:   BuildSubject("88"),
		ClientID:  "client-1",
		TenantID:  "7",
		SessionID: "sid-1",
		Scopes:    []string{oidc.ScopeOpenID, oidc.ScopeProfile, oidc.ScopeEmail, "offline_access"},
		AMR:       []string{"pwd"},
		AuthTime:  authTime,
	}

	ctx := context.Background()
	_, refreshToken, _, err := ps.CreateAccessAndRefreshTokens(ctx, authReq, "")
	if err != nil {
		t.Fatalf("CreateAccessAndRefreshTokens failed: %v", err)
	}

	var stored model.RefreshTokenEntity
	if err := db.Where("token = ?", hashToken(refreshToken)).First(&stored).Error; err != nil {
		t.Fatalf("refresh token not stored: %v", err)
	}
	gotScopes := stored.Scopes.Strings()
	if len(gotScopes) != 4 || gotScopes[3] != "offline_access" {
		t.Fatalf("expected persisted scopes [openid profile email offline_access], got %v", gotScopes)
	}
	gotAMR := stored.AMR.Strings()
	if len(gotAMR) != 1 || gotAMR[0] != "pwd" {
		t.Fatalf("expected persisted amr [pwd], got %v", gotAMR)
	}
	if stored.AuthTime == nil || !stored.AuthTime.Equal(authTime) {
		t.Fatalf("expected persisted auth_time %v, got %v", authTime, stored.AuthTime)
	}

	restored, err := ps.TokenRequestByRefreshToken(ctx, refreshToken)
	if err != nil {
		t.Fatalf("TokenRequestByRefreshToken failed: %v", err)
	}
	if got := restored.GetScopes(); len(got) != 4 || got[3] != "offline_access" {
		t.Fatalf("expected restored scopes to include offline_access, got %v", got)
	}
	if got := restored.GetAMR(); len(got) != 1 || got[0] != "pwd" {
		t.Fatalf("expected restored amr [pwd], got %v", got)
	}
	if !restored.GetAuthTime().Equal(authTime) {
		t.Fatalf("expected restored auth_time %v, got %v", authTime, restored.GetAuthTime())
	}
	rr, ok := restored.(*refreshTokenRequest)
	if !ok || rr.GetSessionID() != "sid-1" {
		t.Fatalf("expected restored session id sid-1, got %+v", rr)
	}
}

// TestRefreshTokenTTLUsesClientConfig 覆盖 H2：refresh token 有效期按 client 配置的 refresh_token_ttl。
func TestRefreshTokenTTLUsesClientConfig(t *testing.T) {
	ps, db := newProtocolConformanceStore(t)
	seedPerson(t, db, "88", "person@example.com")
	seedUser(t, db, "21", "88", "7")
	if err := db.Create(&model.ApplicationClientEntity{
		BaseEntity:              gormdao.BaseEntity{StringID: gormdao.StringID{ID: "1"}},
		Code:                    "client-ttl",
		RedirectURIs:            model.RedirectURIList{},
		PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
		GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodBasic,
		AllowedOrigins:          model.AllowedOriginList{},
		DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID},
		AccessTokenTTL:          900,
		RefreshTokenTTL:         7200,
		Status:                  model.ApplicationClientStatusEnable,
		Source:                  model.ApplicationClientSourceFirstParty,
	}).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	authReq := &AuthRequest{
		Subject:  BuildSubject("88"),
		ClientID: "client-ttl",
		TenantID: "7",
		Scopes:   []string{oidc.ScopeOpenID},
		AMR:      []string{"pwd"},
	}
	ctx := context.Background()
	_, refreshToken, _, err := ps.CreateAccessAndRefreshTokens(ctx, authReq, "")
	if err != nil {
		t.Fatalf("CreateAccessAndRefreshTokens failed: %v", err)
	}
	var stored model.RefreshTokenEntity
	if err := db.Where("token = ?", hashToken(refreshToken)).First(&stored).Error; err != nil {
		t.Fatalf("refresh token not stored: %v", err)
	}
	ttlSeconds := int64(time.Until(*stored.ExpiredAt).Seconds())
	if ttlSeconds < 7100 || ttlSeconds > 7300 {
		t.Fatalf("expected refresh token ttl ~7200s (client config), got %d", ttlSeconds)
	}
}

// TestSetIntrospectionFromTokenReturnsFullResponse 覆盖 M1：
// introspection 必须返回 scope/client_id/sub/exp/iat/token_type/username 及私有声明。
func TestSetIntrospectionFromTokenReturnsFullResponse(t *testing.T) {
	testsetup.Initialize(testsetup.AppNameAuth)
	defer testsetup.Done(testsetup.AppNameAuth)

	ps, db := newProtocolConformanceStore(t)
	seedPerson(t, db, "88", "person@example.com")

	tokenID := "at-introspect-test"
	issuedAt := time.Now().Add(-time.Minute)
	expiresAt := time.Now().Add(15 * time.Minute)
	storeAccessTokenMeta(context.Background(), tokenID, accessTokenMeta{
		Subject:    BuildSubject("88"),
		ClientID:   "client-1",
		Scopes:     []string{oidc.ScopeOpenID, oidc.ScopeProfile},
		IssuedAt:   issuedAt,
		ExpiresAt:  expiresAt,
		TenantID:   "7",
		SessionID:  "sid-1",
		TokenUsage: "",
	})

	resp := &oidc.IntrospectionResponse{}
	if err := ps.SetIntrospectionFromToken(context.Background(), resp, tokenID, BuildSubject("88"), "client-1"); err != nil {
		t.Fatalf("SetIntrospectionFromToken failed: %v", err)
	}
	if len(resp.Scope) != 2 {
		t.Fatalf("expected 2 scopes in introspection, got %v", resp.Scope)
	}
	if resp.ClientID != "client-1" {
		t.Fatalf("expected client_id client-1, got %q", resp.ClientID)
	}
	if resp.TokenType != oidc.BearerToken {
		t.Fatalf("expected token_type Bearer, got %q", resp.TokenType)
	}
	if resp.Subject != BuildSubject("88") {
		t.Fatalf("expected subject person:88, got %q", resp.Subject)
	}
	if !resp.Expiration.AsTime().Equal(expiresAt.Truncate(time.Second)) {
		t.Fatalf("expected exp %v, got %v", expiresAt.Truncate(time.Second), resp.Expiration.AsTime())
	}
	if resp.Username != "user-88" {
		t.Fatalf("expected username user-88, got %q", resp.Username)
	}
	if resp.Claims == nil || resp.Claims["tenant_id"] != "7" || resp.Claims["sid"] != "sid-1" {
		t.Fatalf("expected private claims tenant_id/sid, got %v", resp.Claims)
	}
}

// TestSetUserinfoFromTokenHonorsTokenScopes 覆盖 M2：
// userinfo 只能返回 token 实际授权 scope 内的声明。
func TestSetUserinfoFromTokenHonorsTokenScopes(t *testing.T) {
	testsetup.Initialize(testsetup.AppNameAuth)
	defer testsetup.Done(testsetup.AppNameAuth)

	ps, db := newProtocolConformanceStore(t)
	seedPerson(t, db, "88", "person@example.com")

	// 仅 openid：不得返回 email/name
	storeAccessTokenMeta(context.Background(), "at-only-openid", accessTokenMeta{
		Subject:   BuildSubject("88"),
		ClientID:  "client-1",
		Scopes:    []string{oidc.ScopeOpenID},
		IssuedAt:  time.Now(),
		ExpiresAt: time.Now().Add(time.Minute),
	})
	info := &oidc.UserInfo{}
	if err := ps.SetUserinfoFromToken(context.Background(), info, "at-only-openid", BuildSubject("88"), ""); err != nil {
		t.Fatalf("SetUserinfoFromToken failed: %v", err)
	}
	if info.Email != "" || info.Name != "" {
		t.Fatalf("expected no userinfo claims for openid-only token, got email=%q name=%q", info.Email, info.Name)
	}

	// openid + email：返回 email，且 email_verified 必须为 false（H5，无验证流程不得宣称已验证）
	storeAccessTokenMeta(context.Background(), "at-with-email", accessTokenMeta{
		Subject:   BuildSubject("88"),
		ClientID:  "client-1",
		Scopes:    []string{oidc.ScopeOpenID, oidc.ScopeEmail},
		IssuedAt:  time.Now(),
		ExpiresAt: time.Now().Add(time.Minute),
	})
	info = &oidc.UserInfo{}
	if err := ps.SetUserinfoFromToken(context.Background(), info, "at-with-email", BuildSubject("88"), ""); err != nil {
		t.Fatalf("SetUserinfoFromToken failed: %v", err)
	}
	if info.Email != "person@example.com" {
		t.Fatalf("expected email person@example.com, got %q", info.Email)
	}
	if info.EmailVerified {
		t.Fatal("expected email_verified=false: no verification flow exists (H5)")
	}
}

// TestSetUserinfoFromScopesEmailVerifiedFalse 覆盖 H5：
// SetUserinfoFromScopes 同样不得宣称 email 已验证。
func TestSetUserinfoFromScopesEmailVerifiedFalse(t *testing.T) {
	ps, db := newProtocolConformanceStore(t)
	seedPerson(t, db, "88", "person@example.com")

	info := &oidc.UserInfo{}
	if err := ps.SetUserinfoFromScopes(context.Background(), info, BuildSubject("88"), "client-1", []string{oidc.ScopeOpenID, oidc.ScopeEmail}); err != nil {
		t.Fatalf("SetUserinfoFromScopes failed: %v", err)
	}
	if info.Email != "person@example.com" {
		t.Fatalf("expected email person@example.com, got %q", info.Email)
	}
	if info.EmailVerified {
		t.Fatal("expected email_verified=false (H5)")
	}
}

// TestCreateAuthRequestRequiresPKCE 覆盖授权码流 PKCE 策略（RFC 9700 / RFC 7636）：
// 公共客户端恒强制；机密客户端按 require_pkce 策略；任何携带 challenge 的请求只接受显式 S256；
// 无法判定客户端策略时 fail-closed。
func TestCreateAuthRequestRequiresPKCE(t *testing.T) {
	testsetup.Initialize(testsetup.AppNameAuth)
	defer testsetup.Done(testsetup.AppNameAuth)

	ps, db := newProtocolConformanceStore(t)
	seedTestOIDCClient(t, db, "public_pkce", model.TokenEndpointAuthMethodNone, model.ClientPKCEPolicyDisable)
	seedTestOIDCClient(t, db, "confidential_pkce", model.TokenEndpointAuthMethodBasic, model.ClientPKCEPolicyEnable)
	seedTestOIDCClient(t, db, "confidential_optional", model.TokenEndpointAuthMethodPost, model.ClientPKCEPolicyDisable)

	storage := NewOIDCStorage(NewRedisProtocolStateStore(), ps, nil, "test-key")
	newRequest := func(clientID string) *oidc.AuthRequest {
		return &oidc.AuthRequest{
			ClientID:     clientID,
			RedirectURI:  "https://client.example.com/callback",
			Scopes:       []string{oidc.ScopeOpenID},
			ResponseType: oidc.ResponseTypeCode,
			ResponseMode: oidc.ResponseModeQuery,
		}
	}
	withS256 := func(req *oidc.AuthRequest) *oidc.AuthRequest {
		req.CodeChallenge = testPKCEChallenge
		req.CodeChallengeMethod = oidc.CodeChallengeMethodS256
		return req
	}

	// 1) 公共客户端即使存量 require_pkce=disable 也恒强制；机密 + enable 同样强制。
	for _, clientID := range []string{"public_pkce", "confidential_pkce"} {
		if _, err := storage.CreateAuthRequest(context.Background(), newRequest(clientID), ""); !errors.Is(err, oidc.ErrInvalidRequest()) {
			t.Fatalf("%s 缺失 code_challenge 应返回 invalid_request, got %v", clientID, err)
		}
	}

	// 2) 机密客户端 require_pkce=disable 且未使用 PKCE → 允许（省略 PKCE 的兼容路径）。
	if _, err := storage.CreateAuthRequest(context.Background(), newRequest("confidential_optional"), ""); err != nil {
		t.Fatalf("confidential_pkce=disable 且未使用 PKCE 应通过，got %v", err)
	}
	// 无 challenge 却带 method 属于不完整 PKCE 参数组合 → 拒绝
	badCombo := newRequest("confidential_optional")
	badCombo.CodeChallengeMethod = oidc.CodeChallengeMethodS256
	if _, err := storage.CreateAuthRequest(context.Background(), badCombo, ""); !errors.Is(err, oidc.ErrInvalidRequest()) {
		t.Fatalf("无 code_challenge 却带 method 应返回 invalid_request, got %v", err)
	}

	// 3) 有 challenge 时 method 必须显式 S256：缺省/plain 都拒绝（即使是可省略 PKCE 的客户端）。
	for _, method := range []oidc.CodeChallengeMethod{"", "plain"} {
		req := newRequest("confidential_optional")
		req.CodeChallenge = testPKCEChallenge
		req.CodeChallengeMethod = method
		if _, err := storage.CreateAuthRequest(context.Background(), req, ""); !errors.Is(err, oidc.ErrInvalidRequest()) {
			t.Fatalf("code_challenge_method=%q 应返回 invalid_request, got %v", method, err)
		}
	}

	// 4) 公共/机密强制/机密可选客户端带显式 S256 → 通过
	for _, clientID := range []string{"public_pkce", "confidential_pkce", "confidential_optional"} {
		got, err := storage.CreateAuthRequest(context.Background(), withS256(newRequest(clientID)), "")
		if err != nil {
			t.Fatalf("%s 使用 S256 PKCE 应通过，got %v", clientID, err)
		}
		if got == nil {
			t.Fatalf("%s: expected non-nil auth request", clientID)
		}
	}

	// 5) 客户端查询失败必须 fail-closed（不能放行）
	if _, err := storage.CreateAuthRequest(context.Background(), newRequest("no_such_client"), ""); err == nil {
		t.Fatal("未知客户端必须被拒绝（fail-closed）")
	}

	// 6) hybrid 响应类型（含 code）同样适用
	hybrid := newRequest("public_pkce")
	hybrid.ResponseType = oidc.ResponseType("code id_token")
	if _, err := storage.CreateAuthRequest(context.Background(), hybrid, ""); !errors.Is(err, oidc.ErrInvalidRequest()) {
		t.Fatalf("含 code 的 hybrid 请求缺失 PKCE 应返回 invalid_request, got %v", err)
	}
}

// TestProtocolStoreRejectsPlainCodeChallenge 覆盖 M3：
// discovery 只声明 S256，plain code_challenge_method 必须被拒绝（防降级）。
func TestProtocolStoreRejectsPlainCodeChallenge(t *testing.T) {
	testsetup.Initialize(testsetup.AppNameAuth)
	defer testsetup.Done(testsetup.AppNameAuth)

	store := NewRedisProtocolStateStore()
	_, err := store.CreateAuthRequest(context.Background(), &oidc.AuthRequest{
		ClientID:            "client-1",
		RedirectURI:         "https://client.example.com/callback",
		Scopes:              []string{oidc.ScopeOpenID},
		ResponseType:        oidc.ResponseTypeCode,
		ResponseMode:        oidc.ResponseModeQuery,
		CodeChallenge:       "plain-challenge-value",
		CodeChallengeMethod: "plain",
	}, "", "")
	if err == nil {
		t.Fatal("expected plain code_challenge_method to be rejected")
	}
}

// TestSetUserinfoFromRequestInjectsSid 覆盖 L8（M4 收尾）：
// ID token 签发时必须注入 sid 会话声明，供 id_token_hint 做会话粒度登出。
func TestSetUserinfoFromRequestInjectsSid(t *testing.T) {
	storage := NewOIDCStorage(nil, nil, nil, "")

	ar := &AuthRequest{SessionID: "sid-abc"}
	userinfo := &oidc.UserInfo{}
	if err := storage.SetUserinfoFromRequest(context.Background(), userinfo, ar, []string{oidc.ScopeOpenID}); err != nil {
		t.Fatalf("SetUserinfoFromRequest failed: %v", err)
	}
	if userinfo.Claims == nil || userinfo.Claims["sid"] != "sid-abc" {
		t.Fatalf("expected sid claim in ID token userinfo, got %v", userinfo.Claims)
	}

	// 无会话时不注入
	empty := &oidc.UserInfo{}
	_ = storage.SetUserinfoFromRequest(context.Background(), empty, &AuthRequest{}, []string{oidc.ScopeOpenID})
	if _, exists := empty.Claims["sid"]; exists {
		t.Fatal("expected no sid claim when session is empty")
	}
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
