package ctroauthas

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// SubscriptionCtr 租户台资源目录 / 订阅控制器（/v1/tenant/api-resource-subscriptions）。
type SubscriptionCtr interface {
	Directory(ctx *gin.Context)
	Subscribe(ctx *gin.Context)
	Unsubscribe(ctx *gin.Context)
}

type subscriptionCtr struct {
	svc svctenant.TenantAPIResourceSubscriptionSvc
}

var _ SubscriptionCtr = (*subscriptionCtr)(nil)

func NewSubscriptionCtr(db gormdao.DBGetter) SubscriptionCtr {
	return &subscriptionCtr{svc: svctenant.NewTenantAPIResourceSubscriptionSvc(db)}
}

// @Tags MCP授权
// @Summary 可订阅 MCP 资源目录（含本租户订阅状态 / scope / 订阅数）
// @accept application/json
// @Produce application/json
// @Param req query dtotenant.TenantAPIResourceDirectoryReq true "目录查询"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.TenantAPIResourceDirectoryResp}
// @Router /v1/tenant/api-resource-subscriptions [get]
func (ctr *subscriptionCtr) Directory(ctx *gin.Context) {
	var req dtotenant.TenantAPIResourceDirectoryReq
	if err := ctx.ShouldBindQuery(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	req.Operator = identity.OperatorFromGin(ctx)
	res, err := ctr.svc.Directory(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags MCP授权
// @Summary 订阅 MCP 资源（不授予任何具体 scope；幂等）
// @accept application/json
// @Produce application/json
// @Param req body dtotenant.TenantAPIResourceSubscribeReq true "订阅资源"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/api-resource-subscriptions [post]
func (ctr *subscriptionCtr) Subscribe(ctx *gin.Context) {
	var req dtotenant.TenantAPIResourceSubscribeReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.svc.Subscribe(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, nil)
}

// @Tags MCP授权
// @Summary 取消订阅（幂等；同事务撤销本租户该资源下全部授权）
// @accept application/json
// @Produce application/json
// @Param resourceID path string true "资源ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /v1/tenant/api-resource-subscriptions/{resourceID} [delete]
func (ctr *subscriptionCtr) Unsubscribe(ctx *gin.Context) {
	var req dtotenant.TenantAPIResourceUnsubscribeReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.svc.Unsubscribe(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, nil)
}
