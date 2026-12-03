package svcperson

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/morehao/ark-iam/apps/auth/dto/dtoperson"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/core/person"
	"github.com/morehao/ark-iam/pkg/core/persondomain"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/notify"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/gcrypto"
	"github.com/morehao/golib/glog"
	"gorm.io/gorm"
)

type personProfileSvc struct {
	db gormdao.DBGetter
}

var _ PersonProfileSvc = (*personProfileSvc)(nil)

func NewPersonProfileSvc(db gormdao.DBGetter) PersonProfileSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &personProfileSvc{db: db}
}

func (svc *personProfileSvc) Detail(ctx context.Context, req *dtoperson.PersonDetailReq) (*dtoperson.PersonDetailResp, error) {
	personID := req.Operator.PersonID
	if personID == "" {
		return nil, code.GetError(code.UserNotExistError)
	}

	personDao := dao.NewPersonDao(dao.WithDBGetter(svc.db))
	personEntity, err := personDao.GetByID(ctx, personID)
	if err != nil {
		glog.Errorf(ctx, "[svcperson.Detail] dao GetByID fail, err:%v, personID:%s", err, personID)
		return nil, code.GetError(code.UserGetDetailError)
	}
	if personEntity == nil || personEntity.ID == "" {
		return nil, code.GetError(code.UserNotExistError)
	}

	return &dtoperson.PersonDetailResp{
		PersonID:     personEntity.ID,
		Username:     model.DerefStr(personEntity.Username),
		PrimaryEmail: model.DerefStr(personEntity.PrimaryEmail),
		PrimaryPhone: model.DerefStr(personEntity.PrimaryPhone),
		Name:         personEntity.Name,
		Avatar:       personEntity.Avatar,
		Status:       personEntity.Status,
	}, nil
}

func (svc *personProfileSvc) UpdatePassword(ctx context.Context, req *dtoperson.PersonUpdatePasswordReq) error {
	personID := req.Operator.PersonID
	if personID == "" {
		return code.GetError(code.UserNotExistError)
	}

	personDao := dao.NewPersonDao(dao.WithDBGetter(svc.db))
	personEntity, err := personDao.GetByID(ctx, personID)
	if err != nil {
		glog.Errorf(ctx, "[svcperson.UpdatePassword] dao GetByID fail, err:%v, personID:%s", err, personID)
		return code.GetError(code.UserGetDetailError)
	}
	if personEntity == nil || personEntity.ID == "" {
		return code.GetError(code.UserNotExistError)
	}

	// 连接器注册的账号可能没有本地密码，此时应提示"密码未设置"而非"密码错误"
	if personEntity.PasswordEncrypted == "" {
		return code.GetError(code.PasswordNotSetError)
	}

	if err := credential.ValidateStrength(req.NewPassword); err != nil {
		return code.GetError(code.PasswordValidationError)
	}

	if req.OldPassword == req.NewPassword {
		glog.Warnf(ctx, "[svcperson.UpdatePassword] new password equals old password, personID:%s", personID)
		return code.GetError(code.PasswordValidationError)
	}

	if err := gcrypto.ComparePasswordHash(personEntity.PasswordEncrypted, req.OldPassword); err != nil {
		glog.Errorf(ctx, "[svcperson.UpdatePassword] old password mismatch, personID:%s", personID)
		return code.GetError(code.PasswordMismatchError)
	}

	newHash, err := gcrypto.GeneratePasswordHash(req.NewPassword)
	if err != nil {
		glog.Errorf(ctx, "[svcperson.UpdatePassword] GeneratePasswordHash fail, err:%v", err)
		return code.GetError(code.PasswordHashError)
	}

	// 自助改密同时清除"首次登录强制改密"标记：用户已亲自设置口令，临时密码的约束随之解除
	// （正常路径下持临时密码者登录即被拦截，改密只能走 /oidc/login/changePassword；
	// 此处兜底覆盖标记在会话有效期内被置位的边界场景）。
	if err := person.UpdatePassword(ctx, svc.db, personID, newHash, model.PasswordStatusNormal, personID, personEntity.PasswordEncrypted); err != nil {
		glog.Errorf(ctx, "[svcperson.UpdatePassword] update password and revoke sessions fail, err:%v, personID:%s", err, personID)
		return code.GetError(code.UserUpdateError)
	}

	return nil
}

// 注意：密码强度规则统一走公共包 pkg/credential（8~128 位，含大小写数字），
// 与注册流程（svcauth.validatePasswordStrength）保持一致。

// SendEmailVerification 发起对当前自然人 primary_email 的可信邮箱验证。
//
// 流程：读本人 primary_email（不从请求取，防乱投）→ 生成一次性 token + pending 记录
// （persondomain.StartEmailVerification，只落摘要）→ 经 pkg/notify 发信；无可用渠道时
// 回退为回显验证链接（仅无渠道降级，供测试/未配 SMTP 环境闭环）。
//
// 返回明文链接/token 仅在「未投递」时出现；已投递时两者为空，明文不外泄。
func (svc *personProfileSvc) SendEmailVerification(ctx context.Context, req *dtoperson.PersonSendEmailVerificationReq, callbackBaseURL string) (*dtoperson.PersonSendEmailVerificationResp, error) {
	personID := req.Operator.PersonID
	if personID == "" {
		return nil, code.GetError(code.UserNotExistError)
	}
	personDao := dao.NewPersonDao(dao.WithDBGetter(svc.db))
	personEntity, err := personDao.GetByID(ctx, personID)
	if err != nil {
		glog.Errorf(ctx, "[svcperson.SendEmailVerification] dao GetByID fail, err:%v, personID:%s", err, personID)
		return nil, code.GetError(code.UserGetDetailError)
	}
	if personEntity == nil || personEntity.ID == "" {
		return nil, code.GetError(code.UserNotExistError)
	}
	email := model.DerefStr(personEntity.PrimaryEmail)
	if email == "" {
		return nil, code.GetError(code.EmailVerificationNoPrimaryEmail)
	}

	now := time.Now()
	token, exp, serr := persondomain.StartEmailVerification(ctx, svc.dbOf(ctx), personID, email, now, persondomain.EmailVerifyTokenTTL)
	if serr != nil {
		glog.Errorf(ctx, "[svcperson.SendEmailVerification] start fail, err:%v, personID:%s", serr, personID)
		return nil, code.GetError(code.EmailVerificationSendError)
	}

	link := buildVerifyLink(callbackBaseURL, token)
	resp := &dtoperson.PersonSendEmailVerificationResp{ExpiresAt: exp.Unix()}

	// 发信：无渠道/失败降级为回显（DeliverMessage 内部据 requireDelivery 决定返回 err 与否）。
	subject := "【Ark IAM】请验证您的邮箱"
	body := fmt.Sprintf("请在浏览器打开以下链接完成邮箱验证（24 小时内有效）：\n\n%s\n\n若非本人操作请忽略本邮件。", link)
	outcome, derr := notify.DeliverMessageViaSetting(ctx, svc.db, notify.Recipient{Email: email}, subject, body)
	if derr != nil {
		// requireDelivery=true 且投递失败：返回功能错误（记录已建，可重新发起）。
		glog.Errorf(ctx, "[svcperson.SendEmailVerification] deliver fail, err:%v, personID:%s", derr, personID)
		return nil, code.GetError(code.EmailVerificationSendError)
	}
	resp.Delivered = outcome.Delivered
	if !outcome.Delivered {
		resp.VerifyLink = link
		resp.EchoToken = token
	}
	return resp, nil
}

// ConfirmEmailVerification 用回调带回的 token 完成验证：一次性消费并写 verified 记录。
// 成功后 S10 邮箱域发现即可凭该可信记录命中推荐。
func (svc *personProfileSvc) ConfirmEmailVerification(ctx context.Context, req *dtoperson.PersonConfirmEmailVerificationReq) error {
	err := persondomain.ConfirmEmailVerification(ctx, svc.dbOf(ctx), req.Token, time.Now())
	switch {
	case err == nil:
		return nil
	case errors.Is(err, persondomain.ErrEmailVerifyTokenExpired):
		return code.GetError(code.EmailVerificationTokenExpired)
	case errors.Is(err, persondomain.ErrEmailVerifyTokenInvalid):
		return code.GetError(code.EmailVerificationTokenInvalid)
	default:
		glog.Errorf(ctx, "[svcperson.ConfirmEmailVerification] confirm fail, err:%v", err)
		return code.GetError(code.EmailVerificationConfirmError)
	}
}

// dbOf 取注入的数据访问器并解开为 *gorm.DB（与其它 svc 一致；nil 时回落到进程默认）。
func (svc *personProfileSvc) dbOf(ctx context.Context) *gorm.DB {
	getter := svc.db
	if getter == nil {
		getter = dbclient.IamDB
	}
	return getter(ctx)
}

// buildVerifyLink 拼装回调确认链接：{base}/v1/auth/email-verification/confirm?token=<token>。
// base 由 controller 按请求 Host/proto 传入；为空时退化为相对路径（仅测试用）。
func buildVerifyLink(base, token string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	path := "/v1/auth/email-verification/confirm"
	return fmt.Sprintf("%s%s?token=%s", base, path, url.QueryEscape(token))
}
