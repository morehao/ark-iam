package ctroauthgrant

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/dto/dtooauthgrant"
	"github.com/morehao/ark-iam/apps/auth/service/svcoauthas"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// OAuthGrantCtr 个人中心「我的授权」控制器（/v1/auth/me/oauth-grants）。
type OAuthGrantCtr interface {
	ListMy(ctx *gin.Context)
	GetMy(ctx *gin.Context)
	RevokeMy(ctx *gin.Context)
}

type oauthGrantCtr struct {
	svc *svcoauthas.Service
}

var _ OAuthGrantCtr = (*oauthGrantCtr)(nil)

func NewOAuthGrantCtr(db gormdao.DBGetter) OAuthGrantCtr {
	return &oauthGrantCtr{svc: svcoauthas.NewService(db)}
}

// @Tags MCP授权
// @Summary 我的授权列表（当前自然人，跨租户；可按租户/资源/状态/关键字筛选）
// @accept application/json
// @Produce application/json
// @Param req query dtooauthgrant.OAuthGrantListReq true "我的授权查询"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthgrant.OAuthGrantListResp}
// @Router /v1/auth/me/oauth-grants [get]
func (ctr *oauthGrantCtr) ListMy(ctx *gin.Context) {
	var req dtooauthgrant.OAuthGrantListReq
	if err := ctx.ShouldBindQuery(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	req.Operator = identity.OperatorFromGin(ctx)
	res, err := ctr.svc.ListMyGrants(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags MCP授权
// @Summary 我的授权详情（仅本人；含关联协议 requestID）
// @accept application/json
// @Produce application/json
// @Param grantID path string true "授权ID"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthgrant.OAuthGrantDetailResp}
// @Router /v1/auth/me/oauth-grants/{grantID} [get]
func (ctr *oauthGrantCtr) GetMy(ctx *gin.Context) {
	var req dtooauthgrant.OAuthGrantDetailReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.svc.GetMyGrant(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags MCP授权
// @Summary 撤销我的授权（仅本人；撤销后旧 refresh 立即被拒，已签发访问令牌最迟 exp 失效）
// @accept application/json
// @Produce application/json
// @Param grantID path string true "授权ID"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthgrant.OAuthGrantRevokeResp}
// @Router /v1/auth/me/oauth-grants/{grantID}/revoke [post]
func (ctr *oauthGrantCtr) RevokeMy(ctx *gin.Context) {
	var req dtooauthgrant.OAuthGrantRevokeReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := gincontext.BindPathParams(ctx, &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.svc.RevokeMyGrant(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}
