package model_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
)

// TestServiceAccountPublicKeyJWKCanonicalAndFingerprint 钉住 public_key_jwk 的规范形态：
// 同一公钥不同字段顺序 → 同一 canonical JSON / 同一指纹（sha256 前 16 hex，不是 kid）。
func TestServiceAccountPublicKeyJWKCanonicalAndFingerprint(t *testing.T) {
	rawA := []byte(`{"kty":"RSA","n":"0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAtVT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn64tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FDW2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n91CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINHaQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw","e":"AQAB","alg":"RS256","use":"sig","key_ops":["verify"]}`)
	rawB := []byte(`{"key_ops":["verify"],"use":"sig","alg":"RS256","e":"AQAB","n":"0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAtVT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn64tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FDW2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n91CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINHaQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw","kty":"RSA"}`)

	a, err := model.ParseServiceAccountPublicKeyJWK(rawA)
	if err != nil {
		t.Fatalf("parse A: %v", err)
	}
	b, err := model.ParseServiceAccountPublicKeyJWK(rawB)
	if err != nil {
		t.Fatalf("parse B: %v", err)
	}
	canonA, err := a.CanonicalJSON()
	if err != nil {
		t.Fatalf("canonical A: %v", err)
	}
	canonB, err := b.CanonicalJSON()
	if err != nil {
		t.Fatalf("canonical B: %v", err)
	}
	if string(canonA) != string(canonB) {
		t.Fatalf("不同字段顺序的同一 JWK 必须得到同一 canonical JSON:\nA=%s\nB=%s", canonA, canonB)
	}
	// 字段按结构体固定顺序：kty, n, e, alg, use, key_ops（未给 crv/x/y 不出现）
	if want := `{"kty":"RSA","n":"0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAtVT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn64tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FDW2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n91CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINHaQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw","e":"AQAB","alg":"RS256","use":"sig","key_ops":["verify"]}`; string(canonA) != want {
		t.Fatalf("canonical JSON = %s\nwant %s", canonA, want)
	}
	sum := sha256.Sum256(canonA)
	wantFP := hex.EncodeToString(sum[:])[:16]
	if got := a.Fingerprint(); got != wantFP {
		t.Fatalf("fingerprint = %q, want %q", got, wantFP)
	}
	if a.Fingerprint() != b.Fingerprint() {
		t.Fatalf("字段顺序不同必须得到同一指纹：%q vs %q", a.Fingerprint(), b.Fingerprint())
	}
}

func TestParseServiceAccountPublicKeyJWKRejectsUnknownFields(t *testing.T) {
	for _, field := range []string{`"d"`, `"p"`, `"q"`, `"dp"`, `"dq"`, `"qi"`, `"oth"`, `"k"`, `"kid"`} {
		raw := `{"kty":"RSA","n":"n","e":"AQAB",` + field + `:"x"}`
		if _, err := model.ParseServiceAccountPublicKeyJWK([]byte(raw)); err == nil {
			t.Errorf("白名单外字段 %s 必须被拒绝", field)
		}
	}
	if _, err := model.ParseServiceAccountPublicKeyJWK([]byte(`null`)); err == nil {
		t.Error("null 不是合法 JWK 对象，必须被拒绝")
	}
}

func TestServiceAccountClientID(t *testing.T) {
	if got := model.BuildServiceAccountClientID("user-1"); got != "sa_user-1" {
		t.Fatalf("BuildServiceAccountClientID = %q, want sa_user-1", got)
	}
	if id, ok := model.ParseServiceAccountClientID("sa_user-1"); !ok || id != "user-1" {
		t.Fatalf("ParseServiceAccountClientID = %q/%v", id, ok)
	}
	for _, bad := range []string{"", "sa_", "user-1", "sa:user-1"} {
		if _, ok := model.ParseServiceAccountClientID(bad); ok {
			t.Errorf("ParseServiceAccountClientID(%q) should be false", bad)
		}
	}
}

// TestServiceAccountPublicKeyJWKDBRoundTrip 落库走过 serializer:json 且保存的是 canonical 文本；
// 读回与写入前指纹一致（A15 的 SQLite 侧）。
func TestServiceAccountPublicKeyJWKDBRoundTrip(t *testing.T) {
	db := openJSONGoldenDB(t, &model.ServiceAccountCredentialEntity{})

	jwk, err := model.ParseServiceAccountPublicKeyJWK([]byte(`{"e":"AQAB","kty":"RSA","n":"abc","alg":"RS256"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cred := &model.ServiceAccountCredentialEntity{
		TenantID: "t1", ServiceAccountID: "sa1", Name: "jwk-cred",
		CredentialType: model.ServiceAccountCredentialTypePublicKey,
		PublicKeyJWK:   jwk,
		KeyAlgorithm:   model.ServiceAccountKeyAlgorithmRS256,
		ExpiresAt:      time.Now().Add(time.Hour),
	}
	if err := db.Create(cred).Error; err != nil {
		t.Fatalf("create credential: %v", err)
	}
	wantRaw := `{"kty":"RSA","n":"abc","e":"AQAB","alg":"RS256"}`
	if got := rawColumn(t, db, model.TableNameServiceAccountCredential, "public_key_jwk", cred.ID); got != wantRaw {
		t.Errorf("public_key_jwk 原始文本 = %s, want %s", got, wantRaw)
	}

	var loaded model.ServiceAccountCredentialEntity
	if err := db.First(&loaded, "id = ?", cred.ID).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if loaded.PublicKeyJWK.Fingerprint() != jwk.Fingerprint() || loaded.PublicKeyJWK.N != "abc" {
		t.Errorf("round trip jwk = %+v, want fingerprint %s", loaded.PublicKeyJWK, jwk.Fingerprint())
	}

	// 零值 public_key_jwk 落 '{}'，读回仍是零值，不报错。
	zero := &model.ServiceAccountCredentialEntity{
		TenantID: "t1", ServiceAccountID: "sa2", Name: "zero-cred",
		CredentialType: model.ServiceAccountCredentialTypeClientSecret,
		ExpiresAt:      time.Now().Add(time.Hour),
	}
	if err := db.Create(zero).Error; err != nil {
		t.Fatalf("create zero credential: %v", err)
	}
	if got := rawColumn(t, db, model.TableNameServiceAccountCredential, "public_key_jwk", zero.ID); got != "{}" {
		t.Errorf("零值 public_key_jwk 原始文本 = %q, want {}", got)
	}
	var zeroLoaded model.ServiceAccountCredentialEntity
	if err := db.First(&zeroLoaded, "id = ?", zero.ID).Error; err != nil {
		t.Fatalf("reload zero: %v", err)
	}
	if zeroLoaded.PublicKeyJWK.Kty != "" || !strings.Contains(rawColumn(t, db, model.TableNameServiceAccountCredential, "public_key_jwk", zero.ID), "{}") {
		t.Errorf("zero jwk round trip = %+v", zeroLoaded.PublicKeyJWK)
	}
}
