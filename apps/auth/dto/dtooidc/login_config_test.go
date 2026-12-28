package dtooidc

import (
	"encoding/json"
	"testing"

	"github.com/morehao/ark-iam/pkg/model"
)

// TestOIDCLoginConfigRespJSONEmptyLoginMethods 空生效集合（全关）必须序列化为 [] 而非 null，
// 登录页据「非 null 空数组」区分"当前不允许任何登录方式"与字段缺失。
func TestOIDCLoginConfigRespJSONEmptyLoginMethods(t *testing.T) {
	resp := OIDCLoginConfigResp{
		LoginMethods: model.LoginMethodList{},
	}
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"allowPersonCreateTenant":false,"loginMethods":[],"appName":"","appLogoURL":"","appHomepageURL":""}`
	if string(b) != want {
		t.Fatalf("\ngot  %s\nwant %s", b, want)
	}
}

// TestOIDCLoginConfigRespJSONLoginMethods 生效集合按固定顺序原样输出，品牌字段与
// allowPersonCreateTenant 一起序列化。
func TestOIDCLoginConfigRespJSONLoginMethods(t *testing.T) {
	resp := OIDCLoginConfigResp{
		AllowPersonCreateTenant: true,
		LoginMethods:            model.LoginMethodList{model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword},
		AppName:                 "品牌应用",
		AppLogoURL:              "https://app.example.com/logo.png",
		AppHomepageURL:          "https://app.example.com",
	}
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"allowPersonCreateTenant":true,"loginMethods":["username_password","email_password"],"appName":"品牌应用","appLogoURL":"https://app.example.com/logo.png","appHomepageURL":"https://app.example.com"}`
	if string(b) != want {
		t.Fatalf("\ngot  %s\nwant %s", b, want)
	}
}
