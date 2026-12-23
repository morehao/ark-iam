package ctrtenant

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

type TenantAPIResourceCtr interface {
	List(ctx *gin.Context)
}

type tenantAPIResourceCtr struct {
	svc svctenant.TenantAPIResourceSvc
}

var _ TenantAPIResourceCtr = (*tenantAPIResourceCtr)(nil)

func NewTenantAPIResourceCtr(db gormdao.DBGetter) TenantAPIResourceCtr {
	return &tenantAPIResourceCtr{svc: svctenant.NewTenantAPIResourceSvc(db)}
}

// @Tags 服务账号
// @Summary 租户可授权 API 资源目录
// @accept application/json
// @Produce application/json
// @Param req query dtotenant.TenantAPIResourceListReq true "资源目录查询"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.TenantAPIResourceListResp}
// @Router /v1/tenant/api-resources [get]
func (ctr *tenantAPIResourceCtr) List(ctx *gin.Context) {
	var req dtotenant.TenantAPIResourceListReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindQuery(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.svc.List(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}
