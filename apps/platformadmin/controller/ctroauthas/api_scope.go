package ctroauthas

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/apps/platformadmin/service/svcoauthas"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// APIScopeCtr 平台台 API 资源 scope 定义控制器（/v1/platform/api-resources/{apiResourceID}/scopes）。
type APIScopeCtr interface {
	List(ctx *gin.Context)
	Create(ctx *gin.Context)
	Update(ctx *gin.Context)
	Delete(ctx *gin.Context)
}

type apiScopeCtr struct {
	svc svcoauthas.APIScopeSvc
}

var _ APIScopeCtr = (*apiScopeCtr)(nil)

func NewAPIScopeCtr(db gormdao.DBGetter) APIScopeCtr {
	return &apiScopeCtr{svc: svcoauthas.NewAPIScopeSvc(db)}
}

// @Tags API资源
// @Summary API 资源 scope 定义列表
// @accept application/json
// @Produce application/json
// @Param apiResourceID path string true "API资源ID"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.APIScopeListResp}
// @Router /v1/platform/api-resources/{apiResourceID}/scopes [get]
func (ctr *apiScopeCtr) List(ctx *gin.Context) {
	var req dtooauthas.APIScopeListReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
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
// @Summary 新增 API 资源 scope 定义
// @accept application/json
// @Produce application/json
// @Param apiResourceID path string true "API资源ID"
// @Param req body dtooauthas.APIScopeCreateReq true "新增 scope"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.APIScopeCreateResp}
// @Router /v1/platform/api-resources/{apiResourceID}/scopes [post]
func (ctr *apiScopeCtr) Create(ctx *gin.Context) {
	var req dtooauthas.APIScopeCreateReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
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
	gincontext.Success(ctx, res)
}

// @Tags API资源
// @Summary 编辑 / 启停 API 资源 scope（code 不可改；停用收缩已有同意并 version+1）
// @accept application/json
// @Produce application/json
// @Param apiResourceID path string true "API资源ID"
// @Param scopeID path string true "scope ID"
// @Param req body dtooauthas.APIScopeUpdateReq true "编辑 scope"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/api-resources/{apiResourceID}/scopes/{scopeID} [put]
func (ctr *apiScopeCtr) Update(ctx *gin.Context) {
	var req dtooauthas.APIScopeUpdateReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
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

// @Tags API资源
// @Summary 删除 API 资源 scope（同事务从 active grant 移除并 version+1）
// @accept application/json
// @Produce application/json
// @Param apiResourceID path string true "API资源ID"
// @Param scopeID path string true "scope ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/api-resources/{apiResourceID}/scopes/{scopeID} [delete]
func (ctr *apiScopeCtr) Delete(ctx *gin.Context) {
	var req dtooauthas.APIScopeDeleteReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.svc.Delete(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, nil)
}
