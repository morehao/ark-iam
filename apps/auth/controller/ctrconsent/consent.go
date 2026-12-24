// Package ctrconsent 是资源授权同意入口的控制器层。
//
// 独立入口 GET/POST /oauth/resource/consent 的协议与事务逻辑在 oauthas.Adapter
// （ConsentGet / ConsentPost）；这里只做薄转发，不承载任何 scope / client / tenant
// 判定，也不继承旧 /oidc 的宽 CORS。
package ctrconsent

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
)

// Controller 是同意入口控制器。
type Controller struct {
	adapter *oauthas.Adapter
}

// New 构造同意入口控制器。adapter 可为 nil / 未启用：路由仍可挂载，返回 404 JSON。
func New(adapter *oauthas.Adapter) *Controller {
	return &Controller{adapter: adapter}
}

// Get 处理 GET /oauth/resource/consent（读取授权事务上下文，不消费 consentToken）。
func (ctr *Controller) Get(c *gin.Context) {
	if ctr == nil || ctr.adapter == nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error":             "invalid_request",
			"error_description": "resource authorization profile is disabled",
		})
		return
	}
	ctr.adapter.ConsentGet(c)
}

// Post 处理 POST /oauth/resource/consent（{consentToken, decision} → {continueURL}）。
func (ctr *Controller) Post(c *gin.Context) {
	if ctr == nil || ctr.adapter == nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error":             "invalid_request",
			"error_description": "resource authorization profile is disabled",
		})
		return
	}
	ctr.adapter.ConsentPost(c)
}
