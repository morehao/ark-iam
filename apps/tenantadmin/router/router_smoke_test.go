package router

import (
	"context"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// TestRegisterAllRoutes 全量注册租户管理路由（经 Registry），验证无重复/冲突路由。
func TestRegisterAllRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	rg := engine.Group("/v1/tenant")
	db := func(context.Context) *gorm.DB { return nil }
	for _, fn := range Registry {
		fn(rg, db)
	}
	routes := map[string]bool{}
	for _, r := range engine.Routes() {
		routes[r.Method+" "+r.Path] = true
	}
	for _, want := range []string{
		"POST /v1/tenant/machine-users/:machineUserID/credentials",
		"GET /v1/tenant/machine-users/:machineUserID/credentials",
		"POST /v1/tenant/machine-users/:machineUserID/credentials/:credentialID/revoke",
		"GET /v1/tenant/machine-users/:machineUserID/scopes",
		"PUT /v1/tenant/machine-users/:machineUserID/scopes",
		"GET /v1/tenant/api-resources",
	} {
		if !routes[want] {
			t.Errorf("缺路由 %s", want)
		}
	}
	for route := range routes {
		if strings.Contains(route, "/v1/tenant/api-keys") {
			t.Errorf("旧 API Key 路由不应存在: %s", route)
		}
	}
}
