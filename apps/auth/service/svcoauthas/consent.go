package svcoauthas

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ConsentParams 一次同意（approve）写 grant 的入参。
//
// 调用方（T7/T12 同意 POST 处理器）必须从服务端授权事务取 resource / scopes /
// tenant / member；页面传入的 scope 不得扩大授权。
type ConsentParams struct {
	Issuer         string
	ClientID       string
	ClientKind     model.OAuthClientKind
	PersonID       string
	TenantID       string
	TenantMemberID string
	ResourceID     string
	Scopes         model.ScopeList
	Operator       objidentity.Operator
}

// WriteConsentGrant 写一次用户同意（agree）后的 grant：同一唯一键只增改同一行。
//
//   - 首次同意：新建 grant（status=active、version=1、scopes=并集）；
//   - 已有 active 行且同意范围有新增：同一行 scopes=并集、version+1、last_granted_at=now；
//   - 已有 active 行且范围未变：同一行仅更新 last_granted_at / tenant_member_id（不改 version）；
//   - 已 revoked 行重新同意：同一行 status=active、version+1、清空 revoked_at / revoked_by、
//     scopes=并集（旧权限不会自动恢复，以本次同意范围为准）。
//
// tx 非 nil 时在调用方事务内执行（同意写 grant 与换码/发码的边界由 T7/T12 决定）；
// tx 为 nil 时本方法自行开事务。PG 上对已有 grant 行 SELECT ... FOR UPDATE 串行化。
//
// 每次调用写一条 consent.approve 审计（带新 version；client_id_hash 由 RecordAudit 处理）。
func (s *Service) WriteConsentGrant(ctx context.Context, tx *gorm.DB, p ConsentParams) (*model.OAuthGrantEntity, error) {
	if p.TenantID == "" || p.PersonID == "" || p.ClientID == "" || p.ResourceID == "" ||
		p.ClientKind == "" || p.Issuer == "" {
		return nil, ErrInvalidParams
	}
	switch p.ClientKind {
	case model.OAuthClientKindRegistered, model.OAuthClientKindCIMD:
	default:
		return nil, ErrInvalidParams
	}
	scopes := mergeScopes(nil, p.Scopes)
	if len(scopes) == 0 {
		return nil, ErrInvalidParams
	}
	if p.TenantMemberID == "" {
		return nil, ErrInvalidParams
	}
	if tx == nil {
		var out *model.OAuthGrantEntity
		err := s.withTransaction(ctx, func(tx *gorm.DB) error {
			var err error
			out, err = s.writeConsentGrantTx(ctx, tx, p, scopes)
			return err
		})
		if err != nil {
			return nil, err
		}
		return out, nil
	}
	return s.writeConsentGrantTx(ctx, tx, p, scopes)
}

func (s *Service) writeConsentGrantTx(ctx context.Context, tx *gorm.DB, p ConsentParams, scopes model.ScopeList) (*model.OAuthGrantEntity, error) {
	scoped := dbclient.ExplicitTenantContext(ctx, p.TenantID)
	opts := txDaoOpts(tx)
	grantDao := s.grantDao(opts...)

	now := time.Now()
	var existing model.OAuthGrantEntity
	err := tx.WithContext(scoped).Model(&model.OAuthGrantEntity{}).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("issuer = ? AND tenant_id = ? AND person_id = ? AND client_kind = ? AND client_id = ? AND resource_id = ? AND deleted_at IS NULL",
			p.Issuer, p.TenantID, p.PersonID, p.ClientKind, p.ClientID, p.ResourceID).
		Take(&existing).Error

	switch {
	case err == nil:
		merged := mergeScopes(existing.Scopes, p.Scopes)
		changed := len(merged) != len(existing.Scopes)
		reactivated := existing.Status != model.OAuthGrantStatusActive
		version := existing.Version
		if changed || reactivated {
			version++
		}
		updated := &model.OAuthGrantEntity{
			Scopes:         merged,
			Status:         model.OAuthGrantStatusActive,
			Version:        version,
			LastGrantedAt:  now,
			TenantMemberID: p.TenantMemberID,
			RevokedAt:      nil,
			RevokedBy:      model.OAuthGrantRevokedBy(""),
			UpdatedBy:      p.Operator.UserID,
		}
		if err := dao.UpdateFields(scoped, grantDao.Dao, existing.ID, updated,
			"scopes", "status", "version", "last_granted_at", "tenant_member_id",
			"revoked_at", "revoked_by", "updated_by"); err != nil {
			return nil, fmt.Errorf("svcoauthas: update grant on consent: %w", err)
		}
		existing.Scopes = merged
		existing.Status = model.OAuthGrantStatusActive
		existing.Version = version
		existing.LastGrantedAt = now
		existing.TenantMemberID = p.TenantMemberID
		existing.RevokedAt = nil
		existing.RevokedBy = ""
		existing.UpdatedBy = p.Operator.UserID
		existing.UpdatedAt = now
		s.recordConsentAudit(ctx, txGetter(tx), &existing, p, version, changed, reactivated)
		return &existing, nil

	case errors.Is(err, gorm.ErrRecordNotFound):
		entity := &model.OAuthGrantEntity{
			Issuer:         p.Issuer,
			ClientID:       p.ClientID,
			ClientKind:     p.ClientKind,
			PersonID:       p.PersonID,
			TenantID:       p.TenantID,
			TenantMemberID: p.TenantMemberID,
			ResourceID:     p.ResourceID,
			Scopes:         scopes,
			Status:         model.OAuthGrantStatusActive,
			Version:        1,
			GrantedAt:      now,
			LastGrantedAt:  now,
			CreatedBy:      p.Operator.UserID,
			UpdatedBy:      p.Operator.UserID,
		}
		if err := grantDao.Insert(scoped, entity); err != nil {
			return nil, fmt.Errorf("svcoauthas: insert grant on consent: %w", err)
		}
		s.recordConsentAudit(ctx, txGetter(tx), entity, p, 1, true, false)
		return entity, nil

	default:
		return nil, fmt.Errorf("svcoauthas: lock grant on consent: %w", err)
	}
}

func (s *Service) recordConsentAudit(ctx context.Context, getter gormdao.DBGetter, grant *model.OAuthGrantEntity, p ConsentParams, version int, changed, reactivated bool) {
	s.recordAuditWithGetter(ctx, getter, AuditEvent{
		Action:     model.AuditActionConsentApprove,
		TargetType: model.AuditTargetTypeOAuthGrant,
		TargetID:   grant.ID,
		TenantID:   grant.TenantID,
		ClientID:   grant.ClientID,
		Operator:   p.Operator,
		Detail: map[string]any{
			"decision":       "approve",
			"grantID":        grant.ID,
			"issuer":         grant.Issuer,
			"clientID":       grant.ClientID,
			"clientKind":     grant.ClientKind,
			"personID":       grant.PersonID,
			"tenantID":       grant.TenantID,
			"memberID":       grant.TenantMemberID,
			"resourceID":     grant.ResourceID,
			"scopes":         []string(grant.Scopes),
			"consentVersion": version,
			"scopeChanged":   changed,
			"reactivated":    reactivated,
		},
	})
}

// mergeScopes 按原顺序合并两批 scope 并去空白/去重（并集；保序）。
func mergeScopes(base, add model.ScopeList) model.ScopeList {
	seen := make(map[string]struct{}, len(base)+len(add))
	out := make(model.ScopeList, 0, len(base)+len(add))
	for _, list := range []model.ScopeList{base, add} {
		for _, raw := range list {
			code := strings.TrimSpace(raw)
			if code == "" {
				continue
			}
			if _, ok := seen[code]; ok {
				continue
			}
			seen[code] = struct{}{}
			out = append(out, code)
		}
	}
	return out
}
