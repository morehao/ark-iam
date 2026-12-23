package rp

import (
	"crypto/elliptic"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ClientAssertionTypeJWTBearer 是 RFC 7523 的 client_assertion_type 固定取值。
const ClientAssertionTypeJWTBearer = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"

// private_key_jwt 断言支持的签名算法。
const (
	// SigningAlgorithmRS256 用于 RSA 私钥（kty=RSA，≥2048）。
	SigningAlgorithmRS256 = "RS256"
	// SigningAlgorithmES256 用于 P-256 EC 私钥（kty=EC + crv=P-256）。
	SigningAlgorithmES256 = "ES256"
)

// clientAssertionTTL 是 client_assertion 的有效期（OP 要求 exp 晚于当下且不晚于 now+5 分钟）。
const clientAssertionTTL = 60 * time.Second

// parseClientAssertionKey 解析并校验 private_key_jwt 断言私钥与签名算法。
//
// 只接受 RSA 私钥 + RS256，或 P-256 EC 私钥 + ES256（与 OP 侧凭据创建校验同口径）。
func parseClientAssertionKey(pemData, signingAlgorithm string) (any, jwt.SigningMethod, error) {
	switch signingAlgorithm {
	case SigningAlgorithmRS256:
		key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(pemData))
		if err != nil {
			return nil, nil, fmt.Errorf("rp: parse RSA private key PEM: %w", err)
		}
		return key, jwt.SigningMethodRS256, nil
	case SigningAlgorithmES256:
		key, err := jwt.ParseECPrivateKeyFromPEM([]byte(pemData))
		if err != nil {
			return nil, nil, fmt.Errorf("rp: parse EC private key PEM: %w", err)
		}
		if key.Curve != elliptic.P256() {
			return nil, nil, errors.New("rp: ES256 requires a P-256 EC private key")
		}
		return key, jwt.SigningMethodES256, nil
	default:
		return nil, nil, fmt.Errorf("rp: unsupported signingAlgorithm %q (want RS256 or ES256)", signingAlgorithm)
	}
}

// newClientAssertion 生成一次 private_key_jwt 的 client_assertion（RFC 7523）。
//
// 断言声明：iss = sub = client_id，aud = 本次请求的 token endpoint 绝对 URL（TokenURL），
// exp = now+60s，iat = now，jti = 随机唯一值；JWT 头 kid = 凭据 ID，alg = SigningAlgorithm。
func (c *TokenClient) newClientAssertion() (string, error) {
	if c == nil || c.assertionKey == nil || c.assertionMethod == nil {
		return "", errors.New("rp: token client is not configured for private_key_jwt")
	}
	jti, err := newAssertionJTI()
	if err != nil {
		return "", err
	}
	now := c.now()
	claims := jwt.RegisteredClaims{
		Issuer:    c.cfg.ClientID,
		Subject:   c.cfg.ClientID,
		Audience:  jwt.ClaimStrings{c.cfg.TokenURL},
		ExpiresAt: jwt.NewNumericDate(now.Add(clientAssertionTTL)),
		IssuedAt:  jwt.NewNumericDate(now),
		ID:        jti,
	}
	token := jwt.NewWithClaims(c.assertionMethod, claims)
	token.Header["kid"] = c.cfg.KeyID
	signed, err := token.SignedString(c.assertionKey)
	if err != nil {
		return "", fmt.Errorf("rp: sign client assertion: %w", err)
	}
	return signed, nil
}

// newAssertionJTI 生成 128-bit 随机 jti（hex，32 字符 ≤ 128 字符上限）。
func newAssertionJTI() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("rp: generate client assertion jti: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
