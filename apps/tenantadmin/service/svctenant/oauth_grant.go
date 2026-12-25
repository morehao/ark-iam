package svctenant

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
)

// TenantOAuthGrantSvc 租户台授权记录管理（/v1/tenant/oauth-grants）。
//
// 租户维度由 ctx 的租户作用域强制（租户插件注入 WHERE tenant_id = ?），所有按 ID 的
// 读取/撤销都先经租户作用域再判存在 → 跨租户 ID 一律按 NotExist（不泄露存在性）。
type TenantOAuthGrantSvc interface {
	PageList(ctx context.Context, req *dtotenant.TenantOAuthGrantListReq) (*dtotenant.TenantOAuthGrantListResp, error)
	Detail(ctx context.Context, req *dtotenant.TenantOAuthGrantDetailReq) (*dtotenant.TenantOAuthGrantDetailResp, error)
	Revoke(ctx context.Context, req *dtotenant.TenantOAuthGrantRevokeReq) (*dtotenant.TenantOAuthGrantRevokeResp, error)
	RevokeByResource(ctx context.Context, req *dtotenant.TenantOAuthGrantRevokeByResourceReq) (*dtotenant.TenantOAuthGrantRevokeResp, error)
}

type tenantOAuthGrantSvc struct {
	db gormdao.DBGetter
}

var _ TenantOAuthGrantSvc = (*tenantOAuthGrantSvc)(nil)

func NewTenantOAuthGrantSvc(db gormdao.DBGetter) TenantOAuthGrantSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &tenantOAuthGrantSvc{db: db}
}

func (svc *tenantOAuthGrantSvc) grantDao() *dao.OAuthGrantDao {
	return dao.NewOAuthGrantDao(dao.WithDBGetter(svc.db))
}

// PageList 本租户授权记录（含已撤销；按 last_granted_at 倒序）。
func (svc *tenantOAuthGrantSvc) PageList(ctx context.Context, req *dtotenant.TenantOAuthGrantListReq) (*dtotenant.TenantOAuthGrantListResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthGrantGetPageListError); err != nil {
		return nil, err
	}
	if !validTenantGrantStatus(req.Status) {
		return nil, code.GetError(code.OAuthGrantParamInvalidError)
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	if tenantID == "" {
		return nil, code.GetError(code.OAuthGrantGetPageListError)
	}
	page, pageSize := normalizeTenantOAuthPage(req.Page, req.PageSize)
	cond := &dao.OAuthGrantCond{
		BaseCond: &gormdao.BaseCond{
			Page:       page,
			PageSize:   pageSize,
			OrderField: "last_granted_at DESC, id DESC",
		},
		TenantID:   tenantID,
		ResourceID: strings.TrimSpace(req.ResourceID),
		Status:     req.Status,
	}
	if kw := strings.TrimSpace(req.Keyword); kw != "" {
		cond.OrConditions = tenantGrantKeywordOr(kw)
	}
	list, total, err := svc.grantDao().GetPageListByCond(ctx, cond)
	if err != nil {
		glog.Errorf(ctx, "[svctenantOAuthGrant.PageList] dao GetPageListByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthGrantGetPageListError)
	}
	items, err := enrichTenantOAuthGrants(ctx, svc.db, list)
	if err != nil {
		glog.Errorf(ctx, "[svctenantOAuthGrant.PageList] enrich fail, err:%v", err)
		return nil, code.GetError(code.OAuthGrantGetPageListError)
	}
	return &dtotenant.TenantOAuthGrantListResp{List: items, Total: total}, nil
}

// Detail 本租户授权详情（含关联协议 requestID）。跨租户 grantID 经租户插件过滤后不可见 → NotExist。
func (svc *tenantOAuthGrantSvc) Detail(ctx context.Context, req *dtotenant.TenantOAuthGrantDetailReq) (*dtotenant.TenantOAuthGrantDetailResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthGrantGetDetailError); err != nil {
		return nil, err
	}
	if req.GrantID == "" {
		return nil, code.GetError(code.OAuthGrantParamInvalidError)
	}
	grant, err := svc.grantDao().GetByID(ctx, req.GrantID)
	if err != nil {
		glog.Errorf(ctx, "[svctenantOAuthGrant.Detail] dao GetByID fail, err:%v, grantID:%s", err, req.GrantID)
		return nil, code.GetError(code.OAuthGrantGetDetailError)
	}
	if grant == nil {
		return nil, code.GetError(code.OAuthGrantNotExistError)
	}
	items, err := enrichTenantOAuthGrants(ctx, svc.db, model.OAuthGrantEntityList{*grant})
	if err != nil {
		glog.Errorf(ctx, "[svctenantOAuthGrant.Detail] enrich fail, err:%v", err)
		return nil, code.GetError(code.OAuthGrantGetDetailError)
	}
	reqList, err := dao.NewOAuthGrantRequestDao(dao.WithDBGetter(svc.db)).GetListByCond(ctx, &dao.OAuthGrantRequestCond{GrantID: grant.ID})
	if err != nil {
		glog.Errorf(ctx, "[svctenantOAuthGrant.Detail] load requestIDs fail, err:%v", err)
		return nil, code.GetError(code.OAuthGrantGetDetailError)
	}
	requestIDs := make([]string, 0, len(reqList))
	for _, r := range reqList {
		requestIDs = append(requestIDs, r.RequestID)
	}
	sort.Strings(requestIDs)
	if requestIDs == nil {
		requestIDs = []string{}
	}
	return &dtotenant.TenantOAuthGrantDetailResp{TenantOAuthGrantItem: items[0], RequestIDs: requestIDs}, nil
}

// Revoke 租户管理员按条撤销（revokedBy=tenant）。幂等：已撤销仍返回成功（计数 0）；
// 跨租户/不存在 → NotExist。
func (svc *tenantOAuthGrantSvc) Revoke(ctx context.Context, req *dtotenant.TenantOAuthGrantRevokeReq) (*dtotenant.TenantOAuthGrantRevokeResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthGrantRevokeError); err != nil {
		return nil, err
	}
	if req.GrantID == "" {
		return nil, code.GetError(code.OAuthGrantParamInvalidError)
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := revokeTenantGrants(ctx, svc.db, tenantRevokeFilter{TenantID: tenantID, GrantID: req.GrantID},
		model.OAuthGrantRevokedByTenant, req.Operator, map[string]any{"source": "tenant_admin"}, tenantRevokeOptions{requireMatch: true})
	if err != nil {
		if errors.Is(err, errTenantGrantNotFound) {
			return nil, code.GetError(code.OAuthGrantNotExistError)
		}
		glog.Errorf(ctx, "[svctenantOAuthGrant.Revoke] revoke fail, err:%v, grantID:%s", err, req.GrantID)
		return nil, code.GetError(code.OAuthGrantRevokeError)
	}
	return &dtotenant.TenantOAuthGrantRevokeResp{
		RevokedGrants:        res.RevokedGrants,
		RevokedRefreshTokens: res.RevokedRefreshTokens,
	}, nil
}

// RevokeByResource 按资源整体撤销本租户全部 active grant（revokedBy=tenant）。
// 仅影响当前租户；其他租户对同一资源的授权不受影响。
func (svc *tenantOAuthGrantSvc) RevokeByResource(ctx context.Context, req *dtotenant.TenantOAuthGrantRevokeByResourceReq) (*dtotenant.TenantOAuthGrantRevokeResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthGrantRevokeError); err != nil {
		return nil, err
	}
	resourceID := strings.TrimSpace(req.ResourceID)
	if resourceID == "" {
		return nil, code.GetError(code.OAuthGrantParamInvalidError)
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := revokeTenantGrants(ctx, svc.db, tenantRevokeFilter{TenantID: tenantID, ResourceID: resourceID},
		model.OAuthGrantRevokedByTenant, req.Operator, map[string]any{"source": "tenant_by_resource"}, tenantRevokeOptions{})
	if err != nil {
		glog.Errorf(ctx, "[svctenantOAuthGrant.RevokeByResource] revoke fail, err:%v, resourceID:%s", err, resourceID)
		return nil, code.GetError(code.OAuthGrantRevokeError)
	}
	return &dtotenant.TenantOAuthGrantRevokeResp{
		RevokedGrants:        res.RevokedGrants,
		RevokedRefreshTokens: res.RevokedRefreshTokens,
	}, nil
}
