package svctenant

import (
	"context"
	"strings"
	"unicode"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
	"gorm.io/gorm"
)

// McpScopeSvc 租户台资源 scope 定义管理（/v1/tenant/mcp-resources/{resourceID}/scopes）。
//
// 重点语义（V1 §7.3 / A3）：
//   - 同一资源下 code 唯一（部分唯一索引 iam_uk_api_resource_scope）；
//   - 停用/删除 scope → 同事务把所有租户 active grant 的 scopes 去掉该 code 并 version+1
//     （旧 grant 不能恢复已停用权限，下一次换码/刷新实时准入拿不到该 scope）；
//   - code 创建后不可改（DTO 不接收 code 更新）。
type McpScopeSvc interface {
	List(ctx context.Context, req *dtotenant.McpScopeListReq) (*dtotenant.McpScopeListResp, error)
	Create(ctx context.Context, req *dtotenant.McpScopeCreateReq) (*dtotenant.McpScopeCreateResp, error)
	Update(ctx context.Context, req *dtotenant.McpScopeUpdateReq) error
	Delete(ctx context.Context, req *dtotenant.McpScopeDeleteReq) error
}

type mcpScopeSvc struct {
	db gormdao.DBGetter
}

var _ McpScopeSvc = (*mcpScopeSvc)(nil)

func NewMcpScopeSvc(db gormdao.DBGetter) McpScopeSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &mcpScopeSvc{db: db}
}

func (svc *mcpScopeSvc) scopeDao() *dao.APIResourceScopeDao {
	return dao.NewAPIResourceScopeDao(dao.WithDBGetter(svc.db))
}

// validScopeCode scope token：1–64 字节、无空白（如 orders:read）。
func validScopeCode(code string) bool {
	if code == "" || len(code) > 64 {
		return false
	}
	for _, r := range code {
		if unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// List 某资源的 scope 定义列表（含停用；按 code 排序）。
func (svc *mcpScopeSvc) List(ctx context.Context, req *dtotenant.McpScopeListReq) (*dtotenant.McpScopeListResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthScopeGetListError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := authorizeOwnedMcpResource(ctx, svc.db, tenantID, req.ResourceID, code.OAuthScopeGetListError)
	if err != nil {
		return nil, err
	}
	rows, err := svc.scopeDao().GetListByCond(ctx, &dao.APIResourceScopeCond{
		BaseCond: &gormdao.BaseCond{OrderField: "code ASC, id ASC"}, ResourceID: res.ID,
	})
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpScope.List] dao GetListByCond fail, err:%v, resourceID:%s", err, res.ID)
		return nil, code.GetError(code.OAuthScopeGetListError)
	}
	items := make([]dtotenant.McpScopeItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, mcpScopeItemOf(row))
	}
	return &dtotenant.McpScopeListResp{List: items, Total: int64(len(items))}, nil
}

// Create 新增 scope 定义（code 必填、资源内唯一；每资源 scope 数受配额限制）。
func (svc *mcpScopeSvc) Create(ctx context.Context, req *dtotenant.McpScopeCreateReq) (*dtotenant.McpScopeCreateResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthScopeCreateError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := authorizeOwnedMcpResource(ctx, svc.db, tenantID, req.ResourceID, code.OAuthScopeCreateError)
	if err != nil {
		return nil, err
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
	existing, err := svc.scopeDao().GetByResourceAndCode(ctx, res.ID, scopeCode)
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpScope.Create] check code fail, err:%v, resourceID:%s, code:%s", err, res.ID, scopeCode)
		return nil, code.GetError(code.OAuthScopeCreateError)
	}
	if existing != nil {
		return nil, code.GetError(code.OAuthScopeCodeConflictError)
	}
	quota := loadOAuthQuota(ctx, svc.db)
	count, err := svc.scopeDao().CountByCond(ctx, &dao.APIResourceScopeCond{ResourceID: res.ID})
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpScope.Create] count scopes fail, err:%v", err)
		return nil, code.GetError(code.OAuthScopeCreateError)
	}
	if count >= int64(quota.MaxScopesPerResource) {
		return nil, code.GetError(code.OAuthScopeQuotaExceededError)
	}
	entity := &model.APIResourceScopeEntity{
		TenantID: tenantID, ResourceID: res.ID, Code: scopeCode, Name: name, Description: desc,
		Status:    model.APIResourceScopeStatusEnable,
		CreatedBy: req.Operator.UserID, UpdatedBy: req.Operator.UserID,
	}
	if err := svc.scopeDao().Insert(ctx, entity); err != nil {
		if ok, _ := svc.scopeExists(ctx, res.ID, scopeCode); ok {
			return nil, code.GetError(code.OAuthScopeCodeConflictError)
		}
		glog.Errorf(ctx, "[svctenantMcpScope.Create] dao Insert fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthScopeCreateError)
	}
	writeOAuthAudit(ctx, svc.db, oauthAuditEvent{
		Action: model.AuditActionOAuthScopeCreate, TargetType: model.AuditTargetTypeAPIResourceScope,
		TargetID: entity.ID, TenantID: tenantID, Operator: req.Operator,
		Detail: map[string]any{"scopeID": entity.ID, "resourceID": res.ID, "code": entity.Code, "name": entity.Name},
	})
	return &dtotenant.McpScopeCreateResp{ScopeID: entity.ID}, nil
}

// Update 编辑展示名 / 描述 / 状态（code 不可改）。停用 scope → 同事务收缩所有 active grant
// 的 scopes 并 version+1；重新启用不会恢复已收缩的旧授权。
func (svc *mcpScopeSvc) Update(ctx context.Context, req *dtotenant.McpScopeUpdateReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthScopeUpdateError); err != nil {
		return err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := authorizeOwnedMcpResource(ctx, svc.db, tenantID, req.ResourceID, code.OAuthScopeUpdateError)
	if err != nil {
		return err
	}
	entity, err := svc.loadScope(ctx, res.ID, req.ScopeID)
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
		if err := dao.UpdateFields(ctx, scopeDao.Dao, entity.ID, &model.APIResourceScopeEntity{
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
		writeOAuthAudit(ctx, txGetter, oauthAuditEvent{
			Action: model.AuditActionOAuthScopeUpdate, TargetType: model.AuditTargetTypeAPIResourceScope,
			TargetID: entity.ID, TenantID: tenantID, Operator: req.Operator,
			Detail: map[string]any{"scopeID": entity.ID, "resourceID": res.ID, "code": entity.Code, "name": name, "status": status, "affectedGrants": affected},
		})
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svctenantMcpScope.Update] transaction fail, err:%v, scopeID:%s", txErr, req.ScopeID)
		return code.GetError(code.OAuthScopeUpdateError)
	}
	return nil
}

// Delete 软删 scope 定义；同事务把该 code 从所有 active grant 移除并 version+1。
func (svc *mcpScopeSvc) Delete(ctx context.Context, req *dtotenant.McpScopeDeleteReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthScopeDeleteError); err != nil {
		return err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := authorizeOwnedMcpResource(ctx, svc.db, tenantID, req.ResourceID, code.OAuthScopeDeleteError)
	if err != nil {
		return err
	}
	entity, err := svc.loadScope(ctx, res.ID, req.ScopeID)
	if err != nil {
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
		if err := scopeDao.Delete(ctx, entity.ID, req.Operator.UserID); err != nil {
			return err
		}
		writeOAuthAudit(ctx, txGetter, oauthAuditEvent{
			Action: model.AuditActionOAuthScopeDelete, TargetType: model.AuditTargetTypeAPIResourceScope,
			TargetID: entity.ID, TenantID: tenantID, Operator: req.Operator,
			Detail: map[string]any{"scopeID": entity.ID, "resourceID": res.ID, "code": entity.Code, "affectedGrants": affected},
		})
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svctenantMcpScope.Delete] transaction fail, err:%v, scopeID:%s", txErr, req.ScopeID)
		return code.GetError(code.OAuthScopeDeleteError)
	}
	return nil
}

func (svc *mcpScopeSvc) loadScope(ctx context.Context, resourceID, scopeID string) (*model.APIResourceScopeEntity, error) {
	entity, err := svc.scopeDao().GetByCond(ctx, &dao.APIResourceScopeCond{
		BaseCond: &gormdao.BaseCond{ID: scopeID}, ResourceID: resourceID,
	})
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpScope.loadScope] dao GetByCond fail, err:%v, scopeID:%s", err, scopeID)
		return nil, code.GetError(code.OAuthScopeGetListError)
	}
	if entity == nil || entity.ResourceID != resourceID {
		return nil, code.GetError(code.OAuthScopeNotExistError)
	}
	return entity, nil
}

func (svc *mcpScopeSvc) scopeExists(ctx context.Context, resourceID, scopeCode string) (bool, error) {
	existing, err := svc.scopeDao().GetByResourceAndCode(ctx, resourceID, scopeCode)
	if err != nil {
		return false, err
	}
	return existing != nil, nil
}
