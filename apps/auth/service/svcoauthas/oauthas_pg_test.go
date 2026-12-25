//go:build pg

package svcoauthas

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// PostgreSQL 行锁语义验收（A8 / V8 管理面）：撤销与轮换（换码/刷新）必须在同一 grant 行上
// 通过 SELECT ... FOR UPDATE 串行化——SQLite 不执行 FOR UPDATE（仅验业务语义），
// 因此并发锁语义只在本构建标签用例中验证。
//
// 运行: go test -tags pg ./apps/auth/service/svcoauthas/ -run TestOAuthGrantRevocationRotationPG -v
// 复用 IAM_PG_TEST_DSN（默认本机 iam_satest，库名必须含 test）。无 PG 时该用例不运行。

const defaultOAuthPGDSN = "postgres://postgres:123456@127.0.0.1:5432/iam_satest?sslmode=disable"

func oauthPGDSN(t *testing.T) string {
	t.Helper()
	dsn := defaultOAuthPGDSN
	if v := os.Getenv("IAM_PG_TEST_DSN"); v != "" {
		dsn = v
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	if !strings.Contains(strings.TrimPrefix(u.Path, "/"), "test") {
		t.Fatalf("拒绝在非测试库 %q 上执行破坏性用例：请把 IAM_PG_TEST_DSN 指向库名含 test 的专用库", u.Path)
	}
	return dsn
}

func newOAuthPGTestDB(t *testing.T) (*gorm.DB, *Service) {
	t.Helper()
	db, err := gorm.Open(postgres.Open(oauthPGDSN(t)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	if err := model.AutoMigrateAll(db); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	getter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }
	return db, NewService(getter)
}

func seedPGRevokeGrant(t *testing.T, db *gorm.DB, suffix string) *model.OAuthGrantEntity {
	t.Helper()
	g := &model.OAuthGrantEntity{
		Issuer: "https://iam.example.com/oidc", ClientID: "pg_client_" + suffix, ClientKind: model.OAuthClientKindRegistered,
		PersonID: "pg-person-" + suffix, TenantID: "pg-tenant-" + suffix, TenantMemberID: "pg-member-" + suffix,
		ResourceID: "pg-res-" + suffix, Scopes: model.ScopeList{"orders:read"},
		Status: model.OAuthGrantStatusActive, Version: 1,
	}
	require.NoError(t, db.Create(g).Error)
	return g
}

func pgWaitResult[T any](t *testing.T, ch <-chan T, timeout time.Duration) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(timeout):
		t.Fatal("timed out waiting for blocked transaction")
		var zero T
		return zero
	}
}

// TestOAuthGrantRevocationRotationPG_RevokeWaitsForRotateThenDisablesNewFamily：
// 轮换事务先持有 grant 行锁并写入新 refresh token → 撤销事务阻塞；轮换提交后撤销拿到锁，
// 必须把轮换出的新 refresh 族一并置 disable（撤销返回后不存在还可继续刷新的新族）。
func TestOAuthGrantRevocationRotationPG_RevokeWaitsForRotateThenDisablesNewFamily(t *testing.T) {
	db, svc := newOAuthPGTestDB(t)
	ctx := context.Background()
	op := objidentity.Operator{UserID: "pg-user", PersonID: "pg-person"}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	g := seedPGRevokeGrant(t, db, suffix)

	// 轮换事务（模拟 T7 refresh 流程）：行锁读取 grant → 写新 refresh 族 → 提交前保持锁。
	tx1 := db.Begin()
	require.NoError(t, tx1.Error)
	locked, err := svc.GetGrantForUpdate(ctx, tx1, g.TenantID, g.ID)
	require.NoError(t, err)
	require.Equal(t, 1, locked.Version)
	require.Equal(t, model.OAuthGrantStatusActive, locked.Status)
	newRefresh := &model.OAuthRefreshTokenEntity{
		TokenHash: "pg-new-tok-" + suffix, RequestID: "pg-req-" + suffix, GrantID: g.ID,
		ExpiresAt: time.Now().Add(time.Hour),
	}
	require.NoError(t, tx1.Create(newRefresh).Error)
	require.NoError(t, tx1.Create(&model.OAuthGrantRequestEntity{GrantID: g.ID, RequestID: "pg-req-" + suffix, TenantID: g.TenantID}).Error)

	type revokeOutcome struct {
		res RevokeResult
		err error
	}
	done := make(chan revokeOutcome, 1)
	go func() {
		res, err := svc.RevokeGrant(ctx, g.TenantID, g.ID, model.OAuthGrantRevokedByTenant, op, nil)
		done <- revokeOutcome{res: res, err: err}
	}()

	// 撤销事务应阻塞在 grant 行锁上（未提交轮换前不能完成）。
	select {
	case out := <-done:
		t.Fatalf("revoke finished while rotation still held the row lock: %+v", out)
	case <-time.After(300 * time.Millisecond):
	}

	require.NoError(t, tx1.Commit().Error)
	out := pgWaitResult(t, done, 10*time.Second)
	require.NoError(t, out.err)
	require.EqualValues(t, 1, out.res.RevokedGrants)
	require.EqualValues(t, 1, out.res.RevokedRefreshTokens, "轮换产生的新 refresh 族也必须被同事务撤销")

	// 撤销返回后：grant revoked/version=2；轮换写出的新 refresh 已被 disable（无活动刷新族）。
	got := model.OAuthGrantEntity{}
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("id = ?", g.ID).Take(&got).Error)
	require.Equal(t, model.OAuthGrantStatusRevoked, got.Status)
	require.Equal(t, 2, got.Version)
	require.Equal(t, model.OAuthGrantRevokedByTenant, got.RevokedBy)
	family := model.OAuthRefreshTokenEntityList{}
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("grant_id = ?", g.ID).Find(&family).Error)
	require.Len(t, family, 1)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagDisable, family[0].Active)

	// 幂等：已撤销后再撤不重复 version。
	again, err := svc.RevokeGrant(ctx, g.TenantID, g.ID, model.OAuthGrantRevokedByTenant, op, nil)
	require.NoError(t, err)
	require.EqualValues(t, 0, again.RevokedGrants)
	got = model.OAuthGrantEntity{}
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("id = ?", g.ID).Take(&got).Error)
	require.Equal(t, 2, got.Version)
}

// TestOAuthGrantRevocationRotationPG_RevokeFirstBlocksRotateUntilCommit：
// 撤销事务先持有 grant 行锁 → 轮换（GetGrantForUpdate）阻塞；撤销提交后轮换拿到锁，
// 看到的是 revoked/version=2（T7 随后按 status/version 拒签，不产生新刷新族）。
func TestOAuthGrantRevocationRotationPG_RevokeFirstBlocksRotateUntilCommit(t *testing.T) {
	db, svc := newOAuthPGTestDB(t)
	ctx := context.Background()
	op := objidentity.Operator{UserID: "pg-user", PersonID: "pg-person"}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()+1)
	g := seedPGRevokeGrant(t, db, suffix)

	tx1 := db.Begin()
	require.NoError(t, tx1.Error)
	res, err := svc.RevokeGrantInTx(ctx, tx1, g.TenantID, g.ID, model.OAuthGrantRevokedByTenant, op, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.RevokedGrants)

	type rotateOutcome struct {
		grant *model.OAuthGrantEntity
		err   error
	}
	done := make(chan rotateOutcome, 1)
	go func() {
		// 模拟 T7 换码/刷新事务：行锁读 grant 后核对 status/version。
		tx2 := db.Begin()
		if tx2.Error != nil {
			done <- rotateOutcome{err: tx2.Error}
			return
		}
		locked, err := svc.GetGrantForUpdate(ctx, tx2, g.TenantID, g.ID)
		if err != nil {
			_ = tx2.Rollback()
			done <- rotateOutcome{err: err}
			return
		}
		_ = tx2.Rollback()
		done <- rotateOutcome{grant: locked}
	}()

	// 撤销未提交前轮换必须阻塞（不能让 refresh 读到旧 status=active 并签出新令牌）。
	select {
	case out := <-done:
		t.Fatalf("rotate acquired lock while revoke tx uncommitted: %+v", out)
	case <-time.After(300 * time.Millisecond):
	}

	require.NoError(t, tx1.Commit().Error)
	out := pgWaitResult(t, done, 10*time.Second)
	require.NoError(t, out.err)
	require.NotNil(t, out.grant)
	require.Equal(t, model.OAuthGrantStatusRevoked, out.grant.Status, "撤销提交后轮换必须看到 revoked")
	require.Equal(t, 2, out.grant.Version, "撤销提交后轮换必须看到新 version")
	require.Equal(t, model.OAuthGrantRevokedByTenant, out.grant.RevokedBy)

	// 校验不存在的 grant 返回 ErrGrantNotFound。
	tx3 := db.Begin()
	_, err = svc.GetGrantForUpdate(ctx, tx3, g.TenantID, "pg-not-exist")
	require.True(t, errors.Is(err, ErrGrantNotFound), "err=%v", err)
	_ = tx3.Rollback()
}
