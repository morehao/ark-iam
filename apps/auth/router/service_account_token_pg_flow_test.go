//go:build pg

package router

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroidc"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// defaultSAPGFlowDSN 是服务账号 P0 在 Docker PostgreSQL 上跑「完整签发流程」的专用测试库。
// 库名含 test 的破坏性保护与其它 -tags pg 用例一致；可用 IAM_PG_TEST_DSN 覆盖。
const defaultSAPGFlowDSN = "postgres://postgres:123456@127.0.0.1:5432/iam_saflowtest?sslmode=disable"

func saPGFlowDSN(t *testing.T) string {
	t.Helper()
	dsn := defaultSAPGFlowDSN
	if v := os.Getenv("IAM_PG_TEST_DSN"); v != "" {
		dsn = v
	}
	if !strings.Contains(dsn, "/iam_") || !strings.Contains(dsn, "test") {
		t.Fatalf("refuse to run destructive pg flow on non-test dsn: %s", dsn)
	}
	return dsn
}

// newSATokenEnvPG 是 newSATokenEnv 的 PostgreSQL 版本：同样的路由/handler/签名/Verifier
// 装配，只把全局 iam DB 换成 Docker PostgreSQL 的 iam_saflowtest 库。
func newSATokenEnvPG(t *testing.T) *saTokenEnv {
	t.Helper()
	oldConf := appconfig.Conf
	t.Cleanup(func() { appconfig.Conf = oldConf })

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate signing key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	appconfig.Conf = &pkgconfig.Config{
		Server: pkgconfig.Server{Env: "dev"},
		OIDC: pkgconfig.OIDC{
			Issuer:        saTokenTestIssuer,
			AllowInsecure: true,
			Keys:          []pkgconfig.SigningKeyConfig{{PrivateKeyPEM: string(keyPEM), Active: true}},
		},
	}

	db, err := gorm.Open(postgres.Open(saPGFlowDSN(t)), &gorm.Config{})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	if err := db.Exec("DROP SCHEMA IF EXISTS public CASCADE").Error; err != nil {
		t.Fatalf("drop schema: %v", err)
	}
	if err := db.Exec("CREATE SCHEMA public").Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	if err := db.AutoMigrate(
		&model.TenantEntity{}, &model.UserEntity{},
		&model.ServiceAccountCredentialEntity{}, &model.ServiceAccountScopeEntity{}, &model.APIResourceEntity{},
		&model.ApplicationEntity{}, &model.TenantApplicationEntity{}, &model.UserApplicationEntity{},
		&model.RoleEntity{}, &model.UserRoleEntity{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() { dbclient.ClearDBForTest(dbclient.ServiceNameIam) })

	oldRedis := dbclient.RedisCli
	mr := miniredis.RunT(t)
	cli := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	dbclient.RedisCli = cli
	t.Cleanup(func() {
		dbclient.RedisCli = oldRedis
		_ = cli.Close()
	})

	dbGetter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }
	ctr, stop := ctroidc.NewOIDCCtr(dbGetter)
	t.Cleanup(stop)

	engine := gin.New()
	InitOIDC(engine.Group("/"), ctr)
	return &saTokenEnv{t: t, db: db, ctr: ctr, engine: engine, issuer: saTokenTestIssuer}
}

// TestServiceAccountToken_PGFlow 在真实 Docker PostgreSQL 上跑通服务账号 client_credentials
// 完整签发链：AutoMigrate → seed SA/凭据/资源/scope → /oidc/oauth/token → sdk/rp.Verifier 验签。
func TestServiceAccountToken_PGFlow(t *testing.T) {
	env := newSATokenEnvPG(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-pg", "t1")
	env.seedClientSecretCredential("cred-pg", "t1", "sa-user-pg", "pg-s3cret", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-pg", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-pg", "res-pg", "directory.read")

	w := env.doToken(url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"sa_sa-user-pg"},
		"client_secret": {"pg-s3cret"},
		"resource":      {"rpapi"},
		"scope":         {"directory.read"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	payload := jsonBody(t, w)
	accessToken, _ := payload["access_token"].(string)
	require.NotEmpty(t, accessToken)

	ident, err := env.audienceVerifier("rpapi").Verify(context.Background(), accessToken)
	require.NoError(t, err)
	assert.True(t, ident.IsMachine)
	assert.Equal(t, "sa-user-pg", ident.UserID)
	assert.Equal(t, "t1", ident.TenantID)
	assert.Equal(t, "sa_sa-user-pg", ident.ClientID)
	assert.Equal(t, []string{"directory.read"}, ident.Scopes)

	raw := decodeJWTMap(t, accessToken)
	assert.Equal(t, "sa:sa-user-pg", raw["sub"])
	assert.Equal(t, float64(900), raw["exp"].(float64)-raw["iat"].(float64))
	_, hasAct := raw["act"]
	assert.False(t, hasAct)
}
