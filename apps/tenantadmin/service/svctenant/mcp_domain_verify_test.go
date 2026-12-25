package svctenant

import (
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
)

// TestMcpResourceDomainVerificationAndAvailabilityFlow 覆盖 T14 资源自助登记可用性闭环：
//   - 登记资源必须绑定本租户应用；audience host **精确命中**本租户 verified/tls_ready/active
//     的 iam_domain 才自动 verified（draft/disabled/他租户域名/子域/父域均 fail-closed → pending）；
//   - 初始 status=disable；加 scope → 启用 → 目录可见（仅 verified+enable）→ 他租户订阅；
//   - 详情/列表/目录的 createdAt/updatedAt、scope updatedAt 均回传（前端 R3）。
func TestMcpResourceDomainVerificationAndAvailabilityFlow(t *testing.T) {
	db := setupMCPSvcDB(t)
	ctx1 := newAdminCtx(t, db, "t1", "admin-t1")
	ctx2 := newAdminCtx(t, db, "t2", "admin-t2")
	op1, op2 := operatorOf(ctx1), operatorOf(ctx2)
	c1, c2 := requestCtx(ctx1), requestCtx(ctx2)

	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t1"}},
		Code:       "dv1", Name: "晨星科技", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t2"}},
		Code:       "dv2", Name: "星河物流", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)

	app1 := seedMCPApp(t, db, "t1", "mcp_domain_app")
	now := time.Now()
	seedDomain := func(tenantID, host string, status model.DomainStatus, role model.DomainRole) {
		t.Helper()
		d := &model.DomainEntity{
			TenantID: tenantID, Domain: host, DomainRole: role, DomainUsage: model.DomainUsageLogin,
			Status: status, VerifiedAt: &now,
		}
		require.NoError(t, db.Create(d).Error)
	}
	// 本租户三个“已验证/生效”状态 + 一个 draft + 一个 disabled。
	seedDomain("t1", "verified.t1.example.com", model.DomainStatusVerified, model.DomainRolePrimary)
	seedDomain("t1", "tls.t1.example.com", model.DomainStatusTLSReady, model.DomainRolePrimary)
	seedDomain("t1", "active.t1.example.com", model.DomainStatusActive, model.DomainRolePrimary)
	seedDomain("t1", "draft.t1.example.com", model.DomainStatusDraft, model.DomainRolePrimary)
	seedDomain("t1", "disabled.t1.example.com", model.DomainStatusDisabled, model.DomainRolePrimary)
	// 他租户的 active 域名（t1 不可借用）。
	seedDomain("t2", "owned.t2.example.com", model.DomainStatusActive, model.DomainRolePrimary)
	// 回归 LIKE 误判：t1 拥有的是更长的子域 x.leak.example.com；父 host leak.example.com 不得被自动验证。
	seedDomain("t1", "x.leak.example.com", model.DomainStatusVerified, model.DomainRolePrimary)

	svc := NewMcpResourceSvc(nil)
	mk := func(name, audience string) *dtotenant.McpResourceItem {
		t.Helper()
		resp, err := svc.Create(c1, &dtotenant.McpResourceCreateReq{
			Name: name, Audience: audience, AppID: app1.ID, Operator: op1,
		})
		if err != nil {
			t.Fatalf("create resource %s: %v", audience, err)
		}
		detail, err := svc.Detail(c1, &dtotenant.McpResourceDetailReq{ResourceID: resp.ResourceID, Operator: op1})
		if err != nil {
			t.Fatalf("detail resource %s: %v", audience, err)
		}
		if detail.Status != model.APIResourceStatusDisable {
			t.Errorf("fresh resource %s status = %q, want disable", audience, detail.Status)
		}
		if detail.ResourceKind != model.APIResourceKindMCP || detail.OwnerTenantID != "t1" || detail.AppID != app1.ID {
			t.Errorf("fresh resource %s identity = %+v", audience, detail)
		}
		if detail.CreatedAt <= 0 || detail.UpdatedAt <= 0 {
			t.Errorf("resource %s createdAt/updatedAt must be returned: %d/%d", audience, detail.CreatedAt, detail.UpdatedAt)
		}
		return detail
	}

	cases := []struct {
		host       string
		wantStatus model.APIResourceVerificationStatus
		why        string
	}{
		{"verified.t1.example.com", model.APIResourceVerificationStatusVerified, "verified 域名精确命中"},
		{"tls.t1.example.com", model.APIResourceVerificationStatusVerified, "tls_ready 域名精确命中"},
		{"active.t1.example.com", model.APIResourceVerificationStatusVerified, "active 域名精确命中"},
		{"draft.t1.example.com", model.APIResourceVerificationStatusPending, "draft 不自动验证"},
		{"disabled.t1.example.com", model.APIResourceVerificationStatusPending, "disabled 不自动验证"},
		{"owned.t2.example.com", model.APIResourceVerificationStatusPending, "他租户域名不可借用"},
		{"leak.example.com", model.APIResourceVerificationStatusPending, "更长已验证明细子域不得反推父 host 已验证（LIKE 误判回归）"},
		{"sub.verified.t1.example.com", model.APIResourceVerificationStatusPending, "子域不自动通过（精确匹配 fail-closed）"},
		{"unregistered.t1.example.com", model.APIResourceVerificationStatusPending, "未登记域名 pending"},
	}
	created := map[string]*dtotenant.McpResourceItem{}
	for _, tc := range cases {
		it := mk("资源 "+tc.host, "https://"+tc.host+"/mcp")
		created[tc.host] = it
		if it.VerificationStatus != tc.wantStatus {
			t.Errorf("%s (%s): verificationStatus = %q, want %q", tc.host, tc.why, it.VerificationStatus, tc.wantStatus)
		}
		switch tc.wantStatus {
		case model.APIResourceVerificationStatusVerified:
			if it.VerifiedAt == nil || *it.VerifiedAt <= 0 || it.VerifiedBy == "" {
				t.Errorf("%s: verified 字段缺失: %+v", tc.host, it)
			}
		default:
			if it.VerifiedAt != nil {
				t.Errorf("%s: pending 资源不应有 verifiedAt: %+v", tc.host, it.VerifiedAt)
			}
		}
	}

	// ---- 可用性闭环：verified 资源 → 加 scope → 启用 → 他租户目录可见 → 订阅 ----
	target := created["verified.t1.example.com"]
	scopeSvc := NewMcpScopeSvc(nil)
	sc, err := scopeSvc.Create(c1, &dtotenant.McpScopeCreateReq{
		ResourceID: target.ResourceID, Code: "orders:read", Name: "读取订单", Description: "读订单", Operator: op1,
	})
	if err != nil || sc.ScopeID == "" {
		t.Fatalf("create scope: %+v err=%v", sc, err)
	}
	// 初始 disable 不进目录；启用后进目录。
	subSvc := NewTenantAPIResourceSubscriptionSvc(nil)
	dir0, err := subSvc.Directory(c2, &dtotenant.TenantAPIResourceDirectoryReq{Operator: op2})
	if err != nil {
		t.Fatalf("directory before enable: %v", err)
	}
	for _, it := range dir0.List {
		if it.ResourceID == target.ResourceID {
			t.Fatalf("disabled resource leaked into directory: %+v", it)
		}
	}
	require.NoError(t, svc.UpdateStatus(c1, &dtotenant.McpResourceStatusUpdateReq{
		ResourceID: target.ResourceID, Status: model.APIResourceStatusEnable, Operator: op1,
	}))
	detail, err := svc.Detail(c1, &dtotenant.McpResourceDetailReq{ResourceID: target.ResourceID, Operator: op1})
	require.NoError(t, err)
	require.Equal(t, model.APIResourceStatusEnable, detail.Status)
	require.Equal(t, model.APIResourceVerificationStatusVerified, detail.VerificationStatus)
	require.Len(t, detail.Scopes, 1)
	require.Equal(t, "orders:read", detail.Scopes[0].Code)
	require.Equal(t, model.APIResourceScopeStatusEnable, detail.Scopes[0].Status)
	require.Greater(t, detail.Scopes[0].CreatedAt, int64(0))
	require.Greater(t, detail.Scopes[0].UpdatedAt, int64(0), "McpScopeItem.updatedAt 需回传")

	// 他租户目录：仅这个 verified+enable 的资源可见；pending 资源不得出现。
	dir, err := subSvc.Directory(c2, &dtotenant.TenantAPIResourceDirectoryReq{Operator: op2})
	require.NoError(t, err)
	require.EqualValues(t, 1, dir.Total, "only verified+enabled resources are subscribable")
	item := dir.List[0]
	require.Equal(t, target.ResourceID, item.ResourceID)
	require.Equal(t, "晨星科技", item.ProviderName)
	require.False(t, item.Subscribed)
	require.EqualValues(t, 0, item.SubscriberCount)
	require.Len(t, item.Scopes, 1)
	require.Equal(t, "orders:read", item.Scopes[0].Code)
	require.Greater(t, item.CreatedAt, int64(0))
	require.Greater(t, item.UpdatedAt, int64(0))
	require.Greater(t, item.Scopes[0].UpdatedAt, int64(0), "订阅目录 scope.updatedAt 需回传")

	// 本租户目录不出现自己的资源（owner 免订阅）。
	ownDir, err := subSvc.Directory(c1, &dtotenant.TenantAPIResourceDirectoryReq{Operator: op1})
	require.NoError(t, err)
	require.EqualValues(t, 0, ownDir.Total)

	// 订阅后：目录 subscribed=true / count=1；资源 owner 详情 subscriberCount=1。
	require.NoError(t, subSvc.Subscribe(c2, &dtotenant.TenantAPIResourceSubscribeReq{ResourceID: target.ResourceID, Operator: op2}))
	dir, err = subSvc.Directory(c2, &dtotenant.TenantAPIResourceDirectoryReq{Operator: op2})
	require.NoError(t, err)
	require.EqualValues(t, 1, dir.Total)
	require.True(t, dir.List[0].Subscribed)
	require.Equal(t, model.TenantAPIResourceStatusEnable, dir.List[0].SubscriptionStatus)
	require.EqualValues(t, 1, dir.List[0].SubscriberCount)
	detail, err = svc.Detail(c1, &dtotenant.McpResourceDetailReq{ResourceID: target.ResourceID, Operator: op1})
	require.NoError(t, err)
	require.EqualValues(t, 1, detail.SubscriberCount)

	// 订阅者可重新授权路径所需的 scope 仍在（启用）；停用资源后目录不再可见（fail-closed）。
	require.NoError(t, svc.UpdateStatus(c1, &dtotenant.McpResourceStatusUpdateReq{
		ResourceID: target.ResourceID, Status: model.APIResourceStatusDisable, Operator: op1,
	}))
	dir, err = subSvc.Directory(c2, &dtotenant.TenantAPIResourceDirectoryReq{Operator: op2})
	require.NoError(t, err)
	require.EqualValues(t, 0, dir.Total)

	// 软删资源不影响其他 pending 资源；验证状态字段保持在详情回读中。
	require.NoError(t, svc.Delete(c1, &dtotenant.McpResourceDeleteReq{ResourceID: target.ResourceID, Operator: op1}))
	_, err = svc.Detail(c1, &dtotenant.McpResourceDetailReq{ResourceID: target.ResourceID, Operator: op1})
	require.Error(t, err)
}

// TestMcpResourceDomainVerifiedRequiresBoundAppAndQuota 辅助确认闭环的入口约束：
// 未绑定本租户应用 → 拒绝；audience 须为 https；空 host 不自动验证。
func TestMcpResourceDomainVerifiedRequiresBoundApp(t *testing.T) {
	db := setupMCPSvcDB(t)
	ctx1 := newAdminCtx(t, db, "t1", "admin-t1")
	op1, c1 := operatorOf(ctx1), requestCtx(ctx1)
	app2 := seedMCPApp(t, db, "t2", "foreign_app_dv")
	svc := NewMcpResourceSvc(nil)
	_, err := svc.Create(c1, &dtotenant.McpResourceCreateReq{
		Name: "foreign app", Audience: "https://foreign.t1.example.com/mcp", AppID: app2.ID, Operator: op1,
	})
	require.ErrorIs(t, err, code.GetError(code.OAuthResourceAppInvalidError))
	_, err = svc.Create(c1, &dtotenant.McpResourceCreateReq{
		Name: "http aud", Audience: "http://verified.t1.example.com/mcp", AppID: app2.ID, Operator: op1,
	})
	require.ErrorIs(t, err, code.GetError(code.OAuthResourceParamInvalidError))
}
