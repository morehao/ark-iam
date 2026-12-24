package oauthas_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

func admissOptions(e *env) []dao.DaoOption {
	return []dao.DaoOption{dao.WithDBGetter(func(c context.Context) *gorm.DB { return e.db.WithContext(c) })}
}

// seedServiceAccount 建一个 active 的 machine 用户（iam_user,user_type=machine）。
func (e *env) seedServiceAccount(tenantID, name string) *model.UserEntity {
	e.t.Helper()
	now := time.Now().UTC()
	sa := &model.UserEntity{
		TenantID: tenantID, UserType: model.UserTypeMachine, Status: model.UserStatusActive,
		Source: model.UserSourceManual, Name: name, JoinedAt: &now,
	}
	require.NoError(e.t, e.db.Create(sa).Error)
	return sa
}

func (e *env) seedCredential(tenantID, saID, id string) *model.ServiceAccountCredentialEntity {
	e.t.Helper()
	cred := &model.ServiceAccountCredentialEntity{
		TenantID: tenantID, ServiceAccountID: saID, Name: "cred-" + id,
		CredentialType: model.ServiceAccountCredentialTypeClientSecret,
		SecretHash:     strings.Repeat("0", 64),
		ExpiresAt:      time.Now().UTC().Add(time.Hour),
	}
	require.NoError(e.t, e.db.Create(cred).Error)
	return cred
}

func (e *env) seedSAAppAccess(tenantID, saID, appID string) {
	e.t.Helper()
	require.NoError(e.t, e.db.Create(&model.UserApplicationEntity{
		TenantID: tenantID, UserID: saID, AppID: appID,
		Status: model.UserApplicationStatusEnable, Source: model.UserApplicationSourceManual,
	}).Error)
}

func (e *env) seedSAScope(tenantID, saID, resourceID, scope string) {
	e.t.Helper()
	require.NoError(e.t, e.db.Create(&model.ServiceAccountScopeEntity{
		TenantID: tenantID, ServiceAccountID: saID, ResourceID: resourceID, Scope: scope,
	}).Error)
}

// TestAdmitForServiceAccount_MCPStrictMatrix 覆盖 MCP 严格准入矩阵的通过与逐项缺失：
// 服务账号 active、凭据有效、iam_service_account_scope 子集、启用 scope 目录、
// verified、资源启用、非归属租户订阅、app 准入。
func TestAdmitForServiceAccount_MCPStrictMatrix(t *testing.T) {
	e := newTestEnv(t, nil)
	opts := admissOptions(e)
	ctx := dbclient.ExplicitTenantContext(context.Background(), e.tenantA.ID)

	sa := e.seedServiceAccount(e.tenantA.ID, "sa-owner")
	cred := e.seedCredential(e.tenantA.ID, sa.ID, "owner")
	e.seedSAAppAccess(e.tenantA.ID, sa.ID, e.app.ID)
	e.seedSAScope(e.tenantA.ID, sa.ID, e.resourceA.ID, testScopeRead)

	in := oauthas.ServiceAccountAdmissionInput{
		TenantID: e.tenantA.ID, ServiceAccountID: sa.ID, ResourceID: e.resourceA.ID,
		Scopes: []string{testScopeRead}, CredentialID: cred.ID, Now: time.Now().UTC(),
	}

	// 全绿：准入通过。
	adm, err := oauthas.AdmitForServiceAccount(ctx, in, opts...)
	require.NoError(t, err)
	require.Equal(t, e.resourceA.ID, adm.Resource.ID)

	// 服务账号停用 → ErrAdmissionDenied。
	require.NoError(t, e.rawDB().Model(&model.UserEntity{}).Where("id = ?", sa.ID).
		Update("status", model.UserStatusSuspended).Error)
	_, err = oauthas.AdmitForServiceAccount(ctx, in, opts...)
	require.ErrorIs(t, err, oauthas.ErrAdmissionDenied)
	require.NoError(t, e.rawDB().Model(&model.UserEntity{}).Where("id = ?", sa.ID).
		Update("status", model.UserStatusActive).Error)

	// 凭据撤销 → ErrAdmissionDenied。
	revokedAt := time.Now().UTC()
	require.NoError(t, e.rawDB().Model(&model.ServiceAccountCredentialEntity{}).Where("id = ?", cred.ID).
		Update("revoked_at", &revokedAt).Error)
	_, err = oauthas.AdmitForServiceAccount(ctx, in, opts...)
	require.ErrorIs(t, err, oauthas.ErrAdmissionDenied)
	require.NoError(t, e.rawDB().Model(&model.ServiceAccountCredentialEntity{}).Where("id = ?", cred.ID).
		Update("revoked_at", nil).Error)

	// 凭据过期（now 推后）→ ErrAdmissionDenied。
	later := in
	later.Now = time.Now().UTC().Add(2 * time.Hour)
	_, err = oauthas.AdmitForServiceAccount(ctx, later, opts...)
	require.ErrorIs(t, err, oauthas.ErrAdmissionDenied)

	// 凭据不属于该服务账号 → ErrAdmissionDenied。
	other := in
	other.CredentialID = "not-a-credential"
	_, err = oauthas.AdmitForServiceAccount(ctx, other, opts...)
	require.ErrorIs(t, err, oauthas.ErrAdmissionDenied)

	// scope 不在 iam_service_account_scope 授权集合 → ErrScopeNotAllowed。
	notGranted := in
	notGranted.Scopes = []string{testScopeWrite}
	_, err = oauthas.AdmitForServiceAccount(ctx, notGranted, opts...)
	require.ErrorIs(t, err, oauthas.ErrScopeNotAllowed)

	// 已授 scope 但不在启用 scope 目录（scope 停用）→ ErrScopeNotAllowed。
	require.NoError(t, e.rawDB().Model(&model.APIResourceScopeEntity{}).Where("id = ?", e.scopeRead.ID).
		Update("status", model.APIResourceScopeStatusDisable).Error)
	_, err = oauthas.AdmitForServiceAccount(ctx, in, opts...)
	require.ErrorIs(t, err, oauthas.ErrScopeNotAllowed)
	require.NoError(t, e.rawDB().Model(&model.APIResourceScopeEntity{}).Where("id = ?", e.scopeRead.ID).
		Update("status", model.APIResourceScopeStatusEnable).Error)

	// 资源未 verified → ErrResourceUnavailable。
	require.NoError(t, e.rawDB().Model(&model.APIResourceEntity{}).Where("id = ?", e.resourceA.ID).
		Update("verification_status", model.APIResourceVerificationStatusPending).Error)
	_, err = oauthas.AdmitForServiceAccount(ctx, in, opts...)
	require.ErrorIs(t, err, oauthas.ErrResourceUnavailable)
	require.NoError(t, e.rawDB().Model(&model.APIResourceEntity{}).Where("id = ?", e.resourceA.ID).
		Update("verification_status", model.APIResourceVerificationStatusVerified).Error)

	// 资源停用 → ErrResourceUnavailable。
	require.NoError(t, e.rawDB().Model(&model.APIResourceEntity{}).Where("id = ?", e.resourceA.ID).
		Update("status", model.APIResourceStatusDisable).Error)
	_, err = oauthas.AdmitForServiceAccount(ctx, in, opts...)
	require.ErrorIs(t, err, oauthas.ErrResourceUnavailable)
	require.NoError(t, e.rawDB().Model(&model.APIResourceEntity{}).Where("id = ?", e.resourceA.ID).
		Update("status", model.APIResourceStatusEnable).Error)

	// app 准入撤销（user_application disable）→ ErrAdmissionDenied。
	require.NoError(t, e.rawDB().Model(&model.UserApplicationEntity{}).
		Where("tenant_id = ? AND user_id = ? AND app_id = ?", e.tenantA.ID, sa.ID, e.app.ID).
		Update("status", model.UserApplicationStatusDisable).Error)
	_, err = oauthas.AdmitForServiceAccount(ctx, in, opts...)
	require.ErrorIs(t, err, oauthas.ErrAdmissionDenied)
	require.NoError(t, e.rawDB().Model(&model.UserApplicationEntity{}).
		Where("tenant_id = ? AND user_id = ? AND app_id = ?", e.tenantA.ID, sa.ID, e.app.ID).
		Update("status", model.UserApplicationStatusEnable).Error)

	// 非归属租户（B）未订阅 → ErrAdmissionDenied。
	saB := e.seedServiceAccount(e.tenantB.ID, "sa-user")
	credB := e.seedCredential(e.tenantB.ID, saB.ID, "user")
	e.seedSAAppAccess(e.tenantB.ID, saB.ID, e.app.ID)
	e.seedSAScope(e.tenantB.ID, saB.ID, e.resourceA.ID, testScopeRead)
	inB := oauthas.ServiceAccountAdmissionInput{
		TenantID: e.tenantB.ID, ServiceAccountID: saB.ID, ResourceID: e.resourceA.ID,
		Scopes: []string{testScopeRead}, CredentialID: credB.ID, Now: time.Now().UTC(),
	}
	ctxB := dbclient.ExplicitTenantContext(context.Background(), e.tenantB.ID)
	// B 已订阅 resourceA（harness seedBase）→ 通过。
	_, err = oauthas.AdmitForServiceAccount(ctxB, inB, opts...)
	require.NoError(t, err)
	// 关订阅 → ErrAdmissionDenied。
	require.NoError(t, e.rawDB().Model(&model.TenantAPIResourceEntity{}).
		Where("tenant_id = ? AND resource_id = ?", e.tenantB.ID, e.resourceA.ID).
		Update("status", model.TenantAPIResourceStatusDisable).Error)
	_, err = oauthas.AdmitForServiceAccount(ctxB, inB, opts...)
	require.ErrorIs(t, err, oauthas.ErrAdmissionDenied)
	// owner 租户 A 自用不需要订阅（A 无 iam_tenant_api_resource 行）→ 仍通过。
	_, err = oauthas.AdmitForServiceAccount(ctx, in, opts...)
	require.NoError(t, err)
}

// TestAdmitForServiceAccount_APIPathUnchanged 覆盖 resource_kind=api 的服务账号授权结果不变：
// 不要求 verified / 订阅 / 启用 scope 目录；仍按 iam_service_account_scope 子集 + app 绑定
// CheckUsable 判定。
func TestAdmitForServiceAccount_APIPathUnchanged(t *testing.T) {
	e := newTestEnv(t, nil)
	opts := admissOptions(e)
	ctx := dbclient.ExplicitTenantContext(context.Background(), e.tenantA.ID)

	// app-less + 未 verified 的普通 api 资源。
	apiRes := &model.APIResourceEntity{
		Audience: "https://api.example.com/v1", Name: "Plain API",
		Status: model.APIResourceStatusEnable, ResourceKind: model.APIResourceKindAPI,
	}
	require.NoError(t, e.db.Create(apiRes).Error)

	sa := e.seedServiceAccount(e.tenantA.ID, "sa-api")
	cred := e.seedCredential(e.tenantA.ID, sa.ID, "api")
	e.seedSAScope(e.tenantA.ID, sa.ID, apiRes.ID, "api.read")

	adm, err := oauthas.AdmitForServiceAccount(ctx, oauthas.ServiceAccountAdmissionInput{
		TenantID: e.tenantA.ID, ServiceAccountID: sa.ID, ResourceID: apiRes.ID,
		Scopes: []string{"api.read"}, CredentialID: cred.ID, Now: time.Now().UTC(),
	}, opts...)
	require.NoError(t, err)
	require.Equal(t, apiRes.ID, adm.Resource.ID)

	// 未授 scope → ErrScopeNotAllowed。
	_, err = oauthas.AdmitForServiceAccount(ctx, oauthas.ServiceAccountAdmissionInput{
		TenantID: e.tenantA.ID, ServiceAccountID: sa.ID, ResourceID: apiRes.ID,
		Scopes: []string{"api.write"}, CredentialID: cred.ID, Now: time.Now().UTC(),
	}, opts...)
	require.ErrorIs(t, err, oauthas.ErrScopeNotAllowed)

	// app-bound api 资源：application.CheckUsable 仍生效（无 app 准入 → ErrAdmissionDenied）。
	apiBound := &model.APIResourceEntity{
		Audience: "https://api-bound.example.com/v1", Name: "Bound API",
		Status: model.APIResourceStatusEnable, ResourceKind: model.APIResourceKindAPI,
		AppID: e.app.ID, OwnerTenantID: e.tenantA.ID,
	}
	require.NoError(t, e.db.Create(apiBound).Error)
	e.seedSAScope(e.tenantA.ID, sa.ID, apiBound.ID, "api.read")
	_, err = oauthas.AdmitForServiceAccount(ctx, oauthas.ServiceAccountAdmissionInput{
		TenantID: e.tenantA.ID, ServiceAccountID: sa.ID, ResourceID: apiBound.ID,
		Scopes: []string{"api.read"}, CredentialID: cred.ID, Now: time.Now().UTC(),
	}, opts...)
	require.ErrorIs(t, err, oauthas.ErrAdmissionDenied)

	// 补上 app 准入 → 通过。
	e.seedSAAppAccess(e.tenantA.ID, sa.ID, e.app.ID)
	_, err = oauthas.AdmitForServiceAccount(ctx, oauthas.ServiceAccountAdmissionInput{
		TenantID: e.tenantA.ID, ServiceAccountID: sa.ID, ResourceID: apiBound.ID,
		Scopes: []string{"api.read"}, CredentialID: cred.ID, Now: time.Now().UTC(),
	}, opts...)
	require.NoError(t, err)
}
