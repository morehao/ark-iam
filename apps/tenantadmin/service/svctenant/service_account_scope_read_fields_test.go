package svctenant

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/model"
)

// TestServiceAccountScopeListReadFields 断言 T4 的读字段（resourceKind / verificationStatus /
// scopeCatalog）精确形状：
//   - resourceKind = 资源 resource_kind；
//   - verificationStatus = 资源 verification_status（MCP 的 pending/verified/failed 原样回传）；
//   - scopeCatalog = iam_api_resource_scope 全量（含 disable，按 code 排序）；api 资源为 []。
//
// 这些字段只是 UI 读字段（非授权事实源），无新表/新列/迁移。
func TestServiceAccountScopeListReadFields(t *testing.T) {
	db := setupMCPSvcDB(t)
	tenantID := "t-read-fields"
	admin := seedTestOperator(t, tenantID, true)
	machine := &model.UserEntity{TenantID: tenantID, UserType: model.UserTypeMachine, Name: "svc-read"}
	if err := db.Create(machine).Error; err != nil {
		t.Fatalf("seed machine: %v", err)
	}
	ctx, op := saAdminOp(t, tenantID, admin.ID)

	// MCP 资源（app-less，已验证）：scope 目录含启用 + 停用
	mcpRes := &model.APIResourceEntity{
		AppID: "", Audience: "https://mcp.example.com/mcp", Name: "订单 MCP",
		ResourceKind: model.APIResourceKindMCP, Status: model.APIResourceStatusEnable,
		VerificationStatus: model.APIResourceVerificationStatusVerified, OwnerTenantID: tenantID,
	}
	// MCP 资源（待验证）：verificationStatus 原样回传
	mcpPending := &model.APIResourceEntity{
		AppID: "", Audience: "https://mcp-pending.example.com/mcp", Name: "待验证 MCP",
		ResourceKind: model.APIResourceKindMCP, Status: model.APIResourceStatusEnable,
		VerificationStatus: model.APIResourceVerificationStatusPending, OwnerTenantID: tenantID,
	}
	// API 资源：scopeCatalog 必须为 []
	apiRes := &model.APIResourceEntity{
		AppID: "", Audience: "rpapi", Name: "只读目录 API",
		ResourceKind: model.APIResourceKindAPI, Status: model.APIResourceStatusEnable,
		VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	for _, r := range []*model.APIResourceEntity{mcpRes, mcpPending, apiRes} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("seed api resource: %v", err)
		}
	}

	scopeRows := []*model.APIResourceScopeEntity{
		{TenantID: tenantID, ResourceID: mcpRes.ID, Code: "orders:write", Name: "写入订单", Description: "写入订单", Status: model.APIResourceScopeStatusEnable},
		{TenantID: tenantID, ResourceID: mcpRes.ID, Code: "orders:read", Name: "读取订单", Description: "读取订单", Status: model.APIResourceScopeStatusEnable},
		{TenantID: tenantID, ResourceID: mcpRes.ID, Code: "orders:legacy", Name: "旧 scope", Description: "已停用", Status: model.APIResourceScopeStatusDisable},
		// api 资源的 scope 行不进入 scopeCatalog（api 资源为 []）
		{TenantID: tenantID, ResourceID: apiRes.ID, Code: "directory.read", Name: "只读目录", Status: model.APIResourceScopeStatusEnable},
	}
	for _, row := range scopeRows {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed api resource scope: %v", err)
		}
	}

	// 跨租户订阅的 app-bound MCP 资源：scope 行的 tenant_id = 资源归属租户（owner=other），
	// 必须走显式跨租户读才能拿到 scopeCatalog。
	otherTenantID := "t-other-owner"
	otherApp := &model.ApplicationEntity{Code: "app_other_mcp", Name: "他租户应用", Status: model.AppStatusEnable}
	if err := db.Create(otherApp).Error; err != nil {
		t.Fatalf("seed other app: %v", err)
	}
	if err := db.Create(&model.TenantApplicationEntity{TenantID: tenantID, AppID: otherApp.ID, Status: model.TenantApplicationStatusEnable}).Error; err != nil {
		t.Fatalf("seed subscription: %v", err)
	}
	otherMCP := &model.APIResourceEntity{
		AppID: otherApp.ID, Audience: "https://mcp-other.example.com/mcp", Name: "他租户 MCP",
		ResourceKind: model.APIResourceKindMCP, Status: model.APIResourceStatusEnable,
		VerificationStatus: model.APIResourceVerificationStatusVerified, OwnerTenantID: otherTenantID,
	}
	if err := db.Create(otherMCP).Error; err != nil {
		t.Fatalf("seed other mcp resource: %v", err)
	}
	if err := db.Create(&model.APIResourceScopeEntity{
		TenantID: otherTenantID, ResourceID: otherMCP.ID, Code: "other:read", Name: "他租户 scope",
		Status: model.APIResourceScopeStatusEnable,
	}).Error; err != nil {
		t.Fatalf("seed other mcp scope: %v", err)
	}

	svc := NewServiceAccountScopeSvc(nil)
	list, err := svc.List(ctx, &dtotenant.MachineUserScopeListReq{MachineUserID: machine.ID, Operator: op})
	if err != nil {
		t.Fatalf("list scopes: %v", err)
	}
	byID := map[string]dtotenant.MachineUserScopeItem{}
	for _, it := range list {
		byID[it.ResourceID] = it
	}

	// --- MCP（verified）---
	gotMCP, ok := byID[mcpRes.ID]
	if !ok {
		t.Fatalf("catalog missing mcp resource %s", mcpRes.ID)
	}
	if gotMCP.ResourceKind != model.APIResourceKindMCP {
		t.Errorf("mcp resourceKind = %q, want %q", gotMCP.ResourceKind, model.APIResourceKindMCP)
	}
	if gotMCP.VerificationStatus != model.APIResourceVerificationStatusVerified {
		t.Errorf("mcp verificationStatus = %q, want %q", gotMCP.VerificationStatus, model.APIResourceVerificationStatusVerified)
	}
	// 全量目录（含 disable），按 code 排序
	wantCodes := []string{"orders:legacy", "orders:read", "orders:write"}
	gotCodes := make([]string, 0, len(gotMCP.ScopeCatalog))
	for _, sc := range gotMCP.ScopeCatalog {
		gotCodes = append(gotCodes, sc.Code)
	}
	if strings.Join(gotCodes, ",") != strings.Join(wantCodes, ",") {
		t.Fatalf("scopeCatalog codes = %v, want %v", gotCodes, wantCodes)
	}
	scByCode := map[string]dtotenant.McpScopeItem{}
	for _, sc := range gotMCP.ScopeCatalog {
		scByCode[sc.Code] = sc
	}
	if sc := scByCode["orders:read"]; sc.Name != "读取订单" || sc.Description != "读取订单" || sc.Status != model.APIResourceScopeStatusEnable || sc.ResourceID != mcpRes.ID || sc.ScopeID == "" || sc.CreatedAt <= 0 || sc.UpdatedAt <= 0 {
		t.Errorf("scopeCatalog orders:read item = %+v", sc)
	}
	if sc := scByCode["orders:legacy"]; sc.Status != model.APIResourceScopeStatusDisable || sc.Name != "旧 scope" || sc.Description != "已停用" {
		t.Errorf("scopeCatalog orders:legacy item = %+v (want disabled row preserved)", sc)
	}

	// --- MCP（pending）---
	if gotPending := byID[mcpPending.ID]; gotPending.VerificationStatus != model.APIResourceVerificationStatusPending {
		t.Errorf("pending verificationStatus = %q, want pending", gotPending.VerificationStatus)
	}
	if gotPending := byID[mcpPending.ID]; gotPending.ResourceKind != model.APIResourceKindMCP {
		t.Errorf("pending resourceKind = %q, want mcp", gotPending.ResourceKind)
	}

	// --- 跨租户订阅 app-bound MCP：scope 目录（tenant_id=owner≠当前租户）也要读到 ---
	gotOther, ok := byID[otherMCP.ID]
	if !ok {
		t.Fatalf("catalog missing subscribed cross-tenant mcp resource")
	}
	if gotOther.ResourceKind != model.APIResourceKindMCP || gotOther.VerificationStatus != model.APIResourceVerificationStatusVerified {
		t.Errorf("other mcp kind/verification = %q/%q", gotOther.ResourceKind, gotOther.VerificationStatus)
	}
	if len(gotOther.ScopeCatalog) != 1 || gotOther.ScopeCatalog[0].Code != "other:read" {
		t.Errorf("cross-tenant mcp scopeCatalog = %+v, want [other:read]", gotOther.ScopeCatalog)
	}

	// --- API 资源：scopeCatalog 为 []（non-nil），kind=api ---
	gotAPI, ok := byID[apiRes.ID]
	if !ok {
		t.Fatalf("catalog missing api resource %s", apiRes.ID)
	}
	if gotAPI.ResourceKind != model.APIResourceKindAPI {
		t.Errorf("api resourceKind = %q, want %q", gotAPI.ResourceKind, model.APIResourceKindAPI)
	}
	if gotAPI.ScopeCatalog == nil {
		t.Error("api scopeCatalog must be [] (non-nil), got nil")
	}
	if len(gotAPI.ScopeCatalog) != 0 {
		t.Errorf("api scopeCatalog must be empty, got %+v", gotAPI.ScopeCatalog)
	}

	// --- JSON 形状：字段必出（无 omitempty），空数组序列化为 []，不是 null ---
	raw, err := json.Marshal(gotAPI)
	if err != nil {
		t.Fatalf("marshal api item: %v", err)
	}
	if !strings.Contains(string(raw), `"resourceKind":"api"`) {
		t.Errorf("api json missing resourceKind: %s", raw)
	}
	if !strings.Contains(string(raw), `"scopeCatalog":[]`) {
		t.Errorf("api json scopeCatalog must be []: %s", raw)
	}
	rawMCP, err := json.Marshal(gotMCP)
	if err != nil {
		t.Fatalf("marshal mcp item: %v", err)
	}
	for _, want := range []string{`"resourceKind":"mcp"`, `"verificationStatus":"verified"`, `"scopeCatalog":[`, `"code":"orders:read"`, `"status":"enable"`, `"status":"disable"`} {
		if !strings.Contains(string(rawMCP), want) {
			t.Errorf("mcp json missing %s: %s", want, rawMCP)
		}
	}

	// --- 排序稳定：同一调用重复 List 结果一致（scopeCatalog 按 code）---
	list2, err := svc.List(ctx, &dtotenant.MachineUserScopeListReq{MachineUserID: machine.ID, Operator: op})
	if err != nil {
		t.Fatalf("list scopes 2: %v", err)
	}
	for _, it := range list2 {
		if it.ResourceID != mcpRes.ID {
			continue
		}
		codes := make([]string, 0, len(it.ScopeCatalog))
		for _, sc := range it.ScopeCatalog {
			codes = append(codes, sc.Code)
		}
		if !sort.StringsAreSorted(codes) {
			t.Errorf("scopeCatalog not sorted by code: %v", codes)
		}
	}
}

// TestTenantAPIResourceListReadFields 断言 tenant_api_resource 列表回 resourceKind /
// verificationStatus（由 loadTenantAPIResourceCatalog 的 kind/verification 两字段透传）。
func TestTenantAPIResourceListReadFields(t *testing.T) {
	db := setupMCPSvcDB(t)
	tenantID := "t-api-res-kind"
	admin := seedTestOperator(t, tenantID, true)
	ctx, op := saAdminOp(t, tenantID, admin.ID)

	mcpRes := &model.APIResourceEntity{
		AppID: "", Audience: "https://mcp-k.example.com/mcp", Name: "MCP 资源",
		ResourceKind: model.APIResourceKindMCP, Status: model.APIResourceStatusEnable,
		VerificationStatus: model.APIResourceVerificationStatusVerified, OwnerTenantID: tenantID,
	}
	apiRes := &model.APIResourceEntity{
		AppID: "", Audience: "rpapi", Name: "只读目录 API",
		ResourceKind: model.APIResourceKindAPI, Status: model.APIResourceStatusEnable,
	}
	for _, r := range []*model.APIResourceEntity{mcpRes, apiRes} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("seed api resource: %v", err)
		}
	}

	svc := NewTenantAPIResourceSvc(nil)
	resp, err := svc.List(ctx, &dtotenant.TenantAPIResourceListReq{Operator: op})
	if err != nil {
		t.Fatalf("list tenant api resources: %v", err)
	}
	byID := map[string]dtotenant.TenantAPIResourceItem{}
	for _, it := range resp.List {
		byID[it.ResourceID] = it
	}
	gotMCP, ok := byID[mcpRes.ID]
	if !ok {
		t.Fatalf("tenant api resource list missing mcp resource")
	}
	if gotMCP.ResourceKind != model.APIResourceKindMCP || gotMCP.VerificationStatus != model.APIResourceVerificationStatusVerified {
		t.Errorf("mcp tenant item kind/verification = %q/%q", gotMCP.ResourceKind, gotMCP.VerificationStatus)
	}
	gotAPI, ok := byID[apiRes.ID]
	if !ok {
		t.Fatalf("tenant api resource list missing api resource")
	}
	if gotAPI.ResourceKind != model.APIResourceKindAPI {
		t.Errorf("api tenant item resourceKind = %q, want api", gotAPI.ResourceKind)
	}
	if gotAPI.VerificationStatus == "" {
		t.Errorf("api tenant item verificationStatus must be present, got empty")
	}

	raw, err := json.Marshal(gotMCP)
	if err != nil {
		t.Fatalf("marshal tenant api resource item: %v", err)
	}
	for _, want := range []string{`"resourceKind":"mcp"`, `"verificationStatus":"verified"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("tenant api resource json missing %s: %s", want, raw)
		}
	}
}
