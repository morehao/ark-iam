package mcpverify

// 元数据 / 路径黑盒断言（V1、V11、V12、V14 的元数据部分）。
//
// 设计基线（V2 单 issuer）：
//   - 平台 issuer 只有既有 /oidc 一个：OIDC Discovery 与 RFC 8414 两份元数据必须由同一快照生成；
//   - 两份文档的 issuer 精确等于平台 issuer，authorization_endpoint / token_endpoint / jwks_uri 等
//     指向同一组门面端点；不得出现 /oauth-as；
//   - issuer 级能力（authorization_response_iss_parameter_supported / client_id_metadata_document_supported）
//     声明为 true 就必须两个 profile 都兑现（V11）；
//   - 自定义域 Host 仍解析为原 issuer，不出现平台 issuer，也不路由资源 profile（V12）。
//
// 这些用例不依赖未实现生产代码即可编译；连到实现前基线时应失败（RFC 8414 404、能力字段缺失等），
// 即「失败优先」。未设置 MCP_VERIFY_BASE_URL 时 skip（不算通过证据，见 README）。

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const envResourceKID = "MCP_VERIFY_RESOURCE_KID"

// 平台 issuer 的稳定端点契约（V2「稳定协议契约」表）。
// 全部以 issuer 为前缀：{issuer}/authorize、{issuer}/oauth/token、{issuer}/keys ……
var canonicalEndpointSuffixes = map[string]string{
	"authorization_endpoint": "/authorize",
	"token_endpoint":         "/oauth/token",
	"jwks_uri":               "/keys",
	"revocation_endpoint":    "/revoke",
	"introspection_endpoint": "/oauth/introspect",
	"userinfo_endpoint":      "/userinfo",
	"end_session_endpoint":   "/end_session",
}

// legacyOAuthASPaths 是 V1 曾规划、V2 明确不再实现的旧 /oauth-as 公开契约。
// 它们必须不存在（404）；不能留下可被发现的第二 issuer 入口。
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

// TestV1_PlatformIssuerDiscoveryAndCanonicalEndpoints 覆盖 V1：
// 两份元数据的 issuer 必须是同一个既有平台 issuer，且端点指向同一组 /oidc 门面路径。
func TestV1_PlatformIssuerDiscoveryAndCanonicalEndpoints(t *testing.T) {
	h := newHarness(t)
	oidcDoc := h.getJSONDoc(h.oidcDiscoveryURL(), "OIDC Discovery")
	rfcDoc := h.getJSONDoc(h.rfc8414URL(), "RFC 8414 元数据")

	for name, doc := range map[string]discoveryDoc{
		"OIDC Discovery": oidcDoc,
		"RFC 8414 元数据":   rfcDoc,
	} {
		if got := doc.str("issuer"); got != h.issuer {
			t.Errorf("%s issuer = %q，期望平台 issuer %q（MCP 只复用既有平台 /oidc issuer）", name, got, h.issuer)
		}
		for field, suffix := range canonicalEndpointSuffixes {
			want := h.issuer + suffix
			if got := doc.str(field); got != want {
				t.Errorf("%s %s = %q，期望 %q（不得另造 /oauth-as 端点或第二套发现端点）", name, field, got, want)
			}
		}
	}

	// 两份文档的端点字段必须逐字一致（同一快照；一个 issuer 描述，两个发现路径）。
	for field := range canonicalEndpointSuffixes {
		if a, b := oidcDoc.str(field), rfcDoc.str(field); a != b {
			t.Errorf("%s 在两份元数据不一致：OIDC=%q RFC8414=%q", field, a, b)
		}
	}
}

// TestV1_NoLegacyOAuthASPaths 覆盖 V1 否定项：
// 公开的 /oauth-as issuer / 发现 / JWKS / 授权端点都必须不存在，且平台元数据不引用它。
func TestV1_NoLegacyOAuthASPaths(t *testing.T) {
	h := newHarness(t)

	for _, p := range legacyOAuthASPaths {
		res := h.get(h.origin(p))
		if res.status != http.StatusNotFound {
			t.Errorf("旧 /oauth-as 路径仍可访问：GET %s → %d（期望 404；V2 已收回 /oauth-as 契约）: %s", p, res.status, res.summary())
		}
	}

	for name, rawURL := range map[string]string{
		"OIDC Discovery": h.oidcDiscoveryURL(),
		"RFC 8414 元数据":   h.rfc8414URL(),
	} {
		doc := h.getJSONDoc(rawURL, name)
		if hasValueContaining(doc.raw, "oauth-as") {
			t.Errorf("%s 仍引用旧 /oauth-as 路径：%v", name, doc.raw)
		}
	}
}

// TestV11_MetadataDocumentsAreOneSnapshot 覆盖 V11/V1：
// 「由同一个 issuer 描述生成两份文档」——任何字段不一致都意味着两套发现可能把客户端导向不同端点。
func TestV11_MetadataDocumentsAreOneSnapshot(t *testing.T) {
	h := newHarness(t)
	oidcDoc := h.getJSONDoc(h.oidcDiscoveryURL(), "OIDC Discovery")
	rfcDoc := h.getJSONDoc(h.rfc8414URL(), "RFC 8414 元数据")

	if len(oidcDoc.raw) == 0 || len(rfcDoc.raw) == 0 {
		t.Fatalf("元数据为空：oidc=%d 字段，rfc8414=%d 字段", len(oidcDoc.raw), len(rfcDoc.raw))
	}
	diffs := diffJSON(oidcDoc.raw, rfcDoc.raw)
	if len(diffs) > 0 {
		t.Errorf("两份 discovery 不是同一快照（%d 处差异）；RFC 8414 与 OIDC Discovery 必须一致：\n  - %s",
			len(diffs), strings.Join(diffs, "\n  - "))
	}
}

// TestV11_IssuerLevelCapabilitiesDeclared 覆盖 V11/V14：
// 声明的 issuer 级能力为 true：RFC 9207 iss 参数 + CIMD（URL client_id）。
// 声明为 true 后两个 profile 都必须兑现（旧 OIDC 由 v3.56.0 原生支持，资源 profile 共用声明）。
func TestV11_IssuerLevelCapabilitiesDeclared(t *testing.T) {
	h := newHarness(t)

	for name, url := range map[string]string{
		"OIDC Discovery": h.oidcDiscoveryURL(),
		"RFC 8414 元数据":   h.rfc8414URL(),
	} {
		doc := h.getJSONDoc(url, name)

		iss, present := doc.boolField("authorization_response_iss_parameter_supported")
		if !present {
			t.Errorf("%s 缺少 authorization_response_iss_parameter_supported（V14 要求启用 RFC 9207 并如实声明）", name)
		} else if !iss {
			t.Errorf("%s authorization_response_iss_parameter_supported = false，期望 true（V11/V14）", name)
		}

		cimd, present := doc.boolField("client_id_metadata_document_supported")
		if !present {
			t.Errorf("%s 缺少 client_id_metadata_document_supported（V11/CIMD：issuer 级共享解析，须两份元数据都声明）", name)
		} else if !cimd {
			t.Errorf("%s client_id_metadata_document_supported = false，期望 true（V11/V6）", name)
		}

		requireContains(t, name+" code_challenge_methods_supported", doc.stringList("code_challenge_methods_supported"), "S256")
	}
}

// TestV11_UnionEnumerationsPreserved 覆盖 V11 的「枚举字段取并集，不能删旧能力」：
// 平台 issuer 的发现元数据必须继续包含旧 OIDC 已经支持的 implicit/hybrid、refresh、服务账号等，
// 不能因为资源 profile 不适用就把它们从共享端点元数据里删掉。
func TestV11_UnionEnumerationsPreserved(t *testing.T) {
	h := newHarness(t)

	for name, url := range map[string]string{
		"OIDC Discovery": h.oidcDiscoveryURL(),
		"RFC 8414 元数据":   h.rfc8414URL(),
	} {
		doc := h.getJSONDoc(url, name)

		requireContains(t, name+" grant_types_supported", doc.stringList("grant_types_supported"),
			"authorization_code", "implicit", "refresh_token", "client_credentials")
		requireContains(t, name+" response_types_supported", doc.stringList("response_types_supported"),
			"code", "id_token", "id_token token")
		requireContains(t, name+" token_endpoint_auth_methods_supported", doc.stringList("token_endpoint_auth_methods_supported"),
			"none", "client_secret_basic", "client_secret_post")
		requireContains(t, name+" scopes_supported", doc.stringList("scopes_supported"),
			"openid", "profile", "email", "offline_access")
		requireContains(t, name+" id_token_signing_alg_values_supported", doc.stringList("id_token_signing_alg_values_supported"),
			"RS256")
		requireContains(t, name+" subject_types_supported", doc.stringList("subject_types_supported"), "public")
	}
}

// TestV11_SharedJWKSIsPublicOnly 覆盖 V11/密钥：
// 一个 issuer、一个 jwks_uri（/oidc/keys）；JWKS 只发公钥，资源 profile 若使用独立用途 key
// 也必须发布在同一 JWKS（可用 MCP_VERIFY_RESOURCE_KID 指定期望出现的 kid）。
func TestV11_SharedJWKSIsPublicOnly(t *testing.T) {
	h := newHarness(t)
	oidcDoc := h.getJSONDoc(h.oidcDiscoveryURL(), "OIDC Discovery")
	rfcDoc := h.getJSONDoc(h.rfc8414URL(), "RFC 8414 元数据")

	jwksURI := oidcDoc.str("jwks_uri")
	if jwksURI != h.issuer+"/keys" {
		t.Fatalf("jwks_uri = %q，期望 %q（唯一 JWKS，不另发布 /oauth-as/jwks）", jwksURI, h.issuer+"/keys")
	}
	if rfc := rfcDoc.str("jwks_uri"); rfc != jwksURI {
		t.Fatalf("RFC 8414 jwks_uri = %q 与 OIDC Discovery %q 不一致", rfc, jwksURI)
	}

	res := h.get(h.protocol("/keys"))
	if res.status != http.StatusOK {
		t.Fatalf("GET /oidc/keys 期望 200，实际 %d：%s", res.status, res.summary())
	}
	var jwks struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(res.body, &jwks); err != nil {
		t.Fatalf("JWKS 不是合法 JSON：%v; body=%s", err, truncate(string(res.body), 300))
	}
	if len(jwks.Keys) == 0 {
		t.Fatalf("JWKS keys 为空：%s", truncate(string(res.body), 300))
	}

	privateParams := []string{"d", "p", "q", "dp", "dq", "qi", "oth"}
	kids := map[string]bool{}
	for i, key := range jwks.Keys {
		if s, _ := key["kty"].(string); s == "" {
			t.Errorf("JWKS key[%d] 缺少 kty：%v", i, key)
		}
		kid, _ := key["kid"].(string)
		if kid == "" {
			t.Errorf("JWKS key[%d] 缺少 kid：%v", i, key)
		}
		kids[kid] = true
		for _, p := range privateParams {
			if _, leaked := key[p]; leaked {
				t.Errorf("JWKS key[%d] (kid=%q) 泄漏私钥参数 %q（JWKS 只发公钥）", i, kid, p)
			}
		}
	}
	if wantKID := envTrim(envResourceKID); wantKID != "" && !kids[wantKID] {
		t.Errorf("JWKS 中未找到资源 profile 的 kid %q（资源签名 key 必须与旧 OIDC key 发布在同一个 JWKS）；现有 kid=%v", wantKID, kids)
	}
}

// TestV12_CustomHostIsolation 覆盖 V12（自定义域 Host 隔离，元数据/路由层）：
//   - Host 仍解析为自定义域自己的 issuer（不是平台 issuer）；
//   - 发现端点和 JWKS 都落在该自定义 issuer 下，不泄漏平台 issuer；
//   - /oauth-as 同样不存在；
//   - /oauth/resource/consent 不在自定义域上提供（资源 profile 仅平台 issuer，D-11R）。
//
// 需要双 Host 部署（例如 e2e/dualhost/run.sh 的隔离栈）：
//
//	MCP_VERIFY_BASE_URL / MCP_VERIFY_ISSUER 指平台入口；
//	MCP_VERIFY_CUSTOM_ADDR 指本机可达的 D 专用实例传输地址；
//	MCP_VERIFY_CUSTOM_HOST 是 Host 头（如 login.acme.test:8201）；
//	MCP_VERIFY_CUSTOM_ISSUER 可选（不设时由 scheme://host/oidc 推导）。
func TestV12_CustomHostIsolation(t *testing.T) {
	platform := newHarness(t)
	custom := newCustomHostHarness(t)
	if custom.issuer == platform.issuer {
		t.Fatalf("测试配置错误：自定义域 issuer %q 与平台 issuer 相同", custom.issuer)
	}

	doc := custom.getJSONDoc(custom.oidcDiscoveryURL(), "自定义域 OIDC Discovery")

	if got := doc.str("issuer"); got == platform.issuer {
		t.Errorf("自定义域 Host 的 discovery issuer = %q（平台 issuer）——Host 解析被绕过，必须仍按 Host 解析为自定义 issuer", got)
	}
	if got := doc.str("issuer"); got != custom.issuer {
		t.Errorf("自定义域 issuer = %q，期望 %q", got, custom.issuer)
	}
	for field, suffix := range canonicalEndpointSuffixes {
		want := custom.issuer + suffix
		if got := doc.str(field); got != want {
			t.Errorf("自定义域 %s = %q，期望 %q（自定义域发现仍按自己的 issuer 生成）", field, got, want)
		}
	}
	if hasValueContaining(doc.raw, platform.issuer) {
		t.Errorf("自定义域 discovery 中出现平台 issuer %q（不得跨 issuer 泄漏资源 profile 能力）", platform.issuer)
	}

	// 自定义域 JWKS 仍在其 issuer 下可访问。
	keysRes := custom.get(custom.protocol("/keys"))
	if keysRes.status != http.StatusOK {
		t.Errorf("自定义域 GET /oidc/keys 期望 200，实际 %d：%s", keysRes.status, keysRes.summary())
	}

	// RFC 8414 是平台 issuer 的新增路由；自定义域是否提供由实现决定（设计只说「继续由各自的 Host
	// 解析生成元数据，不加入资源 profile 能力」）。若提供，必须仍是自定义 issuer，不能是平台 issuer。
	rfcRes := custom.get(custom.rfc8414URL())
	switch rfcRes.status {
	case http.StatusNotFound:
		t.Logf("自定义域未提供 RFC 8414 元数据（按设计可接受，平台侧才强制两份 discovery 一致）")
	case http.StatusOK:
		rfcDoc := discoveryDoc{raw: decodeJSONObject(t, rfcRes.body, "自定义域 RFC 8414 元数据")}
		if got := rfcDoc.str("issuer"); got != custom.issuer {
			t.Errorf("自定义域 RFC 8414 issuer = %q，期望 %q（不得回落到平台 issuer）", got, custom.issuer)
		}
		if hasValueContaining(rfcDoc.raw, platform.issuer) {
			t.Errorf("自定义域 RFC 8414 元数据出现平台 issuer %q", platform.issuer)
		}
	default:
		t.Errorf("自定义域 GET %s 期望 200 或 404，实际 %d：%s", custom.rfc8414URL(), rfcRes.status, rfcRes.summary())
	}

	// 旧 /oauth-as 在自定义域上同样不得存在。
	for _, p := range legacyOAuthASPaths {
		res := custom.get(custom.origin(p))
		if res.status != http.StatusNotFound {
			t.Errorf("自定义域仍可访问旧 /oauth-as 路径：GET %s → %d（期望 404）", p, res.status)
		}
	}

	// D-11R：资源 profile 只挂平台 issuer；自定义域不得提供资源同意入口。
	// 精确错误码未在设计中固定（404/403/400 或跳登录均可），但绝不能被当作正常同意页渲染。
	consent := custom.get(custom.origin("/oauth/resource/consent"))
	if consent.status >= 200 && consent.status < 300 {
		t.Errorf("自定义域 GET /oauth/resource/consent 返回 %d（2xx）——资源同意入口不应在自定义域 issuer 上提供（V12/D-11R）", consent.status)
	}
	if consent.status >= 500 {
		t.Errorf("自定义域 GET /oauth/resource/consent 返回 5xx（%d）", consent.status)
	}
	t.Logf("自定义域 /oauth/resource/consent 状态 = %d（应非 2xx/5xx）", consent.status)

	// 注：「自定义域 Host 带 resource 参数不进入平台资源 profile、不签 MCP 资源 token」需要
	// 资源 profile 客户端/资源夹具与完整授权流程，T16 在带夹具的部署上补（矩阵 V12 第 2 条）。
}
