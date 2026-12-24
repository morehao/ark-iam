package svcapiresource

import (
	"context"
	"sort"
	"strings"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapiresource"
	"github.com/morehao/ark-iam/pkg/audit"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
)

const (
	apiResourceNameMaxLen     = 128
	apiResourceAudienceMaxLen = 255
)

// APIResourceSvc 平台端 API 资源目录管理（平台管理员）。
type APIResourceSvc interface {
	List(ctx context.Context, req *dtoapiresource.APIResourceListReq) (*dtoapiresource.APIResourceListResp, error)
	Create(ctx context.Context, req *dtoapiresource.APIResourceCreateReq) (*dtoapiresource.APIResourceCreateResp, error)
	Update(ctx context.Context, req *dtoapiresource.APIResourceUpdateReq) error
}

type apiResourceSvc struct {
	db gormdao.DBGetter
}

var _ APIResourceSvc = (*apiResourceSvc)(nil)

func NewAPIResourceSvc(db gormdao.DBGetter) APIResourceSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &apiResourceSvc{db: db}
}

func (svc *apiResourceSvc) resourceDao() *dao.APIResourceDao {
	return dao.NewAPIResourceDao(dao.WithDBGetter(svc.db))
}

// List 平台端 API 资源列表（全局、按 name 排序）。
func (svc *apiResourceSvc) List(ctx context.Context, req *dtoapiresource.APIResourceListReq) (*dtoapiresource.APIResourceListResp, error) {
	if req.Status != "" && req.Status != model.APIResourceStatusEnable && req.Status != model.APIResourceStatusDisable {
		return nil, code.GetError(code.APIResourceStatusInvalidError)
	}
	cond := &dao.APIResourceCond{Name: req.Name, Status: req.Status}
	list, err := svc.resourceDao().GetListByCond(ctx, cond)
	if err != nil {
		glog.Errorf(ctx, "[svcapiResource.List] dao GetListByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.APIResourceListError)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].Audience < list[j].Audience
	})
	appNameByID, err := svc.appNames(ctx, list)
	if err != nil {
		return nil, code.GetError(code.APIResourceListError)
	}
	scopeCountByResource, err := svc.scopeCounts(ctx, list)
	if err != nil {
		return nil, code.GetError(code.APIResourceListError)
	}
	out := make([]dtoapiresource.APIResourceListItem, 0, len(list))
	for _, v := range list {
		out = append(out, dtoapiresource.APIResourceListItem{
			APIResourceID:      v.ID,
			Name:               v.Name,
			Audience:           v.Audience,
			AppID:              v.AppID,
			AppName:            appNameByID[v.AppID],
			Status:             v.Status,
			Builtin:            v.AppID == "",
			ResourceKind:       v.ResourceKind,
			VerificationStatus: v.VerificationStatus,
			ScopeCount:         scopeCountByResource[v.ID],
			CreatedAt:          v.CreatedAt.Unix(),
			UpdatedAt:          v.UpdatedAt.Unix(),
		})
	}
	return &dtoapiresource.APIResourceListResp{List: out, Total: int64(len(out))}, nil
}

// scopeCounts 按 resource_id 统计未删除的 scope 定义数（含停用 scope，对应前端「scope 定义」列）。
// iam_api_resource_scope 是租户表（tenant_id=资源归属租户）→ 平台列表必须显式跨租户读取，
// 否则会因缺少/错配作用域 fail-closed 或漏计其他租户资源的 scope。
func (svc *apiResourceSvc) scopeCounts(ctx context.Context, list model.APIResourceEntityList) (map[string]int, error) {
	counts := make(map[string]int, len(list))
	ids := make([]string, 0, len(list))
	for _, v := range list {
		if v.ID != "" {
			ids = append(ids, v.ID)
		}
	}
	if len(ids) == 0 {
		return counts, nil
	}
	scopes, err := dao.NewAPIResourceScopeDao(dao.WithDBGetter(svc.db)).GetListByCond(
		dbclient.CrossTenantContext(ctx), &dao.APIResourceScopeCond{ResourceIDs: ids})
	if err != nil {
		glog.Errorf(ctx, "[svcapiResource.scopeCounts] dao APIResourceScope GetListByCond fail, err:%v", err)
		return nil, err
	}
	for _, sc := range scopes {
		counts[sc.ResourceID]++
	}
	return counts, nil
}

func (svc *apiResourceSvc) appNames(ctx context.Context, list model.APIResourceEntityList) (map[string]string, error) {
	ids := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, v := range list {
		if v.AppID != "" && !seen[v.AppID] {
			seen[v.AppID] = true
			ids = append(ids, v.AppID)
		}
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	apps, err := dao.NewApplicationDao(dao.WithDBGetter(svc.db)).GetListByCond(ctx, &dao.ApplicationCond{IDs: ids})
	if err != nil {
		glog.Errorf(ctx, "[svcapiResource.appNames] dao application GetListByCond fail, err:%v", err)
		return nil, err
	}
	out := make(map[string]string, len(apps))
	for _, app := range apps {
		out[app.ID] = app.Name
	}
	return out, nil
}

// Create 创建平台 API 资源。audience 全局唯一（含软删行）；appID 必须非空——app-less 资源
// 只能由内置种子写入。audience / appID 创建后不可改。
func (svc *apiResourceSvc) Create(ctx context.Context, req *dtoapiresource.APIResourceCreateReq) (*dtoapiresource.APIResourceCreateResp, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > apiResourceNameMaxLen {
		return nil, code.GetError(code.APIResourceParamInvalidError)
	}
	if strings.TrimSpace(req.Audience) == "" || len([]rune(req.Audience)) > apiResourceAudienceMaxLen {
		return nil, code.GetError(code.APIResourceParamInvalidError)
	}
	if req.AppID == "" {
		return nil, code.GetError(code.APIResourceAppRequiredError)
	}
	status := model.APIResourceStatusEnable
	if req.Status != "" {
		if req.Status != model.APIResourceStatusEnable && req.Status != model.APIResourceStatusDisable {
			return nil, code.GetError(code.APIResourceStatusInvalidError)
		}
		status = req.Status
	}
	app, err := dao.NewApplicationDao(dao.WithDBGetter(svc.db)).GetByID(ctx, req.AppID)
	if err != nil {
		glog.Errorf(ctx, "[svcapiResource.Create] dao application GetByID fail, err:%v, appID:%s", err, req.AppID)
		return nil, code.GetError(code.APIResourceCreateError)
	}
	if app == nil {
		return nil, code.GetError(code.APIResourceParamInvalidError)
	}
	exists, err := svc.audienceExistsIncludingDeleted(ctx, req.Audience)
	if err != nil {
		glog.Errorf(ctx, "[svcapiResource.Create] audience exists check fail, err:%v", err)
		return nil, code.GetError(code.APIResourceCreateError)
	}
	if exists {
		return nil, code.GetError(code.APIResourceAudienceConflictError)
	}

	entity := &model.APIResourceEntity{
		AppID:     req.AppID,
		Audience:  req.Audience,
		Name:      req.Name,
		Status:    status,
		CreatedBy: req.Operator.UserID,
		UpdatedBy: req.Operator.UserID,
	}
	if err := svc.resourceDao().Insert(ctx, entity); err != nil {
		// 并发下唯一索引兜底：撞 audience → 明确冲突错误。
		if ok, _ := svc.audienceExistsIncludingDeleted(ctx, req.Audience); ok {
			return nil, code.GetError(code.APIResourceAudienceConflictError)
		}
		glog.Errorf(ctx, "[svcapiResource.Create] dao Insert fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.APIResourceCreateError)
	}
	audit.WriteAudit(ctx, audit.AuditEntry{
		Action:     model.AuditActionAPIResourceCreate,
		Result:     model.AuditResultSuccess,
		TargetType: model.AuditTargetTypeAPIResource,
		TargetID:   entity.ID,
		Detail:     gutil.ToJsonString(map[string]any{"audience": entity.Audience, "appID": entity.AppID, "name": entity.Name}),
		Operator:   req.Operator,
	})
	return &dtoapiresource.APIResourceCreateResp{APIResourceID: entity.ID}, nil
}

// audienceExistsIncludingDeleted 检查 audience 是否被占用（**含软删行**：全表唯一，软删不释放）。
func (svc *apiResourceSvc) audienceExistsIncludingDeleted(ctx context.Context, audience string) (bool, error) {
	list, err := svc.resourceDao().GetListByCond(ctx, &dao.APIResourceCond{
		BaseCond: &gormdao.BaseCond{IsDelete: true},
		Audience: audience,
	})
	if err != nil {
		return false, err
	}
	return len(list) > 0, nil
}

// Update 改名/状态。audience 与 appID 创建后不可改：传入且与现值不同 → 报错。
func (svc *apiResourceSvc) Update(ctx context.Context, req *dtoapiresource.APIResourceUpdateReq) error {
	entity, err := svc.resourceDao().GetByID(ctx, req.APIResourceID)
	if err != nil {
		glog.Errorf(ctx, "[svcapiResource.Update] dao GetByID fail, err:%v, id:%s", err, req.APIResourceID)
		return code.GetError(code.APIResourceUpdateError)
	}
	if entity == nil {
		return code.GetError(code.APIResourceNotExistError)
	}
	if req.Audience != nil && *req.Audience != entity.Audience {
		return code.GetError(code.APIResourceImmutableError)
	}
	if req.AppID != nil && *req.AppID != entity.AppID {
		return code.GetError(code.APIResourceImmutableError)
	}
	fields := make([]string, 0, 3)
	updated := &model.APIResourceEntity{UpdatedBy: req.Operator.UserID}
	fields = append(fields, "updated_by")
	if req.Name != "" {
		name := strings.TrimSpace(req.Name)
		if name == "" || len([]rune(name)) > apiResourceNameMaxLen {
			return code.GetError(code.APIResourceParamInvalidError)
		}
		updated.Name = name
		fields = append(fields, "name")
	}
	if req.Status != "" {
		if req.Status != model.APIResourceStatusEnable && req.Status != model.APIResourceStatusDisable {
			return code.GetError(code.APIResourceStatusInvalidError)
		}
		updated.Status = req.Status
		fields = append(fields, "status")
	}
	if err := dao.UpdateFields(ctx, svc.resourceDao().Dao, req.APIResourceID, updated, fields...); err != nil {
		glog.Errorf(ctx, "[svcapiResource.Update] UpdateFields fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return code.GetError(code.APIResourceUpdateError)
	}
	audit.WriteAudit(ctx, audit.AuditEntry{
		Action:     model.AuditActionAPIResourceUpdate,
		Result:     model.AuditResultSuccess,
		TargetType: model.AuditTargetTypeAPIResource,
		TargetID:   entity.ID,
		Detail:     gutil.ToJsonString(map[string]any{"name": updated.Name, "status": updated.Status}),
		Operator:   req.Operator,
	})
	return nil
}
