package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/controller/ctrapplication"
	"github.com/morehao/golib/dbaccess/gormdao"
)

func applicationRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	ctr := ctrapplication.NewApplicationCtr(db)
	rg.POST("/applications", ctr.Create)
	rg.GET("/applications", ctr.PageList)
	rg.GET("/applications/:appID", ctr.Detail)
	rg.PUT("/applications/:appID", ctr.Update)
	rg.DELETE("/applications/:appID", ctr.Delete)
	// API 资源目录（服务账号 P0）：并入 application 域路由注册，appassembly 的
	// DomainApplication → "application" key 已覆盖，不新增 Domain 常量。
	apiResourceRouter(rg, db)
	// MCP 用户委托授权平台治理（T8）：并入 application 域路由（DomainApplication key 覆盖）。
	mcpAuthRouter(rg, db)
}
