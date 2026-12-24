package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// MCP 授权相关 JSON 列的落库形态 golden：断言数据库里的原始文本与读回值，
// 证明写入走过 serializer（不是 map 字面量 / Go 结构体打印）且载具类型可往返。

func mcpRawColumn(t *testing.T, db *gorm.DB, table, column, id string) string {
	t.Helper()
	var got string
	require.NoError(t, db.Raw("SELECT "+column+" FROM "+table+" WHERE id = ?", id).Scan(&got).Error)
	return got
}

func TestOAuthGrantScopesJSONGolden(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)

	grant := &OAuthGrantEntity{
		Issuer: "https://iam.example.com/oidc", ClientID: "client_a",
		ClientKind: OAuthClientKindRegistered, PersonID: "person-1",
		TenantID: "t1", TenantMemberID: "u1", ResourceID: "res-1",
		Scopes: ScopeList{"orders:read", "offline_access"},
		Status: OAuthGrantStatusActive, Version: 1,
	}
	require.NoError(t, db.Create(grant).Error)

	want := `["orders:read","offline_access"]`
	if got := mcpRawColumn(t, db, TableNameOAuthGrant, "scopes", grant.ID); got != want {
		t.Errorf("iam_oauth_grant.scopes raw = %s, want %s", got, want)
	}
	var loaded OAuthGrantEntity
	require.NoError(t, db.First(&loaded, "id = ?", grant.ID).Error)
	if strings.Join(loaded.Scopes, ",") != "orders:read,offline_access" {
		t.Errorf("grant scopes round trip = %v", loaded.Scopes)
	}

	// 空切片入库为 []（不是 null）；DB default '[]' 亦为合法 JSON。
	empty := &OAuthGrantEntity{
		Issuer: "https://iam.example.com/oidc", ClientID: "client_b",
		ClientKind: OAuthClientKindRegistered, PersonID: "person-1",
		TenantID: "t1", ResourceID: "res-1", Scopes: ScopeList{},
		Status: OAuthGrantStatusActive, Version: 1,
	}
	require.NoError(t, db.Create(empty).Error)
	if got := mcpRawColumn(t, db, TableNameOAuthGrant, "scopes", empty.ID); got != "[]" {
		t.Errorf("empty scopes raw = %s, want []", got)
	}
}

func TestOAuthRequesterPayloadJSONGolden(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	expires := now.Add(10 * time.Minute)

	payload := OAuthRequesterPayload{
		RequestedAt:       &now,
		RequestedScopes:   ScopeList{"orders:read", "offline_access"},
		GrantedScopes:     ScopeList{"orders:read"},
		RequestedResource: ScopeList{"https://orders.example.com/mcp"},
		GrantedResource:   ScopeList{"https://orders.example.com/mcp"},
		Form: OAuthRequesterFormParamList{
			{Name: "code_challenge", Values: []string{"challenge-abc"}},
			{Name: "code_challenge_method", Values: []string{"S256"}},
			{Name: "redirect_uri", Values: []string{"http://127.0.0.1:8123/callback"}},
		},
		Session: OAuthRequesterSessionPayload{
			Subject: "person-1", Username: "alice", PersonID: "person-1",
			TenantID: "t1", TenantMemberID: "u1",
			AuthTime: &now, AMR: AuthMethodList{"pwd"}, ClientIP: "127.0.0.1",
		},
	}

	code := &OAuthAuthCodeEntity{
		CodeHash: "code-hash-1", RequestID: "req-1",
		Issuer: "https://iam.example.com/oidc", ClientID: "client_a", ResourceID: "res-1",
		PersonID: "person-1", TenantID: "t1", Payload: payload, ExpiresAt: expires,
	}
	require.NoError(t, db.Create(code).Error)
	raw := mcpRawColumn(t, db, TableNameOAuthAuthCode, "payload", code.ID)
	for _, frag := range []string{
		`"requestedScopes":["orders:read","offline_access"]`,
		`"grantedScopes":["orders:read"]`,
		`"requestedResource":["https://orders.example.com/mcp"]`,
		`"name":"code_challenge","values":["challenge-abc"]`,
		`"tenantID":"t1"`,
		`"amr":["pwd"]`,
	} {
		if !strings.Contains(raw, frag) {
			t.Errorf("auth_code.payload 缺少 %s（raw=%s）", frag, raw)
		}
	}
	var loadedCode OAuthAuthCodeEntity
	require.NoError(t, db.First(&loadedCode, "id = ?", code.ID).Error)
	if len(loadedCode.Payload.GrantedScopes) != 1 || loadedCode.Payload.GrantedScopes[0] != "orders:read" {
		t.Errorf("auth_code payload granted scopes round trip = %v", loadedCode.Payload.GrantedScopes)
	}
	if len(loadedCode.Payload.Form) != 3 || loadedCode.Payload.Form[0].Name != "code_challenge" {
		t.Errorf("auth_code payload form round trip = %+v", loadedCode.Payload.Form)
	}
	if loadedCode.Payload.Session.TenantMemberID != "u1" || loadedCode.Payload.Session.Subject != "person-1" {
		t.Errorf("auth_code payload session round trip = %+v", loadedCode.Payload.Session)
	}

	// access token / refresh token 共用同一具名载具，各自列 round-trip。
	access := &OAuthAccessTokenEntity{
		Signature: "sig-1", RequestID: "req-1", GrantID: "g-1",
		Issuer: "https://iam.example.com/oidc", ClientID: "client_a", ResourceID: "res-1",
		TenantID: "t1", PersonID: "person-1", UserID: "u1",
		Payload: payload, ExpiresAt: expires.Add(15 * time.Minute),
	}
	require.NoError(t, db.Create(access).Error)
	if got := mcpRawColumn(t, db, TableNameOAuthAccessToken, "payload", access.ID); !strings.Contains(got, `"grantedScopes":["orders:read"]`) {
		t.Errorf("access_token.payload raw = %s", got)
	}
	var loadedAccess OAuthAccessTokenEntity
	require.NoError(t, db.First(&loadedAccess, "id = ?", access.ID).Error)
	if loadedAccess.Payload.Session.TenantID != "t1" || len(loadedAccess.Payload.Form) != 3 {
		t.Errorf("access_token payload round trip = %+v", loadedAccess.Payload)
	}

	refresh := &OAuthRefreshTokenEntity{
		TokenHash: "tok-1", RequestID: "req-1", GrantID: "g-1", AccessSignature: "sig-1",
		Payload: payload, ExpiresAt: expires.Add(30 * 24 * time.Hour),
	}
	require.NoError(t, db.Create(refresh).Error)
	if got := mcpRawColumn(t, db, TableNameOAuthRefreshToken, "payload", refresh.ID); !strings.Contains(got, `"requestedScopes":["orders:read","offline_access"]`) {
		t.Errorf("refresh_token.payload raw = %s", got)
	}
	var loadedRefresh OAuthRefreshTokenEntity
	require.NoError(t, db.First(&loadedRefresh, "id = ?", refresh.ID).Error)
	if loadedRefresh.Payload.Session.Subject != "person-1" || len(loadedRefresh.Payload.GrantedScopes) != 1 {
		t.Errorf("refresh_token payload round trip = %+v", loadedRefresh.Payload)
	}
}

func TestCIMDClientMetadataJSONGolden(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)

	client := &OAuthCIMDClientEntity{
		ClientID: "https://client.example.com/oauth/metadata.json",
		Metadata: CIMDClientMetadata{
			ClientID:                "https://client.example.com/oauth/metadata.json",
			ClientName:              "Orders MCP",
			ClientURI:               "https://client.example.com",
			RedirectURIs:            RedirectURIList{"http://127.0.0.1:8123/callback"},
			GrantTypes:              GrantTypeList{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
			ResponseTypes:           ResponseTypeList{ResponseTypeCode},
			Scope:                   "orders:read offline_access",
			TokenEndpointAuthMethod: TokenEndpointAuthMethodNone,
		},
		SourceHost: "client.example.com",
		ExpiresAt:  time.Now().Add(time.Hour),
	}
	require.NoError(t, db.Create(client).Error)

	raw := mcpRawColumn(t, db, TableNameOAuthCIMDClient, "metadata", client.ID)
	for _, frag := range []string{
		`"client_name":"Orders MCP"`,
		`"redirect_uris":["http://127.0.0.1:8123/callback"]`,
		`"grant_types":["authorization_code","refresh_token"]`,
		`"token_endpoint_auth_method":"none"`,
	} {
		if !strings.Contains(raw, frag) {
			t.Errorf("cimd_client.metadata 缺少 %s（raw=%s）", frag, raw)
		}
	}
	var loaded OAuthCIMDClientEntity
	require.NoError(t, db.First(&loaded, "id = ?", client.ID).Error)
	if loaded.Metadata.ClientName != "Orders MCP" || len(loaded.Metadata.RedirectURIs) != 1 ||
		loaded.Metadata.TokenEndpointAuthMethod != TokenEndpointAuthMethodNone {
		t.Errorf("cimd metadata round trip = %+v", loaded.Metadata)
	}
}
