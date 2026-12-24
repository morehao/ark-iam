package oauthas

import (
	"context"
	"errors"
	"strings"

	"github.com/morehao/ark-iam/pkg/core/application"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// 实时准入失败分类（调用方映射 OAuth 错误）。
var (
	// ErrResourceUnavailable 表示资源不存在 / 未启用 / 未验证 / 非 mcp / 绑定应用不合规。
	ErrResourceUnavailable = errors.New("oauthas: resource unavailable or invalid")
	// ErrAdmissionDenied 表示租户 / 成员 / 订阅 / 应用准入 / 客户端授权已失效。
	ErrAdmissionDenied = errors.New("oauthas: admission denied")
	// ErrScopeNotAllowed 表示请求/授予的 scope 不在当前启用资源 scope 内。
	ErrScopeNotAllowed = errors.New("oauthas: scope not allowed")
)

// offlineAccessScope 是标准 OIDC scope，用于签发 refresh token；不是资源 scope。
const offlineAccessScope = "offline_access"

// admissionInput 是换码 / 刷新 / 同意前的实时准入输入。
type admissionInput struct {
	TenantID       string
	PersonID       string
	TenantMemberID string
	ResourceID     string
	Scopes         []string
}

// validateAdmission 实时校验「成员 / 租户 / 订阅 / 应用准入 / 资源启用 / 可授 scope」。
// 任何一步缺失或存储错误都返回错误（fail-closed，调用方不得签发）。
func (a *Adapter) validateAdmission(ctx context.Context, in admissionInput) (*model.APIResourceEntity, error) {
	if in.TenantID == "" || in.PersonID == "" || in.TenantMemberID == "" || in.ResourceID == "" {
		return nil, ErrAdmissionDenied
	}
	resource, err := a.loadResourceByID(ctx, in.ResourceID)
	if err != nil {
		return nil, err
	}
	if resource == nil {
		return nil, ErrResourceUnavailable
	}
	if resource.Status != model.APIResourceStatusEnable ||
		resource.ResourceKind != model.APIResourceKindMCP ||
		resource.VerificationStatus != model.APIResourceVerificationStatusVerified ||
		resource.AppID == "" || resource.OwnerTenantID == "" || resource.Audience == "" {
		return nil, ErrResourceUnavailable
	}

	// 使用租户必须 active。
	tenant, err := dao.NewTenantDao(a.store.daoOpts()...).GetByID(dbclient.CrossTenantContext(ctx), in.TenantID)
	if err != nil {
		return nil, err
	}
	if tenant == nil || !tenant.IsActive() {
		return nil, ErrAdmissionDenied
	}

	// 成员必须是该租户下有效真实成员，且属于当前登录人。
	member, err := dao.NewUserDao(a.store.daoOpts()...).GetByID(dbclient.ExplicitTenantContext(ctx, in.TenantID), in.TenantMemberID)
	if err != nil {
		return nil, err
	}
	if member == nil || member.TenantID != in.TenantID || member.PersonID != in.PersonID ||
		member.UserType != model.UserTypeMember || member.Status != model.UserStatusActive {
		return nil, ErrAdmissionDenied
	}

	// 资源归属租户自用不需要订阅；其他租户必须持有启用订阅。
	if resource.OwnerTenantID != in.TenantID {
		sub, sErr := dao.NewTenantAPIResourceDao(a.store.daoOpts()...).
			GetByTenantAndResource(dbclient.ExplicitTenantContext(ctx, in.TenantID), in.TenantID, resource.ID)
		if sErr != nil {
			return nil, sErr
		}
		if sub == nil || sub.Status != model.TenantAPIResourceStatusEnable {
			return nil, ErrAdmissionDenied
		}
	}

	// 绑定应用必须存在、启用且 tenant-owned（owner tenant 与资源归属租户一致）。
	app, err := dao.NewApplicationDao(a.store.daoOpts()...).GetByID(dbclient.CrossTenantContext(ctx), resource.AppID)
	if err != nil {
		return nil, err
	}
	if app == nil || app.Status != model.AppStatusEnable || app.OwnerTenantID == "" ||
		app.OwnerTenantID != resource.OwnerTenantID {
		return nil, ErrAdmissionDenied
	}

	// 复用既有应用准入唯一实现：应用启用 ∧ 租户订阅启用 ∧ 用户准入启用。
	usable, err := application.CheckUsable(ctx, in.TenantID, in.TenantMemberID, resource.AppID)
	if err != nil {
		return nil, err
	}
	if !usable {
		return nil, ErrAdmissionDenied
	}

	// 可授 scope：必须属于当前启用的资源 scope 目录（offline_access 例外，它是标准
	// scope 用于 refresh token，不是资源 scope）。至少需要一个资源 scope。
	allowed, err := a.enabledScopes(ctx, resource)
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
		if _, ok := allowed[sc]; !ok {
			return nil, ErrScopeNotAllowed
		}
		hasResourceScope = true
	}
	if !hasResourceScope {
		return nil, ErrScopeNotAllowed
	}
	return resource, nil
}

// enabledScopes 返回某资源当前启用的 scope code 集合（资源归属租户作用域）。
func (a *Adapter) enabledScopes(ctx context.Context, resource *model.APIResourceEntity) (map[string]struct{}, error) {
	list, err := dao.NewAPIResourceScopeDao(a.store.daoOpts()...).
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
func (a *Adapter) loadResourceByID(ctx context.Context, id string) (*model.APIResourceEntity, error) {
	if id == "" {
		return nil, nil
	}
	return dao.NewAPIResourceDao(a.store.daoOpts()...).GetByID(dbclient.CrossTenantContext(ctx), id)
}

// loadResourceByAudience 按 audience 精确加载资源（非前缀、大小写敏感）。
func (a *Adapter) loadResourceByAudience(ctx context.Context, audience string) (*model.APIResourceEntity, error) {
	if audience == "" {
		return nil, nil
	}
	return dao.NewAPIResourceDao(a.store.daoOpts()...).
		GetByCond(dbclient.CrossTenantContext(ctx), &dao.APIResourceCond{Audience: audience})
}

// scopeAllowedSet 把 enabled scopes 加上标准 offline_access 组成准入集合。
func scopeAllowedSet(enabled map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{}, len(enabled)+1)
	for k := range enabled {
		out[k] = struct{}{}
	}
	out[offlineAccessScope] = struct{}{}
	return out
}

// normalizeScopeInput 把空格分隔的 scope 字符串切成去重、稳定序的切片。
func normalizeScopeInput(raw string) []string {
	fields := strings.Fields(raw)
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if _, ok := seen[f]; ok {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	return out
}
