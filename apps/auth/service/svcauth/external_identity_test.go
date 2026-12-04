// SPDX-License-Identifier: AGPL-3.0-only

package svcauth

import (
	"context"
	"testing"

	svcdb "github.com/morehao/ark-iam/apps/auth/service/svcdb"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// TestResolveExternalPersonAutoCreates 验证未命中 + 允许自动开户时：建 Person + 目标租户成员行 + 绑定身份。
func TestResolveExternalPersonAutoCreates(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.TenantEntity{}, &model.PersonEntity{}, &model.UserEntity{}, &model.UserIdentityEntity{})
	bindTestDB(t, db)

	svc := NewExternalIdentitySvc(func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) })
	person, err := svc.ResolveExternalPerson(context.Background(), ExternalIdentityResolveInput{
		ConnectorID:         "conn-wechat",
		DefaultTenantID:     "tenant-om",
		AllowAutoCreateUser: true,
		Issuer:              "wechat_miniapp",
		ExternalSubject:     "openid-new",
		DisplayName:         "微信用户",
	})
	if err != nil {
		t.Fatalf("ResolveExternalPerson fail: %v", err)
	}
	if person == nil || person.ID == "" {
		t.Fatal("expected created person")
	}
	// 身份已绑定。
	identity, err := dao.NewUserIdentityDao().GetByIssuerAndExternalSubject(dbclient.CrossTenantContext(context.Background()), "wechat_miniapp", "openid-new")
	if err != nil {
		t.Fatalf("query identity: %v", err)
	}
	if identity == nil || identity.PersonID != person.ID {
		t.Fatalf("expected identity bound to person, got %+v", identity)
	}
	// 目标租户有成员行（token 才有 tenant_id/user_id）。
	users, err := dao.NewUserDao().GetListByCond(dbclient.CrossTenantContext(context.Background()), &dao.UserCond{TenantID: "tenant-om", PersonID: person.ID})
	if err != nil {
		t.Fatalf("query user: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("expected 1 tenant member row, got %d", len(users))
	}
}

// TestResolveExternalPersonHitsExisting 验证已命中身份时返回同一 person，不重复建。
func TestResolveExternalPersonHitsExisting(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.TenantEntity{}, &model.PersonEntity{}, &model.UserEntity{}, &model.UserIdentityEntity{})
	bindTestDB(t, db)

	svc := NewExternalIdentitySvc(func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) })
	first, err := svc.ResolveExternalPerson(context.Background(), ExternalIdentityResolveInput{
		ConnectorID: "conn-wechat", DefaultTenantID: "tenant-om", AllowAutoCreateUser: true,
		Issuer: "wechat_miniapp", ExternalSubject: "openid-hit",
	})
	if err != nil {
		t.Fatalf("first resolve fail: %v", err)
	}
	second, err := svc.ResolveExternalPerson(context.Background(), ExternalIdentityResolveInput{
		ConnectorID: "conn-wechat", DefaultTenantID: "tenant-om", AllowAutoCreateUser: true,
		Issuer: "wechat_miniapp", ExternalSubject: "openid-hit",
	})
	if err != nil {
		t.Fatalf("second resolve fail: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("expected same person on hit, got %s vs %s", first.ID, second.ID)
	}
}

func bindTestDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	svcdb.Set(func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) })
	t.Cleanup(func() { svcdb.Set(nil) })
}
