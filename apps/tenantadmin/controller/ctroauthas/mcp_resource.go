package ctroauthas

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// McpResourceCtr 租户台自有 MCP 资源控制器（/v1/tenant/mcp-resources）。
type McpResourceCtr interface {
	PageList(ctx *gin.Context)
	Detail(ctx *gin.Context)
	Create(ctx *gin.Context)
	Update(ctx *gin.Context)
	UpdateStatus(ctx *gin.Context)
	Delete(ctx *gin.Context)
}

type mcpResourceCtr struct {
	svc svctenant.McpResourceSvc
}

var _ McpResourceCtr = (*mcpResourceCtr)(nil)

func NewMcpResourceCtr(db gormdao.DBGetter) McpResourceCtr {
	return &mcpResourceCtr{svc: svctenant.NewMcpResourceSvc(db)}
}

// @Tags MCP授权
// @Summary 本租户自有 MCP 资源列表（含 scope / 验证状态 / 订阅数）
// @accept application/json
// @Produce application/json
// @Param req query dtotenant.McpResourceListReq true "资源查询"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.McpResourceListResp}
// @Router /v1/tenant/mcp-resources [get]
func (ctr *mcpResourceCtr) PageList(ctx *gin.Context) {
	var req dtotenant.McpResourceListReq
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

// @Tags MCP授权
// @Summary 自有 MCP 资源详情
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.McpResourceItem}
// @Router /v1/tenant/mcp-resources/{resourceID} [get]
func (ctr *mcpResourceCtr) Detail(ctx *gin.Context) {
	var req dtotenant.McpResourceDetailReq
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

// @Tags MCP授权
// @Summary 登记 MCP 资源（待域名验证 + 初始停用；须绑定本租户启用应用）
// @accept application/json
// @Produce application/json
// @Param req body dtotenant.McpResourceCreateReq true "登记资源"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.McpResourceCreateResp}
// @Router /v1/tenant/mcp-resources [post]
func (ctr *mcpResourceCtr) Create(ctx *gin.Context) {
	var req dtotenant.McpResourceCreateReq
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

// @Tags MCP授权
// @Summary 编辑自有 MCP 资源（名称 / 同意页品牌字段；audience、appID 不可改）
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Param req body dtotenant.McpResourceUpdateReq true "编辑资源"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/mcp-resources/{resourceID} [put]
func (ctr *mcpResourceCtr) Update(ctx *gin.Context) {
	var req dtotenant.McpResourceUpdateReq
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

// @Tags MCP授权
// @Summary 启停自有 MCP 资源（停用：同事务撤销该资源下全部授权并失效刷新族）
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Param req body dtotenant.McpResourceStatusUpdateReq true "启停资源"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/mcp-resources/{resourceID}/status [patch]
func (ctr *mcpResourceCtr) UpdateStatus(ctx *gin.Context) {
	var req dtotenant.McpResourceStatusUpdateReq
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

// @Tags MCP授权
// @Summary 删除自有 MCP 资源（同事务撤销授权并软删 scope）
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/mcp-resources/{resourceID} [delete]
func (ctr *mcpResourceCtr) Delete(ctx *gin.Context) {
	var req dtotenant.McpResourceDeleteReq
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
