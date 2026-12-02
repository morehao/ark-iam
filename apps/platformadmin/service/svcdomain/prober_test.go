package svcdomain

import (
	"context"

	"github.com/morehao/ark-iam/pkg/core/domainauto"
)

// fakeProber 是就绪实测探针的测试替身：对任意 host 返回单个「已认证」入口，供 TLSReady 门禁通过。
type fakeProber struct {
	certNotAfter int64
}

func (f fakeProber) Probe(_ context.Context, host string) ([]domainauto.EntryProbe, error) {
	na := f.certNotAfter
	if na == 0 {
		na = 4102444800 // 2100-01-01
	}
	return []domainauto.EntryProbe{
		{EntryPath: "/oidc", TargetInstance: "inst-1", TenantPin: "", RouteEpoch: 0, CertFingerprint: "ab:cd:ef", NotAfter: na, Authenticated: true},
	}, nil
}

// setFakeProber 给 svc 注入通过的 fake prober（测试用）。
func setFakeProber(svc DomainSvc) DomainSvc {
	svc.(*domainSvc).SetReadinessProber(fakeProber{})
	return svc
}
