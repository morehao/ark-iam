package svctenant

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/gerror"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestUserSuspendRevokesMcpGrantsInSameTx 覆盖 A4/V8：成员被挂起（下线）时，同一事务内
// 撤销该成员在本租户的全部 active MCP grant（status/revoked_by/version/revoked_at），
// disable 全部 refresh 族、删除 access 存根、写 oauth_grant.revoke 审计。
// 跨租户与同租户其他成员不受影响；已撤销幂等；重新启用不复活 grant（需重新同意）。
func TestUserSuspendRevokesMcpGrantsInSameTx(t *testing.T) {
	db := setupMCPSvcDB(t)
	adminCtx := newAdminCtx(t, db, "t1", "admin-t1")
	c1 := requestCtx(adminCtx)
	op := operatorOf(adminCtx)
	crossCtx := dbclient.CrossTenantContext(c1)
	cdb := db.WithContext(crossCtx)

	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t1"}},
		Code:       "ut1", Name: "晨星科技", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t2"}},
		Code:       "ut2", Name: "星河物流", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)

	victim := &model.UserEntity{TenantID: "t1", PersonID: "p-victim", UserType: model.UserTypeMember, Name: "下线成员", Status: model.UserStatusActive}
	require.NoError(t, db.Create(victim).Error)
	otherMember := &model.UserEntity{TenantID: "t1", PersonID: "p-other", UserType: model.UserTypeMember, Name: "其他成员", Status: model.UserStatusActive}
	require.NoError(t, db.Create(otherMember).Error)

	// 本租户该成员 active grant（有 refresh/access/grant_request 协议态）。
	gVictim := seedMCPGrant(t, db, "t1", "p-victim", victim.ID, "mcp_client", "res-victim", model.ScopeList{"orders:read"}, 1)
	// 同租户其他成员 active grant（不得误伤）。
	gOther := seedMCPGrant(t, db, "t1", "p-other", otherMember.ID, "mcp_client", "res-other", model.ScopeList{"orders:read"}, 1)
	// 其他租户中碰巧 tenant_member_id 相同的 grant（租户隔离，不得撤销）。
	gOtherTenant := seedMCPGrant(t, db, "t2", "p-victim", victim.ID, "mcp_client", "res-other-tenant", model.ScopeList{"orders:read"}, 1)
	// 本租户该成员已撤销的 grant（幂等：version 不再 +1、无新审计）。
	gAlready := seedMCPGrant(t, db, "t1", "p-victim", victim.ID, "mcp_client", "res-already", model.ScopeList{"orders:read"}, 2)
	now := time.Now()
	require.NoError(t, cdb.Model(&model.OAuthGrantEntity{}).Where("id = ?", gAlready.ID).Updates(map[string]any{
		"status": model.OAuthGrantStatusRevoked, "revoked_by": model.OAuthGrantRevokedByUser, "revoked_at": &now,
	}).Error)

	exp := time.Now().Add(time.Hour)
	require.NoError(t, db.Create(&model.OAuthGrantRequestEntity{GrantID: gVictim.ID, RequestID: "req-victim-1", TenantID: "t1"}).Error)
	require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{
		TokenHash: "tok-victim-1", RequestID: "req-victim-1", GrantID: gVictim.ID,
		Active: model.OAuthRefreshTokenActiveFlagEnable, ExpiresAt: exp,
	}).Error)
	require.NoError(t, db.Create(&model.OAuthAccessTokenEntity{
		Signature: "sig-victim-1", RequestID: "req-victim-1", GrantID: gVictim.ID,
		TenantID: "t1", UserID: victim.ID, ExpiresAt: exp,
	}).Error)
	require.NoError(t, db.Create(&model.OAuthGrantRequestEntity{GrantID: gOtherTenant.ID, RequestID: "req-other-tenant", TenantID: "t2"}).Error)
	require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{
		TokenHash: "tok-other-tenant", RequestID: "req-other-tenant", GrantID: gOtherTenant.ID,
		Active: model.OAuthRefreshTokenActiveFlagEnable, ExpiresAt: exp,
	}).Error)
	require.NoError(t, db.Create(&model.OAuthAccessTokenEntity{
		Signature: "sig-other-tenant", RequestID: "req-other-tenant", GrantID: gOtherTenant.ID,
		TenantID: "t2", UserID: victim.ID, ExpiresAt: exp,
	}).Error)

	svc := NewUserSvc(nil)

	// 非管理员不能通过 Update 触发状态变更（既有校验不回归）。
	// （adminCtx 的角色是 admin_type=admin。）

	suspended := model.UserStatusSuspended
	if err := svc.Update(c1, &dtotenant.UserUpdateReq{UserID: victim.ID, Status: &suspended, Operator: op}); err != nil {
		t.Fatalf("suspend victim: %v", err)
	}

	// 1) 用户状态 suspended；victim 的本租户 active grant → revoked/member_removed/version+1/revoked_at。
	gotUser, err := dao.NewUserDao().GetByID(c1, victim.ID)
	require.NoError(t, err)
	require.Equal(t, model.UserStatusSuspended, gotUser.Status)

	gotGrant := &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", gVictim.ID).Take(gotGrant).Error)
	require.Equal(t, model.OAuthGrantStatusRevoked, gotGrant.Status)
	require.Equal(t, model.OAuthGrantRevokedByMemberRemoved, gotGrant.RevokedBy)
	require.Equal(t, 2, gotGrant.Version)
	require.NotNil(t, gotGrant.RevokedAt)

	// 2) refresh 族 disable、access 存根删除。
	refreshes, err := dao.NewOAuthRefreshTokenDao().GetListByCond(c1, &dao.OAuthRefreshTokenCond{GrantID: gVictim.ID})
	require.NoError(t, err)
	require.Len(t, refreshes, 1)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagDisable, refreshes[0].Active)
	accesses, err := dao.NewOAuthAccessTokenDao().GetListByCond(dbclient.CurrentTenantContext(c1, "t1"), &dao.OAuthAccessTokenCond{GrantID: gVictim.ID})
	require.NoError(t, err)
	require.Empty(t, accesses)

	// 3) 同租户其他成员 / 其他租户 / 已撤销 grant 均不受影响。
	gotOther := &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", gOther.ID).Take(gotOther).Error)
	require.Equal(t, model.OAuthGrantStatusActive, gotOther.Status)
	require.Equal(t, 1, gotOther.Version)

	gotOtherTenant := &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", gOtherTenant.ID).Take(gotOtherTenant).Error)
	require.Equal(t, model.OAuthGrantStatusActive, gotOtherTenant.Status, "其他租户同 member_id 不得被本租户成员下线误伤")
	require.Equal(t, 1, gotOtherTenant.Version)
	otherTenantRefresh := &model.OAuthRefreshTokenEntity{}
	require.NoError(t, cdb.Where("grant_id = ?", gOtherTenant.ID).Take(otherTenantRefresh).Error)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagEnable, otherTenantRefresh.Active)
	var otherTenantAccess int64
	require.NoError(t, cdb.Model(&model.OAuthAccessTokenEntity{}).Where("grant_id = ?", gOtherTenant.ID).Count(&otherTenantAccess).Error)
	require.EqualValues(t, 1, otherTenantAccess)

	gotAlready := &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", gAlready.ID).Take(gotAlready).Error)
	require.Equal(t, model.OAuthGrantStatusRevoked, gotAlready.Status)
	require.Equal(t, 2, gotAlready.Version, "已撤销 grant 再下线不得重复 version+1")

	// 4) 审计：oauth_grant.revoke（TenantID=t1、actor=admin、client_id_hash、revokedBy=member_removed、source=member_suspended）。
	var audits []model.AuditLogEntity
	require.NoError(t, cdb.Where("action = ? AND target_id = ?", model.AuditActionOAuthGrantRevoke, gVictim.ID).Find(&audits).Error)
	require.Len(t, audits, 1)
	a := audits[0]
	require.Equal(t, "t1", a.TenantID)
	require.Equal(t, op.UserID, a.ActorUserID)
	require.NotEmpty(t, a.ClientIDHash)
	require.True(t, strings.Contains(a.Detail, `"revokedBy":"member_removed"`), "detail=%s", a.Detail)
	require.True(t, strings.Contains(a.Detail, `"source":"member_suspended"`), "detail=%s", a.Detail)
	require.True(t, strings.Contains(a.Detail, `"consentVersion":2`), "detail=%s", a.Detail)
	// 已撤销 grant 不产生新审计；其他成员/其他租户也不应产生。
	var otherAuditCount int64
	require.NoError(t, cdb.Model(&model.AuditLogEntity{}).Where("action = ? AND target_id IN ?", model.AuditActionOAuthGrantRevoke, []string{gAlready.ID, gOther.ID, gOtherTenant.ID}).Count(&otherAuditCount).Error)
	require.EqualValues(t, 0, otherAuditCount)

	// 5) 重新启用成员：不复活已撤销 grant（status 仍 revoked、version 不变），需重新同意。
	active := model.UserStatusActive
	require.NoError(t, svc.Update(c1, &dtotenant.UserUpdateReq{UserID: victim.ID, Status: &active, Operator: op}))
	gotUser, _ = dao.NewUserDao().GetByID(c1, victim.ID)
	require.Equal(t, model.UserStatusActive, gotUser.Status)
	gotGrant = &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", gVictim.ID).Take(gotGrant).Error)
	require.Equal(t, model.OAuthGrantStatusRevoked, gotGrant.Status)
	require.Equal(t, model.OAuthGrantRevokedByMemberRemoved, gotGrant.RevokedBy)
	require.Equal(t, 2, gotGrant.Version)

	// 再次挂起（已无 active grant）幂等：不报错、version/审计不重复。
	require.NoError(t, svc.Update(c1, &dtotenant.UserUpdateReq{UserID: victim.ID, Status: &suspended, Operator: op}))
	gotGrant = &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", gVictim.ID).Take(gotGrant).Error)
	require.Equal(t, 2, gotGrant.Version)
	require.NoError(t, cdb.Where("action = ? AND target_id = ?", model.AuditActionOAuthGrantRevoke, gVictim.ID).Find(&audits).Error)
	require.Len(t, audits, 1, "重复下线不应重复写撤销审计")
}

// TestUserSuspendRollsBackWhenGrantRevokeFails 证明「成员状态更新 + grant 撤销」同事务：
// 注入 grant 更新失败后，用户 status 更新必须一起回滚（不得出现「成员已下线但 grant 仍 active」）。
func TestUserSuspendRollsBackWhenGrantRevokeFails(t *testing.T) {
	db := setupMCPSvcDB(t)
	adminCtx := newAdminCtx(t, db, "t1", "admin-t1")
	c1 := requestCtx(adminCtx)
	op := operatorOf(adminCtx)
	crossCtx := dbclient.CrossTenantContext(c1)
	cdb := db.WithContext(crossCtx)

	victim := &model.UserEntity{TenantID: "t1", PersonID: "p-rollback", UserType: model.UserTypeMember, Name: "回滚成员", Status: model.UserStatusActive}
	require.NoError(t, db.Create(victim).Error)
	g := seedMCPGrant(t, db, "t1", "p-rollback", victim.ID, "mcp_client", "res-rollback", model.ScopeList{"orders:read"}, 1)
	exp := time.Now().Add(time.Hour)
	require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{
		TokenHash: "tok-rollback", RequestID: "req-rollback", GrantID: g.ID,
		Active: model.OAuthRefreshTokenActiveFlagEnable, ExpiresAt: exp,
	}).Error)

	const cbName = "test:fail_oauth_grant_update_on_suspend"
	injected := false
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(cbName, func(tx *gorm.DB) {
		if tx.Statement.Table == model.TableNameOAuthGrant && !injected {
			injected = true
			tx.AddError(errors.New("injected grant update failure"))
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove(cbName) })

	svc := NewUserSvc(nil)
	suspended := model.UserStatusSuspended
	err := svc.Update(c1, &dtotenant.UserUpdateReq{UserID: victim.ID, Status: &suspended, Operator: op})
	require.Error(t, err, "注入 grant 更新失败后 Update 必须失败")
	require.True(t, injected, "故障注入应命中 grant 更新")
	require.Equal(t, int(code.UserUpdateError), gerror.GetCode(err))

	// 事务回滚：用户仍 active；grant 仍 active/version=1；refresh 仍 enable；无撤销审计。
	gotUser, err := dao.NewUserDao().GetByID(c1, victim.ID)
	require.NoError(t, err)
	require.Equal(t, model.UserStatusActive, gotUser.Status, "grant 撤销失败后用户状态必须回滚为 active")
	gotGrant := &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", g.ID).Take(gotGrant).Error)
	require.Equal(t, model.OAuthGrantStatusActive, gotGrant.Status)
	require.Equal(t, 1, gotGrant.Version)
	refresh := &model.OAuthRefreshTokenEntity{}
	require.NoError(t, cdb.Where("grant_id = ?", g.ID).Take(refresh).Error)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagEnable, refresh.Active)
	var auditCount int64
	require.NoError(t, cdb.Model(&model.AuditLogEntity{}).Where("action = ? AND target_id = ?", model.AuditActionOAuthGrantRevoke, g.ID).Count(&auditCount).Error)
	require.EqualValues(t, 0, auditCount)

	// 移除注入后重试成功，确认失败仅由注入导致。
	require.NoError(t, db.Callback().Update().Remove(cbName))
	require.NoError(t, svc.Update(c1, &dtotenant.UserUpdateReq{UserID: victim.ID, Status: &suspended, Operator: op}))
	gotUser, _ = dao.NewUserDao().GetByID(c1, victim.ID)
	require.Equal(t, model.UserStatusSuspended, gotUser.Status)
	gotGrant = &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", g.ID).Take(gotGrant).Error)
	require.Equal(t, model.OAuthGrantStatusRevoked, gotGrant.Status)
	require.Equal(t, 2, gotGrant.Version)
}
