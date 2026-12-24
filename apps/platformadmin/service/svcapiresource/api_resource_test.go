package svcapiresource

import (
	"testing"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapiresource"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

func newAPIResourceTestFixture(t *testing.T) (*gorm.DB, *model.ApplicationEntity) {
	t.Helper()
	db := testutil.SetupSQLite(t, &model.APIResourceEntity{}, &model.APIResourceScopeEntity{}, &model.ApplicationEntity{}, &model.AuditLogEntity{})
	app := &model.ApplicationEntity{Code: "app_one", Name: "应用一", Status: model.AppStatusEnable}
	if err := db.Create(app).Error; err != nil {
		t.Fatalf("seed app: %v", err)
	}
	return db, app
}

func TestAPIResourceCreateListUpdate(t *testing.T) {
	_, app := newAPIResourceTestFixture(t)
	svc := NewAPIResourceSvc(nil)
	ctx, op := testutil.NewRequestCtx("", "platform-op")

	resp, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{
		Name: "订单 API", Audience: "orders_api", AppID: app.ID, Operator: op,
	})
	if err != nil {
		t.Fatalf("create api resource: %v", err)
	}
	if resp.APIResourceID == "" {
		t.Fatal("create resp apiResourceID empty")
	}

	list, err := svc.List(ctx, &dtoapiresource.APIResourceListReq{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if list.Total != 1 || len(list.List) != 1 {
		t.Fatalf("list total=%d len=%d, want 1", list.Total, len(list.List))
	}
	item := list.List[0]
	if item.APIResourceID != resp.APIResourceID || item.Name != "订单 API" || item.Audience != "orders_api" ||
		item.AppID != app.ID || item.AppName != "应用一" || item.Status != model.APIResourceStatusEnable || item.Builtin {
		t.Fatalf("list item = %+v", item)
	}
	if item.CreatedAt <= 0 || item.UpdatedAt <= 0 {
		t.Errorf("createdAt/updatedAt must be returned: %+v", item)
	}

	// 改名 + 停用
	if err := svc.Update(ctx, &dtoapiresource.APIResourceUpdateReq{
		APIResourceID: resp.APIResourceID, Name: "订单 API v2", Status: model.APIResourceStatusDisable, Operator: op,
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	list, _ = svc.List(ctx, &dtoapiresource.APIResourceListReq{})
	if list.List[0].Name != "订单 API v2" || list.List[0].Status != model.APIResourceStatusDisable {
		t.Fatalf("after update: %+v", list.List[0])
	}
	if got, _ := svc.List(ctx, &dtoapiresource.APIResourceListReq{Status: model.APIResourceStatusEnable}); got.Total != 0 {
		t.Fatalf("status filter enable should exclude disabled, got %d", got.Total)
	}
}

func TestAPIResourceCreateValidation(t *testing.T) {
	db, app := newAPIResourceTestFixture(t)
	svc := NewAPIResourceSvc(nil)
	ctx, op := testutil.NewRequestCtx("", "platform-op")

	if _, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{
		Name: "app-less", Audience: "rpapi_new", AppID: "", Operator: op,
	}); err != code.GetError(code.APIResourceAppRequiredError) {
		t.Errorf("app-less create: err=%v, want APIResourceAppRequiredError", err)
	}
	if _, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{
		Name: "bad-app", Audience: "bad_app_api", AppID: "missing-app", Operator: op,
	}); err != code.GetError(code.APIResourceParamInvalidError) {
		t.Errorf("missing app: err=%v, want param invalid", err)
	}
	if _, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{
		Name: "", Audience: "x_api", AppID: app.ID, Operator: op,
	}); err != code.GetError(code.APIResourceParamInvalidError) {
		t.Errorf("empty name: err=%v, want param invalid", err)
	}

	if _, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{Name: "A", Audience: "Same_API", AppID: app.ID, Operator: op}); err != nil {
		t.Fatalf("create first: %v", err)
	}
	if _, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{Name: "B", Audience: "Same_API", AppID: app.ID, Operator: op}); err != code.GetError(code.APIResourceAudienceConflictError) {
		t.Errorf("duplicate audience: err=%v, want conflict", err)
	}
	// audience 大小写敏感：大小写不同是两个 audience。
	if _, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{Name: "C", Audience: "same_api", AppID: app.ID, Operator: op}); err != nil {
		t.Errorf("case-sensitive audience should be distinct: %v", err)
	}
	// 软删行仍占 audience，不释放（全表唯一含软删行）。
	if err := db.Delete(&model.APIResourceEntity{}, "audience = ?", "Same_API").Error; err != nil {
		t.Fatalf("soft delete audience: %v", err)
	}
	if _, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{Name: "D", Audience: "Same_API", AppID: app.ID, Operator: op}); err != code.GetError(code.APIResourceAudienceConflictError) {
		t.Errorf("audience after soft delete: err=%v, want conflict", err)
	}
}

func TestAPIResourceUpdateImmutableAndAudit(t *testing.T) {
	db, app := newAPIResourceTestFixture(t)
	svc := NewAPIResourceSvc(nil)
	ctx, op := testutil.NewRequestCtx("", "platform-op")
	resp, err := svc.Create(ctx, &dtoapiresource.APIResourceCreateReq{Name: "res", Audience: "res_api", AppID: app.ID, Operator: op})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := svc.Update(ctx, &dtoapiresource.APIResourceUpdateReq{
		APIResourceID: resp.APIResourceID, Audience: strPtr("other_api"), Operator: op,
	}); err != code.GetError(code.APIResourceImmutableError) {
		t.Errorf("change audience: err=%v, want immutable", err)
	}
	if err := svc.Update(ctx, &dtoapiresource.APIResourceUpdateReq{
		APIResourceID: resp.APIResourceID, AppID: strPtr(app.ID + "x"), Operator: op,
	}); err != code.GetError(code.APIResourceImmutableError) {
		t.Errorf("change appID: err=%v, want immutable", err)
	}
	if err := svc.Update(ctx, &dtoapiresource.APIResourceUpdateReq{
		APIResourceID: "no-such", Operator: op,
	}); err != code.GetError(code.APIResourceNotExistError) {
		t.Errorf("update missing: err=%v, want not exist", err)
	}
	if err := svc.Update(ctx, &dtoapiresource.APIResourceUpdateReq{
		APIResourceID: resp.APIResourceID, Status: "bogus", Operator: op,
	}); err != code.GetError(code.APIResourceStatusInvalidError) {
		t.Errorf("invalid status: err=%v", err)
	}
	if err := svc.Update(ctx, &dtoapiresource.APIResourceUpdateReq{
		APIResourceID: resp.APIResourceID, Name: "res-v2", Operator: op,
	}); err != nil {
		t.Fatalf("valid update: %v", err)
	}

	// 审计：创建/更新均带 actor（all-scope 读）。
	listCtx, _ := testutil.NewRequestCtx("", "reader")
	for _, action := range []model.AuditAction{model.AuditActionAPIResourceCreate, model.AuditActionAPIResourceUpdate} {
		var rows []model.AuditLogEntity
		if err := db.WithContext(listCtx).Where("action = ?", action).Find(&rows).Error; err != nil {
			t.Fatalf("query audit %s: %v", action, err)
		}
		if len(rows) == 0 {
			t.Errorf("missing audit row for %s", action)
			continue
		}
		if rows[0].ActorUserID != "platform-op" {
			t.Errorf("audit %s actor_user_id = %q, want platform-op", action, rows[0].ActorUserID)
		}
	}
}

func strPtr(s string) *string { return &s }
