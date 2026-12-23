package rp

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewTokenClient_Validation(t *testing.T) {
	valid := ClientCredentialsConfig{TokenURL: "http://x", ClientID: "sa_1", ClientSecret: "s", Resource: "rpapi"}
	_, err := NewTokenClient(valid, nil)
	require.NoError(t, err)

	cases := []struct {
		name string
		cfg  ClientCredentialsConfig
	}{
		{"empty", ClientCredentialsConfig{}},
		{"missing tokenURL", ClientCredentialsConfig{ClientID: "sa_1", ClientSecret: "s", Resource: "rpapi"}},
		{"missing clientID", ClientCredentialsConfig{TokenURL: "http://x", ClientSecret: "s", Resource: "rpapi"}},
		{"missing resource", ClientCredentialsConfig{TokenURL: "http://x", ClientID: "sa_1", ClientSecret: "s"}},
		{"missing client secret", ClientCredentialsConfig{TokenURL: "http://x", ClientID: "sa_1", Resource: "rpapi"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewTokenClient(tc.cfg, nil); err == nil {
				t.Fatalf("NewTokenClient(%s): want error, got nil", tc.name)
			}
		})
	}

	// client_secret 与 private_key_jwt 断言配置互斥（二选一）。
	_, err = NewTokenClient(ClientCredentialsConfig{
		TokenURL: "http://x", ClientID: "sa_1", Resource: "rpapi",
		ClientSecret: "s", PrivateKeyPEM: "pem", KeyID: "kid", SigningAlgorithm: SigningAlgorithmRS256,
	}, nil)
	require.Error(t, err)
}

func TestTokenClient_CachesAndRenews(t *testing.T) {
	var requests int32
	expiresIn := 3600
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		require.Equal(t, "client_credentials", r.PostFormValue("grant_type"))
		require.Equal(t, "directory.read", r.PostFormValue("scope"))
		require.Equal(t, "http://backend", r.PostFormValue("resource"))
		user, pass, ok := r.BasicAuth()
		require.True(t, ok)
		assert.Equal(t, "svc", user)
		assert.Equal(t, "secret", pass)
		_, _ = fmt.Fprintf(w, `{"access_token":"tok-%d","token_type":"Bearer","expires_in":%d}`,
			atomic.LoadInt32(&requests), expiresIn)
	}))
	defer srv.Close()

	client, err := NewTokenClient(ClientCredentialsConfig{
		TokenURL:     srv.URL,
		ClientID:     "svc",
		ClientSecret: "secret",
		Scopes:       []string{"directory.read"},
		Resource:     "http://backend",
	}, nil)
	require.NoError(t, err)

	first, err := client.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "tok-1", first)
	second, err := client.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, first, second, "有效期内必须复用缓存令牌")
	assert.Equal(t, int32(1), atomic.LoadInt32(&requests))

	// 令牌即将过期（<60s 余量）时必须提前续期。
	client.mu.Lock()
	client.expiresAt = time.Now().Add(10 * time.Second)
	client.mu.Unlock()
	third, err := client.Token(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, first, third)
	assert.Equal(t, int32(2), atomic.LoadInt32(&requests))

	client.Invalidate()
	_, err = client.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int32(3), atomic.LoadInt32(&requests))
}

func TestTokenClient_ErrorHandling(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
	}))
	defer srv.Close()

	client, err := NewTokenClient(ClientCredentialsConfig{
		TokenURL: srv.URL, ClientID: "c", ClientSecret: "s", Resource: "rpapi",
	}, nil)
	require.NoError(t, err)
	_, err = client.Token(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
}

func TestTokenClient_EmptyAccessToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"token_type":"Bearer"}`))
	}))
	defer srv.Close()

	client, err := NewTokenClient(ClientCredentialsConfig{
		TokenURL: srv.URL, ClientID: "c", ClientSecret: "s", Resource: "rpapi",
	}, nil)
	require.NoError(t, err)
	_, err = client.Token(context.Background())
	assert.Contains(t, err.Error(), "no access_token")
}

// TestTokenClient_BasicAuthSpecialChars 回归 P1-4：
// 客户端密钥含 URL 保留字符（+/=% 空格）时，必须按 RFC 7617 原样放入 Basic 头，
// 不得二次 URL 转义（否则 OP 侧再 Unescape 一次即失配导致 invalid_client）。
func TestTokenClient_BasicAuthSpecialChars(t *testing.T) {
	const wantID = "svc+client"
	const wantSecret = "p@ss+word/with=special%chars &more"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		require.True(t, ok)
		assert.Equal(t, wantID, user)
		assert.Equal(t, wantSecret, pass)
		_, _ = fmt.Fprint(w, `{"access_token":"tok","token_type":"Bearer","expires_in":3600}`)
	}))
	defer srv.Close()

	client, err := NewTokenClient(ClientCredentialsConfig{
		TokenURL: srv.URL, ClientID: wantID, ClientSecret: wantSecret, Resource: "rpapi",
	}, nil)
	require.NoError(t, err)
	_, err = client.Token(context.Background())
	require.NoError(t, err)
}

func rsaPrivateKeyPEM(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func ecPrivateKeyPEM(t *testing.T, curve elliptic.Curve) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// TestTokenClient_PrivateKeyJWT_RS256 断言 private_key_jwt 模式的请求形态与断言内容：
// 发送 client_assertion_type + client_assertion + client_id，不发 client_secret/Basic 头；
// 断言 iss=sub=client_id、aud=TokenURL、kid=KeyID、alg=RS256、exp/iat/jti 合规且可验签。
func TestTokenClient_PrivateKeyJWT_RS256(t *testing.T) {
	key, keyPEM := rsaPrivateKeyPEM(t)
	const clientID = "sa_abcdef"
	const keyID = "cred-123"

	var srv *httptest.Server
	var assertions []string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "client_credentials", r.PostFormValue("grant_type"))
		require.Equal(t, "http://backend", r.PostFormValue("resource"))
		require.Equal(t, clientID, r.PostFormValue("client_id"))
		require.Equal(t, ClientAssertionTypeJWTBearer, r.PostFormValue("client_assertion_type"))
		assert.Empty(t, r.PostFormValue("client_secret"), "断言模式不得发送 client_secret")
		_, _, basicOK := r.BasicAuth()
		assert.False(t, basicOK, "断言模式不得走 Basic 认证")

		rawAssertion := r.PostFormValue("client_assertion")
		require.NotEmpty(t, rawAssertion)
		assertions = append(assertions, rawAssertion)

		var rc jwt.RegisteredClaims
		parsed, err := jwt.ParseWithClaims(rawAssertion, &rc, func(tok *jwt.Token) (any, error) {
			return &key.PublicKey, nil
		}, jwt.WithValidMethods([]string{SigningAlgorithmRS256}))
		require.NoError(t, err)
		require.True(t, parsed.Valid)
		assert.Equal(t, keyID, parsed.Header["kid"])
		assert.Equal(t, SigningAlgorithmRS256, parsed.Header["alg"])
		assert.Equal(t, clientID, rc.Issuer)
		assert.Equal(t, clientID, rc.Subject)
		assert.Equal(t, jwt.ClaimStrings{srv.URL}, rc.Audience)
		require.NotNil(t, rc.ExpiresAt)
		require.NotNil(t, rc.IssuedAt)
		assert.True(t, rc.ExpiresAt.After(time.Now()))
		assert.True(t, rc.ExpiresAt.Before(time.Now().Add(5*time.Minute)))
		assert.NotEmpty(t, rc.ID)
		assert.LessOrEqual(t, len(rc.ID), 128)

		_, _ = fmt.Fprint(w, `{"access_token":"tok-assertion","token_type":"Bearer","expires_in":900}`)
	}))
	defer srv.Close()

	client, err := NewTokenClient(ClientCredentialsConfig{
		TokenURL:         srv.URL,
		ClientID:         clientID,
		PrivateKeyPEM:    keyPEM,
		KeyID:            keyID,
		SigningAlgorithm: SigningAlgorithmRS256,
		Resource:         "http://backend",
		Scopes:           []string{"directory.read"},
	}, nil)
	require.NoError(t, err)

	tok, err := client.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "tok-assertion", tok)
	require.Len(t, assertions, 1)

	// 每次断言必须带新的 jti（不能复用同一断言）。
	client.Invalidate()
	_, err = client.Token(context.Background())
	require.NoError(t, err)
	require.Len(t, assertions, 2)
	assert.NotEqual(t, assertions[0], assertions[1])
}

func TestTokenClient_PrivateKeyJWT_ES256(t *testing.T) {
	key, keyPEM := ecPrivateKeyPEM(t, elliptic.P256())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawAssertion := r.PostFormValue("client_assertion")
		require.NotEmpty(t, rawAssertion)
		parsed, err := jwt.Parse(rawAssertion, func(tok *jwt.Token) (any, error) {
			return &key.PublicKey, nil
		}, jwt.WithValidMethods([]string{SigningAlgorithmES256}))
		require.NoError(t, err)
		require.True(t, parsed.Valid)
		assert.Equal(t, SigningAlgorithmES256, parsed.Header["alg"])
		assert.Equal(t, "cred-ec", parsed.Header["kid"])
		_, _ = fmt.Fprint(w, `{"access_token":"tok-ec","token_type":"Bearer","expires_in":900}`)
	}))
	defer srv.Close()

	client, err := NewTokenClient(ClientCredentialsConfig{
		TokenURL:         srv.URL,
		ClientID:         "sa_ec",
		PrivateKeyPEM:    keyPEM,
		KeyID:            "cred-ec",
		SigningAlgorithm: SigningAlgorithmES256,
		Resource:         "rpapi",
	}, nil)
	require.NoError(t, err)
	tok, err := client.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "tok-ec", tok)
}

func TestNewTokenClient_PrivateKeyJWTValidation(t *testing.T) {
	_, rsaPEM := rsaPrivateKeyPEM(t)
	_, ecPEM := ecPrivateKeyPEM(t, elliptic.P256())
	_, p384PEM := ecPrivateKeyPEM(t, elliptic.P384())
	base := ClientCredentialsConfig{
		TokenURL: "http://x", ClientID: "sa_1", Resource: "rpapi",
		PrivateKeyPEM: rsaPEM, KeyID: "kid", SigningAlgorithm: SigningAlgorithmRS256,
	}
	_, err := NewTokenClient(base, nil)
	require.NoError(t, err)

	cases := []struct {
		name string
		mod  func(c *ClientCredentialsConfig)
	}{
		{"missing keyID", func(c *ClientCredentialsConfig) { c.KeyID = "" }},
		{"missing signingAlgorithm", func(c *ClientCredentialsConfig) { c.SigningAlgorithm = "" }},
		{"unsupported signingAlgorithm", func(c *ClientCredentialsConfig) { c.SigningAlgorithm = "HS256" }},
		{"algorithm does not match RSA key", func(c *ClientCredentialsConfig) { c.SigningAlgorithm = SigningAlgorithmES256 }},
		{"algorithm does not match EC key", func(c *ClientCredentialsConfig) { c.PrivateKeyPEM = ecPEM }},
		{"invalid PEM", func(c *ClientCredentialsConfig) { c.PrivateKeyPEM = "not-a-pem" }},
		{"EC P-384 rejected for ES256", func(c *ClientCredentialsConfig) {
			c.PrivateKeyPEM = p384PEM
			c.SigningAlgorithm = SigningAlgorithmES256
		}},
		{"assertion fields without private key", func(c *ClientCredentialsConfig) {
			c.PrivateKeyPEM = ""
			c.ClientSecret = ""
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mod(&cfg)
			if _, err := NewTokenClient(cfg, nil); err == nil {
				t.Fatalf("NewTokenClient(%s): want error, got nil", tc.name)
			}
		})
	}
}
