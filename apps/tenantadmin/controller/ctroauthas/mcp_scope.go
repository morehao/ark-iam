package ctroauthas

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// McpScopeCtr 租户台资源 scope 定义控制器（/v1/tenant/mcp-resources/{resourceID}/scopes）。
type McpScopeCtr interface {
	List(ctx *gin.Context)
	Create(ctx *gin.Context)
	Update(ctx *gin.Context)
	Delete(ctx *gin.Context)
}

type mcpScopeCtr struct {
	svc svctenant.McpScopeSvc
}

var _ McpScopeCtr = (*mcpScopeCtr)(nil)

func NewMcpScopeCtr(db gormdao.DBGetter) McpScopeCtr {
	return &mcpScopeCtr{svc: svctenant.NewMcpScopeSvc(db)}
}

// @Tags MCP授权
// @Summary 资源 scope 定义列表
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.McpScopeListResp}
// @Router /v1/tenant/mcp-resources/{resourceID}/scopes [get]
func (ctr *mcpScopeCtr) List(ctx *gin.Context) {
	var req dtotenant.McpScopeListReq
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

// @Tags MCP授权
// @Summary 新增资源 scope 定义（code 资源内唯一；受每资源 scope 配额限制）
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Param req body dtotenant.McpScopeCreateReq true "新增 scope"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.McpScopeCreateResp}
// @Router /v1/tenant/mcp-resources/{resourceID}/scopes [post]
func (ctr *mcpScopeCtr) Create(ctx *gin.Context) {
	var req dtotenant.McpScopeCreateReq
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

// @Tags MCP授权
// @Summary 编辑 / 启停资源 scope（code 不可改；停用会收缩已有同意并 version+1）
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Param scopeID path string true "scope ID"
// @Param req body dtotenant.McpScopeUpdateReq true "编辑 scope"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/mcp-resources/{resourceID}/scopes/{scopeID} [put]
func (ctr *mcpScopeCtr) Update(ctx *gin.Context) {
	var req dtotenant.McpScopeUpdateReq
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
// @Summary 删除资源 scope 定义（同事务从 active grant 移除该 scope 并 version+1）
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Param scopeID path string true "scope ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/mcp-resources/{resourceID}/scopes/{scopeID} [delete]
func (ctr *mcpScopeCtr) Delete(ctx *gin.Context) {
	var req dtotenant.McpScopeDeleteReq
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
