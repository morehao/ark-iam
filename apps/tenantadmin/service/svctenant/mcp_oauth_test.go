package svctenant

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

const testOAuthIssuer = "https://iam.example.com/oidc"

func setupMCPSvcDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.SetupSQLite(t, model.AllEntities()...)
}

func seedMCPApp(t *testing.T, db *gorm.DB, tenantID, code string) *model.ApplicationEntity {
	t.Helper()
	app := &model.ApplicationEntity{
		Code: code, Name: "应用 " + code, Source: model.AppSourceThirdParty,
		OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: tenantID, Status: model.AppStatusEnable,
	}
	if err := db.Create(app).Error; err != nil {
		t.Fatalf("seed app: %v", err)
	}
	return app
}

func seedMCPResourceRow(t *testing.T, db *gorm.DB, ownerTenantID, appID, audience string, status model.APIResourceStatus, verify model.APIResourceVerificationStatus) *model.APIResourceEntity {
	t.Helper()
	res := &model.APIResourceEntity{
		AppID: appID, Audience: audience, Name: "资源 " + audience, ResourceKind: model.APIResourceKindMCP,
		OwnerTenantID: ownerTenantID, Status: status, VerificationStatus: verify,
	}
	if err := db.Create(res).Error; err != nil {
		t.Fatalf("seed resource: %v", err)
	}
	return res
}

func seedMCPGrant(t *testing.T, db *gorm.DB, tenantID, personID, memberID, clientID, resourceID string, scopes model.ScopeList, version int) *model.OAuthGrantEntity {
	t.Helper()
	g := &model.OAuthGrantEntity{
		Issuer: testOAuthIssuer, ClientID: clientID, ClientKind: model.OAuthClientKindRegistered,
		PersonID: personID, TenantID: tenantID, TenantMemberID: memberID,
		ResourceID: resourceID, Scopes: scopes, Status: model.OAuthGrantStatusActive, Version: version,
	}
	if err := db.Create(g).Error; err != nil {
		t.Fatalf("seed grant: %v", err)
	}
	return g
}

func seedMCPClient(t *testing.T, db *gorm.DB, tenantID, code, name string) *model.ApplicationClientEntity {
	t.Helper()
	c := &model.ApplicationClientEntity{TenantID: tenantID, Code: code, Issuer: testOAuthIssuer, Name: name}
	if err := db.Create(c).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
	return c
}

func seedMCPPerson(t *testing.T, db *gorm.DB, name, username string) *model.PersonEntity {
	t.Helper()
	p := &model.PersonEntity{Name: name, Username: model.StrPtr(username)}
	if err := db.Create(p).Error; err != nil {
		t.Fatalf("seed person: %v", err)
	}
	return p
}

func TestTenantMcpResourceCRUDAndIDOR(t *testing.T) {
	db := setupMCPSvcDB(t)
	ctx1 := newAdminCtx(t, db, "t1", "admin-t1")
	ctx2 := newAdminCtx(t, db, "t2", "admin-t2")
	app1 := seedMCPApp(t, db, "t1", "mcp_app_t1")
	app2 := seedMCPApp(t, db, "t2", "mcp_app_t2")
	svc := NewMcpResourceSvc(nil)
	op1 := operatorOf(ctx1)
	op2 := operatorOf(ctx2)
	c1 := requestCtx(ctx1)
	c2 := requestCtx(ctx2)

	// 创建：初始 disable + pending（登记后待验证）；owner=当前租户、kind=mcp。
	resp, err := svc.Create(c1, &dtotenant.McpResourceCreateReq{
		Name: "订单服务 MCP", Audience: "https://orders.t1.example.com/mcp", AppID: app1.ID,
		Description: "订单 MCP", LogoURL: "https://orders.t1.example.com/logo.png",
		TermsURL: "https://orders.t1.example.com/terms", PrivacyURL: "https://orders.t1.example.com/privacy",
		Operator: op1,
	})
	if err != nil {
		t.Fatalf("create mcp resource: %v", err)
	}
	if resp.ResourceID == "" {
		t.Fatal("create resp resourceID empty")
	}
	created, err := dao.NewAPIResourceDao().GetByID(c1, resp.ResourceID)
	if err != nil || created == nil {
		t.Fatalf("load created resource: %v", err)
	}
	if created.OwnerTenantID != "t1" || created.ResourceKind != model.APIResourceKindMCP ||
		created.Status != model.APIResourceStatusDisable || created.VerificationStatus != model.APIResourceVerificationStatusPending {
		t.Fatalf("created resource = %+v", created)
	}

	// 租户隔离：t2 看不到 t1 的资源；列表也只回本租户。
	list1, err := svc.PageList(c1, &dtotenant.McpResourceListReq{Operator: op1})
	if err != nil || list1.Total != 1 || len(list1.List) != 1 {
		t.Fatalf("t1 list = %+v err=%v", list1, err)
	}
	if list1.List[0].AppName != app1.Name || list1.List[0].OwnerTenantID != "t1" || len(list1.List[0].Scopes) != 0 {
		t.Fatalf("t1 list item = %+v", list1.List[0])
	}
	list2, err := svc.PageList(c2, &dtotenant.McpResourceListReq{Operator: op2})
	if err != nil || list2.Total != 0 {
		t.Fatalf("t2 list must be empty: %+v err=%v", list2, err)
	}

	// 参数/约束校验：audience 冲突、绑定非本租户应用、非 https audience、品牌 URL 跨 host。
	_, err = svc.Create(c1, &dtotenant.McpResourceCreateReq{Name: "dup", Audience: "https://orders.t1.example.com/mcp", AppID: app1.ID, Operator: op1})
	if !errors.Is(err, code.GetError(code.OAuthResourceAudienceConflictError)) {
		t.Fatalf("dup audience err = %v", err)
	}
	_, err = svc.Create(c1, &dtotenant.McpResourceCreateReq{Name: "bad app", Audience: "https://x.t1.example.com/mcp", AppID: app2.ID, Operator: op1})
	if !errors.Is(err, code.GetError(code.OAuthResourceAppInvalidError)) {
		t.Fatalf("foreign app err = %v", err)
	}
	_, err = svc.Create(c1, &dtotenant.McpResourceCreateReq{Name: "bad aud", Audience: "http://x.t1.example.com/mcp", AppID: app1.ID, Operator: op1})
	if !errors.Is(err, code.GetError(code.OAuthResourceParamInvalidError)) {
		t.Fatalf("bad audience err = %v", err)
	}
	_, err = svc.Create(c1, &dtotenant.McpResourceCreateReq{Name: "bad url", Audience: "https://x.t1.example.com/mcp", AppID: app1.ID, LogoURL: "https://evil.example.com/logo.png", Operator: op1})
	if !errors.Is(err, code.GetError(code.OAuthResourceParamInvalidError)) {
		t.Fatalf("bad brand url err = %v", err)
	}

	// 编辑：t1 成功；t2 按不存在（IDOR，不泄露存在性）。
	if err := svc.Update(c1, &dtotenant.McpResourceUpdateReq{
		ResourceID: resp.ResourceID, Name: "订单服务 MCP v2", Description: "新描述",
		LogoURL: "https://orders.t1.example.com/logo2.png", Operator: op1,
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	loaded, _ := dao.NewAPIResourceDao().GetByID(c1, resp.ResourceID)
	if loaded.Name != "订单服务 MCP v2" || loaded.LogoURL != "https://orders.t1.example.com/logo2.png" || loaded.Description != "新描述" {
		t.Fatalf("updated resource = %+v", loaded)
	}
	err = svc.Update(c2, &dtotenant.McpResourceUpdateReq{ResourceID: resp.ResourceID, Name: "hack", Operator: op2})
	if !errors.Is(err, code.GetError(code.OAuthResourceNotExistError)) {
		t.Fatalf("cross-tenant update err = %v", err)
	}
	if _, err := svc.Detail(c2, &dtotenant.McpResourceDetailReq{ResourceID: resp.ResourceID, Operator: op2}); !errors.Is(err, code.GetError(code.OAuthResourceNotExistError)) {
		t.Fatalf("cross-tenant detail err = %v", err)
	}
	if err := svc.UpdateStatus(c2, &dtotenant.McpResourceStatusUpdateReq{ResourceID: resp.ResourceID, Status: model.APIResourceStatusEnable, Operator: op2}); !errors.Is(err, code.GetError(code.OAuthResourceNotExistError)) {
		t.Fatalf("cross-tenant status err = %v", err)
	}

	// scope 子资源：t1 可建；t2 不可见/不可改（对象级鉴权）。
	scopeSvc := NewMcpScopeSvc(nil)
	scResp, err := scopeSvc.Create(c1, &dtotenant.McpScopeCreateReq{ResourceID: resp.ResourceID, Code: "orders:read", Name: "读取订单", Description: "读", Operator: op1})
	if err != nil || scResp.ScopeID == "" {
		t.Fatalf("create scope: %+v err=%v", scResp, err)
	}
	if _, err := scopeSvc.Create(c2, &dtotenant.McpScopeCreateReq{ResourceID: resp.ResourceID, Code: "orders:write", Name: "写", Operator: op2}); !errors.Is(err, code.GetError(code.OAuthResourceNotExistError)) {
		t.Fatalf("cross-tenant scope create err = %v", err)
	}
	scopes, err := scopeSvc.List(c1, &dtotenant.McpScopeListReq{ResourceID: resp.ResourceID, Operator: op1})
	if err != nil || scopes.Total != 1 || scopes.List[0].Code != "orders:read" {
		t.Fatalf("scope list = %+v err=%v", scopes, err)
	}

	// 启停：enable 生效；t2 仍 NotExist。
	if err := svc.UpdateStatus(c1, &dtotenant.McpResourceStatusUpdateReq{ResourceID: resp.ResourceID, Status: model.APIResourceStatusEnable, Operator: op1}); err != nil {
		t.Fatalf("enable resource: %v", err)
	}
	loaded, _ = dao.NewAPIResourceDao().GetByID(c1, resp.ResourceID)
	if loaded.Status != model.APIResourceStatusEnable {
		t.Fatalf("status = %s, want enable", loaded.Status)
	}
	if err := svc.UpdateStatus(c1, &dtotenant.McpResourceStatusUpdateReq{ResourceID: resp.ResourceID, Status: "bogus", Operator: op1}); !errors.Is(err, code.GetError(code.OAuthResourceParamInvalidError)) {
		t.Fatalf("invalid status err = %v", err)
	}

	// 删除：软删资源 + 软删 scope；之后不可见。
	if err := svc.Delete(c1, &dtotenant.McpResourceDeleteReq{ResourceID: resp.ResourceID, Operator: op1}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	gone, _ := dao.NewAPIResourceDao().GetByID(c1, resp.ResourceID)
	if gone != nil {
		t.Fatalf("deleted resource still visible: %+v", gone)
	}
	list1, _ = svc.PageList(c1, &dtotenant.McpResourceListReq{Operator: op1})
	if list1.Total != 0 {
		t.Fatalf("list after delete = %+v", list1)
	}
}

func TestTenantMcpScopeDisableShrinksGrantVersionAcrossTenants(t *testing.T) {
	db := setupMCPSvcDB(t)
	ctx1 := newAdminCtx(t, db, "t1", "admin-t1")
	c1 := requestCtx(ctx1)
	op1 := operatorOf(ctx1)
	app := seedMCPApp(t, db, "t1", "mcp_scope_app")
	res := seedMCPResourceRow(t, db, "t1", app.ID, "https://scope.t1.example.com/mcp", model.APIResourceStatusEnable, model.APIResourceVerificationStatusVerified)

	// 两个租户对该资源的 active grant（scope 停用应跨租户收缩）。
	g1 := seedMCPGrant(t, db, "t1", "person-1", "member-1", "mcp_client", res.ID, model.ScopeList{"orders:read", "orders:write"}, 2)
	g2 := seedMCPGrant(t, db, "t2", "person-1", "member-2", "mcp_client", res.ID, model.ScopeList{"orders:read", "orders:write"}, 1)

	svc := NewMcpScopeSvc(nil)
	readResp, err := svc.Create(c1, &dtotenant.McpScopeCreateReq{ResourceID: res.ID, Code: "orders:read", Name: "读取订单", Description: "读订单", Operator: op1})
	if err != nil {
		t.Fatalf("create read scope: %v", err)
	}
	writeResp, err := svc.Create(c1, &dtotenant.McpScopeCreateReq{ResourceID: res.ID, Code: "orders:write", Name: "写订单", Operator: op1})
	if err != nil {
		t.Fatalf("create write scope: %v", err)
	}
	// 唯一 code 冲突 / 非法 code。
	if _, err := svc.Create(c1, &dtotenant.McpScopeCreateReq{ResourceID: res.ID, Code: "orders:read", Operator: op1}); !errors.Is(err, code.GetError(code.OAuthScopeCodeConflictError)) {
		t.Fatalf("dup code err = %v", err)
	}
	if _, err := svc.Create(c1, &dtotenant.McpScopeCreateReq{ResourceID: res.ID, Code: "bad code", Operator: op1}); !errors.Is(err, code.GetError(code.OAuthScopeParamInvalidError)) {
		t.Fatalf("bad code err = %v", err)
	}
	list, err := svc.List(c1, &dtotenant.McpScopeListReq{ResourceID: res.ID, Operator: op1})
	if err != nil || list.Total != 2 || list.List[0].Code != "orders:read" || list.List[1].Code != "orders:write" {
		t.Fatalf("scope list = %+v err=%v", list, err)
	}

	// 停用 write scope：所有租户 active grant 去掉该 code + version+1（t1 2→3、t2 1→2）。
	if err := svc.Update(c1, &dtotenant.McpScopeUpdateReq{
		ResourceID: res.ID, ScopeID: writeResp.ScopeID, Name: "写订单", Description: "写", Status: model.APIResourceScopeStatusDisable, Operator: op1,
	}); err != nil {
		t.Fatalf("disable scope: %v", err)
	}
	got1, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g1.ID)
	got2, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CrossTenantContext(c1), g2.ID)
	if got1.Version != 3 || len(got1.Scopes) != 1 || got1.Scopes[0] != "orders:read" {
		t.Fatalf("t1 grant after scope disable = version:%d scopes:%v", got1.Version, got1.Scopes)
	}
	if got2.Version != 2 || len(got2.Scopes) != 1 || got2.Scopes[0] != "orders:read" {
		t.Fatalf("t2 grant after scope disable = version:%d scopes:%v", got2.Version, got2.Scopes)
	}

	// 重新启用 scope 不会把已收缩的旧授权恢复（不回到 grant 的 scopes）。
	if err := svc.Update(c1, &dtotenant.McpScopeUpdateReq{
		ResourceID: res.ID, ScopeID: writeResp.ScopeID, Name: "写订单", Description: "写", Status: model.APIResourceScopeStatusEnable, Operator: op1,
	}); err != nil {
		t.Fatalf("re-enable scope: %v", err)
	}
	got1, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g1.ID)
	if got1.Version != 3 || len(got1.Scopes) != 1 || got1.Scopes[0] != "orders:read" {
		t.Fatalf("grant revived after re-enable: %+v", got1)
	}

	// 删除 read scope：两个租户 grant 的 scopes 清空、version 再 +1（t1 4 / t2 3）。
	if err := svc.Delete(c1, &dtotenant.McpScopeDeleteReq{ResourceID: res.ID, ScopeID: readResp.ScopeID, Operator: op1}); err != nil {
		t.Fatalf("delete scope: %v", err)
	}
	got1, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g1.ID)
	got2, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CrossTenantContext(c1), g2.ID)
	if got1.Version != 4 || len(got1.Scopes) != 0 {
		t.Fatalf("t1 grant after scope delete = version:%d scopes:%v", got1.Version, got1.Scopes)
	}
	if got2.Version != 3 || len(got2.Scopes) != 0 {
		t.Fatalf("t2 grant after scope delete = version:%d scopes:%v", got2.Version, got2.Scopes)
	}

	// 审计：scope update（带 affectedGrants）/ scope delete 记录。
	var audits []model.AuditLogEntity
	if err := db.WithContext(dbclient.CrossTenantContext(c1)).Where("action IN ?", []model.AuditAction{model.AuditActionOAuthScopeUpdate, model.AuditActionOAuthScopeDelete}).Find(&audits).Error; err != nil {
		t.Fatalf("load audits: %v", err)
	}
	if len(audits) < 3 {
		t.Fatalf("scope audits = %d, want >=3", len(audits))
	}
	foundAffected := false
	for _, a := range audits {
		if a.Action == model.AuditActionOAuthScopeUpdate && containsAll(a.Detail, `"affectedGrants":2`) {
			foundAffected = true
		}
	}
	if !foundAffected {
		t.Fatalf("expected scope update audit with affectedGrants=2; audits=%v", audits)
	}
}

func TestTenantOAuthGrantListDetailRevokeAndIDOR(t *testing.T) {
	db := setupMCPSvcDB(t)
	ctx1 := newAdminCtx(t, db, "t1", "admin-t1")
	ctx2 := newAdminCtx(t, db, "t2", "admin-t2")
	op1 := operatorOf(ctx1)
	op2 := operatorOf(ctx2)
	c1 := requestCtx(ctx1)
	c2 := requestCtx(ctx2)

	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t1"}},
		Code:       "code-t1", Name: "晨星科技", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t2"}},
		Code:       "code-t2", Name: "星河物流", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)
	app := seedMCPApp(t, db, "t1", "grant_app")
	r1 := seedMCPResourceRow(t, db, "t1", app.ID, "https://grant1.t1.example.com/mcp", model.APIResourceStatusEnable, model.APIResourceVerificationStatusVerified)
	r2 := seedMCPResourceRow(t, db, "t1", app.ID, "https://grant2.t1.example.com/mcp", model.APIResourceStatusEnable, model.APIResourceVerificationStatusVerified)
	p1 := seedMCPPerson(t, db, "Alice", "alice")
	p2 := seedMCPPerson(t, db, "Bob", "bob")
	seedMCPClient(t, db, "t1", "mcp_client", "Orders Client")

	g1 := seedMCPGrant(t, db, "t1", p1.ID, "member-1", "mcp_client", r1.ID, model.ScopeList{"orders:read"}, 1)
	g2 := seedMCPGrant(t, db, "t2", p1.ID, "member-2", "mcp_client", r1.ID, model.ScopeList{"orders:read"}, 1)
	g3 := seedMCPGrant(t, db, "t1", p2.ID, "member-3", "mcp_client", r1.ID, model.ScopeList{"orders:read"}, 1)
	g4 := seedMCPGrant(t, db, "t1", p1.ID, "member-1", "mcp_client", r2.ID, model.ScopeList{"orders:read"}, 1)
	exp := time.Now().Add(time.Hour)
	require.NoError(t, db.Create(&model.OAuthGrantRequestEntity{GrantID: g1.ID, RequestID: "req-g1", TenantID: "t1"}).Error)
	require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{TokenHash: "tok-g1", RequestID: "req-g1", GrantID: g1.ID, ExpiresAt: exp}).Error)
	require.NoError(t, db.Create(&model.OAuthAccessTokenEntity{Signature: "sig-g1", RequestID: "req-g1", GrantID: g1.ID, ExpiresAt: exp}).Error)

	svc := NewTenantOAuthGrantSvc(nil)

	list, err := svc.PageList(c1, &dtotenant.TenantOAuthGrantListReq{Operator: op1})
	if err != nil || list.Total != 3 || len(list.List) != 3 {
		t.Fatalf("t1 grant list total=%d err=%v list=%+v", list.Total, err, list)
	}
	for _, it := range list.List {
		if it.TenantID != "t1" || it.TenantName != "晨星科技" || it.ClientName != "Orders Client" {
			t.Fatalf("enriched grant item = %+v", it)
		}
	}
	seen := map[string]dtotenant.TenantOAuthGrantItem{}
	for _, it := range list.List {
		seen[it.GrantID] = it
	}
	if _, ok := seen[g2.ID]; ok {
		t.Fatal("t2 grant leaked into t1 list")
	}
	if it := seen[g1.ID]; it.PersonName != "Alice" || it.PersonAccount != "alice" || it.ResourceName == "" || it.ResourceURI != r1.Audience || it.GrantedAt <= 0 {
		t.Fatalf("g1 item = %+v", it)
	}

	// 筛选：resource / status / keyword / page。
	list, _ = svc.PageList(c1, &dtotenant.TenantOAuthGrantListReq{Operator: op1, ResourceID: r2.ID})
	if list.Total != 1 || list.List[0].GrantID != g4.ID {
		t.Fatalf("resource filter = %+v", list)
	}
	list, _ = svc.PageList(c1, &dtotenant.TenantOAuthGrantListReq{Operator: op1, Status: model.OAuthGrantStatusRevoked})
	if list.Total != 0 {
		t.Fatalf("revoked filter = %+v", list)
	}
	list, _ = svc.PageList(c1, &dtotenant.TenantOAuthGrantListReq{Operator: op1, Keyword: "bob"})
	if list.Total != 1 || list.List[0].GrantID != g3.ID {
		t.Fatalf("keyword filter = %+v", list)
	}
	list, _ = svc.PageList(c1, &dtotenant.TenantOAuthGrantListReq{Operator: op1, Page: 1, PageSize: 1})
	if list.Total != 3 || len(list.List) != 1 {
		t.Fatalf("paged list = %+v", list)
	}
	// t2 只看到自己的 1 条。
	list2, _ := svc.PageList(c2, &dtotenant.TenantOAuthGrantListReq{Operator: op2})
	if list2.Total != 1 || list2.List[0].GrantID != g2.ID {
		t.Fatalf("t2 grant list = %+v", list2)
	}

	// 详情 + requestIDs；跨租户/不存在 → NotExist（IDOR）。
	detail, err := svc.Detail(c1, &dtotenant.TenantOAuthGrantDetailReq{GrantID: g1.ID, Operator: op1})
	if err != nil || len(detail.RequestIDs) != 1 || detail.RequestIDs[0] != "req-g1" {
		t.Fatalf("detail = %+v err=%v", detail, err)
	}
	if _, err := svc.Detail(c1, &dtotenant.TenantOAuthGrantDetailReq{GrantID: g2.ID, Operator: op1}); !errors.Is(err, code.GetError(code.OAuthGrantNotExistError)) {
		t.Fatalf("cross-tenant detail err = %v", err)
	}

	// 按条撤销：t1 撤 g2 → NotExist 且 g2 不变；t1 撤 g1 → 级联刷新族/access、version+1、审计。
	if _, err := svc.Revoke(c1, &dtotenant.TenantOAuthGrantRevokeReq{GrantID: g2.ID, Operator: op1}); !errors.Is(err, code.GetError(code.OAuthGrantNotExistError)) {
		t.Fatalf("cross-tenant revoke err = %v", err)
	}
	still2, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c2, "t2"), g2.ID)
	if still2.Status != model.OAuthGrantStatusActive || still2.Version != 1 {
		t.Fatalf("t2 grant changed by t1 revoke: %+v", still2)
	}
	revResp, err := svc.Revoke(c1, &dtotenant.TenantOAuthGrantRevokeReq{GrantID: g1.ID, Operator: op1})
	if err != nil || revResp.RevokedGrants != 1 || revResp.RevokedRefreshTokens != 1 {
		t.Fatalf("revoke g1 = %+v err=%v", revResp, err)
	}
	rev1, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g1.ID)
	if rev1.Status != model.OAuthGrantStatusRevoked || rev1.Version != 2 || rev1.RevokedBy != model.OAuthGrantRevokedByTenant {
		t.Fatalf("g1 after revoke = %+v", rev1)
	}
	refreshes, _ := dao.NewOAuthRefreshTokenDao().GetListByCond(c1, &dao.OAuthRefreshTokenCond{GrantID: g1.ID})
	if len(refreshes) != 1 || refreshes[0].Active != model.OAuthRefreshTokenActiveFlagDisable {
		t.Fatalf("g1 refresh after revoke = %+v", refreshes)
	}
	accesses, _ := dao.NewOAuthAccessTokenDao().GetListByCond(dbclient.CurrentTenantContext(c1, "t1"), &dao.OAuthAccessTokenCond{GrantID: g1.ID})
	if len(accesses) != 0 {
		t.Fatalf("g1 access after revoke = %+v", accesses)
	}
	// 幂等：再次撤销计数 0、version 不变。
	again, err := svc.Revoke(c1, &dtotenant.TenantOAuthGrantRevokeReq{GrantID: g1.ID, Operator: op1})
	if err != nil || again.RevokedGrants != 0 {
		t.Fatalf("idempotent revoke = %+v err=%v", again, err)
	}
	rev1, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g1.ID)
	if rev1.Version != 2 {
		t.Fatalf("idempotent revoke bumped version: %d", rev1.Version)
	}

	// 按资源撤销：只撤当前租户该资源下仍 active 的 grant（g3),不影响 t2 的 g2。
	byRes, err := svc.RevokeByResource(c1, &dtotenant.TenantOAuthGrantRevokeByResourceReq{ResourceID: r1.ID, Operator: op1})
	if err != nil || byRes.RevokedGrants != 1 {
		t.Fatalf("revoke by resource = %+v err=%v", byRes, err)
	}
	rev3, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g3.ID)
	if rev3.Status != model.OAuthGrantStatusRevoked || rev3.RevokedBy != model.OAuthGrantRevokedByTenant {
		t.Fatalf("g3 after revoke-by-resource = %+v", rev3)
	}
	still2, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c2, "t2"), g2.ID)
	if still2.Status != model.OAuthGrantStatusActive {
		t.Fatalf("t2 grant affected by t1 revoke-by-resource: %+v", still2)
	}
	// g4 (r2) 未被按资源撤销影响。
	got4, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g4.ID)
	if got4.Status != model.OAuthGrantStatusActive {
		t.Fatalf("g4 unexpectedly revoked: %+v", got4)
	}

	// 非管理员（无 admin_type=admin 角色）→ UserSystemAdminRequiredError。
	nonAdminCtx := newDeptGinCtx(t, "t1", "nonadmin-user")
	if _, err := svc.PageList(requestCtx(nonAdminCtx), &dtotenant.TenantOAuthGrantListReq{Operator: operatorOf(nonAdminCtx)}); !errors.Is(err, code.GetError(code.UserSystemAdminRequiredError)) {
		t.Fatalf("non-admin list err = %v", err)
	}
	if _, err := svc.Revoke(requestCtx(nonAdminCtx), &dtotenant.TenantOAuthGrantRevokeReq{GrantID: g1.ID, Operator: operatorOf(nonAdminCtx)}); !errors.Is(err, code.GetError(code.UserSystemAdminRequiredError)) {
		t.Fatalf("non-admin revoke err = %v", err)
	}

	// 审计：tenant revoke 审计带 revokedBy=tenant + actorRole 非空（由平台审计接口再映射）。
	var aud model.AuditLogEntity
	if err := db.WithContext(dbclient.CrossTenantContext(c1)).Where("action = ? AND target_id = ?", model.AuditActionOAuthGrantRevoke, g1.ID).Take(&aud).Error; err != nil {
		t.Fatalf("grant revoke audit: %v", err)
	}
	if !containsAll(aud.Detail, `"revokedBy":"tenant"`, `"source":"tenant_admin"`) {
		t.Fatalf("grant revoke audit detail = %s", aud.Detail)
	}
}

func TestTenantSubscriptionDirectoryAndCascade(t *testing.T) {
	db := setupMCPSvcDB(t)
	ctx1 := newAdminCtx(t, db, "t1", "admin-t1")
	ctx2 := newAdminCtx(t, db, "t2", "admin-t2")
	op1 := operatorOf(ctx1)
	op2 := operatorOf(ctx2)
	c1 := requestCtx(ctx1)
	c2 := requestCtx(ctx2)

	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t1"}},
		Code:       "code-t1", Name: "晨星科技", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "t2"}},
		Code:       "code-t2", Name: "星河物流", Type: model.TenantTypeCustomer, Status: model.TenantStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "tplatform"}},
		Code:       "code-tplatform", Name: "平台运营", Type: model.TenantTypePlatform, Status: model.TenantStatusActive,
	}).Error)

	app2 := seedMCPApp(t, db, "t2", "sub_app_t2")
	app1 := seedMCPApp(t, db, "t1", "sub_app_t1")
	own := seedMCPResourceRow(t, db, "t1", app1.ID, "https://own.t1.example.com/mcp", model.APIResourceStatusEnable, model.APIResourceVerificationStatusVerified)
	foreign := seedMCPResourceRow(t, db, "t2", app2.ID, "https://hr.t2.example.com/mcp", model.APIResourceStatusEnable, model.APIResourceVerificationStatusVerified)
	_ = own
	seedMCPResourceRow(t, db, "t2", app2.ID, "https://pending.t2.example.com/mcp", model.APIResourceStatusEnable, model.APIResourceVerificationStatusPending)
	seedMCPResourceRow(t, db, "t2", app2.ID, "https://disabled.t2.example.com/mcp", model.APIResourceStatusDisable, model.APIResourceVerificationStatusVerified)
	platformRes := seedMCPResourceRow(t, db, "tplatform", "", "https://platform.example.com/mcp", model.APIResourceStatusEnable, model.APIResourceVerificationStatusVerified)
	require.NoError(t, db.Create(&model.APIResourceScopeEntity{TenantID: "t2", ResourceID: foreign.ID, Code: "hr:read", Name: "读花名册", Status: model.APIResourceScopeStatusEnable}).Error)
	require.NoError(t, db.Create(&model.APIResourceScopeEntity{TenantID: "t2", ResourceID: foreign.ID, Code: "hr:offboard", Name: "停用", Status: model.APIResourceScopeStatusDisable}).Error)

	svc := NewTenantAPIResourceSubscriptionSvc(nil)
	dir, err := svc.Directory(c1, &dtotenant.TenantAPIResourceDirectoryReq{Operator: op1})
	if err != nil {
		t.Fatalf("directory: %v", err)
	}
	if dir.Total != 2 || len(dir.List) != 2 {
		t.Fatalf("directory total=%d list=%+v", dir.Total, dir.List)
	}
	byID := map[string]dtotenant.TenantAPIResourceDirectoryItem{}
	for _, it := range dir.List {
		byID[it.ResourceID] = it
	}
	if _, ok := byID[own.ID]; ok {
		t.Fatal("own resource must not appear in subscription directory")
	}
	fi, ok := byID[foreign.ID]
	if !ok {
		t.Fatal("foreign verified resource missing from directory")
	}
	if fi.ProviderName != "星河物流" || fi.PlatformOwned || fi.Subscribed || fi.SubscriptionStatus != model.TenantAPIResourceStatusDisable {
		t.Fatalf("foreign directory item = %+v", fi)
	}
	if len(fi.Scopes) != 1 || fi.Scopes[0].Code != "hr:read" {
		t.Fatalf("directory should list only enabled scopes: %+v", fi.Scopes)
	}
	if pi, ok := byID[platformRes.ID]; !ok || pi.ProviderName != "平台运营" || !pi.PlatformOwned {
		t.Fatalf("platform resource item = %+v ok=%v", pi, ok)
	}
	if _, ok := byID[foreign.ID]; !ok {
		t.Fatalf("directory missing foreign")
	}
	// 平台资源无 scope。
	if len(byID[platformRes.ID].Scopes) != 0 {
		t.Fatalf("platform scopes = %+v", byID[platformRes.ID].Scopes)
	}

	// 订阅：自订阅/未验证资源拒绝；成功后可订阅状态更新且 subscriberCount=1。
	if err := svc.Subscribe(c1, &dtotenant.TenantAPIResourceSubscribeReq{ResourceID: own.ID, Operator: op1}); !errors.Is(err, code.GetError(code.OAuthSubscriptionResourceUnavailableError)) {
		t.Fatalf("subscribe own err = %v", err)
	}
	if err := svc.Subscribe(c1, &dtotenant.TenantAPIResourceSubscribeReq{ResourceID: foreign.ID, Operator: op1}); err != nil {
		t.Fatalf("subscribe foreign: %v", err)
	}
	dir, _ = svc.Directory(c1, &dtotenant.TenantAPIResourceDirectoryReq{Operator: op1})
	for _, it := range dir.List {
		if it.ResourceID == foreign.ID {
			if !it.Subscribed || it.SubscriptionStatus != model.TenantAPIResourceStatusEnable || it.SubscriberCount != 1 {
				t.Fatalf("after subscribe item = %+v", it)
			}
		}
	}
	// 幂等重订阅。
	if err := svc.Subscribe(c1, &dtotenant.TenantAPIResourceSubscribeReq{ResourceID: foreign.ID, Operator: op1}); err != nil {
		t.Fatalf("idempotent subscribe: %v", err)
	}
	// t2 也订阅 → subscriberCount=2。
	if err := svc.Subscribe(c2, &dtotenant.TenantAPIResourceSubscribeReq{ResourceID: platformRes.ID, Operator: op2}); err != nil {
		t.Fatalf("t2 subscribe platform resource: %v", err)
	}
	dir, _ = svc.Directory(c1, &dtotenant.TenantAPIResourceDirectoryReq{Operator: op1})
	for _, it := range dir.List {
		if it.ResourceID == platformRes.ID && it.SubscriberCount != 1 {
			t.Fatalf("platform subscriberCount = %d, want 1", it.SubscriberCount)
		}
	}

	// 取消订阅：同事务撤销本租户该资源下全部 active grant（revokedBy=tenant）+ refresh disable + access 删除。
	p := seedMCPPerson(t, db, "Alice", "alice")
	g := seedMCPGrant(t, db, "t1", p.ID, "member-1", "mcp_client", foreign.ID, model.ScopeList{"hr:read"}, 1)
	exp := time.Now().Add(time.Hour)
	require.NoError(t, db.Create(&model.OAuthGrantRequestEntity{GrantID: g.ID, RequestID: "req-sub", TenantID: "t1"}).Error)
	require.NoError(t, db.Create(&model.OAuthRefreshTokenEntity{TokenHash: "tok-sub", RequestID: "req-sub", GrantID: g.ID, ExpiresAt: exp}).Error)
	require.NoError(t, db.Create(&model.OAuthAccessTokenEntity{Signature: "sig-sub", RequestID: "req-sub", GrantID: g.ID, ExpiresAt: exp}).Error)

	if err := svc.Unsubscribe(c1, &dtotenant.TenantAPIResourceUnsubscribeReq{ResourceID: foreign.ID, Operator: op1}); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	sub, _ := dao.NewTenantAPIResourceDao().GetByCond(c1, &dao.TenantAPIResourceCond{TenantID: "t1", ResourceID: foreign.ID})
	if sub == nil || sub.Status != model.TenantAPIResourceStatusDisable {
		t.Fatalf("subscription after unsubscribe = %+v", sub)
	}
	gotG, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g.ID)
	if gotG.Status != model.OAuthGrantStatusRevoked || gotG.RevokedBy != model.OAuthGrantRevokedByTenant || gotG.Version != 2 {
		t.Fatalf("grant after unsubscribe = %+v", gotG)
	}
	refreshes, _ := dao.NewOAuthRefreshTokenDao().GetListByCond(c1, &dao.OAuthRefreshTokenCond{GrantID: g.ID})
	if len(refreshes) != 1 || refreshes[0].Active != model.OAuthRefreshTokenActiveFlagDisable {
		t.Fatalf("refresh after unsubscribe = %+v", refreshes)
	}
	accesses, _ := dao.NewOAuthAccessTokenDao().GetListByCond(dbclient.CurrentTenantContext(c1, "t1"), &dao.OAuthAccessTokenCond{GrantID: g.ID})
	if len(accesses) != 0 {
		t.Fatalf("access after unsubscribe = %+v", accesses)
	}

	// 重新订阅不复活旧授权（grant 仍 revoked、version 不变）。
	if err := svc.Subscribe(c1, &dtotenant.TenantAPIResourceSubscribeReq{ResourceID: foreign.ID, Operator: op1}); err != nil {
		t.Fatalf("resubscribe: %v", err)
	}
	gotG, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(c1, "t1"), g.ID)
	if gotG.Status != model.OAuthGrantStatusRevoked || gotG.Version != 2 {
		t.Fatalf("grant revived after resubscribe = %+v", gotG)
	}

	// 审计：subscription create/delete 与 grant revoke。
	var audits []model.AuditLogEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(c1)).Where("action IN ?", []model.AuditAction{
		model.AuditActionOAuthSubscriptionCreate, model.AuditActionOAuthSubscriptionDelete, model.AuditActionOAuthGrantRevoke,
	}).Find(&audits).Error)
	counts := map[model.AuditAction]int{}
	for _, a := range audits {
		counts[a.Action]++
	}
	if counts[model.AuditActionOAuthSubscriptionCreate] < 2 || counts[model.AuditActionOAuthSubscriptionDelete] != 1 || counts[model.AuditActionOAuthGrantRevoke] != 1 {
		t.Fatalf("subscription audit counts = %+v", counts)
	}

	// 非管理员拒绝。
	nonAdminCtx := newDeptGinCtx(t, "t1", "nonadmin-user")
	if _, err := svc.Directory(requestCtx(nonAdminCtx), &dtotenant.TenantAPIResourceDirectoryReq{Operator: operatorOf(nonAdminCtx)}); !errors.Is(err, code.GetError(code.UserSystemAdminRequiredError)) {
		t.Fatalf("non-admin directory err = %v", err)
	}
}
