package appassembly

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp/tenantdirectory"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp/tenantmcpadmin"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp/tenantoauthgov"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"
)

// TestMountMCP_E2ThreeResources 验证 T10 的 E2 路由接入：三个 resource 都挂在同一个 /mcp/v1
// 机制上（per-tool required scope 来自 Tool.Scopes），无 token 均 401，缺 scope 均 403。
func TestMountMCP_E2ThreeResources(t *testing.T) {
	app := newMCPMountTestApp(t)
	// E2 两个新 resource 的候选 audience（按 path 精确匹配的 iam_api_resource 行）。
	resourceDao := dao.NewAPIResourceDao(dao.WithDBGetter(app.dbGetter))
	for _, aud := range []string{
		"https://mcp-a.example.test/mcp/v1/tenant-oauth-governance",
		"https://mcp-a.example.test/mcp/v1/tenant-mcp-resource-admin",
	} {
		if err := resourceDao.Insert(context.Background(), &model.APIResourceEntity{
			Audience: aud, Name: aud, ResourceKind: model.APIResourceKindMCP,
		}); err != nil {
			t.Fatalf("seed api resource %q: %v", aud, err)
		}
	}
	resources := []mcp.Resource{
		{Name: tenantdirectory.ResourceName, Tools: tenantdirectory.Tools()},
		{Name: tenantoauthgov.ResourceName, Tools: tenantoauthgov.Tools(app.dbGetter)},
		{Name: tenantmcpadmin.ResourceName, Tools: tenantmcpadmin.Tools(app.dbGetter)},
	}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	if err := app.MountMCP(engine, resources...); err != nil {
		t.Fatalf("MountMCP 3 resources: %v", err)
	}

	paths := map[string]bool{}
	for _, r := range engine.Routes() {
		if strings.HasPrefix(r.Path, "/mcp/v1/") {
			paths[r.Path] = true
		}
	}
	wantPaths := []string{
		"/mcp/v1/tenant-directory",
		"/mcp/v1/tenant-oauth-governance",
		"/mcp/v1/tenant-mcp-resource-admin",
	}
	if len(paths) != len(wantPaths) {
		t.Fatalf("mcp paths=%v want %v", paths, wantPaths)
	}
	for _, p := range wantPaths {
		if !paths[p] {
			t.Fatalf("missing route %s (have %v)", p, paths)
		}
	}

	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	for _, p := range wantPaths {
		// 无 token → 401（三 resource 都走同一 ResourceVerifier 入口）。
		req := httptest.NewRequest(http.MethodPost, p, strings.NewReader(initBody))
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s no token status=%d want 401: %s", p, w.Code, w.Body.String())
		}
		if !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer ") {
			t.Fatalf("%s missing WWW-Authenticate: %q", p, w.Header().Get("WWW-Authenticate"))
		}
		// 有 token → initialize 200（说明该 path 能查到候选 audience 并验签）。
		req = httptest.NewRequest(http.MethodPost, p, strings.NewReader(initBody))
		req.Header.Set("Authorization", "Bearer valid")
		w = httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "protocolVersion") {
			t.Fatalf("%s valid token initialize=%d %s", p, w.Code, w.Body.String())
		}
	}

	// per-tool required scope：oauth_grants.list 需要 oauth_grants:read；缺 → 403 insufficient_scope。
	callBody := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"oauth_grants.list"}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp/v1/tenant-oauth-governance", strings.NewReader(callBody))
	req.Header.Set("Authorization", "Bearer noscope")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "insufficient_scope") {
		t.Fatalf("oauth_grants.list noscope = %d %s, want 403 insufficient_scope", w.Code, w.Body.String())
	}
	if ch := w.Header().Get("WWW-Authenticate"); !strings.Contains(ch, `scope="oauth_grants:read"`) {
		t.Fatalf("oauth_grants.list WWW-Authenticate=%q want scope=oauth_grants:read", ch)
	}

	// mcp_resources.update_scope 需要 mcp_resources:manage；缺 → 403 且 scope 带 tool 的 required scope。
	callBody = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mcp_resources.update_scope"}}`
	req = httptest.NewRequest(http.MethodPost, "/mcp/v1/tenant-mcp-resource-admin", strings.NewReader(callBody))
	req.Header.Set("Authorization", "Bearer noscope")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "insufficient_scope") {
		t.Fatalf("mcp_resources.update_scope noscope = %d %s, want 403 insufficient_scope", w.Code, w.Body.String())
	}
	if ch := w.Header().Get("WWW-Authenticate"); !strings.Contains(ch, `scope="mcp_resources:manage"`) {
		t.Fatalf("mcp_resources.update_scope WWW-Authenticate=%q want scope=mcp_resources:manage", ch)
	}
}
