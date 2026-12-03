package persondomain

import (
	"context"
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
