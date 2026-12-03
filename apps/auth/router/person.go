package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/controller/ctrperson"
	"github.com/morehao/ark-iam/apps/auth/middleware"
	"github.com/morehao/golib/dbaccess/gormdao"
)

func personRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	personCtr := ctrperson.NewPersonCtr(db)
	rg.GET("/me", personCtr.Detail)
	// 改密码按 IP 限流，防止对旧密码的暴力试探（H7）
	rg.POST("/me/changePassword", middleware.PasswordChangeRateLimit(), personCtr.UpdatePassword)
	// 发起可信邮箱验证：需登录（当前自然人），按 IP 限流防滥发。
	rg.POST("/me/email-verification", middleware.EmailVerificationRateLimit(), personCtr.SendEmailVerification)
}

// emailVerificationConfirmRouter 注册邮箱验证回调确认端点。
//
// **必须挂在无鉴权的协议根**（protocolEngine，/oidc、/install 同层）：用户点邮件里的链接
// 到达时没有 access token，不能落在挂了 OIDC 鉴权中间件的 authRG 下。路径保持业务前缀
// /v1/auth/email-verification/confirm 以与发信链接一致。
func emailVerificationConfirmRouter(protocolEngine *gin.RouterGroup, db gormdao.DBGetter) {
	personCtr := ctrperson.NewPersonCtr(db)
	protocolEngine.GET("/v1/auth/email-verification/confirm", personCtr.ConfirmEmailVerification)
}
