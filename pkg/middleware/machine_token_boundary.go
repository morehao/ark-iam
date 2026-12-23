// 内置服务端专用：本文件的 RejectMachineTokenUnless 是 /v1/auth/* 的 machine token
// 路由边界中间件，依赖 pkg/identity 写入的已验签身份，仅用于内置服务端装配。
//
// 外部 RP 请用框架无关的 sdk/rp 做本地验签 + 自写授权判定（见 examples/rp-gin）；
// 不要把本包当 RP 中间件引入。
package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/pkg/identity"
)

// MachineTokenAllowRule 是 RejectMachineTokenUnless 的 allowlist 条目：HTTP method +
// 完整请求路径（ctx.Request.URL.Path，含 /v1/auth 前缀），两者都精确匹配。
type MachineTokenAllowRule struct {
	Method string
	Path   string
}

// RejectMachineTokenUnless 是 /v1/auth/* 的 machine token 路由边界。
//
// 挂载位置：OIDCAuth 之后、业务路由处理之前（整组 Use）。OIDCAuth 验签通过后已把
// contract.Identity 写入 pkg/identity，本中间件只读已校验的身份，不重复验签。
//
// 语义：
//   - 非 machine token（自然人 token，或没有 OIDC 身份）→ 原样放行，行为不变；
//   - machine token（identity.IsMachine）→ 仅当请求 method + 完整路径命中 allow 规则
//     才放行，否则 403（身份有效但无权，不是 401）。
//
// 终态 allowlist 只有一条：POST /v1/auth/external/exchange（该路由自身再叠
// RequireExternalExchange 的 external:exchange scope 校验）；/v1/auth/* 其它
// 人类语义路由一律拒绝 machine token。设计依据：服务账号 P0 设计 §关键逻辑
// 「/v1/auth/* 的 machine token 边界」。
func RejectMachineTokenUnless(allow ...MachineTokenAllowRule) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ident := identity.OIDCIdentityFromContext(ctx)
		if ident == nil || !ident.IsMachine {
			ctx.Next()
			return
		}
		for _, rule := range allow {
			if rule.Method == ctx.Request.Method && rule.Path == ctx.Request.URL.Path {
				ctx.Next()
				return
			}
		}
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"code": http.StatusForbidden,
			"msg":  "machine token is not allowed on this route",
		})
	}
}
