package model

import (
	"reflect"
	"strings"
	"testing"
)

// hardenedSingleColumnTypes 汇总 model 层「每字段一个具名类型」的字典枚举与 JSON 载具类型
// （语义型枚举 + 字段级开关型枚举 + JSON 载具类型）。
//
// 类型按所属实体分散声明在各自的 model 文件（person.go/user.go/domain.go/application.go/
// application_client.go/connector.go/menu.go/user_identity.go/jsontypes.go），**刻意互不共用**：
// 跨字段误赋值必须编译不过，取值词汇统一为 active/suspended、normal/must_change、owner/normal、
// unverified/verified 与 enable/disable。本文件是这些不变式的唯一集中校验点。
func hardenedSingleColumnTypes() []reflect.Type {
	return []reflect.Type{
		reflect.TypeOf(PersonStatus("")),
		reflect.TypeOf(UserStatus("")),
		reflect.TypeOf(PasswordStatus("")),
		reflect.TypeOf(OwnerType("")),
		reflect.TypeOf(DomainStatus("")),
		reflect.TypeOf(DomainRole("")),
		reflect.TypeOf(DomainCertStatus("")),
		reflect.TypeOf(DomainOwnershipScope("")),
		reflect.TypeOf(DomainOwnershipFrozen("")),
		reflect.TypeOf(EmailVerificationState("")),
		reflect.TypeOf(AppPersonCreateTenantPolicy("")),
		reflect.TypeOf(AppJoinByInvitePolicy("")),
		reflect.TypeOf(AppUsernamePasswordLoginPolicy("")),
		reflect.TypeOf(AppEmailPasswordLoginPolicy("")),
		reflect.TypeOf(AppPhonePasswordLoginPolicy("")),
		reflect.TypeOf(TenantUsernamePasswordLoginPolicy("")),
		reflect.TypeOf(TenantEmailPasswordLoginPolicy("")),
		reflect.TypeOf(TenantPhonePasswordLoginPolicy("")),
		reflect.TypeOf(AppOwnerType("")),
		reflect.TypeOf(ClientPKCEPolicy("")),
		reflect.TypeOf(ClientAuthTimeClaimPolicy("")),
		reflect.TypeOf(ConnectorAutoCreateUserFlag("")),
		reflect.TypeOf(ConnectorSyncProfileFlag("")),
		reflect.TypeOf(ConnectorTokenStorageFlag("")),
		reflect.TypeOf(MenuHiddenFlag("")),
		reflect.TypeOf(MenuExternalLinkFlag("")),
		reflect.TypeOf(MenuKeepAliveFlag("")),
		reflect.TypeOf(ServiceAccountCredentialType("")),
		reflect.TypeOf(ServiceAccountKeyAlgorithm("")),
		reflect.TypeOf(APIResourceStatus("")),
		// MCP 用户委托授权新增的具名枚举（字段级开关 / 状态 / 语义枚举）。
		reflect.TypeOf(APIResourceKind("")),
		reflect.TypeOf(APIResourceVerificationStatus("")),
		reflect.TypeOf(APIResourceScopeStatus("")),
		reflect.TypeOf(TenantAPIResourceStatus("")),
		reflect.TypeOf(OAuthClientKind("")),
		reflect.TypeOf(OAuthGrantStatus("")),
		reflect.TypeOf(OAuthGrantRevokedBy("")),
		reflect.TypeOf(OAuthTrustDomainPurpose("")),
		reflect.TypeOf(OAuthTrustDomainStatus("")),
		reflect.TypeOf(OAuthCIMDPolicyStatus("")),
		reflect.TypeOf(OAuthAuthCodeActiveFlag("")),
		reflect.TypeOf(OAuthRefreshTokenActiveFlag("")),
		reflect.TypeOf(ClientResourceAuthorizationPolicy("")),
		reflect.TypeOf(RedirectURIList(nil)),
		reflect.TypeOf(PostLogoutRedirectURIList(nil)),
		reflect.TypeOf(AllowedOriginList(nil)),
		reflect.TypeOf(DefaultScopeList(nil)),
		reflect.TypeOf(ScopeList(nil)),
		reflect.TypeOf(AuthMethodList(nil)),
		reflect.TypeOf(ConnectorScopeList(nil)),
		reflect.TypeOf(ResponseTypeList(nil)),
		reflect.TypeOf(GrantTypeList(nil)),
		reflect.TypeOf(RoleTemplateItemList(nil)),
	}
}

// sharedColumnCarriers 是设计**明确要求跨列复用**的载具类型：
// V1 设计规定 iam_oauth_grant.scopes 复用既有 ScopeList（不另造同义类型），
// 因此它与 iam_refresh_token.scopes 共用同一载具是预期行为，不触发「一列一类型」守卫。
var sharedColumnCarriers = map[reflect.Type]string{
	reflect.TypeOf(ScopeList(nil)): "V1 设计：iam_oauth_grant.scopes 复用 ScopeList",
}

// 枚举/载具类型必须与 DB 列一一对应：同一具名类型被两个不同列引用即失败（AC-10）。
func TestHardenedTypesAreColumnExclusive(t *testing.T) {
	registered := make(map[reflect.Type]struct{})
	for _, typ := range hardenedSingleColumnTypes() {
		registered[typ] = struct{}{}
	}

	usedBy := make(map[reflect.Type][]string)
	for _, entity := range AllEntities() {
		entityType := reflect.TypeOf(entity)
		if entityType.Kind() == reflect.Ptr {
			entityType = entityType.Elem()
		}
		tableName := tableNameOf(entity)
		for i := 0; i < entityType.NumField(); i++ {
			field := entityType.Field(i)
			column := gormTagValue(field.Tag.Get("gorm"), "column")
			if column == "" {
				continue
			}
			fieldType := field.Type
			if fieldType.Kind() == reflect.Ptr {
				fieldType = fieldType.Elem()
			}
			if _, ok := registered[fieldType]; !ok {
				continue
			}
			usedBy[fieldType] = append(usedBy[fieldType], tableName+"."+column)
		}
	}

	for typ, columns := range usedBy {
		if _, allowed := sharedColumnCarriers[typ]; allowed {
			continue
		}
		if len(columns) > 1 {
			t.Fatalf("%s 被多个列引用：%s", typ, strings.Join(columns, ", "))
		}
	}
}

func TestHardenedTypeKindsAreStringOrSlice(t *testing.T) {
	for _, typ := range hardenedSingleColumnTypes() {
		switch typ.Kind() {
		case reflect.String, reflect.Slice:
		default:
			t.Fatalf("%s 期望 string 或 slice，实际 %s", typ, typ.Kind())
		}
	}
}

func TestFieldFlagConstantsUseEnableDisable(t *testing.T) {
	pairs := map[string][2]string{
		"AppPersonCreateTenantPolicy": {string(AppPersonCreateTenantPolicyEnable), string(AppPersonCreateTenantPolicyDisable)},
		"AppJoinByInvitePolicy":       {string(AppJoinByInvitePolicyEnable), string(AppJoinByInvitePolicyDisable)},
		"AppUsernamePasswordLoginPolicy": {
			string(AppUsernamePasswordLoginPolicyEnable), string(AppUsernamePasswordLoginPolicyDisable),
		},
		"AppEmailPasswordLoginPolicy": {
			string(AppEmailPasswordLoginPolicyEnable), string(AppEmailPasswordLoginPolicyDisable),
		},
		"AppPhonePasswordLoginPolicy": {
			string(AppPhonePasswordLoginPolicyEnable), string(AppPhonePasswordLoginPolicyDisable),
		},
		"TenantUsernamePasswordLoginPolicy": {
			string(TenantUsernamePasswordLoginPolicyEnable), string(TenantUsernamePasswordLoginPolicyDisable),
		},
		"TenantEmailPasswordLoginPolicy": {
			string(TenantEmailPasswordLoginPolicyEnable), string(TenantEmailPasswordLoginPolicyDisable),
		},
		"TenantPhonePasswordLoginPolicy": {
			string(TenantPhonePasswordLoginPolicyEnable), string(TenantPhonePasswordLoginPolicyDisable),
		},
		"ClientPKCEPolicy":            {string(ClientPKCEPolicyEnable), string(ClientPKCEPolicyDisable)},
		"ClientAuthTimeClaimPolicy":   {string(ClientAuthTimeClaimPolicyEnable), string(ClientAuthTimeClaimPolicyDisable)},
		"ConnectorAutoCreateUserFlag": {string(ConnectorAutoCreateUserFlagEnable), string(ConnectorAutoCreateUserFlagDisable)},
		"ConnectorSyncProfileFlag":    {string(ConnectorSyncProfileFlagEnable), string(ConnectorSyncProfileFlagDisable)},
		"ConnectorTokenStorageFlag":   {string(ConnectorTokenStorageFlagEnable), string(ConnectorTokenStorageFlagDisable)},
		"MenuHiddenFlag":              {string(MenuHiddenFlagEnable), string(MenuHiddenFlagDisable)},
		"MenuExternalLinkFlag":        {string(MenuExternalLinkFlagEnable), string(MenuExternalLinkFlagDisable)},
		"MenuKeepAliveFlag":           {string(MenuKeepAliveFlagEnable), string(MenuKeepAliveFlagDisable)},
		"APIResourceScopeStatus":      {string(APIResourceScopeStatusEnable), string(APIResourceScopeStatusDisable)},
		"TenantAPIResourceStatus":     {string(TenantAPIResourceStatusEnable), string(TenantAPIResourceStatusDisable)},
		"OAuthTrustDomainStatus":      {string(OAuthTrustDomainStatusEnable), string(OAuthTrustDomainStatusDisable)},
		"OAuthCIMDPolicyStatus":       {string(OAuthCIMDPolicyStatusEnable), string(OAuthCIMDPolicyStatusDisable)},
		"OAuthAuthCodeActiveFlag":     {string(OAuthAuthCodeActiveFlagEnable), string(OAuthAuthCodeActiveFlagDisable)},
		"OAuthRefreshTokenActiveFlag": {string(OAuthRefreshTokenActiveFlagEnable), string(OAuthRefreshTokenActiveFlagDisable)},
		"ClientResourceAuthorizationPolicy": {
			string(ClientResourceAuthorizationPolicyEnable), string(ClientResourceAuthorizationPolicyDisable),
		},
	}
	for name, pair := range pairs {
		if pair[0] != "enable" || pair[1] != "disable" {
			t.Fatalf("%s 取值应为 enable/disable，实际 %q/%q", name, pair[0], pair[1])
		}
	}
}

func TestSemanticEnumConstantsAreDistinctAndNonEmpty(t *testing.T) {
	pairs := map[string][2]string{
		"PersonStatus":            {string(PersonStatusActive), string(PersonStatusSuspended)},
		"UserStatus":              {string(UserStatusActive), string(UserStatusSuspended)},
		"PasswordStatus":          {string(PasswordStatusNormal), string(PasswordStatusMustChange)},
		"OwnerType":               {string(OwnerTypeOwner), string(OwnerTypeNormal)},
		"DomainStatusDraftActive": {string(DomainStatusDraft), string(DomainStatusActive)},
		"EmailVerificationState":  {string(EmailVerificationVerified), string(EmailVerificationUnverified)},
		"APIResourceKind":         {string(APIResourceKindAPI), string(APIResourceKindMCP)},
		"OAuthClientKind":         {string(OAuthClientKindRegistered), string(OAuthClientKindCIMD)},
		"OAuthGrantStatus":        {string(OAuthGrantStatusActive), string(OAuthGrantStatusRevoked)},
	}
	for name, pair := range pairs {
		if pair[0] == "" || pair[1] == "" || pair[0] == pair[1] {
			t.Fatalf("%s 常量必须非空且互异，实际 %q/%q", name, pair[0], pair[1])
		}
	}
}

func tableNameOf(entity any) string {
	if namer, ok := entity.(interface{ TableName() string }); ok {
		return namer.TableName()
	}
	return reflect.TypeOf(entity).String()
}

func gormTagValue(tag, key string) string {
	for _, part := range strings.Split(tag, ";") {
		if strings.HasPrefix(part, key+":") {
			return strings.TrimPrefix(part, key+":")
		}
	}
	return ""
}

// TestHardenedColumnsUseNamedEnums 固化 16 个 bool 列改造后的「表.列 → 具名枚举」绑定：
// 列名（如 is_suspended/is_owner/is_verified 已改名）或字段类型回退成 bool 都必须在这里失败。
func TestHardenedColumnsUseNamedEnums(t *testing.T) {
	want := map[string]reflect.Type{
		TableNamePerson + ".password_status":                    reflect.TypeOf(PasswordStatus("")),
		TableNamePerson + ".status":                             reflect.TypeOf(PersonStatus("")),
		TableNameUser + ".status":                               reflect.TypeOf(UserStatus("")),
		TableNameUser + ".owner_type":                           reflect.TypeOf(OwnerType("")),
		TableNameDomain + ".status":                             reflect.TypeOf(DomainStatus("")),
		TableNameApplication + ".allow_person_create_tenant":    reflect.TypeOf(AppPersonCreateTenantPolicy("")),
		TableNameApplication + ".allow_join_by_invite":          reflect.TypeOf(AppJoinByInvitePolicy("")),
		TableNameApplication + ".allow_username_password_login": reflect.TypeOf(AppUsernamePasswordLoginPolicy("")),
		TableNameApplication + ".allow_email_password_login":    reflect.TypeOf(AppEmailPasswordLoginPolicy("")),
		TableNameApplication + ".allow_phone_password_login":    reflect.TypeOf(AppPhonePasswordLoginPolicy("")),
		TableNameTenant + ".allow_username_password_login":      reflect.TypeOf(TenantUsernamePasswordLoginPolicy("")),
		TableNameTenant + ".allow_email_password_login":         reflect.TypeOf(TenantEmailPasswordLoginPolicy("")),
		TableNameTenant + ".allow_phone_password_login":         reflect.TypeOf(TenantPhonePasswordLoginPolicy("")),
		TableNameApplicationClient + ".require_pkce":            reflect.TypeOf(ClientPKCEPolicy("")),
		TableNameApplicationClient + ".require_auth_time":       reflect.TypeOf(ClientAuthTimeClaimPolicy("")),
		TableNameConnector + ".allow_auto_create_user":          reflect.TypeOf(ConnectorAutoCreateUserFlag("")),
		TableNameConnector + ".sync_profile":                    reflect.TypeOf(ConnectorSyncProfileFlag("")),
		TableNameConnector + ".enable_token_storage":            reflect.TypeOf(ConnectorTokenStorageFlag("")),
		TableNameMenu + ".hidden":                               reflect.TypeOf(MenuHiddenFlag("")),
		TableNameMenu + ".external_link":                        reflect.TypeOf(MenuExternalLinkFlag("")),
		TableNameMenu + ".keep_alive":                           reflect.TypeOf(MenuKeepAliveFlag("")),
		// ===== MCP 用户委托授权 =====
		TableNameAPIResource + ".resource_kind":                      reflect.TypeOf(APIResourceKind("")),
		TableNameAPIResource + ".verification_status":                reflect.TypeOf(APIResourceVerificationStatus("")),
		TableNameAPIResourceScope + ".status":                        reflect.TypeOf(APIResourceScopeStatus("")),
		TableNameTenantAPIResource + ".status":                       reflect.TypeOf(TenantAPIResourceStatus("")),
		TableNameOAuthGrant + ".client_kind":                         reflect.TypeOf(OAuthClientKind("")),
		TableNameOAuthGrant + ".status":                              reflect.TypeOf(OAuthGrantStatus("")),
		TableNameOAuthGrant + ".revoked_by":                          reflect.TypeOf(OAuthGrantRevokedBy("")),
		TableNameOAuthTrustDomain + ".purpose":                       reflect.TypeOf(OAuthTrustDomainPurpose("")),
		TableNameOAuthTrustDomain + ".status":                        reflect.TypeOf(OAuthTrustDomainStatus("")),
		TableNameOAuthCIMDPolicy + ".status":                         reflect.TypeOf(OAuthCIMDPolicyStatus("")),
		TableNameOAuthAuthCode + ".active":                           reflect.TypeOf(OAuthAuthCodeActiveFlag("")),
		TableNameOAuthRefreshToken + ".active":                       reflect.TypeOf(OAuthRefreshTokenActiveFlag("")),
		TableNameApplicationClient + ".allow_resource_authorization": reflect.TypeOf(ClientResourceAuthorizationPolicy("")),
	}

	got := make(map[string]reflect.Type, len(want))
	for _, entity := range AllEntities() {
		entityType := reflect.TypeOf(entity)
		if entityType.Kind() == reflect.Ptr {
			entityType = entityType.Elem()
		}
		tableName := tableNameOf(entity)
		for i := 0; i < entityType.NumField(); i++ {
			field := entityType.Field(i)
			column := gormTagValue(field.Tag.Get("gorm"), "column")
			key := tableName + "." + column
			if _, ok := want[key]; !ok {
				continue
			}
			got[key] = field.Type
			if tag := field.Tag.Get("gorm"); !strings.Contains(tag, "type:varchar(16)") {
				t.Errorf("%s 应为 varchar(16) 枚举列，实际 tag: %s", key, tag)
			}
		}
	}
	for key, typ := range want {
		if got[key] != typ {
			t.Errorf("%s 字段类型 = %v, want %v", key, got[key], typ)
		}
	}
}

// walkEntityColumns 遍历实体类型的全部列字段并回调 (列名, 字段类型, gorm tag)。
// 内嵌结构体（如 gormdao.BaseEntity → StringID）会被递归展开——它们同样是 DB 列
// （created_at/updated_at/deleted_at/id），只查顶层字段会漏判。
// 列名取 gorm tag 的 column；缺失时回退 Go 字段名（口径与「表结构不存在某列」一致）。
func walkEntityColumns(entityType reflect.Type, visit func(column string, fieldType reflect.Type, gormTag string)) {
	if entityType.Kind() == reflect.Ptr {
		entityType = entityType.Elem()
	}
	if entityType.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < entityType.NumField(); i++ {
		field := entityType.Field(i)
		gormTag := field.Tag.Get("gorm")
		// 匿名内嵌结构体本身不是列，继续下钻；带 column tag 的匿名字段按普通列处理。
		if field.Anonymous && gormTagValue(gormTag, "column") == "" {
			walkEntityColumns(field.Type, visit)
			continue
		}
		column := gormTagValue(gormTag, "column")
		if column == "" {
			column = field.Name
		}
		visit(column, field.Type, gormTag)
	}
}

// TestNoBooleanDictionaryColumns 是「布尔语义一律枚举化」的全域否定断言（AGENTS.md
// 「强类型字符串枚举」第 5 条）：任何实体、任何列的 Go 字段类型都不得是 bool，
// gorm tag 也不得出现 type:boolean / tinyint(1)。
//
// 开关类语义（...Flag / ...Policy）必须写成 varchar(16) + 具名类型 + enable/disable 常量：
// 真值判断会把 'disable'（非空字符串）当成启用，是历史 bool 列改造的根本动因。
// 本测试遍历 AllEntities() 全量实体（含内嵌 BaseEntity），命中即失败并指出「表名.列名」。
func TestNoBooleanDictionaryColumns(t *testing.T) {
	for _, entity := range AllEntities() {
		tableName := tableNameOf(entity)
		walkEntityColumns(reflect.TypeOf(entity), func(column string, fieldType reflect.Type, gormTag string) {
			key := tableName + "." + column
			baseType := fieldType
			if baseType.Kind() == reflect.Ptr {
				baseType = baseType.Elem()
			}
			if baseType.Kind() == reflect.Bool {
				t.Errorf("%s 是 Go bool 列；布尔语义必须枚举化为 varchar(16) + 具名类型 + enable/disable 常量", key)
			}
			if strings.Contains(gormTag, "type:boolean") {
				t.Errorf("%s gorm tag 含 type:boolean，禁止布尔字典列，实际 tag: %s", key, gormTag)
			}
			if strings.Contains(gormTag, "tinyint(1)") {
				t.Errorf("%s gorm tag 含 tinyint(1)，禁止布尔字典列，实际 tag: %s", key, gormTag)
			}
		})
	}
}
