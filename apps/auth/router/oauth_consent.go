package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/apps/auth/controller/ctrconsent"
	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
	"github.com/morehao/ark-iam/apps/auth/middleware"
)

// InitOAuthConsent 注册资源同意入口 GET/POST /oauth/resource/consent。
//
// 注意：engine 必须是 **engine 根组**（例如 `engine.Group("")` 或由 ginserver 暴露的
// 根 RouterGroup），不是 `/oidc` 组 —— 该入口有自己的严格 CORS / Origin / 安全头，
// 不得继承旧 `/oidc` 组对任意 Origin 回显的 CORS 行为。
//
// adapter 为 nil 或未启用时路由仍注册：GET/POST 返回 404 JSON（不是 5xx），
// OPTIONS 预检按严格 CORS 处理（不带 ACAO、不 5xx）。T13 负责在装配开关时调用本函数。
func InitOAuthConsent(engine *gin.RouterGroup, adapter *oauthas.Adapter) {
	ctr := ctrconsent.New(adapter)
	group := engine.Group("/oauth/resource")
	group.Use(middleware.ConsentSecurityHeaders(), middleware.ConsentCORS(consentOriginChecker(adapter)))
	group.OPTIONS("/consent", func(c *gin.Context) {
		c.AbortWithStatus(http.StatusNoContent)
	})
	group.GET("/consent", ctr.Get)
	group.POST("/consent", ctr.Post)
}

// consentOriginChecker 适配 nil adapter → nil 接口（避免 typed-nil 接口调用）。
func consentOriginChecker(adapter *oauthas.Adapter) middleware.ConsentOriginChecker {
	if adapter == nil {
		return nil
	}
	return adapter
}
