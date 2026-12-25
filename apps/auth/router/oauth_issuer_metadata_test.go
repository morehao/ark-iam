package router

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"gorm.io/gorm"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroidc"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
)

// T6 单 issuer 门面：平台 issuer 的 OIDC Discovery 与 RFC 8414 元数据共用同一份快照；
// 自定义域 Host 仍走既有 provider discovery（各自 issuer，不泄漏平台 issuer / 平台能力）；
// 既有 /oauth-as 路径不存在；统一 JWKS 只发公钥；prompt=none 错误响应补齐 iss。

const (
	issRFC8414Path = "/.well-known/oauth-authorization-server/oidc"
)

// legacyOAuthASPaths 与 T4 e2e metadata_test.go 的否定清单一致：V2 已收回 /oauth-as 契约。
var legacyOAuthASPaths = []string{
	"/oauth-as",
	"/oauth-as/",
	"/oauth-as/.well-known/openid-configuration",
	"/oauth-as/.well-known/oauth-authorization-server",
	"/oauth-as/jwks",
	"/oauth-as/authorize",
	"/oauth-as/token",
	"/oauth-as/oauth/token",
	"/.well-known/oauth-authorization-server/oauth-as",
}

func decodeMetadata(t *testing.T, body []byte) (map[string]any, oidc.DiscoveryConfiguration) {
	t.Helper()
	var raw map[string]any
	require.NoError(t, json.Unmarshal(body, &raw), "metadata 不是合法 JSON 对象：%s", string(body))
	var doc oidc.DiscoveryConfiguration
	require.NoError(t, json.Unmarshal(body, &doc))
	return raw, doc
}

// TestPlatformMetadataPathsShareOneSnapshot 验证 T4 V1/V11 的核心断言（httptest 版本）：
//   - 平台 OIDC Discovery 与 RFC 8414 两份文档逐字节一致；
//   - issuer/端点精确等于平台值；能力并集保留（grant/response/auth method/scope/alg/subject/endpoints）；
//   - authorization_response_iss_parameter_supported 与 client_id_metadata_document_supported 均为 true；
//   - 相对升级前既有 OIDC discovery 只新增 CIMD 能力，其余字段全部保留。
func TestPlatformMetadataPathsShareOneSnapshot(t *testing.T) {
	env := newOIDCIssEnv(t)

	oidcRes := env.get("http://" + issTestPlatformHost + "/oidc/.well-known/openid-configuration")
	require.Equal(t, http.StatusOK, oidcRes.Code, oidcRes.Body.String())
	rfcRes := env.get("http://" + issTestPlatformHost + issRFC8414Path)
	require.Equal(t, http.StatusOK, rfcRes.Code, rfcRes.Body.String())

	// 同一快照：逐字节一致（不是两份各自拼的字段表）。
	require.Equal(t, oidcRes.Body.String(), rfcRes.Body.String(), "OIDC Discovery 与 RFC 8414 必须来自同一快照")
	require.Contains(t, rfcRes.Header().Get("Content-Type"), "application/json")

	raw, doc := decodeMetadata(t, oidcRes.Body.Bytes())
	require.Equal(t, issTestPlatformIssuer, doc.Issuer)
	require.Equal(t, issTestPlatformIssuer+"/authorize", doc.AuthorizationEndpoint)
	require.Equal(t, issTestPlatformIssuer+"/oauth/token", doc.TokenEndpoint)
	require.Equal(t, issTestPlatformIssuer+"/oauth/introspect", doc.IntrospectionEndpoint)
	require.Equal(t, issTestPlatformIssuer+"/userinfo", doc.UserinfoEndpoint)
	require.Equal(t, issTestPlatformIssuer+"/revoke", doc.RevocationEndpoint)
	require.Equal(t, issTestPlatformIssuer+"/end_session", doc.EndSessionEndpoint)
	require.Equal(t, issTestPlatformIssuer+"/keys", doc.JwksURI)

	// issuer 级能力：两份文档同时声明（同一快照字节）。
	require.Equal(t, true, raw["authorization_response_iss_parameter_supported"])
	require.Equal(t, true, raw["client_id_metadata_document_supported"])
	require.True(t, doc.AuthorizationResponseIssParameterSupported)
	require.True(t, doc.ClientIDMetadataDocumentSupported)
	require.Contains(t, doc.CodeChallengeMethodsSupported, oidc.CodeChallengeMethodS256)

	// 能力并集：既有 OIDC 能力（含 implicit/hybrid、refresh、服务账号）不得因资源 profile 被删。
	require.Contains(t, doc.GrantTypesSupported, oidc.GrantTypeCode)
	require.Contains(t, doc.GrantTypesSupported, oidc.GrantTypeImplicit)
	require.Contains(t, doc.GrantTypesSupported, oidc.GrantTypeRefreshToken)
	require.Contains(t, doc.GrantTypesSupported, oidc.GrantTypeClientCredentials)
	require.Contains(t, doc.ResponseTypesSupported, "code")
	require.Contains(t, doc.ResponseTypesSupported, "id_token")
	require.Contains(t, doc.ResponseTypesSupported, "id_token token")
	require.Contains(t, doc.TokenEndpointAuthMethodsSupported, oidc.AuthMethodNone)
	require.Contains(t, doc.TokenEndpointAuthMethodsSupported, oidc.AuthMethodBasic)
	require.Contains(t, doc.TokenEndpointAuthMethodsSupported, oidc.AuthMethodPost)
	// 服务账号 client_credentials 的 token 端点支持 private_key_jwt：平台 issuer 的能力快照
	// 必须如实声明（设计 §3.4 / M8）；op.Config 的通用 private_key_jwt 未开启，故由快照补充。
	require.Contains(t, doc.TokenEndpointAuthMethodsSupported, oidc.AuthMethodPrivateKeyJWT)
	require.Contains(t, doc.ScopesSupported, oidc.ScopeOpenID)
	require.Contains(t, doc.ScopesSupported, oidc.ScopeProfile)
	require.Contains(t, doc.ScopesSupported, oidc.ScopeEmail)
	require.Contains(t, doc.ScopesSupported, oidc.ScopeOfflineAccess)
	require.Contains(t, doc.IDTokenSigningAlgValuesSupported, "RS256")
	require.Contains(t, doc.SubjectTypesSupported, "public")

	// 既有 OIDC discovery 的每个字段原样保留；快照相对旧文档多出 CIMD 一项能力声明，
	// 并在 token_endpoint_auth_methods_supported 上补充 private_key_jwt。
	provider := env.ctr.Provider()
	base := op.CreateDiscoveryConfig(op.ContextWithIssuer(context.Background(), issTestPlatformIssuer), provider.Provider, provider.Storage)
	baseRaw, err := json.Marshal(base)
	require.NoError(t, err)
	var baseMap map[string]any
	require.NoError(t, json.Unmarshal(baseRaw, &baseMap))
	for k, v := range baseMap {
		got, ok := raw[k]
		require.True(t, ok, "快照丢失既有 OIDC discovery 字段 %q", k)
		if k == "token_endpoint_auth_methods_supported" {
			// 快照在该字段上追加了 private_key_jwt（按集合断言，顺序不敏感）。
			baseMethods, _ := v.([]any)
			gotMethods, _ := got.([]any)
			require.ElementsMatch(t, append(baseMethods, string(oidc.AuthMethodPrivateKeyJWT)), gotMethods,
				"token_endpoint_auth_methods_supported 只应追加 private_key_jwt")
			continue
		}
		require.Equal(t, v, got, "既有字段 %q 被改动", k)
	}
	require.Len(t, raw, len(baseMap)+1)
}

// TestLegacyOAuthASPathsAbsent 验证 V1 否定项：旧 /oauth-as 的 issuer/发现/JWKS/授权端点都不存在，
// 且平台两份元数据都不引用 /oauth-as。
func TestLegacyOAuthASPathsAbsent(t *testing.T) {
	env := newOIDCIssEnv(t)
	for _, host := range []string{issTestPlatformHost, issTestDomainHost} {
		for _, p := range legacyOAuthASPaths {
			w := env.get("http://" + host + p)
			require.Equal(t, http.StatusNotFound, w.Code, "%s GET %s 应 404（V2 已收回 /oauth-as 契约）", host, p)
		}
	}
	for _, path := range []string{"/oidc/.well-known/openid-configuration", issRFC8414Path} {
		w := env.get("http://" + issTestPlatformHost + path)
		require.Equal(t, http.StatusOK, w.Code)
		require.NotContains(t, strings.ToLower(w.Body.String()), "oauth-as", "%s 不得引用旧 /oauth-as 路径", path)
	}
}

// TestCustomDomainKeepsOwnOIDCDiscoveryAndNoPlatformMetadata 验证 V12 的元数据隔离（httptest 版）：
//   - 自定义域 Host 的 OIDC Discovery 仍按自身 issuer 生成全部端点；
//   - 不出现平台 issuer、不声明平台快照的 CIMD 能力（旧 provider discovery 原样保留）；
//   - 自定义域不提供 RFC 8414（404，是设计允许的平台专属新增路由）；
//   - 自定义域 /oidc/keys 仍可访问。
func TestCustomDomainKeepsOwnOIDCDiscoveryAndNoPlatformMetadata(t *testing.T) {
	env := newOIDCIssEnv(t)

	custom := env.get("http://" + issTestDomainHost + "/oidc/.well-known/openid-configuration")
	require.Equal(t, http.StatusOK, custom.Code, custom.Body.String())
	require.NotContains(t, custom.Body.String(), issTestPlatformIssuer, "自定义域 discovery 不得出现平台 issuer")

	raw, doc := decodeMetadata(t, custom.Body.Bytes())
	require.Equal(t, issTestDomainIssuer, doc.Issuer)
	require.Equal(t, issTestDomainIssuer+"/authorize", doc.AuthorizationEndpoint)
	require.Equal(t, issTestDomainIssuer+"/oauth/token", doc.TokenEndpoint)
	require.Equal(t, issTestDomainIssuer+"/oauth/introspect", doc.IntrospectionEndpoint)
	require.Equal(t, issTestDomainIssuer+"/userinfo", doc.UserinfoEndpoint)
	require.Equal(t, issTestDomainIssuer+"/revoke", doc.RevocationEndpoint)
	require.Equal(t, issTestDomainIssuer+"/end_session", doc.EndSessionEndpoint)
	require.Equal(t, issTestDomainIssuer+"/keys", doc.JwksURI)
	// RFC 9207 是 provider 级真实能力：自定义域旧 OIDC 响应也带 iss（见 T1 测试），如实声明 true。
	require.Equal(t, true, raw["authorization_response_iss_parameter_supported"])
	// 平台快照的 CIMD 声明不泄漏给自定义域旧 discovery（CIMD 尚未在自定义域兑现）。
	_, hasCIMD := raw["client_id_metadata_document_supported"]
	require.False(t, hasCIMD, "自定义域旧 OIDC discovery 不得复用平台快照的 CIMD 能力声明")

	// RFC 8414 只在平台 issuer 上提供；自定义域请求该路径必须 404（不得回落到平台 issuer）。
	customRFC := env.get("http://" + issTestDomainHost + issRFC8414Path)
	require.Equal(t, http.StatusNotFound, customRFC.Code, customRFC.Body.String())

	// 自定义域 JWKS 仍在其 issuer 下可访问。
	customKeys := env.get("http://" + issTestDomainHost + "/oidc/keys")
	require.Equal(t, http.StatusOK, customKeys.Code, customKeys.Body.String())

	// 自定义域 Host 不得访问平台专属的 /oauth-as（已在上一测试逐条覆盖，这里保留语义提示）。
	require.Equal(t, http.StatusNotFound, env.get("http://"+issTestDomainHost+"/oauth-as").Code)
}

// TestSharedJWKSIsPublicOnly 验证 V11 的密钥面：唯一 jwks_uri=/oidc/keys，返回公钥（含 kid），
// 不含私钥参数；kid 集合与 provider 发布的 key ring 一致（不另发第二套 JWKS）。
func TestSharedJWKSIsPublicOnly(t *testing.T) {
	env := newOIDCIssEnv(t)
	res := env.get("http://" + issTestPlatformHost + "/oidc/keys")
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())

	var jwks struct {
		Keys []map[string]any `json:"keys"`
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &jwks))
	require.NotEmpty(t, jwks.Keys)

	privateParams := []string{"d", "p", "q", "dp", "dq", "qi", "oth"}
	gotKIDs := map[string]bool{}
	for i, key := range jwks.Keys {
		kty, _ := key["kty"].(string)
		require.NotEmpty(t, kty, "JWKS key[%d] 缺 kty", i)
		kid, _ := key["kid"].(string)
		require.NotEmpty(t, kid, "JWKS key[%d] 缺 kid", i)
		gotKIDs[kid] = true
		for _, p := range privateParams {
			_, leaked := key[p]
			require.False(t, leaked, "JWKS key[%d] (kid=%s) 泄漏私钥参数 %s", i, kid, p)
		}
	}

	wantKIDs := map[string]bool{}
	for kid := range env.ctr.Provider().Storage.PublishedKeys() {
		wantKIDs[kid] = true
	}
	require.Equal(t, wantKIDs, gotKIDs, "JWKS kid 集合必须等于 provider 统一密钥环（不另发第二套）")
}

// TestSilentAuthPromptNoneErrorCarriesRequestIssuer 验证 T4 RFC 9207 R1：
// prompt=none 无会话由 SilentSSORequired 短路时，平台 Host 与自定义域 Host 的错误 302
// 都保留 error/state 并带各自请求 issuer 的 iss（不是只修 provider 的校验错误路径）。
func TestSilentAuthPromptNoneErrorCarriesRequestIssuer(t *testing.T) {
	env := newOIDCIssEnv(t)

	cases := []struct {
		name     string
		host     string
		issuer   string
		clientID string
		redirect string
		state    string
	}{
		{name: "platform issuer", host: issTestPlatformHost, issuer: issTestPlatformIssuer, clientID: issTestPlatformClient, redirect: issTestPlatformRedirect, state: "state-silent-platform"},
		{name: "custom domain issuer", host: issTestDomainHost, issuer: issTestDomainIssuer, clientID: issTestDomainClient, redirect: issTestDomainRedirect, state: "state-silent-domain"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := url.Values{
				"client_id":     {tc.clientID},
				"redirect_uri":  {tc.redirect},
				"response_type": {string(oidc.ResponseTypeCode)},
				"scope":         {oidc.ScopeOpenID},
				"state":         {tc.state},
				"prompt":        {oidc.PromptNone},
			}
			w := env.get("http://" + tc.host + "/oidc/authorize?" + q.Encode())
			require.Equal(t, http.StatusFound, w.Code, w.Body.String())
			loc, err := url.Parse(w.Header().Get("Location"))
			require.NoError(t, err)
			require.Equal(t, tc.redirect, loc.Scheme+"://"+loc.Host+loc.Path)
			got := loc.Query()
			require.Equal(t, "login_required", got.Get("error"))
			require.Equal(t, tc.state, got.Get("state"))
			require.Equal(t, tc.issuer, got.Get("iss"), "prompt=none 错误 302 必须带请求 issuer 的 iss")
		})
	}
}

// TestSilentAuthPromptNoneRedirectURIIsIsolatedByIssuer 验证 R1 相关隔离：prompt=none 的
// redirect_uri 校验必须按请求 issuer 匹配 client，不能把平台 client 的 redirect_uri 当作
// 自定义域 client 的回调（否则自定义域可借平台 client 重定向）。
func TestSilentAuthPromptNoneRedirectURIIsIsolatedByIssuer(t *testing.T) {
	env := newOIDCIssEnv(t)
	// 自定义域 Host，但使用只登记在平台 issuer 下的 client（iss_platform_client）。
	q := url.Values{
		"client_id":     {issTestPlatformClient},
		"redirect_uri":  {issTestPlatformRedirect},
		"response_type": {string(oidc.ResponseTypeCode)},
		"scope":         {oidc.ScopeOpenID},
		"state":         {"state-cross-issuer"},
		"prompt":        {oidc.PromptNone},
	}
	w := env.get("http://" + issTestDomainHost + "/oidc/authorize?" + q.Encode())
	require.Equal(t, http.StatusBadRequest, w.Code, "跨 issuer 的 client/redirect_uri 不得通过 prompt=none 校验并跳转")
	require.Empty(t, w.Header().Get("Location"))
}

// TestIssuerProfileRoutesHook 验证给 T13 留的资源 profile 接入点契约：
//   - 平台 issuer 请求在进入旧 OIDC handler 之前命中 ProfileRoutes（返回 true 即接管，含拒绝）；
//   - 自定义域 Host 永不进入资源 profile（即使带 resource）；
//   - client_credentials 固定走既有服务账号处理器，不经过资源 profile token hook。
func TestIssuerProfileRoutesHook(t *testing.T) {
	var calls []string
	record := func(name string) ProfileRouteHandler {
		return func(ctx *gin.Context) bool {
			calls = append(calls, name)
			ctx.Status(http.StatusTeapot)
			return true
		}
	}
	env := newOIDCIssEnvWithOptions(t, IssuerOptions{ProfileRoutes: ProfileRoutes{
		Authorize:  record("authorize"),
		Token:      record("token"),
		Revoke:     record("revoke"),
		Introspect: record("introspect"),
	}})

	do := func(method, rawURL string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req := httptest.NewRequest(method, rawURL, body)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		env.engine.ServeHTTP(w, req)
		return w
	}

	platformBase := "http://" + issTestPlatformHost
	domainBase := "http://" + issTestDomainHost
	authorizeQuery := url.Values{
		"client_id":     {issTestPlatformClient},
		"redirect_uri":  {issTestPlatformRedirect},
		"response_type": {string(oidc.ResponseTypeCode)},
		"scope":         {oidc.ScopeOpenID},
		"state":         {"state-hook"},
	}
	authorizeURL := platformBase + "/oidc/authorize?" + authorizeQuery.Encode()
	tokenForm := url.Values{"grant_type": {"authorization_code"}, "code": {"not-a-real-code"}}
	emptyForm := url.Values{}

	// 平台 issuer：四个端点都先经过资源 profile 接入点（这里 hook 直接接管返回 418）。
	for _, tc := range []struct {
		name   string
		method string
		url    string
		form   url.Values
	}{
		{"authorize", http.MethodGet, authorizeURL, nil},
		{"token", http.MethodPost, platformBase + "/oidc/oauth/token", tokenForm},
		{"revoke", http.MethodPost, platformBase + "/oidc/revoke", emptyForm},
		{"introspect", http.MethodPost, platformBase + "/oidc/oauth/introspect", emptyForm},
	} {
		calls = nil
		w := do(tc.method, tc.url, tc.form)
		require.Equal(t, http.StatusTeapot, w.Code, "%s: 资源 profile hook 应先于旧 OIDC 接管", tc.name)
		require.Equal(t, []string{tc.name}, calls, "%s: 对应 ProfileRoutes hook 应被调用", tc.name)
	}

	// 先路由、再验证：平台 issuer 的 resource profile authorize 即使在 prompt=none 下也先命中 hook，
	// 不会被旧 OIDC 的 SilentSSORequired 短路抢走。
	calls = nil
	w := do(http.MethodGet, platformBase+"/oidc/authorize?"+url.Values{
		"client_id":     {issTestPlatformClient},
		"redirect_uri":  {issTestPlatformRedirect},
		"response_type": {string(oidc.ResponseTypeCode)},
		"scope":         {oidc.ScopeOpenID},
		"state":         {"state-hook-prompt-none"},
		"prompt":        {oidc.PromptNone},
		"resource":      {"https://api.example.com/mcp"},
	}.Encode(), nil)
	require.Equal(t, http.StatusTeapot, w.Code, "resource profile authorize 应先于 OIDCSilentAuth 命中 hook")
	require.Equal(t, []string{"authorize"}, calls)

	// 自定义域 Host：命令带 resource 也不得进入资源 profile hook。
	domainAuthorize := domainBase + "/oidc/authorize?" + url.Values{
		"client_id":     {issTestDomainClient},
		"redirect_uri":  {issTestDomainRedirect},
		"response_type": {string(oidc.ResponseTypeCode)},
		"scope":         {oidc.ScopeOpenID},
		"state":         {"state-domain-hook"},
		"resource":      {"https://api.example.com/mcp"},
	}.Encode()
	calls = nil
	w = do(http.MethodGet, domainAuthorize, nil)
	require.NotEqual(t, http.StatusTeapot, w.Code, "自定义域 Host 不得进入资源 profile hook")
	require.NotEmpty(t, w.Header().Get("Location"), "自定义域请求应继续走旧 OIDC authorize（跳登录）")
	require.Empty(t, calls, "自定义域 Host 不得触发任何资源 profile hook")

	calls = nil
	w = do(http.MethodPost, domainBase+"/oidc/oauth/token", tokenForm)
	require.NotEqual(t, http.StatusTeapot, w.Code)
	require.Empty(t, calls, "自定义域 Host 不得触发资源 profile token hook")

	// client_credentials 固定走既有服务账号处理器，不经过资源 profile token hook。
	calls = nil
	w = do(http.MethodPost, platformBase+"/oidc/oauth/token", url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"sa_not_exist"},
		"client_secret": {"whatever"},
	})
	require.NotEqual(t, http.StatusTeapot, w.Code)
	require.Empty(t, calls, "client_credentials 不得进入资源 profile token hook")
	require.Equal(t, calls, []string(nil))
}

// TestIssuerProfileRoutesHookFallsBackToOldOIDC 验证 hook 返回 false（不是资源 profile 请求）时，
// 既有 OIDC 链路与 prompt=none iss 行为保持原样（不得因接入点存在而改变旧 OIDC）。
func TestIssuerProfileRoutesHookFallsBackToOldOIDC(t *testing.T) {
	calls := 0
	notHandled := func(ctx *gin.Context) bool {
		calls++
		return false
	}
	env := newOIDCIssEnvWithOptions(t, IssuerOptions{ProfileRoutes: ProfileRoutes{
		Authorize: notHandled, Token: notHandled, Revoke: notHandled, Introspect: notHandled,
	}})

	q := url.Values{
		"client_id":     {issTestPlatformClient},
		"redirect_uri":  {issTestPlatformRedirect},
		"response_type": {string(oidc.ResponseTypeCode)},
		"scope":         {oidc.ScopeOpenID},
		"state":         {"state-fallback"},
	}
	w := env.get("http://" + issTestPlatformHost + "/oidc/authorize?" + q.Encode())
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	require.Contains(t, w.Header().Get("Location"), "/oidc/sso-login?authRequestID=", "hook 未接管时应继续旧 OIDC authorize 登录跳转")
	require.Equal(t, 1, calls)

	// prompt=none 无会话：hook 未接管 → 既有 SilentSSORequired 短路并带 iss（R1）。
	q.Set("prompt", oidc.PromptNone)
	q.Set("state", "state-fallback-prompt-none")
	w = env.get("http://" + issTestPlatformHost + "/oidc/authorize?" + q.Encode())
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "login_required", loc.Query().Get("error"))
	require.Equal(t, issTestPlatformIssuer, loc.Query().Get("iss"))
	require.Equal(t, 2, calls)
}

// --- 内嵌挂载前缀（issuer 带 path，如 /iam/oidc） ---

const (
	embeddedPlatformHost   = "embedded.platform.test"
	embeddedPlatformIssuer = "https://embedded.platform.test/iam/oidc"
	embeddedRFC8414Path    = "/.well-known/oauth-authorization-server/iam/oidc"
)

// newEmbeddedOIDCIssEnv 构造挂载在 /iam 下的真实 provider + InitOIDC 环境，
// 用于验证 RFC 8414 路由按 RFC 8414 §3 挂在域名根（而不是 /iam/.well-known/...）。
func newEmbeddedOIDCIssEnv(t *testing.T) *oidcIssEnv {
	t.Helper()

	oldConf := appconfig.Conf
	t.Cleanup(func() { appconfig.Conf = oldConf })

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	appconfig.Conf = &pkgconfig.Config{
		Server: pkgconfig.Server{Env: "dev"},
		OIDC: pkgconfig.OIDC{
			Issuer:        embeddedPlatformIssuer,
			AllowInsecure: true,
			Keys:          []pkgconfig.SigningKeyConfig{{PrivateKeyPEM: string(keyPEM), Active: true}},
		},
	}

	db := testutil.SetupSQLite(t, &model.ApplicationClientEntity{})
	dbGetter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }

	oldRedis := dbclient.RedisCli
	mr := miniredis.RunT(t)
	cli := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	dbclient.RedisCli = cli
	t.Cleanup(func() {
		dbclient.RedisCli = oldRedis
		_ = cli.Close()
	})

	ctr, stop := ctroidc.NewOIDCCtr(dbGetter)
	t.Cleanup(stop)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(ctx *gin.Context) {
		if ctx.Request.Host == embeddedPlatformHost {
			ctx.Request = ctx.Request.WithContext(oidcctx.WithIssuer(ctx.Request.Context(), embeddedPlatformIssuer))
		}
		ctx.Next()
	})
	// 模拟内嵌形态：app.Mount(engine.Group("/iam")) 把协议路由挂在 /iam 前缀下。
	InitOIDC(engine.Group("/iam"), ctr)

	return &oidcIssEnv{t: t, db: db, engine: engine, ctr: ctr}
}

func TestEmbeddedIssuerRFC8414StaysAtWellKnownRoot(t *testing.T) {
	env := newEmbeddedOIDCIssEnv(t)

	oidcRes := env.get("http://" + embeddedPlatformHost + "/iam/oidc/.well-known/openid-configuration")
	require.Equal(t, http.StatusOK, oidcRes.Code, oidcRes.Body.String())
	rfcRes := env.get("http://" + embeddedPlatformHost + embeddedRFC8414Path)
	require.Equal(t, http.StatusOK, rfcRes.Code, rfcRes.Body.String())
	require.Equal(t, oidcRes.Body.String(), rfcRes.Body.String())

	var doc oidc.DiscoveryConfiguration
	require.NoError(t, json.Unmarshal(rfcRes.Body.Bytes(), &doc))
	require.Equal(t, embeddedPlatformIssuer, doc.Issuer)
	require.Equal(t, embeddedPlatformIssuer+"/authorize", doc.AuthorizationEndpoint)
	require.Equal(t, embeddedPlatformIssuer+"/oauth/token", doc.TokenEndpoint)
	require.Equal(t, embeddedPlatformIssuer+"/keys", doc.JwksURI)
	require.True(t, doc.AuthorizationResponseIssParameterSupported)
	require.True(t, doc.ClientIDMetadataDocumentSupported)

	// 不能错挂在 /iam 前缀下。
	wrong := env.get("http://" + embeddedPlatformHost + "/iam/.well-known/oauth-authorization-server/oidc")
	require.Equal(t, http.StatusNotFound, wrong.Code, "RFC 8414 不得挂在挂载前缀 /iam 下")
}

func TestRelativeGroupPath(t *testing.T) {
	cases := []struct {
		base, abs, want string
	}{
		{base: "/", abs: "/.well-known/oauth-authorization-server/oidc", want: "/.well-known/oauth-authorization-server/oidc"},
		{base: "", abs: "/x", want: "/x"},
		{base: "/iam", abs: "/.well-known/oauth-authorization-server/iam/oidc", want: "../.well-known/oauth-authorization-server/iam/oidc"},
		{base: "/a/b", abs: "/x/y", want: "../../x/y"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, relativeGroupPath(tc.base, tc.abs), "base=%q abs=%q", tc.base, tc.abs)
	}
}
