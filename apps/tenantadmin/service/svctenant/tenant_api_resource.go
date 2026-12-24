package svctenant

import (
	"context"
	"strings"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
)

// TenantAPIResourceSvc 租户端「可授权 API 资源目录」只读服务。
type TenantAPIResourceSvc interface {
	List(ctx context.Context, req *dtotenant.TenantAPIResourceListReq) (*dtotenant.TenantAPIResourceListResp, error)
}

type tenantAPIResourceSvc struct {
	db gormdao.DBGetter
}

var _ TenantAPIResourceSvc = (*tenantAPIResourceSvc)(nil)

func NewTenantAPIResourceSvc(db gormdao.DBGetter) TenantAPIResourceSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &tenantAPIResourceSvc{db: db}
}

// List 返回本租户可授权资源目录：启用资源；app-bound 只展示本租户订阅且可用的应用；
// app-less 只包含内置租户域资源。按 name 排序。
func (svc *tenantAPIResourceSvc) List(ctx context.Context, req *dtotenant.TenantAPIResourceListReq) (*dtotenant.TenantAPIResourceListResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.APIResourceListError); err != nil {
		return nil, err
	}
	if req.Status != "" && req.Status != model.APIResourceStatusEnable && req.Status != model.APIResourceStatusDisable {
		return nil, code.GetError(code.APIResourceStatusInvalidError)
	}
	catalog, err := loadTenantAPIResourceCatalog(ctx, svc.db, dbclient.TenantIDFromContext(ctx))
	if err != nil {
		glog.Errorf(ctx, "[svctenantAPIResource.List] load catalog fail, err:%v", err)
		return nil, code.GetError(code.APIResourceListError)
	}
	list := make([]dtotenant.TenantAPIResourceItem, 0, len(catalog))
	for _, res := range catalog {
		if req.Name != "" && !strings.Contains(strings.ToLower(res.Name), strings.ToLower(req.Name)) {
			continue
		}
		if req.Status != "" && res.Status != req.Status {
			continue
		}
		list = append(list, dtotenant.TenantAPIResourceItem{
			ResourceID:         res.ResourceID,
			Name:               res.Name,
			Audience:           res.Audience,
			AppID:              res.AppID,
			AppName:            res.AppName,
			Status:             res.Status,
			Builtin:            res.Builtin,
			ResourceKind:       res.ResourceKind,
			VerificationStatus: res.VerificationStatus,
		})
	}
	return &dtotenant.TenantAPIResourceListResp{List: list, Total: int64(len(list))}, nil
}
