package svctenant

import (
	"testing"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/testutil"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// TestDomainPageListScoped 租户端只读查询只回本租户域名，且带 cert 状态（v3 §5.6/T9）。
func TestDomainPageListScoped(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.DomainEntity{})
	seed := func(tenant, id, host string, cert model.DomainCertStatus) {
		d := &model.DomainEntity{TenantID: tenant, Domain: host, DomainRole: model.DomainRolePrimary, DomainUsage: model.DomainUsageLogin, Status: model.DomainStatusActive, CertStatus: cert}
		d.ID = id
		if err := db.WithContext(dbclient.ExplicitTenantContext(t.Context(), tenant)).Create(d).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	seed("t1", "d1", "a.example.com", model.DomainCertStatusReady)
	seed("t2", "d2", "b.example.com", model.DomainCertStatusNone)

	svc := NewDomainSvc(nil)
	ctx := requestCtx(newTestTenantCtx("t1", "u1"))
	resp, err := svc.PageList(ctx, &dtotenant.DomainPageListReq{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("PageList: %v", err)
	}
	if resp.Total != 1 || len(resp.List) != 1 {
		t.Fatalf("scope: want 1 domain for t1, got total=%d len=%d", resp.Total, len(resp.List))
	}
	if resp.List[0].Domain != "a.example.com" || resp.List[0].CertStatus != string(model.DomainCertStatusReady) {
		t.Fatalf("unexpected item: %+v", resp.List[0])
	}
	if resp.List[0].CreatedAt <= 0 {
		t.Fatalf("createdAt should be >0")
	}
}

var _ = gorm.ErrRecordNotFound
