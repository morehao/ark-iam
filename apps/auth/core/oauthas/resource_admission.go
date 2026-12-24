package oauthas

import (
	"context"
	"time"

	"github.com/morehao/ark-iam/pkg/core/application"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// 本文件承载「与主体无关」的 resource 准入：用户委托（resource_delegated）与服务账号
// （resource_client_credentials）两条路径共用同一份实现（设计 §2 资源准入矩阵）。
//
// 共享的检查（对 mcp 资源）：
//   - resource 存在、status=enable、audience 非空；
//   - resource_kind=mcp、verification_status=verified、app_id / owner_tenant_id 非空；
//   - 使用租户 active；
//   - 非归属租户的 iam_tenant_api_resource 订阅启用（owner 自用免订阅）；
//   - 绑定应用存在、启用且 tenant-owned（owner_tenant_id 与资源归属租户一致）；
//   - application.CheckUsable（应用准入唯一实现：应用启用 ∧ 租户订阅启用 ∧ 主体准入启用）；
//   - 可授 scope 属于当前启用的 iam_api_resource_scope 目录，且至少一个资源 scope。
//
// 主体专属的检查留在各自调用方：
//   - 用户委托：成员 active 且属于当前 person（见 admission.go 的 validateAdmission）；
//   - 服务账号：服务账号 active、凭据有效、iam_service_account_scope 子集（见 AdmitForServiceAccount）。

// ResourceAdmissionInput 是与主体无关的 resource 准入输入。
//
// TenantID 是「使用租户」：用户委托路径为当前会话租户，服务账号路径为服务账号归属租户。
// SubjectID 是 application.CheckUsable 的主体：用户委托路径为租户成员（iam_user.id），
// 服务账号路径为服务账号（iam_user.id, user_type=machine）。
type ResourceAdmissionInput struct {
	TenantID   string
	SubjectID  string
	ResourceID string
	Scopes     []string
	// SubjectCheck 可选：在「租户 active 通过后、订阅 / 应用准入之前」执行的主体专属校验
	// （用户委托路径用它保持原有「成员是当前 person 的有效真实成员」的判定位置，错误分类
	// 与抽前完全一致）。返回 nil 继续；返回错误即拒绝（ErrAdmissionDenied）。
	SubjectCheck func(ctx context.Context) error
}

// ResourceAdmission 是共享 resource 准入通过后的结果。
type ResourceAdmission struct {
	// Resource 是准入通过的资源行。
	Resource *model.APIResourceEntity
	// EnabledScopes 是资源当前启用的 scope code 集合（资源归属租户作用域）。
	EnabledScopes map[string]struct{}
}

// admitResource 是与主体无关的 resource 准入唯一实现（按设计 §2 资源准入矩阵执行）。
//
// 任何一步缺失或存储错误都返回错误（fail-closed，调用方不得签发）。
// opts 透传给 DAO（oauthas.dbStore.daoOpts() 提供事务感知的 DB 访问器；nil 回退全局 iam 库）。
func admitResource(ctx context.Context, in ResourceAdmissionInput, opts ...dao.DaoOption) (*ResourceAdmission, error) {
	if in.TenantID == "" || in.SubjectID == "" || in.ResourceID == "" {
		return nil, ErrAdmissionDenied
	}
	resource, err := loadResourceByID(ctx, in.ResourceID, opts...)
	if err != nil {
		return nil, err
	}
	if resource == nil {
		return nil, ErrResourceUnavailable
	}
	if !mcpResourceAdmissible(resource) {
		return nil, ErrResourceUnavailable
	}

	// 使用租户必须 active。
	tenant, err := dao.NewTenantDao(opts...).GetByID(dbclient.CrossTenantContext(ctx), in.TenantID)
	if err != nil {
		return nil, err
	}
	if tenant == nil || !tenant.IsActive() {
		return nil, ErrAdmissionDenied
	}

	// 主体专属校验（可选）：用户委托路径在此确认成员是当前 person 的有效真实成员，
	// 保持在原 validateAdmission 中的判定位置（租户 active 之后、订阅 / 应用准入之前）。
	if in.SubjectCheck != nil {
		if cErr := in.SubjectCheck(ctx); cErr != nil {
			return nil, cErr
		}
	}

	// 资源归属租户自用不需要订阅；其他租户必须持有启用订阅。
	if resource.OwnerTenantID != in.TenantID {
		sub, sErr := dao.NewTenantAPIResourceDao(opts...).
			GetByTenantAndResource(dbclient.ExplicitTenantContext(ctx, in.TenantID), in.TenantID, resource.ID)
		if sErr != nil {
			return nil, sErr
		}
		if sub == nil || sub.Status != model.TenantAPIResourceStatusEnable {
			return nil, ErrAdmissionDenied
		}
	}

	// 绑定应用必须存在、启用且 tenant-owned（owner tenant 与资源归属租户一致）。
	app, err := dao.NewApplicationDao(opts...).GetByID(dbclient.CrossTenantContext(ctx), resource.AppID)
	if err != nil {
		return nil, err
	}
	if app == nil || app.Status != model.AppStatusEnable || app.OwnerTenantID == "" ||
		app.OwnerTenantID != resource.OwnerTenantID {
		return nil, ErrAdmissionDenied
	}

	// 复用既有应用准入唯一实现：应用启用 ∧ 租户订阅启用 ∧ 主体准入启用。
	usable, err := application.CheckUsable(ctx, in.TenantID, in.SubjectID, resource.AppID)
	if err != nil {
		return nil, err
	}
	if !usable {
		return nil, ErrAdmissionDenied
	}

	// 可授 scope：必须属于当前启用的资源 scope 目录（offline_access 例外，它是标准
	// scope 用于 refresh token，不是资源 scope）。至少需要一个资源 scope。
	enabled, err := enabledScopes(ctx, resource, opts...)
	if err != nil {
		return nil, err
	}
	hasResourceScope := false
	for _, sc := range in.Scopes {
		if sc == "" {
			return nil, ErrScopeNotAllowed
		}
		if sc == offlineAccessScope {
			continue
		}
		if _, ok := enabled[sc]; !ok {
			return nil, ErrScopeNotAllowed
		}
		hasResourceScope = true
	}
	if !hasResourceScope {
		return nil, ErrScopeNotAllowed
	}
	return &ResourceAdmission{Resource: resource, EnabledScopes: enabled}, nil
}

// mcpResourceAdmissible 是「mcp 资源准入矩阵」的资源侧判定（与主体无关）：
// resource 启用 ∧ resource_kind=mcp ∧ verification_status=verified ∧ app_id / owner_tenant_id /
// audience 非空。用户委托与服务账号两条路径共用同一表达式。
func mcpResourceAdmissible(resource *model.APIResourceEntity) bool {
	return resource != nil &&
		resource.Status == model.APIResourceStatusEnable &&
		resource.ResourceKind == model.APIResourceKindMCP &&
		resource.VerificationStatus == model.APIResourceVerificationStatusVerified &&
		resource.AppID != "" && resource.OwnerTenantID != "" && resource.Audience != ""
}

// enabledScopes 返回某资源当前启用的 scope code 集合（资源归属租户作用域）。
func enabledScopes(ctx context.Context, resource *model.APIResourceEntity, opts ...dao.DaoOption) (map[string]struct{}, error) {
	list, err := dao.NewAPIResourceScopeDao(opts...).
		ListByResourceID(dbclient.ExplicitTenantContext(ctx, resource.OwnerTenantID), resource.ID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(list))
	for i := range list {
		if list[i].Status == model.APIResourceScopeStatusEnable && list[i].Code != "" {
			out[list[i].Code] = struct{}{}
		}
	}
	return out, nil
}

// loadResourceByID 按主键加载资源（全局表，显式跨租户作用域）。
func loadResourceByID(ctx context.Context, id string, opts ...dao.DaoOption) (*model.APIResourceEntity, error) {
	if id == "" {
		return nil, nil
	}
	return dao.NewAPIResourceDao(opts...).GetByID(dbclient.CrossTenantContext(ctx), id)
}

// ---------------------------------------------------------------------------
// 服务账号（机器身份）严格 resource 准入
// ---------------------------------------------------------------------------

// ServiceAccountAdmissionInput 是服务账号（resource_client_credentials）严格 resource
// 准入的输入。
//
// TenantID / ServiceAccountID 是服务账号归属租户与 iam_user.id（user_type=machine）。
// CredentialID 是本次 client 认证命中的凭据 id（认证已证明凭据有效，准入再复核一次）。
// Now 是凭据有效期判定时点（零值 → time.Now()）。
type ServiceAccountAdmissionInput struct {
	TenantID         string
	ServiceAccountID string
	ResourceID       string
	Scopes           []string
	CredentialID     string
	Now              time.Time
}

// ServiceAccountAdmission 是服务账号严格 resource 准入通过后的结果。
type ServiceAccountAdmission struct {
	Resource *model.APIResourceEntity
	// EnabledScopes 是资源当前启用的 scope code 集合（mcp 资源）。
	EnabledScopes map[string]struct{}
	// GrantedScopes 是该服务账号对资源已授的 iam_service_account_scope 集合。
	GrantedScopes []string
}

// AdmitForServiceAccount 是服务账号（机器身份）的严格 resource 准入，共用共享 resource
// 准入并叠加服务账号专属矩阵（设计 §2 资源准入矩阵）：
//
//	共享（与用户委托同一实现）：resource 启用、resource_kind=mcp、verification_status=verified、
//	  app_id / owner_tenant_id 非空、tenant active、非归属租户订阅启用、
//	  application.CheckUsable（app 准入，传 service_account.id）、
//	  iam_api_resource_scope 启用目录 ≥1 resource scope；
//	服务账号专属：服务账号 active（user_type=machine）、凭据有效、
//	  iam_service_account_scope 的 scope 子集、requested scope ⊆ 启用 scope 目录。
//
// resource_kind=api 的普通资源走现行服务账号语义（启用 + scope 子集 + app 绑定时
// CheckUsable），授权结果不变：不要求 verified / 订阅 / 启用 scope 目录。
//
// opts 透传给 DAO（nil 回退全局 iam 库）。
func AdmitForServiceAccount(ctx context.Context, in ServiceAccountAdmissionInput, opts ...dao.DaoOption) (*ServiceAccountAdmission, error) {
	if in.TenantID == "" || in.ServiceAccountID == "" || in.ResourceID == "" || in.CredentialID == "" {
		return nil, ErrAdmissionDenied
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}

	// 服务账号必须是该租户下的 active 机器主体。
	sa, err := dao.NewUserDao(opts...).GetByID(dbclient.ExplicitTenantContext(ctx, in.TenantID), in.ServiceAccountID)
	if err != nil {
		return nil, err
	}
	if sa == nil || sa.TenantID != in.TenantID || sa.UserType != model.UserTypeMachine ||
		sa.Status != model.UserStatusActive {
		return nil, ErrAdmissionDenied
	}

	// 凭据有效：本次认证命中的凭据必须属于该服务账号且在 now 可用。
	cred, err := dao.NewServiceAccountCredentialDao(opts...).GetByID(
		dbclient.ExplicitTenantContext(ctx, in.TenantID), in.CredentialID)
	if err != nil {
		return nil, err
	}
	if cred == nil || cred.TenantID != in.TenantID || cred.ServiceAccountID != in.ServiceAccountID ||
		!cred.IsUsableAt(now) {
		return nil, ErrAdmissionDenied
	}

	resource, err := loadResourceByID(ctx, in.ResourceID, opts...)
	if err != nil {
		return nil, err
	}
	if resource == nil || resource.Status != model.APIResourceStatusEnable {
		return nil, ErrResourceUnavailable
	}

	// 已授 scope：iam_service_account_scope（service account × resource）。
	granted, err := serviceAccountScopeValues(ctx, in.TenantID, in.ServiceAccountID, resource.ID, opts...)
	if err != nil {
		return nil, err
	}

	if resource.ResourceKind == model.APIResourceKindMCP {
		// mcp 严格矩阵：先判 iam_service_account_scope 子集（保持与现行 handler 的
		// 「scope_not_granted → invalid_scope」先后次序），再走共享 resource 准入
		// （resource_kind=mcp + verified + 订阅 + app 准入 + 启用 scope 目录 ≥1）。
		if !scopeSubset(in.Scopes, granted) {
			return nil, ErrScopeNotAllowed
		}
		adm, aErr := admitResource(ctx, ResourceAdmissionInput{
			TenantID:   in.TenantID,
			SubjectID:  in.ServiceAccountID,
			ResourceID: resource.ID,
			Scopes:     in.Scopes,
		}, opts...)
		if aErr != nil {
			return nil, aErr
		}
		return &ServiceAccountAdmission{Resource: adm.Resource, EnabledScopes: adm.EnabledScopes, GrantedScopes: granted}, nil
	}

	// resource_kind=api（含历史 app-less API）：沿用现行服务账号路径语义，授权结果不变。
	if !scopeSubset(in.Scopes, granted) {
		return nil, ErrScopeNotAllowed
	}
	if resource.AppID != "" {
		usable, uErr := application.CheckUsable(ctx, in.TenantID, in.ServiceAccountID, resource.AppID)
		if uErr != nil {
			return nil, uErr
		}
		if !usable {
			return nil, ErrAdmissionDenied
		}
	}
	return &ServiceAccountAdmission{Resource: resource, GrantedScopes: granted}, nil
}

// serviceAccountScopeValues 用**单条 SELECT** 取该服务账号对该 resource 的全部已授 scope。
func serviceAccountScopeValues(ctx context.Context, tenantID, serviceAccountID, resourceID string, opts ...dao.DaoOption) ([]string, error) {
	rows, err := dao.NewServiceAccountScopeDao(opts...).GetListByCond(
		dbclient.ExplicitTenantContext(ctx, tenantID),
		&dao.ServiceAccountScopeCond{
			TenantID:         tenantID,
			ServiceAccountID: serviceAccountID,
			ResourceID:       resourceID,
		})
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(rows))
	for _, row := range rows {
		values = append(values, row.Scope)
	}
	return values, nil
}

// scopeSubset 判断 requested 是否为 granted 的子集（每个请求 scope 必须已授予）。
func scopeSubset(requested, granted []string) bool {
	allowed := make(map[string]struct{}, len(granted))
	for _, s := range granted {
		allowed[s] = struct{}{}
	}
	for _, s := range requested {
		if _, ok := allowed[s]; !ok {
			return false
		}
	}
	return true
}
