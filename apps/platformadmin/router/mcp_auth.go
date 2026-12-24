package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/controller/ctroauthas"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// mcpAuthRouter 平台台 MCP 授权治理路由（相对 /v1/platform）：
//
//	GET/POST    /oauth-trust-domains
//	GET/PUT/DELETE /oauth-trust-domains/:trustDomainID
//	PATCH       /oauth-trust-domains/:trustDomainID/status
//	GET         /oauth-quota
//	GET         /oauth-audit-logs
//	POST        /oauth-grants/revoke
//	GET/POST    /oauth-cimd-policies
//	GET/PUT/DELETE /oauth-cimd-policies/:policyID
//	PATCH       /oauth-cimd-policies/:policyID/status
//	GET/POST    /api-resources/:apiResourceID/scopes
//	PUT/DELETE  /api-resources/:apiResourceID/scopes/:scopeID
//
// 挂在现有 application 域注册函数内（DomainApplication → "application" key 覆盖 gateway
// 全量挂载与 platformadmin 独立部署；不新增 appassembly Domain 常量）。
// 既有 /api-resources/:apiResourceID 路由复用同一 wildcard 名 apiResourceID，避免 gin 冲突。
// 鉴权（OIDC + 应用准入）由 appassembly 在 /v1/platform 组统一挂载。
func mcpAuthRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	trustCtr := ctroauthas.NewTrustDomainCtr(db)
	rg.GET("/oauth-trust-domains", trustCtr.PageList)
	rg.POST("/oauth-trust-domains", trustCtr.Create)
	rg.GET("/oauth-trust-domains/:trustDomainID", trustCtr.Detail)
	rg.PUT("/oauth-trust-domains/:trustDomainID", trustCtr.Update)
	rg.PATCH("/oauth-trust-domains/:trustDomainID/status", trustCtr.UpdateStatus)
	rg.DELETE("/oauth-trust-domains/:trustDomainID", trustCtr.Delete)

	rg.GET("/oauth-quota", ctroauthas.NewQuotaCtr(db).Get)
	rg.GET("/oauth-audit-logs", ctroauthas.NewOAuthAuditLogCtr(db).PageList)
	rg.POST("/oauth-grants/revoke", ctroauthas.NewPlatformOAuthGrantCtr(db).Revoke)

	cimdCtr := ctroauthas.NewCIMDPolicyCtr(db)
	rg.GET("/oauth-cimd-policies", cimdCtr.PageList)
	rg.POST("/oauth-cimd-policies", cimdCtr.Create)
	rg.GET("/oauth-cimd-policies/:policyID", cimdCtr.Detail)
	rg.PUT("/oauth-cimd-policies/:policyID", cimdCtr.Update)
	rg.PATCH("/oauth-cimd-policies/:policyID/status", cimdCtr.UpdateStatus)
	rg.DELETE("/oauth-cimd-policies/:policyID", cimdCtr.Delete)

	scopeCtr := ctroauthas.NewAPIScopeCtr(db)
	rg.GET("/api-resources/:apiResourceID/scopes", scopeCtr.List)
	rg.POST("/api-resources/:apiResourceID/scopes", scopeCtr.Create)
	rg.PUT("/api-resources/:apiResourceID/scopes/:scopeID", scopeCtr.Update)
	rg.DELETE("/api-resources/:apiResourceID/scopes/:scopeID", scopeCtr.Delete)
}
