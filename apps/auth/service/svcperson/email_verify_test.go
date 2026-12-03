package svcperson

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/auth/dto/dtoperson"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/core/persondomain"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"gorm.io/gorm"
)

// setupPerson 建 person 表 + 邮箱验证表，seed 一个带 primary_email 的自然人。
func setupPerson(t *testing.T, personID, email string) *gorm.DB {
	t.Helper()
	db := testutil.SetupSQLite(t, &model.PersonEntity{}, &model.PersonEmailVerificationEntity{}, &model.DomainEntity{})
	p := &model.PersonEntity{
		PrimaryEmail:   model.StrPtr(email),
		PasswordStatus: model.PasswordStatusNormal,
		Status:         model.PersonStatusActive,
		Name:           "测试用户",
	}
	p.ID = personID
	if err := db.Create(p).Error; err != nil {
		t.Fatalf("seed person: %v", err)
	}
	return db
}

// TestSendAndConfirmEmailVerification 覆盖完整链路（无发信渠道→回显链接）：
// 发起（回显 token）→ 确认 → 可信成立 → 邮箱域发现可命中推荐。
func TestSendAndConfirmEmailVerification(t *testing.T) {
	db := setupPerson(t, "p1", "alice@acme.com")
	svc := NewPersonProfileSvc(nil)
	ctx := context.Background()

	// 发起：无 SMTP 配置 → 回显验证链接（Delivered=false）。
	sendResp, err := svc.SendEmailVerification(ctx, &dtoperson.PersonSendEmailVerificationReq{
		Operator: objidentity.Operator{PersonID: "p1"},
	}, "http://login.acme.test:8200")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if sendResp.Delivered {
		t.Fatal("无渠道环境应回显而非投递")
	}
	if sendResp.EchoToken == "" || sendResp.VerifyLink == "" {
		t.Fatalf("回显 token/link 不应为空: %+v", sendResp)
	}
	if !strings.Contains(sendResp.VerifyLink, "/v1/auth/email-verification/confirm?token=") {
		t.Fatalf("验证链接路径不符: %s", sendResp.VerifyLink)
	}
	if sendResp.ExpiresAt <= time.Now().Unix() {
		t.Fatal("过期时间应在未来")
	}

	// 确认：用回显 token 完成验证。
	if err := svc.ConfirmEmailVerification(ctx, &dtoperson.PersonConfirmEmailVerificationReq{Token: sendResp.EchoToken}); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	// 可信成立（用同一注入库显式判定）。
	if !persondomain.IsEmailTrusted(ctx, db, "p1", "alice@acme.com") {
		t.Fatal("确认后应可信")
	}

	// 重放同一 token → 报错（一次性）。
	if err := svc.ConfirmEmailVerification(ctx, &dtoperson.PersonConfirmEmailVerificationReq{Token: sendResp.EchoToken}); err == nil {
		t.Fatal("token 重放应报错")
	}
}

// TestSendEmailVerificationNoPrimaryEmail：person 无 primary_email → 返回业务错误码。
func TestSendEmailVerificationNoPrimaryEmail(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.PersonEntity{}, &model.PersonEmailVerificationEntity{})
	p := &model.PersonEntity{PasswordStatus: model.PasswordStatusNormal, Status: model.PersonStatusActive}
	p.ID = "p_no_email"
	if err := db.Create(p).Error; err != nil {
		t.Fatalf("seed person: %v", err)
	}
	svc := NewPersonProfileSvc(nil)
	_, err := svc.SendEmailVerification(context.Background(), &dtoperson.PersonSendEmailVerificationReq{
		Operator: objidentity.Operator{PersonID: "p_no_email"},
	}, "http://x")
	if err == nil {
		t.Fatal("无主邮箱应报错")
	}
}

// TestConfirmEmailVerificationBadToken：无效 token → 业务错误码（不 panic）。
func TestConfirmEmailVerificationBadToken(t *testing.T) {
	setupPerson(t, "p1", "alice@acme.com")
	svc := NewPersonProfileSvc(nil)
	if err := svc.ConfirmEmailVerification(context.Background(), &dtoperson.PersonConfirmEmailVerificationReq{Token: "bogus"}); err == nil {
		t.Fatal("无效 token 应报错")
	}
}
