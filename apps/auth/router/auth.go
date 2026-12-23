package router

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/controller/ctrauth"
	"github.com/morehao/ark-iam/apps/auth/controller/ctrexternal"
	"github.com/morehao/ark-iam/apps/auth/middleware"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	pkgmiddleware "github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/golib/dbaccess/gormdao"
)

func authRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	// /v1/auth/* 的 machine token 路由边界（设计 §关键逻辑「/v1/auth/* 的 machine token 边界」）：
	// OIDCAuth 之后、业务路由之前；只有 POST /v1/auth/external/exchange 允许 machine token，
	// 其它人类语义路由（me/logout/joinTenant/userinfo/connectors 等）一律 403。
	// 该 mw 挂在共享的 /v1/auth 组上，后续同组注册的路由一并继承（authRouter 在 registerRouter 中最先调用）。
	rg.Use(pkgmiddleware.RejectMachineTokenUnless(pkgmiddleware.MachineTokenAllowRule{
		Method: http.MethodPost,
		Path:   "/v1/auth/external/exchange",
	}))
	// OIDCAuth 的 skip path（connectors/callback）不写 identity；同一设计边界下也要拒绝 machine token。
	rg.Use(middleware.RejectMachineTokenOnSkippedAuthPath())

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
// （只允许带 external:exchange scope 的机器令牌，拒绝自然人会话）。provider 为进程内 OP provider，供
// op.CreateAccessToken 复用同一套签名密钥/issuer 签发可与 sdk/rp 验签的 token。
func externalExchangeRouter(rg *gin.RouterGroup, db gormdao.DBGetter, provider *svcoidc.OIDCProvider) {
	externalCtr := ctrexternal.NewExternalCtr(db, provider)
	rg.POST("/external/exchange", middleware.RequireExternalExchange(), externalCtr.Exchange)
}
