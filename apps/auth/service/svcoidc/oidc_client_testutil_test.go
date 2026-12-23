package svcoidc

import (
	"testing"

	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// seedOIDCClientDB 在全新内存 SQLite 上登记一个客户端（机密 + 强制 PKCE）并切换全局 IAM 库。
// 供只依赖 Redis/服务逻辑的登录单测使用，避免依赖真实 PG 里的客户端行。
func seedOIDCClientDB(t *testing.T, code string) *gorm.DB {
	t.Helper()
	db := testutil.SetupSQLite(t,
		&model.ApplicationClientEntity{}, &model.UserLoginLogEntity{}, &model.AuditLogEntity{},
	)
	seedOIDCClient(t, db, code, model.TokenEndpointAuthMethodBasic, model.ClientPKCEPolicyEnable)
	return db
}

// seedOIDCClient 在 db 中登记一个授权码客户端（Issuer 留空以匹配直接调用 storage 时 ctx 中的空 issuer）。
func seedOIDCClient(t *testing.T, db *gorm.DB, code string, authMethod model.TokenEndpointAuthMethod, policy model.ClientPKCEPolicy) *model.ApplicationClientEntity {
	t.Helper()
	entity := &model.ApplicationClientEntity{
		Code:                    code,
		Name:                    "测试客户端",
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
	}
	if err := db.Create(entity).Error; err != nil {
		t.Fatalf("seed oidc client %s: %v", code, err)
	}
	return entity
}
