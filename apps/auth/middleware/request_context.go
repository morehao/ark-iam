package middleware

import (
	"context"

	"github.com/gin-gonic/gin"
)

// RequestContext 是入站 gin 载体到标准 context.Context 的转换辅助。
//
// 说明：资源授权适配器（apps/auth/core/oauthas）承载协议 HTTP handler；按仓库
// 「.Request.Context() 只在 controller/middleware 边界转换」的可执行守卫，统一
// 由本辅助完成取 context 这一动作，适配器内不再直接写 c.Request.Context()。
func RequestContext(c *gin.Context) context.Context {
	if c == nil || c.Request == nil {
		return context.Background()
	}
	return c.Request.Context()
}
