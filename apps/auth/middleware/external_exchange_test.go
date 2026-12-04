// SPDX-License-Identifier: AGPL-3.0-only

package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/stretchr/testify/assert"
)

func TestRequireExternalExchange_ForbidsWithoutMachineChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/exchange", RequireExternalExchange(), func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/exchange", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code, "无 API Key 通道（无租户作用域/user_id）应 403")
}

func TestRequireExternalExchange_ForbidsPersonSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/exchange", func(ctx *gin.Context) {
		// 模拟自然人 Bearer token 会话（OIDCAuth 写入了 person identity）。
		identity.SetOIDCIdentity(ctx, &contract.Identity{PersonID: "person-1"})
		ctx.Next()
	}, RequireExternalExchange(), func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/exchange", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code, "自然人会话不应调 exchange")
}

func TestRequireExternalExchange_AllowsApiKeyMachineChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/exchange", func(ctx *gin.Context) {
		// 模拟 API Key 通道：OIDCAuth 派生了租户作用域 + user_id（机器主体），不写 OIDC identity。
		gincontext.SetTenantScope(ctx, gcontext.CurrentScope("tenant-om"))
		ctx.Set(gcontext.KeyUserID, "user-om-server")
		ctx.Next()
	}, RequireExternalExchange(), func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/exchange", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code, "API Key 机器通道应放行")
}
