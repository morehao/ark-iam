package oauthas

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// seedAdmitResourceFixture 建一套最小的、与主体无关的 resource 准入夹具：
// 租户 owner、启用应用（owner=owner）、mcp 资源（verified、app-bound）、
// 启用 scope（orders:read）、owner 与使用租户各自的 app 准入（用 user_application 的 user_id
// 充当 SubjectID）。
type admitResourceFixture struct {
	tenantID, subjectID string
	appID               string
	resourceID          string
	scopeID             string
}

func seedAdmitResourceFixture(t *testing.T, suffix string) *admitResourceFixture {
	t.Helper()
	db := dbclient.IamDB(dbclient.CrossTenantContext(context.Background()))
	now := time.Now().UTC()
	f := &admitResourceFixture{}

	tenant := &model.TenantEntity{Code: "t-" + suffix, Name: "T " + suffix, Status: model.TenantStatusActive}
	require.NoError(t, db.Create(tenant).Error)
	f.tenantID = tenant.ID

	app := &model.ApplicationEntity{
		Code: "app_" + suffix, Name: "app " + suffix, Status: model.AppStatusEnable,
		OwnerType: model.AppOwnerTypeTenant, OwnerTenantID: f.tenantID,
		Source: model.AppSourceThirdParty, RoleTemplate: model.RoleTemplateItemList{},
	}
	require.NoError(t, db.Create(app).Error)
	f.appID = app.ID

	res := &model.APIResourceEntity{
		AppID: app.ID, Audience: "https://" + suffix + ".example.com/mcp", Name: "res " + suffix,
		Status: model.APIResourceStatusEnable, ResourceKind: model.APIResourceKindMCP,
		OwnerTenantID: f.tenantID, VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	require.NoError(t, db.Create(res).Error)
	f.resourceID = res.ID

	sc := &model.APIResourceScopeEntity{
		TenantID: f.tenantID, ResourceID: res.ID, Code: "orders:read", Name: "读", Status: model.APIResourceScopeStatusEnable,
	}
	require.NoError(t, db.Create(sc).Error)
	f.scopeID = sc.ID

	subject := &model.UserEntity{
		TenantID: f.tenantID, UserType: model.UserTypeMember, Status: model.UserStatusActive,
		Name: "subject-" + suffix, JoinedAt: &now,
	}
	require.NoError(t, db.Create(subject).Error)
	f.subjectID = subject.ID

	require.NoError(t, db.Create(&model.TenantApplicationEntity{
		TenantID: f.tenantID, AppID: app.ID, Status: model.TenantApplicationStatusEnable,
	}).Error)
	require.NoError(t, db.Create(&model.UserApplicationEntity{
		TenantID: f.tenantID, UserID: subject.ID, AppID: app.ID,
		Status: model.UserApplicationStatusEnable, Source: model.UserApplicationSourceManual,
	}).Error)

	return f
}

// TestAdmitResource_SharedSubjectAgnosticMatrix 直接覆盖「与主体无关」的 admitResource：
// 通过路径 + 逐项缺失（resource 状态 / kind / verification / owner 非空 / tenant active /
// 订阅 / app 准入 / 启用 scope 目录 / 至少一个 resource scope）。
func TestAdmitResource_SharedSubjectAgnosticMatrix(t *testing.T) {
	testutil.SetupSQLite(t, model.AllEntities()...)
	f := seedAdmitResourceFixture(t, "a")
	ctx := dbclient.ExplicitTenantContext(context.Background(), f.tenantID)

	in := ResourceAdmissionInput{
		TenantID: f.tenantID, SubjectID: f.subjectID, ResourceID: f.resourceID, Scopes: []string{"orders:read"},
	}
	adm, err := admitResource(ctx, in)
	require.NoError(t, err)
	require.Equal(t, f.resourceID, adm.Resource.ID)
	require.Contains(t, adm.EnabledScopes, "orders:read")

	// SubjectCheck 被调用（用户委托路径的成员校验挂载点）：返回错误即拒绝。
	called := false
	_, err = admitResource(ctx, ResourceAdmissionInput{
		TenantID: f.tenantID, SubjectID: f.subjectID, ResourceID: f.resourceID, Scopes: []string{"orders:read"},
		SubjectCheck: func(context.Context) error { called = true; return ErrAdmissionDenied },
	})
	require.True(t, called)
	require.ErrorIs(t, err, ErrAdmissionDenied)

	// 资源缺少 owner_tenant_id → ErrResourceUnavailable。
	require.NoError(t, dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).
		Model(&model.APIResourceEntity{}).Where("id = ?", f.resourceID).
		Update("owner_tenant_id", "").Error)
	_, err = admitResource(ctx, in)
	require.ErrorIs(t, err, ErrResourceUnavailable)

	// 资源 kind=api → ErrResourceUnavailable（共享准入只收 mcp）。
	require.NoError(t, dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).
		Model(&model.APIResourceEntity{}).Where("id = ?", f.resourceID).
		Updates(map[string]any{"owner_tenant_id": f.tenantID, "resource_kind": model.APIResourceKindAPI}).Error)
	_, err = admitResource(ctx, in)
	require.ErrorIs(t, err, ErrResourceUnavailable)
	require.NoError(t, dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).
		Model(&model.APIResourceEntity{}).Where("id = ?", f.resourceID).
		Update("resource_kind", model.APIResourceKindMCP).Error)

	// 资源未 verified → ErrResourceUnavailable。
	require.NoError(t, dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).
		Model(&model.APIResourceEntity{}).Where("id = ?", f.resourceID).
		Update("verification_status", model.APIResourceVerificationStatusPending).Error)
	_, err = admitResource(ctx, in)
	require.ErrorIs(t, err, ErrResourceUnavailable)
	require.NoError(t, dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).
		Model(&model.APIResourceEntity{}).Where("id = ?", f.resourceID).
		Update("verification_status", model.APIResourceVerificationStatusVerified).Error)

	// 租户 suspended → ErrAdmissionDenied。
	require.NoError(t, dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).
		Model(&model.TenantEntity{}).Where("id = ?", f.tenantID).
		Update("status", model.TenantStatusSuspended).Error)
	_, err = admitResource(ctx, in)
	require.ErrorIs(t, err, ErrAdmissionDenied)
	require.NoError(t, dbclient.IamDB(dbclient.CrossTenantContext(context.Background())).
		Model(&model.TenantEntity{}).Where("id = ?", f.tenantID).
		Update("status", model.TenantStatusActive).Error)

	// app 准入 disabled → ErrAdmissionDenied。
	require.NoError(t, dbclient.IamDB(dbclient.ExplicitTenantContext(context.Background(), f.tenantID)).
		Model(&model.UserApplicationEntity{}).
		Where("tenant_id = ? AND user_id = ? AND app_id = ?", f.tenantID, f.subjectID, f.appID).
		Update("status", model.UserApplicationStatusDisable).Error)
	_, err = admitResource(ctx, in)
	require.ErrorIs(t, err, ErrAdmissionDenied)
	require.NoError(t, dbclient.IamDB(dbclient.ExplicitTenantContext(context.Background(), f.tenantID)).
		Model(&model.UserApplicationEntity{}).
		Where("tenant_id = ? AND user_id = ? AND app_id = ?", f.tenantID, f.subjectID, f.appID).
		Update("status", model.UserApplicationStatusEnable).Error)

	// scope 不在启用目录 → ErrScopeNotAllowed。
	_, err = admitResource(ctx, ResourceAdmissionInput{
		TenantID: f.tenantID, SubjectID: f.subjectID, ResourceID: f.resourceID, Scopes: []string{"orders:write"},
	})
	require.ErrorIs(t, err, ErrScopeNotAllowed)

	// 空 scope（无 resource scope）→ ErrScopeNotAllowed。
	_, err = admitResource(ctx, ResourceAdmissionInput{
		TenantID: f.tenantID, SubjectID: f.subjectID, ResourceID: f.resourceID, Scopes: []string{"offline_access"},
	})
	require.ErrorIs(t, err, ErrScopeNotAllowed)

	// 缺参 → ErrAdmissionDenied。
	_, err = admitResource(ctx, ResourceAdmissionInput{TenantID: f.tenantID, SubjectID: "", ResourceID: f.resourceID})
	require.ErrorIs(t, err, ErrAdmissionDenied)
}

// TestMCPResourceAdmissible 覆盖 mcpResourceAdmissible 的纯判定表达式。
func TestMCPResourceAdmissible(t *testing.T) {
	base := func() *model.APIResourceEntity {
		return &model.APIResourceEntity{
			Status: model.APIResourceStatusEnable, ResourceKind: model.APIResourceKindMCP,
			VerificationStatus: model.APIResourceVerificationStatusVerified,
			AppID:              "app-1", OwnerTenantID: "t-1", Audience: "https://x.example.com/mcp",
		}
	}
	require.True(t, mcpResourceAdmissible(base()))
	require.False(t, mcpResourceAdmissible(nil))

	for name, mutate := range map[string]func(*model.APIResourceEntity){
		"disabled":       func(r *model.APIResourceEntity) { r.Status = model.APIResourceStatusDisable },
		"api kind":       func(r *model.APIResourceEntity) { r.ResourceKind = model.APIResourceKindAPI },
		"unverified":     func(r *model.APIResourceEntity) { r.VerificationStatus = model.APIResourceVerificationStatusPending },
		"empty appID":    func(r *model.APIResourceEntity) { r.AppID = "" },
		"empty owner":    func(r *model.APIResourceEntity) { r.OwnerTenantID = "" },
		"empty audience": func(r *model.APIResourceEntity) { r.Audience = "" },
	} {
		r := base()
		mutate(r)
		require.Falsef(t, mcpResourceAdmissible(r), "case %s", name)
	}
}
