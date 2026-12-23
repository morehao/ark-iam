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
	"github.com/morehao/ark-iam/pkg/credential"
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
	// testPKCEClientSecret 是机密测试客户端（client_secret_post）的密钥。
	testPKCEClientSecret = "client-secret-for-pkce-test"
)

// TestAuthorizationCodeTokenPKCEMatrix 锁住授权码兑换端与客户端类型的 PKCE 行为：
//   - 公共客户端恒强制（即使存量 require_pkce=disable），缺失/错误 verifier 被拒；
//   - 机密客户端 require_pkce=enable：缺失/错误 verifier 被拒，正确 verifier 签发；
//   - 机密客户端 require_pkce=disable：可无 PKCE 正常兑换，但无 challenge 时提交 verifier 必须被拒（RFC 9700 §4.8.2 降级防护）。
func TestAuthorizationCodeTokenPKCEMatrix(t *testing.T) {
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

	db := testutil.SetupSQLite(t,
		&model.ApplicationClientEntity{}, &model.ApplicationClientSecretEntity{},
		&model.PersonEntity{}, &model.UserEntity{}, &model.TenantEntity{},
	)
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

	seedClient := func(t *testing.T, code string, authMethod model.TokenEndpointAuthMethod, policy model.ClientPKCEPolicy) *model.ApplicationClientEntity {
		t.Helper()
		c := &model.ApplicationClientEntity{
			Code:                    code,
			Issuer:                  issuer,
			Name:                    "PKCE 测试客户端 " + code,
			RedirectURIs:            model.RedirectURIList{testPKCEDirect},
			PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
			GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode},
			ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
			TokenEndpointAuthMethod: authMethod,
			RequirePKCE:             policy,
			AllowedOrigins:          model.AllowedOriginList{},
			DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID},
			Source:                  model.ApplicationClientSourceThirdParty,
			Status:                  model.ApplicationClientStatusEnable,
		}
		if err := db.Create(c).Error; err != nil {
			t.Fatalf("seed client %s: %v", code, err)
		}
		if authMethod == model.TokenEndpointAuthMethodPost {
			if err := db.Create(&model.ApplicationClientSecretEntity{
				ApplicationClientID: c.ID,
				Name:                "default",
				ValueHash:           credential.HashSecret(testPKCEClientSecret),
				ValuePrefix:         testPKCEClientSecret[:8],
			}).Error; err != nil {
				t.Fatalf("seed client secret %s: %v", code, err)
			}
		}
		return c
	}

	// 公共客户端特意落库 require_pkce=disable，证明运行时仍恒强制。
	seedClient(t, testPKCEClientID, model.TokenEndpointAuthMethodNone, model.ClientPKCEPolicyDisable)
	seedClient(t, "conf_strict", model.TokenEndpointAuthMethodPost, model.ClientPKCEPolicyEnable)
	seedClient(t, "conf_optional", model.TokenEndpointAuthMethodPost, model.ClientPKCEPolicyDisable)

	// issueCode 走与授权端点相同的 storage 入口创建授权请求，并生成一次性 code。
	issueCode := func(t *testing.T, clientID string, withPKCE bool) string {
		t.Helper()
		ctx := op.ContextWithIssuer(context.Background(), issuer)
		ar := &oidc.AuthRequest{
			ClientID:     clientID,
			RedirectURI:  testPKCEDirect,
			Scopes:       []string{oidc.ScopeOpenID},
			ResponseType: oidc.ResponseTypeCode,
			ResponseMode: oidc.ResponseModeQuery,
		}
		if withPKCE {
			ar.CodeChallenge = testPKCEChallenge
			ar.CodeChallengeMethod = oidc.CodeChallengeMethodS256
		}
		authReq, err := provider.Storage.CreateAuthRequest(ctx, ar, "")
		if err != nil {
			t.Fatalf("CreateAuthRequest(%s, withPKCE=%v): %v", clientID, withPKCE, err)
		}
		if err := provider.Storage.CompleteAuthRequest(ctx, authReq.GetID(), "person:88", time.Now(), []string{"pwd"}, "", "tenant-1", true); err != nil {
			t.Fatalf("CompleteAuthRequest: %v", err)
		}
		code, err := op.CreateAuthRequestCode(ctx, authReq, provider.Storage, provider.Provider.Crypto())
		if err != nil {
			t.Fatalf("CreateAuthRequestCode: %v", err)
		}
		return code
	}

	tokenRequest := func(t *testing.T, clientID, code, verifier string) (int, string, bool) {
		t.Helper()
		form := url.Values{
			"grant_type":   {"authorization_code"},
			"client_id":    {clientID},
			"code":         {code},
			"redirect_uri": {testPKCEDirect},
		}
		if clientID != testPKCEClientID {
			form.Set("client_secret", testPKCEClientSecret)
		}
		if verifier != "" {
			form.Set("code_verifier", verifier)
		}
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		provider.Provider.ServeHTTP(rec, req)
		var body struct {
			Error       string `json:"error"`
			AccessToken string `json:"access_token"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body.Error, body.AccessToken != ""
	}
	expectError := func(t *testing.T, status int, errCode string, wantStatus int, wantErr string) {
		t.Helper()
		if status != wantStatus || errCode != wantErr {
			t.Fatalf("want %d %q, got %d %q", wantStatus, wantErr, status, errCode)
		}
	}

	// 一个格式合法（43 字符）但内容不匹配的 verifier，确保 invalid_grant 来自比较失败而非格式校验。
	validFormatWrongVerifier := strings.Repeat("a", 43)

	// 1) 公共客户端（存量 disable 仍恒强制）：缺/错 verifier 被拒，匹配 verifier 成功
	status, errCode, _ := tokenRequest(t, testPKCEClientID, issueCode(t, testPKCEClientID, true), "")
	expectError(t, status, errCode, http.StatusBadRequest, "invalid_request")
	status, errCode, _ = tokenRequest(t, testPKCEClientID, issueCode(t, testPKCEClientID, true), validFormatWrongVerifier)
	expectError(t, status, errCode, http.StatusBadRequest, "invalid_grant")
	status, errCode, gotToken := tokenRequest(t, testPKCEClientID, issueCode(t, testPKCEClientID, true), testPKCEVerifier)
	if status != http.StatusOK || errCode != "" || !gotToken {
		t.Fatalf("公共客户端匹配 verifier 应返回 200 并签发 access_token, got %d %q token=%v", status, errCode, gotToken)
	}

	// 2) 机密客户端 require_pkce=enable：缺/错 verifier 被拒，匹配 verifier 成功
	status, errCode, _ = tokenRequest(t, "conf_strict", issueCode(t, "conf_strict", true), "")
	expectError(t, status, errCode, http.StatusBadRequest, "invalid_request")
	status, errCode, _ = tokenRequest(t, "conf_strict", issueCode(t, "conf_strict", true), validFormatWrongVerifier)
	expectError(t, status, errCode, http.StatusBadRequest, "invalid_grant")
	status, errCode, gotToken = tokenRequest(t, "conf_strict", issueCode(t, "conf_strict", true), testPKCEVerifier)
	if status != http.StatusOK || errCode != "" || !gotToken {
		t.Fatalf("机密强制客户端匹配 verifier 应返回 200 并签发 access_token, got %d %q token=%v", status, errCode, gotToken)
	}

	// 3) 机密客户端 require_pkce=disable：无 PKCE 正常签发；但无 challenge 却带 verifier → invalid_request（防降级）
	status, errCode, gotToken = tokenRequest(t, "conf_optional", issueCode(t, "conf_optional", false), "")
	if status != http.StatusOK || errCode != "" || !gotToken {
		t.Fatalf("机密可选客户端省略 PKCE 应正常签发 token, got %d %q token=%v", status, errCode, gotToken)
	}
	status, errCode, _ = tokenRequest(t, "conf_optional", issueCode(t, "conf_optional", false), testPKCEVerifier)
	expectError(t, status, errCode, http.StatusBadRequest, "invalid_request")

	// 4) 机密可选客户端若使用了 PKCE，则同样必须带正确 verifier
	status, errCode, _ = tokenRequest(t, "conf_optional", issueCode(t, "conf_optional", true), "")
	expectError(t, status, errCode, http.StatusBadRequest, "invalid_request")
	status, errCode, gotToken = tokenRequest(t, "conf_optional", issueCode(t, "conf_optional", true), testPKCEVerifier)
	if status != http.StatusOK || errCode != "" || !gotToken {
		t.Fatalf("机密可选客户端使用 PKCE 时应校验 verifier 并签发 token, got %d %q token=%v", status, errCode, gotToken)
	}
}
