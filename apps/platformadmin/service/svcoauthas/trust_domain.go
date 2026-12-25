package svcoauthas

import (
	"context"
	"strings"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
)

// TrustDomainSvc 平台信任域管理（/v1/platform/oauth-trust-domains）。
//
// iam_oauth_trust_domain 是全局表（无 tenant_id，skip list）；唯一键 (domain, purpose)
// 为部分唯一（软删后可重建）。用途：cimd（CIMD 来源域白名单）/ resource（资源共享域）。
type TrustDomainSvc interface {
	PageList(ctx context.Context, req *dtooauthas.TrustDomainListReq) (*dtooauthas.TrustDomainListResp, error)
	Detail(ctx context.Context, req *dtooauthas.TrustDomainDetailReq) (*dtooauthas.TrustDomainItem, error)
	Create(ctx context.Context, req *dtooauthas.TrustDomainCreateReq) (*dtooauthas.TrustDomainCreateResp, error)
	Update(ctx context.Context, req *dtooauthas.TrustDomainUpdateReq) error
	UpdateStatus(ctx context.Context, req *dtooauthas.TrustDomainStatusUpdateReq) error
	Delete(ctx context.Context, req *dtooauthas.TrustDomainDeleteReq) error
}

type trustDomainSvc struct {
	db gormdao.DBGetter
}

var _ TrustDomainSvc = (*trustDomainSvc)(nil)

func NewTrustDomainSvc(db gormdao.DBGetter) TrustDomainSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &trustDomainSvc{db: db}
}

func (svc *trustDomainSvc) dao() *dao.OAuthTrustDomainDao {
	return dao.NewOAuthTrustDomainDao(dao.WithDBGetter(svc.db))
}

func trustDomainItemOf(e model.OAuthTrustDomainEntity) dtooauthas.TrustDomainItem {
	return dtooauthas.TrustDomainItem{
		TrustDomainID: e.ID,
		Domain:        e.Domain,
		Purpose:       e.Purpose,
		Status:        e.Status,
		VerifiedBy:    e.VerifiedBy,
		Note:          e.Note,
		CreatedAt:     unixOrZero(e.CreatedAt),
		UpdatedAt:     unixOrZero(e.UpdatedAt),
	}
}

// PageList 平台信任域列表（可按 domain 关键字模糊筛选）。
func (svc *trustDomainSvc) PageList(ctx context.Context, req *dtooauthas.TrustDomainListReq) (*dtooauthas.TrustDomainListResp, error) {
	page, pageSize := normalizePage(req.Page, req.PageSize)
	cond := &dao.OAuthTrustDomainCond{
		BaseCond: &gormdao.BaseCond{Page: page, PageSize: pageSize, OrderField: "created_at DESC, id DESC"},
	}
	if kw := strings.TrimSpace(req.Keyword); kw != "" {
		cond.OrConditions = []gormdao.OrCond{
			{CondGroups: []gormdao.OrCondGroup{{Query: "domain LIKE ?", Args: []any{"%" + kw + "%"}}}},
		}
	}
	rows, total, err := svc.dao().GetPageListByCond(ctx, cond)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.PageList] dao fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthTrustDomainGetPageListError)
	}
	items := make([]dtooauthas.TrustDomainItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, trustDomainItemOf(row))
	}
	return &dtooauthas.TrustDomainListResp{List: items, Total: total}, nil
}

// Detail 平台信任域详情（不存在 → NotExist）。
func (svc *trustDomainSvc) Detail(ctx context.Context, req *dtooauthas.TrustDomainDetailReq) (*dtooauthas.TrustDomainItem, error) {
	entity, err := svc.dao().GetByID(ctx, req.TrustDomainID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.Detail] dao fail, err:%v, id:%s", err, req.TrustDomainID)
		return nil, code.GetError(code.OAuthTrustDomainParamInvalidError)
	}
	if entity == nil {
		return nil, code.GetError(code.OAuthTrustDomainNotExistError)
	}
	item := trustDomainItemOf(*entity)
	return &item, nil
}

// Create 新增信任域（(domain, purpose) 唯一，未删行冲突 → Conflict）。
func (svc *trustDomainSvc) Create(ctx context.Context, req *dtooauthas.TrustDomainCreateReq) (*dtooauthas.TrustDomainCreateResp, error) {
	domain, ok := normalizeTrustDomain(req.Domain)
	if !ok || !validTrustDomainPurpose(req.Purpose) {
		return nil, code.GetError(code.OAuthTrustDomainParamInvalidError)
	}
	verifiedBy := trimText(req.VerifiedBy)
	note := trimText(req.Note)
	if runeLen(verifiedBy) > 128 || runeLen(note) > 256 {
		return nil, code.GetError(code.OAuthTrustDomainParamInvalidError)
	}
	existing, err := svc.dao().GetByDomainAndPurpose(ctx, domain, req.Purpose)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.Create] lookup fail, err:%v", err)
		return nil, code.GetError(code.OAuthTrustDomainCreateError)
	}
	if existing != nil {
		return nil, code.GetError(code.OAuthTrustDomainConflictError)
	}
	entity := &model.OAuthTrustDomainEntity{
		Domain: domain, Purpose: req.Purpose, Status: model.OAuthTrustDomainStatusEnable,
		VerifiedBy: verifiedBy, Note: note,
		CreatedBy: req.Operator.UserID, UpdatedBy: req.Operator.UserID,
	}
	if err := svc.dao().Insert(ctx, entity); err != nil {
		if ok, _ := svc.dao().GetByDomainAndPurpose(ctx, domain, req.Purpose); ok != nil {
			return nil, code.GetError(code.OAuthTrustDomainConflictError)
		}
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.Create] insert fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthTrustDomainCreateError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthTrustDomainCreate, TargetType: model.AuditTargetTypeOAuthTrustDomain,
		TargetID: entity.ID, Operator: req.Operator,
		Detail: map[string]any{"trustDomainID": entity.ID, "domain": entity.Domain, "purpose": entity.Purpose, "status": entity.Status, "actorRole": "platform_admin"},
	})
	return &dtooauthas.TrustDomainCreateResp{TrustDomainID: entity.ID}, nil
}

// Update 编辑信任域（domain / purpose / verifiedBy / note）；(domain, purpose) 不可与其他行冲突。
func (svc *trustDomainSvc) Update(ctx context.Context, req *dtooauthas.TrustDomainUpdateReq) error {
	entity, err := svc.dao().GetByID(ctx, req.TrustDomainID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.Update] load fail, err:%v, id:%s", err, req.TrustDomainID)
		return code.GetError(code.OAuthTrustDomainUpdateError)
	}
	if entity == nil {
		return code.GetError(code.OAuthTrustDomainNotExistError)
	}
	domain, ok := normalizeTrustDomain(req.Domain)
	if !ok || !validTrustDomainPurpose(req.Purpose) {
		return code.GetError(code.OAuthTrustDomainParamInvalidError)
	}
	verifiedBy := trimText(req.VerifiedBy)
	note := trimText(req.Note)
	if runeLen(verifiedBy) > 128 || runeLen(note) > 256 {
		return code.GetError(code.OAuthTrustDomainParamInvalidError)
	}
	if domain != entity.Domain || req.Purpose != entity.Purpose {
		other, err := svc.dao().GetByDomainAndPurpose(ctx, domain, req.Purpose)
		if err != nil {
			glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.Update] lookup conflict fail, err:%v", err)
			return code.GetError(code.OAuthTrustDomainUpdateError)
		}
		if other != nil && other.ID != entity.ID {
			return code.GetError(code.OAuthTrustDomainConflictError)
		}
	}
	if err := dao.UpdateFields(ctx, svc.dao().Dao, entity.ID, &model.OAuthTrustDomainEntity{
		Domain: domain, Purpose: req.Purpose, VerifiedBy: verifiedBy, Note: note, UpdatedBy: req.Operator.UserID,
	}, "domain", "purpose", "verified_by", "note", "updated_by"); err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.Update] UpdateFields fail, err:%v", err)
		return code.GetError(code.OAuthTrustDomainUpdateError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthTrustDomainUpdate, TargetType: model.AuditTargetTypeOAuthTrustDomain,
		TargetID: entity.ID, Operator: req.Operator,
		Detail: map[string]any{"trustDomainID": entity.ID, "domain": domain, "purpose": req.Purpose, "actorRole": "platform_admin"},
	})
	return nil
}

// UpdateStatus 启停信任域（enable/disable）。
func (svc *trustDomainSvc) UpdateStatus(ctx context.Context, req *dtooauthas.TrustDomainStatusUpdateReq) error {
	if !validTrustDomainStatus(req.Status) {
		return code.GetError(code.OAuthTrustDomainParamInvalidError)
	}
	entity, err := svc.dao().GetByID(ctx, req.TrustDomainID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.UpdateStatus] load fail, err:%v", err)
		return code.GetError(code.OAuthTrustDomainStatusUpdateError)
	}
	if entity == nil {
		return code.GetError(code.OAuthTrustDomainNotExistError)
	}
	if entity.Status == req.Status {
		return nil
	}
	if err := dao.UpdateFields(ctx, svc.dao().Dao, entity.ID, &model.OAuthTrustDomainEntity{
		Status: req.Status, UpdatedBy: req.Operator.UserID,
	}, "status", "updated_by"); err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.UpdateStatus] UpdateFields fail, err:%v", err)
		return code.GetError(code.OAuthTrustDomainStatusUpdateError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthTrustDomainUpdate, TargetType: model.AuditTargetTypeOAuthTrustDomain,
		TargetID: entity.ID, Operator: req.Operator,
		Detail: map[string]any{"trustDomainID": entity.ID, "domain": entity.Domain, "purpose": entity.Purpose, "status": req.Status, "actorRole": "platform_admin"},
	})
	return nil
}

// Delete 软删信任域（软删后同 (domain, purpose) 可重建）。
func (svc *trustDomainSvc) Delete(ctx context.Context, req *dtooauthas.TrustDomainDeleteReq) error {
	entity, err := svc.dao().GetByID(ctx, req.TrustDomainID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.Delete] load fail, err:%v", err)
		return code.GetError(code.OAuthTrustDomainDeleteError)
	}
	if entity == nil {
		return code.GetError(code.OAuthTrustDomainNotExistError)
	}
	if err := svc.dao().Delete(ctx, entity.ID, req.Operator.UserID); err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.TrustDomain.Delete] delete fail, err:%v", err)
		return code.GetError(code.OAuthTrustDomainDeleteError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthTrustDomainDelete, TargetType: model.AuditTargetTypeOAuthTrustDomain,
		TargetID: entity.ID, Operator: req.Operator,
		Detail: map[string]any{"trustDomainID": entity.ID, "domain": entity.Domain, "purpose": entity.Purpose, "actorRole": "platform_admin"},
	})
	return nil
}
