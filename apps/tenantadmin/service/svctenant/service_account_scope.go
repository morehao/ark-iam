package svctenant

import (
	"context"
	"errors"
	"sort"
	"unicode"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/audit"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const serviceAccountScopeMaxLen = 128

// ServiceAccountScopeSvc 服务账号 scope 授权管理（租户端，系统管理员门槛）。
type ServiceAccountScopeSvc interface {
	List(ctx context.Context, req *dtotenant.MachineUserScopeListReq) (dtotenant.MachineUserScopeListResp, error)
	Update(ctx context.Context, req *dtotenant.MachineUserScopeUpdateReq) error
}

type serviceAccountScopeSvc struct {
	db gormdao.DBGetter
}

var _ ServiceAccountScopeSvc = (*serviceAccountScopeSvc)(nil)

func NewServiceAccountScopeSvc(db gormdao.DBGetter) ServiceAccountScopeSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &serviceAccountScopeSvc{db: db}
}

func (svc *serviceAccountScopeSvc) loadMachineUser(ctx context.Context, tenantID, machineUserID string) (*model.UserEntity, error) {
	return (&machineUserSvc{db: svc.db}).loadMachineUser(ctx, tenantID, machineUserID)
}

// List 返回该服务账号的 scope 授权页回显：全部可授权资源 + 当前已授 scopes（未授则空数组）。
func (svc *serviceAccountScopeSvc) List(ctx context.Context, req *dtotenant.MachineUserScopeListReq) (dtotenant.MachineUserScopeListResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.ServiceAccountScopeListError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	if _, err := svc.loadMachineUser(ctx, tenantID, req.MachineUserID); err != nil {
		return nil, err
	}

	rows, err := dao.NewServiceAccountScopeDao(dao.WithDBGetter(svc.db)).ListByServiceAccount(ctx, req.MachineUserID)
	if err != nil {
		glog.Errorf(ctx, "[svcsaScope.List] dao ListByServiceAccount fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.ServiceAccountScopeListError)
	}
	scopesByResource := make(map[string][]string)
	for _, row := range rows {
		scopesByResource[row.ResourceID] = append(scopesByResource[row.ResourceID], row.Scope)
	}

	catalog, err := loadTenantAPIResourceCatalog(ctx, svc.db, tenantID)
	if err != nil {
		glog.Errorf(ctx, "[svcsaScope.List] load catalog fail, err:%v", err)
		return nil, code.GetError(code.ServiceAccountScopeListError)
	}
	scopeCatalogByResource, err := loadTenantAPIResourceScopeCatalog(ctx, svc.db, catalog)
	if err != nil {
		glog.Errorf(ctx, "[svcsaScope.List] load scope catalog fail, err:%v", err)
		return nil, code.GetError(code.ServiceAccountScopeListError)
	}
	out := make(dtotenant.MachineUserScopeListResp, 0, len(catalog))
	for _, res := range catalog {
		scopes := scopesByResource[res.ResourceID]
		if scopes == nil {
			scopes = []string{}
		}
		sort.Strings(scopes)
		scopeCatalog := scopeCatalogByResource[res.ResourceID]
		if scopeCatalog == nil {
			scopeCatalog = []dtotenant.McpScopeItem{}
		}
		out = append(out, dtotenant.MachineUserScopeItem{
			ResourceID:         res.ResourceID,
			Name:               res.Name,
			Audience:           res.Audience,
			AppID:              res.AppID,
			AppName:            res.AppName,
			Scopes:             scopes,
			ResourceKind:       res.ResourceKind,
			VerificationStatus: res.VerificationStatus,
			ScopeCatalog:       scopeCatalog,
		})
	}
	return out, nil
}

// loadTenantAPIResourceScopeCatalog 批量读取目录中 MCP 资源的 iam_api_resource_scope 目录
// （含 disabled；按 code 排序）。api 资源不返回 scope 目录（空数组，前端沿用旧手输 + 内置建议）。
//
// 该表 tenant_id = 资源归属租户（owner tenant），与当前租户可能不同（例如本租户订阅的
// 其他租户 MCP 资源），因此必须显式跨租户读（resource_id 已由目录限定，不跨资源误读）。
func loadTenantAPIResourceScopeCatalog(ctx context.Context, db gormdao.DBGetter, catalog []tenantAPIResourceCatalogItem) (map[string][]dtotenant.McpScopeItem, error) {
	out := make(map[string][]dtotenant.McpScopeItem)
	mcpIDs := make([]string, 0, len(catalog))
	for _, res := range catalog {
		if res.ResourceKind == model.APIResourceKindMCP {
			mcpIDs = append(mcpIDs, res.ResourceID)
		}
	}
	if len(mcpIDs) == 0 {
		return out, nil
	}
	rows, err := dao.NewAPIResourceScopeDao(dao.WithDBGetter(db)).GetListByCond(
		dbclient.CrossTenantContext(ctx), &dao.APIResourceScopeCond{ResourceIDs: mcpIDs})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ResourceID] = append(out[row.ResourceID], mcpScopeItemOf(row))
	}
	for id := range out {
		sortScopes(out[id])
	}
	return out, nil
}

// Update 全量替换该服务账号的 scope 授权。
//
// 事务内先 SELECT ... FOR UPDATE 锁 iam_user 的 SA 行（把并发 PUT 串行化，最终结果只等于
// 其中一个完整请求），再物理 DELETE 旧授权并 INSERT 新集合（无 tombstone）。
func (svc *serviceAccountScopeSvc) Update(ctx context.Context, req *dtotenant.MachineUserScopeUpdateReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.ServiceAccountScopeUpdateError); err != nil {
		return err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	if _, err := svc.loadMachineUser(ctx, tenantID, req.MachineUserID); err != nil {
		return err
	}

	catalog, err := loadTenantAPIResourceCatalog(ctx, svc.db, tenantID)
	if err != nil {
		glog.Errorf(ctx, "[svcsaScope.Update] load catalog fail, err:%v", err)
		return code.GetError(code.ServiceAccountScopeUpdateError)
	}
	catalogByID := make(map[string]tenantAPIResourceCatalogItem, len(catalog))
	for _, res := range catalog {
		catalogByID[res.ResourceID] = res
	}

	// 预检全量拒绝：重复 resourceID / 资源不可用 / scope 语法非法 —— 任一不过整单拒绝，零写入。
	seenResource := make(map[string]bool, len(req.Grants))
	normalized := make(map[string][]string, len(req.Grants))
	for _, grant := range req.Grants {
		if grant.ResourceID == "" || seenResource[grant.ResourceID] {
			return code.GetError(code.ServiceAccountScopeInvalidError)
		}
		seenResource[grant.ResourceID] = true
		if _, ok := catalogByID[grant.ResourceID]; !ok {
			return code.GetError(code.ServiceAccountScopeResourceInvalidError)
		}
		seenScope := make(map[string]bool, len(grant.Scopes))
		scopes := make([]string, 0, len(grant.Scopes))
		for _, scope := range grant.Scopes {
			if !isValidServiceAccountScopeToken(scope) {
				return code.GetError(code.ServiceAccountScopeInvalidError)
			}
			if seenScope[scope] {
				continue
			}
			seenScope[scope] = true
			scopes = append(scopes, scope)
		}
		sort.Strings(scopes)
		normalized[grant.ResourceID] = scopes
	}

	operatorID := req.Operator.UserID
	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		// 锁 iam_user 的 SA 行：并发 PUT 在此排队；锁内再执行 DELETE+INSERT。
		var locked model.UserEntity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND user_type = ? AND deleted_at IS NULL", req.MachineUserID, tenantID, model.UserTypeMachine).
			First(&locked).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return code.GetError(code.UserNotExistError)
			}
			return err
		}

		scopeDao := dao.NewServiceAccountScopeDao(dao.WithDBGetter(svc.db)).WithTx(tx)
		if err := scopeDao.DB(ctx).Where("tenant_id = ? AND service_account_id = ?", tenantID, req.MachineUserID).
			Delete(&model.ServiceAccountScopeEntity{}).Error; err != nil {
			return err
		}
		entities := make(model.ServiceAccountScopeEntityList, 0, len(req.Grants))
		for _, grant := range req.Grants {
			for _, scope := range normalized[grant.ResourceID] {
				entities = append(entities, model.ServiceAccountScopeEntity{
					TenantID:         tenantID,
					ServiceAccountID: req.MachineUserID,
					ResourceID:       grant.ResourceID,
					Scope:            scope,
					CreatedBy:        operatorID,
					UpdatedBy:        operatorID,
				})
			}
		}
		if len(entities) > 0 {
			if err := scopeDao.BatchInsert(ctx, entities); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		if txErr == code.GetError(code.UserNotExistError) {
			return txErr
		}
		glog.Errorf(ctx, "[svcsaScope.Update] transaction fail, err:%v, req:%s", txErr, gutil.ToJsonString(req))
		return code.GetError(code.ServiceAccountScopeUpdateError)
	}

	scopeCount := 0
	for _, grant := range req.Grants {
		scopeCount += len(normalized[grant.ResourceID])
	}
	audit.WriteAudit(ctx, audit.AuditEntry{
		Action:     model.AuditActionServiceAccountScopeUpdate,
		TenantID:   tenantID,
		Result:     model.AuditResultSuccess,
		TargetType: model.AuditTargetTypeServiceAccountScope,
		TargetID:   req.MachineUserID,
		Detail:     gutil.ToJsonString(map[string]any{"grantCount": len(req.Grants), "scopeCount": scopeCount}),
		Operator:   req.Operator,
	})
	return nil
}

// isValidServiceAccountScopeToken 校验 scope token：非空、无空白、≤128 字符。
func isValidServiceAccountScopeToken(scope string) bool {
	if scope == "" || len([]rune(scope)) > serviceAccountScopeMaxLen {
		return false
	}
	for _, r := range scope {
		if unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// loadTenantAPIResourceCatalog 返回本租户可授权的 API 资源目录（启用资源；app-bound 只展示
// 本租户订阅且可用的应用；app-less 只包含内置租户域资源），按 name 排序。
func loadTenantAPIResourceCatalog(ctx context.Context, db gormdao.DBGetter, tenantID string) ([]tenantAPIResourceCatalogItem, error) {
	resourceList, err := dao.NewAPIResourceDao(dao.WithDBGetter(db)).GetListByCond(ctx, &dao.APIResourceCond{Status: model.APIResourceStatusEnable})
	if err != nil {
		return nil, err
	}
	subList, err := dao.NewTenantApplicationDao(dao.WithDBGetter(db)).GetListByCond(ctx, &dao.TenantApplicationCond{
		TenantID: tenantID, Status: model.TenantApplicationStatusEnable,
	})
	if err != nil {
		return nil, err
	}
	subscribed := make(map[string]bool, len(subList))
	for _, sub := range subList {
		subscribed[sub.AppID] = true
	}
	appIDs := make([]string, 0, len(resourceList))
	for _, res := range resourceList {
		if res.AppID != "" {
			appIDs = append(appIDs, res.AppID)
		}
	}
	appNameByID := map[string]string{}
	appUsable := map[string]bool{}
	if len(appIDs) > 0 {
		appList, err := dao.NewApplicationDao(dao.WithDBGetter(db)).GetListByCond(ctx, &dao.ApplicationCond{IDs: appIDs})
		if err != nil {
			return nil, err
		}
		for _, app := range appList {
			appNameByID[app.ID] = app.Name
			if app.Status == model.AppStatusEnable {
				appUsable[app.ID] = true
			}
		}
	}
	out := make([]tenantAPIResourceCatalogItem, 0, len(resourceList))
	for _, res := range resourceList {
		if res.AppID != "" && (!subscribed[res.AppID] || !appUsable[res.AppID]) {
			continue
		}
		out = append(out, tenantAPIResourceCatalogItem{
			ResourceID:         res.ID,
			Name:               res.Name,
			Audience:           res.Audience,
			AppID:              res.AppID,
			AppName:            appNameByID[res.AppID],
			Status:             res.Status,
			Builtin:            res.AppID == "",
			ResourceKind:       res.ResourceKind,
			VerificationStatus: res.VerificationStatus,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Audience < out[j].Audience
	})
	return out, nil
}

type tenantAPIResourceCatalogItem struct {
	ResourceID         string
	Name               string
	Audience           string
	AppID              string
	AppName            string
	Status             model.APIResourceStatus
	Builtin            bool
	ResourceKind       model.APIResourceKind
	VerificationStatus model.APIResourceVerificationStatus
}
