package svcoauthas

import (
	"context"
	"errors"
	"fmt"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 准入/撤销领域哨兵错误：不依赖 pkg/code（领域层不绑错误码），
// 由 T7/T12 映射为 OAuth error（invalid_grant / invalid_target 等）。
var (
	// ErrGrantNotFound 授权不存在（含跨租户/已软删；调用方不得泄露存在性）。
	ErrGrantNotFound = errors.New("svcoauthas: grant not found")
	// ErrGrantRevoked 授权已撤销（status != active）。
	ErrGrantRevoked = errors.New("svcoauthas: grant revoked")
	// ErrGrantVersionMismatch 授权版本与签发时记下的版本不一致（撤销/范围变更/重新同意）。
	ErrGrantVersionMismatch = errors.New("svcoauthas: grant version mismatch")
	// ErrGrantMemberInactive 租户成员不存在/已挂起/非真实成员。
	ErrGrantMemberInactive = errors.New("svcoauthas: grant member inactive")
	// ErrGrantSubscriptionInactive 资源所属租户（非 owner）未订阅或订阅已停用。
	ErrGrantSubscriptionInactive = errors.New("svcoauthas: grant resource subscription inactive")
	// ErrGrantApplicationDenied 绑定应用不可用 / 应用准入不通过（应用停用、租户未订阅、成员未准入）。
	ErrGrantApplicationDenied = errors.New("svcoauthas: grant application access denied")
	// ErrGrantResourceUnavailable 资源不存在/非 mcp/已停用/未通过验证。
	ErrGrantResourceUnavailable = errors.New("svcoauthas: grant resource unavailable")
	// ErrGrantNoGrantableScopes grant 中已无任何当前仍启用且可授予的 scope。
	ErrGrantNoGrantableScopes = errors.New("svcoauthas: grant has no grantable scopes")
	// ErrRevokeConditionRequired 平台兜底撤销未给任何撤销条件。
	ErrRevokeConditionRequired = errors.New("svcoauthas: at least one revoke condition is required")
	// ErrInvalidParams 领域入参非法。
	ErrInvalidParams = errors.New("svcoauthas: invalid params")
)

// GrantAdmission 是一次换码/刷新签发前的实时准入结果。
//
// Grant 是加锁读出的当前行（含最新 version / status / scopes），调用方应把
// Grant.Version 记入本次签发的令牌/授权事务，下次刷新时作为 expectedVersion 传入。
type GrantAdmission struct {
	Grant           *model.OAuthGrantEntity
	Resource        *model.APIResourceEntity
	Subscription    *model.TenantAPIResourceEntity // owner 路径不查订阅时为 nil
	GrantableScopes model.ScopeList                // grant.scopes ∩ 当前启用 scope（保持 grant 顺序）
	StaleScopes     model.ScopeList                // grant 中已停用/不再存在的 scope（不得续签）
}

// LoadGrantForIssuance 在换码 / 刷新路径实时校验 grant 并返回准入结果。
//
// tx 非 nil 时所有读都落在调用方事务内，并在 PG 上对 grant 行 SELECT ... FOR UPDATE
// （SQLite 忽略 FOR UPDATE，只验证语义）；tx 为 nil 时只做只读校验。
// tenantID 必填：对 grant / 成员 / 订阅 / 应用准入的读写都显式声明租户作用域（fail-closed）。
//
// 检查顺序（与 V1 §快速失败 / §关键逻辑一致）：
//  1. grant 存在且属于 tenantID；
//  2. grant.status == active；expectedVersion <= 0 或与当前 version 相等；
//  3. 资源存在、resource_kind=mcp、status=enable、verification_status=verified；
//  4. 绑定应用存在、启用且 tenant-owned（owner_tenant_id == 资源归属租户）；
//  5. 租户成员存在、启用且为真实成员；
//  6. 订阅：非 owner 租户需 iam_tenant_api_resource.status=enable（owner 租户免订阅）；
//  7. 应用准入：当前租户订阅应用 ∧ 成员被准入应用（pkg/core/application.Usable 同式）；
//  8. scope 交集：grant.scopes ∩ 当前启用 scope；为空 → ErrGrantNoGrantableScopes。
func (s *Service) LoadGrantForIssuance(ctx context.Context, tx *gorm.DB, tenantID, grantID string, expectedVersion int) (*GrantAdmission, error) {
	if tenantID == "" || grantID == "" {
		return nil, ErrInvalidParams
	}
	var opts []dao.DaoOption
	var rawSel *gorm.DB
	if tx != nil {
		opts = txDaoOpts(tx)
		rawSel = tx
	} else {
		opts = s.daoOpts()
		rawSel = s.getter()(ctx)
	}
	scoped := dbclient.ExplicitTenantContext(ctx, tenantID)

	var grant model.OAuthGrantEntity
	err := rawSel.WithContext(scoped).Model(&model.OAuthGrantEntity{}).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND deleted_at IS NULL", grantID).
		Take(&grant).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrGrantNotFound
		}
		return nil, fmt.Errorf("svcoauthas: load grant: %w", err)
	}
	if grant.TenantID != tenantID {
		return nil, ErrGrantNotFound
	}
	if grant.Status != model.OAuthGrantStatusActive {
		return nil, ErrGrantRevoked
	}
	if expectedVersion > 0 && grant.Version != expectedVersion {
		return nil, ErrGrantVersionMismatch
	}

	// ---- 资源（全局表）：存在 / mcp / enable / verified ----
	resource, err := s.resourceDao(opts...).GetByID(ctx, grant.ResourceID)
	if err != nil {
		return nil, fmt.Errorf("svcoauthas: load resource: %w", err)
	}
	if resource == nil || resource.ResourceKind != model.APIResourceKindMCP ||
		resource.Status != model.APIResourceStatusEnable ||
		resource.VerificationStatus != model.APIResourceVerificationStatusVerified {
		return nil, ErrGrantResourceUnavailable
	}
	if resource.AppID == "" {
		return nil, ErrGrantResourceUnavailable
	}

	// ---- 绑定应用 + 应用准入（用当前租户作用域读租户订阅/用户准入） ----
	app, err := dao.NewApplicationDao(opts...).GetByID(ctx, resource.AppID)
	if err != nil {
		return nil, fmt.Errorf("svcoauthas: load application: %w", err)
	}
	if app == nil || app.Status != model.AppStatusEnable ||
		app.OwnerType != model.AppOwnerTypeTenant || app.OwnerTenantID != resource.OwnerTenantID {
		return nil, ErrGrantApplicationDenied
	}
	tenantApp, err := dao.NewTenantApplicationDao(opts...).GetByCond(scoped, &dao.TenantApplicationCond{
		TenantID: tenantID, AppID: app.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("svcoauthas: load tenant application: %w", err)
	}
	if tenantApp == nil || tenantApp.Status != model.TenantApplicationStatusEnable {
		return nil, ErrGrantApplicationDenied
	}
	userApp, err := dao.NewUserApplicationDao(opts...).GetByCond(scoped, &dao.UserApplicationCond{
		TenantID: tenantID, UserID: grant.TenantMemberID, AppID: app.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("svcoauthas: load user application: %w", err)
	}
	if userApp == nil || userApp.Status != model.UserApplicationStatusEnable {
		return nil, ErrGrantApplicationDenied
	}

	// ---- 租户成员：存在 / 启用 / 真实成员 / 属于本租户 ----
	member, err := s.userDao(opts...).GetByID(scoped, grant.TenantMemberID)
	if err != nil {
		return nil, fmt.Errorf("svcoauthas: load tenant member: %w", err)
	}
	if member == nil || member.TenantID != tenantID || !member.IsReal() || member.Status != model.UserStatusActive {
		return nil, ErrGrantMemberInactive
	}

	// ---- 资源订阅：owner 租户免订阅；其他租户必须有启用订阅 ----
	var subscription *model.TenantAPIResourceEntity
	if resource.OwnerTenantID != tenantID {
		subscription, err = s.subscriptionDao(opts...).GetByCond(scoped, &dao.TenantAPIResourceCond{
			TenantID: tenantID, ResourceID: resource.ID,
		})
		if err != nil {
			return nil, fmt.Errorf("svcoauthas: load resource subscription: %w", err)
		}
		if subscription == nil || subscription.Status != model.TenantAPIResourceStatusEnable {
			return nil, ErrGrantSubscriptionInactive
		}
	}

	// ---- scope 交集：grant.scopes ∩ 当前启用 scope ----
	// scope 行的 tenant_id 是「资源归属租户」；按 resource_id 唯一资源定位（跨租户显式声明）。
	enabledScopes, err := s.scopeDao(opts...).GetListByCond(dbclient.CrossTenantContext(ctx), &dao.APIResourceScopeCond{
		ResourceID: resource.ID, Status: model.APIResourceScopeStatusEnable,
	})
	if err != nil {
		return nil, fmt.Errorf("svcoauthas: load resource scopes: %w", err)
	}
	enabled := make(map[string]struct{}, len(enabledScopes))
	for _, sc := range enabledScopes {
		enabled[sc.Code] = struct{}{}
	}
	grantable := make(model.ScopeList, 0, len(grant.Scopes))
	stale := make(model.ScopeList, 0)
	for _, sc := range grant.Scopes {
		if _, ok := enabled[sc]; ok {
			grantable = append(grantable, sc)
		} else {
			stale = append(stale, sc)
		}
	}
	if len(grantable) == 0 {
		return nil, ErrGrantNoGrantableScopes
	}

	return &GrantAdmission{
		Grant:           &grant,
		Resource:        resource,
		Subscription:    subscription,
		GrantableScopes: grantable,
		StaleScopes:     stale,
	}, nil
}

// GetGrantForUpdate 在调用方事务内按 (tenantID, grantID) 加行锁读取 grant（未删除）。
// 供 T7/T12 在撤销 / 轮换同一事务中复用；不存在返回 ErrGrantNotFound。
func (s *Service) GetGrantForUpdate(ctx context.Context, tx *gorm.DB, tenantID, grantID string) (*model.OAuthGrantEntity, error) {
	if tenantID == "" || grantID == "" {
		return nil, ErrInvalidParams
	}
	if tx == nil {
		return nil, ErrInvalidParams
	}
	scoped := dbclient.ExplicitTenantContext(ctx, tenantID)
	var grant model.OAuthGrantEntity
	err := tx.WithContext(scoped).Model(&model.OAuthGrantEntity{}).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND deleted_at IS NULL", grantID).
		Take(&grant).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrGrantNotFound
		}
		return nil, fmt.Errorf("svcoauthas: get grant for update: %w", err)
	}
	if grant.TenantID != tenantID {
		return nil, ErrGrantNotFound
	}
	return &grant, nil
}
