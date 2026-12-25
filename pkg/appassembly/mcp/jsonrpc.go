package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
)

// JSON-RPC 2.0 标准错误码（https://www.jsonrpc.org/specification#error_object）。
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// 最小 MCP 协议方法名（其余方法一律 -32601）。
const (
	MethodInitialize               = "initialize"
	MethodToolsList                = "tools/list"
	MethodToolsCall                = "tools/call"
	MethodNotificationsInitialized = "notifications/initialized"
)

// DefaultProtocolVersion 是 initialize 协商不到受支持版本时返回的 MCP 协议版本。
const DefaultProtocolVersion = "2025-06-18"

// supportedProtocolVersions 是 initialize 时回显客户端请求版本的受支持集合；
// 客户端请求不在集合内时回退 DefaultProtocolVersion（由客户端决定是否继续）。
var supportedProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// rpcRequest 是 JSON-RPC 2.0 请求信封（单条请求；batch 不支持，返回 -32600）。
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// rpcError 是 JSON-RPC 2.0 error 对象。
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// rpcResponse 是 JSON-RPC 2.0 响应信封。
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var nullID = json.RawMessage("null")

// requestID 返回响应要回显的 id（缺省用 JSON null）。
func requestID(req *rpcRequest) json.RawMessage {
	if req == nil || len(req.ID) == 0 {
		return nullID
	}
	return req.ID
}

// isNotification 判定 JSON-RPC 通知（无 id 或 id=null）：通知不得有响应体。
func isNotification(req *rpcRequest) bool {
	if req == nil {
		return false
	}
	trimmed := bytes.TrimSpace(req.ID)
	return len(trimmed) == 0 || string(trimmed) == "null"
}

// rpcSuccess 构造成功响应。
func rpcSuccess(id json.RawMessage, result any) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

// rpcFailure 构造错误响应。
func rpcFailure(id json.RawMessage, code int, message string) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}
}

// parseRPCRequest 解析与校验 JSON-RPC 2.0 请求信封。
//
//   - 非 JSON（空 body / 语法错误）→ -32700 Parse error；
//   - 合法 JSON 但不是合法的 JSON-RPC 2.0 请求（batch / 非 object / jsonrpc≠"2.0" / 缺 method）→ -32600。
func parseRPCRequest(body []byte) (*rpcRequest, *rpcError) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, &rpcError{Code: CodeParseError, Message: "Parse error: empty body"}
	}
	if !json.Valid(trimmed) {
		return nil, &rpcError{Code: CodeParseError, Message: "Parse error: invalid JSON"}
	}
	if trimmed[0] == '[' {
		return nil, &rpcError{Code: CodeInvalidRequest, Message: "Invalid Request: batch requests are not supported"}
	}
	if trimmed[0] != '{' {
		return nil, &rpcError{Code: CodeInvalidRequest, Message: "Invalid Request: expected a JSON object"}
	}
	var req rpcRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return nil, &rpcError{Code: CodeInvalidRequest, Message: "Invalid Request"}
	}
	if req.JSONRPC != "2.0" {
		return nil, &rpcError{Code: CodeInvalidRequest, Message: `Invalid Request: jsonrpc must be "2.0"`}
	}
	if strings.TrimSpace(req.Method) == "" {
		return nil, &rpcError{Code: CodeInvalidRequest, Message: "Invalid Request: method is required"}
	}
	return &req, nil
}

// initializeResult 是 MCP initialize 的 result。
type initializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ServerInfo      serverInfo     `json:"serverInfo"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// toolDescriptor 是 tools/list 中单个工具的清单项。
type toolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type toolsListResult struct {
	Tools []toolDescriptor `json:"tools"`
}

// toolsCallParams 是 tools/call 的 params。
type toolsCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// contentBlock 是 MCP content 的最小文本块。
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// toolsCallResult 是 tools/call 的 result（isError 是 MCP 的工具执行错误，不是 JSON-RPC error）。
type toolsCallResult struct {
	Content []contentBlock `json:"content"`
	IsError bool           `json:"isError"`
}

// negotiateProtocolVersion 按客户端请求的 protocolVersion 协商：命中受支持集合则回显，否则回退默认。
func negotiateProtocolVersion(params json.RawMessage) string {
	if len(params) > 0 {
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(params, &p); err == nil {
			for _, v := range supportedProtocolVersions {
				if p.ProtocolVersion == v {
					return v
				}
			}
		}
	}
	return DefaultProtocolVersion
}

// defaultInputSchema 是 Tool.InputSchema 缺省时的最小 JSON Schema。
var defaultInputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
