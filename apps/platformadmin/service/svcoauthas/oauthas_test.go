package svcoauthas

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const pIssuer = "https://iam.example.com/oidc"

func setupPlatformDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.SetupSQLite(t, model.AllEntities()...)
}

func gormdaoBase(id string) gormdao.BaseEntity {
	return gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}}
}

func pOperator() objidentity.Operator {
	return objidentity.Operator{UserID: "platform-user", PersonID: "platform-person", ClientIP: "10.0.0.1", UserAgent: "test"}
}

func pSeedTenant(t *testing.T, db *gorm.DB, id, name string) {
	t.Helper()
	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdaoBase(id), Code: "code-" + id, Name: name,
		Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)
}

func pSeedApp(t *testing.T, db *gorm.DB, tenantID, code, name string) *model.ApplicationEntity {
	t.Helper()
	app := &model.ApplicationEntity{Code: code, Name: name, Source: model.AppSourceThirdParty, OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: tenantID, Status: model.AppStatusEnable}
	require.NoError(t, db.Create(app).Error)
	return app
}

func pSeedClient(t *testing.T, db *gorm.DB, tenantID, code, name string) *model.ApplicationClientEntity {
	t.Helper()
	c := &model.ApplicationClientEntity{TenantID: tenantID, Code: code, Issuer: pIssuer, Name: name}
	require.NoError(t, db.Create(c).Error)
	return c
}

func pSeedResource(t *testing.T, db *gorm.DB, ownerTenantID, appID, audience string, kind model.APIResourceKind) *model.APIResourceEntity {
	t.Helper()
	res := &model.APIResourceEntity{
		AppID: appID, Audience: audience, Name: "资源 " + audience, ResourceKind: kind,
		OwnerTenantID: ownerTenantID, Status: model.APIResourceStatusEnable,
		VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	require.NoError(t, db.Create(res).Error)
	return res
}

func pSeedGrant(t *testing.T, db *gorm.DB, tenantID, personID, memberID, clientID, resourceID string, scopes model.ScopeList, version int) *model.OAuthGrantEntity {
	t.Helper()
	g := &model.OAuthGrantEntity{
		Issuer: pIssuer, ClientID: clientID, ClientKind: model.OAuthClientKindRegistered,
		PersonID: personID, TenantID: tenantID, TenantMemberID: memberID,
		ResourceID: resourceID, Scopes: scopes, Status: model.OAuthGrantStatusActive, Version: version,
	}
	require.NoError(t, db.Create(g).Error)
	return g
}

func TestTrustDomainCRUDAndAudit(t *testing.T) {
	db := setupPlatformDB(t)
	svc := NewTrustDomainSvc(nil)
	ctx := context.Background()
	op := pOperator()

	// 新增：域名归一为小写；默认 enable。
	createResp, err := svc.Create(ctx, &dtooauthas.TrustDomainCreateReq{
		Domain: "*.Example.COM", Purpose: model.OAuthTrustDomainPurposeCIMD, VerifiedBy: "平台登记", Note: "CIMD 来源", Operator: op,
	})
	require.NoError(t, err)
	require.NotEmpty(t, createResp.TrustDomainID)
	got, err := svc.Detail(ctx, &dtooauthas.TrustDomainDetailReq{TrustDomainID: createResp.TrustDomainID, Operator: op})
	require.NoError(t, err)
	require.Equal(t, "*.example.com", got.Domain)
	require.Equal(t, model.OAuthTrustDomainPurposeCIMD, got.Purpose)
	require.Equal(t, model.OAuthTrustDomainStatusEnable, got.Status)
	require.Equal(t, "平台登记", got.VerifiedBy)
	require.Equal(t, "CIMD 来源", got.Note)
	require.Greater(t, got.CreatedAt, int64(0))
	require.Greater(t, got.UpdatedAt, int64(0), "信任域 updatedAt 需回传")

	// (domain, purpose) 部分唯一：重复 → Conflict；不同 purpose 允许。
	_, err = svc.Create(ctx, &dtooauthas.TrustDomainCreateReq{Domain: "*.example.com", Purpose: model.OAuthTrustDomainPurposeCIMD, Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthTrustDomainConflictError)), "err=%v", err)
	_, err = svc.Create(ctx, &dtooauthas.TrustDomainCreateReq{Domain: "*.example.com", Purpose: model.OAuthTrustDomainPurposeResource, Operator: op})
	require.NoError(t, err)

	// 非法 domain / purpose → 参数错误。
	_, err = svc.Create(ctx, &dtooauthas.TrustDomainCreateReq{Domain: "https://evil.example.com", Purpose: model.OAuthTrustDomainPurposeCIMD, Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthTrustDomainParamInvalidError)), "err=%v", err)
	_, err = svc.Create(ctx, &dtooauthas.TrustDomainCreateReq{Domain: "a.example.com", Purpose: "bogus", Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthTrustDomainParamInvalidError)), "err=%v", err)

	// 列表 + keyword + 分页。
	list, err := svc.PageList(ctx, &dtooauthas.TrustDomainListReq{Keyword: "example", Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 2, list.Total)
	require.Len(t, list.List, 2)
	list, err = svc.PageList(ctx, &dtooauthas.TrustDomainListReq{Keyword: "nomatch", Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 0, list.Total)
	list, err = svc.PageList(ctx, &dtooauthas.TrustDomainListReq{Page: 1, PageSize: 1, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 2, list.Total)
	require.Len(t, list.List, 1)

	// Update：改名冲突检测；普通更新。
	other, err := svc.Create(ctx, &dtooauthas.TrustDomainCreateReq{Domain: "billing.example.com", Purpose: model.OAuthTrustDomainPurposeCIMD, Operator: op})
	require.NoError(t, err)
	err = svc.Update(ctx, &dtooauthas.TrustDomainUpdateReq{
		TrustDomainID: createResp.TrustDomainID, Domain: "billing.example.com", Purpose: model.OAuthTrustDomainPurposeCIMD, Operator: op,
	})
	require.True(t, errors.Is(err, code.GetError(code.OAuthTrustDomainConflictError)), "err=%v", err)
	err = svc.Update(ctx, &dtooauthas.TrustDomainUpdateReq{
		TrustDomainID: createResp.TrustDomainID, Domain: "portal.example.com", Purpose: model.OAuthTrustDomainPurposeResource, VerifiedBy: "manual", Note: "new", Operator: op,
	})
	require.NoError(t, err)
	got, _ = svc.Detail(ctx, &dtooauthas.TrustDomainDetailReq{TrustDomainID: createResp.TrustDomainID, Operator: op})
	require.Equal(t, "portal.example.com", got.Domain)
	require.Equal(t, model.OAuthTrustDomainPurposeResource, got.Purpose)
	require.Equal(t, "new", got.Note)

	// 启停。
	err = svc.UpdateStatus(ctx, &dtooauthas.TrustDomainStatusUpdateReq{TrustDomainID: createResp.TrustDomainID, Status: model.OAuthTrustDomainStatusDisable, Operator: op})
	require.NoError(t, err)
	got, _ = svc.Detail(ctx, &dtooauthas.TrustDomainDetailReq{TrustDomainID: createResp.TrustDomainID, Operator: op})
	require.Equal(t, model.OAuthTrustDomainStatusDisable, got.Status)
	err = svc.UpdateStatus(ctx, &dtooauthas.TrustDomainStatusUpdateReq{TrustDomainID: createResp.TrustDomainID, Status: "bogus", Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthTrustDomainParamInvalidError)), "err=%v", err)

	// 删除 + 软删后同 (domain, purpose) 可重建。
	require.NoError(t, svc.Delete(ctx, &dtooauthas.TrustDomainDeleteReq{TrustDomainID: createResp.TrustDomainID, Operator: op}))
	_, err = svc.Detail(ctx, &dtooauthas.TrustDomainDetailReq{TrustDomainID: createResp.TrustDomainID, Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthTrustDomainNotExistError)), "err=%v", err)
	_, err = svc.Create(ctx, &dtooauthas.TrustDomainCreateReq{Domain: "portal.example.com", Purpose: model.OAuthTrustDomainPurposeResource, Operator: op})
	require.NoError(t, err, "软删后同 (domain, purpose) 应可重建")
	_ = other

	// 审计：create/update/delete 均写入（平台级 tenantID 为空）。
	var audits []model.AuditLogEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Find(&audits).Error)
	counts := map[model.AuditAction]int{}
	for _, a := range audits {
		counts[a.Action]++
		if a.Action == model.AuditActionOAuthTrustDomainCreate || a.Action == model.AuditActionOAuthTrustDomainUpdate || a.Action == model.AuditActionOAuthTrustDomainDelete {
			if a.TenantID != "" {
				t.Fatalf("platform trust domain audit tenantID = %q, want empty", a.TenantID)
			}
			if !strings.Contains(a.Detail, `"actorRole":"platform_admin"`) {
				t.Fatalf("audit detail lacks actorRole: %s", a.Detail)
			}
		}
	}
	if counts[model.AuditActionOAuthTrustDomainCreate] != 4 || counts[model.AuditActionOAuthTrustDomainUpdate] != 2 || counts[model.AuditActionOAuthTrustDomainDelete] != 1 {
		t.Fatalf("trust domain audit counts = %+v", counts)
	}
}

func TestCIMDPolicyCRUD(t *testing.T) {
	db := setupPlatformDB(t)
	ctx := context.Background()
	op := pOperator()
	clientA := pSeedClient(t, db, "t1", "client_a", "Orders Client")
	clientB := pSeedClient(t, db, "t1", "client_b", "Billing Client")
	svc := NewCIMDPolicySvc(nil)

	const cimdURL = "https://client.example.com/oauth/client-metadata.json"
	resp, err := svc.Create(ctx, &dtooauthas.CIMDPolicyCreateReq{ClientID: cimdURL, ApplicationClientID: clientA.ID, Operator: op})
	require.NoError(t, err)
	require.NotEmpty(t, resp.PolicyID)

	// 详情/列表：回填 applicationClientName；keyword 可按客户端名匹配。
	detail, err := svc.Detail(ctx, &dtooauthas.CIMDPolicyDetailReq{PolicyID: resp.PolicyID, Operator: op})
	require.NoError(t, err)
	require.Equal(t, cimdURL, detail.ClientID)
	require.Equal(t, clientA.ID, detail.ApplicationClientID)
	require.Equal(t, "Orders Client", detail.ApplicationClientName)
	require.Equal(t, model.OAuthCIMDPolicyStatusEnable, detail.Status)
	list, err := svc.PageList(ctx, &dtooauthas.CIMDPolicyListReq{Keyword: "Orders Client", Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	list, err = svc.PageList(ctx, &dtooauthas.CIMDPolicyListReq{Keyword: "nomatch", Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 0, list.Total)

	// client_id 冲突 / 非法 client_id / 不存在的 application_client。
	_, err = svc.Create(ctx, &dtooauthas.CIMDPolicyCreateReq{ClientID: cimdURL, ApplicationClientID: clientB.ID, Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthCIMDPolicyConflictError)), "err=%v", err)
	_, err = svc.Create(ctx, &dtooauthas.CIMDPolicyCreateReq{ClientID: "http://client.example.com/meta.json", ApplicationClientID: clientA.ID, Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthCIMDPolicyParamInvalidError)), "err=%v", err)
	_, err = svc.Create(ctx, &dtooauthas.CIMDPolicyCreateReq{ClientID: "https://other.example.com/meta.json", ApplicationClientID: "not-exist", Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthCIMDPolicyParamInvalidError)), "err=%v", err)

	// 编辑绑定到另一个 application_client；启停；删除；软删后重建同 client_id。
	require.NoError(t, svc.Update(ctx, &dtooauthas.CIMDPolicyUpdateReq{PolicyID: resp.PolicyID, ApplicationClientID: clientB.ID, Operator: op}))
	detail, _ = svc.Detail(ctx, &dtooauthas.CIMDPolicyDetailReq{PolicyID: resp.PolicyID, Operator: op})
	require.Equal(t, "Billing Client", detail.ApplicationClientName)
	require.NoError(t, svc.UpdateStatus(ctx, &dtooauthas.CIMDPolicyStatusUpdateReq{PolicyID: resp.PolicyID, Status: model.OAuthCIMDPolicyStatusDisable, Operator: op}))
	detail, _ = svc.Detail(ctx, &dtooauthas.CIMDPolicyDetailReq{PolicyID: resp.PolicyID, Operator: op})
	require.Equal(t, model.OAuthCIMDPolicyStatusDisable, detail.Status)
	require.NoError(t, svc.Delete(ctx, &dtooauthas.CIMDPolicyDeleteReq{PolicyID: resp.PolicyID, Operator: op}))
	// 默认无行即拒绝：删除后 GetByClientID 为 nil（旧 OIDC 侧据此拒绝）。
	gone, err := dao.NewOAuthCIMDPolicyDao().GetByClientID(ctx, cimdURL)
	require.NoError(t, err)
	require.Nil(t, gone)
	_, err = svc.Create(ctx, &dtooauthas.CIMDPolicyCreateReq{ClientID: cimdURL, ApplicationClientID: clientA.ID, Operator: op})
	require.NoError(t, err, "软删后同 client_id 应可重建")

	var audits []model.AuditLogEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Find(&audits).Error)
	actions := map[model.AuditAction]int{}
	for _, a := range audits {
		actions[a.Action]++
	}
	if actions[model.AuditActionOAuthCIMDPolicyCreate] != 2 || actions[model.AuditActionOAuthCIMDPolicyUpdate] < 2 || actions[model.AuditActionOAuthCIMDPolicyDelete] != 1 {
		t.Fatalf("cimd policy audit counts = %+v", actions)
	}
}

func TestPlatformGrantRevokeAndAuditLog(t *testing.T) {
	db := setupPlatformDB(t)
	ctx := context.Background()
	op := pOperator()
	pSeedTenant(t, db, "t1", "晨星科技")
	pSeedTenant(t, db, "t2", "星河物流")
	p1 := &model.PersonEntity{Name: "Alice", Username: model.StrPtr("alice")}
	require.NoError(t, db.Create(p1).Error)
	p2 := &model.PersonEntity{Name: "Bob", Username: model.StrPtr("bob")}
	require.NoError(t, db.Create(p2).Error)
	u1 := &model.UserEntity{TenantID: "t1", PersonID: p1.ID, UserType: model.UserTypeMember, Name: "Alice", Status: model.UserStatusActive}
	require.NoError(t, db.Create(u1).Error)
	app := pSeedApp(t, db, "t1", "grant_app", "Order App")
	r1 := pSeedResource(t, db, "t1", app.ID, "https://r1.t1.example.com/mcp", model.APIResourceKindMCP)
	r2 := pSeedResource(t, db, "t1", app.ID, "https://r2.t1.example.com/mcp", model.APIResourceKindMCP)
	pSeedClient(t, db, "t1", "mcp_client", "Orders Client")

	g1 := pSeedGrant(t, db, "t1", p1.ID, u1.ID, "mcp_client", r1.ID, model.ScopeList{"orders:read"}, 1)
	g2 := pSeedGrant(t, db, "t2", p1.ID, "member-t2", "mcp_client", r1.ID, model.ScopeList{"orders:read"}, 1)
	g3 := pSeedGrant(t, db, "t1", p2.ID, "member-p2", "mcp_client", r1.ID, model.ScopeList{"orders:read"}, 1)
	g4 := pSeedGrant(t, db, "t2", p2.ID, "member-p2b", "mcp_client", r2.ID, model.ScopeList{"orders:read"}, 1)
	exp := time.Now().Add(time.Hour)
	for i, g := range []*model.OAuthGrantEntity{g1, g2} {
		rid := "req-" + g.ID
		require.NoError(t, db.Create(&model.OAuthGrantRequestEntity{GrantID: g.ID, RequestID: rid, TenantID: g.TenantID}).Error)
		require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{TokenHash: "tok-" + g.ID, RequestID: rid, GrantID: g.ID, ExpiresAt: exp}).Error)
		require.NoError(t, db.Create(&model.OAuthAccessTokenEntity{Signature: "sig-" + g.ID, RequestID: rid, GrantID: g.ID, ExpiresAt: exp}).Error)
		_ = i
	}

	svc := NewPlatformGrantSvc(nil)
	// 至少一个条件；否则条件必填错误。
	_, err := svc.Revoke(ctx, &dtooauthas.OAuthGrantRevokeReq{Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthGrantRevokeConditionRequiredError)), "err=%v", err)

	// 按租户兜底撤销：t1 的 g1/g3 撤销；t2 的 g2/g4 不受影响。
	res, err := svc.Revoke(ctx, &dtooauthas.OAuthGrantRevokeReq{TenantID: "t1", Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 2, res.RevokedGrants)
	require.EqualValues(t, 1, res.RevokedRefreshTokens, "仅 g1 有 refresh 行")
	got1, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, "t1"), g1.ID)
	got3, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, "t1"), g3.ID)
	got2, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, "t2"), g2.ID)
	require.Equal(t, model.OAuthGrantStatusRevoked, got1.Status)
	require.Equal(t, 2, got1.Version)
	require.Equal(t, model.OAuthGrantRevokedByPlatform, got1.RevokedBy)
	require.Equal(t, model.OAuthGrantStatusRevoked, got3.Status)
	require.Equal(t, model.OAuthGrantStatusActive, got2.Status)
	require.Equal(t, 1, got2.Version)
	refreshes, _ := dao.NewOAuthRefreshTokenDao().GetListByCond(ctx, &dao.OAuthRefreshTokenCond{GrantID: g1.ID})
	require.Len(t, refreshes, 1)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagDisable, refreshes[0].Active)
	accesses, _ := dao.NewOAuthAccessTokenDao().GetListByCond(dbclient.CurrentTenantContext(ctx, "t1"), &dao.OAuthAccessTokenCond{GrantID: g1.ID})
	require.Empty(t, accesses)

	// 按 person 跨租户撤销：p2 只剩 g4（g3 已撤）。
	res, err = svc.Revoke(ctx, &dtooauthas.OAuthGrantRevokeReq{PersonID: p2.ID, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 1, res.RevokedGrants)
	got4, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, "t2"), g4.ID)
	require.Equal(t, model.OAuthGrantStatusRevoked, got4.Status)
	require.Equal(t, model.OAuthGrantRevokedByPlatform, got4.RevokedBy)

	// 按 resource 撤销：r1 仅剩 g2（t2）→ 撤销。
	res, err = svc.Revoke(ctx, &dtooauthas.OAuthGrantRevokeReq{ResourceID: r1.ID, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 1, res.RevokedGrants)
	got2, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, "t2"), g2.ID)
	require.Equal(t, model.OAuthGrantStatusRevoked, got2.Status)
	// 全部已撤销后再撤 → 0（幂等，不报错）。
	res, err = svc.Revoke(ctx, &dtooauthas.OAuthGrantRevokeReq{ClientID: "mcp_client", Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 0, res.RevokedGrants)

	// 审计：4 条 oauth_grant.revoke（t1 2 条 + g4 + g2），带 revokedBy=platform / actorRole=platform_admin。
	var revokeAudits []model.AuditLogEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("action = ?", model.AuditActionOAuthGrantRevoke).Find(&revokeAudits).Error)
	require.Len(t, revokeAudits, 4)
	for _, a := range revokeAudits {
		if a.TenantID != "t1" && a.TenantID != "t2" {
			t.Fatalf("revoke audit tenantID = %q", a.TenantID)
		}
		if !strings.Contains(a.Detail, `"revokedBy":"platform"`) || !strings.Contains(a.Detail, `"actorRole":"platform_admin"`) {
			t.Fatalf("revoke audit detail = %s", a.Detail)
		}
		if a.ClientIDHash == "" {
			t.Fatalf("revoke audit missing client_id_hash: %+v", a)
		}
	}

	// ---- 授权审计查询（/v1/platform/oauth-audit-logs）----
	auditSvc := NewOAuthAuditLogSvc(nil)
	// 追加 consent / deny / 管理类审计，覆盖 actionType/actorRole/target 映射。
	writeAudit(ctx, nil, auditEvent{
		Action: model.AuditActionConsentApprove, TargetType: model.AuditTargetTypeOAuthGrant,
		TargetID: "grant-consent", TenantID: "t1", ClientID: "mcp_client",
		Detail:   map[string]any{"grantID": "grant-consent", "clientID": "mcp_client", "resourceID": r1.ID, "personID": p1.ID, "decision": "approve"},
		Operator: objidentity.Operator{UserID: u1.ID, PersonID: p1.ID},
	})
	writeAudit(ctx, nil, auditEvent{
		Action: model.AuditActionConsentDeny, TargetType: model.AuditTargetTypeOAuthGrant,
		TargetID: "grant-deny", TenantID: "t1", ClientID: "mcp_client",
		Detail:   map[string]any{"grantID": "grant-deny", "clientID": "mcp_client", "resourceID": r1.ID, "decision": "deny"},
		Operator: objidentity.Operator{UserID: u1.ID, PersonID: p1.ID},
	})
	writeAudit(ctx, nil, auditEvent{
		Action: model.AuditActionOAuthScopeCreate, TargetType: model.AuditTargetTypeAPIResourceScope,
		TargetID: "scope-1", TenantID: "t1", Operator: objidentity.Operator{UserID: u1.ID, PersonID: p1.ID},
		Detail: map[string]any{"resourceID": r1.ID, "code": "orders:read", "name": "读订单"},
	})

	all, err := auditSvc.PageList(ctx, &dtooauthas.OAuthAuditLogListReq{Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 7, all.Total, "4 撤销 + consent + deny + scope")
	require.Len(t, all.List, 7)

	byAction := map[dtooauthas.OAuthAuditActionType][]dtooauthas.OAuthAuditLogItem{}
	for _, it := range all.List {
		byAction[it.ActionType] = append(byAction[it.ActionType], it)
	}
	require.Len(t, byAction[dtooauthas.OAuthAuditActionTypeRevoke], 4)
	require.Len(t, byAction[dtooauthas.OAuthAuditActionTypeConsent], 1)
	require.Len(t, byAction[dtooauthas.OAuthAuditActionTypeDeny], 1)
	require.Len(t, byAction[dtooauthas.OAuthAuditActionTypeAdmin], 1)

	consent := byAction[dtooauthas.OAuthAuditActionTypeConsent][0]
	require.Equal(t, dtooauthas.OAuthAuditActorRoleUser, consent.ActorRole)
	require.Equal(t, "Alice", consent.ActorName)
	require.Equal(t, "晨星科技", consent.TenantName)
	require.Equal(t, "Orders Client → 资源 "+r1.Audience, consent.Target)
	require.Contains(t, consent.Detail, `"decision":"approve"`)
	require.Greater(t, consent.CreatedAt, int64(0))

	for _, it := range byAction[dtooauthas.OAuthAuditActionTypeRevoke] {
		require.Equal(t, dtooauthas.OAuthAuditActorRolePlatformAdmin, it.ActorRole)
		require.Contains(t, it.Target, "Orders Client → 资源 ")
	}
	adminItem := byAction[dtooauthas.OAuthAuditActionTypeAdmin][0]
	require.Equal(t, dtooauthas.OAuthAuditActorRoleTenantAdmin, adminItem.ActorRole)
	require.Contains(t, adminItem.Target, "orders:read")

	// 过滤：actionType=revoke；keyword 命中 client_id（mcp_client 相关 consent/deny/revoke）。
	onlyRevoke, err := auditSvc.PageList(ctx, &dtooauthas.OAuthAuditLogListReq{ActionType: dtooauthas.OAuthAuditActionTypeRevoke, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 4, onlyRevoke.Total)
	onlyDeny, err := auditSvc.PageList(ctx, &dtooauthas.OAuthAuditLogListReq{ActionType: dtooauthas.OAuthAuditActionTypeDeny, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 1, onlyDeny.Total)
	kw, err := auditSvc.PageList(ctx, &dtooauthas.OAuthAuditLogListReq{Keyword: "scope-1", Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 1, kw.Total)
	require.Equal(t, dtooauthas.OAuthAuditActionTypeAdmin, kw.List[0].ActionType)

	// 非法 actionType → 参数错误；未来时间窗 → 0 条。
	_, err = auditSvc.PageList(ctx, &dtooauthas.OAuthAuditLogListReq{ActionType: "bogus", Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthAuditLogParamInvalidError)), "err=%v", err)
	future, err := auditSvc.PageList(ctx, &dtooauthas.OAuthAuditLogListReq{StartTime: time.Now().Add(time.Hour).Unix(), Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 0, future.Total)
	// 分页：Page=1 PageSize=2 → total 7、list 2。
	paged, err := auditSvc.PageList(ctx, &dtooauthas.OAuthAuditLogListReq{Page: 1, PageSize: 2, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 7, paged.Total)
	require.Len(t, paged.List, 2)
	// 只返回 MCP 授权相关动作：非 OAuth 的审计（如 login）不出现。
	require.NoError(t, db.Create(&model.AuditLogEntity{Action: model.AuditActionLogin, Result: model.AuditResultSuccess, TenantID: "t1", ActorPersonID: p1.ID}).Error)
	all, _ = auditSvc.PageList(ctx, &dtooauthas.OAuthAuditLogListReq{Operator: op})
	require.EqualValues(t, 7, all.Total)
}

func TestPlatformAPIScopeCRUDAndShrink(t *testing.T) {
	db := setupPlatformDB(t)
	ctx := context.Background()
	op := pOperator()
	app := pSeedApp(t, db, "t1", "scope_app", "Scope App")
	res := pSeedResource(t, db, "t1", app.ID, "https://scope.t1.example.com/mcp", model.APIResourceKindMCP)
	g1 := pSeedGrant(t, db, "t1", "p1", "m1", "mcp_client", res.ID, model.ScopeList{"orders:read", "orders:write"}, 2)
	g2 := pSeedGrant(t, db, "t2", "p1", "m2", "mcp_client", res.ID, model.ScopeList{"orders:read", "orders:write"}, 1)

	svc := NewAPIScopeSvc(nil)
	read, err := svc.Create(ctx, &dtooauthas.APIScopeCreateReq{ResourceID: res.ID, Code: "orders:read", Name: "读取订单", Description: "读", Operator: op})
	require.NoError(t, err)
	write, err := svc.Create(ctx, &dtooauthas.APIScopeCreateReq{ResourceID: res.ID, Code: "orders:write", Name: "写订单", Operator: op})
	require.NoError(t, err)
	// scope 行 tenant_id = 资源归属租户。
	var sc model.APIResourceScopeEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("id = ?", read.ScopeID).Take(&sc).Error)
	require.Equal(t, "t1", sc.TenantID)

	// 冲突 / 非法 code / 不存在的资源。
	_, err = svc.Create(ctx, &dtooauthas.APIScopeCreateReq{ResourceID: res.ID, Code: "orders:read", Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthScopeCodeConflictError)), "err=%v", err)
	_, err = svc.Create(ctx, &dtooauthas.APIScopeCreateReq{ResourceID: res.ID, Code: "bad code", Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthScopeParamInvalidError)), "err=%v", err)
	_, err = svc.Create(ctx, &dtooauthas.APIScopeCreateReq{ResourceID: "not-exist", Code: "x", Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthResourceNotExistError)), "err=%v", err)

	// 列表。
	list, err := svc.List(ctx, &dtooauthas.APIScopeListReq{ResourceID: res.ID, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 2, list.Total)
	for _, it := range list.List {
		require.Greater(t, it.CreatedAt, int64(0))
		require.Greater(t, it.UpdatedAt, int64(0), "scope updatedAt 需回传")
	}

	// 停用 write scope：跨租户收缩所有 active grant 并 version+1。
	require.NoError(t, svc.Update(ctx, &dtooauthas.APIScopeUpdateReq{
		ResourceID: res.ID, ScopeID: write.ScopeID, Name: "写订单", Description: "写", Status: model.APIResourceScopeStatusDisable, Operator: op,
	}))
	got1, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, "t1"), g1.ID)
	got2, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, "t2"), g2.ID)
	require.Equal(t, 3, got1.Version)
	require.Equal(t, []string{"orders:read"}, []string(got1.Scopes))
	require.Equal(t, 2, got2.Version)
	require.Equal(t, []string{"orders:read"}, []string(got2.Scopes))

	// 删除 read scope：再收缩，scopes 清空、version 再 +1。
	require.NoError(t, svc.Delete(ctx, &dtooauthas.APIScopeDeleteReq{ResourceID: res.ID, ScopeID: read.ScopeID, Operator: op}))
	got1, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, "t1"), g1.ID)
	require.Equal(t, 4, got1.Version)
	require.Empty(t, got1.Scopes)
	list, _ = svc.List(ctx, &dtooauthas.APIScopeListReq{ResourceID: res.ID, Operator: op})
	require.EqualValues(t, 1, list.Total)

	// app-less api 资源（owner=""）：scope tenant_id 为空、同样可管理。
	legacy := pSeedResource(t, db, "", "", "https://legacy.example.com/api", model.APIResourceKindAPI)
	ls, err := svc.Create(ctx, &dtooauthas.APIScopeCreateReq{ResourceID: legacy.ID, Code: "directory.read", Name: "读目录", Operator: op})
	require.NoError(t, err)
	var lsc model.APIResourceScopeEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Where("id = ?", ls.ScopeID).Take(&lsc).Error)
	require.Equal(t, "", lsc.TenantID)
	ll, err := svc.List(ctx, &dtooauthas.APIScopeListReq{ResourceID: legacy.ID, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 1, ll.Total)

	// 审计：scope create/update/delete 存在，tenantID = 资源归属租户，actorRole=platform_admin。
	var audits []model.AuditLogEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(ctx)).Find(&audits).Error)
	seen := map[model.AuditAction]int{}
	for _, a := range audits {
		seen[a.Action]++
		if a.Action == model.AuditActionOAuthScopeUpdate || a.Action == model.AuditActionOAuthScopeDelete {
			if a.TenantID != "t1" || !strings.Contains(a.Detail, `"actorRole":"platform_admin"`) {
				t.Fatalf("scope audit = tenant:%q detail:%s", a.TenantID, a.Detail)
			}
		}
	}
	if seen[model.AuditActionOAuthScopeCreate] != 3 || seen[model.AuditActionOAuthScopeUpdate] != 1 || seen[model.AuditActionOAuthScopeDelete] != 1 {
		t.Fatalf("scope audit counts = %+v", seen)
	}
}

func TestOAuthQuotaDefaults(t *testing.T) {
	db := setupPlatformDB(t)
	svc := NewOAuthQuotaSvc(nil)
	resp, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, 50, resp.CIMDFetchRatePerMinute)
	require.Equal(t, 5120, resp.CIMDMaxDocumentBytes)
	require.Equal(t, 5, resp.CIMDFetchTimeoutSeconds)
	require.Equal(t, 200, resp.MaxResourcesPerTenant)
	require.Equal(t, 32, resp.MaxScopesPerResource)
	_ = db
}
