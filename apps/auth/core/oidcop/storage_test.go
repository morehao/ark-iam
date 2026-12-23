package oidcop

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/testsetup"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

func TestBuildOIDCSubject(t *testing.T) {
	if got := BuildSubject("12"); got != "person:12" {
		t.Fatalf("expected subject person:12, got %q", got)
	}
}

func TestParseOIDCSubject(t *testing.T) {
	personID, err := ParseSubject("person:34")
	if err != nil {
		t.Fatalf("expected subject to parse, got err: %v", err)
	}
	if personID != "34" {
		t.Fatalf("expected personID 34, got %s", personID)
	}
}

func TestParseOIDCSubjectRejectsInvalidFormat(t *testing.T) {
	_, err := ParseSubject("34")
	if err == nil {
		t.Fatal("expected invalid subject format to fail")
	}
	if !strings.Contains(err.Error(), "invalid oidc subject") {
		t.Fatalf("expected invalid subject error, got %v", err)
	}
}

func TestCompleteAuthRequestMarksRequestDone(t *testing.T) {
	testsetup.Initialize(testsetup.AppNameAuth)
	defer testsetup.Done(testsetup.AppNameAuth)
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ps, db := newProtocolConformanceStore(t)
	seedTestOIDCClient(t, db, "client-1", model.TokenEndpointAuthMethodBasic, model.ClientPKCEPolicyEnable)
	storage := NewOIDCStorage(NewRedisProtocolStateStore(), ps, privateKey, "test-key")
	req, err := storage.CreateAuthRequest(context.Background(), &oidc.AuthRequest{
		ClientID:            "client-1",
		RedirectURI:         "https://client.example.com/callback",
		State:               "state-1",
		Scopes:              []string{oidc.ScopeOpenID, oidc.ScopeProfile},
		ResponseType:        oidc.ResponseTypeCode,
		ResponseMode:        oidc.ResponseModeQuery,
		CodeChallenge:       testPKCEChallenge,
		CodeChallengeMethod: oidc.CodeChallengeMethodS256,
		Nonce:               "nonce-1",
	}, "")
	if err != nil {
		t.Fatalf("CreateAuthRequest failed: %v", err)
	}
	if req.Done() {
		t.Fatal("expected auth request to start incomplete")
	}

	authTime := time.Unix(1710000000, 0)
	err = storage.CompleteAuthRequest(context.Background(), req.GetID(), BuildSubject("88"), authTime, []string{"pwd"}, "", "", true)
	if err != nil {
		t.Fatalf("CompleteAuthRequest failed: %v", err)
	}

	updated, err := storage.AuthRequestByID(context.Background(), req.GetID())
	if err != nil {
		t.Fatalf("AuthRequestByID failed: %v", err)
	}
	if !updated.Done() {
		t.Fatal("expected auth request to be marked done")
	}
	if updated.GetSubject() != "person:88" {
		t.Fatalf("expected subject person:88, got %q", updated.GetSubject())
	}
	if !updated.GetAuthTime().Equal(authTime) {
		t.Fatalf("expected auth time %v, got %v", authTime, updated.GetAuthTime())
	}
	amr := updated.GetAMR()
	if len(amr) != 1 || amr[0] != "pwd" {
		t.Fatalf("expected amr [pwd], got %#v", amr)
	}
}

func TestOIDCClientLoginURLUsesIssuerSSOLogin(t *testing.T) {
	client := NewOIDCClient(&model.ApplicationClientEntity{Code: "client-1"}, "http://localhost:8099/oidc")

	got := client.LoginURL("ar-1")
	expected := "http://localhost:8099/oidc/sso-login?authRequestID=ar-1"
	if got != expected {
		t.Fatalf("expected sso-login url, got %q", got)
	}
}

func TestSigningKeyUsesAsymmetricPrivateKey(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	storage := NewOIDCStorage(nil, nil, privateKey, "test-key")
	key, err := storage.SigningKey(context.Background())
	if err != nil {
		t.Fatalf("SigningKey failed: %v", err)
	}
	if _, ok := key.Key().(*rsa.PrivateKey); !ok {
		t.Fatalf("expected rsa private key, got %T", key.Key())
	}
}

func TestKeySetExposesPublicKeyOnly(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	storage := NewOIDCStorage(nil, nil, privateKey, "test-key")
	keys, err := storage.KeySet(context.Background())
	if err != nil {
		t.Fatalf("KeySet failed: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("expected one key, got %d", len(keys))
	}
	if _, ok := keys[0].Key().(*rsa.PublicKey); !ok {
		t.Fatalf("expected rsa public key, got %T", keys[0].Key())
	}
}
