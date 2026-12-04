package rp

import (
	"context"
	"errors"
)

// NewVerifierFromJWKS 是消费方接入的便捷入口：一步从 JWKS 地址构造校验器与密钥来源。
//
// 内部依次 rp.NewKeys（同步预取 + 后台刷新）与 rp.NewVerifier，省去消费方手写装配样板。
// 默认启用 WithIssuer / 由 opts 追加 WithAudiences / WithLeeway 等；
// jwksURL 为空或 NewKeys 失败时返回错误（fail-fast，避免"起来了但全部 401"）。
//
// 返回的 *Keys 需在进程退出时 Close()（或随校验器一同存活至进程结束）。
func NewVerifierFromJWKS(ctx context.Context, jwksURL string, opts ...VerifierOption) (*Verifier, *Keys, error) {
	if jwksURL == "" {
		return nil, nil, errors.New("rp: new verifier requires jwksURL")
	}
	keys, err := NewKeys(ctx, jwksURL)
	if err != nil {
		return nil, nil, err
	}
	return NewVerifier(keys, opts...), keys, nil
}
