package mcp

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// OAuth 2.0 Bearer Token Usage 的 error 值（RFC 6750 §3.1）。
const (
	authErrInvalidToken      = "invalid_token"
	authErrInsufficientScope = "insufficient_scope"
	authErrServerError       = "server_error"

	// bearerRealm 是 WWW-Authenticate 的 realm 参数。
	bearerRealm = "ark-iam-mcp"
)

// bearerToken 从 Authorization 头取 Bearer token（scheme 大小写不敏感；多余空白容忍）。
//
//	Authorization: Bearer <token>
//
// 缺失/非 Bearer/空 token → (\"\", false)，调用方按「无凭据」返 401。
func bearerToken(header string) (string, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", false
	}
	scheme, rest, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(rest)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}
	return token, true
}

// authFailure 描述一次 MCP 请求的鉴权失败（映射 HTTP 401/403 + OAuth error 体 + WWW-Authenticate）。
//
// 语义（设计 / VM-09）：
//   - 缺 token / 坏 token / aud 不符 / 过期 等验签失败 → 401 invalid_token；
//   - 验签通过但缺工具所需 scope → 403 insufficient_scope（不是 401）。
type authFailure struct {
	status int
	// code 是响应体的 error 值（invalid_token / insufficient_scope / server_error）。
	code string
	// desc 是响应体的 error_description（不得含敏感信息）。
	desc string
	// challengeError 是 WWW-Authenticate 的 error 参数；空串表示不带（如「未携带凭据」的 401）。
	challengeError string
	// scope 是 403 insufficient_scope 时 WWW-Authenticate 的 scope 参数（空格分隔的必需 scope）。
	scope string
	// resourceMetadata 是 RFC 9728 受保护资源元数据文档的绝对 URL；非空时写入
	// WWW-Authenticate 的 resource_metadata 参数，引导 MCP 客户端发现授权服务器。
	resourceMetadata string
}

// challenge 返回 WWW-Authenticate 头值（"Bearer realm=..., error=..., scope=..."）。
func (f *authFailure) challenge() string {
	if f == nil {
		return ""
	}
	parts := []string{`realm="` + bearerRealm + `"`}
	if f.challengeError != "" {
		parts = append(parts, `error="`+f.challengeError+`"`)
	}
	if f.scope != "" {
		parts = append(parts, `scope="`+f.scope+`"`)
	}
	if f.resourceMetadata != "" {
		parts = append(parts, `resource_metadata="`+f.resourceMetadata+`"`)
	}
	return "Bearer " + strings.Join(parts, ", ")
}

// writeAuthFailure 写出一次鉴权失败：401/403 一律带 WWW-Authenticate: Bearer ...；响应体为
// OAuth 2.0 error 形状（{"error":"...","error_description":"..."}）。
func writeAuthFailure(c *gin.Context, f *authFailure) {
	if f == nil {
		f = &authFailure{status: http.StatusInternalServerError, code: authErrServerError}
	}
	if f.status == http.StatusUnauthorized || f.status == http.StatusForbidden {
		c.Header("WWW-Authenticate", f.challenge())
	}
	body := gin.H{"error": f.code}
	if f.desc != "" {
		body["error_description"] = f.desc
	}
	c.AbortWithStatusJSON(f.status, body)
}
