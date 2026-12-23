package ctrapiresource

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapiresource"
	"github.com/morehao/ark-iam/apps/platformadmin/service/svcapiresource"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

type APIResourceCtr interface {
	List(ctx *gin.Context)
	Create(ctx *gin.Context)
	Update(ctx *gin.Context)
}

type apiResourceCtr struct {
	svc svcapiresource.APIResourceSvc
}

var _ APIResourceCtr = (*apiResourceCtr)(nil)

func NewAPIResourceCtr(db gormdao.DBGetter) APIResourceCtr {
	return &apiResourceCtr{svc: svcapiresource.NewAPIResourceSvc(db)}
}

// @Tags API资源
// @Summary API 资源列表
// @accept application/json
// @Produce application/json
// @Param req query dtoapiresource.APIResourceListReq true "API资源列表查询"
// @Success 200 {object} gincontext.DtoRender{data=dtoapiresource.APIResourceListResp}
// @Router /v1/platform/api-resources [get]
func (ctr *apiResourceCtr) List(ctx *gin.Context) {
	var req dtoapiresource.APIResourceListReq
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

// @Tags API资源
// @Summary 创建 API 资源
// @accept application/json
// @Produce application/json
// @Param req body dtoapiresource.APIResourceCreateReq true "创建API资源"
// @Success 200 {object} gincontext.DtoRender{data=dtoapiresource.APIResourceCreateResp}
// @Router /v1/platform/api-resources [post]
func (ctr *apiResourceCtr) Create(ctx *gin.Context) {
	var req dtoapiresource.APIResourceCreateReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.svc.Create(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags API资源
// @Summary 修改 API 资源（改名/状态）
// @accept application/json
// @Produce application/json
// @Param apiResourceID path string true "API资源ID"
// @Param req body dtoapiresource.APIResourceUpdateReq true "修改API资源"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/api-resources/{apiResourceID} [put]
func (ctr *apiResourceCtr) Update(ctx *gin.Context) {
	var req dtoapiresource.APIResourceUpdateReq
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
