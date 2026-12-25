package oauthissuer

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"golang.org/x/text/language"
)

const testPlatformIssuer = "https://iam.example.com/oidc"

func testBaseDiscovery() oidc.DiscoveryConfiguration {
	return oidc.DiscoveryConfiguration{
		Issuer:                      testPlatformIssuer,
		AuthorizationEndpoint:       testPlatformIssuer + "/authorize",
		TokenEndpoint:               testPlatformIssuer + "/oauth/token",
		IntrospectionEndpoint:       testPlatformIssuer + "/oauth/introspect",
		UserinfoEndpoint:            testPlatformIssuer + "/userinfo",
		RevocationEndpoint:          testPlatformIssuer + "/revoke",
		EndSessionEndpoint:          testPlatformIssuer + "/end_session",
		JwksURI:                     testPlatformIssuer + "/keys",
		DeviceAuthorizationEndpoint: testPlatformIssuer + "/device_authorization",
		ScopesSupported:             []string{"openid", "profile", "email", "offline_access"},
		ResponseTypesSupported:      []string{"code", "id_token", "id_token token"},
		AuthorizationResponseIssParameterSupported: true,
		GrantTypesSupported: []oidc.GrantType{
			oidc.GrantTypeCode, oidc.GrantTypeImplicit, oidc.GrantTypeRefreshToken, oidc.GrantTypeClientCredentials,
		},
		SubjectTypesSupported:                  []string{"public"},
		IDTokenSigningAlgValuesSupported:       []string{"RS256"},
		TokenEndpointAuthMethodsSupported:      []oidc.AuthMethod{oidc.AuthMethodNone, oidc.AuthMethodBasic, oidc.AuthMethodPost},
		CodeChallengeMethodsSupported:          []oidc.CodeChallengeMethod{oidc.CodeChallengeMethodS256},
		UILocalesSupported:                     oidc.Locales{language.Chinese, language.English},
		RequestURIParameterSupported:           false,
		BackChannelLogoutSupported:             true,
		BackChannelLogoutSessionSupported:      true,
		RevocationEndpointAuthMethodsSupported: []oidc.AuthMethod{oidc.AuthMethodNone, oidc.AuthMethodBasic, oidc.AuthMethodPost},
	}
}

func decodeJSONMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	return m
}

// TestNewSnapshotPreservesOIDCBaseAndAddsCIMD 验证旧 OIDC discovery 的每个字段都原样保留，
// 快照相对旧文档只新增 issuer 级 CIMD 能力声明。
func TestNewSnapshotPreservesOIDCBaseAndAddsCIMD(t *testing.T) {
	base := testBaseDiscovery()
	baseJSON, err := json.Marshal(base)
	require.NoError(t, err)
	baseMap := decodeJSONMap(t, baseJSON)

	snap, err := NewSnapshot(testPlatformIssuer, base)
	require.NoError(t, err)
	require.Equal(t, testPlatformIssuer, snap.Issuer())

	snapMap := decodeJSONMap(t, snap.JSON())
	for k, v := range baseMap {
		got, ok := snapMap[k]
		require.True(t, ok, "快照丢失旧 OIDC 字段 %q", k)
		if k == "token_endpoint_auth_methods_supported" {
			// 快照在该字段上做了能力补充（见下），不是原样保留。
			continue
		}
		require.Equal(t, v, got, "字段 %q 被改动", k)
	}
	// token_endpoint_auth_methods_supported：在 base 基础上追加 private_key_jwt（服务账号
	// client_credentials 的 token 端点支持；op.Config 未开通用 private_key_jwt，故由快照补）。
	require.ElementsMatch(t, []any{
		string(oidc.AuthMethodNone), string(oidc.AuthMethodBasic),
		string(oidc.AuthMethodPost), string(oidc.AuthMethodPrivateKeyJWT),
	}, snapMap["token_endpoint_auth_methods_supported"])
	// 唯一新增字段：CIMD issuer 级能力。
	require.Equal(t, true, snapMap["client_id_metadata_document_supported"])
	require.Len(t, snapMap, len(baseMap)+1, "快照不得夹带旧 OIDC 字段之外的其它字段")

	var doc oidc.DiscoveryConfiguration
	require.NoError(t, json.Unmarshal(snap.JSON(), &doc))
	require.Equal(t, true, doc.AuthorizationResponseIssParameterSupported)
	require.Equal(t, true, doc.ClientIDMetadataDocumentSupported)
	require.Contains(t, doc.TokenEndpointAuthMethodsSupported, oidc.AuthMethodPrivateKeyJWT)
	require.Contains(t, doc.TokenEndpointAuthMethodsSupported, oidc.AuthMethodBasic)

	// 同一 base 多次构建字节级稳定（固定快照）。
	again, err := NewSnapshot(testPlatformIssuer, base)
	require.NoError(t, err)
	require.Equal(t, snap.JSON(), again.JSON())

	// JSON() 返回副本：篡改调用方拿到的切片不影响快照。
	raw := snap.JSON()
	raw[0] = 'X'
	require.NotEqual(t, "X", string(snap.JSON()[:1]))
}

func TestNewSnapshotNormalizesTrailingSlashAndRejectsMismatch(t *testing.T) {
	base := testBaseDiscovery()

	snap, err := NewSnapshot(testPlatformIssuer+"/", base)
	require.NoError(t, err)
	require.Equal(t, testPlatformIssuer, snap.Issuer())
	require.Equal(t, testPlatformIssuer, decodeJSONMap(t, snap.JSON())["issuer"])

	_, err = NewSnapshot("", base)
	require.Error(t, err)
	_, err = NewSnapshot("https://other.example.com/oidc", base)
	require.Error(t, err)

	base.Issuer = ""
	_, err = NewSnapshot(testPlatformIssuer, base)
	require.Error(t, err)
}

func TestAuthorizationServerMetadataPath(t *testing.T) {
	cases := []struct {
		name   string
		issuer string
		want   string
	}{
		{name: "root oidc issuer", issuer: "https://iam.example.com/oidc", want: "/.well-known/oauth-authorization-server/oidc"},
		{name: "trailing slash", issuer: "https://iam.example.com/oidc/", want: "/.well-known/oauth-authorization-server/oidc"},
		{name: "embedded prefix", issuer: "https://iam.example.com/iam/oidc", want: "/.well-known/oauth-authorization-server/iam/oidc"},
		{name: "multi prefix", issuer: "https://iam.example.com/x/y/oidc", want: "/.well-known/oauth-authorization-server/x/y/oidc"},
		{name: "issuer without path", issuer: "https://iam.example.com", want: "/.well-known/oauth-authorization-server"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AuthorizationServerMetadataPath(tc.issuer)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	for _, bad := range []string{"", "/oidc", "not a url"} {
		_, err := AuthorizationServerMetadataPath(bad)
		require.Error(t, err, "issuer %q 应被拒绝", bad)
	}
}
