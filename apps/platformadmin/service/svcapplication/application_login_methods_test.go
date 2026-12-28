package svcapplication

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtoapplication"
	"github.com/morehao/ark-iam/apps/platformadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/gerror"
)

// loadStoredApplication 读取应用落库后的实体（登录方式断言用）。
func loadStoredApplication(t *testing.T, appID string) *model.ApplicationEntity {
	t.Helper()
	got, err := dao.NewApplicationDao().GetByID(dbclient.CrossTenantContext(context.Background()), appID)
	require.NoError(t, err)
	require.NotNil(t, got)
	return got
}

// invalidApplicationLoginMethodCases 当前不支持的登录方式：未实现的验证码组合、旧标识类型值、
// 未知值以及大小写不匹配；创建/更新均必须拒绝（100767）。
func invalidApplicationLoginMethodCases() []model.LoginMethodList {
	return []model.LoginMethodList{
		{model.LoginMethod("wechat")},
		{model.LoginMethod("sms")},
		{model.LoginMethodUsernamePassword, model.LoginMethod("sms")},
		{model.LoginMethod("Username")},
		{model.LoginMethod("email_otp")},
		{model.LoginMethod("phone_otp")},
		{model.LoginMethod("username")},
		{model.LoginMethod("email")},
		{model.LoginMethod("phone")},
		{model.LoginMethodEmailPassword, model.LoginMethod("email_otp")},
		{model.LoginMethodPhonePassword, model.LoginMethod("phone_otp")},
	}
}

// TestApplicationCreateLoginMethods 创建时的登录方式语义：
// 省略（nil）= 全部允许；指定子集 = 校验去重排序后写入三个开关列；显式 [] = 全部关闭。
func TestApplicationCreateLoginMethods(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.TenantEntity{})
	seedOwnerTenant(t, db, "t_owner")
	svc := NewApplicationSvc(nil)

	// 省略 loginMethods → 默认全部允许，三个开关列均 enable
	ctx := newApplicationCtx()
	resp, err := svc.Create(requestCtx(ctx), &dtoapplication.ApplicationCreateReq{
		Code: "lm_default", Name: "默认全部允许", OwnerTenantID: "t_owner", Operator: operatorOf(ctx),
	})
	require.NoError(t, err)
	stored := loadStoredApplication(t, resp.AppID)
	require.Equal(t, model.AllLoginMethods(), stored.AllowedLoginMethods())
	require.Equal(t, model.AppUsernamePasswordLoginPolicyEnable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.AppEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.AppPhonePasswordLoginPolicyEnable, stored.AllowPhonePasswordLogin)

	detail, err := svc.Detail(requestCtx(ctx), &dtoapplication.ApplicationDetailReq{AppID: resp.AppID})
	require.NoError(t, err)
	require.Equal(t, model.AllLoginMethods(), detail.LoginMethods)

	// 指定子集（无序 + 重复）→ 归一化为 username_password → email_password/phone_password 固定顺序后落库
	ctx = newApplicationCtx()
	resp, err = svc.Create(requestCtx(ctx), &dtoapplication.ApplicationCreateReq{
		Code: "lm_subset", Name: "指定子集",
		OwnerTenantID: "t_owner",
		LoginMethods: model.LoginMethodList{
			model.LoginMethodPhonePassword, model.LoginMethodUsernamePassword, model.LoginMethodPhonePassword,
		},
		Operator: operatorOf(ctx),
	})
	require.NoError(t, err)
	stored = loadStoredApplication(t, resp.AppID)
	wantSubset := model.LoginMethodList{model.LoginMethodUsernamePassword, model.LoginMethodPhonePassword}
	require.Equal(t, wantSubset, stored.AllowedLoginMethods())
	require.Equal(t, model.AppUsernamePasswordLoginPolicyEnable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.AppEmailPasswordLoginPolicyDisable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.AppPhonePasswordLoginPolicyEnable, stored.AllowPhonePasswordLogin)

	detail, err = svc.Detail(requestCtx(ctx), &dtoapplication.ApplicationDetailReq{AppID: resp.AppID})
	require.NoError(t, err)
	require.Equal(t, wantSubset, detail.LoginMethods)

	// 显式 [] → 全部关闭；出参为非 nil 空切片，JSON 输出 []
	ctx = newApplicationCtx()
	resp, err = svc.Create(requestCtx(ctx), &dtoapplication.ApplicationCreateReq{
		Code: "lm_none", Name: "全部关闭",
		OwnerTenantID: "t_owner",
		LoginMethods:  model.LoginMethodList{},
		Operator:      operatorOf(ctx),
	})
	require.NoError(t, err)
	stored = loadStoredApplication(t, resp.AppID)
	require.NotNil(t, stored.AllowedLoginMethods())
	require.Empty(t, stored.AllowedLoginMethods())
	require.Equal(t, model.AppUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.AppEmailPasswordLoginPolicyDisable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.AppPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)

	detail, err = svc.Detail(requestCtx(ctx), &dtoapplication.ApplicationDetailReq{AppID: resp.AppID})
	require.NoError(t, err)
	require.NotNil(t, detail.LoginMethods)
	require.Empty(t, detail.LoginMethods)
	raw, err := json.Marshal(detail)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"loginMethods":[]`)
}

// TestApplicationCreateRejectsInvalidLoginMethods 非法登录方式（含未实现的 email_otp/phone_otp
// 与旧标识类型值 username/email/phone）必须被拒（100767），且不得落库。
func TestApplicationCreateRejectsInvalidLoginMethods(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.TenantEntity{})
	seedOwnerTenant(t, db, "t_owner")
	svc := NewApplicationSvc(nil)

	for i, methods := range invalidApplicationLoginMethodCases() {
		ctx := newApplicationCtx()
		_, err := svc.Create(requestCtx(ctx), &dtoapplication.ApplicationCreateReq{
			Code: "lm_bad", Name: "非法登录方式",
			OwnerTenantID: "t_owner",
			LoginMethods:  methods, Operator: operatorOf(ctx),
		})
		require.Error(t, err, "case %d: %v", i, methods)
		require.Equal(t, int(code.ApplicationLoginMethodsInvalidError), gerror.GetCode(err), "case %d: %v", i, methods)

		// 每次拒绝后都不应留下任何应用行
		stored, err := dao.NewApplicationDao().GetListByCond(dbclient.CrossTenantContext(context.Background()), &dao.ApplicationCond{})
		require.NoError(t, err)
		require.Empty(t, stored, "case %d: %v", i, methods)
	}
}

// TestApplicationUpdateLoginMethods 更新语义：传子集写入、省略不修改、显式 [] 全关、非法值拒绝且不改库。
func TestApplicationUpdateLoginMethods(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.TenantEntity{})
	seedOwnerTenant(t, db, "t_owner")
	svc := NewApplicationSvc(nil)

	ctx := newApplicationCtx()
	resp, err := svc.Create(requestCtx(ctx), &dtoapplication.ApplicationCreateReq{
		Code: "lm_update", Name: "登录方式更新", OwnerTenantID: "t_owner", Operator: operatorOf(ctx),
	})
	require.NoError(t, err)
	appID := resp.AppID

	// 更新为子集 {email_password}
	err = svc.Update(requestCtx(ctx), &dtoapplication.ApplicationUpdateReq{
		AppID: appID, Name: "登录方式更新",
		LoginMethods: model.LoginMethodList{model.LoginMethodEmailPassword},
		Operator:     operatorOf(ctx),
	})
	require.NoError(t, err)
	stored := loadStoredApplication(t, appID)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, stored.AllowedLoginMethods())
	require.Equal(t, model.AppUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.AppEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.AppPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)

	// 省略（nil）不修改：仍为 {email_password}
	err = svc.Update(requestCtx(ctx), &dtoapplication.ApplicationUpdateReq{
		AppID: appID, Name: "登录方式更新", Operator: operatorOf(ctx),
	})
	require.NoError(t, err)
	stored = loadStoredApplication(t, appID)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, stored.AllowedLoginMethods())
	require.Equal(t, model.AppUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.AppEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.AppPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)

	// 显式 [] 全部关闭
	err = svc.Update(requestCtx(ctx), &dtoapplication.ApplicationUpdateReq{
		AppID: appID, Name: "登录方式更新",
		LoginMethods: model.LoginMethodList{}, Operator: operatorOf(ctx),
	})
	require.NoError(t, err)
	stored = loadStoredApplication(t, appID)
	require.NotNil(t, stored.AllowedLoginMethods())
	require.Empty(t, stored.AllowedLoginMethods())
	require.Equal(t, model.AppUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.AppEmailPasswordLoginPolicyDisable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.AppPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)

	detail, err := svc.Detail(requestCtx(ctx), &dtoapplication.ApplicationDetailReq{AppID: appID})
	require.NoError(t, err)
	require.NotNil(t, detail.LoginMethods)
	require.Empty(t, detail.LoginMethods)
	raw, err := json.Marshal(detail)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"loginMethods":[]`)

	// 非法值（含未实现的 OTP 组合与旧标识类型值）拒绝（100767），且不修改既有配置（仍为全关）
	for i, methods := range invalidApplicationLoginMethodCases() {
		err = svc.Update(requestCtx(ctx), &dtoapplication.ApplicationUpdateReq{
			AppID: appID, Name: "登录方式更新",
			LoginMethods: methods,
			Operator:     operatorOf(ctx),
		})
		require.Error(t, err, "case %d: %v", i, methods)
		require.Equal(t, int(code.ApplicationLoginMethodsInvalidError), gerror.GetCode(err), "case %d: %v", i, methods)
		stored = loadStoredApplication(t, appID)
		require.Empty(t, stored.AllowedLoginMethods(), "case %d: %v", i, methods)
		require.Equal(t, model.AppUsernamePasswordLoginPolicyDisable, stored.AllowUsernamePasswordLogin)
		require.Equal(t, model.AppEmailPasswordLoginPolicyDisable, stored.AllowEmailPasswordLogin)
		require.Equal(t, model.AppPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)
	}

	// 再次开启 {username_password, email_password}
	err = svc.Update(requestCtx(ctx), &dtoapplication.ApplicationUpdateReq{
		AppID: appID, Name: "登录方式更新",
		LoginMethods: model.LoginMethodList{model.LoginMethodEmailPassword, model.LoginMethodUsernamePassword},
		Operator:     operatorOf(ctx),
	})
	require.NoError(t, err)
	stored = loadStoredApplication(t, appID)
	require.Equal(t, model.LoginMethodList{model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword}, stored.AllowedLoginMethods())
	require.Equal(t, model.AppUsernamePasswordLoginPolicyEnable, stored.AllowUsernamePasswordLogin)
	require.Equal(t, model.AppEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
	require.Equal(t, model.AppPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)

	// 已有配置为非空子集时，非法更新（未实现 OTP 组合 / 旧值）仍拒绝且不修改既有配置
	for _, methods := range []model.LoginMethodList{
		{model.LoginMethodEmailPassword, model.LoginMethod("email_otp")},
		{model.LoginMethod("phone_otp")},
		{model.LoginMethod("username")},
		{model.LoginMethod("email")},
		{model.LoginMethod("phone")},
	} {
		err = svc.Update(requestCtx(ctx), &dtoapplication.ApplicationUpdateReq{
			AppID: appID, Name: "登录方式更新",
			LoginMethods: methods,
			Operator:     operatorOf(ctx),
		})
		require.Error(t, err)
		require.Equal(t, int(code.ApplicationLoginMethodsInvalidError), gerror.GetCode(err))
		stored = loadStoredApplication(t, appID)
		require.Equal(t, model.LoginMethodList{model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword}, stored.AllowedLoginMethods())
		require.Equal(t, model.AppUsernamePasswordLoginPolicyEnable, stored.AllowUsernamePasswordLogin)
		require.Equal(t, model.AppEmailPasswordLoginPolicyEnable, stored.AllowEmailPasswordLogin)
		require.Equal(t, model.AppPhonePasswordLoginPolicyDisable, stored.AllowPhonePasswordLogin)
	}
}

// TestApplicationLoginMethodsDetailAndPageListEcho Detail 与 PageList 都要回填登录方式；
// 显式全关在列表中同样以非 nil 空切片输出 []（而非 null）。
func TestApplicationLoginMethodsDetailAndPageListEcho(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationEntity{}, &model.TenantEntity{})
	seedOwnerTenant(t, db, "t_owner")
	svc := NewApplicationSvc(nil)

	ctx := newApplicationCtx()
	subset, err := svc.Create(requestCtx(ctx), &dtoapplication.ApplicationCreateReq{
		Code: "lm_echo_subset", Name: "子集回显",
		OwnerTenantID: "t_owner",
		LoginMethods:  model.LoginMethodList{model.LoginMethodUsernamePassword},
		Operator:      operatorOf(ctx),
	})
	require.NoError(t, err)
	none, err := svc.Create(requestCtx(ctx), &dtoapplication.ApplicationCreateReq{
		Code: "lm_echo_none", Name: "全关回显",
		OwnerTenantID: "t_owner",
		LoginMethods:  model.LoginMethodList{},
		Operator:      operatorOf(ctx),
	})
	require.NoError(t, err)
	defaults, err := svc.Create(requestCtx(ctx), &dtoapplication.ApplicationCreateReq{
		Code: "lm_echo_default", Name: "默认回显", OwnerTenantID: "t_owner", Operator: operatorOf(ctx),
	})
	require.NoError(t, err)

	detail, err := svc.Detail(requestCtx(ctx), &dtoapplication.ApplicationDetailReq{AppID: subset.AppID})
	require.NoError(t, err)
	require.Equal(t, model.LoginMethodList{model.LoginMethodUsernamePassword}, detail.LoginMethods)

	list, err := svc.PageList(requestCtx(ctx), &dtoapplication.ApplicationPageListReq{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Len(t, list.List, 3)
	byID := make(map[string]dtoapplication.PageListItem, len(list.List))
	for _, item := range list.List {
		byID[item.AppID] = item
	}
	require.Equal(t, model.LoginMethodList{model.LoginMethodUsernamePassword}, byID[subset.AppID].LoginMethods)
	require.NotNil(t, byID[none.AppID].LoginMethods)
	require.Empty(t, byID[none.AppID].LoginMethods)
	require.Equal(t, model.AllLoginMethods(), byID[defaults.AppID].LoginMethods)

	raw, err := json.Marshal(byID[none.AppID])
	require.NoError(t, err)
	require.Contains(t, string(raw), `"loginMethods":[]`)
}
