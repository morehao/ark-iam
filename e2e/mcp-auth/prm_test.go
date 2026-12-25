package mcpverify

// RFC 9728 受保护资源元数据（PRM）黑盒断言。
//
// 内置 /mcp/v1 三个 resource 既发布 PRM，也在 401/403 的 WWW-Authenticate 里带
// resource_metadata，让 MCP 客户端从 401 自动发现平台 issuer（PRM → AS metadata）。

import (
	"net/http"
	"strings"
	"testing"
)

const prmPathTenantDirectory = "/.well-known/oauth-protected-resource/mcp/v1/tenant-directory"

// TestT18_ProtectedResourceMetadata 验证内置 tenant-directory 资源的 PRM：
//   - GET 路径符合 RFC 9728 的 path 追加规则；
//   - resource = 该资源的 canonical audience（iam_api_resource.audience）；
//   - authorization_servers = [平台 issuer]；
//   - scopes_supported = 该资源启用的 scope 目录；
//   - 未携带 token 的 401 带 resource_metadata 参数且指向可 GET 的同一文档。
func TestT18_ProtectedResourceMetadata(t *testing.T) {
	t18RequireFlow(t)
	h := newHarness(t)
	f := t18LoadFixture(t)

	prmURL := h.origin(prmPathTenantDirectory)
	doc := h.getJSONDoc(prmURL, "RFC 9728 受保护资源元数据")

	if got := doc.str("resource"); got != f.resource {
		t.Errorf("PRM resource = %q，期望资源 audience %q", got, f.resource)
	}
	authServers := doc.stringList("authorization_servers")
	if len(authServers) != 1 || authServers[0] != h.issuer {
		t.Errorf("PRM authorization_servers = %v，期望唯一平台 issuer [%s]", authServers, h.issuer)
	}
	requireContains(t, "PRM scopes_supported", doc.stringList("scopes_supported"),
		f.scopeMembers, f.scopeDepartments, f.scopeRoles)
	requireContains(t, "PRM bearer_methods_supported", doc.stringList("bearer_methods_supported"), "header")

	res := t18RPC(t, h, "", "initialize", map[string]any{})
	if res.status != http.StatusUnauthorized {
		t.Fatalf("无 token initialize 期望 401，实际 %d：%s", res.status, truncate(string(res.raw), 300))
	}
	challenge := res.header.Get("WWW-Authenticate")
	wantParam := `resource_metadata="` + prmURL + `"`
	if !strings.Contains(challenge, wantParam) {
		t.Errorf("401 WWW-Authenticate = %q，缺 %s", challenge, wantParam)
	}
	if got := h.getJSONDoc(prmURL, "challenge 指向的 PRM"); got.str("resource") != f.resource {
		t.Errorf("challenge resource_metadata 指向的 PRM resource=%q，期望 %q", got.str("resource"), f.resource)
	}

	// 不存在的 resource path 不应由通配路由接住。
	unknown := h.get(h.origin("/.well-known/oauth-protected-resource/mcp/v1/no-such-resource"))
	if unknown.status != http.StatusNotFound {
		t.Errorf("未知 resource 的 PRM 期望 404，实际 %d：%s", unknown.status, truncate(string(unknown.body), 200))
	}
}

// TestT19_ProtectedResourceMetadataE2 验证另外两个内置 resource 的 PRM：
// 三个 `/mcp/v1` 端点统一发布自己的 resource/scopes，而不是只给 tenant-directory 特判。
func TestT19_ProtectedResourceMetadataE2(t *testing.T) {
	t19RequireFlow(t)
	h := newHarness(t)
	f := t19LoadFixture(t)

	for _, tc := range []struct {
		name     string
		path     string
		audience string
		scopes   []string
	}{
		{
			name:     "tenant-oauth-governance",
			path:     t19PathGovernance,
			audience: f.govAudience,
			scopes:   []string{t19ScopeGrantsRead, t19ScopeGrantsRevoke},
		},
		{
			name:     "tenant-mcp-resource-admin",
			path:     t19PathResourceAdmin,
			audience: f.adminAudience,
			scopes:   []string{t19ScopeResourcesRead, t19ScopeResourcesManage},
		},
	} {
		prmURL := h.origin("/.well-known/oauth-protected-resource" + tc.path)
		doc := h.getJSONDoc(prmURL, "RFC 9728 PRM "+tc.name)
		if got := doc.str("resource"); got != tc.audience {
			t.Errorf("%s PRM resource=%q，期望 %q", tc.name, got, tc.audience)
		}
		authServers := doc.stringList("authorization_servers")
		if len(authServers) != 1 || authServers[0] != h.issuer {
			t.Errorf("%s PRM authorization_servers=%v，期望唯一平台 issuer [%s]", tc.name, authServers, h.issuer)
		}
		requireContains(t, tc.name+" PRM scopes_supported", doc.stringList("scopes_supported"), tc.scopes...)
	}
}
