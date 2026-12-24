package rp

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

// NewResourceVerifierFromJWKS 是 MCP 资源服务器的便捷入口：一步从 JWKS 地址构造
// ResourceVerifier 与密钥来源。
//
// 内部依次 rp.NewKeys（同步预取 + 后台刷新 + 未知 kid 限速刷新）与
// rp.NewResourceVerifier（缺省只接受 token_profile=resource_delegated；可用
// WithAcceptedTokenProfiles 显式声明接受的资源 profile 集合，如同时接受
// resource_delegated + resource_client_credentials）。每个接受的资源 profile 都强制
// issuer、唯一 aud=resource、header typ=at+jwt、非空 scope 及各自的主体形状。
// opts 透传给 NewResourceVerifier（如 WithResourceRequiredScopes / WithResourceLeeway /
// WithResourceAlgorithms / WithAcceptedTokenProfiles）。
//
// 该入口不会放宽通用 NewVerifierFromJWKS 的默认 legacy 策略；需要自建 KeySource
// （例如 WithJWKSFallback / 自定义 HTTP client）时，可先用 rp.NewKeys 构造 keys，
// 再调用 rp.NewResourceVerifier。
//
// jwksURL / issuer / resource 为空时在发起网络请求前即失败（ErrVerifierConfig）；
// WithAcceptedTokenProfiles 的合法集合校验同样在发起网络请求前完成（ErrVerifierConfig）。
// NewKeys 预取失败返回错误（fail-fast，避免"起来了但全部 401"）。
// 返回的 *Keys 需在进程退出时 Close()（或随校验器一同存活至进程结束）。
func NewResourceVerifierFromJWKS(ctx context.Context, jwksURL, issuer, resource string, opts ...ResourceVerifierOption) (*ResourceVerifier, *Keys, error) {
	if strings.TrimSpace(jwksURL) == "" {
		return nil, nil, fmt.Errorf("%w: new resource verifier requires jwksURL", ErrVerifierConfig)
	}
	if err := validateResourceVerifierArgs(issuer, resource); err != nil {
		return nil, nil, err
	}
	if _, _, err := buildResourceVerifierConfig(opts); err != nil {
		return nil, nil, err
	}
	keys, err := NewKeys(ctx, jwksURL)
	if err != nil {
		return nil, nil, err
	}
	verifier, err := NewResourceVerifier(keys, issuer, resource, opts...)
	if err != nil {
		keys.Close()
		return nil, nil, err
	}
	return verifier, keys, nil
}
