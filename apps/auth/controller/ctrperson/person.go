package ctrperson

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/dto/dtoperson"
	"github.com/morehao/ark-iam/apps/auth/service/svcperson"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/dbaccess/gormdao"
)

type PersonCtr interface {
	Detail(ctx *gin.Context)
	UpdatePassword(ctx *gin.Context)
	SendEmailVerification(ctx *gin.Context)
	ConfirmEmailVerification(ctx *gin.Context)
}

type personCtr struct {
	personSvc svcperson.PersonProfileSvc
}

var _ PersonCtr = (*personCtr)(nil)

func NewPersonCtr(db gormdao.DBGetter) PersonCtr {
	return &personCtr{
		personSvc: svcperson.NewPersonProfileSvc(db),
	}
}

// @Tags 自然人管理
// @Summary 获取自然人详情
// @accept application/json
// @Produce application/json
// @Param req query dtoperson.PersonDetailReq true "获取自然人详情"
// @Success 200 {object} gincontext.DtoRender{data=dtoperson.PersonDetailResp}
// @Router /v1/auth/me [get]
func (ctr *personCtr) Detail(ctx *gin.Context) {
	var req dtoperson.PersonDetailReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindQuery(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	res, err := ctr.personSvc.Detail(ctx.Request.Context(), &req)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags 自然人管理
// @Summary 更新自然人密码
// @accept application/json
// @Produce application/json
// @Param req body dtoperson.PersonUpdatePasswordReq true "更新自然人密码"
// @Success 200 {object} gincontext.DtoRender{data=string}
// @Router /v1/auth/me/changePassword [post]
func (ctr *personCtr) UpdatePassword(ctx *gin.Context) {
	var req dtoperson.PersonUpdatePasswordReq
	req.Operator = identity.OperatorFromGin(ctx)
	if err := ctx.ShouldBindJSON(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.personSvc.UpdatePassword(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, "密码更新成功")
}

// @Tags 自然人管理
// @Summary 发起可信邮箱验证（发送验证链接）
// @accept application/json
// @Produce application/json
// @Success 200 {object} gincontext.DtoRender{data=dtoperson.PersonSendEmailVerificationResp}
// @Router /v1/auth/me/email-verification [post]
func (ctr *personCtr) SendEmailVerification(ctx *gin.Context) {
	var req dtoperson.PersonSendEmailVerificationReq
	req.Operator = identity.OperatorFromGin(ctx)
	// 回调链接基于本次请求的 Host/proto 拼装（多 Host 部署下各域自洽）。
	base := requestBaseURL(ctx)
	res, err := ctr.personSvc.SendEmailVerification(ctx.Request.Context(), &req, base)
	if err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, res)
}

// @Tags 自然人管理
// @Summary 邮箱验证回调确认（点链接后调用，无鉴权）
// @accept application/json
// @Produce application/json
// @Param req query dtoperson.PersonConfirmEmailVerificationReq true "验证 token"
// @Success 200 {object} gincontext.DtoRender{data=string}
// @Router /v1/auth/email-verification/confirm [get]
func (ctr *personCtr) ConfirmEmailVerification(ctx *gin.Context) {
	var req dtoperson.PersonConfirmEmailVerificationReq
	if err := ctx.ShouldBindQuery(&req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	if err := ctr.personSvc.ConfirmEmailVerification(ctx.Request.Context(), &req); err != nil {
		gincontext.Fail(ctx, err)
		return
	}
	gincontext.Success(ctx, "邮箱验证成功")
}

// requestBaseURL 从请求推导回调基址：{scheme}://{host}。
// 优先 X-Forwarded-Proto（反代场景），否则按 TLS 判定；Host 取请求 Host。
func requestBaseURL(ctx *gin.Context) string {
	scheme := "http"
	if ctx.Request.TLS != nil {
		scheme = "https"
	}
	if proto := strings.TrimSpace(ctx.GetHeader("X-Forwarded-Proto")); proto != "" {
		scheme = proto
	}
	host := ctx.Request.Host
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}
