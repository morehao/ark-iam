package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/controller/ctrtenant"
	"github.com/morehao/golib/dbaccess/gormdao"
)

func serviceAccountCredentialRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	ctr := ctrtenant.NewServiceAccountCredentialCtr(db)
	rg.POST("/machine-users/:machineUserID/credentials", ctr.Create)
	rg.GET("/machine-users/:machineUserID/credentials", ctr.List)
	rg.POST("/machine-users/:machineUserID/credentials/:credentialID/revoke", ctr.Revoke)
}

func serviceAccountScopeRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	ctr := ctrtenant.NewServiceAccountScopeCtr(db)
	rg.GET("/machine-users/:machineUserID/scopes", ctr.List)
	rg.PUT("/machine-users/:machineUserID/scopes", ctr.Update)
}

func tenantAPIResourceRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	ctr := ctrtenant.NewTenantAPIResourceCtr(db)
	rg.GET("/api-resources", ctr.List)
}
