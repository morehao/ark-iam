package oauthas

import (
	"context"
	"errors"
	"strings"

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
//
// 与主体无关的 resource 准入（resource 启用 / mcp / verified / 租户 active / 订阅 /
// 应用准入 / 启用 scope 目录）由共享的 admitResource 完成（resource_admission.go）；
// 本函数只补用户委托专属的「成员是当前 person 的有效真实成员」一步（SubjectCheck）。
func (a *Adapter) validateAdmission(ctx context.Context, in admissionInput) (*model.APIResourceEntity, error) {
	if in.TenantID == "" || in.PersonID == "" || in.TenantMemberID == "" || in.ResourceID == "" {
		return nil, ErrAdmissionDenied
	}

	adm, err := admitResource(ctx, ResourceAdmissionInput{
		TenantID:   in.TenantID,
		SubjectID:  in.TenantMemberID,
		ResourceID: in.ResourceID,
		Scopes:     in.Scopes,
		SubjectCheck: func(ctx context.Context) error {
			// 成员必须是该租户下有效真实成员，且属于当前登录人。
			member, err := dao.NewUserDao(a.store.daoOpts()...).GetByID(
				dbclient.ExplicitTenantContext(ctx, in.TenantID), in.TenantMemberID)
			if err != nil {
				return err
			}
			if member == nil || member.TenantID != in.TenantID || member.PersonID != in.PersonID ||
				member.UserType != model.UserTypeMember || member.Status != model.UserStatusActive {
				return ErrAdmissionDenied
			}
			return nil
		},
	}, a.store.daoOpts()...)
	if err != nil {
		return nil, err
	}
	return adm.Resource, nil
}

// enabledScopes 返回某资源当前启用的 scope code 集合（资源归属租户作用域）。
func (a *Adapter) enabledScopes(ctx context.Context, resource *model.APIResourceEntity) (map[string]struct{}, error) {
	return enabledScopes(ctx, resource, a.store.daoOpts()...)
}

// loadResourceByID 按主键加载资源（全局表，显式跨租户作用域）。
func (a *Adapter) loadResourceByID(ctx context.Context, id string) (*model.APIResourceEntity, error) {
	return loadResourceByID(ctx, id, a.store.daoOpts()...)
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
