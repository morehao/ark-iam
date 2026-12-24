package svcapplicationclient

import (
	"testing"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapplicationclient"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/gerror"
)

// TestApplicationClientAllowResourceAuthorizationRoundTrip 覆盖 T15 前端已提交的
// allowResourceAuthorization：create 默认 disable、create 可 enable、非法值拒绝、
// detail/list 回读、update 可切换（含显式 disable）、update 省略时保持存量。
func TestApplicationClientAllowResourceAuthorizationRoundTrip(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	cctx := requestCtx(ctx)
	svc := NewApplicationClientSvc(nil)
	op := operatorOf(ctx)

	// create 省略 → 默认 disable（列默认 + service 归一）。
	created, err := svc.Create(cctx, &dtoapplicationclient.ApplicationClientCreateReq{
		AppID: "app1", Code: "mcp_client", Name: "MCP 客户端", Operator: op,
	})
	if err != nil {
		t.Fatalf("create default: %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyDisable {
		t.Fatalf("create 默认 allow_resource_authorization = %q, want disable", got.AllowResourceAuthorization)
	}
	detail, err := svc.Detail(cctx, &dtoapplicationclient.ApplicationClientDetailReq{ApplicationClientID: created.ApplicationClientID})
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if detail.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyDisable {
		t.Fatalf("detail allowResourceAuthorization = %q, want disable", detail.AllowResourceAuthorization)
	}
	page, err := svc.PageList(cctx, &dtoapplicationclient.ApplicationClientPageListReq{})
	if err != nil {
		t.Fatalf("page list: %v", err)
	}
	if len(page.List) != 1 || page.List[0].AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyDisable {
		t.Fatalf("page list allowResourceAuthorization = %+v", page.List)
	}

	// create 显式 enable → 落库 + detail/list 回读 enable。
	createdEnable, err := svc.Create(cctx, &dtoapplicationclient.ApplicationClientCreateReq{
		AppID: "app1", Code: "mcp_client_enabled", Name: "启用 MCP 的客户端",
		AllowResourceAuthorization: model.ClientResourceAuthorizationPolicyEnable, Operator: op,
	})
	if err != nil {
		t.Fatalf("create enable: %v", err)
	}
	got, _ = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), createdEnable.ApplicationClientID)
	if got.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyEnable {
		t.Fatalf("create enable allow_resource_authorization = %q, want enable", got.AllowResourceAuthorization)
	}
	detail, _ = svc.Detail(cctx, &dtoapplicationclient.ApplicationClientDetailReq{ApplicationClientID: createdEnable.ApplicationClientID})
	if detail.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyEnable {
		t.Fatalf("detail enable = %q, want enable", detail.AllowResourceAuthorization)
	}
	page, _ = svc.PageList(cctx, &dtoapplicationclient.ApplicationClientPageListReq{})
	byID := map[string]dtoapplicationclient.PageListItem{}
	for _, it := range page.List {
		byID[it.ApplicationClientID] = it
	}
	if byID[createdEnable.ApplicationClientID].AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyEnable {
		t.Fatalf("page list enable item = %+v", byID[createdEnable.ApplicationClientID])
	}
	if byID[created.ApplicationClientID].AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyDisable {
		t.Fatalf("page list default item = %+v", byID[created.ApplicationClientID])
	}

	// create 非法值 → 拒绝且不落库。
	_, err = svc.Create(cctx, &dtoapplicationclient.ApplicationClientCreateReq{
		AppID: "app1", Code: "mcp_client_bad", Name: "非法策略",
		AllowResourceAuthorization: "yes", Operator: op,
	})
	if err == nil || gerror.GetCode(err) != int(code.ApplicationClientCreateError) {
		t.Fatalf("create illegal allowResourceAuthorization err = %v", err)
	}
	var count int64
	if err := db.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.ApplicationClientEntity{}).
		Where("code = ?", "mcp_client_bad").Count(&count).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Fatalf("非法策略创建不得落库, count=%d", count)
	}

	// update：disable → enable 可切换。
	if err := svc.Update(cctx, &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID:        created.ApplicationClientID,
		Status:                     model.ApplicationClientStatusEnable,
		AllowResourceAuthorization: model.ClientResourceAuthorizationPolicyEnable,
		Operator:                   op,
	}); err != nil {
		t.Fatalf("update to enable: %v", err)
	}
	got, _ = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if got.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyEnable {
		t.Fatalf("after update allow_resource_authorization = %q, want enable", got.AllowResourceAuthorization)
	}

	// update 省略该字段（空）→ 保持存量 enable（不得静默降级为 disable）。
	if err := svc.Update(cctx, &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: created.ApplicationClientID, Name: "改名保留启用位",
		Status: model.ApplicationClientStatusEnable, Operator: op,
	}); err != nil {
		t.Fatalf("update without field: %v", err)
	}
	got, _ = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if got.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyEnable {
		t.Fatalf("update without field must keep enable, got %q", got.AllowResourceAuthorization)
	}

	// update 显式 disable → 切回 disable。
	if err := svc.Update(cctx, &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID:        created.ApplicationClientID,
		Status:                     model.ApplicationClientStatusEnable,
		AllowResourceAuthorization: model.ClientResourceAuthorizationPolicyDisable,
		Operator:                   op,
	}); err != nil {
		t.Fatalf("update to disable: %v", err)
	}
	got, _ = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if got.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyDisable {
		t.Fatalf("after update disable = %q, want disable", got.AllowResourceAuthorization)
	}

	// update 非法值 → 拒绝，存量不变（仍 disable）。
	err = svc.Update(cctx, &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID:        created.ApplicationClientID,
		Status:                     model.ApplicationClientStatusEnable,
		AllowResourceAuthorization: "enable_all", Operator: op,
	})
	if err == nil || gerror.GetCode(err) != int(code.ApplicationClientUpdateError) {
		t.Fatalf("update illegal allowResourceAuthorization err = %v", err)
	}
	got, _ = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), created.ApplicationClientID)
	if got.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyDisable {
		t.Fatalf("illegal update must not change stored value, got %q", got.AllowResourceAuthorization)
	}
}
