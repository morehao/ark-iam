package oidcop

import (
	"context"
	"fmt"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/crypto"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/morehao/ark-iam/contract"
)

// IssueServiceAccountAccessToken 签发服务账号 client_credentials 的
// resource_client_credentials access token（设计 §1.2）。
//
// 复用 OIDCStorage.CreateAccessToken（= PersistentStore.CreateAccessToken）产生 access token
// id（jti）与过期时间，并经 storeAccessTokenMeta 写入 introspection 元数据；claims 由
// oidc.NewAccessTokenClaims 构造后合入 ServiceAccountTokenRequest.privateClaims()
// （token_profile=resource_client_credentials、tenant_id、user_id、client_id、scope、groups）。
//
// 与 op.CreateAccessToken 的唯一差异：**JWT header typ=at+jwt**（RFC 9068）。
// 不能直接用 op.CreateAccessToken —— 其签名器（zitadel op.SignerFromKey）固定把 header
// typ 写成 "JWT"，会被 sdk/rp 的 checkResourceProfileCommon（要求 at+jwt）拒绝。
func (s *OIDCStorage) IssueServiceAccountAccessToken(ctx context.Context, req *ServiceAccountTokenRequest) (string, error) {
	accessTokenID, expiration, err := s.CreateAccessToken(ctx, req)
	if err != nil {
		return "", err
	}
	signingKey, err := s.SigningKey(ctx)
	if err != nil {
		return "", err
	}
	// 与 op.CreateJWT 的 claim 构造逐项一致（issuer 来自 issueCtx 的 op.ContextWithIssuer）。
	claims := oidc.NewAccessTokenClaims(
		op.IssuerFromContext(ctx), req.GetSubject(), req.GetAudience(), expiration,
		accessTokenID, req.ClientID, 0,
	)
	claims.Claims = req.privateClaims()
	signer, err := newResourceAccessTokenSigner(signingKey)
	if err != nil {
		return "", err
	}
	return crypto.Sign(claims, signer)
}

// newResourceAccessTokenSigner 用 OP 的 active signing key 构造 jose.Signer，且 header 为
// typ=at+jwt + kid（RFC 9068 access token）。
func newResourceAccessTokenSigner(key op.SigningKey) (jose.Signer, error) {
	if key == nil {
		return nil, fmt.Errorf("oidcop: signing key must not be nil")
	}
	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: key.SignatureAlgorithm(),
		Key:       &jose.JSONWebKey{Key: key.Key(), KeyID: key.ID()},
	}, (&jose.SignerOptions{}).WithType(contract.AccessTokenTyp))
	if err != nil {
		return nil, fmt.Errorf("oidcop: build resource access token signer: %w", err)
	}
	return signer, nil
}
