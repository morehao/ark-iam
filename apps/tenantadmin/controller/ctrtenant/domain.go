package ctrtenant

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// DomainCtr 租户端域名/证书只读展示（v3 §5.6，本期不做自助建域）。
type DomainCtr interface {
	PageList(ctx *gin.Context)
}

type domainCtr struct {
	domainSvc svctenant.DomainSvc
}

var _ DomainCtr = (*domainCtr)(nil)

// NewDomainCtr 构造租户端域名只读控制器。
func NewDomainCtr(db gormdao.DBGetter) DomainCtr {
	return &domainCtr{domainSvc: svctenant.NewDomainSvc(db)}
}

// @Tags 域名
// @Summary 只读查询本租户域名/证书状态
// @accept application/json
// @Produce application/json
// @Param req query dtotenant.DomainPageListReq true "分页"
// @Success 200 {object} gincontext.DtoRender{data=dtotenant.DomainPageListResp}
// @Router /v1/tenant/domains [get]
func (ctr *domainCtr) PageList(ctx *gin.Context) {
	var req dtotenant.DomainPageListReq
	if err := ctx.ShouldBindQuery(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	req.Operator = identity.OperatorFromGin(ctx)
	res, err := ctr.domainSvc.PageList(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}
