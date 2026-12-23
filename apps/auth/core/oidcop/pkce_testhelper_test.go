package oidcop

import (
	"testing"

	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// testPKCEChallenge 是 RFC 7636 附录 B 的示例 code_challenge（仅测试用）。
const testPKCEChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"

// seedTestOIDCClient 在测试库里登记一个授权码客户端（Issuer 留空，匹配直接调用 storage 时 ctx 中空的 issuer）。
func seedTestOIDCClient(t *testing.T, db *gorm.DB, code string, authMethod model.TokenEndpointAuthMethod, policy model.ClientPKCEPolicy) {
	t.Helper()
	if err := db.Create(&model.ApplicationClientEntity{
		Code:                    code,
		Name:                    "PKCE 测试客户端",
		RedirectURIs:            model.RedirectURIList{"https://client.example.com/callback"},
		PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{},
		GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
		TokenEndpointAuthMethod: authMethod,
		RequirePKCE:             policy,
		AllowedOrigins:          model.AllowedOriginList{},
		DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID},
		Status:                  model.ApplicationClientStatusEnable,
		Source:                  model.ApplicationClientSourceThirdParty,
	}).Error; err != nil {
		t.Fatalf("seed oidc client %s: %v", code, err)
	}
}
