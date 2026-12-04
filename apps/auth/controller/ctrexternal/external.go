// SPDX-License-Identifier: AGPL-3.0-only

package ctrexternal

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/dto/dtoexternal"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// ExternalCtr 是外部主体换取入口控制器（服务端到服务端）。
type ExternalCtr interface {
	Exchange(ctx *gin.Context)
}

type externalCtr struct {
	exchangeSvc svcoidc.ExternalExchangeSvc
}

var _ ExternalCtr = (*externalCtr)(nil)

// NewExternalCtr 构造外部主体换取控制器；provider 为进程内 OP provider（供 op 签发 token）。
func NewExternalCtr(db gormdao.DBGetter, provider *svcoidc.OIDCProvider) ExternalCtr {
	return &externalCtr{
		exchangeSvc: svcoidc.NewExternalExchangeSvc(db, provider),
	}
}

// @Tags 认证
// @Summary 外部主体换取统一账号并签发 access token（仅服务端机器调用）
// @accept application/json
// @Produce application/json
// @Param req body dtoexternal.ExternalExchangeReq true "外部主体换取请求"
// @Success 200 {object} gincontext.DtoRender{data=dtoexternal.ExternalExchangeResp}
// @Router /v1/auth/external/exchange [post]
func (ctr *externalCtr) Exchange(ctx *gin.Context) {
	var req dtoexternal.ExternalExchangeReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	// 身份填进 DTO（客户端不可伪造），再把纯 ctx 交给 service。
	req.Operator = identity.OperatorFromGin(ctx)
	res, err := ctr.exchangeSvc.Exchange(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}
