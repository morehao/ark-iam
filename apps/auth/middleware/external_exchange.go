// SPDX-License-Identifier: AGPL-3.0-only

package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
)

// RequireExternalExchange 是外部主体换取入口(POST /v1/auth/external/exchange)的专用策略中间件。
//
// 该入口**只允许服务端机器调用**（m2m / API Key 通道），否则任意人可伪造 openid 换 token。
// 参考 pkg/appassembly/directory/middleware.go 的结构，但判定口径按本入口需要调整：
//
// 状态码语义：
//   - 401：无/坏令牌（由上游 OIDCAuth 负责，这里兜底）；
//   - 403：非机器通道（带自然人 Bearer token 会话）、或未经 API Key 通道派生出租户作用域/user_id。
//
// 具体「该 API Key 机器主体是否被授予 external:exchange」的语义判定（机器主体是否为目标
// 租户 service account）放在服务层完成——那里已定位到 connector（从而知道目标租户），
// 中间件只负责"必须是机器/服务端通道，不能是自然人浏览器会话"这一硬边界。
func RequireExternalExchange() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ident := identity.OIDCIdentityFromContext(ctx)
		// 自然人身份（person token）不允许调该入口：exchange 只服务服务端对服务端。
		if ident != nil && !ident.IsMachine && ident.PersonID != "" {
			abortForbidden(ctx, "外部身份换取接口仅允许服务端机器调用")
			return
		}
		// API Key 通道：OIDCAuth 校验通过后不写 OIDC identity，只派生「租户作用域 + user_id」。
		// 两者非空才说明请求确实走了 API Key 通道（服务端已校验 key 合法）。
		if gincontext.GetTenantIDString(ctx) == "" || gincontext.GetUserIDString(ctx) == "" {
			abortForbidden(ctx, "外部身份换取接口需要 API Key 机器凭证")
			return
		}
		ctx.Next()
	}
}

func abortForbidden(ctx *gin.Context, msg string) {
	ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"code":      code.AuthExternalExchangeForbiddenError,
		"requestID": gincontext.GetRequestID(ctx),
		"msg":       msg,
		"data":      nil,
	})
}
