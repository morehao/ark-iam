package svcapplicationclient

import (
	"testing"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapplicationclient"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
)

// TestMultiClientShareOneDIssuer AC-2：一个 D 租户只有一个 issuer，多个业务应用（客户端）以
// **不同 code + 不同 redirect_uri** 共存于同一 issuer 下——应用侧只做 redirect_uri 差异，
// issuer 由请求 ctx 统一提供（不来自 body）。断言两客户端落库后 issuer 相同、code/redirect 各异，
// 且都能按 (issuer, code) 定位（不互相覆盖，验证 (issuer, code) 唯一口径而非全局 code 唯一）。
func TestMultiClientShareOneDIssuer(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")

	// 入口中间件为 D Host 写入的 issuer（服务端可信来源，非请求 body）。
	const dIssuer = "https://tenant-d.example.com/oidc"
	reqCtx := oidcctx.WithIssuer(requestCtx(ctx), dIssuer)

	svc := NewApplicationClientSvc(nil)

	// 应用 A：redirect 指向 a.example.com。
	respA, err := svc.Create(reqCtx, &dtoapplicationclient.ApplicationClientCreateReq{
		AppID:        "",
		Code:         "app_a_web",
		Name:         "应用 A 控制台",
		RedirectURIs: []string{"https://tenant-d.example.com/a/callback"},
		Operator:     operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("Create A: %v", err)
	}
	// 应用 B：同 issuer、不同 code、不同 redirect_uri。
	respB, err := svc.Create(reqCtx, &dtoapplicationclient.ApplicationClientCreateReq{
		AppID:        "",
		Code:         "app_b_web",
		Name:         "应用 B 控制台",
		RedirectURIs: []string{"https://tenant-d.example.com/b/callback"},
		Operator:     operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("Create B: %v", err)
	}

	crossCtx := dbclient.CrossTenantContext(reqCtx)
	a, err := dao.NewApplicationClientDao().GetByID(crossCtx, respA.ApplicationClientID)
	if err != nil || a == nil {
		t.Fatalf("load A: err=%v", err)
	}
	b, err := dao.NewApplicationClientDao().GetByID(crossCtx, respB.ApplicationClientID)
	if err != nil || b == nil {
		t.Fatalf("load B: err=%v", err)
	}

	// 同一 issuer（共同绑 D 租户 issuer），code/redirect 各异。
	if a.Issuer != dIssuer || b.Issuer != dIssuer {
		t.Fatalf("两客户端都应绑定 D issuer %q，got A=%q B=%q", dIssuer, a.Issuer, b.Issuer)
	}
	if a.Code == b.Code {
		t.Fatalf("两应用应有不同 code，got 相同 %q", a.Code)
	}
	if len(a.RedirectURIs) == 0 || len(b.RedirectURIs) == 0 || a.RedirectURIs[0] == b.RedirectURIs[0] {
		t.Fatalf("两应用应有不同 redirect_uri，got A=%v B=%v", a.RedirectURIs, b.RedirectURIs)
	}

	// 按 (issuer, code) 各自定位成功（(issuer, code) 唯一口径，互不覆盖）。
	gotA, err := dao.NewApplicationClientDao().GetByCond(crossCtx, &dao.ApplicationClientCond{Issuer: dIssuer, Code: "app_a_web"})
	if err != nil || gotA == nil || gotA.ID != respA.ApplicationClientID {
		t.Fatalf("按 (issuer, code=app_a_web) 应定位到 A，err=%v got=%v", err, gotA)
	}
	gotB, err := dao.NewApplicationClientDao().GetByCond(crossCtx, &dao.ApplicationClientCond{Issuer: dIssuer, Code: "app_b_web"})
	if err != nil || gotB == nil || gotB.ID != respB.ApplicationClientID {
		t.Fatalf("按 (issuer, code=app_b_web) 应定位到 B，err=%v got=%v", err, gotB)
	}

	_ = db
}
