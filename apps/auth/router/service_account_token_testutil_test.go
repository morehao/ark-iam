package router

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroidc"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/contract"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
)

const saTokenTestIssuer = "https://iam.test/oidc"

// saTokenEnv 是服务账号 token 端点的真实 HTTP 集成测试环境：
// gin 路由（router.InitOIDC 的 /oidc/oauth/token 分发器）→ ServiceAccountTokenHandler →
// op.CreateAccessToken 签名 → sdk/rp.Verifier 验签（测试在需要处自行 Verify）。
type saTokenEnv struct {
	t        *testing.T
	db       *gorm.DB
	ctr      *ctroidc.OIDCCtr
	provider interface{}
	engine   *gin.Engine
	issuer   string
}

// newSATokenEnv 构造完整环境。所有 model 均走 testutil.SetupSQLite（注册为全局 iam 库），
// provider 用同一 db getter 装配（与生产 SetupOIDCProviderWithDB 同路径）。
func newSATokenEnv(t *testing.T) *saTokenEnv {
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

	db := testutil.SetupSQLite(t,
		&model.TenantEntity{},
		&model.UserEntity{},
		&model.ServiceAccountCredentialEntity{},
		&model.ServiceAccountScopeEntity{},
		&model.APIResourceEntity{},
		&model.APIResourceScopeEntity{},
		&model.TenantAPIResourceEntity{},
		&model.ApplicationEntity{},
		&model.TenantApplicationEntity{},
		&model.UserApplicationEntity{},
		&model.RoleEntity{},
		&model.UserRoleEntity{},
	)
	dbGetter := func(ctx context.Context) *gorm.DB { return db.WithContext(ctx) }

	oldRedis := dbclient.RedisCli
	mr := miniredis.RunT(t)
	cli := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	dbclient.RedisCli = cli
	t.Cleanup(func() {
		dbclient.RedisCli = oldRedis
		_ = cli.Close()
	})

	ctr, stop := ctroidc.NewOIDCCtr(dbGetter)
	t.Cleanup(stop)

	engine := gin.New()
	InitOIDC(engine.Group("/"), ctr)
	return &saTokenEnv{t: t, db: db, ctr: ctr, engine: engine, issuer: saTokenTestIssuer}
}

func (e *saTokenEnv) doToken(form url.Values) *httptest.ResponseRecorder {
	return e.doTokenWith(form, nil)
}

func (e *saTokenEnv) doTokenWithContext(ctx context.Context, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/oidc/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

func (e *saTokenEnv) doTokenWith(form url.Values, modify func(*http.Request)) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/oidc/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if modify != nil {
		modify(req)
	}
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

func (e *saTokenEnv) seedTenant(id string, isolation model.TenantIsolationMode) {
	e.t.Helper()
	if isolation == "" {
		isolation = model.TenantIsolationShared
	}
	if err := e.db.Create(&model.TenantEntity{
		BaseEntity:    gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		Code:          "code-" + id,
		Name:          "tenant-" + id,
		Status:        model.TenantStatusActive,
		IsolationMode: isolation,
	}).Error; err != nil {
		e.t.Fatalf("seed tenant: %v", err)
	}
}

func (e *saTokenEnv) seedServiceAccount(id, tenantID string) {
	e.t.Helper()
	joined := time.Now()
	if err := e.db.Create(&model.UserEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		TenantID:   tenantID,
		UserType:   model.UserTypeMachine,
		Status:     model.UserStatusActive,
		Source:     model.UserSourceManual,
		Name:       "sa-" + id,
		JoinedAt:   &joined,
	}).Error; err != nil {
		e.t.Fatalf("seed service account: %v", err)
	}
}

func (e *saTokenEnv) seedClientSecretCredential(id, tenantID, saID, secret string, expiresAt time.Time) {
	e.t.Helper()
	if err := e.db.Create(&model.ServiceAccountCredentialEntity{
		BaseEntity:       gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		TenantID:         tenantID,
		ServiceAccountID: saID,
		Name:             "cred-" + id,
		CredentialType:   model.ServiceAccountCredentialTypeClientSecret,
		SecretHash:       credential.HashSecret(secret),
		ExpiresAt:        expiresAt,
	}).Error; err != nil {
		e.t.Fatalf("seed client_secret credential: %v", err)
	}
}

// rsaPublicJWK 把 RSA 公钥转成测试用的公开 JWK 载具（n/e 为 base64url 无填充）。
func rsaPublicJWK(pub *rsa.PublicKey, alg string) model.ServiceAccountPublicKeyJWK {
	return model.ServiceAccountPublicKeyJWK{
		Kty: "RSA",
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		Alg: alg,
		Use: "sig",
	}
}

func (e *saTokenEnv) seedPublicKeyCredential(id, tenantID, saID string, pub *rsa.PublicKey, alg model.ServiceAccountKeyAlgorithm, expiresAt time.Time) {
	e.t.Helper()
	if err := e.db.Create(&model.ServiceAccountCredentialEntity{
		BaseEntity:       gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		TenantID:         tenantID,
		ServiceAccountID: saID,
		Name:             "cred-" + id,
		CredentialType:   model.ServiceAccountCredentialTypePublicKey,
		PublicKeyJWK:     rsaPublicJWK(pub, string(alg)),
		KeyAlgorithm:     alg,
		ExpiresAt:        expiresAt,
	}).Error; err != nil {
		e.t.Fatalf("seed public_key credential: %v", err)
	}
}

func (e *saTokenEnv) seedAPIResource(id, audience, appID string, status model.APIResourceStatus) {
	e.t.Helper()
	if status == "" {
		status = model.APIResourceStatusEnable
	}
	if err := e.db.Create(&model.APIResourceEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: id}},
		AppID:      appID,
		Audience:   audience,
		Name:       "res-" + id,
		Status:     status,
	}).Error; err != nil {
		e.t.Fatalf("seed api resource: %v", err)
	}
}

func (e *saTokenEnv) seedScope(tenantID, saID, resourceID string, scopes ...string) {
	e.t.Helper()
	for i, s := range scopes {
		if err := e.db.Create(&model.ServiceAccountScopeEntity{
			TenantID:         tenantID,
			ServiceAccountID: saID,
			ResourceID:       resourceID,
			Scope:            s,
			CreatedBy:        "test",
			UpdatedBy:        "test",
		}).Error; err != nil {
			e.t.Fatalf("seed scope %d: %v", i, err)
		}
	}
}

// seedAppAccess 给 appID 建好应用/订阅/准入门禁链条（application.CheckUsable 的三项条件）。
func (e *saTokenEnv) seedAppAccess(appID, tenantID, saID string) {
	e.t.Helper()
	if err := e.db.Create(&model.ApplicationEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: appID}},
		Code:       "app-" + appID,
		Name:       "app-" + appID,
		Status:     model.AppStatusEnable,
	}).Error; err != nil {
		e.t.Fatalf("seed application: %v", err)
	}
	if err := e.db.Create(&model.TenantApplicationEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "ta-" + appID}},
		TenantID:   tenantID,
		AppID:      appID,
		Status:     model.TenantApplicationStatusEnable,
	}).Error; err != nil {
		e.t.Fatalf("seed tenant_application: %v", err)
	}
	if err := e.db.Create(&model.UserApplicationEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "ua-" + appID + "-" + saID}},
		TenantID:   tenantID,
		UserID:     saID,
		AppID:      appID,
		Status:     model.UserApplicationStatusEnable,
		Source:     model.UserApplicationSourceManual,
	}).Error; err != nil {
		e.t.Fatalf("seed user_application: %v", err)
	}
}

func (e *saTokenEnv) seedRole(roleID, tenantID, appID string, code model.RoleCode, saID string) {
	e.t.Helper()
	role := &model.RoleEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: roleID}},
		TenantID:   tenantID,
		AppID:      appID,
		Code:       code,
		Name:       "role-" + roleID,
	}
	if err := e.db.Create(role).Error; err != nil {
		e.t.Fatalf("seed role: %v", err)
	}
	if err := e.db.Create(&model.UserRoleEntity{
		BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "ur-" + roleID + "-" + saID}},
		TenantID:   tenantID,
		UserID:     saID,
		RoleID:     roleID,
	}).Error; err != nil {
		e.t.Fatalf("seed user_role: %v", err)
	}
}

// makeRS256Assertion 生成一条合法的 private_key_jwt 断言（可改 claims/header 做负向用例）。
func makeRS256Assertion(t *testing.T, priv *rsa.PrivateKey, kid, clientID string, mutate func(jwt.MapClaims, map[string]any)) string {
	t.Helper()
	now := time.Now()
	claims := jwt.MapClaims{
		"iss": clientID,
		"sub": clientID,
		"aud": saTokenTestIssuer + "/oauth/token",
		"exp": now.Add(2 * time.Minute).Unix(),
		"iat": now.Unix(),
		"jti": "jti-" + randHex(8),
	}
	header := map[string]any{"kid": kid, "typ": "JWT"}
	if mutate != nil {
		mutate(claims, header)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	for k, v := range header {
		tok.Header[k] = v
	}
	signed, err := tok.SignedString(priv)
	if err != nil {
		t.Fatalf("sign assertion: %v", err)
	}
	return signed
}

func randHex(n int) string {
	const alphabet = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[int(time.Now().UnixNano()+int64(i)*31)%len(alphabet)]
	}
	return string(b)
}

func decodeJWTMap(t *testing.T, token string) map[string]any {
	t.Helper()
	tok, _, err := jwt.NewParser().ParseUnverified(token, jwt.MapClaims{})
	if err != nil {
		t.Fatalf("parse token unverified: %v", err)
	}
	m, ok := tok.Claims.(jwt.MapClaims)
	if !ok {
		t.Fatalf("claims type = %T", tok.Claims)
	}
	return m
}

func decodeTokenClaims(t *testing.T, token string) *contract.TokenClaims {
	t.Helper()
	claims := &contract.TokenClaims{}
	if _, err := jwt.NewParser(jwt.WithoutClaimsValidation()).ParseWithClaims(token, claims, func(tok *jwt.Token) (any, error) {
		return nil, nil
	}); err != nil {
		// 无 keyfunc 无法验签；这里只取 claim（签名另由 sdk/rp.Verifier 验证）。
		_ = err
	}
	return claims
}

func jsonBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode response body: %v; body=%s", err, w.Body.String())
	}
	return m
}

var _ = dbclient.IamDB
