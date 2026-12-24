package ctroauthas

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/apps/platformadmin/service/svcoauthas"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// CIMDPolicyCtr CIMD → 旧 OIDC 策略绑定控制器（/v1/platform/oauth-cimd-policies）。
type CIMDPolicyCtr interface {
	PageList(ctx *gin.Context)
	Detail(ctx *gin.Context)
	Create(ctx *gin.Context)
	Update(ctx *gin.Context)
	UpdateStatus(ctx *gin.Context)
	Delete(ctx *gin.Context)
}

type cimdPolicyCtr struct {
	svc svcoauthas.CIMDPolicySvc
}

var _ CIMDPolicyCtr = (*cimdPolicyCtr)(nil)

func NewCIMDPolicyCtr(db gormdao.DBGetter) CIMDPolicyCtr {
	return &cimdPolicyCtr{svc: svcoauthas.NewCIMDPolicySvc(db)}
}

// @Tags MCP授权治理
// @Summary CIMD → 旧 OIDC 显式策略绑定列表（无行/停用即拒绝）
// @accept application/json
// @Produce application/json
// @Param req query dtooauthas.CIMDPolicyListReq true "策略绑定查询"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.CIMDPolicyListResp}
// @Router /v1/platform/oauth-cimd-policies [get]
func (ctr *cimdPolicyCtr) PageList(ctx *gin.Context) {
	var req dtooauthas.CIMDPolicyListReq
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
// @Summary CIMD 策略绑定详情
// @accept application/json
// @Produce application/json
// @Param policyID path string true "策略绑定ID"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.CIMDPolicyItem}
// @Router /v1/platform/oauth-cimd-policies/{policyID} [get]
func (ctr *cimdPolicyCtr) Detail(ctx *gin.Context) {
	var req dtooauthas.CIMDPolicyDetailReq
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
// @Summary 新增 CIMD 策略绑定（复用 application_client 配置，不复制其字段）
// @accept application/json
// @Produce application/json
// @Param req body dtooauthas.CIMDPolicyCreateReq true "新增策略绑定"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.CIMDPolicyCreateResp}
// @Router /v1/platform/oauth-cimd-policies [post]
func (ctr *cimdPolicyCtr) Create(ctx *gin.Context) {
	var req dtooauthas.CIMDPolicyCreateReq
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
// @Summary 编辑 CIMD 策略绑定
// @accept application/json
// @Produce application/json
// @Param policyID path string true "策略绑定ID"
// @Param req body dtooauthas.CIMDPolicyUpdateReq true "编辑策略绑定"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/oauth-cimd-policies/{policyID} [put]
func (ctr *cimdPolicyCtr) Update(ctx *gin.Context) {
	var req dtooauthas.CIMDPolicyUpdateReq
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
// @Summary 启停 CIMD 策略绑定
// @accept application/json
// @Produce application/json
// @Param policyID path string true "策略绑定ID"
// @Param req body dtooauthas.CIMDPolicyStatusUpdateReq true "启停策略绑定"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/oauth-cimd-policies/{policyID}/status [patch]
func (ctr *cimdPolicyCtr) UpdateStatus(ctx *gin.Context) {
	var req dtooauthas.CIMDPolicyStatusUpdateReq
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
// @Summary 删除 CIMD 策略绑定（软删后同 client_id 可重建）
// @accept application/json
// @Produce application/json
// @Param policyID path string true "策略绑定ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/platform/oauth-cimd-policies/{policyID} [delete]
func (ctr *cimdPolicyCtr) Delete(ctx *gin.Context) {
	var req dtooauthas.CIMDPolicyDeleteReq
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
