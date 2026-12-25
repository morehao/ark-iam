package mcp

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/contract"
)

const testAudience = "https://mcp-a.example.test/mcp/v1/tenant-directory"

const testAudienceB = "https://mcp-b.example.test/mcp/v1/tenant-directory"

// testKeySource 是 contract.KeySource 的最小程序实现（runtime 只要求非 nil）。
type testKeySource struct{}

func (testKeySource) PublicKey(context.Context, string) (*rsa.PublicKey, error) {
	return nil, contract.ErrUnknownKid
}

type verifierBuildCall struct {
	resource         string
	requiredScopes   []string
	acceptedProfiles []contract.TokenProfile
}

type fakeResourceBuilder struct {
	calls []verifierBuildCall
}

func (b *fakeResourceBuilder) build(_ contract.KeySource, _ string, resource string, requiredScopes []string, acceptedProfiles []contract.TokenProfile) (contract.Verifier, error) {
	b.calls = append(b.calls, verifierBuildCall{
		resource:         resource,
		requiredScopes:   append([]string(nil), requiredScopes...),
		acceptedProfiles: append([]contract.TokenProfile(nil), acceptedProfiles...),
	})
	return &scopeAwareVerifier{
		requiredScopes:   append([]string(nil), requiredScopes...),
		acceptedProfiles: append([]contract.TokenProfile(nil), acceptedProfiles...),
		resource:         resource,
	}, nil
}

// scopeAwareVerifier 是按 token 字面值 + requiredScopes 行为的 contract.Verifier 测试替身。
// acceptedProfiles 非空时模拟「显式接受 resource_client_credentials」的 verifier：可用
// machine-token 字面值通过；未声明（空）时 machine-token 按默认只 resource_delegated 拒绝。
type scopeAwareVerifier struct {
	requiredScopes   []string
	acceptedProfiles []contract.TokenProfile
	resource         string
}

func (v *scopeAwareVerifier) Verify(_ context.Context, raw string) (*contract.Identity, error) {
	base := &contract.Identity{TenantID: "tenant-a", UserID: "user-1", PersonID: "person-1"}
	switch raw {
	case "valid-token":
		base.Scopes = append([]string(nil), v.requiredScopes...)
		return base, nil
	case "machine-token":
		// 只有显式接受 resource_client_credentials 的资源才通过（默认只 delegated 拒）。
		if !slices.Contains(v.acceptedProfiles, contract.TokenProfileResourceClientCredentials) {
			return nil, contract.ErrTokenProfileMismatch
		}
		base = &contract.Identity{TenantID: "tenant-a", UserID: "user-1", Scopes: append([]string(nil), v.requiredScopes...)}
		return base, nil
	case "members-only-token":
		if len(v.requiredScopes) == 0 || (len(v.requiredScopes) == 1 && v.requiredScopes[0] == "directory.members:read") {
			base.Scopes = []string{"directory.members:read"}
			return base, nil
		}
		return nil, fmt.Errorf("%w: %s", contract.ErrMissingScope, strings.Join(v.requiredScopes, " "))
	case "no-scope-token":
		if len(v.requiredScopes) == 0 {
			return base, nil
		}
		return nil, fmt.Errorf("%w: %s", contract.ErrMissingScope, strings.Join(v.requiredScopes, " "))
	case "second-candidate-token":
		if v.resource != testAudienceB {
			return nil, contract.ErrBadAudience
		}
		base.Scopes = append([]string(nil), v.requiredScopes...)
		return base, nil
	case "expired-token":
		return nil, contract.ErrExpired
	default:
		return nil, contract.ErrMalformedToken
	}
}

type recordingAudienceSource struct {
	audiences []string
	err       error
	paths     []string
}

func (s *recordingAudienceSource) Audiences(_ context.Context, path string) ([]string, error) {
	s.paths = append(s.paths, path)
	if s.err != nil {
		return nil, s.err
	}
	return s.audiences, nil
}

type testRuntimeEnv struct {
	rt        *Runtime
	builder   *fakeResourceBuilder
	audiences *recordingAudienceSource
	calls     *int
}

func newTestRuntimeEnv(t *testing.T) *testRuntimeEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	calls := 0
	res := Resource{Name: "tenant-directory", Tools: []Tool{
		{
			Name:        "directory.members.get",
			Description: "get one member",
			Scopes:      []string{"directory.members:read"},
			Handler: func(_ context.Context, call *Call) (any, error) {
				calls++
				var args struct {
					UserID string `json:"userID"`
				}
				_ = call.DecodeArguments(&args)
				return map[string]any{
					"userID":         args.UserID,
					"callerUserID":   call.Identity.UserID,
					"callerPersonID": call.Identity.PersonID,
					"tenantID":       call.Identity.TenantID,
					"tool":           call.Tool,
				}, nil
			},
		},
		{
			Name:        "directory.departments.tree",
			Description: "department tree",
			Scopes:      []string{"directory.departments:read"},
			Handler: func(_ context.Context, _ *Call) (any, error) {
				calls++
				return []string{"root"}, nil
			},
		},
		{
			Name:   "directory.members.boom",
			Scopes: []string{"directory.members:read"},
			Handler: func(_ context.Context, _ *Call) (any, error) {
				calls++
				return nil, errors.New("boom")
			},
		},
	}}
	b := &fakeResourceBuilder{}
	a := &recordingAudienceSource{audiences: []string{testAudience}}
	rt, err := NewRuntime(RuntimeOptions{
		Issuer:      "https://issuer.example/oidc",
		KeySource:   testKeySource{},
		NewVerifier: b.build,
		Audiences:   a,
		Resources:   []Resource{res},
		ServerName:  "ark-iam-mcp-test",
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return &testRuntimeEnv{rt: rt, builder: b, audiences: a, calls: &calls}
}

func (e *testRuntimeEnv) engine() *gin.Engine {
	eng := gin.New()
	e.rt.Mount(eng)
	return eng
}

func postMCP(t *testing.T, engine *gin.Engine, auth, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp/v1/tenant-directory", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

type testRPCEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) testRPCEnvelope {
	t.Helper()
	var env testRPCEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode JSON-RPC response %q: %v", w.Body.String(), err)
	}
	return env
}

func decodeAuthError(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode auth error body %q: %v", w.Body.String(), err)
	}
	return m
}

const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`

func TestRuntime_MissingAndInvalidToken401(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()

	// 无 Authorization → 401 + WWW-Authenticate: Bearer
	w := postMCP(t, eng, "", initBody)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: status=%d want 401", w.Code)
	}
	ch := w.Header().Get("WWW-Authenticate")
	if !strings.HasPrefix(ch, "Bearer ") || !strings.Contains(ch, `realm="ark-iam-mcp"`) {
		t.Fatalf("missing token WWW-Authenticate=%q", ch)
	}
	wantMetadata := `resource_metadata="https://example.com/.well-known/oauth-protected-resource/mcp/v1/tenant-directory"`
	if !strings.Contains(ch, wantMetadata) {
		t.Fatalf("missing token WWW-Authenticate=%q, want %s (RFC 9728)", ch, wantMetadata)
	}
	if body := decodeAuthError(t, w); body["error"] != "invalid_token" {
		t.Fatalf("missing token body error=%v want invalid_token", body["error"])
	}
	if len(env.builder.calls) != 0 {
		t.Fatalf("missing token must not call verifier builder, calls=%d", len(env.builder.calls))
	}

	// 非 Bearer scheme → 401
	if w := postMCP(t, eng, "Basic abc", initBody); w.Code != http.StatusUnauthorized {
		t.Fatalf("basic auth should be 401, got %d", w.Code)
	}

	// 坏 token（verifier 返回 ErrExpired）→ 401 且 WWW-Authenticate 带 error="invalid_token"
	w = postMCP(t, eng, "Bearer expired-token", initBody)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expired token: status=%d want 401", w.Code)
	}
	if ch := w.Header().Get("WWW-Authenticate"); !strings.Contains(ch, `error="invalid_token"`) {
		t.Fatalf("invalid token WWW-Authenticate=%q", ch)
	}
	if ch := w.Header().Get("WWW-Authenticate"); !strings.Contains(ch, `resource_metadata="https://example.com/.well-known/oauth-protected-resource/mcp/v1/tenant-directory"`) {
		t.Fatalf("invalid token WWW-Authenticate=%q, want resource_metadata", ch)
	}

	// 有候选 audience 但验签失败（malformed）→ 401
	w = postMCP(t, eng, "Bearer garbage", initBody)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("garbage token: status=%d want 401", w.Code)
	}
}

func TestRuntime_InitializeAndToolsList(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()

	w := postMCP(t, eng, "Bearer valid-token", initBody)
	if w.Code != http.StatusOK {
		t.Fatalf("initialize status=%d want 200: %s", w.Code, w.Body.String())
	}
	envl := decodeEnvelope(t, w)
	if envl.Error != nil {
		t.Fatalf("initialize returned error: %+v", envl.Error)
	}
	if string(envl.ID) != "1" {
		t.Fatalf("id echo=%s want 1", string(envl.ID))
	}
	var initRes struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(envl.Result, &initRes); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if initRes.ProtocolVersion != "2025-06-18" {
		t.Fatalf("protocolVersion=%q want 2025-06-18", initRes.ProtocolVersion)
	}
	if _, ok := initRes.Capabilities["tools"]; !ok {
		t.Fatalf("capabilities missing tools: %+v", initRes.Capabilities)
	}
	if initRes.ServerInfo.Name != "ark-iam-mcp-test" || initRes.ServerInfo.Version == "" {
		t.Fatalf("serverInfo=%+v", initRes.ServerInfo)
	}
	if len(env.builder.calls) != 1 || env.builder.calls[0].requiredScopes != nil {
		t.Fatalf("initialize should build a no-scope verifier exactly once, got %+v", env.builder.calls)
	}

	// 请求不受支持的 protocolVersion → 回退默认值。
	w = postMCP(t, eng, "Bearer valid-token", `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("init unknown version status=%d", w.Code)
	}
	var ev2 struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, w).Result, &ev2); err != nil || ev2.ProtocolVersion != DefaultProtocolVersion {
		t.Fatalf("unknown protocol version should fall back to default, got %q err=%v", ev2.ProtocolVersion, err)
	}

	// tools/list：工具顺序 / 描述 / inputSchema（nil 用默认 object schema）。
	w = postMCP(t, eng, "Bearer valid-token", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("tools/list status=%d: %s", w.Code, w.Body.String())
	}
	var listRes struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, w).Result, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listRes.Tools) != 3 || listRes.Tools[0].Name != "directory.members.get" || listRes.Tools[1].Name != "directory.departments.tree" {
		t.Fatalf("tools/list names unexpected: %+v", listRes.Tools)
	}
	if !strings.Contains(string(listRes.Tools[0].InputSchema), `"type":"object"`) {
		t.Fatalf("nil InputSchema should become default object schema, got %s", listRes.Tools[0].InputSchema)
	}
}

func TestRuntime_ToolsCallSuccess(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()

	body := `{"jsonrpc":"2.0","id":"call-1","method":"tools/call","params":{"name":"directory.members.get","arguments":{"userID":"user-9"}}}`
	w := postMCP(t, eng, "Bearer valid-token", body)
	if w.Code != http.StatusOK {
		t.Fatalf("tools/call status=%d: %s", w.Code, w.Body.String())
	}
	envl := decodeEnvelope(t, w)
	if envl.Error != nil {
		t.Fatalf("tools/call unexpected JSON-RPC error: %+v", envl.Error)
	}
	var callRes struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(envl.Result, &callRes); err != nil {
		t.Fatalf("decode tools/call result: %v", err)
	}
	if callRes.IsError || len(callRes.Content) != 1 || callRes.Content[0].Type != "text" {
		t.Fatalf("tools/call result unexpected: %+v", callRes)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(callRes.Content[0].Text), &payload); err != nil {
		t.Fatalf("content text is not JSON: %q", callRes.Content[0].Text)
	}
	if payload["userID"] != "user-9" || payload["callerUserID"] != "user-1" || payload["callerPersonID"] != "person-1" || payload["tenantID"] != "tenant-a" {
		t.Fatalf("handler payload unexpected: %+v", payload)
	}
	if *env.calls != 1 {
		t.Fatalf("handler calls=%d want 1", *env.calls)
	}
	// builder 必须按该工具的 scope 构造 verifier；audience 必须是 path 对应的候选。
	if len(env.builder.calls) == 0 {
		t.Fatal("builder not called")
	}
	last := env.builder.calls[len(env.builder.calls)-1]
	if last.resource != testAudience || len(last.requiredScopes) != 1 || last.requiredScopes[0] != "directory.members:read" {
		t.Fatalf("builder call=%+v want resource=%s scopes=[directory.members:read]", last, testAudience)
	}
	if len(env.audiences.paths) == 0 || env.audiences.paths[0] != "/mcp/v1/tenant-directory" {
		t.Fatalf("audience lookup path=%v want /mcp/v1/tenant-directory", env.audiences.paths)
	}
}

func TestRuntime_InsufficientScope403(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()

	// members-only token 调 departments.tree → 403 insufficient_scope 且不进 handler。
	body := `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"directory.departments.tree","arguments":{}}}`
	w := postMCP(t, eng, "Bearer members-only-token", body)
	if w.Code != http.StatusForbidden {
		t.Fatalf("insufficient scope status=%d want 403: %s", w.Code, w.Body.String())
	}
	if got := decodeAuthError(t, w)["error"]; got != "insufficient_scope" {
		t.Fatalf("body error=%v want insufficient_scope", got)
	}
	ch := w.Header().Get("WWW-Authenticate")
	if !strings.Contains(ch, `error="insufficient_scope"`) || !strings.Contains(ch, `scope="directory.departments:read"`) {
		t.Fatalf("WWW-Authenticate=%q", ch)
	}
	if !strings.Contains(ch, `resource_metadata="https://example.com/.well-known/oauth-protected-resource/mcp/v1/tenant-directory"`) {
		t.Fatalf("WWW-Authenticate=%q, want resource_metadata", ch)
	}
	if *env.calls != 0 {
		t.Fatalf("insufficient scope must not reach handler, calls=%d", *env.calls)
	}

	// 同一 token 调 members.get → 200（scope 粒度正确）。
	okBody := `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"directory.members.get","arguments":{"userID":"u1"}}}`
	if w := postMCP(t, eng, "Bearer members-only-token", okBody); w.Code != http.StatusOK {
		t.Fatalf("members token on members tool status=%d want 200: %s", w.Code, w.Body.String())
	}
	if *env.calls != 1 {
		t.Fatalf("handler calls=%d want 1", *env.calls)
	}

	// 完全无 scope 的 token 调 members.get → 403。
	w = postMCP(t, eng, "Bearer no-scope-token", okBody)
	if w.Code != http.StatusForbidden || decodeAuthError(t, w)["error"] != "insufficient_scope" {
		t.Fatalf("no-scope token should 403 insufficient_scope, got %d %s", w.Code, w.Body.String())
	}
}

func TestRuntime_JSONRPCErrors(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()
	auth := "Bearer valid-token"

	w := postMCP(t, eng, auth, `{"jsonrpc":`)
	if w.Code != http.StatusOK || decodeEnvelope(t, w).Error == nil || decodeEnvelope(t, w).Error.Code != CodeParseError {
		t.Fatalf("invalid JSON should be -32700: status=%d body=%s", w.Code, w.Body.String())
	}
	w = postMCP(t, eng, auth, `[]`)
	if e := decodeEnvelope(t, w); e.Error == nil || e.Error.Code != CodeInvalidRequest {
		t.Fatalf("batch should be -32600: %s", w.Body.String())
	}
	w = postMCP(t, eng, auth, `{"jsonrpc":"1.0","id":1,"method":"initialize"}`)
	if e := decodeEnvelope(t, w); e.Error == nil || e.Error.Code != CodeInvalidRequest {
		t.Fatalf("wrong jsonrpc version should be -32600: %s", w.Body.String())
	}
	w = postMCP(t, eng, auth, `{"jsonrpc":"2.0","id":1}`)
	if e := decodeEnvelope(t, w); e.Error == nil || e.Error.Code != CodeInvalidRequest {
		t.Fatalf("missing method should be -32600: %s", w.Body.String())
	}
	w = postMCP(t, eng, auth, `{"jsonrpc":"2.0","id":7,"method":"no/such/method"}`)
	if e := decodeEnvelope(t, w); e.Error == nil || e.Error.Code != CodeMethodNotFound {
		t.Fatalf("unknown method should be -32601: %s", w.Body.String())
	}
	w = postMCP(t, eng, auth, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"no.such.tool"}}`)
	if e := decodeEnvelope(t, w); e.Error == nil || e.Error.Code != CodeInvalidParams {
		t.Fatalf("unknown tool should be -32602: %s", w.Body.String())
	}
	w = postMCP(t, eng, auth, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{}}`)
	if e := decodeEnvelope(t, w); e.Error == nil || e.Error.Code != CodeInvalidParams {
		t.Fatalf("tools/call without name should be -32602: %s", w.Body.String())
	}
}

func TestRuntime_NotificationAndMethodNotAllowed(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()

	// 通知（无 id）→ 202 且无响应体。
	w := postMCP(t, eng, "Bearer valid-token", `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("notification status=%d want 202", w.Code)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("notification must have empty body, got %q", w.Body.String())
	}

	// 非 POST → 405 + Allow: POST。
	req := httptest.NewRequest(http.MethodGet, "/mcp/v1/tenant-directory", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	rec := httptest.NewRecorder()
	eng.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status=%d want 405", rec.Code)
	}
	if rec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("Allow=%q want POST", rec.Header().Get("Allow"))
	}
}

func TestRuntime_HandlerErrorIsToolError(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()

	body := `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"directory.members.boom"}}`
	w := postMCP(t, eng, "Bearer valid-token", body)
	if w.Code != http.StatusOK {
		t.Fatalf("handler error status=%d want 200", w.Code)
	}
	envl := decodeEnvelope(t, w)
	if envl.Error != nil {
		t.Fatalf("handler error must be a tool result (isError), not JSON-RPC error: %+v", envl.Error)
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(envl.Result, &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !res.IsError || len(res.Content) != 1 || res.Content[0].Text != "boom" {
		t.Fatalf("handler error result unexpected: %+v", res)
	}
}

func TestRuntime_AudienceLookupFallback(t *testing.T) {
	// 无候选 audience → 401 invalid_token（不是 403）。
	env := newTestRuntimeEnv(t)
	env.audiences.audiences = nil
	eng := env.engine()
	w := postMCP(t, eng, "Bearer valid-token", initBody)
	if w.Code != http.StatusUnauthorized || decodeAuthError(t, w)["error"] != "invalid_token" {
		t.Fatalf("no audience should 401 invalid_token, got %d %s", w.Code, w.Body.String())
	}

	// audience 查询失败 → 503 server_error（fail-closed）。
	env2 := newTestRuntimeEnv(t)
	env2.audiences.err = errors.New("db down")
	eng2 := env2.engine()
	w = postMCP(t, eng2, "Bearer valid-token", initBody)
	if w.Code != http.StatusServiceUnavailable || decodeAuthError(t, w)["error"] != "server_error" {
		t.Fatalf("audience lookup failure should 503 server_error, got %d %s", w.Code, w.Body.String())
	}
	if len(env2.builder.calls) != 0 {
		t.Fatalf("audience lookup failure must not build verifiers")
	}
}

func TestRuntime_MultipleAudienceCandidates(t *testing.T) {
	env := newTestRuntimeEnv(t)
	env.audiences.audiences = []string{testAudience, testAudienceB}
	eng := env.engine()

	// 第一候选验签 ErrBadAudience，第二候选成功 → 200，且 builder 被调用两次。
	w := postMCP(t, eng, "Bearer second-candidate-token", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if w.Code != http.StatusOK || decodeEnvelope(t, w).Error != nil {
		t.Fatalf("second candidate should succeed: %d %s", w.Code, w.Body.String())
	}
	if len(env.builder.calls) != 2 {
		t.Fatalf("builder calls=%d want 2 (try both candidates)", len(env.builder.calls))
	}
}

func TestNewRuntime_Validation(t *testing.T) {
	goodRes := Resource{Name: "r", Tools: []Tool{{Name: "t", Scopes: []string{"s"}, Handler: func(context.Context, *Call) (any, error) { return nil, nil }}}}
	base := RuntimeOptions{
		Issuer:      "https://issuer.example",
		KeySource:   testKeySource{},
		NewVerifier: (&fakeResourceBuilder{}).build,
		Audiences:   &recordingAudienceSource{},
		Resources:   []Resource{goodRes},
	}
	if _, err := NewRuntime(base); err != nil {
		t.Fatalf("valid options rejected: %v", err)
	}
	if _, err := NewRuntime(RuntimeOptions{}); err == nil {
		t.Fatal("empty options should fail")
	}
	bad := base
	bad.Issuer = ""
	if _, err := NewRuntime(bad); err == nil {
		t.Fatal("missing issuer should fail")
	}
	bad = base
	bad.KeySource = nil
	if _, err := NewRuntime(bad); err == nil {
		t.Fatal("nil key source should fail")
	}
	bad = base
	bad.NewVerifier = nil
	if _, err := NewRuntime(bad); err == nil {
		t.Fatal("nil builder should fail")
	}
	bad = base
	bad.Audiences = nil
	if _, err := NewRuntime(bad); err == nil {
		t.Fatal("nil audiences should fail")
	}
	bad = base
	bad.Resources = nil
	if _, err := NewRuntime(bad); err == nil {
		t.Fatal("no resources should fail")
	}
}

// TestRuntime_DefaultRejectsResourceClientCredentials：未声明 AcceptedTokenProfiles 的
// resource（现有 3 个 /mcp/v1 resource 的默认值）只接受 resource_delegated：builder 收到的
// acceptedProfiles 必须为空，resource_client_credentials 令牌被拒（401 invalid_token）。
func TestRuntime_DefaultRejectsResourceClientCredentials(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()

	// 默认 resource 未声明 AcceptedTokenProfiles → builder 收到 nil acceptedProfiles。
	w := postMCP(t, eng, "Bearer valid-token", initBody)
	if w.Code != http.StatusOK {
		t.Fatalf("valid delegated token status=%d want 200: %s", w.Code, w.Body.String())
	}
	if len(env.builder.calls) == 0 {
		t.Fatal("builder not called")
	}
	if got := env.builder.calls[len(env.builder.calls)-1].acceptedProfiles; len(got) != 0 {
		t.Fatalf("default resource acceptedProfiles=%v want empty (only resource_delegated)", got)
	}

	// resource_client_credentials 令牌（默认 resource）→ 401 invalid_token。
	w = postMCP(t, eng, "Bearer machine-token", initBody)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("default resource must reject resource_client_credentials: status=%d want 401: %s", w.Code, w.Body.String())
	}
	if got := decodeAuthError(t, w)["error"]; got != "invalid_token" {
		t.Fatalf("body error=%v want invalid_token", got)
	}
}

// TestRuntime_ExplicitAcceptedProfilesAllowsResourceClientCredentials：显式声明
// [resource_delegated, resource_client_credentials] 的 resource → acceptedProfiles 透传给
// builder，resource_client_credentials 令牌可过，delegated 与 WithResourceRequiredScopes 403 保持。
func TestRuntime_ExplicitAcceptedProfilesAllowsResourceClientCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accepted := []contract.TokenProfile{contract.TokenProfileResourceDelegated, contract.TokenProfileResourceClientCredentials}
	res := Resource{
		Name:                  "tenant-directory",
		AcceptedTokenProfiles: accepted,
		Tools: []Tool{{
			Name:        "directory.members.get",
			Description: "get one member",
			Scopes:      []string{"directory.members:read"},
			Handler: func(_ context.Context, call *Call) (any, error) {
				return map[string]any{"callerUserID": call.Identity.UserID}, nil
			},
		}},
	}
	b := &fakeResourceBuilder{}
	a := &recordingAudienceSource{audiences: []string{testAudience}}
	rt, err := NewRuntime(RuntimeOptions{
		Issuer:      "https://issuer.example/oidc",
		KeySource:   testKeySource{},
		NewVerifier: b.build,
		Audiences:   a,
		Resources:   []Resource{res},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	eng := gin.New()
	rt.Mount(eng)

	body := `{"jsonrpc":"2.0","id":"call-1","method":"tools/call","params":{"name":"directory.members.get","arguments":{}}}`
	w := postMCP(t, eng, "Bearer machine-token", body)
	if w.Code != http.StatusOK {
		t.Fatalf("machine token on accepted resource status=%d want 200: %s", w.Code, w.Body.String())
	}
	if e := decodeEnvelope(t, w); e.Error != nil {
		t.Fatalf("machine token unexpected JSON-RPC error: %+v", e.Error)
	}
	last := b.calls[len(b.calls)-1]
	if len(last.acceptedProfiles) != 2 ||
		last.acceptedProfiles[0] != contract.TokenProfileResourceDelegated ||
		last.acceptedProfiles[1] != contract.TokenProfileResourceClientCredentials {
		t.Fatalf("builder acceptedProfiles=%v want [resource_delegated resource_client_credentials]", last.acceptedProfiles)
	}
	if len(last.requiredScopes) != 1 || last.requiredScopes[0] != "directory.members:read" {
		t.Fatalf("builder requiredScopes=%v want [directory.members:read]", last.requiredScopes)
	}

	// delegated 令牌在该 resource 上仍可过（显式集合含 resource_delegated）。
	if w := postMCP(t, eng, "Bearer valid-token", initBody); w.Code != http.StatusOK {
		t.Fatalf("delegated token on accepted resource status=%d want 200: %s", w.Code, w.Body.String())
	}

	// 缺 scope：WithResourceRequiredScopes 403 insufficient_scope 保持。
	w = postMCP(t, eng, "Bearer no-scope-token", body)
	if w.Code != http.StatusForbidden {
		t.Fatalf("no-scope token status=%d want 403: %s", w.Code, w.Body.String())
	}
	if got := decodeAuthError(t, w)["error"]; got != "insufficient_scope" {
		t.Fatalf("body error=%v want insufficient_scope", got)
	}
}

// protectedResourceTestSource 是带 scope 目录的 AudienceSource 测试替身。
type protectedResourceTestSource struct {
	recordingAudienceSource
	infos []ProtectedResourceInfo
}

func (s *protectedResourceTestSource) ProtectedResources(_ context.Context, path string) ([]ProtectedResourceInfo, error) {
	s.paths = append(s.paths, path)
	return s.infos, nil
}

// TestRuntime_ProtectedResourceMetadata 覆盖 RFC 9728 文档的路径、字段与 405/404 行为。
func TestRuntime_ProtectedResourceMetadata(t *testing.T) {
	env := newTestRuntimeEnv(t)
	eng := env.engine()

	req := httptest.NewRequest(http.MethodGet, protectedResourceMetadataPath("/mcp/v1/tenant-directory"), nil)
	w := httptest.NewRecorder()
	eng.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET PRM status=%d want 200: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("GET PRM Content-Type=%q, want application/json", ct)
	}
	var doc protectedResourceMetadata
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode PRM: %v body=%s", err, w.Body.String())
	}
	if doc.Resource != testAudience {
		t.Errorf("PRM resource=%q want %q", doc.Resource, testAudience)
	}
	if len(doc.AuthorizationServers) != 1 || doc.AuthorizationServers[0] != "https://issuer.example/oidc" {
		t.Errorf("PRM authorization_servers=%v want [https://issuer.example/oidc]", doc.AuthorizationServers)
	}
	if len(doc.BearerMethodsSupported) != 1 || doc.BearerMethodsSupported[0] != "header" {
		t.Errorf("PRM bearer_methods_supported=%v want [header]", doc.BearerMethodsSupported)
	}
	if len(doc.ScopesSupported) != 0 {
		t.Errorf("PRM scopes_supported=%v want omitted (source does not expose scopes)", doc.ScopesSupported)
	}

	// 非 GET/HEAD → 405 + Allow。
	req = httptest.NewRequest(http.MethodPost, protectedResourceMetadataPath("/mcp/v1/tenant-directory"), strings.NewReader("{}"))
	w = httptest.NewRecorder()
	eng.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST PRM status=%d want 405", w.Code)
	}
	if allow := w.Header().Get("Allow"); !strings.Contains(allow, http.MethodGet) || !strings.Contains(allow, http.MethodHead) {
		t.Errorf("POST PRM Allow=%q want GET, HEAD", allow)
	}

	// 未挂载的 resource path → 404（不能通配成任意元数据）。
	w = httptest.NewRecorder()
	eng.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/v1/no-such", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown resource PRM status=%d want 404", w.Code)
	}

	// audience 目录读取失败 → 503 server_error（fail-closed，不伪装成 404）。
	env.audiences.err = errors.New("db down")
	w = httptest.NewRecorder()
	eng.ServeHTTP(w, httptest.NewRequest(http.MethodGet, protectedResourceMetadataPath("/mcp/v1/tenant-directory"), nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("PRM lookup error status=%d want 503", w.Code)
	}
	if got := decodeAuthError(t, w)["error"]; got != "server_error" {
		t.Errorf("PRM lookup error body=%v want server_error", got)
	}
}

// TestRuntime_ProtectedResourceMetadataIncludesScopes：数据源实现可选扩展接口时
// scopes_supported 来自该资源启用的 scope 目录。
func TestRuntime_ProtectedResourceMetadataIncludesScopes(t *testing.T) {
	src := &protectedResourceTestSource{
		infos: []ProtectedResourceInfo{{
			Audience: testAudience,
			Scopes:   []string{"directory.members:read", "directory.roles:read"},
		}},
	}
	b := &fakeResourceBuilder{}
	rt, err := NewRuntime(RuntimeOptions{
		Issuer:      "https://issuer.example/oidc",
		KeySource:   testKeySource{},
		NewVerifier: b.build,
		Audiences:   src,
		Resources:   []Resource{{Name: "tenant-directory"}},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	eng := gin.New()
	rt.Mount(eng)
	w := httptest.NewRecorder()
	eng.ServeHTTP(w, httptest.NewRequest(http.MethodGet, protectedResourceMetadataPath("/mcp/v1/tenant-directory"), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET PRM status=%d want 200: %s", w.Code, w.Body.String())
	}
	var doc protectedResourceMetadata
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode PRM: %v", err)
	}
	if got, want := strings.Join(doc.ScopesSupported, " "), "directory.members:read directory.roles:read"; got != want {
		t.Errorf("PRM scopes_supported=%q want %q", got, want)
	}
	if len(src.paths) == 0 || src.paths[len(src.paths)-1] != "/mcp/v1/tenant-directory" {
		t.Errorf("ProtectedResources paths=%v want /mcp/v1/tenant-directory", src.paths)
	}
}

func TestSelectProtectedResource(t *testing.T) {
	if _, ok := selectProtectedResource(nil, "a.example.test"); ok {
		t.Error("empty infos must not select")
	}
	one := []ProtectedResourceInfo{{Audience: testAudience}}
	if got, ok := selectProtectedResource(one, "a.example.test"); !ok || got.Audience != testAudience {
		t.Errorf("single candidate: got=%+v ok=%v", got, ok)
	}
	two := []ProtectedResourceInfo{
		{Audience: testAudience},
		{Audience: testAudienceB},
	}
	if got, ok := selectProtectedResource(two, "mcp-b.example.test"); !ok || got.Audience != testAudienceB {
		t.Errorf("host match: got=%+v ok=%v, want %s", got, ok, testAudienceB)
	}
	if _, ok := selectProtectedResource(two, "unknown.example.test"); ok {
		t.Error("ambiguous candidates without host match must fail closed")
	}
}
