package router

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/golib/dbaccess/gormdao"
)

func ecdsaPublicJWK(pub *ecdsa.PublicKey) model.ServiceAccountPublicKeyJWK {
	x := make([]byte, 32)
	y := make([]byte, 32)
	pub.X.FillBytes(x)
	pub.Y.FillBytes(y)
	return model.ServiceAccountPublicKeyJWK{
		Kty: "EC",
		Crv: "P-256",
		X:   base64.RawURLEncoding.EncodeToString(x),
		Y:   base64.RawURLEncoding.EncodeToString(y),
		Alg: "ES256",
		Use: "sig",
	}
}

func makeES256Assertion(t *testing.T, priv *ecdsa.PrivateKey, kid, clientID string) string {
	t.Helper()
	now := time.Now()
	claims := jwt.MapClaims{
		"iss": clientID,
		"sub": clientID,
		"aud": saTokenTestIssuer + "/oauth/token",
		"exp": now.Add(2 * time.Minute).Unix(),
		"iat": now.Unix(),
		"jti": "es256-jti-" + randHex(8),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = kid
	signed, err := tok.SignedString(priv)
	require.NoError(t, err)
	return signed
}

func TestServiceAccountToken_PrivateKeyJWT_ES256_A2(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-ec", "t1")
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-ec", "res-rpapi", "directory.read")

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	if err := env.db.Create(&model.ServiceAccountCredentialEntity{
		BaseEntity:       gormdao.BaseEntity{StringID: gormdao.StringID{ID: "cred-ec"}},
		TenantID:         "t1",
		ServiceAccountID: "sa-ec",
		Name:             "cred-ec",
		CredentialType:   model.ServiceAccountCredentialTypePublicKey,
		PublicKeyJWK:     ecdsaPublicJWK(&priv.PublicKey),
		KeyAlgorithm:     model.ServiceAccountKeyAlgorithmES256,
		ExpiresAt:        time.Now().Add(24 * time.Hour),
	}).Error; err != nil {
		t.Fatalf("seed ES256 credential: %v", err)
	}

	assertion := makeES256Assertion(t, priv, "cred-ec", "sa_sa-ec")
	w := env.doToken(url.Values{
		"grant_type":            {"client_credentials"},
		"client_id":             {"sa_sa-ec"},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion},
		"resource":              {"rpapi"},
		"scope":                 {"directory.read"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	ident, err := env.audienceVerifier("rpapi").Verify(context.Background(), jsonBody(t, w)["access_token"].(string))
	require.NoError(t, err)
	assert.True(t, ident.IsMachine)
	assert.Equal(t, "sa-ec", ident.UserID)
}

// TestServiceAccountToken_IssuerBoundary_A2 覆盖 shared 租户 SA 打 D issuer、D 租户 SA 打中央 issuer
// 两组负向用例；正确 issuer 的组合仍应成功。
func TestServiceAccountToken_IssuerBoundary_A2(t *testing.T) {
	const dIssuer = "https://tenant-d.example.com/oidc"
	env := newSATokenEnv(t)
	env.seedTenant("t1", model.TenantIsolationShared)
	env.seedServiceAccount("sa-shared", "t1")
	env.seedClientSecretCredential("cred-shared", "t1", "sa-shared", "s3cret-shared", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-shared", "res-rpapi", "directory.read")

	sharedForm := url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-shared"}, "client_secret": {"s3cret-shared"}, "resource": {"rpapi"}, "scope": {"directory.read"}}

	// shared 租户 SA 打 D issuer → invalid_client
	w := env.doTokenWithContext(oidcctx.WithIssuer(context.Background(), dIssuer), sharedForm)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
	// shared 租户 SA 打中央 issuer → 成功
	w = env.doToken(sharedForm)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// D 租户：dedicated，issuer 为其派生 issuer
	env.seedTenant("td", model.TenantIsolationDedicated)
	require.NoError(t, env.db.WithContext(dbclient.CrossTenantContext(context.Background())).Model(&model.TenantEntity{}).Where("id = ?", "td").Update("issuer", dIssuer).Error)
	env.seedServiceAccount("sa-dedicated", "td")
	env.seedClientSecretCredential("cred-dedicated", "td", "sa-dedicated", "s3cret-dedicated", time.Now().Add(24*time.Hour))
	env.seedScope("td", "sa-dedicated", "res-rpapi", "directory.read")
	dedicatedForm := url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa_sa-dedicated"}, "client_secret": {"s3cret-dedicated"}, "resource": {"rpapi"}, "scope": {"directory.read"}}

	// D 租户 SA 打中央 issuer → invalid_client
	w = env.doToken(dedicatedForm)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	// D 租户 SA 打 D issuer → 成功
	w = env.doTokenWithContext(oidcctx.WithIssuer(context.Background(), dIssuer), dedicatedForm)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// TestServiceAccountToken_PrivateKeyJWT_ReplayGuardUnavailable_A2 Redis 不可用时
// private_key_jwt fail-closed invalid_client；client_secret 路径不受影响（不依赖 Redis）。
func TestServiceAccountToken_PrivateKeyJWT_ReplayGuardUnavailable_A2(t *testing.T) {
	env := newSATokenEnv(t)
	env.seedTenant("t1", "")
	env.seedServiceAccount("sa-user-2", "t1")
	priv, pub := newRSAKeyPair(t)
	env.seedPublicKeyCredential("cred-pub-1", "t1", "sa-user-2", pub, model.ServiceAccountKeyAlgorithmRS256, time.Now().Add(24*time.Hour))
	env.seedClientSecretCredential("cred-secret", "t1", "sa-user-2", "s3cret-value", time.Now().Add(24*time.Hour))
	env.seedAPIResource("res-rpapi", "rpapi", "", model.APIResourceStatusEnable)
	env.seedScope("t1", "sa-user-2", "res-rpapi", "directory.read")

	clientID := "sa_sa-user-2"
	assertion := makeRS256Assertion(t, priv, "cred-pub-1", clientID, nil)
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_assertion": {assertion}, "resource": {"rpapi"}}

	saved := dbclient.RedisCli
	dbclient.RedisCli = nil
	w := env.doToken(form)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assertOAuthErrorBody(t, w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
	// client_secret 路径不依赖 Redis，仍可签发。
	w = env.doToken(url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_secret": {"s3cret-value"}, "resource": {"rpapi"}, "scope": {"directory.read"}})
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	dbclient.RedisCli = saved

	// Redis 恢复后，同一条（未占位的）断言可以成功签发。
	w = env.doToken(form)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}
