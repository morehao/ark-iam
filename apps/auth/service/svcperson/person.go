package svcperson

import (
	"context"
	"github.com/morehao/ark-iam/apps/auth/dto/dtoperson"
)

type PersonProfileSvc interface {
	Detail(ctx context.Context, req *dtoperson.PersonDetailReq) (*dtoperson.PersonDetailResp, error)
	UpdatePassword(ctx context.Context, req *dtoperson.PersonUpdatePasswordReq) error
	// SendEmailVerification 发起对当前自然人 primary_email 的验证（发信；无渠道时回显链接）。
	SendEmailVerification(ctx context.Context, req *dtoperson.PersonSendEmailVerificationReq, callbackBaseURL string) (*dtoperson.PersonSendEmailVerificationResp, error)
	// ConfirmEmailVerification 用回调带回的 token 完成验证（写 verified 记录，S10 可命中推荐）。
	ConfirmEmailVerification(ctx context.Context, req *dtoperson.PersonConfirmEmailVerificationReq) error
}
