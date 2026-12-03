package dtoperson

import "github.com/morehao/ark-iam/pkg/object/objidentity"

type PersonDetailReq struct {
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type PersonUpdatePasswordReq struct {
	OldPassword string `json:"oldPassword" binding:"required"`
	NewPassword string `json:"newPassword" binding:"required"`
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

// PersonSendEmailVerificationReq 发起对当前自然人 primary_email 的验证（发送/回显验证链接）。
// 邮箱不由请求参数指定：只允许验证本人 primary_email，防乱投 / SSRF（同 notify 层约束）。
type PersonSendEmailVerificationReq struct {
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

// PersonConfirmEmailVerificationReq 是验证链接的回调入参（无鉴权，凭一次性 token 换 verified）。
type PersonConfirmEmailVerificationReq struct {
	Token string `json:"token" form:"token" binding:"required"`
}
