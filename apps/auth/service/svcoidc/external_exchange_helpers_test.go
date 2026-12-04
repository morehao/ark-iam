// SPDX-License-Identifier: AGPL-3.0-only

package svcoidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/dto/dtoexternal"
	"github.com/morehao/ark-iam/apps/auth/service/svcauth"
	svcdb "github.com/morehao/ark-iam/apps/auth/service/svcdb"
	"github.com/morehao/ark-iam/pkg/code"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"gorm.io/gorm"
)

const (
	exchangeClientID   = "om_server"
	exchangeAudience   = "om.api"
	exchangeTestIssuer = "http://localhost:8099/oidc"
	machineOwnerUserID = "user-om-server"
)

// setExchangeTestConf 设置 auth config：issuer + externalExchange 段（audience/client）。
func setExchangeTestConf(t *testing.T) {
	t.Helper()
	appconfig.Conf = &pkgconfig.Config{
		OIDC: pkgconfig.OIDC{
			Issuer:        exchangeTestIssuer,
			AllowInsecure: true,
			ExternalExchange: pkgconfig.ExternalExchangeConfig{
				ClientID:  exchangeClientID,
				Audiences: []string{exchangeAudience},
			},
		},
	}
}

// setupExchangeProvider 手工装配一个真实 op.Provider（不依赖 Redis 协议态存储）：
// 用内存 stub 作为 ProtocolStateStore，签名密钥用固定 RSA key，其余走 PersistentStore 默认实现。
// extraOpts 追加 PersistentStore 选项（如 WithAppAccessEnforcement(true)）。
func setupExchangeProvider(t *testing.T, gdb *gorm.DB, extraOpts ...oidcop.PersistentStoreOption) *OIDCProvider {
	t.Helper()
	dbGetter := func(ctx context.Context) *gorm.DB { return gdb.WithContext(ctx) }

	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	kid := DeriveKeyID(&privKey.PublicKey)

	storeOpts := []oidcop.PersistentStoreOption{
		oidcop.WithDB(dbGetter),
		oidcop.WithIssuer(exchangeTestIssuer),
	}
	storeOpts = append(storeOpts, extraOpts...)
	persistentStore := oidcop.NewPersistentStore(storeOpts...)
	storage := oidcop.NewOIDCStorage(&stubProtocolStateStore{}, persistentStore, privKey, kid)

	encKey, encKeyID, err := loadEncryptionKey()
	if err != nil {
		t.Fatalf("load encryption key: %v", err)
	}
	opConfig := &op.Config{
		CryptoKey:      encKey,
		CryptoKeyId:    encKeyID,
		CodeMethodS256: true,
	}
	opts := []op.Option{
		op.WithCustomAuthEndpoint(op.NewEndpoint("authorize")),
		op.WithAllowInsecure(),
	}
	provider, err := op.NewProvider(opConfig, storage, customIssuerFromRequest(exchangeTestIssuer), opts...)
	if err != nil {
		t.Fatalf("op.NewProvider failed: %v", err)
	}
	return &OIDCProvider{Provider: provider, Storage: storage, issuer: exchangeTestIssuer}
}

// stubProtocolStateStore 是 ProtocolStateStore 的空实现：exchange 签发路径不触碰协议态，
// 仅用于避免测试依赖 Redis。
type stubProtocolStateStore struct{}

func (s *stubProtocolStateStore) CreateAuthRequest(ctx context.Context, authReq *oidc.AuthRequest, userID string, tenantID string) (op.AuthRequest, error) {
	return nil, errors.New("stub: not implemented")
}
func (s *stubProtocolStateStore) AuthRequestByID(ctx context.Context, id string) (op.AuthRequest, error) {
	return nil, errors.New("stub: not implemented")
}
func (s *stubProtocolStateStore) AuthRequestByCode(ctx context.Context, code string) (op.AuthRequest, error) {
	return nil, errors.New("stub: not implemented")
}
func (s *stubProtocolStateStore) SaveAuthCode(ctx context.Context, id, code string) error { return nil }
func (s *stubProtocolStateStore) CompleteAuthRequest(ctx context.Context, id string, subject string, authTime time.Time, amr []string, acr string, tenantID string, done bool) error {
	return nil
}
func (s *stubProtocolStateStore) AssociateSession(ctx context.Context, id string, sessionID string) error {
	return nil
}
func (s *stubProtocolStateStore) DeleteAuthRequest(ctx context.Context, id string) error { return nil }
func (s *stubProtocolStateStore) ConsumeAuthCode(ctx context.Context, code string) (op.AuthRequest, error) {
	return nil, errors.New("stub: not implemented")
}
func (s *stubProtocolStateStore) Health(ctx context.Context) error { return nil }

// setSvcdbGetter 注入/清理 svcdb.DB（供 identityMapper 默认 DBProvider 落测试库）。
func setSvcdbGetter(getter func(ctx context.Context) *gorm.DB) {
	svcdb.Set(getter)
}

// newExchangeIdentitySvc 构造外部身份编排服务。
func newExchangeIdentitySvc(gdb *gorm.DB) svcauth.ExternalIdentitySvc {
	return svcauth.NewExternalIdentitySvc(func(ctx context.Context) *gorm.DB { return gdb.WithContext(ctx) })
}

// newExchangeReq 构造一个默认合法的 exchange 请求（Operator 默认填 machine 主体）。
func newExchangeReq(issuer, subject string) *dtoexternal.ExternalExchangeReq {
	return &dtoexternal.ExternalExchangeReq{
		Issuer:          issuer,
		ExternalSubject: subject,
		Profile:         &dtoexternal.ExternalProfile{UnionID: "union-1"},
		Operator:        objidentity.Operator{UserID: machineOwnerUserID},
	}
}

// codeAuthForbidden 返回 403 错误（与 service 层同源比较用）。
func codeAuthForbidden() error {
	return code.GetError(code.AuthExternalExchangeForbiddenError)
}
