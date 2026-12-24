package dao

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// MCP 用户委托授权（T3）DAO + SQLite 验收：
//   - AutoMigrate 建表/索引（已在 pkg/model 详测，这里走真实 DAO 读写）
//   - 租户隔离（grant / scope / subscription / grant_request / 协议状态表）
//   - grant 版本与唯一键语义（scopes 并集 + version、六列部分唯一键）
//   - CIMD / trust / policy 全局表无需租户作用域即可读写
//   - JSON 列经 serializer 往返；枚举默认值生效

// newMCPAuthDAOTestDB 建立带租户隔离插件的内存 SQLite，并注册为全局 iam 库
// （与 testutil.SetupSQLite 同款：DAO 走默认 dbclient.IamDB，租户插件真实生效）。
func newMCPAuthDAOTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:mcp_auth_dao_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, model.AutoMigrateAll(db))
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() {
		dbclient.ClearDBForTest(dbclient.ServiceNameIam)
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func mcpRaw(t *testing.T, db *gorm.DB, table, column, id string) string {
	t.Helper()
	var got string
	require.NoError(t, db.Raw("SELECT "+column+" FROM "+table+" WHERE id = ?", id).Scan(&got).Error)
	return got
}

func TestMCPAuthResourceAndClientDAOs(t *testing.T) {
	newMCPAuthDAOTestDB(t)
	ctx := context.Background() // API 资源是全局表：不需要租户作用域
	resourceDao := NewAPIResourceDao()

	resource := &model.APIResourceEntity{
		Audience:           "https://orders.example.com/mcp",
		Name:               "Orders MCP",
		ResourceKind:       model.APIResourceKindMCP,
		OwnerTenantID:      "tenant-a",
		Description:        "Orders MCP server",
		LogoURL:            "https://orders.example.com/logo.png",
		TermsURL:           "https://orders.example.com/terms",
		PrivacyURL:         "https://orders.example.com/privacy",
		VerificationStatus: model.APIResourceVerificationStatusVerified,
		VerifiedBy:         "dns-txt",
	}
	require.NoError(t, resourceDao.Insert(ctx, resource))
	require.NotEmpty(t, resource.ID)

	got, err := resourceDao.GetByID(ctx, resource.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, model.APIResourceKindMCP, got.ResourceKind)
	require.Equal(t, model.APIResourceVerificationStatusVerified, got.VerificationStatus)
	require.Equal(t, "tenant-a", got.OwnerTenantID)
	require.Equal(t, "Orders MCP server", got.Description)

	// 既有资源（未显式赋值新列）走库默认：resource_kind=api / verification_status=pending / status=enable。
	legacy := &model.APIResourceEntity{Audience: "legacy-resource", Name: "Legacy"}
	require.NoError(t, resourceDao.Insert(ctx, legacy))
	legacyLoaded, err := resourceDao.GetByID(ctx, legacy.ID)
	require.NoError(t, err)
	require.Equal(t, model.APIResourceKindAPI, legacyLoaded.ResourceKind)
	require.Equal(t, model.APIResourceVerificationStatusPending, legacyLoaded.VerificationStatus)
	require.Equal(t, model.APIResourceStatusEnable, legacyLoaded.Status)

	// 新列筛选：kind / owner tenant / verification status。
	list, err := resourceDao.GetListByCond(ctx, &APIResourceCond{
		ResourceKind:       model.APIResourceKindMCP,
		OwnerTenantID:      "tenant-a",
		VerificationStatus: model.APIResourceVerificationStatusVerified,
	})
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, resource.ID, list[0].ID)

	list, err = resourceDao.GetListByCond(ctx, &APIResourceCond{ResourceIDs: []string{resource.ID, legacy.ID}})
	require.NoError(t, err)
	require.Len(t, list, 2)

	// 结构化更新走 UpdateFields（含零值 / 时间指针）。
	verifiedAt := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, UpdateFields(ctx, resourceDao.Dao, resource.ID, &model.APIResourceEntity{
		VerificationStatus: model.APIResourceVerificationStatusFailed,
		VerifiedAt:         &verifiedAt,
		VerifiedBy:         "",
	}, "verification_status", "verified_at", "verified_by"))
	reloaded, err := resourceDao.GetByID(ctx, resource.ID)
	require.NoError(t, err)
	require.Equal(t, model.APIResourceVerificationStatusFailed, reloaded.VerificationStatus)
	require.NotNil(t, reloaded.VerifiedAt)
	require.Equal(t, "", reloaded.VerifiedBy)

	// ---- scope 定义：租户作用域 + JSON/枚举默认 ----
	t1ctx := dbclient.CurrentTenantContext(ctx, "tenant-a")
	t2ctx := dbclient.CurrentTenantContext(ctx, "tenant-b")
	scopeDao := NewAPIResourceScopeDao()

	scope := &model.APIResourceScopeEntity{
		TenantID: "tenant-a", ResourceID: resource.ID, Code: "orders:read",
		Name: "读取订单", Description: "读取订单列表", Status: model.APIResourceScopeStatusEnable,
	}
	require.NoError(t, scopeDao.Insert(t1ctx, scope))
	// 同一资源 code 重复 → 部分唯一索引拒绝。
	require.Error(t, scopeDao.Insert(t1ctx, &model.APIResourceScopeEntity{
		TenantID: "tenant-a", ResourceID: resource.ID, Code: "orders:read",
	}))
	// 其他租户（跨租户）看不到本租户 scope。
	gotScope, err := scopeDao.GetByResourceAndCode(t1ctx, resource.ID, "orders:read")
	require.NoError(t, err)
	require.NotNil(t, gotScope)
	require.Equal(t, "读取订单", gotScope.Name)
	gotScope, err = scopeDao.GetByResourceAndCode(t2ctx, resource.ID, "orders:read")
	require.NoError(t, err)
	require.Nil(t, gotScope, "租户 B 不得看到租户 A 的 scope")
	scopeList, err := scopeDao.ListByResourceID(t1ctx, resource.ID)
	require.NoError(t, err)
	require.Len(t, scopeList, 1)
	scopeList, err = scopeDao.ListByResourceID(t2ctx, resource.ID)
	require.NoError(t, err)
	require.Empty(t, scopeList)
	// 缺租户作用域 → fail-closed。
	_, err = scopeDao.GetListByCond(context.Background(), &APIResourceScopeCond{})
	require.Error(t, err)
	require.True(t, errors.Is(err, dbclient.ErrTenantScopeMissing), "err = %v", err)

	// ---- 租户订阅 ----
	subDao := NewTenantAPIResourceDao()
	sub := &model.TenantAPIResourceEntity{
		TenantID: "tenant-a", ResourceID: resource.ID, Status: model.TenantAPIResourceStatusEnable,
		SubscribedBy: "user-1",
	}
	require.NoError(t, subDao.Insert(t1ctx, sub))
	require.Error(t, subDao.Insert(t1ctx, &model.TenantAPIResourceEntity{TenantID: "tenant-a", ResourceID: resource.ID}))
	gotSub, err := subDao.GetByTenantAndResource(t1ctx, "tenant-a", resource.ID)
	require.NoError(t, err)
	require.NotNil(t, gotSub)
	require.Equal(t, "user-1", gotSub.SubscribedBy)
	gotSub, err = subDao.GetByTenantAndResource(t2ctx, "tenant-a", resource.ID)
	require.NoError(t, err)
	require.Nil(t, gotSub, "租户 B 上下文读取租户 A 订阅必须为空")

	// ---- application_client.allow_resource_authorization（默认 disable）----
	clientDao := NewApplicationClientDao()
	platformCtx := dbclient.CurrentTenantContext(ctx, "tenant-platform")
	client := &model.ApplicationClientEntity{
		TenantID: "tenant-platform", Code: "mcp_registered_client",
		Issuer: "https://iam.example.com/oidc", Name: "MCP客户端",
	}
	require.NoError(t, clientDao.Insert(platformCtx, client))
	loadedClient, err := clientDao.GetByID(platformCtx, client.ID)
	require.NoError(t, err)
	require.Equal(t, model.ClientResourceAuthorizationPolicyDisable, loadedClient.AllowResourceAuthorization,
		"默认必须是 disable")

	// Cond 能按新列筛选 disable；默认不启用时列表为空。
	disabledList, err := clientDao.GetListByCond(platformCtx, &ApplicationClientCond{
		Issuer: "https://iam.example.com/oidc", AllowResourceAuthorization: model.ClientResourceAuthorizationPolicyDisable,
	})
	require.NoError(t, err)
	require.Len(t, disabledList, 1)

	// 显式启用（结构化更新只写该列）。
	require.NoError(t, UpdateFields(platformCtx, clientDao.Dao, client.ID, &model.ApplicationClientEntity{
		AllowResourceAuthorization: model.ClientResourceAuthorizationPolicyEnable,
	}, "allow_resource_authorization"))
	enabledList, err := clientDao.GetListByCond(platformCtx, &ApplicationClientCond{
		Issuer: "https://iam.example.com/oidc", AllowResourceAuthorization: model.ClientResourceAuthorizationPolicyEnable,
	})
	require.NoError(t, err)
	require.Len(t, enabledList, 1)
	require.Equal(t, client.ID, enabledList[0].ID)
}

func TestMCPAuthGrantDAOsAndTenantIsolation(t *testing.T) {
	db := newMCPAuthDAOTestDB(t)
	ctx := context.Background()
	t1ctx := dbclient.CurrentTenantContext(ctx, "tenant-a")
	t2ctx := dbclient.CurrentTenantContext(ctx, "tenant-b")
	grantDao := NewOAuthGrantDao()
	requestDao := NewOAuthGrantRequestDao()

	newGrant := func(tenantID string, scopes model.ScopeList) *model.OAuthGrantEntity {
		return &model.OAuthGrantEntity{
			Issuer:         "https://iam.example.com/oidc",
			ClientID:       "mcp_client",
			ClientKind:     model.OAuthClientKindRegistered,
			PersonID:       "person-1",
			TenantID:       tenantID,
			TenantMemberID: "user-" + tenantID,
			ResourceID:     "res-orders",
			Scopes:         scopes,
			Status:         model.OAuthGrantStatusActive,
			Version:        1,
		}
	}

	g1 := newGrant("tenant-a", model.ScopeList{"orders:read"})
	require.NoError(t, grantDao.Insert(t1ctx, g1))
	require.NotEmpty(t, g1.ID)
	// 默认值校验：显式 Version=1 / Status=active，时间戳由库默认生成。
	loaded1, err := grantDao.GetByID(t1ctx, g1.ID)
	require.NoError(t, err)
	require.NotNil(t, loaded1)
	require.Equal(t, 1, loaded1.Version)
	require.Equal(t, model.OAuthGrantStatusActive, loaded1.Status)
	require.Equal(t, []string{"orders:read"}, []string(loaded1.Scopes))
	require.False(t, loaded1.GrantedAt.IsZero())
	require.False(t, loaded1.LastGrantedAt.IsZero())
	require.Nil(t, loaded1.RevokedAt)
	require.Equal(t, model.OAuthGrantRevokedBy(""), loaded1.RevokedBy)

	// 唯一键：(issuer, tenant, person, client_kind, client, resource) → 重复被拒。
	require.Error(t, grantDao.Insert(t1ctx, newGrant("tenant-a", model.ScopeList{"orders:read"})))
	// 同一 person / 资源 / client 在另一个租户 = 独立一行（跨租户隔离的唯一键）。
	g2 := newGrant("tenant-b", model.ScopeList{"orders:read"})
	require.NoError(t, grantDao.Insert(t2ctx, g2))

	// GetByUnique 按租户命中各自行。
	gotA, err := grantDao.GetByUnique(t1ctx, "https://iam.example.com/oidc", "tenant-a", "person-1",
		model.OAuthClientKindRegistered, "mcp_client", "res-orders")
	require.NoError(t, err)
	require.NotNil(t, gotA)
	require.Equal(t, g1.ID, gotA.ID)
	gotB, err := grantDao.GetByUnique(t2ctx, "https://iam.example.com/oidc", "tenant-b", "person-1",
		model.OAuthClientKindRegistered, "mcp_client", "res-orders")
	require.NoError(t, err)
	require.NotNil(t, gotB)
	require.Equal(t, g2.ID, gotB.ID)

	// 列表按 ctx 作用域隔离：租户 A 只看到自己的 grant。
	listA, err := grantDao.GetListByCond(t1ctx, &OAuthGrantCond{PersonID: "person-1"})
	require.NoError(t, err)
	require.Len(t, listA, 1)
	require.Equal(t, g1.ID, listA[0].ID)
	listB, err := grantDao.GetListByCond(t2ctx, &OAuthGrantCond{PersonID: "person-1"})
	require.NoError(t, err)
	require.Len(t, listB, 1)
	require.Equal(t, g2.ID, listB[0].ID)

	// **同 person 两租户互不影响**：租户 A 的撤销不影响租户 B（逐列验证）。
	revokedAt := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, UpdateFields(t1ctx, grantDao.Dao, g1.ID, &model.OAuthGrantEntity{
		Status:    model.OAuthGrantStatusRevoked,
		Version:   2,
		RevokedAt: &revokedAt,
		RevokedBy: model.OAuthGrantRevokedByUser,
	}, "status", "version", "revoked_at", "revoked_by"))
	afterA, err := grantDao.GetByID(t1ctx, g1.ID)
	require.NoError(t, err)
	require.Equal(t, model.OAuthGrantStatusRevoked, afterA.Status)
	require.Equal(t, 2, afterA.Version)
	require.Equal(t, model.OAuthGrantRevokedByUser, afterA.RevokedBy)
	require.NotNil(t, afterA.RevokedAt)

	afterB, err := grantDao.GetByID(t2ctx, g2.ID)
	require.NoError(t, err)
	require.Equal(t, model.OAuthGrantStatusActive, afterB.Status)
	require.Equal(t, 1, afterB.Version)
	require.Nil(t, afterB.RevokedAt)

	// 用错租户 ctx 更新 A 的行：插件自动 WHERE tenant_id=B，命中 0 行（不报错也不改数据）。
	require.NoError(t, UpdateFields(t2ctx, grantDao.Dao, g1.ID, &model.OAuthGrantEntity{
		Status: model.OAuthGrantStatusRevoked, Version: 99,
	}, "status", "version"))
	stillA, err := grantDao.GetByID(t1ctx, g1.ID)
	require.NoError(t, err)
	require.Equal(t, 2, stillA.Version, "跨租户 UpdateFields 必须命中 0 行")

	// 同意范围只增改同一行：scopes 并集 + version+1 + last_granted_at（JSON 列经 UpdateFields 写）。
	expandedAt := time.Now().UTC().Truncate(time.Second)
	// 重新同意：同一行回到 active，清空 revoked_at / revoked_by，再并集 scopes。
	require.NoError(t, UpdateFields(t1ctx, grantDao.Dao, g1.ID, &model.OAuthGrantEntity{
		Status:        model.OAuthGrantStatusActive,
		Scopes:        model.ScopeList{"orders:read", "orders:write", "offline_access"},
		Version:       3,
		LastGrantedAt: expandedAt,
		RevokedAt:     nil,
		RevokedBy:     model.OAuthGrantRevokedBy(""),
	}, "status", "scopes", "version", "last_granted_at", "revoked_at", "revoked_by"))
	reconsented, err := grantDao.GetByID(t1ctx, g1.ID)
	require.NoError(t, err)
	require.Equal(t, 3, reconsented.Version)
	require.Equal(t, model.OAuthGrantStatusActive, reconsented.Status)
	require.Equal(t, []string{"orders:read", "orders:write", "offline_access"}, []string(reconsented.Scopes))
	require.Nil(t, reconsented.RevokedAt)
	require.Equal(t, model.OAuthGrantRevokedBy(""), reconsented.RevokedBy)

	rawScopes := mcpRaw(t, db, model.TableNameOAuthGrant, "scopes", g1.ID)
	require.Equal(t, `["orders:read","orders:write","offline_access"]`, rawScopes,
		"UpdateFields 写 JSON 列必须经过 serializer")

	// 缺租户作用域 → fail-closed。
	_, err = grantDao.GetListByCond(ctx, &OAuthGrantCond{})
	require.Error(t, err)
	require.True(t, errors.Is(err, dbclient.ErrTenantScopeMissing), "err = %v", err)
	_, err = grantDao.GetByID(ctx, g1.ID)
	require.Error(t, err)
	require.True(t, errors.Is(err, dbclient.ErrTenantScopeMissing), "err = %v", err)

	// ---- iam_oauth_grant_request：request_id 全表唯一 + tenant_id 作用域 ----
	reqA := &model.OAuthGrantRequestEntity{GrantID: g1.ID, RequestID: "req-family-a", TenantID: "tenant-a"}
	require.NoError(t, requestDao.Insert(t1ctx, reqA))
	require.Error(t, requestDao.Insert(t2ctx, &model.OAuthGrantRequestEntity{GrantID: g2.ID, RequestID: "req-family-a", TenantID: "tenant-b"}),
		"request_id 全表唯一（跨租户不得复用）")
	reqB := &model.OAuthGrantRequestEntity{GrantID: g2.ID, RequestID: "req-family-b", TenantID: "tenant-b"}
	require.NoError(t, requestDao.Insert(t2ctx, reqB))

	gotReqA, err := requestDao.GetByRequestID(t1ctx, "req-family-a")
	require.NoError(t, err)
	require.NotNil(t, gotReqA)
	require.Equal(t, g1.ID, gotReqA.GrantID)
	// 租户 A 看不到租户 B 的 requestID 关联行（即使知道 request_id）。
	gotReqCross, err := requestDao.GetByRequestID(t1ctx, "req-family-b")
	require.NoError(t, err)
	require.Nil(t, gotReqCross, "租户 A 上下文不得读取租户 B 的 grant_request")

	reqList, err := requestDao.ListByGrantID(t1ctx, g1.ID)
	require.NoError(t, err)
	require.Len(t, reqList, 1)
	require.Equal(t, "req-family-a", reqList[0].RequestID)

	_, err = requestDao.GetByRequestID(ctx, "req-family-a")
	require.Error(t, err)
	require.True(t, errors.Is(err, dbclient.ErrTenantScopeMissing), "err = %v", err)

	// WithTxDB：事务内插入 + 提交后可读。
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return requestDao.WithTxDB(tx).Insert(t1ctx, &model.OAuthGrantRequestEntity{
			GrantID: g1.ID, RequestID: "req-family-tx", TenantID: "tenant-a",
		})
	}))
	txRow, err := requestDao.GetByRequestID(t1ctx, "req-family-tx")
	require.NoError(t, err)
	require.NotNil(t, txRow)
}

func TestMCPAuthGlobalTablesDAOs(t *testing.T) {
	db := newMCPAuthDAOTestDB(t)
	ctx := context.Background() // 全局表：不声明租户作用域也可读写（skip list）
	tenantCtx := dbclient.CurrentTenantContext(ctx, "tenant-a")

	// ---- iam_oauth_cimd_client ----
	cimdDao := NewOAuthCIMDClientDao()
	now := time.Now().UTC().Truncate(time.Second)
	client := &model.OAuthCIMDClientEntity{
		ClientID: "https://client.example.com/oauth/metadata.json",
		Metadata: model.CIMDClientMetadata{
			ClientID:   "https://client.example.com/oauth/metadata.json",
			ClientName: "Orders MCP",
			RedirectURIs: model.RedirectURIList{
				"http://127.0.0.1:8123/callback",
			},
			TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
		},
		SourceHost:    "client.example.com",
		ExpiresAt:     now.Add(time.Hour),
		LastSuccessAt: &now,
	}
	require.NoError(t, cimdDao.Insert(ctx, client))
	require.NotEmpty(t, client.ID)

	gotClient, err := cimdDao.GetByClientID(ctx, client.ClientID)
	require.NoError(t, err)
	require.NotNil(t, gotClient)
	require.Equal(t, "Orders MCP", gotClient.Metadata.ClientName)
	// 带租户作用域的 ctx 也照常可读（skip 表不注入 tenant_id 过滤）。
	gotClient, err = cimdDao.GetByClientID(tenantCtx, client.ClientID)
	require.NoError(t, err)
	require.NotNil(t, gotClient)

	// 唯一 client_id 重复插入被拒。
	require.Error(t, cimdDao.Insert(ctx, &model.OAuthCIMDClientEntity{
		ClientID: client.ClientID, ExpiresAt: now.Add(time.Hour),
	}))

	// metadata 更新走 UpdateFields（JSON 列）→ 原始文本是合法 JSON。
	require.NoError(t, UpdateFields(ctx, cimdDao.Dao, client.ID, &model.OAuthCIMDClientEntity{
		Metadata: model.CIMDClientMetadata{
			ClientID: client.ClientID, ClientName: "Orders MCP v2",
			RedirectURIs: model.RedirectURIList{"http://127.0.0.1:9999/callback"},
		},
	}, "metadata"))
	rawMetadata := mcpRaw(t, db, model.TableNameOAuthCIMDClient, "metadata", client.ID)
	require.Contains(t, rawMetadata, `"client_name":"Orders MCP v2"`)
	require.Contains(t, rawMetadata, `"redirect_uris":["http://127.0.0.1:9999/callback"]`)
	reloadedClient, err := cimdDao.GetByClientID(ctx, client.ClientID)
	require.NoError(t, err)
	require.Equal(t, "Orders MCP v2", reloadedClient.Metadata.ClientName)

	// TTL GC：只删过期行，未过期行保留。
	expired := &model.OAuthCIMDClientEntity{
		ClientID:  "https://expired.example.com/oauth/metadata.json",
		ExpiresAt: now.Add(-time.Hour),
	}
	require.NoError(t, cimdDao.Insert(ctx, expired))
	deleted, err := cimdDao.DeleteExpired(ctx, now)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	gone, err := cimdDao.GetByClientID(ctx, expired.ClientID)
	require.NoError(t, err)
	require.Nil(t, gone)
	still, err := cimdDao.GetByClientID(ctx, client.ClientID)
	require.NoError(t, err)
	require.NotNil(t, still)

	// ---- iam_oauth_trust_domain ----
	trustDao := NewOAuthTrustDomainDao()
	trust := &model.OAuthTrustDomainEntity{
		Domain: "*.example.com", Purpose: model.OAuthTrustDomainPurposeCIMD,
		Status: model.OAuthTrustDomainStatusEnable, VerifiedBy: "platform", Note: "cimd sources",
	}
	require.NoError(t, trustDao.Insert(ctx, trust))
	gotTrust, err := trustDao.GetByDomainAndPurpose(ctx, "*.example.com", model.OAuthTrustDomainPurposeCIMD)
	require.NoError(t, err)
	require.NotNil(t, gotTrust)
	require.Equal(t, "cimd sources", gotTrust.Note)

	// (domain, purpose) 部分唯一：同 domain+purpose 重复被拒；不同 purpose 允许。
	require.Error(t, trustDao.Insert(ctx, &model.OAuthTrustDomainEntity{
		Domain: "*.example.com", Purpose: model.OAuthTrustDomainPurposeCIMD,
	}))
	require.NoError(t, trustDao.Insert(ctx, &model.OAuthTrustDomainEntity{
		Domain: "*.example.com", Purpose: model.OAuthTrustDomainPurposeResource,
	}))

	// 停用 + 软删；软删后同 (domain, purpose) 可重建。
	require.NoError(t, UpdateFields(ctx, trustDao.Dao, trust.ID, &model.OAuthTrustDomainEntity{
		Status: model.OAuthTrustDomainStatusDisable,
	}, "status"))
	disabled, err := trustDao.GetByID(ctx, trust.ID)
	require.NoError(t, err)
	require.Equal(t, model.OAuthTrustDomainStatusDisable, disabled.Status)
	require.NoError(t, trustDao.Delete(ctx, trust.ID, "operator-1"))
	goneTrust, err := trustDao.GetByDomainAndPurpose(ctx, "*.example.com", model.OAuthTrustDomainPurposeCIMD)
	require.NoError(t, err)
	require.Nil(t, goneTrust)
	require.NoError(t, trustDao.Insert(ctx, &model.OAuthTrustDomainEntity{
		Domain: "*.example.com", Purpose: model.OAuthTrustDomainPurposeCIMD,
	}), "软删后同 (domain, purpose) 应可重建")

	// ---- V2：iam_oauth_cimd_policy ----
	policyDao := NewOAuthCIMDPolicyDao()
	policy := &model.OAuthCIMDPolicyEntity{
		ClientID:            "https://client.example.com/oauth/metadata.json",
		ApplicationClientID: "app-client-1",
		Status:              model.OAuthCIMDPolicyStatusEnable,
		CreatedBy:           "operator-1",
	}
	require.NoError(t, policyDao.Insert(ctx, policy))
	gotPolicy, err := policyDao.GetByClientID(ctx, policy.ClientID)
	require.NoError(t, err)
	require.NotNil(t, gotPolicy)
	require.Equal(t, "app-client-1", gotPolicy.ApplicationClientID)
	require.Equal(t, model.OAuthCIMDPolicyStatusEnable, gotPolicy.Status)

	// client_id 部分唯一：未删重复被拒。
	require.Error(t, policyDao.Insert(ctx, &model.OAuthCIMDPolicyEntity{
		ClientID: policy.ClientID, ApplicationClientID: "app-client-2",
	}))
	// 无行即拒绝：未知 URL 返回 nil 而非错误。
	missing, err := policyDao.GetByClientID(ctx, "https://unknown.example.com/metadata.json")
	require.NoError(t, err)
	require.Nil(t, missing)

	// 停用（status=disable 仍可查到，调用方按 status 判定拒绝）；软删后释放唯一键。
	require.NoError(t, UpdateFields(ctx, policyDao.Dao, policy.ID, &model.OAuthCIMDPolicyEntity{
		Status: model.OAuthCIMDPolicyStatusDisable,
	}, "status"))
	disabledPolicy, err := policyDao.GetByClientID(ctx, policy.ClientID)
	require.NoError(t, err)
	require.Equal(t, model.OAuthCIMDPolicyStatusDisable, disabledPolicy.Status)
	require.NoError(t, policyDao.Delete(ctx, policy.ID, "operator-1"))
	gonePolicy, err := policyDao.GetByClientID(ctx, policy.ClientID)
	require.NoError(t, err)
	require.Nil(t, gonePolicy)
	require.NoError(t, policyDao.Insert(ctx, &model.OAuthCIMDPolicyEntity{
		ClientID: policy.ClientID, ApplicationClientID: "app-client-1",
	}), "软删后同 client_id 应可重建")

	// WithTxDB：事务里写全局表。
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return trustDao.WithTxDB(tx).Insert(ctx, &model.OAuthTrustDomainEntity{
			Domain: "tx.example.com", Purpose: model.OAuthTrustDomainPurposeResource,
		})
	}))
	txTrust, err := trustDao.GetByDomainAndPurpose(ctx, "tx.example.com", model.OAuthTrustDomainPurposeResource)
	require.NoError(t, err)
	require.NotNil(t, txTrust)
}

func TestMCPAuthProtocolStateDAOs(t *testing.T) {
	db := newMCPAuthDAOTestDB(t)
	ctx := context.Background()
	t1ctx := dbclient.CurrentTenantContext(ctx, "tenant-a")
	t2ctx := dbclient.CurrentTenantContext(ctx, "tenant-b")
	expiresAt := time.Now().UTC().Add(time.Hour).Truncate(time.Second)

	payload := model.OAuthRequesterPayload{
		RequestedScopes:   model.ScopeList{"orders:read"},
		GrantedScopes:     model.ScopeList{"orders:read"},
		RequestedResource: model.ScopeList{"https://orders.example.com/mcp"},
		GrantedResource:   model.ScopeList{"https://orders.example.com/mcp"},
		Form: model.OAuthRequesterFormParamList{
			{Name: "code_challenge", Values: []string{"challenge-1"}},
			{Name: "code_challenge_method", Values: []string{"S256"}},
		},
		Session: model.OAuthRequesterSessionPayload{
			Subject: "person-1", PersonID: "person-1", TenantID: "tenant-a", TenantMemberID: "user-a",
		},
	}

	// ---- 授权码 ----
	authCodeDao := NewOAuthAuthCodeDao()
	codeA := &model.OAuthAuthCodeEntity{
		CodeHash: "hash-a", RequestID: "req-a", Issuer: "https://iam.example.com/oidc",
		ClientID: "client_a", ResourceID: "res-orders", PersonID: "person-1",
		TenantID: "tenant-a", Payload: payload, ExpiresAt: expiresAt,
	}
	codeB := &model.OAuthAuthCodeEntity{
		CodeHash: "hash-b", RequestID: "req-b", Issuer: "https://iam.example.com/oidc",
		ClientID: "client_a", ResourceID: "res-orders", PersonID: "person-1",
		TenantID: "tenant-b", Payload: payload, ExpiresAt: expiresAt,
	}
	require.NoError(t, authCodeDao.Insert(t1ctx, codeA))
	require.NoError(t, authCodeDao.Insert(t2ctx, codeB))
	// 未显式赋值 active：库默认 enable（读回验证）。
	gotCode, err := authCodeDao.GetByID(t1ctx, codeA.ID)
	require.NoError(t, err)
	require.Equal(t, model.OAuthAuthCodeActiveFlagEnable, gotCode.Active)
	require.Equal(t, []string{"orders:read"}, []string(gotCode.Payload.GrantedScopes))

	// 换码入口没有租户 ctx：按唯一 code_hash 显式跨租户反查。
	gotCodeA, err := authCodeDao.GetByCodeHash(ctx, "hash-a")
	require.NoError(t, err)
	require.NotNil(t, gotCodeA)
	require.Equal(t, "tenant-a", gotCodeA.TenantID)
	gotCodeB, err := authCodeDao.GetByCodeHash(ctx, "hash-b")
	require.NoError(t, err)
	require.NotNil(t, gotCodeB)
	require.Equal(t, "tenant-b", gotCodeB.TenantID)

	// 换码消费：第一次命中 enable → disable；第二次返回 false（不再命中）。
	invalidated, err := authCodeDao.InvalidateByCodeHash(ctx, "hash-a")
	require.NoError(t, err)
	require.True(t, invalidated)
	invalidated, err = authCodeDao.InvalidateByCodeHash(ctx, "hash-a")
	require.NoError(t, err)
	require.False(t, invalidated)
	reloadedCode, err := authCodeDao.GetByCodeHash(ctx, "hash-a")
	require.NoError(t, err)
	require.Equal(t, model.OAuthAuthCodeActiveFlagDisable, reloadedCode.Active)

	// 普通 Cond 查询仍受租户作用域约束（fail-closed）。
	_, err = authCodeDao.GetListByCond(ctx, &OAuthAuthCodeCond{})
	require.Error(t, err)
	require.True(t, errors.Is(err, dbclient.ErrTenantScopeMissing), "err = %v", err)
	listCodeA, err := authCodeDao.GetListByCond(t1ctx, &OAuthAuthCodeCond{})
	require.NoError(t, err)
	require.Len(t, listCodeA, 1)
	require.Equal(t, "hash-a", listCodeA[0].CodeHash)
	listCodeB, err := authCodeDao.GetListByCond(t1ctx, &OAuthAuthCodeCond{RequestID: "req-b"})
	require.NoError(t, err)
	require.Empty(t, listCodeB, "租户 A 上下文不得列出租户 B 的授权码")

	// ---- 访问令牌 ----
	accessDao := NewOAuthAccessTokenDao()
	access1 := &model.OAuthAccessTokenEntity{
		Signature: "sig-1", RequestID: "req-a", GrantID: "grant-a", Issuer: "https://iam.example.com/oidc",
		ClientID: "client_a", ResourceID: "res-orders", TenantID: "tenant-a", PersonID: "person-1", UserID: "user-a",
		Payload: payload, ExpiresAt: expiresAt,
	}
	access2 := &model.OAuthAccessTokenEntity{
		Signature: "sig-2", RequestID: "req-a", GrantID: "grant-a", Issuer: "https://iam.example.com/oidc",
		ClientID: "client_a", ResourceID: "res-orders", TenantID: "tenant-a", PersonID: "person-1", UserID: "user-a",
		Payload: payload, ExpiresAt: expiresAt,
	}
	accessB := &model.OAuthAccessTokenEntity{
		Signature: "sig-b", RequestID: "req-b", GrantID: "grant-b", Issuer: "https://iam.example.com/oidc",
		ClientID: "client_a", ResourceID: "res-orders", TenantID: "tenant-b", PersonID: "person-1", UserID: "user-b",
		Payload: payload, ExpiresAt: expiresAt,
	}
	require.NoError(t, accessDao.Insert(t1ctx, access1))
	require.NoError(t, accessDao.Insert(t1ctx, access2))
	require.NoError(t, accessDao.Insert(t2ctx, accessB))

	gotAccess, err := accessDao.GetBySignature(ctx, "sig-1")
	require.NoError(t, err)
	require.NotNil(t, gotAccess)
	require.Equal(t, "tenant-a", gotAccess.TenantID)
	require.Equal(t, []string{"orders:read"}, []string(gotAccess.Payload.GrantedScopes))

	listAccess, err := accessDao.ListByRequestID(ctx, "req-a")
	require.NoError(t, err)
	require.Len(t, listAccess, 2)
	listAccessB, err := accessDao.GetListByCond(t2ctx, &OAuthAccessTokenCond{})
	require.NoError(t, err)
	require.Len(t, listAccessB, 1)
	require.Equal(t, "sig-b", listAccessB[0].Signature)

	deletedSig, err := accessDao.DeleteBySignature(ctx, "sig-2")
	require.NoError(t, err)
	require.True(t, deletedSig)
	deletedSig, err = accessDao.DeleteBySignature(ctx, "sig-2")
	require.NoError(t, err)
	require.False(t, deletedSig)

	// 按刷新族撤销：只删 req-a 的剩余 access token，req-b 不受影响。
	deletedRows, err := accessDao.DeleteByRequestID(ctx, "req-a")
	require.NoError(t, err)
	require.EqualValues(t, 1, deletedRows)
	remainingB, err := accessDao.GetBySignature(ctx, "sig-b")
	require.NoError(t, err)
	require.NotNil(t, remainingB, "按 requestID 撤销不得影响其他族")

	// ---- 刷新令牌 ----
	refreshDao := NewOAuthRefreshTokenDao()
	refresh1 := &model.OAuthRefreshTokenEntity{
		TokenHash: "tok-1", RequestID: "req-a", GrantID: "grant-a", AccessSignature: "sig-1",
		Payload: payload, ExpiresAt: expiresAt,
	}
	refresh2 := &model.OAuthRefreshTokenEntity{
		TokenHash: "tok-2", RequestID: "req-a", GrantID: "grant-a", AccessSignature: "sig-2",
		Payload: payload, ExpiresAt: expiresAt,
	}
	refreshB := &model.OAuthRefreshTokenEntity{
		TokenHash: "tok-b", RequestID: "req-b", GrantID: "grant-b", AccessSignature: "sig-b",
		Payload: payload, ExpiresAt: expiresAt,
	}
	require.NoError(t, refreshDao.Insert(t1ctx, refresh1))
	require.NoError(t, refreshDao.Insert(t1ctx, refresh2))
	require.NoError(t, refreshDao.Insert(t2ctx, refreshB))

	gotRefresh, err := refreshDao.GetByTokenHash(ctx, "tok-1")
	require.NoError(t, err)
	require.NotNil(t, gotRefresh)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagEnable, gotRefresh.Active)
	require.Equal(t, "grant-a", gotRefresh.GrantID)

	// 单条轮换消费：active enable → disable（第一次命中，第二次不命中）。
	disabled, err := refreshDao.DisableByTokenHash(ctx, "tok-1")
	require.NoError(t, err)
	require.True(t, disabled)
	disabled, err = refreshDao.DisableByTokenHash(ctx, "tok-1")
	require.NoError(t, err)
	require.False(t, disabled)
	loadedRefresh, err := refreshDao.GetByTokenHash(ctx, "tok-1")
	require.NoError(t, err)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagDisable, loadedRefresh.Active)

	// 按 grant 撤刷新族：grant-a 下只剩 tok-2 是 enable，命中 1；grant-b 不受影响。
	disabledByGrant, err := refreshDao.DisableByGrantID(ctx, "grant-a")
	require.NoError(t, err)
	require.EqualValues(t, 1, disabledByGrant)
	listByGrant, err := refreshDao.ListByGrantID(ctx, "grant-a")
	require.NoError(t, err)
	require.Len(t, listByGrant, 2)
	for _, row := range listByGrant {
		require.Equal(t, model.OAuthRefreshTokenActiveFlagDisable, row.Active)
	}
	stillB, err := refreshDao.GetByTokenHash(ctx, "tok-b")
	require.NoError(t, err)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagEnable, stillB.Active)

	// 按 requestID 撤刷新族：重开 tok-2 后再撤，命中 1；req-b 不受影响。
	require.NoError(t, db.WithContext(t1ctx).Model(&model.OAuthRefreshTokenEntity{}).Where("token_hash = ?", "tok-2").Update("active", model.OAuthRefreshTokenActiveFlagEnable).Error)
	disabledByRequest, err := refreshDao.DisableByRequestID(ctx, "req-a")
	require.NoError(t, err)
	require.EqualValues(t, 1, disabledByRequest)
	listByRequest, err := refreshDao.ListByRequestID(ctx, "req-a")
	require.NoError(t, err)
	require.Len(t, listByRequest, 2)
	stillB, err = refreshDao.GetByTokenHash(ctx, "tok-b")
	require.NoError(t, err)
	require.Equal(t, model.OAuthRefreshTokenActiveFlagEnable, stillB.Active)

	// iam_oauth_refresh_token 的 V1 DDL 没有 tenant_id：它是全局表（tenantScopeSkipTables），
	// 普通 Cond 查询不依赖租户作用域、也不被 tenant ctx 过滤；租户归属经 grant_id 回查 grant。
	allRefresh, err := refreshDao.GetListByCond(ctx, &OAuthRefreshTokenCond{})
	require.NoError(t, err)
	require.Len(t, allRefresh, 3)
	listRefreshByGrantB, err := refreshDao.GetListByCond(t1ctx, &OAuthRefreshTokenCond{GrantID: "grant-b"})
	require.NoError(t, err)
	require.Len(t, listRefreshByGrantB, 1)
	require.Equal(t, "tok-b", listRefreshByGrantB[0].TokenHash)

	// 物理删除（DeleteRefreshTokenSession 语义）：表无 deleted_at，行真正消失。
	removed, err := refreshDao.DeleteByTokenHash(ctx, "tok-1")
	require.NoError(t, err)
	require.True(t, removed)
	goneRefresh, err := refreshDao.GetByTokenHash(ctx, "tok-1")
	require.NoError(t, err)
	require.Nil(t, goneRefresh)
}
