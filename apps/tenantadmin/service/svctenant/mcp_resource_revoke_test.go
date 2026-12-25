package svctenant

import (
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
)

// TestMcpResourceDisableRevokesGrantsAndEnableDoesNotRevive 覆盖「资源停用 → 授权不可恢复」：
// 停用跨租户撤销该资源全部 active grant（revokedBy=resource、version+1、refresh disable、
// access 删除、审计）；再次启用不会复活已撤销的 grant（须重新同意）。
func TestMcpResourceDisableRevokesGrantsAndEnableDoesNotRevive(t *testing.T) {
	db := setupMCPSvcDB(t)
	ctx1 := newAdminCtx(t, db, "t1", "admin-t1")
	op1, c1 := operatorOf(ctx1), requestCtx(ctx1)
	crossCtx := dbclient.CrossTenantContext(c1)
	cdb := db.WithContext(crossCtx)

	app := seedMCPApp(t, db, "t1", "res_disable_app")
	res := seedMCPResourceRow(t, db, "t1", app.ID, "https://disable.t1.example.com/mcp", model.APIResourceStatusEnable, model.APIResourceVerificationStatusVerified)
	g1 := seedMCPGrant(t, db, "t1", "p1", "m1", "mcp_client", res.ID, model.ScopeList{"orders:read"}, 1)
	g2 := seedMCPGrant(t, db, "t2", "p2", "m2", "mcp_client", res.ID, model.ScopeList{"orders:read"}, 1)

	exp := time.Now().Add(time.Hour)
	for _, g := range []*model.OAuthGrantEntity{g1, g2} {
		rid := "req-" + g.ID
		require.NoError(t, db.Create(&model.OAuthGrantRequestEntity{GrantID: g.ID, RequestID: rid, TenantID: g.TenantID}).Error)
		require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{
			TokenHash: "tok-" + g.ID, RequestID: rid, GrantID: g.ID,
			Active: model.OAuthRefreshTokenActiveFlagEnable, ExpiresAt: exp,
		}).Error)
		require.NoError(t, db.Create(&model.OAuthAccessTokenEntity{
			Signature: "sig-" + g.ID, RequestID: rid, GrantID: g.ID, TenantID: g.TenantID, UserID: g.TenantMemberID, ExpiresAt: exp,
		}).Error)
	}

	svc := NewMcpResourceSvc(nil)
	require.NoError(t, svc.UpdateStatus(c1, &dtotenant.McpResourceStatusUpdateReq{
		ResourceID: res.ID, Status: model.APIResourceStatusDisable, Operator: op1,
	}))

	for _, g := range []*model.OAuthGrantEntity{g1, g2} {
		got := &model.OAuthGrantEntity{}
		require.NoError(t, cdb.Where("id = ?", g.ID).Take(got).Error)
		require.Equal(t, model.OAuthGrantStatusRevoked, got.Status, "resource disable must revoke all tenants' grants")
		require.Equal(t, model.OAuthGrantRevokedByResource, got.RevokedBy)
		require.Equal(t, 2, got.Version)
		require.NotNil(t, got.RevokedAt)

		refreshes, err := dao.NewOAuthRefreshTokenDao().GetListByCond(c1, &dao.OAuthRefreshTokenCond{GrantID: g.ID})
		require.NoError(t, err)
		require.Len(t, refreshes, 1)
		require.Equal(t, model.OAuthRefreshTokenActiveFlagDisable, refreshes[0].Active)
		accesses, err := dao.NewOAuthAccessTokenDao().GetListByCond(dbclient.CurrentTenantContext(c1, g.TenantID), &dao.OAuthAccessTokenCond{GrantID: g.ID})
		require.NoError(t, err)
		require.Empty(t, accesses, "access token 存根必须删除（在线撤销立即失效）")
	}

	var audits []model.AuditLogEntity
	require.NoError(t, cdb.Where("action = ? AND target_id IN ?", model.AuditActionOAuthGrantRevoke, []string{g1.ID, g2.ID}).Find(&audits).Error)
	require.Len(t, audits, 2)
	for _, a := range audits {
		require.True(t, strings.Contains(a.Detail, `"revokedBy":"resource"`), "detail=%s", a.Detail)
		require.True(t, strings.Contains(a.Detail, `"source":"resource_disabled"`), "detail=%s", a.Detail)
		require.NotEmpty(t, a.ClientIDHash)
	}

	// 再次启用：不复活 grant（revoked/version/revoked_by 不变）、不新增撤销审计。
	require.NoError(t, svc.UpdateStatus(c1, &dtotenant.McpResourceStatusUpdateReq{
		ResourceID: res.ID, Status: model.APIResourceStatusEnable, Operator: op1,
	}))
	got1 := &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", g1.ID).Take(got1).Error)
	require.Equal(t, model.OAuthGrantStatusRevoked, got1.Status, "re-enabling resource must not revive revoked grant")
	require.Equal(t, model.OAuthGrantRevokedByResource, got1.RevokedBy)
	require.Equal(t, 2, got1.Version)
	require.NoError(t, cdb.Where("action = ? AND target_id IN ?", model.AuditActionOAuthGrantRevoke, []string{g1.ID, g2.ID}).Find(&audits).Error)
	require.Len(t, audits, 2, "re-enable must not add revoke audits")

	// 再次停用（已无 active grant）：幂等，不重复 version/审计。
	require.NoError(t, svc.UpdateStatus(c1, &dtotenant.McpResourceStatusUpdateReq{
		ResourceID: res.ID, Status: model.APIResourceStatusDisable, Operator: op1,
	}))
	got1 = &model.OAuthGrantEntity{}
	require.NoError(t, cdb.Where("id = ?", g1.ID).Take(got1).Error)
	require.Equal(t, 2, got1.Version)
	require.NoError(t, cdb.Where("action = ? AND target_id IN ?", model.AuditActionOAuthGrantRevoke, []string{g1.ID, g2.ID}).Find(&audits).Error)
	require.Len(t, audits, 2)
}
