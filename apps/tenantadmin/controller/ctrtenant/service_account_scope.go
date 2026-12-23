package ctrtenant

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

type ServiceAccountScopeCtr interface {
	List(ctx *gin.Context)
	Update(ctx *gin.Context)
}

type serviceAccountScopeCtr struct {
	svc svctenant.ServiceAccountScopeSvc
}

var _ ServiceAccountScopeCtr = (*serviceAccountScopeCtr)(nil)

func NewServiceAccountScopeCtr(db gormdao.DBGetter) ServiceAccountScopeCtr {
	return &serviceAccountScopeCtr{svc: svctenant.NewServiceAccountScopeSvc(db)}
}

// @Tags 服务账号
// @Summary 服务账号 scope 授权回显
// @accept application/json
// @Produce application/json
// @Param machineUserID path string true "服务账号ID"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.MachineUserScopeListResp}
// @Router /v1/tenant/machine-users/{machineUserID}/scopes [get]
func (ctr *serviceAccountScopeCtr) List(ctx *gin.Context) {
	var req dtotenant.MachineUserScopeListReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindUri(&req); err != nil {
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

// @Tags 服务账号
// @Summary 全量替换服务账号 scope 授权
// @accept application/json
// @Produce application/json
// @Param machineUserID path string true "服务账号ID"
// @Param req body dtotenant.MachineUserScopeUpdateReq true "scope 授权全量替换"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/machine-users/{machineUserID}/scopes [put]
func (ctr *serviceAccountScopeCtr) Update(ctx *gin.Context) {
	var req dtotenant.MachineUserScopeUpdateReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindUri(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.svc.Update(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, nil)
}
