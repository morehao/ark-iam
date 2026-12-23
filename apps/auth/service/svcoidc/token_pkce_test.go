package svcoidc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/testsetup"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

const (
	testPKCEClientID = "pkce_client"
	testPKCEDirect   = "https://client.example.com/callback"
	// testPKCEVerifier 是与 testPKCEChallenge 配对的 RFC 7636 附录 B 示例 verifier。
	testPKCEVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
)

// TestAuthorizationCodeTokenRejectsMissingOrWrongPKCEVerifier 锁住授权码兑换端的 PKCE 校验：
// 授权请求阶段已强制 code_challenge，兑换时缺少/错误的 code_verifier 必须被拒。
// 缺失 → invalid_request；不匹配 → invalid_grant（由 op.AuthorizeCodeChallenge 判定）。
func TestAuthorizationCodeTokenRejectsMissingOrWrongPKCEVerifier(t *testing.T) {
	testsetup.Initialize(testsetup.AppNameAuth)
	defer testsetup.Done(testsetup.AppNameAuth)

	issuer := "http://localhost:8099/oidc"
	appconfig.Conf = &pkgconfig.Config{
		JWT:  pkgconfig.JWT{SignKey: "test-sign-key"},
		OIDC: pkgconfig.OIDC{Issuer: issuer, AllowInsecure: true},
	}
	provider, err := SetupOIDCProvider()
	if err != nil {
		t.Fatalf("SetupOIDCProvider failed: %v", err)
	}

	db := testutil.SetupSQLite(t, &model.ApplicationClientEntity{}, &model.PersonEntity{}, &model.UserEntity{}, &model.TenantEntity{})
	if err := db.Create(&model.PersonEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "88"}}, Name: "PKCE 测试用户",
	}).Error; err != nil {
		t.Fatalf("seed person: %v", err)
	}
	if err := db.Create(&model.UserEntity{
		TenantID: "tenant-1", PersonID: "88", Name: "PKCE 测试用户",
	}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := db.Create(&model.TenantEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "tenant-1"}}, Name: "PKCE 测试租户",
		Status: model.TenantStatusActive, IsolationMode: model.TenantIsolationShared,
	}).Error; err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	client := &model.ApplicationClientEntity{
		Code:                    testPKCEClientID,
		Issuer:                  issuer,
		Name:                    "PKCE 测试客户端",
		RedirectURIs:            model.RedirectURIList{testPKCEDirect},
		PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
		GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
		AllowedOrigins:          model.AllowedOriginList{},
		DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID},
		Source:                  model.ApplicationClientSourceThirdParty,
		Status:                  model.ApplicationClientStatusEnable,
	}
	if err := db.Create(client).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	// issueCode 走与授权端点相同的 storage 入口创建授权请求，并生成一次性 code。
	issueCode := func(t *testing.T) string {
		t.Helper()
		ctx := op.ContextWithIssuer(context.Background(), issuer)
		ar, err := provider.Storage.CreateAuthRequest(ctx, &oidc.AuthRequest{
			ClientID:            testPKCEClientID,
			RedirectURI:         testPKCEDirect,
			Scopes:              []string{oidc.ScopeOpenID},
			ResponseType:        oidc.ResponseTypeCode,
			ResponseMode:        oidc.ResponseModeQuery,
			CodeChallenge:       testPKCEChallenge,
			CodeChallengeMethod: oidc.CodeChallengeMethodS256,
		}, "")
		if err != nil {
			t.Fatalf("CreateAuthRequest: %v", err)
		}
		if err := provider.Storage.CompleteAuthRequest(ctx, ar.GetID(), "person:88", time.Now(), []string{"pwd"}, "", "tenant-1", true); err != nil {
			t.Fatalf("CompleteAuthRequest: %v", err)
		}
		code, err := op.CreateAuthRequestCode(ctx, ar, provider.Storage, provider.Provider.Crypto())
		if err != nil {
			t.Fatalf("CreateAuthRequestCode: %v", err)
		}
		return code
	}

	tokenRequest := func(t *testing.T, code, verifier string) (int, string) {
		t.Helper()
		form := url.Values{
			"grant_type":   {"authorization_code"},
			"client_id":    {testPKCEClientID},
			"code":         {code},
			"redirect_uri": {testPKCEDirect},
		}
		if verifier != "" {
			form.Set("code_verifier", verifier)
		}
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		provider.Provider.ServeHTTP(rec, req)
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body.Error
	}

	// 1) 缺失 code_verifier → invalid_request
	if status, errCode := tokenRequest(t, issueCode(t), ""); status != http.StatusBadRequest || errCode != "invalid_request" {
		t.Fatalf("缺失 code_verifier 应返回 400 invalid_request, got %d %q", status, errCode)
	}

	// 2) 错误的 code_verifier → invalid_grant
	if status, errCode := tokenRequest(t, issueCode(t), "wrong-verifier-value"); status != http.StatusBadRequest || errCode != "invalid_grant" {
		t.Fatalf("错误 code_verifier 应返回 400 invalid_grant, got %d %q", status, errCode)
	}

	// 3) 匹配的 S256 verifier → 正常签发（该客户端仅 authorization_code，走 CreateAccessToken）
	if status, errCode := tokenRequest(t, issueCode(t), testPKCEVerifier); status != http.StatusOK || errCode != "" {
		t.Fatalf("匹配的 code_verifier 应返回 200 并签发 token, got %d %q", status, errCode)
	}
}
