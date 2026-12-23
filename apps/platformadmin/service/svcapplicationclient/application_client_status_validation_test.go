package svcapplicationclient

import (
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapplicationclient"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/biz/gcontext"
	"github.com/morehao/golib/gerror"
)

// TestIsValidApplicationClientStatus 白名单本身：只认 enable/disable 与空值（空值语义为「不修改」）。
func TestIsValidApplicationClientStatus(t *testing.T) {
	for _, s := range []model.ApplicationClientStatus{"", model.ApplicationClientStatusEnable, model.ApplicationClientStatusDisable} {
		if !isValidApplicationClientStatus(s) {
			t.Fatalf("status=%q 应合法", s)
		}
	}
	for _, s := range []model.ApplicationClientStatus{"active", "inactive", "enabled", "ENABLE", "Enable", "1", "0", "on", " enable"} {
		if isValidApplicationClientStatus(s) {
			t.Fatalf("status=%q 应非法", s)
		}
	}
}

// TestApplicationClientUpdateRejectsIllegalStatus 校验白名单已接入 service 入口。
func TestApplicationClientUpdateRejectsIllegalStatus(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	entity := &model.ApplicationClientEntity{
		TenantID: "1",
		AppID:    "app1",
		Code:     "client1",
		Name:     "客户端1",
		Source:   model.ApplicationClientSourceThirdParty,
		Status:   model.ApplicationClientStatusEnable,
	}
	if err := db.Create(entity).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	ctx, _ := gin.CreateTestContext(nil)

	if ctx.Request == nil {

		ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	}
	ctx.Set(gcontext.KeyTenantID, "1")
	gincontext.SetTenantScope(ctx, gcontext.CurrentScope("1"))
	gincontext.SetTenantScope(ctx, gcontext.CurrentScope("1"))
	ctx.Set(gcontext.KeyUserID, "0")
	svc := NewApplicationClientSvc(nil)

	err := svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: entity.ID,
		Name:                "客户端1",
		Status:              "enabled",

		Operator: operatorOf(ctx)})
	if err == nil {
		t.Fatal("非法 status 应被拒绝")
	}
	if gerror.GetCode(err) != int(code.ApplicationClientUpdateError) {
		t.Fatalf("期望 ApplicationClientUpdateError, got %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), entity.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.Status != model.ApplicationClientStatusEnable {
		t.Fatalf("非法 status 不应落库, got %q", got.Status)
	}
}

// TestApplicationClientUpdateStatusEmptyMeansKeep 留空表示「不修改」，不得把状态覆盖为空串。
func TestApplicationClientUpdateStatusEmptyMeansKeep(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	entity := &model.ApplicationClientEntity{
		TenantID: "1",
		AppID:    "app1",
		Code:     "client2",
		Name:     "客户端2",
		Source:   model.ApplicationClientSourceThirdParty,
		Status:   model.ApplicationClientStatusEnable,
	}
	if err := db.Create(entity).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	ctx, _ := gin.CreateTestContext(nil)

	if ctx.Request == nil {

		ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	}
	ctx.Set(gcontext.KeyTenantID, "1")
	gincontext.SetTenantScope(ctx, gcontext.CurrentScope("1"))
	gincontext.SetTenantScope(ctx, gcontext.CurrentScope("1"))
	ctx.Set(gcontext.KeyUserID, "0")
	svc := NewApplicationClientSvc(nil)

	if err := svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: entity.ID, Name: "客户端2改名",

		Operator: operatorOf(ctx)}); err != nil {
		t.Fatalf("status 留空应允许: %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), entity.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.Status != model.ApplicationClientStatusEnable {
		t.Fatalf("留空不应覆盖状态, got %q", got.Status)
	}
	if got.Name != "客户端2改名" {
		t.Fatalf("其它字段应正常更新, got name=%q", got.Name)
	}
}

// TestIsValidApplicationClientPolicies PKCE / auth_time 两个策略白名单本身：
// 只认 enable/disable 与空值（空值表示未提供）。
func TestIsValidApplicationClientPolicies(t *testing.T) {
	for _, p := range []model.ClientPKCEPolicy{"", model.ClientPKCEPolicyEnable, model.ClientPKCEPolicyDisable} {
		if !isValidClientPKCEPolicy(p) {
			t.Fatalf("requirePKCE=%q 应合法", p)
		}
	}
	for _, p := range []model.ClientPKCEPolicy{"true", "false", "on", "off", "1", "0", "ENABLE", "Enable"} {
		if isValidClientPKCEPolicy(p) {
			t.Fatalf("requirePKCE=%q 应非法", p)
		}
	}
	for _, p := range []model.ClientAuthTimeClaimPolicy{"", model.ClientAuthTimeClaimPolicyEnable, model.ClientAuthTimeClaimPolicyDisable} {
		if !isValidClientAuthTimeClaimPolicy(p) {
			t.Fatalf("requireAuthTime=%q 应合法", p)
		}
	}
	for _, p := range []model.ClientAuthTimeClaimPolicy{"true", "false", "on", "off", "1", "0", "ENABLE", "Enable"} {
		if isValidClientAuthTimeClaimPolicy(p) {
			t.Fatalf("requireAuthTime=%q 应非法", p)
		}
	}
}

// TestApplicationClientUpdateRejectsIllegalPolicy 非法 PKCE/auth_time 策略返回功能级错误码且不落库；
// 更新时 requirePKCE 留空表示保持存量（不得省略即降级），auth_time 留空仍按原契约归一 disable。
func TestApplicationClientUpdateRejectsIllegalPolicy(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	entity := &model.ApplicationClientEntity{
		TenantID:        "1",
		AppID:           "app1",
		Code:            "client_policy",
		Name:            "策略客户端",
		Source:          model.ApplicationClientSourceThirdParty,
		Status:          model.ApplicationClientStatusEnable,
		RequirePKCE:     model.ClientPKCEPolicyEnable,
		RequireAuthTime: model.ClientAuthTimeClaimPolicyEnable,
	}
	if err := db.Create(entity).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	err := svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: entity.ID,
		Name:                "策略客户端",
		RequirePKCE:         "true",

		Operator: operatorOf(ctx)})
	if err == nil || gerror.GetCode(err) != int(code.ApplicationClientUpdateError) {
		t.Fatalf("非法 PKCE 策略应返回 ApplicationClientUpdateError, got %v", err)
	}
	err = svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: entity.ID,
		Name:                "策略客户端",
		RequireAuthTime:     "yes",

		Operator: operatorOf(ctx)})
	if err == nil || gerror.GetCode(err) != int(code.ApplicationClientUpdateError) {
		t.Fatalf("非法 auth_time 策略应返回 ApplicationClientUpdateError, got %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), entity.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.RequirePKCE != model.ClientPKCEPolicyEnable || got.RequireAuthTime != model.ClientAuthTimeClaimPolicyEnable {
		t.Fatalf("非法策略不应落库: %+v", got)
	}

	// 空串表示未提供 → requirePKCE 保持存量 enable；auth_time 仍按原契约归一 disable
	if err := svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: entity.ID,
		Name:                "策略客户端改名",

		Operator: operatorOf(ctx)}); err != nil {
		t.Fatalf("策略留空应允许: %v", err)
	}
	got, err = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), entity.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.RequirePKCE != model.ClientPKCEPolicyEnable || got.RequireAuthTime != model.ClientAuthTimeClaimPolicyDisable {
		t.Fatalf("留空时 requirePKCE 应保持 enable、auth_time 应归一 disable: %+v", got)
	}

	// 合法值可正常流转（机密客户端可显式关闭 PKCE）
	if err := svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: entity.ID,
		Name:                "策略客户端改名",
		RequirePKCE:         model.ClientPKCEPolicyDisable,
		RequireAuthTime:     model.ClientAuthTimeClaimPolicyEnable,

		Operator: operatorOf(ctx)}); err != nil {
		t.Fatalf("合法策略应允许: %v", err)
	}
	got, err = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), entity.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.RequirePKCE != model.ClientPKCEPolicyDisable || got.RequireAuthTime != model.ClientAuthTimeClaimPolicyEnable {
		t.Fatalf("合法策略应生效: %+v", got)
	}
}

// TestApplicationClientCreatePolicyDefaultsToDisable 创建未提供策略时：机密客户端 requirePKCE 默认 enable。
func TestApplicationClientCreatePolicyDefaultsToDisable(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})

	ctx := newOAuthDeleteCtx("1", "0")
	resp, err := NewApplicationClientSvc(nil).Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID: "app1", Code: "client_default", Name: "缺省策略客户端",

		Operator: operatorOf(ctx)})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), resp.ApplicationClientID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.RequirePKCE != model.ClientPKCEPolicyEnable || got.RequireAuthTime != model.ClientAuthTimeClaimPolicyDisable {
		t.Fatalf("缺省策略应为 requirePKCE=enable / authTime=disable: %+v", got)
	}
}

// TestApplicationClientPublicClientAlwaysPKCE 公共客户端恒强制 PKCE：
// 创建/更新传 disable 也会归一 enable；详情回传的也是实际生效值 enable。
func TestApplicationClientPublicClientAlwaysPKCE(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	// 创建：显式传 disable + none → 落库 enable
	resp, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID: "app1", Code: "public_force", Name: "公共强制客户端",
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
		RequirePKCE:             model.ClientPKCEPolicyDisable,
		Operator:                operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("Create public client failed: %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), resp.ApplicationClientID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.TokenEndpointAuthMethod != model.TokenEndpointAuthMethodNone || got.RequirePKCE != model.ClientPKCEPolicyEnable {
		t.Fatalf("公共客户端创建后应为 none + enable: %+v", got)
	}

	// 更新：试图 disable 仍归一 enable
	if err := svc.Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID: resp.ApplicationClientID,
		Name:                "公共强制客户端改名",
		RequirePKCE:         model.ClientPKCEPolicyDisable,
		Operator:            operatorOf(ctx),
	}); err != nil {
		t.Fatalf("Update public client failed: %v", err)
	}
	got, err = dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), resp.ApplicationClientID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.RequirePKCE != model.ClientPKCEPolicyEnable {
		t.Fatalf("公共客户端 requirePKCE 不得被关闭: %q", got.RequirePKCE)
	}
	detail, err := svc.Detail(requestCtx(ctx), &dtoapplicationclient.ApplicationClientDetailReq{ApplicationClientID: resp.ApplicationClientID})
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if detail.RequirePKCE != model.ClientPKCEPolicyEnable {
		t.Fatalf("公共客户端详情应回传生效值 enable: %q", detail.RequirePKCE)
	}

	// 存量公共客户端（直接落库 disable）详情也回传实际生效值 enable
	legacy := &model.ApplicationClientEntity{
		TenantID: "1", AppID: "app1", Code: "public_legacy", Name: "存量公共客户端",
		Source: model.ApplicationClientSourceThirdParty, Status: model.ApplicationClientStatusEnable,
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone, RequirePKCE: model.ClientPKCEPolicyDisable,
		RedirectURIs: model.RedirectURIList{}, PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes: model.GrantTypeList{}, ResponseTypes: model.ResponseTypeList{}, AllowedOrigins: model.AllowedOriginList{},
		DefaultScopes: model.DefaultScopeList{},
	}
	if err := db.Create(legacy).Error; err != nil {
		t.Fatalf("seed legacy public client: %v", err)
	}
	legacyDetail, err := svc.Detail(requestCtx(ctx), &dtoapplicationclient.ApplicationClientDetailReq{ApplicationClientID: legacy.ID})
	if err != nil {
		t.Fatalf("Detail legacy: %v", err)
	}
	if legacyDetail.RequirePKCE != model.ClientPKCEPolicyEnable {
		t.Fatalf("存量公共客户端详情应回传生效值 enable: %q", legacyDetail.RequirePKCE)
	}
}

// TestApplicationClientConfidentialCanDisablePKCE 机密客户端可以显式关闭 PKCE（兼容既有第三方集成）。
func TestApplicationClientConfidentialCanDisablePKCE(t *testing.T) {
	testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	ctx := newOAuthDeleteCtx("1", "0")
	svc := NewApplicationClientSvc(nil)

	resp, err := svc.Create(requestCtx(ctx), &dtoapplicationclient.ApplicationClientCreateReq{
		AppID: "app1", Code: "confidential_optional", Name: "机密可选客户端",
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodBasic,
		RequirePKCE:             model.ClientPKCEPolicyDisable,
		Operator:                operatorOf(ctx),
	})
	if err != nil {
		t.Fatalf("Create confidential client failed: %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), resp.ApplicationClientID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.RequirePKCE != model.ClientPKCEPolicyDisable {
		t.Fatalf("机密客户端应可显式关闭 PKCE: %q", got.RequirePKCE)
	}
}

// TestApplicationClientSwitchFromPublicToConfidentialDefaultsPKCE 公共 → 机密且未显式传 requirePKCE 时，
// 不得继承公共客户端无效的存量 disable，必须默认 enable（否则切换认证方式会静默降级 PKCE）。
func TestApplicationClientSwitchFromPublicToConfidentialDefaultsPKCE(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.ApplicationClientEntity{})
	entity := &model.ApplicationClientEntity{
		TenantID: "1", AppID: "app1", Code: "public_to_conf", Name: "公共转机密",
		Source: model.ApplicationClientSourceThirdParty, Status: model.ApplicationClientStatusEnable,
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
		RequirePKCE:             model.ClientPKCEPolicyDisable, // 公共客户端存量无效值
		RedirectURIs:            model.RedirectURIList{}, PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes: model.GrantTypeList{}, ResponseTypes: model.ResponseTypeList{}, AllowedOrigins: model.AllowedOriginList{},
		DefaultScopes: model.DefaultScopeList{},
	}
	if err := db.Create(entity).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	ctx := newOAuthDeleteCtx("1", "0")
	if err := NewApplicationClientSvc(nil).Update(requestCtx(ctx), &dtoapplicationclient.ApplicationClientUpdateReq{
		ApplicationClientID:     entity.ID,
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodBasic,
		Operator:                operatorOf(ctx),
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, err := dao.NewApplicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), entity.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.TokenEndpointAuthMethod != model.TokenEndpointAuthMethodBasic || got.RequirePKCE != model.ClientPKCEPolicyEnable {
		t.Fatalf("公共→机密未显式传策略应默认 enable: %+v", got)
	}
}
