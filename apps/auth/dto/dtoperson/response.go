package dtoperson

import "github.com/morehao/ark-iam/pkg/model"

type PersonDetailResp struct {
	PersonID     string             `json:"personID"`
	Username     string             `json:"username"`
	PrimaryEmail string             `json:"primaryEmail"`
	PrimaryPhone string             `json:"primaryPhone"`
	Name         string             `json:"name"`
	Avatar       string             `json:"avatar"`
	Status       model.PersonStatus `json:"status"`
}

// PersonSendEmailVerificationResp 是发起验证的响应。
//
// Delivered=true 时：验证链接已通过邮件投递，VerifyLink/EchoToken 均为空（明文不外泄）。
// Delivered=false（无可用发信渠道，如未配置 SMTP 的 dev/测试环境）：回退为回显验证链接，
// 供调用方/测试直接点开完成闭环——这是**仅无渠道时**的降级口径，与 notify 层回显语义一致。
type PersonSendEmailVerificationResp struct {
	Delivered  bool   `json:"delivered"`
	VerifyLink string `json:"verifyLink,omitempty"`
	EchoToken  string `json:"echoToken,omitempty"`
	ExpiresAt  int64  `json:"expiresAt"`
}
