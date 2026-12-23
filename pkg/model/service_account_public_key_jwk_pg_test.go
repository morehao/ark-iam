//go:build pg

package model

import (
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestServiceAccountPublicKeyJWKDBRoundTripPostgres 是 A15 的 PostgreSQL serializer 专项：
// public_key_jwk 经 gorm serializer:json 落 PG json 列，原始文本是 canonical JSON；
// 读回后指纹与写入前一致；零值落 '{}' 可读回为零值（SQLite 侧见同句 SQLite round-trip 测试）。
//
// 运行方式: go test -tags pg ./pkg/model -run TestServiceAccountPublicKeyJWKDBRoundTripPostgres -v
func TestServiceAccountPublicKeyJWKDBRoundTripPostgres(t *testing.T) {
	db, err := gorm.Open(postgres.Open(serviceAccountPGDSN(t)), &gorm.Config{Logger: logger.Default.LogMode(logger.Warn)})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	if err := db.Migrator().DropTable(&ServiceAccountCredentialEntity{}); err != nil {
		t.Fatalf("drop credential table: %v", err)
	}
	if err := db.AutoMigrate(&ServiceAccountCredentialEntity{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}

	// 输入字段顺序任意：Parse 后由结构体固定字段顺序重序列化（canonical JSON）。
	jwk, err := ParseServiceAccountPublicKeyJWK([]byte(`{"e":"AQAB","n":"pg-rsa-modulus","kty":"RSA","alg":"RS256","use":"sig","key_ops":["verify"]}`))
	if err != nil {
		t.Fatalf("parse jwk: %v", err)
	}
	canonical, err := jwk.CanonicalJSON()
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	cred := &ServiceAccountCredentialEntity{
		TenantID: "t1", ServiceAccountID: "sa1", Name: "pg-jwk",
		CredentialType: ServiceAccountCredentialTypePublicKey,
		PublicKeyJWK:   jwk, KeyAlgorithm: ServiceAccountKeyAlgorithmRS256,
		ExpiresAt: time.Now().Add(time.Hour),
	}
	if err := db.Create(cred).Error; err != nil {
		t.Fatalf("create pg credential: %v", err)
	}
	var raw string
	if err := db.Raw(`SELECT public_key_jwk::text FROM iam_service_account_credential WHERE id = ?`, cred.ID).Scan(&raw).Error; err != nil {
		t.Fatalf("read raw public_key_jwk: %v", err)
	}
	if raw != string(canonical) {
		t.Errorf("PG public_key_jwk raw text = %s, want canonical %s", raw, canonical)
	}
	if !strings.Contains(raw, `"key_ops":["verify"]`) {
		t.Errorf("raw text missing key_ops: %s", raw)
	}

	var loaded ServiceAccountCredentialEntity
	if err := db.First(&loaded, "id = ?", cred.ID).Error; err != nil {
		t.Fatalf("reload pg credential: %v", err)
	}
	if loaded.PublicKeyJWK.Fingerprint() != jwk.Fingerprint() || loaded.PublicKeyJWK.N != "pg-rsa-modulus" {
		t.Errorf("PG round trip jwk = %+v, fingerprint %s != %s", loaded.PublicKeyJWK, loaded.PublicKeyJWK.Fingerprint(), jwk.Fingerprint())
	}

	// 零值 public_key_jwk 默认 '{}'，可读回零值。
	zero := &ServiceAccountCredentialEntity{
		TenantID: "t1", ServiceAccountID: "sa2", Name: "pg-zero",
		CredentialType: ServiceAccountCredentialTypeClientSecret,
		ExpiresAt:      time.Now().Add(time.Hour),
	}
	if err := db.Create(zero).Error; err != nil {
		t.Fatalf("create zero jwk credential: %v", err)
	}
	var zeroRaw string
	if err := db.Raw(`SELECT public_key_jwk::text FROM iam_service_account_credential WHERE id = ?`, zero.ID).Scan(&zeroRaw).Error; err != nil {
		t.Fatalf("read zero jwk raw: %v", err)
	}
	if zeroRaw != "{}" {
		t.Errorf("zero public_key_jwk raw = %q, want {}", zeroRaw)
	}
	var zeroLoaded ServiceAccountCredentialEntity
	if err := db.First(&zeroLoaded, "id = ?", zero.ID).Error; err != nil {
		t.Fatalf("reload zero: %v", err)
	}
	if zeroLoaded.PublicKeyJWK.Kty != "" {
		t.Errorf("zero jwk round trip = %+v", zeroLoaded.PublicKeyJWK)
	}
}
