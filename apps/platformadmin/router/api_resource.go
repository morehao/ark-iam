package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/controller/ctrapiresource"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// apiResourceRouter 挂在现有 application 域的注册函数内（pkg/appassembly 的 DomainApplication →
// "application" key 已覆盖；不新增 appassembly Domain 常量）。
func apiResourceRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	ctr := ctrapiresource.NewAPIResourceCtr(db)
	rg.GET("/api-resources", ctr.List)
	rg.POST("/api-resources", ctr.Create)
	rg.PUT("/api-resources/:apiResourceID", ctr.Update)
}
