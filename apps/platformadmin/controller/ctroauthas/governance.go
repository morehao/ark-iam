package ctroauthas

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/apps/platformadmin/service/svcoauthas"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// QuotaCtr 平台授权配额控制器（/v1/platform/oauth-quota）。
type QuotaCtr interface {
	Get(ctx *gin.Context)
}

type quotaCtr struct {
	svc svcoauthas.OAuthQuotaSvc
}

var _ QuotaCtr = (*quotaCtr)(nil)

func NewQuotaCtr(db gormdao.DBGetter) QuotaCtr {
	return &quotaCtr{svc: svcoauthas.NewOAuthQuotaSvc(db)}
}

// @Tags MCP授权治理
// @Summary 平台授权配额（CIMD 抓取约束 / 每租户资源上限 / 每资源 scope 上限）
// @accept application/json
// @Produce application/json
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.OAuthQuotaResp}
// @Router /v1/platform/oauth-quota [get]
func (ctr *quotaCtr) Get(ctx *gin.Context) {
	res, err := ctr.svc.Get(ctx.Request.Context())
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// OAuthAuditLogCtr 平台授权审计控制器（/v1/platform/oauth-audit-logs）。
type OAuthAuditLogCtr interface {
	PageList(ctx *gin.Context)
}

type oauthAuditLogCtr struct {
	svc svcoauthas.OAuthAuditLogSvc
}

var _ OAuthAuditLogCtr = (*oauthAuditLogCtr)(nil)

func NewOAuthAuditLogCtr(db gormdao.DBGetter) OAuthAuditLogCtr {
	return &oauthAuditLogCtr{svc: svcoauthas.NewOAuthAuditLogSvc(db)}
}

// @Tags MCP授权治理
// @Summary 授权审计列表（consent / deny / revoke / 管理动作；不含原始凭证）
// @accept application/json
// @Produce application/json
// @Param req query dtooauthas.OAuthAuditLogListReq true "授权审计查询"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.OAuthAuditLogListResp}
// @Router /v1/platform/oauth-audit-logs [get]
func (ctr *oauthAuditLogCtr) PageList(ctx *gin.Context) {
	var req dtooauthas.OAuthAuditLogListReq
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

// PlatformOAuthGrantCtr 平台兜底撤销控制器（/v1/platform/oauth-grants/revoke）。
type PlatformOAuthGrantCtr interface {
	Revoke(ctx *gin.Context)
}

type platformOAuthGrantCtr struct {
	svc svcoauthas.PlatformGrantSvc
}

var _ PlatformOAuthGrantCtr = (*platformOAuthGrantCtr)(nil)

func NewPlatformOAuthGrantCtr(db gormdao.DBGetter) PlatformOAuthGrantCtr {
	return &platformOAuthGrantCtr{svc: svcoauthas.NewPlatformGrantSvc(db)}
}

// @Tags MCP授权治理
// @Summary 平台兜底撤销（跨租户按条件批量撤销；至少填写一个条件）
// @accept application/json
// @Produce application/json
// @Param req body dtooauthas.OAuthGrantRevokeReq true "兜底撤销条件"
// @Success 200 {object} gincontext.DtoRender{data=dtooauthas.OAuthGrantRevokeResp}
// @Router /v1/platform/oauth-grants/revoke [post]
func (ctr *platformOAuthGrantCtr) Revoke(ctx *gin.Context) {
	var req dtooauthas.OAuthGrantRevokeReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindJSON(&req); err != nil {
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
