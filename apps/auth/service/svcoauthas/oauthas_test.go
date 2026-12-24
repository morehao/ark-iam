package svcoauthas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/auth/dto/dtooauthgrant"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupOAuthDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.SetupSQLite(t, model.AllEntities()...)
}

// oauthWorld 一套可签发的授权夹具：租户 + person + 成员 + 绑定应用 + 应用准入 +
// MCP 资源（已启用/已验证）+ 启用 scope + 预注册客户端。
type oauthWorld struct {
	t          *testing.T
	db         *gorm.DB
	svc        *Service
	tenantID   string
	personID   string
	userID     string
	appID      string
	resourceID string
	clientID   string
	issuer     string
}

func seedAuthWorld(t *testing.T, db *gorm.DB, tenantName string) *oauthWorld {
	t.Helper()
	w := &oauthWorld{
		t: t, db: db, svc: NewService(nil),
		issuer:   "https://iam.example.com/oidc",
		clientID: "mcp_client",
	}
	tenant := &model.TenantEntity{Code: "code-" + tenantName, Name: tenantName, Type: model.TenantTypeCustomer, Status: model.TenantStatusActive}
	require.NoError(t, db.Create(tenant).Error)
	w.tenantID = tenant.ID

	person := &model.PersonEntity{Name: "Alice " + tenantName, Username: model.StrPtr("alice_" + tenantName)}
	require.NoError(t, db.Create(person).Error)
	w.personID = person.ID

	user := &model.UserEntity{
		TenantID: w.tenantID, PersonID: w.personID, UserType: model.UserTypeMember,
		Name: "Alice " + tenantName, Status: model.UserStatusActive,
	}
	require.NoError(t, db.Create(user).Error)
	w.userID = user.ID

	app := &model.ApplicationEntity{
		Code: "mcp_app_" + tenantName, Name: "MCP App " + tenantName,
		Source: model.AppSourceThirdParty, OwnerType: model.AppOwnerTypeTenant,
		OwnerTenantID: w.tenantID, Status: model.AppStatusEnable,
	}
	require.NoError(t, db.Create(app).Error)
	w.appID = app.ID

	require.NoError(t, db.Create(&model.TenantApplicationEntity{
		TenantID: w.tenantID, AppID: w.appID, Status: model.TenantApplicationStatusEnable,
	}).Error)
	require.NoError(t, db.Create(&model.UserApplicationEntity{
		TenantID: w.tenantID, UserID: w.userID, AppID: w.appID,
		Status: model.UserApplicationStatusEnable, Source: model.UserApplicationSourceManual,
	}).Error)

	resource := &model.APIResourceEntity{
		AppID: w.appID, Audience: "https://" + tenantName + ".example.com/mcp",
		Name: "Orders MCP " + tenantName, ResourceKind: model.APIResourceKindMCP,
		OwnerTenantID: w.tenantID, Status: model.APIResourceStatusEnable,
		VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	require.NoError(t, db.Create(resource).Error)
	w.resourceID = resource.ID

	for _, codeStr := range []string{"orders:read", "orders:write", "offline_access"} {
		require.NoError(t, db.Create(&model.APIResourceScopeEntity{
			TenantID: w.tenantID, ResourceID: w.resourceID, Code: codeStr,
			Name: codeStr, Status: model.APIResourceScopeStatusEnable,
		}).Error)
	}
	client := &model.ApplicationClientEntity{
		TenantID: w.tenantID, Code: w.clientID, Issuer: w.issuer, Name: "Orders Client",
	}
	require.NoError(t, db.Create(client).Error)
	return w
}

func (w *oauthWorld) operator() objidentity.Operator {
	return objidentity.Operator{UserID: w.userID, PersonID: w.personID, ClientIP: "127.0.0.1", UserAgent: "test"}
}

func (w *oauthWorld) consentParams(scopes ...string) ConsentParams {
	return ConsentParams{
		Issuer: w.issuer, ClientID: w.clientID, ClientKind: model.OAuthClientKindRegistered,
		PersonID: w.personID, TenantID: w.tenantID, TenantMemberID: w.userID,
		ResourceID: w.resourceID, Scopes: model.ScopeList(scopes), Operator: w.operator(),
	}
}

func (w *oauthWorld) consentGrant(t *testing.T, scopes ...string) *model.OAuthGrantEntity {
	t.Helper()
	grant, err := w.svc.WriteConsentGrant(context.Background(), nil, w.consentParams(scopes...))
	require.NoError(t, err)
	return grant
}

func TestWriteConsentGrant_UpsertVersionUnionAndReconsent(t *testing.T) {
	db := setupOAuthDB(t)
	cdb := db.WithContext(dbclient.CrossTenantContext(context.Background()))
	w := seedAuthWorld(t, db, "alpha")
	ctx := context.Background()

	// 首次同意：新建 grant（version=1、status=active、scopes=并集、时间戳落库）。
	g1, err := w.svc.WriteConsentGrant(ctx, nil, w.consentParams("orders:read"))
	require.NoError(t, err)
	require.NotEmpty(t, g1.ID)
	require.Equal(t, 1, g1.Version)
	require.Equal(t, model.OAuthGrantStatusActive, g1.Status)
	require.Equal(t, []string{"orders:read"}, []string(g1.Scopes))
	require.False(t, g1.GrantedAt.IsZero())
	require.False(t, g1.LastGrantedAt.IsZero())
	require.Nil(t, g1.RevokedAt)

	// 再次同意并新增 scope：同一行（ID 不变）、scopes 并集、version+1。
	g2, err := w.svc.WriteConsentGrant(ctx, nil, w.consentParams("orders:read", "orders:write", "offline_access"))
	require.NoError(t, err)
	require.Equal(t, g1.ID, g2.ID, "同一唯一键必须只增改同一行")
	require.Equal(t, 2, g2.Version)
	require.Equal(t, []string{"orders:read", "orders:write", "offline_access"}, []string(g2.Scopes))
	require.True(t, !g2.LastGrantedAt.Before(g1.LastGrantedAt))

	// 范围未变：不加 version。
	g3, err := w.svc.WriteConsentGrant(ctx, nil, w.consentParams("orders:read", "orders:write", "offline_access"))
	require.NoError(t, err)
	require.Equal(t, g1.ID, g3.ID)
	require.Equal(t, 2, g3.Version, "同意范围未变不应重复 +version")

	var count int64
	require.NoError(t, cdb.Model(&model.OAuthGrantEntity{}).Where("person_id = ?", w.personID).Count(&count).Error)
	require.EqualValues(t, 1, count, "同一唯一键只能存在一行 grant")

	// 撤销：version+1、status=revoked。
	rev, err := w.svc.RevokeGrant(ctx, w.tenantID, g1.ID, model.OAuthGrantRevokedByUser, w.operator(), nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, rev.RevokedGrants)
	revoked, err := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, w.tenantID), g1.ID)
	require.NoError(t, err)
	require.Equal(t, model.OAuthGrantStatusRevoked, revoked.Status)
	require.Equal(t, 3, revoked.Version)
	require.Equal(t, model.OAuthGrantRevokedByUser, revoked.RevokedBy)
	require.NotNil(t, revoked.RevokedAt)

	// 重新同意：同一行回 active、version+1、清空 revoked 字段；scopes 按设计取并集
	// （旧已停用 scope 仍由实时准入的启用 scope 交集拦下，不恢复权限）。
	g4, err := w.svc.WriteConsentGrant(ctx, nil, w.consentParams("orders:read"))
	require.NoError(t, err)
	require.Equal(t, g1.ID, g4.ID)
	require.Equal(t, model.OAuthGrantStatusActive, g4.Status)
	require.Equal(t, 4, g4.Version)
	require.Equal(t, []string{"orders:read", "orders:write", "offline_access"}, []string(g4.Scopes), "重新同意沿用并集语义")
	require.Nil(t, g4.RevokedAt)
	require.Equal(t, model.OAuthGrantRevokedBy(""), g4.RevokedBy)

	// 审计：每次同意一条 consent.approve，撤销一条 oauth_grant.revoke；detail 带 version。
	var audits []model.AuditLogEntity
	require.NoError(t, cdb.Order("created_at asc, id asc").Find(&audits).Error)
	approve, revokeAudit := 0, 0
	for _, a := range audits {
		switch a.Action {
		case model.AuditActionConsentApprove:
			approve++
			require.Contains(t, a.Detail, `"decision":"approve"`)
		case model.AuditActionOAuthGrantRevoke:
			revokeAudit++
			require.Contains(t, a.Detail, `"revokedBy":"user"`)
		}
	}
	require.Equal(t, 4, approve)
	require.Equal(t, 1, revokeAudit)
}

func TestWriteConsentGrant_CIMDAuditHash(t *testing.T) {
	db := setupOAuthDB(t)
	cdb := db.WithContext(dbclient.CrossTenantContext(context.Background()))
	w := seedAuthWorld(t, db, "cimdworld")
	longURL := "https://client.example.com/oauth/client-metadata.json?app=orders-mcp"
	params := w.consentParams("orders:read")
	params.ClientKind = model.OAuthClientKindCIMD
	params.ClientID = longURL
	_, err := w.svc.WriteConsentGrant(context.Background(), nil, params)
	require.NoError(t, err)

	var aud model.AuditLogEntity
	require.NoError(t, cdb.Where("action = ?", model.AuditActionConsentApprove).Take(&aud).Error)
	sum := sha256.Sum256([]byte(longURL))
	require.Equal(t, hex.EncodeToString(sum[:]), aud.ClientIDHash, "CIMD 长 client_id 必须落 client_id_hash")
	require.Equal(t, "", aud.ClientID, "超过 64 字节的 client_id 不得截断写入 client_id 列")
	require.Contains(t, aud.Detail, longURL)
	require.NotContains(t, aud.Detail, "code_challenge")
}

func TestRevokeGrant_CascadeVersionIdempotent(t *testing.T) {
	db := setupOAuthDB(t)
	cdb := db.WithContext(dbclient.CrossTenantContext(context.Background()))
	w := seedAuthWorld(t, db, "beta")
	ctx := context.Background()
	grant := w.consentGrant(t, "orders:read", "orders:write")

	// 协议状态：grant_request + 2 refresh + 2 access（同 requestID 刷新族）。
	require.NoError(t, cdb.Create(&model.OAuthGrantRequestEntity{GrantID: grant.ID, RequestID: "req-family-1", TenantID: w.tenantID}).Error)
	exp := time.Now().Add(time.Hour)
	for i := 0; i < 2; i++ {
		require.NoError(t, cdb.Create(&model.OAuthRefreshTokenEntity{
			TokenHash: fmt.Sprintf("tok-%d", i), RequestID: "req-family-1", GrantID: grant.ID,
			AccessSignature: fmt.Sprintf("sig-%d", i), Payload: model.OAuthRequesterPayload{GrantVersion: grant.Version},
			ExpiresAt: exp,
		}).Error)
		require.NoError(t, cdb.Create(&model.OAuthAccessTokenEntity{
			Signature: fmt.Sprintf("sig-%d", i), RequestID: "req-family-1", GrantID: grant.ID,
			ExpiresAt: exp,
		}).Error)
	}

	res, err := w.svc.RevokeGrant(ctx, w.tenantID, grant.ID, model.OAuthGrantRevokedByTenant, w.operator(), map[string]any{"source": "test"})
	require.NoError(t, err)
	require.EqualValues(t, 1, res.RevokedGrants)
	require.EqualValues(t, 2, res.RevokedRefreshTokens)
	require.EqualValues(t, 2, res.RevokedAccessTokens)

	// grant version+1；refresh 全 disable；access 全删。
	scoped := dbclient.CurrentTenantContext(ctx, w.tenantID)
	got, err := dao.NewOAuthGrantDao().GetByID(scoped, grant.ID)
	require.NoError(t, err)
	require.Equal(t, model.OAuthGrantStatusRevoked, got.Status)
	require.Equal(t, 2, got.Version)
	require.Equal(t, model.OAuthGrantRevokedByTenant, got.RevokedBy)

	refreshes, err := dao.NewOAuthRefreshTokenDao().GetListByCond(ctx, &dao.OAuthRefreshTokenCond{GrantID: grant.ID})
	require.NoError(t, err)
	require.Len(t, refreshes, 2)
	for _, r := range refreshes {
		require.Equal(t, model.OAuthRefreshTokenActiveFlagDisable, r.Active)
	}
	accesses, err := dao.NewOAuthAccessTokenDao().GetListByCond(dbclient.CurrentTenantContext(ctx, w.tenantID), &dao.OAuthAccessTokenCond{GrantID: grant.ID})
	require.NoError(t, err)
	require.Empty(t, accesses)

	// 幂等：已 revoked 再撤 → 计数 0、version 不变。
	again, err := w.svc.RevokeGrant(ctx, w.tenantID, grant.ID, model.OAuthGrantRevokedByTenant, w.operator(), nil)
	require.NoError(t, err)
	require.EqualValues(t, 0, again.RevokedGrants)
	require.EqualValues(t, 0, again.RevokedRefreshTokens)
	require.EqualValues(t, 0, again.RevokedAccessTokens)
	got, err = dao.NewOAuthGrantDao().GetByID(scoped, grant.ID)
	require.NoError(t, err)
	require.Equal(t, 2, got.Version, "已撤销 grant 再撤不得重复 version+1")
}

func TestRevokeGrant_TenantIsolationAndCrossTenantFilter(t *testing.T) {
	db := setupOAuthDB(t)
	cdb := db.WithContext(dbclient.CrossTenantContext(context.Background()))
	db1 := seedAuthWorld(t, db, "tenantone")
	db2 := seedAuthWorld(t, db, "tenanttwo")
	ctx := context.Background()

	// 同一 person（把 db2 的成员也指到 db1 的 person）在租户 1/2 各一份授权（共享资源）。
	db2.personID = db1.personID
	require.NoError(t, cdb.Model(&model.UserEntity{}).Where("id = ?", db2.userID).Update("person_id", db1.personID).Error)
	db2.resourceID = db1.resourceID
	g1, err := db1.svc.WriteConsentGrant(ctx, nil, db1.consentParams("orders:read"))
	require.NoError(t, err)
	p2 := db2.consentParams("orders:read")
	p2.PersonID = db1.personID
	p2.ResourceID = db1.resourceID
	g2, err := db2.svc.WriteConsentGrant(ctx, nil, p2)
	require.NoError(t, err)
	require.NotEqual(t, g1.ID, g2.ID)
	require.Equal(t, db1.tenantID, g1.TenantID)
	require.Equal(t, db2.tenantID, g2.TenantID)

	// 撤销 A 不影响 B。
	res, err := db1.svc.RevokeGrant(ctx, db1.tenantID, g1.ID, model.OAuthGrantRevokedByTenant, db1.operator(), nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.RevokedGrants)
	got1, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, db1.tenantID), g1.ID)
	got2, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, db2.tenantID), g2.ID)
	require.Equal(t, model.OAuthGrantStatusRevoked, got1.Status)
	require.Equal(t, 2, got1.Version)
	require.Equal(t, model.OAuthGrantStatusActive, got2.Status)
	require.Equal(t, 1, got2.Version)

	// 用租户 B 的作用域撤销租户 A 的 grant → NotFound（不泄露存在性），数据不变。
	_, err = db2.svc.RevokeGrant(ctx, db2.tenantID, g1.ID, model.OAuthGrantRevokedByTenant, db2.operator(), nil)
	require.True(t, errors.Is(err, ErrGrantNotFound), "err=%v", err)

	// 平台兜底：按 person 跨租户撤销 → 两个租户的 active grant 都撤销。
	// 但 g2 仍是 active；再加一个 active 的 g1 新授权（同一行重新同意回 active）。
	g1b, err := db1.svc.WriteConsentGrant(ctx, nil, db1.consentParams("orders:read"))
	require.NoError(t, err)
	require.Equal(t, g1.ID, g1b.ID)
	require.Equal(t, model.OAuthGrantStatusActive, g1b.Status)
	res, err = db1.svc.RevokeGrantsByFilter(ctx, RevokeFilter{PersonID: db1.personID}, model.OAuthGrantRevokedByPlatform, db1.operator(), nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, res.RevokedGrants)
	got1, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, db1.tenantID), g1.ID)
	got2, _ = dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, db2.tenantID), g2.ID)
	require.Equal(t, model.OAuthGrantStatusRevoked, got1.Status)
	require.Equal(t, model.OAuthGrantStatusRevoked, got2.Status)
	require.Equal(t, model.OAuthGrantRevokedByPlatform, got1.RevokedBy)
	require.Equal(t, model.OAuthGrantRevokedByPlatform, got2.RevokedBy)

	// 平台兜底至少需要一个条件。
	_, err = db1.svc.RevokeGrantsByFilter(ctx, RevokeFilter{}, model.OAuthGrantRevokedByPlatform, db1.operator(), nil)
	require.True(t, errors.Is(err, ErrRevokeConditionRequired))

	// 按 requestID 撤销：requestID → grant → 撤整个刷新族。
	g3, err := db2.svc.WriteConsentGrant(ctx, nil, p2)
	require.NoError(t, err)
	require.NoError(t, cdb.Create(&model.OAuthGrantRequestEntity{GrantID: g3.ID, RequestID: "req-by-id", TenantID: db2.tenantID}).Error)
	require.NoError(t, cdb.Create(&model.OAuthRefreshTokenEntity{TokenHash: "tok-by-id", RequestID: "req-by-id", GrantID: g3.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error)
	byReq, err := db2.svc.RevokeByRequestID(ctx, "req-by-id", model.OAuthGrantRevokedByUser, db2.operator(), nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, byReq.RevokedGrants)
	require.EqualValues(t, 1, byReq.RevokedRefreshTokens)
	got3, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, db2.tenantID), g3.ID)
	require.Equal(t, model.OAuthGrantStatusRevoked, got3.Status)
}

func TestLoadGrantForIssuance_RealTimeAdmission(t *testing.T) {
	db := setupOAuthDB(t)
	cdb := db.WithContext(dbclient.CrossTenantContext(context.Background()))
	w := seedAuthWorld(t, db, "admit")
	ctx := context.Background()
	grant := w.consentGrant(t, "orders:read", "orders:write", "offline_access")

	// 正常：status=active、version 匹配、资源/成员/应用准入/scope 全通过。
	adm, err := w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.NoError(t, err)
	require.Equal(t, grant.ID, adm.Grant.ID)
	require.Equal(t, 1, adm.Grant.Version)
	require.Equal(t, w.resourceID, adm.Resource.ID)
	require.Equal(t, []string{"orders:read", "orders:write", "offline_access"}, []string(adm.GrantableScopes))
	require.Empty(t, adm.StaleScopes)

	// version 不匹配（签发后 grant 被变更/重新同意）。
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 2)
	require.True(t, errors.Is(err, ErrGrantVersionMismatch), "err=%v", err)
	// expectedVersion=0 表示不校验版本（首次）。
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 0)
	require.NoError(t, err)
	// 跨租户/不存在 → NotFound。
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, "other-tenant", grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantNotFound), "err=%v", err)

	// 停用一个 scope：grant 的 scopes 未变时（模拟 T7 尚未刷新），准入返回交集 + StaleScopes；
	// 全部 scope 停用 → ErrGrantNoGrantableScopes。
	require.NoError(t, cdb.Model(&model.APIResourceScopeEntity{}).
		Where("resource_id = ? AND code = ?", w.resourceID, "orders:write").
		Update("status", model.APIResourceScopeStatusDisable).Error)
	adm, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"orders:read", "offline_access"}, []string(adm.GrantableScopes))
	require.Equal(t, []string{"orders:write"}, []string(adm.StaleScopes))
	require.NoError(t, cdb.Model(&model.APIResourceScopeEntity{}).
		Where("resource_id = ? AND status = ?", w.resourceID, model.APIResourceScopeStatusEnable).
		Update("status", model.APIResourceScopeStatusDisable).Error)
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantNoGrantableScopes), "err=%v", err)
	// 恢复 scope。
	require.NoError(t, cdb.Model(&model.APIResourceScopeEntity{}).Where("resource_id = ?", w.resourceID).
		Update("status", model.APIResourceScopeStatusEnable).Error)

	// 成员挂起 → ErrGrantMemberInactive。
	require.NoError(t, cdb.Model(&model.UserEntity{}).Where("id = ?", w.userID).Update("status", model.UserStatusSuspended).Error)
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantMemberInactive), "err=%v", err)
	require.NoError(t, cdb.Model(&model.UserEntity{}).Where("id = ?", w.userID).Update("status", model.UserStatusActive).Error)

	// 应用准入：撤销 user_application → ErrGrantApplicationDenied；恢复。
	require.NoError(t, cdb.Model(&model.UserApplicationEntity{}).Where("user_id = ?", w.userID).Update("status", model.UserApplicationStatusDisable).Error)
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantApplicationDenied), "err=%v", err)
	require.NoError(t, cdb.Model(&model.UserApplicationEntity{}).Where("user_id = ?", w.userID).Update("status", model.UserApplicationStatusEnable).Error)
	// 租户未订阅应用 → ErrGrantApplicationDenied。
	require.NoError(t, cdb.Model(&model.TenantApplicationEntity{}).Where("tenant_id = ?", w.tenantID).Update("status", model.TenantApplicationStatusDisable).Error)
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantApplicationDenied), "err=%v", err)
	require.NoError(t, cdb.Model(&model.TenantApplicationEntity{}).Where("tenant_id = ?", w.tenantID).Update("status", model.TenantApplicationStatusEnable).Error)

	// 资源停用 / 未验证 / 非 MCP → ErrGrantResourceUnavailable。
	require.NoError(t, cdb.Model(&model.APIResourceEntity{}).Where("id = ?", w.resourceID).Update("status", model.APIResourceStatusDisable).Error)
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantResourceUnavailable), "err=%v", err)
	require.NoError(t, cdb.Model(&model.APIResourceEntity{}).Where("id = ?", w.resourceID).Update("status", model.APIResourceStatusEnable).Error)
	require.NoError(t, cdb.Model(&model.APIResourceEntity{}).Where("id = ?", w.resourceID).Update("verification_status", model.APIResourceVerificationStatusPending).Error)
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantResourceUnavailable), "err=%v", err)
	require.NoError(t, cdb.Model(&model.APIResourceEntity{}).Where("id = ?", w.resourceID).Update("verification_status", model.APIResourceVerificationStatusVerified).Error)

	// 撤销后：ErrGrantRevoked（先于 version 校验）。
	res, err := w.svc.RevokeGrant(ctx, w.tenantID, grant.ID, model.OAuthGrantRevokedByUser, w.operator(), nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.RevokedGrants)
	_, err = w.svc.LoadGrantForIssuance(ctx, nil, w.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantRevoked), "err=%v", err)
}

func TestLoadGrantForIssuance_SubscriptionForNonOwnerTenant(t *testing.T) {
	db := setupOAuthDB(t)
	cdb := db.WithContext(dbclient.CrossTenantContext(context.Background()))
	owner := seedAuthWorld(t, db, "owner")
	userWorld := seedAuthWorld(t, db, "subscriber")
	ctx := context.Background()

	// 资源归 owner 租户；使用租户是 subscriber → 必须订阅（owner 租户免订阅）。
	res := &model.APIResourceEntity{
		AppID: owner.appID, Audience: "https://shared.example.com/mcp", Name: "Shared MCP",
		ResourceKind: model.APIResourceKindMCP, OwnerTenantID: owner.tenantID,
		Status: model.APIResourceStatusEnable, VerificationStatus: model.APIResourceVerificationStatusVerified,
	}
	require.NoError(t, cdb.Create(res).Error)
	require.NoError(t, cdb.Create(&model.APIResourceScopeEntity{
		TenantID: owner.tenantID, ResourceID: res.ID, Code: "shared:read", Status: model.APIResourceScopeStatusEnable,
	}).Error)
	// subscriber 租户需对 owner 的 app 有租户订阅 + 成员应用准入（应用本身 owner_type=tenant/owner）。
	require.NoError(t, cdb.Create(&model.TenantApplicationEntity{
		TenantID: userWorld.tenantID, AppID: owner.appID, Status: model.TenantApplicationStatusEnable,
	}).Error)
	require.NoError(t, cdb.Create(&model.UserApplicationEntity{
		TenantID: userWorld.tenantID, UserID: userWorld.userID, AppID: owner.appID,
		Status: model.UserApplicationStatusEnable, Source: model.UserApplicationSourceManual,
	}).Error)

	require.NoError(t, cdb.Create(&model.OAuthGrantEntity{
		Issuer: userWorld.issuer, ClientID: userWorld.clientID, ClientKind: model.OAuthClientKindRegistered,
		PersonID: userWorld.personID, TenantID: userWorld.tenantID, TenantMemberID: userWorld.userID,
		ResourceID: res.ID, Scopes: model.ScopeList{"shared:read"}, Status: model.OAuthGrantStatusActive, Version: 1,
	}).Error)
	var grant model.OAuthGrantEntity
	require.NoError(t, cdb.Where("resource_id = ?", res.ID).Take(&grant).Error)

	// 未订阅 → ErrGrantSubscriptionInactive。
	_, err := userWorld.svc.LoadGrantForIssuance(ctx, nil, userWorld.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantSubscriptionInactive), "err=%v", err)

	// 订阅启用后 → 通过（subscription 回传非空）。
	sub := &model.TenantAPIResourceEntity{TenantID: userWorld.tenantID, ResourceID: res.ID, Status: model.TenantAPIResourceStatusEnable}
	require.NoError(t, cdb.Create(sub).Error)
	adm, err := userWorld.svc.LoadGrantForIssuance(ctx, nil, userWorld.tenantID, grant.ID, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"shared:read"}, []string(adm.GrantableScopes))
	require.NotNil(t, adm.Subscription)

	// 取消订阅 → 再次拒绝。
	require.NoError(t, cdb.Model(&model.TenantAPIResourceEntity{}).Where("id = ?", sub.ID).Update("status", model.TenantAPIResourceStatusDisable).Error)
	_, err = userWorld.svc.LoadGrantForIssuance(ctx, nil, userWorld.tenantID, grant.ID, 1)
	require.True(t, errors.Is(err, ErrGrantSubscriptionInactive), "err=%v", err)

	// owner 租户自己的成员 + 应用准入：无需订阅表即可通过（owner 判定）。
	require.NoError(t, cdb.Create(&model.OAuthGrantEntity{
		Issuer: owner.issuer, ClientID: owner.clientID, ClientKind: model.OAuthClientKindRegistered,
		PersonID: owner.personID, TenantID: owner.tenantID, TenantMemberID: owner.userID,
		ResourceID: res.ID, Scopes: model.ScopeList{"shared:read"}, Status: model.OAuthGrantStatusActive, Version: 1,
	}).Error)
	var ownerGrant model.OAuthGrantEntity
	require.NoError(t, cdb.Where("tenant_id = ? AND resource_id = ?", owner.tenantID, res.ID).Take(&ownerGrant).Error)
	ownerAdm, err := owner.svc.LoadGrantForIssuance(ctx, nil, owner.tenantID, ownerGrant.ID, 1)
	require.NoError(t, err)
	require.Nil(t, ownerAdm.Subscription, "owner 租户免订阅")
}

func TestMyGrantsListDetailRevoke(t *testing.T) {
	db := setupOAuthDB(t)
	cdb := db.WithContext(dbclient.CrossTenantContext(context.Background()))
	w1 := seedAuthWorld(t, db, "mine1")
	w2 := seedAuthWorld(t, db, "mine2")
	ctx := context.Background()

	// 让 w2 的成员属于 w1 的 person（同一自然人跨租户）。
	require.NoError(t, cdb.Model(&model.UserEntity{}).Where("id = ?", w2.userID).Update("person_id", w1.personID).Error)
	p2 := w2.consentParams("orders:read")
	p2.PersonID = w1.personID
	// w2 的 client 不在 w2.tenant? 在；同一 code 不同 tenant（无部分唯一索引自动创建，但 uniqueIndex 无）。
	g1, err := w1.svc.WriteConsentGrant(ctx, nil, w1.consentParams("orders:read", "offline_access"))
	require.NoError(t, err)
	g2, err := w2.svc.WriteConsentGrant(ctx, nil, p2)
	require.NoError(t, err)
	require.NotEqual(t, g1.ID, g2.ID)

	// 另一个 person 的授权：新增 w1 下的另一个 person + 成员 + 授权。
	otherPerson := &model.PersonEntity{Name: "Bob", Username: model.StrPtr("bob")}
	require.NoError(t, cdb.Create(otherPerson).Error)
	otherUser := &model.UserEntity{TenantID: w1.tenantID, PersonID: otherPerson.ID, UserType: model.UserTypeMember, Name: "Bob", Status: model.UserStatusActive}
	require.NoError(t, cdb.Create(otherUser).Error)
	otherParams := w1.consentParams("orders:read")
	otherParams.PersonID = otherPerson.ID
	otherParams.TenantMemberID = otherUser.ID
	otherParams.Operator = objidentity.Operator{UserID: otherUser.ID, PersonID: otherPerson.ID}
	otherGrant, err := w1.svc.WriteConsentGrant(ctx, nil, otherParams)
	require.NoError(t, err)

	// 我的授权：当前 person 跨租户 2 条；不含他人。
	op := objidentity.Operator{UserID: w1.userID, PersonID: w1.personID}
	list, err := w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 2, list.Total)
	require.Len(t, list.List, 2)
	for _, it := range list.List {
		require.Equal(t, w1.personID, it.PersonID)
		require.NotEqual(t, otherGrant.ID, it.GrantID)
	}
	byID := map[string]dtooauthgrant.OAuthGrantItem{}
	for _, it := range list.List {
		byID[it.GrantID] = it
	}
	it1 := byID[g1.ID]
	require.Equal(t, "Alice mine1", it1.PersonName)
	require.Equal(t, "alice_mine1", it1.PersonAccount)
	require.Equal(t, "mine1", it1.TenantName)
	require.Equal(t, "Orders MCP mine1", it1.ResourceName)
	require.Equal(t, "https://mine1.example.com/mcp", it1.ResourceURI)
	require.Equal(t, "Orders Client", it1.ClientName)
	require.Equal(t, []string{"orders:read", "offline_access"}, it1.Scopes)
	require.Equal(t, model.OAuthGrantStatusActive, it1.Status)
	require.Greater(t, it1.GrantedAt, int64(0))
	require.Nil(t, it1.RevokedAt)
	require.Equal(t, w2.tenantID, byID[g2.ID].TenantID)

	// 按租户筛选。
	list, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op, TenantID: w2.tenantID})
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	require.Equal(t, g2.ID, list.List[0].GrantID)

	// 按资源筛选 / 状态筛选 / 关键字（资源名 / 客户端名 / 人员账号）。
	list, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op, ResourceID: w2.resourceID})
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	list, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op, Keyword: "mine2"})
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	list, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op, Keyword: "Orders Client"})
	require.NoError(t, err)
	require.EqualValues(t, 2, list.Total)
	list, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op, Status: model.OAuthGrantStatusRevoked})
	require.NoError(t, err)
	require.EqualValues(t, 0, list.Total)

	// 分页：page=1&pageSize=1 → total 仍 2、list 1 条。
	list, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op, Page: 1, PageSize: 1})
	require.NoError(t, err)
	require.EqualValues(t, 2, list.Total)
	require.Len(t, list.List, 1)

	// 非法状态 → 参数错误。
	_, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op, Status: "bogus"})
	require.True(t, errors.Is(err, code.GetError(code.OAuthGrantParamInvalidError)), "err=%v", err)
	// 缺 person → 拒绝（不返回全量）。
	_, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{})
	require.True(t, errors.Is(err, code.GetError(code.OAuthGrantParamInvalidError)), "err=%v", err)

	// 详情：自己的带 requestIDs；他人的/不存在 → NotExist（IDOR）。
	require.NoError(t, cdb.Create(&model.OAuthGrantRequestEntity{GrantID: g1.ID, RequestID: "req-detail-1", TenantID: w1.tenantID}).Error)
	detail, err := w1.svc.GetMyGrant(ctx, &dtooauthgrant.OAuthGrantDetailReq{GrantID: g1.ID, Operator: op})
	require.NoError(t, err)
	require.Equal(t, g1.ID, detail.GrantID)
	require.Equal(t, []string{"req-detail-1"}, detail.RequestIDs)
	_, err = w1.svc.GetMyGrant(ctx, &dtooauthgrant.OAuthGrantDetailReq{GrantID: otherGrant.ID, Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthGrantNotExistError)), "err=%v", err)

	// 撤销他人的 → NotExist，且未改变。
	_, err = w1.svc.RevokeMyGrant(ctx, &dtooauthgrant.OAuthGrantRevokeReq{GrantID: otherGrant.ID, Operator: op})
	require.True(t, errors.Is(err, code.GetError(code.OAuthGrantNotExistError)), "err=%v", err)
	still, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, w1.tenantID), otherGrant.ID)
	require.Equal(t, model.OAuthGrantStatusActive, still.Status)

	// 撤销自己的 A 租户授权：只有该行 revoked；B 租户保持 active；审计带 revokedBy=user。
	require.NoError(t, cdb.Create(&model.OAuthRefreshTokenEntity{TokenHash: "tok-my", RequestID: "req-detail-1", GrantID: g1.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error)
	require.NoError(t, cdb.Create(&model.OAuthAccessTokenEntity{Signature: "sig-my", RequestID: "req-detail-1", GrantID: g1.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error)
	revResp, err := w1.svc.RevokeMyGrant(ctx, &dtooauthgrant.OAuthGrantRevokeReq{GrantID: g1.ID, Operator: op})
	require.NoError(t, err)
	require.EqualValues(t, 1, revResp.RevokedGrants)
	require.EqualValues(t, 1, revResp.RevokedRefreshTokens)
	gotA, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, w1.tenantID), g1.ID)
	gotB, _ := dao.NewOAuthGrantDao().GetByID(dbclient.CurrentTenantContext(ctx, w2.tenantID), g2.ID)
	require.Equal(t, model.OAuthGrantStatusRevoked, gotA.Status)
	require.Equal(t, 2, gotA.Version)
	require.Equal(t, model.OAuthGrantStatusActive, gotB.Status)
	require.Equal(t, 1, gotB.Version)
	var aud model.AuditLogEntity
	require.NoError(t, cdb.Where("action = ? AND target_id = ?", model.AuditActionOAuthGrantRevoke, g1.ID).Take(&aud).Error)
	require.Contains(t, aud.Detail, `"revokedBy":"user"`)
	require.Contains(t, aud.Detail, `"source":"personal_center"`)
	// 撤销后列表状态筛选 revoked 可见 1 条（A 租户）。
	list, err = w1.svc.ListMyGrants(ctx, &dtooauthgrant.OAuthGrantListReq{Operator: op, Status: model.OAuthGrantStatusRevoked})
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	require.Equal(t, g1.ID, list.List[0].GrantID)
	require.NotNil(t, list.List[0].RevokedAt)
	require.Equal(t, model.OAuthGrantRevokedByUser, list.List[0].RevokedBy)

}
