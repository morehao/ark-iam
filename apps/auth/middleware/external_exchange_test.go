// SPDX-License-Identifier: AGPL-3.0-only

package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/stretchr/testify/assert"
)

func exchangeTestRouter(ident *contract.Identity) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/exchange", func(ctx *gin.Context) {
		if ident != nil {
			identity.SetOIDCIdentity(ctx, ident)
		}
		ctx.Next()
	}, RequireExternalExchange(), func(ctx *gin.Context) { ctx.Status(http.StatusOK) })
	return r
}

func TestRequireExternalExchange_ForbidsWithoutMachineIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/exchange", RequireExternalExchange(), func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/exchange", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code, "无 OIDC 身份（含已删除的 API Key 通道）应 403")
}

// 终态：旧 API Key 通道（只派生 tenant scope + user_id、不写 OIDC identity）不再放行。
func TestRequireExternalExchange_ForbidsLegacyApiKeyChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/exchange", func(ctx *gin.Context) {
		gincontext.SetTenantScope(ctx, gcontext.CurrentScope("tenant-om"))
		ctx.Set(gcontext.KeyUserID, "user-om-server")
		ctx.Next()
	}, RequireExternalExchange(), func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/exchange", nil))
	assert.Equal(t, http.StatusForbidden, w.Code, "旧 API Key 通道（无 OIDC identity）必须 403")
}

func TestRequireExternalExchange_ForbidsPersonSession(t *testing.T) {
	r := exchangeTestRouter(&contract.Identity{PersonID: "person-1", TenantID: "tenant-om"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/exchange", nil))
	assert.Equal(t, http.StatusForbidden, w.Code, "自然人会话不应调 exchange")
}

func TestRequireExternalExchange_ForbidsMachineWithoutScope(t *testing.T) {
	r := exchangeTestRouter(&contract.Identity{IsMachine: true, TenantID: "tenant-om", Scopes: []string{"directory.read"}})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/exchange", nil))
	assert.Equal(t, http.StatusForbidden, w.Code, "机器令牌没有 external:exchange scope 应 403")
}

func TestRequireExternalExchange_AllowsMachineWithScope(t *testing.T) {
	r := exchangeTestRouter(&contract.Identity{IsMachine: true, TenantID: "tenant-om", Scopes: []string{"external:exchange"}})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/exchange", nil))
	assert.Equal(t, http.StatusOK, w.Code, "带 external:exchange scope 的机器令牌应放行")
}

func TestRequireExternalExchange_ForbidsTenantMismatch(t *testing.T) {
	r := exchangeTestRouter(&contract.Identity{IsMachine: true, TenantID: "tenant-om", Scopes: []string{"external:exchange"}})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/exchange", strings.NewReader(`{"issuer":"x","externalSubject":"s","tenantId":"tenant-other"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code, "令牌 tenant_id 与显式目标租户不一致应 403")
}

func TestRequireExternalExchange_AllowsMatchingTenant(t *testing.T) {
	r := exchangeTestRouter(&contract.Identity{IsMachine: true, TenantID: "tenant-om", Scopes: []string{"external:exchange"}})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/exchange", strings.NewReader(`{"issuer":"x","externalSubject":"s","tenantId":"tenant-om"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code, "令牌 tenant_id 与目标租户一致应放行")
}
