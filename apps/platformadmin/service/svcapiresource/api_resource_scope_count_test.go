package svcapiresource

import (
	"context"
	"testing"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapiresource"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// TestAPIResourceListScopeCountAndKind 覆盖 T15 前端 platform api-resource 列表依赖的
// scopeCount / resourceKind / verificationStatus 回读：scopeCount 按 resource_id 统计
// 未删除的 scope 定义数（含停用，不含软删），且必须能跨租户统计（scope 是租户表）。
func TestAPIResourceListScopeCountAndKind(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.APIResourceEntity{}, &model.APIResourceScopeEntity{}, &model.ApplicationEntity{}, &model.AuditLogEntity{})
	app := &model.ApplicationEntity{Code: "app_scope", Name: "应用 scope", Status: model.AppStatusEnable}
	if err := db.Create(app).Error; err != nil {
		t.Fatalf("seed app: %v", err)
	}

	// 租户 t1 的 MCP 已验资源；租户 t2 的 MCP pending 资源；app-less 内置 api 资源。
	resA := &model.APIResourceEntity{
		AppID: app.ID, Audience: "https://scope-count-a.example.com/mcp", Name: "A 资源",
		ResourceKind: model.APIResourceKindMCP, OwnerTenantID: "t1",
		Status: model.APIResourceStatusEnable, VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	resB := &model.APIResourceEntity{
		AppID: app.ID, Audience: "https://scope-count-b.example.com/mcp", Name: "B 资源",
		ResourceKind: model.APIResourceKindMCP, OwnerTenantID: "t2",
		Status: model.APIResourceStatusEnable, VerificationStatus: model.APIResourceVerificationStatusPending,
	}
	resC := &model.APIResourceEntity{
		Audience: "scope_count_builtin", Name: "内置 API 资源", ResourceKind: model.APIResourceKindAPI,
		OwnerTenantID: "", Status: model.APIResourceStatusEnable, VerificationStatus: model.APIResourceVerificationStatusPending,
	}
	for _, r := range []*model.APIResourceEntity{resA, resB, resC} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("seed resource: %v", err)
		}
	}
	for _, sc := range []*model.APIResourceScopeEntity{
		{TenantID: "t1", ResourceID: resA.ID, Code: "a:read", Name: "读", Status: model.APIResourceScopeStatusEnable},
		{TenantID: "t1", ResourceID: resA.ID, Code: "a:write", Name: "写", Status: model.APIResourceScopeStatusDisable},
		{TenantID: "t2", ResourceID: resB.ID, Code: "b:read", Name: "读", Status: model.APIResourceScopeStatusEnable},
	} {
		if err := db.Create(sc).Error; err != nil {
			t.Fatalf("seed scope: %v", err)
		}
	}
	// 软删的 scope 不计入：删掉 B 的唯一 scope。
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("resource_id = ? AND code = ?", resB.ID, "b:read").Delete(&model.APIResourceScopeEntity{}).Error; err != nil {
		t.Fatalf("soft delete scope: %v", err)
	}

	svc := NewAPIResourceSvc(nil)
	// 平台请求作用域不是 t1/t2（这里用 "" 平台上下文）——scopeCount 必须显式跨租户读取。
	ctx, _ := testutil.NewRequestCtx("", "platform-op")
	list, err := svc.List(ctx, &dtoapiresource.APIResourceListReq{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if list.Total != 3 || len(list.List) != 3 {
		t.Fatalf("list total=%d len=%d, want 3", list.Total, len(list.List))
	}
	byID := map[string]dtoapiresource.APIResourceListItem{}
	for _, it := range list.List {
		byID[it.APIResourceID] = it
	}
	a := byID[resA.ID]
	if a.ScopeCount != 2 {
		t.Errorf("resA scopeCount = %d, want 2（enable+disable 未删 scope 均计入）", a.ScopeCount)
	}
	if a.ResourceKind != model.APIResourceKindMCP || a.VerificationStatus != model.APIResourceVerificationStatusVerified {
		t.Errorf("resA kind/verify = %q/%q", a.ResourceKind, a.VerificationStatus)
	}
	b := byID[resB.ID]
	if b.ScopeCount != 0 {
		t.Errorf("resB scopeCount = %d, want 0（软删 scope 不计入）", b.ScopeCount)
	}
	if b.ResourceKind != model.APIResourceKindMCP || b.VerificationStatus != model.APIResourceVerificationStatusPending {
		t.Errorf("resB kind/verify = %q/%q", b.ResourceKind, b.VerificationStatus)
	}
	c := byID[resC.ID]
	if c.ScopeCount != 0 || c.ResourceKind != model.APIResourceKindAPI || !c.Builtin {
		t.Errorf("resC = %+v", c)
	}

	// 新增一个 scope 后列表计数即时更新（不能缓存旧值）。
	scope := &model.APIResourceScopeEntity{TenantID: "t2", ResourceID: resB.ID, Code: "b:new", Name: "新", Status: model.APIResourceScopeStatusEnable}
	if err := db.Create(scope).Error; err != nil {
		t.Fatalf("seed scope new: %v", err)
	}
	list, err = svc.List(ctx, &dtoapiresource.APIResourceListReq{})
	if err != nil {
		t.Fatalf("list after scope add: %v", err)
	}
	for _, it := range list.List {
		if it.APIResourceID == resB.ID && it.ScopeCount != 1 {
			t.Errorf("resB scopeCount after add = %d, want 1", it.ScopeCount)
		}
	}
}
