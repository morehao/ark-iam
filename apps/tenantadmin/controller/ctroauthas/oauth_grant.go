package ctroauthas

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// OAuthGrantCtr 租户台授权记录控制器（/v1/tenant/oauth-grants）。
type OAuthGrantCtr interface {
	PageList(ctx *gin.Context)
	Detail(ctx *gin.Context)
	Revoke(ctx *gin.Context)
	RevokeByResource(ctx *gin.Context)
}

type oauthGrantCtr struct {
	svc svctenant.TenantOAuthGrantSvc
}

var _ OAuthGrantCtr = (*oauthGrantCtr)(nil)

func NewOAuthGrantCtr(db gormdao.DBGetter) OAuthGrantCtr {
	return &oauthGrantCtr{svc: svctenant.NewTenantOAuthGrantSvc(db)}
}

// @Tags MCP授权
// @Summary 租户授权记录列表（含已撤销；按授权时间倒序）
// @accept application/json
// @Produce application/json
// @Param req query dtotenant.TenantOAuthGrantListReq true "授权记录查询"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.TenantOAuthGrantListResp}
// @Router /v1/tenant/oauth-grants [get]
func (ctr *oauthGrantCtr) PageList(ctx *gin.Context) {
	var req dtotenant.TenantOAuthGrantListReq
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
// @Summary 租户授权详情（含关联协议 requestID；跨租户按不存在处理）
// @accept application/json
// @Produce application/json
// @Param grantID path string true "授权ID"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.TenantOAuthGrantDetailResp}
// @Router /v1/tenant/oauth-grants/{grantID} [get]
func (ctr *oauthGrantCtr) Detail(ctx *gin.Context) {
	var req dtotenant.TenantOAuthGrantDetailReq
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
// @Summary 租户管理员按条撤销授权（幂等；刷新族立即失效）
// @accept application/json
// @Produce application/json
// @Param grantID path string true "授权ID"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.TenantOAuthGrantRevokeResp}
// @Router /v1/tenant/oauth-grants/{grantID}/revoke [post]
func (ctr *oauthGrantCtr) Revoke(ctx *gin.Context) {
	var req dtotenant.TenantOAuthGrantRevokeReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.svc.Revoke(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags MCP授权
// @Summary 按资源整体撤销本租户授权（不影响其他租户）
// @accept application/json
// @Produce application/json
// @Param req body dtotenant.TenantOAuthGrantRevokeByResourceReq true "按资源撤销"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.TenantOAuthGrantRevokeResp}
// @Router /v1/tenant/oauth-grants/revoke-by-resource [post]
func (ctr *oauthGrantCtr) RevokeByResource(ctx *gin.Context) {
	var req dtotenant.TenantOAuthGrantRevokeByResourceReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.svc.RevokeByResource(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}
