package ctroauthas

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/apps/platformadmin/service/svcoauthas"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// TrustDomainCtr 平台信任域控制器（/v1/platform/oauth-trust-domains）。
type TrustDomainCtr interface {
	PageList(ctx *gin.Context)
	Detail(ctx *gin.Context)
	Create(ctx *gin.Context)
	Update(ctx *gin.Context)
	UpdateStatus(ctx *gin.Context)
	Delete(ctx *gin.Context)
}

type trustDomainCtr struct {
	svc svcoauthas.TrustDomainSvc
}

var _ TrustDomainCtr = (*trustDomainCtr)(nil)

func NewTrustDomainCtr(db gormdao.DBGetter) TrustDomainCtr {
	return &trustDomainCtr{svc: svcoauthas.NewTrustDomainSvc(db)}
}

// @Tags MCP授权治理
// @Summary 平台信任域列表（CIMD 来源 / 资源共享域）
// @accept application/json
// @Produce application/json
// @Param req query dtooauthas.TrustDomainListReq true "信任域查询"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.TrustDomainListResp}
// @Router /v1/platform/oauth-trust-domains [get]
func (ctr *trustDomainCtr) PageList(ctx *gin.Context) {
	var req dtooauthas.TrustDomainListReq
	if err := ctx.ShouldBindQuery(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	req.Operator = identity.OperatorFromGin(ctx)
	res, err := ctr.svc.PageList(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags MCP授权治理
// @Summary 平台信任域详情
// @accept application/json
// @Produce application/json
// @Param trustDomainID path string true "信任域ID"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.TrustDomainItem}
// @Router /v1/platform/oauth-trust-domains/{trustDomainID} [get]
func (ctr *trustDomainCtr) Detail(ctx *gin.Context) {
	var req dtooauthas.TrustDomainDetailReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.svc.Detail(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags MCP授权治理
// @Summary 新增平台信任域（(domain, purpose) 唯一）
// @accept application/json
// @Produce application/json
// @Param req body dtooauthas.TrustDomainCreateReq true "新增信任域"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.TrustDomainCreateResp}
// @Router /v1/platform/oauth-trust-domains [post]
func (ctr *trustDomainCtr) Create(ctx *gin.Context) {
	var req dtooauthas.TrustDomainCreateReq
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

// @Tags MCP授权治理
// @Summary 编辑平台信任域
// @accept application/json
// @Produce application/json
// @Param trustDomainID path string true "信任域ID"
// @Param req body dtooauthas.TrustDomainUpdateReq true "编辑信任域"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/oauth-trust-domains/{trustDomainID} [put]
func (ctr *trustDomainCtr) Update(ctx *gin.Context) {
	var req dtooauthas.TrustDomainUpdateReq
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

// @Tags MCP授权治理
// @Summary 启停平台信任域
// @accept application/json
// @Produce application/json
// @Param trustDomainID path string true "信任域ID"
// @Param req body dtooauthas.TrustDomainStatusUpdateReq true "启停信任域"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/oauth-trust-domains/{trustDomainID}/status [patch]
func (ctr *trustDomainCtr) UpdateStatus(ctx *gin.Context) {
	var req dtooauthas.TrustDomainStatusUpdateReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.svc.UpdateStatus(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, nil)
}

// @Tags MCP授权治理
// @Summary 删除平台信任域（软删后同 (domain, purpose) 可重建）
// @accept application/json
// @Produce application/json
// @Param trustDomainID path string true "信任域ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/oauth-trust-domains/{trustDomainID} [delete]
func (ctr *trustDomainCtr) Delete(ctx *gin.Context) {
	var req dtooauthas.TrustDomainDeleteReq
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
