package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/golib/glog"
)

const (
	// maxRequestBodyBytes 是单个 JSON-RPC 请求体上限（防止无界读）。
	maxRequestBodyBytes = 1 << 20

	// defaultServerName / defaultServerVersion 是 initialize 的 serverInfo 缺省值。
	defaultServerName    = "ark-iam-mcp"
	defaultServerVersion = "1.0.0"

	// protectedResourceMetadataPrefix 是 RFC 9728 受保护资源元数据的 well-known 前缀。
	// 资源 path 追加在其后（RFC 9728 §3.1：/.well-known/oauth-protected-resource + resource path）。
	protectedResourceMetadataPrefix = "/.well-known/oauth-protected-resource"
)

// ResourceVerifierBuilder 是组合根注入的 MCP resource 验签器构造器。
//
// 入参：
//   - keySource / issuer：平台 issuer 的公钥来源与精确 issuer；
//   - resource：候选 audience URI（iam_api_resource.audience，唯一 aud）；
//   - requiredScopes：本次调用对应工具要求的 resource scope（WithResourceRequiredScopes 语义）；
//   - acceptedProfiles：Resource.AcceptedTokenProfiles（逐资源显式声明的 token profile 集合；
//     空 ⇒ 沿用默认，只接受 resource_delegated）。
//
// 组合根用 sdk/rp.NewResourceVerifier(keySource, issuer, resource,
// rp.WithResourceRequiredScopes(requiredScopes...), rp.WithAcceptedTokenProfiles(acceptedProfiles...))
// 实现（acceptedProfiles 为空时不传该 option；pkg 不 import sdk，故以函数类型注入）。
type ResourceVerifierBuilder func(keySource contract.KeySource, issuer, resource string, requiredScopes []string, acceptedProfiles []contract.TokenProfile) (contract.Verifier, error)

// AudienceSource 给出某个 MCP resource path（如 /mcp/v1/tenant-directory）的候选 audience 列表。
//
// 为什么不让 runtime 从请求 Host 推导 audience（lead 裁决 2026-12-24）：audience 的 host 是
// 归属租户已验的 iam_domain（设计 D-11），公共 gateway 的 Host 不是它，而 D Host 对 /mcp/
// fail-closed 404。iam_api_resource.audience 才是资源身份的唯一事实源。
type AudienceSource interface {
	Audiences(ctx context.Context, path string) ([]string, error)
}

// RuntimeOptions 是 NewRuntime 的入参。
type RuntimeOptions struct {
	// Issuer 是平台 issuer（资源 token 只在平台 issuer 签发，设计「只在平台 issuer」）。
	Issuer string
	// KeySource 是 issuer 的公钥来源（同进程 gateway 为 auth 域提供的进程内 KeySource）。
	KeySource contract.KeySource
	// NewVerifier 是组合根注入的 resource verifier builder（见 ResourceVerifierBuilder）。
	NewVerifier ResourceVerifierBuilder
	// Audiences 按 resource path 返回候选 audience 列表（见 AudienceSource）。
	Audiences AudienceSource
	// Resources 是 /mcp/v1 下的全部 resource 定义。
	Resources []Resource
	// ServerName / ServerVersion 是 initialize 的 serverInfo 值（空用缺省）。
	ServerName    string
	ServerVersion string
}

// Runtime 是 /mcp/v1 的薄 MCP server 运行时：每个 resource 一个 JSON-RPC 2.0 端点。
type Runtime struct {
	issuer        string
	keySource     contract.KeySource
	newVerifier   ResourceVerifierBuilder
	audiences     AudienceSource
	serverName    string
	serverVersion string
	resources     []*resourceRuntime
	// issuerScheme / issuerHost 仅用于构造协议元数据 URL（issuer 的公开 scheme 在反代 TLS
	// 终结场景下比请求 TLS 状态更可信）；请求 Host 优先。
	issuerScheme string
	issuerHost   string
}

type resourceRuntime struct {
	name     string
	path     string // /mcp/v1/<name>
	registry *Registry
	// acceptedProfiles 是该 resource 显式声明的 token profile 集合（空 ⇒ 只 resource_delegated）。
	acceptedProfiles []contract.TokenProfile
}

// NewRuntime 校验配置并构造运行时（fail-closed：缺 issuer / KeySource / builder / audiences /
// resource 一律报错，绝不挂半截路由）。
func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	if strings.TrimSpace(opts.Issuer) == "" {
		return nil, errors.New("mcp: runtime requires an issuer")
	}
	if opts.KeySource == nil {
		return nil, errors.New("mcp: runtime requires a key source")
	}
	if opts.NewVerifier == nil {
		return nil, errors.New("mcp: runtime requires a resource verifier builder")
	}
	if opts.Audiences == nil {
		return nil, errors.New("mcp: runtime requires an audience source")
	}
	if len(opts.Resources) == 0 {
		return nil, errors.New("mcp: runtime requires at least one resource")
	}
	rt := &Runtime{
		issuer:        opts.Issuer,
		keySource:     opts.KeySource,
		newVerifier:   opts.NewVerifier,
		audiences:     opts.Audiences,
		serverName:    opts.ServerName,
		serverVersion: opts.ServerVersion,
	}
	if u, perr := url.Parse(opts.Issuer); perr == nil {
		rt.issuerScheme = u.Scheme
		rt.issuerHost = u.Host
	}
	if rt.issuerScheme == "" {
		rt.issuerScheme = "https"
	}
	if rt.serverName == "" {
		rt.serverName = defaultServerName
	}
	if rt.serverVersion == "" {
		rt.serverVersion = defaultServerVersion
	}
	seen := make(map[string]struct{}, len(opts.Resources))
	for _, res := range opts.Resources {
		if err := res.Validate(); err != nil {
			return nil, fmt.Errorf("mcp: invalid resource: %w", err)
		}
		if _, dup := seen[res.Name]; dup {
			return nil, fmt.Errorf("mcp: duplicate resource %q", res.Name)
		}
		seen[res.Name] = struct{}{}
		reg := NewRegistry()
		if err := reg.RegisterAll(res.Tools...); err != nil {
			return nil, err
		}
		rt.resources = append(rt.resources, &resourceRuntime{
			name:             res.Name,
			path:             "/mcp/v1/" + res.Name,
			registry:         reg,
			acceptedProfiles: append([]contract.TokenProfile(nil), res.AcceptedTokenProfiles...),
		})
	}
	return rt, nil
}

// Mount 把全部 resource 端点挂到 engine：/mcp/v1/<resource 名>（仅 POST 有效，其它方法 405），
// 并挂 RFC 9728 受保护资源元数据端点：/.well-known/oauth-protected-resource/mcp/v1/<resource 名>。
//
// 独立路由组：不复用 /v1 业务组、不挂 OIDCAuth / RequireAppAccess、不进 OIDC/OAuth discovery。
func (rt *Runtime) Mount(engine *gin.Engine) {
	group := engine.Group("/mcp/v1")
	for _, res := range rt.resources {
		group.Any("/"+res.name, rt.handleResource(res))
		engine.Any(protectedResourceMetadataPath(res.path), rt.handleProtectedResourceMetadata(res))
	}
}

// protectedResourceMetadataPath 返回某 MCP resource path 的 RFC 9728 元数据路径：
// 在 well-known 前缀后追加资源 path（如 /.well-known/oauth-protected-resource/mcp/v1/tenant-directory）。
func protectedResourceMetadataPath(resourcePath string) string {
	return protectedResourceMetadataPrefix + strings.TrimRight(resourcePath, "/")
}

// protectedResourceMetadata 是 RFC 9728 Protected Resource Metadata 文档。
type protectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	ScopesSupported        []string `json:"scopes_supported,omitempty"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
}

// handleProtectedResourceMetadata 提供某个 resource 的 RFC 9728 受保护资源元数据。
//
// resource 取 iam_api_resource.audience（该资源标识的唯一事实源，与签发的 aud 完全一致）；
// authorization_servers 只有平台 issuer；scopes_supported 是该资源当前启用的 scope 目录。
// 无候选 audience / 同 path 多候选无法按 Host 唯一确定 → 404（fail-closed）。
func (rt *Runtime) handleProtectedResourceMetadata(res *resourceRuntime) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Header("Allow", http.MethodGet+", "+http.MethodHead)
			c.Status(http.StatusMethodNotAllowed)
			return
		}
		doc, status := rt.protectedResourceMetadata(c.Request.Context(), res, c.Request.Host)
		if doc == nil {
			if status == http.StatusServiceUnavailable {
				c.JSON(status, gin.H{"error": authErrServerError})
				return
			}
			c.JSON(status, gin.H{"error": "not_found"})
			return
		}
		c.JSON(http.StatusOK, doc)
	}
}

// protectedResourceMetadata 组装某 resource 的 RFC 9728 文档；返回 (doc, HTTP status)。
// 无候选 audience / 同 path 多候选无法按 Host 唯一确定 → 404；目录读取失败 → 503。
func (rt *Runtime) protectedResourceMetadata(ctx context.Context, res *resourceRuntime, requestHost string) (*protectedResourceMetadata, int) {
	infos, err := rt.protectedResources(ctx, res.path)
	if err != nil {
		glog.Errorf(ctx, "[mcp.protectedResourceMetadata] resource metadata lookup fail, path:%s, err:%v", res.path, err)
		return nil, http.StatusServiceUnavailable
	}
	selected, ok := selectProtectedResource(infos, requestHost)
	if !ok {
		return nil, http.StatusNotFound
	}
	return &protectedResourceMetadata{
		Resource:               selected.Audience,
		AuthorizationServers:   []string{rt.issuer},
		ScopesSupported:        selected.Scopes,
		BearerMethodsSupported: []string{"header"},
	}, http.StatusOK
}

// protectedResources 取 path 对应的候选资源信息。AudienceSource 可选实现
// ProtectedResourceSource 以附带启用 scope 目录；未实现时只返回 audience（scopes_supported 省略）。
func (rt *Runtime) protectedResources(ctx context.Context, path string) ([]ProtectedResourceInfo, error) {
	if src, ok := rt.audiences.(ProtectedResourceSource); ok {
		return src.ProtectedResources(ctx, path)
	}
	auds, err := rt.audiences.Audiences(ctx, path)
	if err != nil {
		return nil, err
	}
	out := make([]ProtectedResourceInfo, 0, len(auds))
	for _, aud := range auds {
		out = append(out, ProtectedResourceInfo{Audience: aud})
	}
	return out, nil
}

// selectProtectedResource 从候选资源中选一个用于 PRM 文档。
// 唯一候选直接用；多个候选时按请求 Host 精确匹配（候选 audience 的 Host）；仍不唯一则 fail-closed。
func selectProtectedResource(infos []ProtectedResourceInfo, requestHost string) (ProtectedResourceInfo, bool) {
	if len(infos) == 0 {
		return ProtectedResourceInfo{}, false
	}
	if len(infos) == 1 {
		return infos[0], true
	}
	var matches []ProtectedResourceInfo
	for _, info := range infos {
		u, err := url.Parse(info.Audience)
		if err == nil && strings.EqualFold(u.Host, requestHost) {
			matches = append(matches, info)
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return ProtectedResourceInfo{}, false
}

// resourceMetadataURL 按当前请求 Host 构造该 resource 的 RFC 9728 元数据绝对 URL。
// scheme 取平台 issuer 的 scheme（反代 TLS 终结时请求可能没有 TLS）；请求 Host 为空时回落 issuer Host。
func (rt *Runtime) resourceMetadataURL(c *gin.Context, res *resourceRuntime) string {
	host := strings.TrimSpace(c.Request.Host)
	if host == "" {
		host = rt.issuerHost
	}
	return rt.issuerScheme + "://" + host + protectedResourceMetadataPath(res.path)
}

// handleResource 返回一个 resource 端点的 gin handler（JSON-RPC 2.0 over HTTP POST）。
//
// 顺序：方法检查(405) → 取 Bearer(缺 → 401) → 解析 JSON-RPC 信封(→ -32700/-32600) →
// 取 tools/call 的 required scopes → verifier 验签(401/403) → 通知 202 → 分发方法。
func (rt *Runtime) handleResource(res *resourceRuntime) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost {
			c.Header("Allow", http.MethodPost)
			c.Status(http.StatusMethodNotAllowed)
			return
		}
		metadataURL := rt.resourceMetadataURL(c, res)
		token, ok := bearerToken(c.Request.Header.Get("Authorization"))
		if !ok {
			writeAuthFailure(c, &authFailure{
				status:           http.StatusUnauthorized,
				code:             authErrInvalidToken,
				desc:             "missing bearer token",
				resourceMetadata: metadataURL,
			})
			return
		}
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBodyBytes+1))
		if err != nil {
			writeRPCResponse(c, rpcFailure(nullID, CodeParseError, "Parse error: read body failed"))
			return
		}
		if len(body) > maxRequestBodyBytes {
			writeRPCResponse(c, rpcFailure(nullID, CodeInvalidRequest, "Invalid Request: request body too large"))
			return
		}
		req, perr := parseRPCRequest(body)
		if perr != nil {
			writeRPCResponse(c, &rpcResponse{JSONRPC: "2.0", ID: nullID, Error: perr})
			return
		}

		// tools/call 的 required scopes 来自注册表里的工具定义（不进 service 前判定）。
		var call toolsCallParams
		var requiredScopes []string
		badCallParams := false
		if req.Method == MethodToolsCall {
			if uerr := json.Unmarshal(req.Params, &call); uerr != nil || strings.TrimSpace(call.Name) == "" {
				badCallParams = true
			} else if tool, found := res.registry.Lookup(call.Name); found {
				requiredScopes = tool.Scopes
			}
		}

		ident, af := rt.verify(c.Request.Context(), res, token, requiredScopes)
		if af != nil {
			af.resourceMetadata = metadataURL
			writeAuthFailure(c, af)
			return
		}

		if isNotification(req) {
			// JSON-RPC 通知（如 notifications/initialized）不得有响应体。
			c.Status(http.StatusAccepted)
			return
		}

		switch req.Method {
		case MethodInitialize:
			writeRPCResponse(c, rpcSuccess(requestID(req), rt.initializeResult(req.Params)))
		case MethodToolsList:
			writeRPCResponse(c, rpcSuccess(requestID(req), toolsListResult{Tools: toolDescriptors(res.registry)}))
		case MethodToolsCall:
			if badCallParams {
				writeRPCResponse(c, rpcFailure(requestID(req), CodeInvalidParams, "Invalid params: tools/call requires params.name"))
				return
			}
			writeRPCResponse(c, rt.handleToolsCall(c.Request.Context(), res, ident, req, call))
		default:
			writeRPCResponse(c, rpcFailure(requestID(req), CodeMethodNotFound, "Method not found: "+req.Method))
		}
	}
}

// handleToolsCall 执行一次 tools/call：先查工具、再调 Handler，把结果映射为
// content:[{type:"text",text:...}] + isError。
func (rt *Runtime) handleToolsCall(ctx context.Context, res *resourceRuntime, ident *contract.Identity, req *rpcRequest, call toolsCallParams) *rpcResponse {
	tool, ok := res.registry.Lookup(call.Name)
	if !ok {
		return rpcFailure(requestID(req), CodeInvalidParams, "Invalid params: unknown tool: "+call.Name)
	}
	args := call.Arguments
	if len(args) == 0 {
		args = nil
	}
	result, herr := tool.Handler(ctx, &Call{Tool: tool.Name, Identity: ident, Arguments: args})
	if herr != nil {
		return rpcSuccess(requestID(req), toolsCallResult{
			Content: []contentBlock{{Type: "text", Text: herr.Error()}},
			IsError: true,
		})
	}
	text, merr := textOfResult(result)
	if merr != nil {
		return rpcSuccess(requestID(req), toolsCallResult{
			Content: []contentBlock{{Type: "text", Text: "encode tool result: " + merr.Error()}},
			IsError: true,
		})
	}
	return rpcSuccess(requestID(req), toolsCallResult{
		Content: []contentBlock{{Type: "text", Text: text}},
		IsError: false,
	})
}

// textOfResult 把 Handler 的返回值转成 content[0].text：string/[]byte 原样，其余 json.Marshal。
func textOfResult(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "null", nil
	case string:
		return x, nil
	case []byte:
		return string(x), nil
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
}

// initializeResult 构造 initialize 的 result：protocolVersion / capabilities.tools / serverInfo。
func (rt *Runtime) initializeResult(params json.RawMessage) initializeResult {
	return initializeResult{
		ProtocolVersion: negotiateProtocolVersion(params),
		Capabilities:    map[string]any{"tools": map[string]any{"listChanged": false}},
		ServerInfo:      serverInfo{Name: rt.serverName, Version: rt.serverVersion},
	}
}

// toolDescriptors 把 registry 中的工具映射为 tools/list 的清单项（InputSchema 为空用默认 object schema）。
func toolDescriptors(reg *Registry) []toolDescriptor {
	tools := reg.Tools()
	out := make([]toolDescriptor, 0, len(tools))
	for _, t := range tools {
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = defaultInputSchema
		}
		out = append(out, toolDescriptor{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	return out
}

// verify 用候选 audience 列表逐个构造 verifier 并验签。
//
// 语义（lead 裁决 2026-12-24）：
//   - 候选 audience 来自 AudienceSource（按 path 精确匹配的 iam_api_resource 行），不按
//     status / verification_status 过滤（不在每请求重做准入）；
//   - 任一候选验签成功 → 采用该 Identity；
//   - 某候选验签报 contract.ErrMissingScope → 403 insufficient_scope（不是 401）；
//   - 无候选 / 全部失败 → 401 invalid_token；
//   - audience 查询失败 → 503 server_error（fail-closed）。
//
// accepted profiles 取自该 resource 的 AcceptedTokenProfiles（空 ⇒ builder 走默认
// resource_delegated，不默认放开机器 profile）。
func (rt *Runtime) verify(ctx context.Context, res *resourceRuntime, token string, requiredScopes []string) (*contract.Identity, *authFailure) {
	auds, err := rt.audiences.Audiences(ctx, res.path)
	if err != nil {
		glog.Errorf(ctx, "[mcp.verify] audience lookup fail, path:%s, err:%v", res.path, err)
		return nil, &authFailure{status: http.StatusServiceUnavailable, code: authErrServerError, desc: "resource audience lookup failed"}
	}
	sawMissingScope := false
	for _, aud := range auds {
		v, berr := rt.newVerifier(rt.keySource, rt.issuer, aud, requiredScopes, res.acceptedProfiles)
		if berr != nil || v == nil {
			glog.Errorf(ctx, "[mcp.verify] build resource verifier fail, audience:%s, err:%v", aud, berr)
			continue
		}
		ident, verr := v.Verify(ctx, token)
		if verr == nil && ident != nil {
			return ident, nil
		}
		if errors.Is(verr, contract.ErrMissingScope) {
			sawMissingScope = true
		}
	}
	if sawMissingScope {
		scope := strings.Join(requiredScopes, " ")
		return nil, &authFailure{
			status:         http.StatusForbidden,
			code:           authErrInsufficientScope,
			desc:           "missing required scope: " + scope,
			challengeError: authErrInsufficientScope,
			scope:          scope,
		}
	}
	return nil, &authFailure{
		status:         http.StatusUnauthorized,
		code:           authErrInvalidToken,
		desc:           "invalid or expired access token",
		challengeError: authErrInvalidToken,
	}
}

// writeRPCResponse 写出 JSON-RPC 响应（HTTP 200；JSON-RPC 的 error 在 body 里，不是 HTTP 错误）。
func writeRPCResponse(c *gin.Context, resp *rpcResponse) {
	c.JSON(http.StatusOK, resp)
}
