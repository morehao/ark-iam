package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// MCP 用户委托授权（V1 数据模型 DDL + V2 单 issuer 增量）的 SQLite 结构验收：
// 列清单严格对齐 DDL 附录（多列 / 少列都会失败，防字段漂移），并校验关键列的
// NOT NULL / 默认值、索引目录（名字、列序、唯一性、partial 谓词）与唯一键行为。

func TestMCPAuthTablesSchema(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)
	// AutoMigrateAll 必须可重跑（IF NOT EXISTS 幂等）。
	require.NoError(t, AutoMigrateAll(db))

	wantCols := map[string][]string{
		TableNameAPIResourceScope: {
			"id", "created_at", "updated_at", "deleted_at",
			"tenant_id", "resource_id", "code", "name", "description", "status",
			"created_by", "updated_by", "deleted_by",
		},
		TableNameTenantAPIResource: {
			"id", "created_at", "updated_at", "deleted_at",
			"tenant_id", "resource_id", "status", "subscribed_by",
			"created_by", "updated_by", "deleted_by",
		},
		TableNameOAuthGrant: {
			"id", "created_at", "updated_at", "deleted_at",
			"issuer", "client_id", "client_kind", "person_id", "tenant_id", "tenant_member_id",
			"resource_id", "scopes", "status", "version", "granted_at", "last_granted_at",
			"revoked_at", "revoked_by", "last_used_at", "created_by", "updated_by", "deleted_by",
		},
		TableNameOAuthGrantRequest: {
			"id", "grant_id", "request_id", "tenant_id", "created_at",
		},
		TableNameOAuthCIMDClient: {
			"id", "client_id", "metadata", "source_host", "expires_at", "last_success_at", "created_at", "updated_at",
		},
		TableNameOAuthTrustDomain: {
			"id", "created_at", "updated_at", "deleted_at",
			"domain", "purpose", "status", "verified_by", "note",
			"created_by", "updated_by", "deleted_by",
		},
		TableNameOAuthCIMDPolicy: {
			"id", "created_at", "updated_at", "deleted_at",
			"client_id", "application_client_id", "status",
			"created_by", "updated_by", "deleted_by",
		},
		TableNameOAuthAuthCode: {
			"id", "code_hash", "request_id", "issuer", "client_id", "resource_id",
			"person_id", "tenant_id", "payload", "active", "expires_at", "created_at",
		},
		TableNameOAuthAccessToken: {
			"id", "signature", "request_id", "grant_id", "issuer", "client_id", "resource_id",
			"tenant_id", "person_id", "user_id", "payload", "expires_at", "created_at",
		},
		TableNameOAuthRefreshToken: {
			"id", "token_hash", "request_id", "grant_id", "access_signature",
			"active", "grace_deadline", "payload", "expires_at", "created_at", "updated_at",
		},
		TableNameAPIResource: {
			"id", "created_at", "updated_at", "deleted_at",
			"app_id", "audience", "name", "status",
			"resource_kind", "owner_tenant_id", "description", "logo_url", "terms_url", "privacy_url",
			"verification_status", "verified_at", "verified_by",
			"created_by", "updated_by", "deleted_by",
		},
	}
	for table, want := range wantCols {
		got := sqliteColumnsOf(t, db, table)
		if len(got) != len(want) {
			t.Errorf("%s 列数 = %d, want %d（多/少列即 drift，got=%v）", table, len(got), len(want), got)
		}
		for _, name := range want {
			if _, ok := got[name]; !ok {
				t.Errorf("%s 缺列 %s", table, name)
			}
		}
	}

	// 新增表不得引入 deleted_at 以外的时间戳/软删偏差：无软删表不得意外出现 deleted_at。
	for _, table := range []string{TableNameOAuthGrantRequest, TableNameOAuthCIMDClient, TableNameOAuthAuthCode, TableNameOAuthAccessToken} {
		if _, ok := sqliteColumnsOf(t, db, table)["deleted_at"]; ok {
			t.Errorf("%s 不得有 deleted_at 列（DDL 无软删）", table)
		}
	}
	if _, ok := sqliteColumnsOf(t, db, TableNameOAuthRefreshToken)["deleted_at"]; ok {
		t.Error("iam_oauth_refresh_token 不得有 deleted_at 列（DDL 用 active flag 表达失效）")
	}

	// 关键列约束（NOT NULL / 默认值）与 DDL 一致。
	grant := sqliteColumnsOf(t, db, TableNameOAuthGrant)
	for _, col := range []string{"resource_id", "scopes", "status", "version"} {
		if !grant[col].notNull {
			t.Errorf("iam_oauth_grant.%s 必须 NOT NULL", col)
		}
	}
	if strings.Trim(grant["status"].dflt.String, `'"`) != "active" {
		t.Errorf("iam_oauth_grant.status 默认值 = %q, want active", grant["status"].dflt.String)
	}
	if strings.Trim(grant["version"].dflt.String, `'"`) != "1" {
		t.Errorf("iam_oauth_grant.version 默认值 = %q, want 1", grant["version"].dflt.String)
	}
	if !strings.Contains(grant["scopes"].dflt.String, "[]") {
		t.Errorf("iam_oauth_grant.scopes 默认值 = %q, want '[]'", grant["scopes"].dflt.String)
	}
	if grant["revoked_at"].notNull {
		t.Error("iam_oauth_grant.revoked_at 必须可空")
	}
	if !grant["revoked_by"].notNull {
		t.Errorf("iam_oauth_grant.revoked_at 可空 / revoked_by 非空: revoked_at=%+v revoked_by=%+v", grant["revoked_at"], grant["revoked_by"])
	}
	if strings.Trim(grant["revoked_by"].dflt.String, `'"`) != "" {
		t.Errorf("iam_oauth_grant.revoked_by 默认值 = %q, want ''", grant["revoked_by"].dflt.String)
	}

	resource := sqliteColumnsOf(t, db, TableNameAPIResource)
	if strings.Trim(resource["resource_kind"].dflt.String, `'"`) != "api" {
		t.Errorf("iam_api_resource.resource_kind 默认值 = %q, want api", resource["resource_kind"].dflt.String)
	}
	if strings.Trim(resource["verification_status"].dflt.String, `'"`) != "pending" {
		t.Errorf("iam_api_resource.verification_status 默认值 = %q, want pending", resource["verification_status"].dflt.String)
	}
	if resource["verified_at"].notNull {
		t.Error("iam_api_resource.verified_at 必须可空")
	}

	client := sqliteColumnsOf(t, db, TableNameApplicationClient)
	if c, ok := client["allow_resource_authorization"]; !ok {
		t.Error("iam_application_client 缺少 allow_resource_authorization 列")
	} else if !c.notNull || strings.Trim(c.dflt.String, `'"`) != "disable" {
		t.Errorf("allow_resource_authorization 必须 NOT NULL DEFAULT 'disable', got %+v", c)
	}

	authCode := sqliteColumnsOf(t, db, TableNameOAuthAuthCode)
	if strings.Trim(authCode["active"].dflt.String, `'"`) != "enable" {
		t.Errorf("iam_oauth_auth_code.active 默认值 = %q, want enable", authCode["active"].dflt.String)
	}
	refreshToken := sqliteColumnsOf(t, db, TableNameOAuthRefreshToken)
	if strings.Trim(refreshToken["active"].dflt.String, `'"`) != "enable" {
		t.Errorf("iam_oauth_refresh_token.active 默认值 = %q, want enable", refreshToken["active"].dflt.String)
	}
	if refreshToken["grace_deadline"].notNull {
		t.Error("iam_oauth_refresh_token.grace_deadline 必须可空")
	}
	cimd := sqliteColumnsOf(t, db, TableNameOAuthCIMDClient)
	if strings.Trim(cimd["metadata"].dflt.String, `'"`) != "{}" {
		t.Errorf("iam_oauth_cimd_client.metadata 默认值 = %q, want '{}'", cimd["metadata"].dflt.String)
	}
	policy := sqliteColumnsOf(t, db, TableNameOAuthCIMDPolicy)
	if strings.Trim(policy["status"].dflt.String, `'"`) != "enable" {
		t.Errorf("iam_oauth_cimd_policy.status 默认值 = %q, want enable", policy["status"].dflt.String)
	}
	audit := sqliteColumnsOf(t, db, TableNameAuditLog)
	if _, ok := audit["client_id_hash"]; !ok {
		t.Error("iam_audit_log 缺少 client_id_hash 列（技术方案 §审计留痕：承载 CIMD 长 client_id 的 sha256）")
	}
}

// TestMCPAuthDBDefaults 用原始 INSERT 验证库级默认值（不经过 GORM 的零值省略逻辑）。
func TestMCPAuthDBDefaults(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)

	require.NoError(t, db.Exec(`INSERT INTO iam_api_resource (id, audience, name) VALUES ('res-default', 'https://defaults.example/mcp', 'defaults')`).Error)
	var resource struct {
		Kind          string
		Verification  string
		OwnerTenantID string
		Description   string
	}
	require.NoError(t, db.Raw(`SELECT resource_kind AS kind, verification_status AS verification,
		owner_tenant_id AS owner_tenant_id, description AS description FROM iam_api_resource WHERE id = 'res-default'`).Scan(&resource).Error)
	if resource.Kind != "api" || resource.Verification != "pending" || resource.OwnerTenantID != "" || resource.Description != "" {
		t.Errorf("iam_api_resource 默认值 = %+v", resource)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_application_client (id, code, issuer) VALUES ('cli-default', 'default_client', 'https://iam.example.com/oidc')`).Error)
	var allow string
	require.NoError(t, db.Raw(`SELECT allow_resource_authorization FROM iam_application_client WHERE id = 'cli-default'`).Scan(&allow).Error)
	if allow != "disable" {
		t.Errorf("allow_resource_authorization 默认值 = %q, want disable", allow)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_api_resource_scope (id, resource_id, code) VALUES ('sc-default', 'res-default', 'orders:read')`).Error)
	var scopeStatus string
	require.NoError(t, db.Raw(`SELECT status FROM iam_api_resource_scope WHERE id = 'sc-default'`).Scan(&scopeStatus).Error)
	if scopeStatus != "enable" {
		t.Errorf("iam_api_resource_scope.status 默认值 = %q, want enable", scopeStatus)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_tenant_api_resource (id, resource_id) VALUES ('sub-default', 'res-default')`).Error)
	var subStatus string
	require.NoError(t, db.Raw(`SELECT status FROM iam_tenant_api_resource WHERE id = 'sub-default'`).Scan(&subStatus).Error)
	if subStatus != "enable" {
		t.Errorf("iam_tenant_api_resource.status 默认值 = %q, want enable", subStatus)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_oauth_grant (id, resource_id) VALUES ('grant-default', 'res-default')`).Error)
	var grant struct {
		Status    string
		Version   int
		Scopes    string
		RevokedBy string
	}
	require.NoError(t, db.Raw(`SELECT status, version, scopes, revoked_by FROM iam_oauth_grant WHERE id = 'grant-default'`).Scan(&grant).Error)
	if grant.Status != "active" || grant.Version != 1 || grant.Scopes != "[]" || grant.RevokedBy != "" {
		t.Errorf("iam_oauth_grant 默认值 = %+v", grant)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_oauth_trust_domain (id, domain) VALUES ('trust-default', '*.example.com')`).Error)
	var trust struct {
		Purpose string
		Status  string
	}
	require.NoError(t, db.Raw(`SELECT purpose, status FROM iam_oauth_trust_domain WHERE id = 'trust-default'`).Scan(&trust).Error)
	if trust.Purpose != "" || trust.Status != "enable" {
		t.Errorf("iam_oauth_trust_domain 默认值 = %+v", trust)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_oauth_cimd_policy (id, client_id) VALUES ('policy-default', 'https://client.example/mcp.json')`).Error)
	var policyStatus string
	require.NoError(t, db.Raw(`SELECT status FROM iam_oauth_cimd_policy WHERE id = 'policy-default'`).Scan(&policyStatus).Error)
	if policyStatus != "enable" {
		t.Errorf("iam_oauth_cimd_policy.status 默认值 = %q, want enable", policyStatus)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_oauth_cimd_client (id, client_id, expires_at) VALUES ('cimd-default', 'https://client.example/mcp.json', '2099-01-01 00:00:00+00:00')`).Error)
	var metadata string
	require.NoError(t, db.Raw(`SELECT metadata FROM iam_oauth_cimd_client WHERE id = 'cimd-default'`).Scan(&metadata).Error)
	if metadata != "{}" {
		t.Errorf("iam_oauth_cimd_client.metadata 默认值 = %q, want {}", metadata)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_oauth_auth_code (id, code_hash, request_id, expires_at) VALUES ('code-default', 'hash-default', 'req-default', '2099-01-01 00:00:00+00:00')`).Error)
	var code struct {
		Active  string
		Payload string
	}
	require.NoError(t, db.Raw(`SELECT active, payload FROM iam_oauth_auth_code WHERE id = 'code-default'`).Scan(&code).Error)
	if code.Active != "enable" || code.Payload != "{}" {
		t.Errorf("iam_oauth_auth_code 默认值 = %+v", code)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_oauth_access_token (id, signature, request_id, expires_at) VALUES ('at-default', 'sig-default', 'req-default', '2099-01-01 00:00:00+00:00')`).Error)
	var access struct {
		Payload string
	}
	require.NoError(t, db.Raw(`SELECT payload FROM iam_oauth_access_token WHERE id = 'at-default'`).Scan(&access).Error)
	if access.Payload != "{}" {
		t.Errorf("iam_oauth_access_token.payload 默认值 = %q, want {}", access.Payload)
	}

	require.NoError(t, db.Exec(`INSERT INTO iam_oauth_refresh_token (id, token_hash, request_id, expires_at) VALUES ('rt-default', 'th-default', 'req-default', '2099-01-01 00:00:00+00:00')`).Error)
	var refresh struct {
		Active  string
		Payload string
	}
	require.NoError(t, db.Raw(`SELECT active, payload FROM iam_oauth_refresh_token WHERE id = 'rt-default'`).Scan(&refresh).Error)
	if refresh.Active != "enable" || refresh.Payload != "{}" {
		t.Errorf("iam_oauth_refresh_token 默认值 = %+v", refresh)
	}
}

// TestMCPAuthIndexesSQLiteCatalog 索引目录断言：名字、列序、唯一性、partial 谓词逐条对齐
// V1 §6 索引总表与 V2 新增的 iam_uk_oauth_cimd_policy。
func TestMCPAuthIndexesSQLiteCatalog(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)
	require.NoError(t, AutoMigrateAll(db))

	type wantIndex struct {
		table     string
		name      string
		columns   []string
		unique    bool
		partial   bool
		predicate []string
	}
	partialDeleted := []string{"deleted_at is null"}
	cases := []wantIndex{
		// iam_api_resource 新索引
		{TableNameAPIResource, "iam_idx_api_resource_kind", []string{"resource_kind", "status"}, false, true, partialDeleted},
		{TableNameAPIResource, "iam_idx_api_resource_owner_tenant", []string{"owner_tenant_id", "status"}, false, true, partialDeleted},
		// 资源 scope
		{TableNameAPIResourceScope, "iam_uk_api_resource_scope", []string{"resource_id", "code"}, true, true, partialDeleted},
		{TableNameAPIResourceScope, "iam_idx_api_resource_scope_resource", []string{"resource_id", "status"}, false, true, partialDeleted},
		// 租户订阅
		{TableNameTenantAPIResource, "iam_uk_tenant_api_resource", []string{"tenant_id", "resource_id"}, true, true, partialDeleted},
		{TableNameTenantAPIResource, "iam_idx_tenant_api_resource_tenant", []string{"tenant_id", "status"}, false, true, partialDeleted},
		// 授权记录
		{TableNameOAuthGrant, "iam_uk_oauth_grant", []string{"issuer", "tenant_id", "person_id", "client_kind", "client_id", "resource_id"}, true, true, partialDeleted},
		{TableNameOAuthGrant, "iam_idx_oauth_grant_tenant", []string{"tenant_id", "status", "last_granted_at"}, false, false, nil},
		{TableNameOAuthGrant, "iam_idx_oauth_grant_person", []string{"person_id", "tenant_id"}, false, false, nil},
		{TableNameOAuthGrant, "iam_idx_oauth_grant_resource", []string{"resource_id", "status"}, false, false, nil},
		{TableNameOAuthGrant, "iam_idx_oauth_grant_client", []string{"client_id"}, false, false, nil},
		// 授权 ↔ requestID
		{TableNameOAuthGrantRequest, "iam_uk_oauth_grant_request", []string{"request_id"}, true, false, nil},
		{TableNameOAuthGrantRequest, "iam_idx_oauth_grant_request_grant", []string{"grant_id"}, false, false, nil},
		// CIMD 客户端缓存 / 信任域
		{TableNameOAuthCIMDClient, "iam_uk_oauth_cimd_client_client_id", []string{"client_id"}, true, false, nil},
		{TableNameOAuthCIMDClient, "iam_idx_oauth_cimd_client_expires", []string{"expires_at"}, false, false, nil},
		{TableNameOAuthTrustDomain, "iam_uk_oauth_trust_domain", []string{"domain", "purpose"}, true, true, partialDeleted},
		// V2：CIMD 旧 OIDC 策略绑定
		{TableNameOAuthCIMDPolicy, "iam_uk_oauth_cimd_policy", []string{"client_id"}, true, true, partialDeleted},
		// 协议状态：授权码
		{TableNameOAuthAuthCode, "iam_uk_oauth_auth_code", []string{"code_hash"}, true, false, nil},
		{TableNameOAuthAuthCode, "iam_idx_oauth_auth_code_request", []string{"request_id"}, false, false, nil},
		{TableNameOAuthAuthCode, "iam_idx_oauth_auth_code_expires", []string{"expires_at"}, false, false, nil},
		// 协议状态：访问令牌
		{TableNameOAuthAccessToken, "iam_uk_oauth_access_token", []string{"signature"}, true, false, nil},
		{TableNameOAuthAccessToken, "iam_idx_oauth_access_token_request", []string{"request_id"}, false, false, nil},
		{TableNameOAuthAccessToken, "iam_idx_oauth_access_token_expires", []string{"expires_at"}, false, false, nil},
		// 协议状态：刷新令牌
		{TableNameOAuthRefreshToken, "iam_uk_oauth_refresh_token", []string{"token_hash"}, true, false, nil},
		{TableNameOAuthRefreshToken, "iam_idx_oauth_refresh_token_request", []string{"request_id"}, false, false, nil},
		{TableNameOAuthRefreshToken, "iam_idx_oauth_refresh_token_grant", []string{"grant_id"}, false, false, nil},
		{TableNameOAuthRefreshToken, "iam_idx_oauth_refresh_token_expires", []string{"expires_at"}, false, false, nil},
	}

	probes := map[string]sqliteIndexProbe{}
	for _, c := range cases {
		for name, p := range sqliteIndexProbes(t, db, c.table) {
			probes[name] = p
		}
	}

	for _, want := range cases {
		got, ok := probes[want.name]
		if !ok {
			t.Errorf("索引 %s 不在 SQLite 目录里", want.name)
			continue
		}
		if got.unique != want.unique {
			t.Errorf("%s unique = %v, want %v（sql: %s）", want.name, got.unique, want.unique, got.sql)
		}
		if got.partial != want.partial {
			t.Errorf("%s partial = %v, want %v（sql: %s）", want.name, got.partial, want.partial, got.sql)
		}
		if strings.Join(got.columns, ",") != strings.Join(want.columns, ",") {
			t.Errorf("%s 列序 = %v, want %v", want.name, got.columns, want.columns)
		}
		lower := strings.ToLower(got.sql)
		for _, p := range want.predicate {
			if !strings.Contains(lower, p) {
				t.Errorf("%s 部分谓词缺 %q（sql: %s）", want.name, p, got.sql)
			}
		}
		if !want.partial && strings.Contains(lower, "where") {
			t.Errorf("%s 必须是全表索引，不得带 WHERE（sql: %s）", want.name, got.sql)
		}
	}
}

// TestMCPAuthUniqueKeysBehavior 唯一键行为：部分唯一索引只在未删行生效；全表唯一含软删/跨租户。
func TestMCPAuthUniqueKeysBehavior(t *testing.T) {
	db := newServiceAccountIndexProbeDB(t)

	// ---- 资源 scope：(resource_id, code) 部分唯一 ----
	scope := &APIResourceScopeEntity{TenantID: "t1", ResourceID: "res1", Code: "orders:read", Status: APIResourceScopeStatusEnable}
	require.NoError(t, db.Create(scope).Error)
	require.Error(t, db.Create(&APIResourceScopeEntity{TenantID: "t1", ResourceID: "res1", Code: "orders:read", Status: APIResourceScopeStatusEnable}).Error,
		"同 (resource_id, code) 未删行必须被部分唯一索引拒绝")
	require.NoError(t, db.Create(&APIResourceScopeEntity{TenantID: "t1", ResourceID: "res1", Code: "orders:write", Status: APIResourceScopeStatusEnable}).Error)
	require.NoError(t, db.Delete(&APIResourceScopeEntity{}, "id = ?", scope.ID).Error)
	require.NoError(t, db.Create(&APIResourceScopeEntity{TenantID: "t1", ResourceID: "res1", Code: "orders:read", Status: APIResourceScopeStatusEnable}).Error,
		"软删后同 (resource_id, code) 应可重建（部分唯一索引）")

	// ---- 租户订阅：(tenant_id, resource_id) 部分唯一 ----
	sub := &TenantAPIResourceEntity{TenantID: "t1", ResourceID: "res1", Status: TenantAPIResourceStatusEnable}
	require.NoError(t, db.Create(sub).Error)
	require.Error(t, db.Create(&TenantAPIResourceEntity{TenantID: "t1", ResourceID: "res1", Status: TenantAPIResourceStatusEnable}).Error)
	require.NoError(t, db.Create(&TenantAPIResourceEntity{TenantID: "t2", ResourceID: "res1", Status: TenantAPIResourceStatusEnable}).Error,
		"不同租户可订阅同一资源")
	require.NoError(t, db.Delete(&TenantAPIResourceEntity{}, "id = ?", sub.ID).Error)
	require.NoError(t, db.Create(&TenantAPIResourceEntity{TenantID: "t1", ResourceID: "res1", Status: TenantAPIResourceStatusEnable}).Error,
		"软删后同租户可重新订阅")

	// ---- 授权记录：六列部分唯一，跨租户 / 跨 issuer 各为独立行 ----
	newGrant := func(issuer, tenantID, personID string, kind OAuthClientKind, clientID, resourceID string) *OAuthGrantEntity {
		return &OAuthGrantEntity{
			Issuer: issuer, TenantID: tenantID, PersonID: personID,
			ClientKind: kind, ClientID: clientID, ResourceID: resourceID,
			Scopes: ScopeList{"orders:read"}, Status: OAuthGrantStatusActive, Version: 1,
		}
	}
	g1 := newGrant("https://issuer-a", "t1", "person-1", OAuthClientKindRegistered, "client_a", "res1")
	require.NoError(t, db.Create(g1).Error)
	require.Error(t, db.Create(newGrant("https://issuer-a", "t1", "person-1", OAuthClientKindRegistered, "client_a", "res1")).Error,
		"同 (issuer, tenant, person, client_kind, client, resource) 必须被拒绝")
	require.NoError(t, db.Create(newGrant("https://issuer-a", "t2", "person-1", OAuthClientKindRegistered, "client_a", "res1")).Error,
		"同 person、同资源、同客户端在不同租户 = 两份授权")
	require.NoError(t, db.Create(newGrant("https://issuer-b", "t1", "person-1", OAuthClientKindRegistered, "client_a", "res1")).Error,
		"不同 issuer 可各有一份授权")
	require.NoError(t, db.Create(newGrant("https://issuer-a", "t1", "person-1", OAuthClientKindCIMD, "https://client.example/mcp.json", "res1")).Error,
		"client_kind / client_id 是唯一键组成部分")
	require.NoError(t, db.Create(newGrant("https://issuer-a", "t1", "person-1", OAuthClientKindRegistered, "client_a", "res2")).Error,
		"不同资源可各有一份授权")
	require.NoError(t, db.Delete(&OAuthGrantEntity{}, "id = ?", g1.ID).Error)
	resurrected := newGrant("https://issuer-a", "t1", "person-1", OAuthClientKindRegistered, "client_a", "res1")
	require.NoError(t, db.Create(resurrected).Error, "软删后同唯一键应可重建（部分唯一索引）")
	if resurrected.ID == g1.ID {
		t.Error("重建行应生成新 ID")
	}

	// ---- 平台信任域：(domain, purpose) 部分唯一，软删后释放 ----
	trust := &OAuthTrustDomainEntity{Domain: "*.example.com", Purpose: OAuthTrustDomainPurposeCIMD, Status: OAuthTrustDomainStatusEnable}
	require.NoError(t, db.Create(trust).Error)
	require.Error(t, db.Create(&OAuthTrustDomainEntity{Domain: "*.example.com", Purpose: OAuthTrustDomainPurposeCIMD, Status: OAuthTrustDomainStatusEnable}).Error)
	require.NoError(t, db.Create(&OAuthTrustDomainEntity{Domain: "*.example.com", Purpose: OAuthTrustDomainPurposeResource, Status: OAuthTrustDomainStatusEnable}).Error,
		"同 domain 不同 purpose 允许")
	require.NoError(t, db.Delete(&OAuthTrustDomainEntity{}, "id = ?", trust.ID).Error)
	require.NoError(t, db.Create(&OAuthTrustDomainEntity{Domain: "*.example.com", Purpose: OAuthTrustDomainPurposeCIMD, Status: OAuthTrustDomainStatusEnable}).Error)

	// ---- V2 CIMD 旧 OIDC 策略绑定：client_id 部分唯一 ----
	policy := &OAuthCIMDPolicyEntity{ClientID: "https://client.example/mcp.json", ApplicationClientID: "cli-1", Status: OAuthCIMDPolicyStatusEnable}
	require.NoError(t, db.Create(policy).Error)
	require.Error(t, db.Create(&OAuthCIMDPolicyEntity{ClientID: "https://client.example/mcp.json", ApplicationClientID: "cli-1", Status: OAuthCIMDPolicyStatusEnable}).Error)
	require.NoError(t, db.Delete(&OAuthCIMDPolicyEntity{}, "id = ?", policy.ID).Error)
	require.NoError(t, db.Create(&OAuthCIMDPolicyEntity{ClientID: "https://client.example/mcp.json", ApplicationClientID: "cli-1", Status: OAuthCIMDPolicyStatusEnable}).Error)

	// ---- 全表唯一（无软删列）：request_id / code_hash / signature / token_hash / client_id ----
	require.NoError(t, db.Create(&OAuthGrantRequestEntity{GrantID: "g-1", RequestID: "req-unique-1", TenantID: "t1"}).Error)
	require.Error(t, db.Create(&OAuthGrantRequestEntity{GrantID: "g-2", RequestID: "req-unique-1", TenantID: "t2"}).Error,
		"request_id 全表唯一（跨租户也不得重复）")

	expiresAt := time.Now().Add(time.Hour)
	require.NoError(t, db.Create(&OAuthAuthCodeEntity{CodeHash: "hash-1", RequestID: "req-1", ExpiresAt: expiresAt}).Error)
	require.Error(t, db.Create(&OAuthAuthCodeEntity{CodeHash: "hash-1", RequestID: "req-2", ExpiresAt: expiresAt}).Error)

	require.NoError(t, db.Create(&OAuthAccessTokenEntity{Signature: "sig-1", RequestID: "req-1", ExpiresAt: expiresAt}).Error)
	require.Error(t, db.Create(&OAuthAccessTokenEntity{Signature: "sig-1", RequestID: "req-2", ExpiresAt: expiresAt}).Error)

	require.NoError(t, db.Create(&OAuthRefreshTokenEntity{TokenHash: "tok-1", RequestID: "req-1", ExpiresAt: expiresAt}).Error)
	require.Error(t, db.Create(&OAuthRefreshTokenEntity{TokenHash: "tok-1", RequestID: "req-2", ExpiresAt: expiresAt}).Error)

	require.NoError(t, db.Create(&OAuthCIMDClientEntity{ClientID: "https://cimd.example/mcp.json", ExpiresAt: expiresAt}).Error)
	require.Error(t, db.Create(&OAuthCIMDClientEntity{ClientID: "https://cimd.example/mcp.json", ExpiresAt: expiresAt}).Error)
}

func TestMCPAuthAllEntitiesRegistered(t *testing.T) {
	present := map[string]bool{}
	for _, e := range AllEntities() {
		present[e.(interface{ TableName() string }).TableName()] = true
	}
	for _, table := range []string{
		TableNameAPIResource, TableNameAPIResourceScope, TableNameTenantAPIResource,
		TableNameOAuthGrant, TableNameOAuthGrantRequest, TableNameOAuthCIMDClient,
		TableNameOAuthTrustDomain, TableNameOAuthCIMDPolicy, TableNameOAuthAuthCode,
		TableNameOAuthAccessToken, TableNameOAuthRefreshToken,
	} {
		if !present[table] {
			t.Errorf("AllEntities() 缺少表 %s", table)
		}
	}
}
