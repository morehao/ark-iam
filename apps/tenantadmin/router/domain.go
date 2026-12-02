package router

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/controller/ctrtenant"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// tenantDomainRouter 租户端域名/证书只读查询（v3 §5.6；只读展示，不做自助建域）。
func tenantDomainRouter(rg *gin.RouterGroup, db gormdao.DBGetter) {
	domainCtr := ctrtenant.NewDomainCtr(db)
	rg.GET("/domains", domainCtr.PageList)
}
