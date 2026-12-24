package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/controller/ctroauthas"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// mcpAuthRouter 租户台 MCP 用户委托授权管理面路由（相对 /v1/tenant）：
//
//	GET    /oauth-grants
//	POST   /oauth-grants/revoke-by-resource   （静态段必须先于 :grantID 注册）
//	GET    /oauth-grants/:grantID
//	POST   /oauth-grants/:grantID/revoke
//	GET    /api-resource-subscriptions
//	POST   /api-resource-subscriptions
//	DELETE /api-resource-subscriptions/:resourceID
//	GET    /mcp-resources
//	POST   /mcp-resources
//	GET    /mcp-resources/:resourceID
//	PUT    /mcp-resources/:resourceID
//	PATCH  /mcp-resources/:resourceID/status
//	DELETE /mcp-resources/:resourceID
//	GET    /mcp-resources/:resourceID/scopes
//	POST   /mcp-resources/:resourceID/scopes
//	PUT    /mcp-resources/:resourceID/scopes/:scopeID
//	DELETE /mcp-resources/:resourceID/scopes/:scopeID
//
// 挂在现有 application 域的注册函数内（pkg/appassembly 的 DomainApplication → "application"
// key 覆盖 gateway 全量挂载与 tenantadmin 独立部署；不新增 appassembly Domain 常量）。
// 鉴权（OIDC + 应用准入）由 appassembly 在 /v1/tenant 组上统一挂载；service 层再做
// requireSystemAdmin（admin_type=admin）与租户作用域/对象级校验。
func mcpAuthRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	grantCtr := ctroauthas.NewOAuthGrantCtr(db)
	rg.GET("/oauth-grants", grantCtr.PageList)
	rg.POST("/oauth-grants/revoke-by-resource", grantCtr.RevokeByResource)
	rg.GET("/oauth-grants/:grantID", grantCtr.Detail)
	rg.POST("/oauth-grants/:grantID/revoke", grantCtr.Revoke)

	subCtr := ctroauthas.NewSubscriptionCtr(db)
	rg.GET("/api-resource-subscriptions", subCtr.Directory)
	rg.POST("/api-resource-subscriptions", subCtr.Subscribe)
	rg.DELETE("/api-resource-subscriptions/:resourceID", subCtr.Unsubscribe)

	resCtr := ctroauthas.NewMcpResourceCtr(db)
	rg.GET("/mcp-resources", resCtr.PageList)
	rg.POST("/mcp-resources", resCtr.Create)
	rg.GET("/mcp-resources/:resourceID", resCtr.Detail)
	rg.PUT("/mcp-resources/:resourceID", resCtr.Update)
	rg.PATCH("/mcp-resources/:resourceID/status", resCtr.UpdateStatus)
	rg.DELETE("/mcp-resources/:resourceID", resCtr.Delete)

	scopeCtr := ctroauthas.NewMcpScopeCtr(db)
	rg.GET("/mcp-resources/:resourceID/scopes", scopeCtr.List)
	rg.POST("/mcp-resources/:resourceID/scopes", scopeCtr.Create)
	rg.PUT("/mcp-resources/:resourceID/scopes/:scopeID", scopeCtr.Update)
	rg.DELETE("/mcp-resources/:resourceID/scopes/:scopeID", scopeCtr.Delete)
}
