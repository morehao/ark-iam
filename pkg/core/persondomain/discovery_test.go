package persondomain

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	_ "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	dbgormsqlite "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	gormdao "github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setup(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:persondomain_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(dbgormsqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.DomainEntity{}))
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if s, _ := db.DB(); s != nil {
			_ = s.Close()
		}
	})
	return db
}

func seedEmailDomain(t *testing.T, db *gorm.DB, id, tenant, host string, usage model.DomainUsage, status model.DomainStatus) {
	d := &model.DomainEntity{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}}, TenantID: tenant, Domain: host, DomainRole: model.DomainRoleDiscovery, DomainUsage: usage, Status: status}
	require.NoError(t, db.WithContext(dbclient.ExplicitTenantContext(context.Background(), tenant)).Create(d).Error)
}

// TestResolveTenantByEmailDomain：精确整域匹配 active 的 email/both 登记 → 返回该租户；
// 未匹配/非 active/只 login → 空。
func TestResolveTenantByEmailDomain(t *testing.T) {
	db := setup(t)
	seedEmailDomain(t, db, "e1", "t1", "acme.com", model.DomainUsageEmail, model.DomainStatusActive)
	seedEmailDomain(t, db, "b1", "t2", "beta.io", model.DomainUsageBoth, model.DomainStatusActive)
	seedEmailDomain(t, db, "l1", "t3", "login-only.com", model.DomainUsageLogin, model.DomainStatusActive)
	seedEmailDomain(t, db, "d1", "t4", "draft.com", model.DomainUsageEmail, model.DomainStatusDraft)

	got, err := ResolveTenantByEmailDomain(context.Background(), db, "alice@acme.com")
	require.NoError(t, err)
	require.Equal(t, []string{"t1"}, got)

	got, err = ResolveTenantByEmailDomain(context.Background(), db, "bob@BETA.io") // 大小写归一
	require.NoError(t, err)
	require.Equal(t, []string{"t2"}, got)

	got, _ = ResolveTenantByEmailDomain(context.Background(), db, "x@login-only.com")
	require.Empty(t, got, "login 用途不参与发现")

	got, _ = ResolveTenantByEmailDomain(context.Background(), db, "x@draft.com")
	require.Empty(t, got, "非 active 不参与发现")

	got, _ = ResolveTenantByEmailDomain(context.Background(), db, "x@sub.acme.com")
	require.Empty(t, got, "无父域/后缀匹配")
}

// TestResolveAmbiguousEmailDomain：同一邮箱域多个租户 active → ErrAmbiguousDiscovery。
func TestResolveAmbiguousEmailDomain(t *testing.T) {
	db := setup(t)
	seedEmailDomain(t, db, "e1", "t1", "dup.com", model.DomainUsageEmail, model.DomainStatusActive)
	seedEmailDomain(t, db, "e2", "t2", "dup.com", model.DomainUsageBoth, model.DomainStatusActive)
	_, err := ResolveTenantByEmailDomain(context.Background(), db, "x@dup.com")
	require.ErrorIs(t, err, ErrAmbiguousDiscovery)
}

// TestRecommendWithinOnlyRecommend：仅在已合法集合内推荐；无可信验证记录 → 不推荐；超集/子集不授权。
func TestRecommendWithinOnlyRecommend(t *testing.T) {
	db := setup(t)
	seedEmailDomain(t, db, "e1", "t1", "acme.com", model.DomainUsageEmail, model.DomainStatusActive)

	// 无可信验证记录（未注入 EmailTrusted）→ 不推荐。
	SetEmailTrusted(nil)
	rec, err := RecommendWithin(context.Background(), db, "p1", "alice@acme.com", []string{"t1", "t2"})
	require.NoError(t, err)
	require.Empty(t, rec)

	// 注入可信 → 命中 t1，在 authorized 内 → 推荐 t1。
	SetEmailTrusted(func(_ context.Context, _, _ string) bool { return true })
	rec, err = RecommendWithin(context.Background(), db, "p1", "alice@acme.com", []string{"t1", "t2"})
	require.NoError(t, err)
	require.Equal(t, "t1", rec)

	// 发现 t1 但不在 authorized 集合（用户不是 t1 成员）→ 不推荐（不越权）。
	rec, _ = RecommendWithin(context.Background(), db, "p1", "alice@acme.com", []string{"t2"})
	require.Empty(t, rec)
	SetEmailTrusted(nil)
}

// TestEmailVerificationTrusted：MarkVerified→IsEmailTrusted=true；Revoke→false；换绑旧失效。
func TestEmailVerificationTrusted(t *testing.T) {
	db := setup(t) // 已 AutoMigrate DomainEntity，需补 person_email_verification
	if err := db.AutoMigrate(&model.PersonEmailVerificationEntity{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	ctx := context.Background()
	now := time.Now()
	if IsEmailTrusted(ctx, db, "p1", "Alice@Acme.com") {
		t.Fatal("未验证不应可信")
	}
	if err := MarkEmailVerified(ctx, db, "p1", "Alice@Acme.com", now); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if !IsEmailTrusted(ctx, db, "p1", "alice@acme.com") {
		t.Fatal("同邮箱大小写归一后应可信")
	}
	if IsEmailTrusted(ctx, db, "p2", "alice@acme.com") {
		t.Fatal("别的 person 不可信")
	}
	if err := RevokeEmail(ctx, db, "p1", "alice@acme.com"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if IsEmailTrusted(ctx, db, "p1", "alice@acme.com") {
		t.Fatal("撤销后不应可信")
	}
}

// TestStartAndConfirmEmailVerification：发起→pending+token；确认→verified；一次消费后再用失败。
func TestStartAndConfirmEmailVerification(t *testing.T) {
	db := setup(t)
	require.NoError(t, db.AutoMigrate(&model.PersonEmailVerificationEntity{}))
	ctx := context.Background()
	now := time.Now()

	if err := ConfirmEmailVerification(ctx, db, "nonexistent-token", now); !errors.Is(err, ErrEmailVerifyTokenInvalid) {
		t.Fatalf("未知 token 应 Invalid, got %v", err)
	}

	tok, exp, err := StartEmailVerification(ctx, db, "p1", "Alice@Acme.com", now, time.Hour)
	require.NoError(t, err)
	require.NotEmpty(t, tok)
	require.WithinDuration(t, now.Add(time.Hour), exp, time.Second)
	// pending 阶段不可信。
	if IsEmailTrusted(ctx, db, "p1", "alice@acme.com") {
		t.Fatal("pending 不应可信")
	}

	require.NoError(t, ConfirmEmailVerification(ctx, db, tok, now.Add(time.Minute)))
	if !IsEmailTrusted(ctx, db, "p1", "alice@acme.com") {
		t.Fatal("确认后应可信")
	}

	// 一次性：同 token 再用 → Invalid（已消费/非 pending）。
	if err := ConfirmEmailVerification(ctx, db, tok, now.Add(2*time.Minute)); !errors.Is(err, ErrEmailVerifyTokenInvalid) {
		t.Fatalf("重放应 Invalid, got %v", err)
	}
}

// TestConfirmEmailVerificationExpired：pending 过期 → Expired，且仍不可信。
func TestConfirmEmailVerificationExpired(t *testing.T) {
	db := setup(t)
	require.NoError(t, db.AutoMigrate(&model.PersonEmailVerificationEntity{}))
	ctx := context.Background()
	start := time.Now()
	tok, _, err := StartEmailVerification(ctx, db, "p2", "bob@corp.io", start, time.Hour)
	require.NoError(t, err)
	if err := ConfirmEmailVerification(ctx, db, tok, start.Add(2*time.Hour)); !errors.Is(err, ErrEmailVerifyTokenExpired) {
		t.Fatalf("过期应 Expired, got %v", err)
	}
	if IsEmailTrusted(ctx, db, "p2", "bob@corp.io") {
		t.Fatal("过期未确认不应可信")
	}
}

// TestResendInvalidatesOldToken：重新发起 → 旧 token 失效，新 token 可确认。
func TestResendInvalidatesOldToken(t *testing.T) {
	db := setup(t)
	require.NoError(t, db.AutoMigrate(&model.PersonEmailVerificationEntity{}))
	ctx := context.Background()
	now := time.Now()
	oldTok, _, err := StartEmailVerification(ctx, db, "p3", "carol@x.com", now, time.Hour)
	require.NoError(t, err)
	newTok, _, err := StartEmailVerification(ctx, db, "p3", "carol@x.com", now.Add(time.Minute), time.Hour)
	require.NoError(t, err)

	if err := ConfirmEmailVerification(ctx, db, oldTok, now.Add(2*time.Minute)); !errors.Is(err, ErrEmailVerifyTokenInvalid) {
		t.Fatalf("旧 token 重发后应 Invalid, got %v", err)
	}
	require.NoError(t, ConfirmEmailVerification(ctx, db, newTok, now.Add(3*time.Minute)))
	if !IsEmailTrusted(ctx, db, "p3", "carol@x.com") {
		t.Fatal("新 token 确认后应可信")
	}
}

// TestConfirmedThenRevoked：verified 后换绑/撤销 → 不可信（旧证明立即失效）。
func TestConfirmedThenRevoked(t *testing.T) {
	db := setup(t)
	require.NoError(t, db.AutoMigrate(&model.PersonEmailVerificationEntity{}))
	ctx := context.Background()
	now := time.Now()
	tok, _, err := StartEmailVerification(ctx, db, "p4", "dave@y.com", now, time.Hour)
	require.NoError(t, err)
	require.NoError(t, ConfirmEmailVerification(ctx, db, tok, now))
	require.True(t, IsEmailTrusted(ctx, db, "p4", "dave@y.com"))
	require.NoError(t, RevokeEmail(ctx, db, "p4", "dave@y.com"))
	require.False(t, IsEmailTrusted(ctx, db, "p4", "dave@y.com"), "撤销后不应可信")
}

// TestVerifyEnablesDiscoveryRecommendation：确认写入 verified 后，RecommendWithin 可命中推荐。
func TestVerifyEnablesDiscoveryRecommendation(t *testing.T) {
	db := setup(t)
	require.NoError(t, db.AutoMigrate(&model.PersonEmailVerificationEntity{}))
	seedEmailDomain(t, db, "e1", "t1", "acme.com", model.DomainUsageEmail, model.DomainStatusActive)
	ctx := context.Background()

	// 装配真实 IsEmailTrusted（模拟组合根注入）。
	SetEmailTrusted(func(c context.Context, personID, email string) bool {
		return IsEmailTrusted(c, db, personID, email)
	})
	defer SetEmailTrusted(nil)

	// 未验证 → 不推荐。
	rec, err := RecommendWithin(ctx, db, "p1", "alice@acme.com", []string{"t1"})
	require.NoError(t, err)
	require.Empty(t, rec, "未验证不应推荐")

	// 完成验证链路 → 推荐命中 t1。
	tok, _, err := StartEmailVerification(ctx, db, "p1", "alice@acme.com", time.Now(), time.Hour)
	require.NoError(t, err)
	require.NoError(t, ConfirmEmailVerification(ctx, db, tok, time.Now()))
	rec, err = RecommendWithin(ctx, db, "p1", "alice@acme.com", []string{"t1", "t2"})
	require.NoError(t, err)
	require.Equal(t, "t1", rec, "验证后应命中推荐")
}
