package svcoauthas

import (
	"context"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
)

// OAuthQuotaSvc 平台授权配额只读查询（/v1/platform/oauth-quota）。
type OAuthQuotaSvc interface {
	Get(ctx context.Context) (*dtooauthas.OAuthQuotaResp, error)
}

type oauthQuotaSvc struct {
	db gormdao.DBGetter
}

var _ OAuthQuotaSvc = (*oauthQuotaSvc)(nil)

func NewOAuthQuotaSvc(db gormdao.DBGetter) OAuthQuotaSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &oauthQuotaSvc{db: db}
}

// Get 返回配额（gsetting oauth.quota；未配置回退安全默认值：CIMD 50/min/域、5KB、5s；
// 每租户 200 资源、每资源 32 scope）。
func (svc *oauthQuotaSvc) Get(ctx context.Context) (*dtooauthas.OAuthQuotaResp, error) {
	defer func() {
		if r := recover(); r != nil {
			glog.Errorf(ctx, "[svcoauthasPlatform.OAuthQuota.Get] panic recovered: %v", r)
		}
	}()
	q := LoadQuota(ctx, svc.db)
	return &dtooauthas.OAuthQuotaResp{
		CIMDFetchRatePerMinute:  q.CIMDFetchRatePerMinute,
		CIMDMaxDocumentBytes:    q.CIMDMaxDocumentBytes,
		CIMDFetchTimeoutSeconds: q.CIMDFetchTimeoutSeconds,
		MaxResourcesPerTenant:   q.MaxResourcesPerTenant,
		MaxScopesPerResource:    q.MaxScopesPerResource,
	}, nil
}
