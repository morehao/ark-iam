package rp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/morehao/ark-iam/contract"
)

// ResourceVerifier 是 MCP 资源服务器（业务侧）显式使用的令牌校验入口。
//
// 与通用 Verifier 的默认 legacy 策略不同，它按「显式接受 profile 集合」工作：
// 缺省（未传 WithAcceptedTokenProfiles）只接受 token_profile=resource_delegated 的
// MCP 用户委托 access token；显式声明 WithAcceptedTokenProfiles(...) 后才接受对应
// 的 profile 集合（例如同时接受 resource_delegated + resource_client_credentials）。
// 每个被接受的资源 profile 都强制：
//   - JWT header typ=at+jwt（RFC 9068）；
//   - iss 精确等于构造时给定的 issuer（平台 issuer）；
//   - aud 唯一且精确等于构造时给定的 resource（规范 URI）；
//   - 非空 scope（MCP 资源侧不变量，Verify 的后置检查强制；generic Verifier 显式
//     接受 resource_client_credentials 时允许空 scope —— 设计 §1.1「只证明身份」语义）；
//   - 有效期（exp/nbf，含 DefaultLeeway）；
//   - 分 profile 的主体形状：resource_delegated 要求自然人 subject + tenant_id +
//     user_id（租户成员）；resource_client_credentials 要求 sub=sa:<id> + tenant_id +
//     client_id，且出现 person_id 即拒。
//
// 旧 OIDC access token / 旧服务账号 token 即使同 issuer、同 aud、同签名密钥也因
// token_profile 缺失（有效 profile=legacy）被拒绝；legacy 永远不在可接受集合内。
// 需要同时接受多种 profile 的通用场景请直接用 Verifier + WithTokenProfiles。
//
// 边界：本入口只回答"令牌是否可信、属于哪个租户成员、被授予哪些 scope"，不代替调用方
// 做业务授权（工具级权限、对象归属、租户内角色等）；WithResourceRequiredScopes 只做
// 资源级 scope 前置校验（缺失返回包裹 contract.ErrMissingScope 的错误，调用方映射为
// 403 insufficient_scope）。
type ResourceVerifier struct {
	verifier         *Verifier
	requiredScopes   []string
	acceptedProfiles []contract.TokenProfile
}

// *ResourceVerifier 实现 contract.Verifier，可注入按接口取验签器的中间件/适配层。
var _ contract.Verifier = (*ResourceVerifier)(nil)

// ResourceVerifierOption 配置 ResourceVerifier。
type ResourceVerifierOption func(*resourceVerifierConfig)

type resourceVerifierConfig struct {
	leeway         time.Duration
	algorithms     []string
	requiredScopes []string
	now            func() time.Time
	// acceptedProfiles 是显式声明的可接受 profile 集合。
	// acceptedProfilesSet=false 表示从未调用 WithAcceptedTokenProfiles（默认只接受
	// resource_delegated）；=true 表示调用了（空集合要 fail-closed，不得退回默认）。
	acceptedProfiles    []contract.TokenProfile
	acceptedProfilesSet bool
}

// WithResourceLeeway 设置时钟容差（exp/nbf）；默认 DefaultLeeway（30s）。
func WithResourceLeeway(d time.Duration) ResourceVerifierOption {
	return func(c *resourceVerifierConfig) {
		if d >= 0 {
			c.leeway = d
		}
	}
}

// WithResourceAlgorithms 设置允许的签名算法白名单；默认仅 RS256。
func WithResourceAlgorithms(algs ...string) ResourceVerifierOption {
	return func(c *resourceVerifierConfig) {
		if len(algs) > 0 {
			c.algorithms = append([]string(nil), algs...)
		}
	}
}

// WithResourceRequiredScopes 设置访问该 MCP 资源必须同时具备的 scope。
// 缺失时 Verify 返回包裹 contract.ErrMissingScope 的错误（授权判定，调用方按 403
// insufficient_scope 映射；不是 401）。
func WithResourceRequiredScopes(scopes ...string) ResourceVerifierOption {
	return func(c *resourceVerifierConfig) {
		for _, scope := range scopes {
			if s := strings.TrimSpace(scope); s != "" {
				c.requiredScopes = append(c.requiredScopes, s)
			}
		}
	}
}

func withResourceNow(f func() time.Time) ResourceVerifierOption {
	return func(c *resourceVerifierConfig) {
		if f != nil {
			c.now = f
		}
	}
}

// WithAcceptedTokenProfiles 显式声明本 MCP 资源可接受的 token profile 集合（逐资源
// opt-in）。不传本选项 ⇒ 只接受 resource_delegated（现状不变）；显式传入空集合 ⇒
// ErrVerifierConfig（fail-closed，不退默认）。
//
// 合法取值只有资源 profile（IsResourceProfile）：resource_delegated 与
// resource_client_credentials。传入 legacy、空字符串或任何未知值 ⇒
// NewResourceVerifier 返回 ErrVerifierConfig（fail-closed）——空集合/legacy/未知值
// 永远不能「退回默认 delegated」，也不会把 legacy 混入可接受面。
//
// 例：只接用户委托的资源不传本选项；要同时接用户委托 + 服务账号 client_credentials
// 的资源显式传 WithAcceptedTokenProfiles(TokenProfileResourceDelegated,
// TokenProfileResourceClientCredentials)。
func WithAcceptedTokenProfiles(profiles ...contract.TokenProfile) ResourceVerifierOption {
	return func(c *resourceVerifierConfig) {
		c.acceptedProfiles = append([]contract.TokenProfile(nil), profiles...)
		c.acceptedProfilesSet = true
	}
}

// NewResourceVerifier 构造 MCP 资源侧校验器。issuer 与 resource 必填（分别对应令牌
// 的 iss 与唯一 aud），缺失或未注入 KeySource 时返回 ErrVerifierConfig（fail-closed，
// 避免"起来了却漏掉 iss/aud 收紧"）。
func NewResourceVerifier(ks KeySource, issuer, resource string, opts ...ResourceVerifierOption) (*ResourceVerifier, error) {
	if ks == nil {
		return nil, fmt.Errorf("%w: resource verifier requires a key source", ErrVerifierConfig)
	}
	if err := validateResourceVerifierArgs(issuer, resource); err != nil {
		return nil, err
	}
	cfg, acceptedProfiles, err := buildResourceVerifierConfig(opts)
	if err != nil {
		return nil, err
	}
	inner := NewVerifier(ks,
		WithKeySource(ks),
		WithIssuer(issuer),
		WithAudiences(resource),
		WithTokenProfiles(acceptedProfiles...),
		WithLeeway(cfg.leeway),
		WithAlgorithms(cfg.algorithms...),
		withVerifierNow(cfg.now),
	)
	return &ResourceVerifier{
		verifier:         inner,
		requiredScopes:   cfg.requiredScopes,
		acceptedProfiles: acceptedProfiles,
	}, nil
}

// buildResourceVerifierConfig 应用 ResourceVerifierOption 并校验可接受 profile 集合。
// NewResourceVerifier 与 NewResourceVerifierFromJWKS 共用（后者在发起 JWKS 网络请求前
// 调用本函数做 fail-fast 校验，避免坏配置先拉密钥再报错）。
func buildResourceVerifierConfig(opts []ResourceVerifierOption) (*resourceVerifierConfig, []contract.TokenProfile, error) {
	cfg := &resourceVerifierConfig{
		leeway:     DefaultLeeway,
		algorithms: []string{jwt.SigningMethodRS256.Alg()},
		now:        time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}
	acceptedProfiles, err := resolveAcceptedTokenProfiles(cfg.acceptedProfiles, cfg.acceptedProfilesSet)
	if err != nil {
		return nil, nil, err
	}
	return cfg, acceptedProfiles, nil
}

// resolveAcceptedTokenProfiles 归一化并校验 ResourceVerifier 的可接受 profile 集合。
//
//   - 未传本选项（declared=false）⇒ 默认只接受 resource_delegated（现状不变）；
//   - 显式传空集合 ⇒ ErrVerifierConfig（fail-closed，不得「退回默认 delegated」）；
//   - 只允许资源 profile（resource_delegated / resource_client_credentials）；
//     legacy、空字符串或任何未知值 ⇒ ErrVerifierConfig（fail-closed）。
func resolveAcceptedTokenProfiles(declared []contract.TokenProfile, declaredSet bool) ([]contract.TokenProfile, error) {
	if !declaredSet {
		return []contract.TokenProfile{contract.TokenProfileResourceDelegated}, nil
	}
	if len(declared) == 0 {
		return nil, fmt.Errorf("%w: accepted token profile set is empty", ErrVerifierConfig)
	}
	out := make([]contract.TokenProfile, 0, len(declared))
	seen := make(map[contract.TokenProfile]struct{}, len(declared))
	for _, profile := range declared {
		if !profile.IsValid() {
			return nil, fmt.Errorf("%w: unsupported accepted token profile %q", ErrVerifierConfig, profile)
		}
		if !profile.IsResourceProfile() {
			return nil, fmt.Errorf("%w: accepted token profile %q is not a resource profile", ErrVerifierConfig, profile)
		}
		if _, dup := seen[profile]; dup {
			continue
		}
		seen[profile] = struct{}{}
		out = append(out, profile)
	}
	return out, nil
}

// validateResourceVerifierArgs 校验 MCP 资源入口的必填配置（issuer 与唯一资源 aud）。
// NewResourceVerifier 与 NewResourceVerifierFromJWKS 共用，确保两条入口的错误语义一致。
func validateResourceVerifierArgs(issuer, resource string) error {
	if strings.TrimSpace(issuer) == "" {
		return fmt.Errorf("%w: resource verifier requires an issuer", ErrVerifierConfig)
	}
	if strings.TrimSpace(resource) == "" {
		return fmt.Errorf("%w: resource verifier requires a resource audience", ErrVerifierConfig)
	}
	return nil
}

// Verify 校验 MCP 资源请求的 access token。
//
// 失败时除通用 sentinel 外，可能返回：
//   - contract.ErrTokenProfileMismatch：令牌的 token_profile 不在本校验器的可接受集合内
//     （默认只接受 resource_delegated）；
//   - contract.ErrUnknownTokenProfile：未知 token_profile；
//   - contract.ErrBadTokenType：typ 不是 at+jwt；
//   - contract.ErrBadAudience：aud 不唯一或不等于本资源；
//   - contract.ErrMissingClaim：缺少必需 claim（delegated：tenant_id/user_id/自然人 subject；
//     client_credentials：sub=sa:<id>/tenant_id/client_id），或新 profile 出现 person_id，
//     或 scope 为空（MCP 资源侧不变量：资源 profile 令牌必须非空 scope）；
//   - contract.ErrMissingScope：已配置的必配 scope 缺失（按授权失败 403 处理）。
func (rv *ResourceVerifier) Verify(ctx context.Context, rawToken string) (*Identity, error) {
	if rv == nil || rv.verifier == nil {
		return nil, fmt.Errorf("%w: resource verifier is not initialized", ErrVerifierConfig)
	}
	identity, err := rv.verifier.Verify(ctx, rawToken)
	if err != nil {
		return nil, err
	}
	if !rv.acceptsProfile(identity.TokenProfile) {
		return nil, fmt.Errorf("%w: resource verifier does not accept token profile %q", contract.ErrTokenProfileMismatch, identity.TokenProfile)
	}
	// MCP 资源侧不变量（设计 §1.3）：资源 profile 令牌的 scope 必须非空。该检查不在
	// checkResourceProfileCommon 里做——generic Verifier 显式接受 resource_client_credentials
	// 时允许空 scope（设计 §1.1：空 scope 沿用普通 API 的「只证明身份」语义）。
	// 两种 accepted profile 在 ResourceVerifier 下都要求非空 scope。
	if len(identity.Scopes) == 0 {
		return nil, fmt.Errorf("%w: resource token requires non-empty %s", contract.ErrMissingClaim, contract.ClaimScope)
	}
	if len(rv.requiredScopes) > 0 {
		missing := make([]string, 0, len(rv.requiredScopes))
		for _, scope := range rv.requiredScopes {
			if !identity.HasScope(scope) {
				missing = append(missing, scope)
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("%w: %s", contract.ErrMissingScope, strings.Join(missing, " "))
		}
	}
	return identity, nil
}

// acceptsProfile 报告该 ResourceVerifier 的显式 accepted 集合是否包含 profile。
func (rv *ResourceVerifier) acceptsProfile(profile contract.TokenProfile) bool {
	for _, accepted := range rv.acceptedProfiles {
		if accepted == profile {
			return true
		}
	}
	return false
}
