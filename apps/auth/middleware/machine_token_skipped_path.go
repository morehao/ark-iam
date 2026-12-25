package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/identity"
)

// RejectMachineTokenOnSkippedAuthPath 是 RejectMachineTokenUnless 的补充：
// `/v1/auth/connectors/callback` 是 OIDCAuth 的 skip path（第三方 IdP 回调无 Authorization，
// 走不到 OIDCAuth 写 identity），因此 pkg/middleware.RejectMachineTokenUnless 读不到 identity。
// 设计 §「/v1/auth/* 的 machine token 边界」仍要求该路由逐条拒绝 machine token：
// 本中间件只在「无 OIDC identity 且请求带了 machine token」时 403，否则原样放行。
//
// 只做未验签的 payload 识别（token_profile=resource_client_credentials 的机器身份）——真正的
// 验签仍由 OIDCAuth 负责；这里仅用于把「带机器 token 打 skip 路由」挡在业务处理之前，不改变
// 无 token 回调的行为。
//
// 判据是 contract.TokenClaims.IsMachine()：D8 起由 token_profile 推导（只有
// token_profile=resource_client_credentials 是机器身份）；旧 legacy 的 token_usage=machine
// 不再被判为 machine（它没有 token_profile，归 legacy，不是此契约下的机器身份）。
func RejectMachineTokenOnSkippedAuthPath() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if identity.OIDCIdentityFromContext(ctx) != nil {
			ctx.Next()
			return
		}
		raw := strings.TrimSpace(ctx.GetHeader("Authorization"))
		if strings.HasPrefix(raw, "Bearer ") {
			raw = strings.TrimSpace(strings.TrimPrefix(raw, "Bearer "))
		}
		if raw == "" {
			ctx.Next()
			return
		}
		claims := &contract.TokenClaims{}
		if _, _, err := jwt.NewParser().ParseUnverified(raw, claims); err != nil {
			ctx.Next()
			return
		}
		if !claims.IsMachine() {
			ctx.Next()
			return
		}
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"code": http.StatusForbidden,
			"msg":  "machine token is not allowed on this route",
		})
	}
}
