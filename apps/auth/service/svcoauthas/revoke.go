package svcoauthas

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RevokeFilter 一次撤销要匹配的 grant 条件（至少一个非空）。
//
// TenantID 非空且非 cross-tenant 时，租户作用域随 ctx 显式声明；cross-tenant
// 仅用于平台兜底 / 个人中心（按 person 维度）等明确的自然人级/平台级操作。
type RevokeFilter struct {
	GrantID        string
	TenantID       string
	PersonID       string
	ClientID       string
	ResourceID     string
	TenantMemberID string
}

// RevokeResult 一次撤销命中的计数（幂等：已撤销的 grant 不重复计数、不重复 +version）。
type RevokeResult struct {
	RevokedGrants        int64
	RevokedRefreshTokens int64
	RevokedAccessTokens  int64
}

type revokeOptions struct {
	crossTenant  bool
	requireMatch bool
	detail       map[string]any
}

// RevokeGrant 按条撤销一个 grant（租户作用域，调用方已通过租户/对象级校验）。
//
// 幂等：已 revoked 的行不再 +version；grant 不存在返回 ErrGrantNotFound。
func (s *Service) RevokeGrant(ctx context.Context, tenantID, grantID string, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any) (RevokeResult, error) {
	if tenantID == "" || grantID == "" || !validRevokedBy(revokedBy) {
		return RevokeResult{}, ErrInvalidParams
	}
	var result RevokeResult
	err := s.withTransaction(ctx, func(tx *gorm.DB) error {
		r, err := s.revokeGrantsTx(ctx, tx, RevokeFilter{TenantID: tenantID, GrantID: grantID}, revokedBy, operator,
			revokeOptions{requireMatch: true, detail: detail})
		result = r
		return err
	})
	return result, err
}

// RevokeGrantInTx 在调用方事务内撤销单个 grant（T7/T12 的 token 撤销端点用；行锁 + 刷族
// 停用 + access 存根删除都在调用方事务内）。已 revoked 幂等；不存在返回 ErrGrantNotFound。
func (s *Service) RevokeGrantInTx(ctx context.Context, tx *gorm.DB, tenantID, grantID string, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any) (RevokeResult, error) {
	if tx == nil || tenantID == "" || grantID == "" || !validRevokedBy(revokedBy) {
		return RevokeResult{}, ErrInvalidParams
	}
	return s.revokeGrantsTx(ctx, tx, RevokeFilter{TenantID: tenantID, GrantID: grantID}, revokedBy, operator,
		revokeOptions{requireMatch: true, detail: detail})
}

// RevokeGrantsByResource 按资源整体撤销某租户下该资源的全部 active grant（revokedBy 由调用方指定）。
// 幂等；resourceID 为空返回 ErrInvalidParams。
func (s *Service) RevokeGrantsByResource(ctx context.Context, tenantID, resourceID string, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any) (RevokeResult, error) {
	if tenantID == "" || resourceID == "" || !validRevokedBy(revokedBy) {
		return RevokeResult{}, ErrInvalidParams
	}
	var result RevokeResult
	err := s.withTransaction(ctx, func(tx *gorm.DB) error {
		r, err := s.revokeGrantsTx(ctx, tx, RevokeFilter{TenantID: tenantID, ResourceID: resourceID}, revokedBy, operator,
			revokeOptions{detail: detail})
		result = r
		return err
	})
	return result, err
}

// RevokeGrantsByMember 成员离职 / 被移除时撤销该成员在本租户的全部 active grant
// （revokedBy=member_removed）。幂等。
func (s *Service) RevokeGrantsByMember(ctx context.Context, tenantID, tenantMemberID string, operator objidentity.Operator) (RevokeResult, error) {
	if tenantID == "" || tenantMemberID == "" {
		return RevokeResult{}, ErrInvalidParams
	}
	var result RevokeResult
	err := s.withTransaction(ctx, func(tx *gorm.DB) error {
		r, err := s.revokeGrantsTx(ctx, tx, RevokeFilter{TenantID: tenantID, TenantMemberID: tenantMemberID},
			model.OAuthGrantRevokedByMemberRemoved, operator, revokeOptions{})
		result = r
		return err
	})
	return result, err
}

// RevokeGrantsByFilter 平台兜底撤销：跨租户按条件（tenantID / personID / clientID / resourceID）
// 批量撤销 active grant。至少一个条件非空，否则 ErrRevokeConditionRequired。
func (s *Service) RevokeGrantsByFilter(ctx context.Context, filter RevokeFilter, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any) (RevokeResult, error) {
	if filter.TenantID == "" && filter.PersonID == "" && filter.ClientID == "" && filter.ResourceID == "" && filter.GrantID == "" {
		return RevokeResult{}, ErrRevokeConditionRequired
	}
	if !validRevokedBy(revokedBy) {
		return RevokeResult{}, ErrInvalidParams
	}
	var result RevokeResult
	err := s.withTransaction(ctx, func(tx *gorm.DB) error {
		r, err := s.revokeGrantsTx(ctx, tx, filter, revokedBy, operator, revokeOptions{crossTenant: true, detail: detail})
		result = r
		return err
	})
	return result, err
}

// RevokeByRequestID 按协议族 requestID 撤销其所属 grant（全部 refresh 族 + access 存根）。
//
// requestID 是全局唯一协议键（iam_oauth_grant_request.request_id），协议撤销入口通常没有
// 具体租户作用域；方法内显式声明跨租户作用域按唯一键反查，再做撤销。
func (s *Service) RevokeByRequestID(ctx context.Context, requestID string, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any) (RevokeResult, error) {
	if requestID == "" || !validRevokedBy(revokedBy) {
		return RevokeResult{}, ErrInvalidParams
	}
	var result RevokeResult
	err := s.withTransaction(ctx, func(tx *gorm.DB) error {
		r, err := s.revokeByRequestIDTx(ctx, tx, requestID, revokedBy, operator, detail)
		result = r
		return err
	})
	return result, err
}

// RevokeByRequestIDInTx 在调用方事务内按 requestID 撤销 grant（T7/T12 撤销端点用）。
func (s *Service) RevokeByRequestIDInTx(ctx context.Context, tx *gorm.DB, requestID string, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any) (RevokeResult, error) {
	if tx == nil || requestID == "" || !validRevokedBy(revokedBy) {
		return RevokeResult{}, ErrInvalidParams
	}
	return s.revokeByRequestIDTx(ctx, tx, requestID, revokedBy, operator, detail)
}

func (s *Service) revokeByRequestIDTx(ctx context.Context, tx *gorm.DB, requestID string, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any) (RevokeResult, error) {
	var mapping model.OAuthGrantRequestEntity
	err := tx.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.OAuthGrantRequestEntity{}).
		Where("request_id = ?", requestID).
		Take(&mapping).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return RevokeResult{}, ErrGrantNotFound
		}
		return RevokeResult{}, fmt.Errorf("svcoauthas: lookup grant request by requestID: %w", err)
	}
	return s.revokeGrantsTx(ctx, tx, RevokeFilter{GrantID: mapping.GrantID}, revokedBy, operator,
		revokeOptions{crossTenant: true, requireMatch: true, detail: detail})
}

// revokeGrantsTx 是撤销的唯一实现：行锁 → 幂等判定 → grant 置 revoked/version+1 →
// 同 grant 全部 refresh 族 active=disable → 删除该 grant 的 access token 存根 → 逐 grant 写审计。
// 所有写都必须落在同一事务（由调用方提供 tx）。
func (s *Service) revokeGrantsTx(ctx context.Context, tx *gorm.DB, filter RevokeFilter, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, opts revokeOptions) (RevokeResult, error) {
	var result RevokeResult
	scopeCtx := ctx
	if opts.crossTenant {
		scopeCtx = dbclient.CrossTenantContext(ctx)
	} else {
		if filter.TenantID == "" {
			return result, ErrInvalidParams
		}
		scopeCtx = dbclient.ExplicitTenantContext(ctx, filter.TenantID)
	}

	q := tx.WithContext(scopeCtx).Model(&model.OAuthGrantEntity{}).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("deleted_at IS NULL")
	if filter.TenantID != "" {
		q = q.Where("tenant_id = ?", filter.TenantID)
	}
	if filter.GrantID != "" {
		q = q.Where("id = ?", filter.GrantID)
	}
	if filter.PersonID != "" {
		q = q.Where("person_id = ?", filter.PersonID)
	}
	if filter.ClientID != "" {
		q = q.Where("client_id = ?", filter.ClientID)
	}
	if filter.ResourceID != "" {
		q = q.Where("resource_id = ?", filter.ResourceID)
	}
	if filter.TenantMemberID != "" {
		q = q.Where("tenant_member_id = ?", filter.TenantMemberID)
	}
	var grants model.OAuthGrantEntityList
	if err := q.Order("id ASC").Find(&grants).Error; err != nil {
		return result, fmt.Errorf("svcoauthas: lock grants for revoke: %w", err)
	}
	if len(grants) == 0 {
		if opts.requireMatch {
			return result, ErrGrantNotFound
		}
		return result, nil
	}

	grantDao := s.grantDao(txDaoOpts(tx)...)
	refreshDao := dao.NewOAuthRefreshTokenDao(txDaoOpts(tx)...)
	now := time.Now()

	for i := range grants {
		g := &grants[i]
		if g.Status != model.OAuthGrantStatusActive {
			continue // 幂等：已撤销不重复计数、不重复 +version
		}
		newVersion := g.Version + 1
		upd := &model.OAuthGrantEntity{
			Status:    model.OAuthGrantStatusRevoked,
			Version:   newVersion,
			RevokedAt: &now,
			RevokedBy: revokedBy,
			UpdatedBy: operator.UserID,
		}
		if err := dao.UpdateFields(scopeCtx, grantDao.Dao, g.ID, upd,
			"status", "version", "revoked_at", "revoked_by", "updated_by"); err != nil {
			return result, fmt.Errorf("svcoauthas: update grant to revoked: %w", err)
		}

		// 同一 grant 的全部刷新族 active=disable（按 grant_id 覆盖轮换出的全部 token）。
		disabled, err := refreshDao.DisableByGrantID(scopeCtx, g.ID)
		if err != nil {
			return result, fmt.Errorf("svcoauthas: disable refresh family: %w", err)
		}

		// 该 grant 关联的 requestID → 删除 access token 存根（撤销后 introspection 立即 inactive）。
		var requestIDs []string
		if err := tx.WithContext(scopeCtx).Model(&model.OAuthGrantRequestEntity{}).
			Where("grant_id = ?", g.ID).
			Pluck("request_id", &requestIDs).Error; err != nil {
			return result, fmt.Errorf("svcoauthas: load grant requestIDs: %w", err)
		}
		accessQ := tx.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.OAuthAccessTokenEntity{})
		if len(requestIDs) > 0 {
			accessQ = accessQ.Where("grant_id = ? OR request_id IN ?", g.ID, requestIDs)
		} else {
			accessQ = accessQ.Where("grant_id = ?", g.ID)
		}
		delAccess := accessQ.Delete(&model.OAuthAccessTokenEntity{})
		if delAccess.Error != nil {
			return result, fmt.Errorf("svcoauthas: delete access tokens: %w", delAccess.Error)
		}

		result.RevokedGrants++
		result.RevokedRefreshTokens += disabled
		result.RevokedAccessTokens += delAccess.RowsAffected

		detail := make(map[string]any, len(opts.detail)+10)
		for k, v := range opts.detail {
			detail[k] = v
		}
		detail["grantID"] = g.ID
		detail["tenantID"] = g.TenantID
		detail["personID"] = g.PersonID
		detail["tenantMemberID"] = g.TenantMemberID
		detail["clientID"] = g.ClientID
		detail["clientKind"] = g.ClientKind
		detail["resourceID"] = g.ResourceID
		detail["scopes"] = []string(g.Scopes)
		detail["consentVersion"] = newVersion
		detail["revokedBy"] = revokedBy
		s.recordAuditWithGetter(ctx, txGetter(tx), AuditEvent{
			Action:     model.AuditActionOAuthGrantRevoke,
			TargetType: model.AuditTargetTypeOAuthGrant,
			TargetID:   g.ID,
			TenantID:   g.TenantID,
			ClientID:   g.ClientID,
			Detail:     detail,
			Operator:   operator,
		})
	}
	return result, nil
}

func validRevokedBy(by model.OAuthGrantRevokedBy) bool {
	switch by {
	case model.OAuthGrantRevokedByUser, model.OAuthGrantRevokedByTenant,
		model.OAuthGrantRevokedByPlatform, model.OAuthGrantRevokedByResource,
		model.OAuthGrantRevokedByMemberRemoved:
		return true
	default:
		return false
	}
}
