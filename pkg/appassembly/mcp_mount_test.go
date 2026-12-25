package appassembly

import (
	"context"
	"crypto/rsa"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	dbgormsqlite "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// mcpStubVerifier 是 MountMCP 测试用的 contract.Verifier 替身：按 token 字面值行为。
type mcpStubVerifier struct{ requiredScopes []string }

func (v *mcpStubVerifier) Verify(_ context.Context, raw string) (*contract.Identity, error) {
	switch raw {
	case "valid":
		return &contract.Identity{TenantID: "tenant-a", UserID: "user-1", PersonID: "person-1", Scopes: append([]string(nil), v.requiredScopes...)}, nil
	case "noscope":
		if len(v.requiredScopes) > 0 {
			return nil, fmt.Errorf("%w: %s", contract.ErrMissingScope, strings.Join(v.requiredScopes, " "))
		}
		return &contract.Identity{TenantID: "tenant-a", UserID: "user-1", PersonID: "person-1"}, nil
	default:
		return nil, contract.ErrMalformedToken
	}
}

func testMCPResourceVerifierBuilder(_ contract.KeySource, _ string, _ string, requiredScopes []string, _ []contract.TokenProfile) (contract.Verifier, error) {
	return &mcpStubVerifier{requiredScopes: append([]string(nil), requiredScopes...)}, nil
}

func newMCPMountTestApp(t *testing.T) *App {
	t.Helper()
	dsn := fmt.Sprintf("file:mcp_mount_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(dbgormsqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.APIResourceEntity{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	getter := gormdao.DBGetter(func(context.Context) *gorm.DB { return db })
	if err := dao.NewAPIResourceDao(dao.WithDBGetter(getter)).Insert(context.Background(), &model.APIResourceEntity{
		Audience:     "https://mcp-a.example.test/mcp/v1/tenant-directory",
		Name:         "tenant-directory",
		ResourceKind: model.APIResourceKindMCP,
	}); err != nil {
		t.Fatalf("seed api resource: %v", err)
	}
	return &App{
		cfg: Config{
			Process:                 ProcessAll,
			Issuer:                  "https://issuer.example/oidc",
			ResourceVerifierBuilder: testMCPResourceVerifierBuilder,
		},
		keySource: newFakeKeySource(map[string]*rsa.PublicKey{}),
		dbGetter:  getter,
	}
}

func testMCPResource() mcp.Resource {
	return mcp.Resource{Name: "tenant-directory", Tools: []mcp.Tool{{
		Name:        "directory.members.get",
		Description: "get a member",
		Scopes:      []string{"directory.members:read"},
		Handler: func(_ context.Context, call *mcp.Call) (any, error) {
			return map[string]any{"ok": true, "userID": call.Identity.UserID}, nil
		},
	}}}
}

// TestMountMCP_MountsIndependentRouteAndRequiresAuth：/mcp/v1/<name> 路由存在（不在 /v1 下）、
// 无 token → 401 + WWW-Authenticate；合法 token → initialize 200。
func TestMountMCP_MountsIndependentRouteAndRequiresAuth(t *testing.T) {
	app := newMCPMountTestApp(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	if err := app.MountMCP(engine, testMCPResource()); err != nil {
		t.Fatalf("MountMCP: %v", err)
	}

	found := false
	for _, r := range engine.Routes() {
		if r.Method == http.MethodPost && r.Path == "/mcp/v1/tenant-directory" {
			found = true
		}
		if strings.HasPrefix(r.Path, "/v1/mcp") || strings.HasPrefix(r.Path, "/v1/") && strings.Contains(r.Path, "mcp") {
			t.Fatalf("MCP route must not live under /v1: %s %s", r.Method, r.Path)
		}
	}
	if !found {
		t.Fatalf("POST /mcp/v1/tenant-directory route missing: %+v", engine.Routes())
	}

	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp/v1/tenant-directory", strings.NewReader(body))
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("no token status=%d want 401: %s", w.Code, w.Body.String())
	}
	if ch := w.Header().Get("WWW-Authenticate"); !strings.HasPrefix(ch, "Bearer ") {
		t.Fatalf("missing WWW-Authenticate: %q", ch)
	}

	req = httptest.NewRequest(http.MethodPost, "/mcp/v1/tenant-directory", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer valid")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("valid token status=%d want 200: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "protocolVersion") {
		t.Fatalf("initialize response missing protocolVersion: %s", w.Body.String())
	}
}

// TestMountMCP_InsufficientScope403 走完整 wiring 的 403 路径（required scope 来自工具定义）。
func TestMountMCP_InsufficientScope403(t *testing.T) {
	app := newMCPMountTestApp(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	if err := app.MountMCP(engine, testMCPResource()); err != nil {
		t.Fatalf("MountMCP: %v", err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"directory.members.get"}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp/v1/tenant-directory", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer noscope")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("insufficient scope status=%d want 403: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "insufficient_scope") {
		t.Fatalf("body missing insufficient_scope: %s", w.Body.String())
	}
	if ch := w.Header().Get("WWW-Authenticate"); !strings.Contains(ch, `error="insufficient_scope"`) {
		t.Fatalf("WWW-Authenticate=%q", ch)
	}
}

func TestMountMCP_FailClosedWithoutBuilder(t *testing.T) {
	app := newMCPMountTestApp(t)
	app.cfg.ResourceVerifierBuilder = nil
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	if err := app.MountMCP(engine, testMCPResource()); err == nil {
		t.Fatal("MountMCP without ResourceVerifierBuilder should fail")
	}
	if len(engine.Routes()) != 0 {
		t.Fatalf("failed MountMCP must not register routes: %+v", engine.Routes())
	}
}

func TestMountMCP_NoResourcesNoop(t *testing.T) {
	app := newMCPMountTestApp(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	if err := app.MountMCP(engine); err != nil {
		t.Fatalf("MountMCP with no resources should be a no-op: %v", err)
	}
	if len(engine.Routes()) != 0 {
		t.Fatalf("no-resource MountMCP should not register routes: %+v", engine.Routes())
	}
}

func TestMountMCP_NonGatewayProcessRejected(t *testing.T) {
	app := newMCPMountTestApp(t)
	app.cfg.Process = ProcessTenant
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	if err := app.MountMCP(engine, testMCPResource()); err == nil {
		t.Fatal("MountMCP on non-gateway process should fail")
	}
}
