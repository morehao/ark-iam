package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/controller/ctrtenant"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// applicationRouter 租户应用资源路由：
// 应用清单由原 /apps 收敛为 REST 资源名 /applications（前后端同仓发布，旧路由直接删除），
// 并提供应用视角的准入成员列表；成员视角的准入读写挂在 /users/{userID}/applications（router/user.go）。
func applicationRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	applicationCtr := ctrtenant.NewApplicationCtr(db)

	rg.GET("/applications", applicationCtr.List)
	rg.GET("/applications/owned", applicationCtr.OwnedList)
	rg.GET("/applications/:appID/users", applicationCtr.ListUsers)
	// MCP 用户委托授权管理面（T8）：并入 application 域路由（DomainApplication key 覆盖）。
	mcpAuthRouter(rg, db)
}
