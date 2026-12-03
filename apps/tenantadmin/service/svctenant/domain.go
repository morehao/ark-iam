package svctenant

import (
	"context"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
)

// DomainSvc 租户端域名/证书**只读**查询（v3 §5.6）：仅回本租户域名状态，不含自助建域。
type DomainSvc interface {
	PageList(ctx context.Context, req *dtotenant.DomainPageListReq) (*dtotenant.DomainPageListResp, error)
}

type domainSvc struct {
	db gormdao.DBGetter
}

var _ DomainSvc = (*domainSvc)(nil)

// NewDomainSvc 构造租户端域名只读服务。
func NewDomainSvc(db gormdao.DBGetter) DomainSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &domainSvc{db: db}
}

// PageList 只读分页本租户域名（强制本租户作用域，绝不跨租户）。
func (svc *domainSvc) PageList(ctx context.Context, req *dtotenant.DomainPageListReq) (*dtotenant.DomainPageListResp, error) {
	tenantID := dbclient.TenantIDFromContext(ctx)
	cond := &dao.DomainCond{
		BaseCond: &gormdao.BaseCond{Page: req.Page, PageSize: req.PageSize},
		TenantID: tenantID,
		Status:   model.DomainStatus(req.Status),
	}
	repo := dao.NewDomainDao(dao.WithDBGetter(svc.db))
	list, total, err := repo.GetPageListByCond(ctx, cond)
	if err != nil {
		glog.Errorf(ctx, "[svctenant.DomainPageList] GetPageListByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.DomainGetPageListError)
	}
	items := make([]dtotenant.DomainListItem, 0, len(list))
	for i := range list {
		items = append(items, toDomainListItem(&list[i]))
	}
	return &dtotenant.DomainPageListResp{List: items, Total: total}, nil
}

func toDomainListItem(d *model.DomainEntity) dtotenant.DomainListItem {
	item := dtotenant.DomainListItem{
		ID: d.ID, Domain: d.Domain, DomainRole: string(d.DomainRole), DomainUsage: string(d.DomainUsage),
		Status: string(d.Status), CertStatus: string(d.CertStatus),
		CreatedAt: d.CreatedAt.Unix(), UpdatedAt: d.UpdatedAt.Unix(),
	}
	if d.CertNotAfter != nil {
		item.CertNotAfter = ptrInt64(d.CertNotAfter.Unix())
	}
	if d.VerifiedAt != nil {
		item.VerifiedAt = ptrInt64(d.VerifiedAt.Unix())
	}
	if d.TLSReadyAt != nil {
		item.TLSReadyAt = ptrInt64(d.TLSReadyAt.Unix())
	}
	return item
}

func ptrInt64(v int64) *int64 { return &v }
