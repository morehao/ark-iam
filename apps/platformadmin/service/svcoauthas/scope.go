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
	"gorm.io/gorm"
)

// APIScopeSvc 平台台 API 资源 scope 定义管理（/v1/platform/api-resources/{resourceID}/scopes）。
//
// 平台可管理任意 API 资源（既有 api 资源 / 租户 MCP 资源）的 scope 定义。
// scope 行的 tenant_id = 资源归属租户（owner_tenant_id）；平台以显式跨租户作用域读写，
// 并始终带 resource_id 条件（资源唯一归属一个 owner，不跨租户误伤）。
// 停用/删除 scope 时同事务把该 code 从所有租户 active grant 移除并 version+1。
type APIScopeSvc interface {
	List(ctx context.Context, req *dtooauthas.APIScopeListReq) (*dtooauthas.APIScopeListResp, error)
	Create(ctx context.Context, req *dtooauthas.APIScopeCreateReq) (*dtooauthas.APIScopeCreateResp, error)
	Update(ctx context.Context, req *dtooauthas.APIScopeUpdateReq) error
	Delete(ctx context.Context, req *dtooauthas.APIScopeDeleteReq) error
}

type apiScopeSvc struct {
	db gormdao.DBGetter
}

var _ APIScopeSvc = (*apiScopeSvc)(nil)

func NewAPIScopeSvc(db gormdao.DBGetter) APIScopeSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &apiScopeSvc{db: db}
}

func (svc *apiScopeSvc) scopeDao() *dao.APIResourceScopeDao {
	return dao.NewAPIResourceScopeDao(dao.WithDBGetter(svc.db))
}

func platformScopeItemOf(e model.APIResourceScopeEntity) dtooauthas.APIScopeItem {
	return dtooauthas.APIScopeItem{
		ScopeID:     e.ID,
		ResourceID:  e.ResourceID,
		Code:        e.Code,
		Name:        e.Name,
		Description: e.Description,
		Status:      e.Status,
		CreatedAt:   unixOrZero(e.CreatedAt),
		UpdatedAt:   unixOrZero(e.UpdatedAt),
	}
}

// scopeCond 平台读 scope 的统一条件：跨租户显式作用域 + 资源归属租户 + resource_id。
func scopeCond(res *model.APIResourceEntity, extra func(*dao.APIResourceScopeCond)) *dao.APIResourceScopeCond {
	c := &dao.APIResourceScopeCond{
		BaseCond:   &gormdao.BaseCond{OrderField: "code ASC, id ASC"},
		TenantID:   res.OwnerTenantID,
		ResourceID: res.ID,
	}
	if extra != nil {
		extra(c)
	}
	return c
}

// List 资源 scope 定义列表（含停用）。
func (svc *apiScopeSvc) List(ctx context.Context, req *dtooauthas.APIScopeListReq) (*dtooauthas.APIScopeListResp, error) {
	crossCtx := dbclient.CrossTenantContext(ctx)
	res, err := loadAnyResource(crossCtx, svc.db, req.ResourceID)
	if err != nil {
		if err == errScopeResourceNotFound {
			return nil, code.GetError(code.OAuthResourceNotExistError)
		}
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.List] load resource fail, err:%v", err)
		return nil, code.GetError(code.OAuthScopeGetListError)
	}
	rows, err := svc.scopeDao().GetListByCond(crossCtx, scopeCond(res, nil))
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.List] dao fail, err:%v, resourceID:%s", err, res.ID)
		return nil, code.GetError(code.OAuthScopeGetListError)
	}
	items := make([]dtooauthas.APIScopeItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, platformScopeItemOf(row))
	}
	return &dtooauthas.APIScopeListResp{List: items, Total: int64(len(items))}, nil
}

// Create 新增 scope 定义（code 资源内唯一；受每资源 scope 配额限制）。
func (svc *apiScopeSvc) Create(ctx context.Context, req *dtooauthas.APIScopeCreateReq) (*dtooauthas.APIScopeCreateResp, error) {
	crossCtx := dbclient.CrossTenantContext(ctx)
	res, err := loadAnyResource(crossCtx, svc.db, req.ResourceID)
	if err != nil {
		if err == errScopeResourceNotFound {
			return nil, code.GetError(code.OAuthResourceNotExistError)
		}
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.Create] load resource fail, err:%v", err)
		return nil, code.GetError(code.OAuthScopeCreateError)
	}
	scopeCode := strings.TrimSpace(req.Code)
	if !validScopeCode(scopeCode) {
		return nil, code.GetError(code.OAuthScopeParamInvalidError)
	}
	name := trimText(req.Name)
	if runeLen(name) > 64 {
		return nil, code.GetError(code.OAuthScopeParamInvalidError)
	}
	desc := trimText(req.Description)
	if runeLen(desc) > 256 {
		return nil, code.GetError(code.OAuthScopeParamInvalidError)
	}
	existing, err := svc.scopeDao().GetByResourceAndCode(crossCtx, res.ID, scopeCode)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.Create] check code fail, err:%v", err)
		return nil, code.GetError(code.OAuthScopeCreateError)
	}
	if existing != nil {
		return nil, code.GetError(code.OAuthScopeCodeConflictError)
	}
	quota := LoadQuota(ctx, svc.db)
	count, err := svc.scopeDao().CountByCond(crossCtx, scopeCond(res, nil))
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.Create] count scopes fail, err:%v", err)
		return nil, code.GetError(code.OAuthScopeCreateError)
	}
	if count >= int64(quota.MaxScopesPerResource) {
		return nil, code.GetError(code.OAuthScopeQuotaExceededError)
	}
	entity := &model.APIResourceScopeEntity{
		TenantID: res.OwnerTenantID, ResourceID: res.ID, Code: scopeCode,
		Name: name, Description: desc, Status: model.APIResourceScopeStatusEnable,
		CreatedBy: req.Operator.UserID, UpdatedBy: req.Operator.UserID,
	}
	if err := svc.scopeDao().Insert(crossCtx, entity); err != nil {
		if ok, _ := svc.scopeDao().GetByResourceAndCode(crossCtx, res.ID, scopeCode); ok != nil {
			return nil, code.GetError(code.OAuthScopeCodeConflictError)
		}
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.Create] insert fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthScopeCreateError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthScopeCreate, TargetType: model.AuditTargetTypeAPIResourceScope,
		TargetID: entity.ID, TenantID: res.OwnerTenantID, Operator: req.Operator,
		Detail: map[string]any{"scopeID": entity.ID, "resourceID": res.ID, "code": entity.Code, "name": entity.Name, "actorRole": "platform_admin"},
	})
	return &dtooauthas.APIScopeCreateResp{ScopeID: entity.ID}, nil
}

// Update 编辑 / 启停 scope（code 不可改）。停用 → 同事务收缩所有租户 active grant 并 version+1。
func (svc *apiScopeSvc) Update(ctx context.Context, req *dtooauthas.APIScopeUpdateReq) error {
	crossCtx := dbclient.CrossTenantContext(ctx)
	res, err := loadAnyResource(crossCtx, svc.db, req.ResourceID)
	if err != nil {
		if err == errScopeResourceNotFound {
			return code.GetError(code.OAuthResourceNotExistError)
		}
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.Update] load resource fail, err:%v", err)
		return code.GetError(code.OAuthScopeUpdateError)
	}
	entity, err := svc.loadScope(crossCtx, res, req.ScopeID)
	if err != nil {
		return err
	}
	name := trimText(req.Name)
	if runeLen(name) > 64 {
		return code.GetError(code.OAuthScopeParamInvalidError)
	}
	desc := trimText(req.Description)
	if runeLen(desc) > 256 {
		return code.GetError(code.OAuthScopeParamInvalidError)
	}
	status := req.Status
	if status == "" {
		status = entity.Status
	}
	if status != model.APIResourceScopeStatusEnable && status != model.APIResourceScopeStatusDisable {
		return code.GetError(code.OAuthScopeParamInvalidError)
	}
	var affected int64
	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		txGetter := func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }
		txOpts := []dao.DaoOption{dao.WithDBGetter(txGetter)}
		scopeDao := dao.NewAPIResourceScopeDao(txOpts...)
		if err := dao.UpdateFields(crossCtx, scopeDao.Dao, entity.ID, &model.APIResourceScopeEntity{
			Name: name, Description: desc, Status: status, UpdatedBy: req.Operator.UserID,
		}, "name", "description", "status", "updated_by"); err != nil {
			return err
		}
		if status == model.APIResourceScopeStatusDisable {
			n, err := shrinkScopeFromGrantsTx(ctx, tx, res.ID, entity.Code, req.Operator.UserID)
			if err != nil {
				return err
			}
			affected = n
		}
		writeAudit(ctx, txGetter, auditEvent{
			Action: model.AuditActionOAuthScopeUpdate, TargetType: model.AuditTargetTypeAPIResourceScope,
			TargetID: entity.ID, TenantID: res.OwnerTenantID, Operator: req.Operator,
			Detail: map[string]any{"scopeID": entity.ID, "resourceID": res.ID, "code": entity.Code, "name": name, "status": status, "affectedGrants": affected, "actorRole": "platform_admin"},
		})
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.Update] transaction fail, err:%v, scopeID:%s", txErr, req.ScopeID)
		return code.GetError(code.OAuthScopeUpdateError)
	}
	return nil
}

// Delete 软删 scope 并同事务收缩所有租户 active grant 的 scopes、version+1。
func (svc *apiScopeSvc) Delete(ctx context.Context, req *dtooauthas.APIScopeDeleteReq) error {
	crossCtx := dbclient.CrossTenantContext(ctx)
	res, err := loadAnyResource(crossCtx, svc.db, req.ResourceID)
	if err != nil {
		if err == errScopeResourceNotFound {
			return code.GetError(code.OAuthResourceNotExistError)
		}
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.Delete] load resource fail, err:%v", err)
		return code.GetError(code.OAuthScopeDeleteError)
	}
	entity, err := svc.loadScope(crossCtx, res, req.ScopeID)
	if err != nil {
		if err == errScopeNotFound {
			return code.GetError(code.OAuthScopeNotExistError)
		}
		return err
	}
	var affected int64
	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		txGetter := func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }
		txOpts := []dao.DaoOption{dao.WithDBGetter(txGetter)}
		scopeDao := dao.NewAPIResourceScopeDao(txOpts...)
		n, err := shrinkScopeFromGrantsTx(ctx, tx, res.ID, entity.Code, req.Operator.UserID)
		if err != nil {
			return err
		}
		affected = n
		if err := scopeDao.Delete(crossCtx, entity.ID, req.Operator.UserID); err != nil {
			return err
		}
		writeAudit(ctx, txGetter, auditEvent{
			Action: model.AuditActionOAuthScopeDelete, TargetType: model.AuditTargetTypeAPIResourceScope,
			TargetID: entity.ID, TenantID: res.OwnerTenantID, Operator: req.Operator,
			Detail: map[string]any{"scopeID": entity.ID, "resourceID": res.ID, "code": entity.Code, "affectedGrants": affected, "actorRole": "platform_admin"},
		})
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.APIScope.Delete] transaction fail, err:%v, scopeID:%s", txErr, req.ScopeID)
		return code.GetError(code.OAuthScopeDeleteError)
	}
	return nil
}

func (svc *apiScopeSvc) loadScope(crossCtx context.Context, res *model.APIResourceEntity, scopeID string) (*model.APIResourceScopeEntity, error) {
	entity, err := svc.scopeDao().GetByCond(crossCtx, scopeCond(res, func(c *dao.APIResourceScopeCond) {
		c.BaseCond = &gormdao.BaseCond{ID: scopeID}
	}))
	if err != nil {
		glog.Errorf(crossCtx, "[svcoauthasPlatform.APIScope.loadScope] dao fail, err:%v, scopeID:%s", err, scopeID)
		return nil, code.GetError(code.OAuthScopeGetListError)
	}
	if entity == nil || entity.ResourceID != res.ID {
		return nil, errScopeNotFound
	}
	return entity, nil
}
