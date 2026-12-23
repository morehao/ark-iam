package ctrtenant

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

type ServiceAccountCredentialCtr interface {
	Create(ctx *gin.Context)
	List(ctx *gin.Context)
	Revoke(ctx *gin.Context)
}

type serviceAccountCredentialCtr struct {
	svc svctenant.ServiceAccountCredentialSvc
}

var _ ServiceAccountCredentialCtr = (*serviceAccountCredentialCtr)(nil)

func NewServiceAccountCredentialCtr(db gormdao.DBGetter) ServiceAccountCredentialCtr {
	return &serviceAccountCredentialCtr{svc: svctenant.NewServiceAccountCredentialSvc(db)}
}

// @Tags 服务账号
// @Summary 创建服务账号凭据
// @accept application/json
// @Produce application/json
// @Param machineUserID path string true "服务账号ID"
// @Param req body dtotenant.MachineUserCredentialCreateReq true "创建服务账号凭据"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.MachineUserCredentialCreateResp}
// @Router /v1/tenant/machine-users/{machineUserID}/credentials [post]
func (ctr *serviceAccountCredentialCtr) Create(ctx *gin.Context) {
	var req dtotenant.MachineUserCredentialCreateReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindUri(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.svc.Create(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	// 创建凭据的响应（含一次性 secret）不得被缓存（RFC 6749 §5.1）。
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	gincontext.Success(ctx, res)
}

// @Tags 服务账号
// @Summary 服务账号凭据列表
// @accept application/json
// @Produce application/json
// @Param machineUserID path string true "服务账号ID"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.MachineUserCredentialListResp}
// @Router /v1/tenant/machine-users/{machineUserID}/credentials [get]
func (ctr *serviceAccountCredentialCtr) List(ctx *gin.Context) {
	var req dtotenant.MachineUserCredentialListReq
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
// @Summary 撤销服务账号凭据(幂等)
// @accept application/json
// @Produce application/json
// @Param machineUserID path string true "服务账号ID"
// @Param credentialID path string true "凭据ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/machine-users/{machineUserID}/credentials/{credentialID}/revoke [post]
func (ctr *serviceAccountCredentialCtr) Revoke(ctx *gin.Context) {
	var req dtotenant.MachineUserCredentialRevokeReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindUri(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.svc.Revoke(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, nil)
}
