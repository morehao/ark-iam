package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/controller/ctrauth"
	"github.com/morehao/ark-iam/apps/auth/controller/ctrexternal"
	"github.com/morehao/ark-iam/apps/auth/middleware"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/morehao/golib/dbaccess/gormdao"
)

func authRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	authCtr := ctrauth.NewAuthCtr(db)
	// 认证相关操作直接挂在服务标识段下（/v1/auth/{operation}），
	// 避免出现 /v1/auth/auth/register 的冗余路径。
	rg.GET("/me/tenants", authCtr.MyTenants)
	rg.POST("/joinTenant", authCtr.JoinTenant)
	rg.POST("/logout", authCtr.Logout)
	rg.POST("/logoutAll", authCtr.LogoutAll)
	rg.GET("/userinfo", authCtr.Userinfo)
}

// connectorRouter 连接器「运行时」路由（登录链路）。
// 管理面（CRUD/工厂/测试）归平台运营端 /v1/platform/connectors*（platformadmin）。
func connectorRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	connectorCtr := ctrauth.NewConnectorCtr(db)
	rg.POST("/connectors/:connectorID/authorize", connectorCtr.Authorize)
	rg.GET("/connectors/callback", connectorCtr.Callback)
}

// externalExchangeRouter 外部主体换取入口（服务端 m2m 调用）。
//
// 挂 /v1/auth 组（自动过 OIDCAuth），再叠专用策略中间件 RequireExternalExchange
// （只允许 API Key 机器通道、拒绝自然人会话）。provider 为进程内 OP provider，供
// op.CreateAccessToken 复用同一套签名密钥/issuer 签发可与 sdk/rp 验签的 token。
func externalExchangeRouter(rg *gin.RouterGroup, db gormdao.DBGetter, provider *svcoidc.OIDCProvider) {
	externalCtr := ctrexternal.NewExternalCtr(db, provider)
	rg.POST("/external/exchange", middleware.RequireExternalExchange(), externalCtr.Exchange)
}
