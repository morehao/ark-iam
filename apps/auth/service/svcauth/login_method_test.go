package svcauth

import (
	"testing"

	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/gcrypto"
)

// TestAuthenticatePasswordRoutesIdentifierByLoginMethodClassifier 钉住 resolvePersonLogin 的
// 标识分级口径与 loginmethod.ClassifyIdentifier 一致（登录门禁与被查字段同源）：
//   - 10 位且以 1 开头：按用户名（不是手机号）；
//   - 11 位且以 1 开头：按手机号（不是用户名）。
//
// 每个用例同时种一条「同标识但落在另一字段」的干扰记录（密码不同），若分流错误会取到干扰
// 记录并因密码不符失败，从而真实证明查询落到预期字段。
func TestAuthenticatePasswordRoutesIdentifierByLoginMethodClassifier(t *testing.T) {
	seedPerson := func(t *testing.T, id string, username, phone *string, password string) *model.PersonEntity {
		t.Helper()
		hash, err := gcrypto.GeneratePasswordHash(password)
		if err != nil {
			t.Fatalf("GeneratePasswordHash: %v", err)
		}
		person := &model.PersonEntity{
			BaseEntity:        gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
			Username:          username,
			PrimaryPhone:      phone,
			PasswordEncrypted: hash,
			PasswordMethod:    model.PasswordMethodBcrypt,
		}
		return person
	}

	cases := []struct {
		name       string
		identifier string
		// target 字段与干扰记录的字段按同一 identifier 分别落库。
		targetUsername *string
		targetPhone    *string
		targetPassword string
		wantPersonID   string
	}{
		{
			name:           "10-digit leading-1 identifier routes to username",
			identifier:     "1380000000",
			targetUsername: model.StrPtr("1380000000"),
			targetPassword: "PasswordUsername",
			wantPersonID:   "p-username-target",
		},
		{
			name:           "11-digit leading-1 identifier routes to phone",
			identifier:     "13800138000",
			targetPhone:    model.StrPtr("13800138000"),
			targetPassword: "PasswordPhone",
			wantPersonID:   "p-phone-target",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbt := testutil.SetupSQLite(t,
				&model.PersonEntity{}, &model.UserEntity{}, &model.TenantEntity{},
				&model.UserLoginLogEntity{}, &model.AuditLogEntity{},
			)
			target := seedPerson(t, tc.wantPersonID, tc.targetUsername, tc.targetPhone, tc.targetPassword)
			if err := dbt.Create(target).Error; err != nil {
				t.Fatalf("seed target person: %v", err)
			}
			// 干扰记录：同一 identifier 落在另一个字段，密码不同。
			var decoyUsername, decoyPhone *string
			if tc.targetUsername != nil {
				decoyPhone = model.StrPtr(tc.identifier)
			} else {
				decoyUsername = model.StrPtr(tc.identifier)
			}
			decoy := seedPerson(t, "p-decoy", decoyUsername, decoyPhone, "PasswordDecoy")
			if err := dbt.Create(decoy).Error; err != nil {
				t.Fatalf("seed decoy person: %v", err)
			}

			person, user, tenants, err := NewAuthSvc(nil).AuthenticatePassword(
				requestCtx(zeroTenantLoginCtx(t)),
				operatorOf(zeroTenantLoginCtx(t)),
				tc.identifier,
				tc.targetPassword,
			)
			if err != nil {
				t.Fatalf("AuthenticatePassword returned error: %v", err)
			}
			if person == nil || person.ID != tc.wantPersonID {
				t.Fatalf("expected person %s, got %#v", tc.wantPersonID, person)
			}
			if user != nil || len(tenants) != 0 {
				t.Fatalf("expected zero-tenant person, got user:%#v tenants:%#v", user, tenants)
			}
		})
	}
}
