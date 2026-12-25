package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroauthgrant"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// InitOAuthGrant 注册个人中心「我的授权」路由（路径相对 /v1/auth）。
//
// 挂载点（T8 留给 lead/A 在 apps/auth/router/router.go 的 registerRouter 内补一行——
// 本 lane 未改 router.go 以避免与 T6 冲突）：
//
//	if opts.CoreAuth {
//	    ...
//	    InitOAuthGrant(authRG, db)
//	}
//
// 依赖 authRG 上已挂的 OIDC 业务鉴权中间件（Register 在注册路由前统一挂载）；
// 路由自身不重复挂鉴权，也不新增公开端点。个人中心只允许操作本人授权：
// person_id = Operator.PersonID 在 service 层强制过滤（对象级鉴权）。
func InitOAuthGrant(rg *gin.RouterGroup, db gormdao.DBGetter) {
	ctr := ctroauthgrant.NewOAuthGrantCtr(db)
	rg.GET("/me/oauth-grants", ctr.ListMy)
	rg.GET("/me/oauth-grants/:grantID", ctr.GetMy)
	rg.POST("/me/oauth-grants/:grantID/revoke", ctr.RevokeMy)
}
