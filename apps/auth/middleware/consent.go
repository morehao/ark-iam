package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// ConsentOriginChecker 判断同意入口的 Origin 是否允许（同源或显式白名单）。
// 由 oauthas.Adapter 实现；用接口避免 middleware 直接依赖适配器具体类型。
type ConsentOriginChecker interface {
	ConsentOriginAllowed(origin string, r *http.Request) bool
}

// ConsentSecurityHeaders 为独立同意入口设置严格的安全响应头：
// 禁止缓存、禁止被 iframe 嵌入、禁止 MIME 嗅探、不泄漏 Referer。
// 这些头只属于 /oauth/resource/consent，不施加到旧 /oidc 路由。
func ConsentSecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Pragma", "no-cache")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		c.Next()
	}
}

// ConsentCORS 是同意入口的严格 CORS 中间件：**不回显任意 Origin**，
// 只允许同源（与请求 scheme+host 精确一致）或 checker 显式白名单里的 Origin。
//
// 与旧 /oidc 组动态回显请求 Origin 的 CORS 完全不同——该入口独立注册，不继承旧组。
//   - Origin 存在且不允许 → 立即 403，不写 Access-Control-Allow-Origin；
//   - Origin 允许 → 回显该 Origin + Allow-Credentials: true + Vary: Origin；
//   - OPTIONS 预检 → 允许时 204（含 Allow-Methods/Allow-Headers），不允许时 403；
//   - 无 Origin 的 OPTIONS → 204 且不带 ACAO（不构成跨源放行）。
func ConsentCORS(checker ConsentOriginChecker) gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		h := c.Writer.Header()
		h.Add("Vary", "Origin")
		if origin != "" {
			if checker == nil || !checker.ConsentOriginAllowed(origin, c.Request) {
				if c.Request.Method == http.MethodOptions {
					c.AbortWithStatus(http.StatusForbidden)
					return
				}
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"error":             "invalid_request",
					"error_description": "origin is not allowed for the consent endpoint",
				})
				return
			}
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, Accept")
			h.Set("Access-Control-Max-Age", "0")
		}
		if c.Request.Method == http.MethodOptions {
			h.Set("Allow", "GET, POST, OPTIONS")
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// isConsentPreflight 辅助判断（当前由 ConsentCORS 内部直接处理，保留便于测试/复用）。
func isConsentPreflight(c *gin.Context) bool {
	return c.Request.Method == http.MethodOptions && strings.TrimSpace(c.GetHeader("Origin")) != ""
}
