package ctroidc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/apps/auth/dto/dtooidc"
	"github.com/morehao/ark-iam/pkg/model"
)

// TestLoginConfigReturnsLoginMethods 验证 /oidc/login-config 响应 data.loginMethods 原样输出
// 生效集合（固定顺序），并保留 allowPersonCreateTenant 与品牌字段。
func TestLoginConfigReturnsLoginMethods(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{loginConfig: func(ctx context.Context, authRequestID string) (*dtooidc.OIDCLoginConfigResp, error) {
		if authRequestID != "ar-1" {
			t.Fatalf("unexpected authRequestID=%q", authRequestID)
		}
		return &dtooidc.OIDCLoginConfigResp{
			AllowPersonCreateTenant: true,
			LoginMethods:            model.LoginMethodList{model.LoginMethodEmailPassword, model.LoginMethodPhonePassword},
			AppName:                 "品牌应用",
			AppLogoURL:              "https://app.example.com/logo.png",
			AppHomepageURL:          "https://app.example.com",
		}, nil
	}}}
	engine.POST("/oidc/login-config", ctr.LoginConfig)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login-config", strings.NewReader(`{"authRequestID":"ar-1"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	var body struct {
		Code int `json:"code"`
		Data struct {
			AllowPersonCreateTenant bool     `json:"allowPersonCreateTenant"`
			LoginMethods            []string `json:"loginMethods"`
			AppName                 string   `json:"appName"`
			AppLogoURL              string   `json:"appLogoURL"`
			AppHomepageURL          string   `json:"appHomepageURL"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v body=%s", err, resp.Body.String())
	}
	if body.Code != 0 {
		t.Fatalf("expected code 0, got %d body=%s", body.Code, resp.Body.String())
	}
	if len(body.Data.LoginMethods) != 2 || body.Data.LoginMethods[0] != "email_password" || body.Data.LoginMethods[1] != "phone_password" {
		t.Fatalf("unexpected loginMethods: %#v body=%s", body.Data.LoginMethods, resp.Body.String())
	}
	if !body.Data.AllowPersonCreateTenant {
		t.Fatal("expected allowPersonCreateTenant=true")
	}
	if body.Data.AppName != "品牌应用" || body.Data.AppLogoURL != "https://app.example.com/logo.png" || body.Data.AppHomepageURL != "https://app.example.com" {
		t.Fatalf("品牌字段缺失: %+v", body.Data)
	}
}

// TestLoginConfigReturnsEmptyLoginMethodsArray 全关时 data.loginMethods 必须是 []（非 null），
// 否则前端会把"全部关闭"误判成字段缺失。
func TestLoginConfigReturnsEmptyLoginMethodsArray(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{loginConfig: func(ctx context.Context, authRequestID string) (*dtooidc.OIDCLoginConfigResp, error) {
		return &dtooidc.OIDCLoginConfigResp{LoginMethods: model.LoginMethodList{}}, nil
	}}}
	engine.POST("/oidc/login-config", ctr.LoginConfig)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login-config", strings.NewReader(`{"authRequestID":"ar-1"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	if !strings.Contains(resp.Body.String(), `"loginMethods":[]`) {
		t.Fatalf("expected loginMethods to serialize as empty array, got body=%s", resp.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			LoginMethods []string `json:"loginMethods"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code != 0 {
		t.Fatalf("expected code 0, got %d", body.Code)
	}
	if body.Data.LoginMethods == nil || len(body.Data.LoginMethods) != 0 {
		t.Fatalf("expected non-nil empty loginMethods, got %#v body=%s", body.Data.LoginMethods, resp.Body.String())
	}
}

// TestLoginConfigReturnsServiceError 服务层错误（如 OIDCServerError/OIDCSessionNotFound）
// 按既有 gincontext.Fail 语义返回非成功响应。
func TestLoginConfigReturnsServiceError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ctr := &OIDCCtr{oidcAuthSvc: &fakeOIDCAuthSvc{loginConfig: func(ctx context.Context, authRequestID string) (*dtooidc.OIDCLoginConfigResp, error) {
		return nil, context.Canceled
	}}}
	engine.POST("/oidc/login-config", ctr.LoginConfig)

	req := httptest.NewRequest(http.MethodPost, "/oidc/login-config", strings.NewReader(`{"authRequestID":"ar-1"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)

	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code == 0 {
		t.Fatalf("expected non-zero code on service error, got body=%s", resp.Body.String())
	}
}
