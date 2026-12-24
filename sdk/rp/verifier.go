package rp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/morehao/ark-iam/contract"
)

// Identity 是校验通过的令牌身份（框架无关）。
//
// 类型已下沉至 contract.Identity（pkg 只依赖 contract，斩断 pkg → sdk 依赖边）；
// 此处用类型别名保持 rp.Identity 与 contract.Identity 完全同一类型（可互相赋值、跨包传递）。
//
// 字段口径见 contract.Identity 注释。
type Identity = contract.Identity

// 身份读写上下文与 contract 共用同一私有键，避免出现两份互不兼容的 context key
// （二者必须指向同一份，否则写入/读取会静默失配）。
var (
	// WithIdentity 把已验证身份放入 context（消费者侧中间件使用）。
	WithIdentity = contract.WithIdentity
	// IdentityFrom 从 context 取回已验证身份；未注入时返回 nil。
	IdentityFrom = contract.IdentityFrom
)

// verifierConfig 是 Verifier 的可选配置。
type verifierConfig struct {
	issuer    string
	audiences []string
	// requireAudience 显式要求 aud 必须命中；未配置 issuer/aud 时默认关闭以保持兼容。
	requireAudience bool
	// expectedProfiles 是本校验器接受的 token profile 集合。
	// 默认仅 legacy：未显式指定 profile 的既有调用不会接受新 resource_delegated 令牌。
	expectedProfiles []contract.TokenProfile
	leeway           time.Duration
	algorithms       []string
	keySource        KeySource
	now              func() time.Time
}

// VerifierOption 配置 Verifier。
type VerifierOption func(*verifierConfig)

// WithIssuer 设置期望的 OP issuer；设置后 iss 必须精确匹配。
func WithIssuer(issuer string) VerifierOption {
	return func(c *verifierConfig) { c.issuer = issuer }
}

// WithAudiences 设置本应用认可的 aud 集合；设置后 aud 必须包含其中之一。
func WithAudiences(audiences ...string) VerifierOption {
	return func(c *verifierConfig) {
		c.audiences = append(c.audiences, audiences...)
		c.requireAudience = len(c.audiences) > 0
	}
}

// WithTokenProfile 设置本校验器显式期望的 token profile（单值，覆盖默认的 legacy）。
//
// 默认（未调用本选项）只接受 legacy：没有 token_profile claim 或显式 legacy 的旧
// access token；一旦收到任何资源 profile 或未知 profile 即拒绝。
// 传入 contract.TokenProfileResourceDelegated 时只接受用户委托资源令牌，并强制
// header typ=at+jwt、唯一 aud、自然人 subject、非空 tenant_id/user_id（租户成员）与 scope；
// 传入 contract.TokenProfileResourceClientCredentials 时只接受服务账号 client_credentials
// 资源令牌，强制 typ=at+jwt、唯一 aud、sub=sa:<id>、tenant_id/client_id 非空、出现
// person_id 即拒（不要求 token_usage）。两种资源 profile 都要求已配置 WithIssuer 与
// WithAudiences，否则 fail-closed（ErrVerifierConfig）。
//
// 若要同时接受多种 profile，必须显式使用 WithTokenProfiles 写出完整集合。
func WithTokenProfile(profile contract.TokenProfile) VerifierOption {
	return func(c *verifierConfig) {
		c.expectedProfiles = []contract.TokenProfile{profile}
	}
}

// WithTokenProfiles 显式设置可接受的 token profile 集合（例如同时接受 legacy 与
// resource_delegated / resource_client_credentials）。不传参数表示不接受任何令牌
// （fail-closed）。
// 默认策略仍是仅 legacy；只有显式调用本选项才会放宽到多个 profile。
func WithTokenProfiles(profiles ...contract.TokenProfile) VerifierOption {
	return func(c *verifierConfig) {
		c.expectedProfiles = append([]contract.TokenProfile(nil), profiles...)
	}
}

// WithLeeway 设置时钟容差（exp/nbf）。
//
// 默认 DefaultLeeway = 30s：主流实现都有显式偏移（zitadel WithIssuedAtOffset、
// keycloak allowedClockSkew），本 SDK 不再依赖签发端回拨 iat 来"掩盖"校验端零容差。
func WithLeeway(d time.Duration) VerifierOption {
	return func(c *verifierConfig) {
		if d >= 0 {
			c.leeway = d
		}
	}
}

// WithAlgorithms 设置允许的签名算法（白名单，默认仅 RS256）。
// 走允许列表而非硬编码：将来加 ES256 不必发 SDK 版本。
func WithAlgorithms(algs ...string) VerifierOption {
	return func(c *verifierConfig) {
		if len(algs) > 0 {
			c.algorithms = append([]string(nil), algs...)
		}
	}
}

// WithKeySource 注入密钥来源。
func WithKeySource(ks KeySource) VerifierOption {
	return func(c *verifierConfig) { c.keySource = ks }
}

func withVerifierNow(f func() time.Time) VerifierOption {
	return func(c *verifierConfig) {
		if f != nil {
			c.now = f
		}
	}
}

// DefaultLeeway 是默认时钟容差（30s，覆盖验收标准 3 的 ±30s 用例）。
const DefaultLeeway = 30 * time.Second

// ErrVerifierConfig 表示 Verifier 的 profile 策略配置无效（例如期望未知 profile、
// 期望集合为空，或启用 resource_delegated 但缺少 issuer/audience 配置）。
// 该错误是校验器配置问题而非令牌问题；所有 Verify 调用按 fail-closed 拒绝。
var ErrVerifierConfig = errors.New("invalid verifier configuration")

// forbiddenHeaderKeys 是必须拒绝的 JOSE 头：它们让令牌自带密钥分发信息，
// 是 SSRF 与密钥替换的入口（tinyauth 就发 jku，属反例）。
var forbiddenHeaderKeys = []string{"jwk", "jku", "x5u"}

// Verifier 是框架无关的 access token 校验器。
type Verifier struct {
	cfg     *verifierConfig
	keyFunc jwt.Keyfunc

	// ctxMu/ctx 保存本次 Verify 的调用上下文，供 jwt.Keyfunc（不接收 context）
	// 在触发未知 kid 刷新时沿用请求的取消与超时。Keyfunc 与 ParseWithClaims 同步执行，
	// 加锁只是为了让 race detector 满意（Verify 可被并发调用）。
	ctxMu sync.Mutex
	ctx   context.Context
}

// *Verifier 实现 contract.Verifier（pkg 中间件依赖的验签接口，用于注入解环）。
var _ contract.Verifier = (*Verifier)(nil)

// NewVerifier 构造校验器。必须注入 KeySource，否则所有校验都返回
// contract.ErrKeySourceUnavailable（fail-closed）。
func NewVerifier(ks KeySource, opts ...VerifierOption) *Verifier {
	cfg := &verifierConfig{
		leeway:           DefaultLeeway,
		algorithms:       []string{jwt.SigningMethodRS256.Alg()},
		expectedProfiles: []contract.TokenProfile{contract.TokenProfileLegacy},
		keySource:        ks,
		now:              time.Now,
	}
	for _, opt := range opts {
		opt(cfg)
	}
	v := &Verifier{cfg: cfg}
	v.keyFunc = v.resolveKey
	return v
}

// Verify 校验原始令牌串并返回身份。
//
// ⚠️ Verify 只做身份与令牌完整性校验（认证），**不是授权**：它只回答"令牌是否可信、主体是谁"。
// 每个 RP 必须按自己的资源要求显式调用 Identity.HasScope / HasGroup / RequireScopeAndGroup
// 做授权判定（目录 API 的 RequireDirectoryRead 是例子）；不得把 Verify 成功等同于可访问。
//
// 失败时返回的错误可用 errors.Is 与 contract 的 sentinel 错误比较
// （ErrExpired/ErrBadSignature/ErrBadIssuer/ErrBadAudience/ErrUnknownKid/
// ErrUnsupportedAlg/ErrMalformedToken/ErrMissingClaim/ErrUnauthorizedHeader/
// ErrTokenProfileMismatch/ErrUnknownTokenProfile/ErrBadTokenType）；
// profile 策略配置不完整时返回 ErrVerifierConfig（fail-closed）。
func (v *Verifier) Verify(ctx context.Context, rawToken string) (*Identity, error) {
	if v == nil || v.cfg == nil || v.cfg.keySource == nil {
		return nil, contract.ErrKeySourceUnavailable
	}
	if strings.TrimSpace(rawToken) == "" {
		return nil, contract.ErrMalformedToken
	}
	expectedProfiles, err := v.expectedTokenProfiles()
	if err != nil {
		return nil, err
	}
	v.setVerifyContext(ctx)
	defer v.clearVerifyContext()
	claims := &contract.TokenClaims{}
	parserOpts := []jwt.ParserOption{
		jwt.WithValidMethods(v.cfg.algorithms),
		jwt.WithLeeway(v.cfg.leeway),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(v.cfg.now),
	}
	if v.cfg.issuer != "" {
		parserOpts = append(parserOpts, jwt.WithIssuer(v.cfg.issuer))
	}
	if len(v.cfg.audiences) > 0 {
		parserOpts = append(parserOpts, jwt.WithAudience(v.cfg.audiences...))
	}
	token, err := jwt.ParseWithClaims(rawToken, claims, v.keyFunc, parserOpts...)
	if err != nil {
		return nil, classifyJWTError(err)
	}
	if !token.Valid {
		return nil, contract.ErrBadSignature
	}
	if err := checkForbiddenHeaders(token); err != nil {
		return nil, err
	}
	if err := checkTokenProfile(token, claims, expectedProfiles); err != nil {
		return nil, err
	}
	return v.identityFromClaims(claims)
}

// expectedTokenProfiles 计算并校验期望 profile 策略。
//
// 旧调用（未配置 profile 选项）仍走默认 legacy，不要求 issuer/aud 配置，保持向后兼容；
// 一旦期望集合包含任一资源 profile（resource_delegated 或 resource_client_credentials），
// 就必须配置 issuer 与 aud（否则 fail-closed），
// 避免"显式开了资源 profile 却漏掉 iss/aud 收紧"。
func (v *Verifier) expectedTokenProfiles() (map[contract.TokenProfile]struct{}, error) {
	set := make(map[contract.TokenProfile]struct{}, len(v.cfg.expectedProfiles))
	for _, profile := range v.cfg.expectedProfiles {
		if !profile.IsValid() {
			return nil, fmt.Errorf("%w: unsupported expected token profile %q", ErrVerifierConfig, profile)
		}
		set[profile] = struct{}{}
	}
	if len(set) == 0 {
		return nil, fmt.Errorf("%w: no expected token profile", ErrVerifierConfig)
	}
	for profile := range set {
		if profile.IsResourceProfile() {
			if strings.TrimSpace(v.cfg.issuer) == "" {
				return nil, fmt.Errorf("%w: %s profile requires WithIssuer", ErrVerifierConfig, profile)
			}
			if len(v.cfg.audiences) == 0 {
				return nil, fmt.Errorf("%w: %s profile requires WithAudiences", ErrVerifierConfig, profile)
			}
		}
	}
	return set, nil
}

// checkTokenProfile 实现显式期望 profile 策略：未知 profile 一律拒绝；实际 profile
// 不在期望集合内拒绝；资源 profile 令牌额外校验 typ 与资源侧必需 claim。
func checkTokenProfile(token *jwt.Token, claims *contract.TokenClaims, expected map[contract.TokenProfile]struct{}) error {
	actual := claims.EffectiveTokenProfile()
	if !actual.IsValid() {
		return fmt.Errorf("%w: %q", contract.ErrUnknownTokenProfile, actual)
	}
	if _, ok := expected[actual]; !ok {
		return fmt.Errorf("%w: token profile %q is not accepted by this verifier", contract.ErrTokenProfileMismatch, actual)
	}
	switch actual {
	case contract.TokenProfileResourceDelegated:
		return checkResourceDelegatedToken(token, claims)
	case contract.TokenProfileResourceClientCredentials:
		return checkResourceClientCredentialsToken(token, claims)
	}
	return nil
}

// checkResourceProfileCommon 校验两种资源 profile 共用的不变量：
//   - JWT header typ 必须是 at+jwt（或 RFC 9068 允许的 application/at+jwt）；
//   - aud 必须恰好一个（唯一资源受众），期望值由 jwt.WithAudience 负责匹配。
//
// 「scope 非空」不是两种资源 profile 的通用不变量（设计 §1.1：空 scope 沿用普通 API
// 的「只证明身份」语义；§1.3 的「非空 scope」是 MCP 资源侧 ResourceVerifier 的
// 不变量）→ 该检查在 ResourceVerifier.Verify 的后置检查里做，不在本函数里做。
//
// profile 名只用于错误文案（fail-closed 仍以 sentinel 为准）。
func checkResourceProfileCommon(token *jwt.Token, claims *contract.TokenClaims, profile contract.TokenProfile) error {
	typ, _ := token.Header[contract.HeaderTyp].(string)
	if !isAccessTokenTyp(typ) {
		return fmt.Errorf("%w: %s token requires typ=%s, got %q", contract.ErrBadTokenType, profile, contract.AccessTokenTyp, typ)
	}
	if len(claims.Audience) != 1 {
		return fmt.Errorf("%w: %s token must have exactly one audience, got %d", contract.ErrBadAudience, profile, len(claims.Audience))
	}
	return nil
}

// checkResourceDelegatedToken 校验 resource_delegated 令牌的 profile 不变量：
//   - 共用不变量（typ=at+jwt、唯一 aud，见 checkResourceProfileCommon）；
//   - 必须是自然人委托令牌（拒绝机器 profile 的主体形状）；
//   - tenant_id、user_id（租户成员）、自然人 subject 必须非空。
//
// 「scope 非空」由 ResourceVerifier.Verify 的后置检查统一强制（两种资源 profile 都要）。
func checkResourceDelegatedToken(token *jwt.Token, claims *contract.TokenClaims) error {
	if err := checkResourceProfileCommon(token, claims, contract.TokenProfileResourceDelegated); err != nil {
		return err
	}
	if claims.TokenUsage == contract.TokenUsageMachine {
		return fmt.Errorf("%w: machine token cannot carry resource_delegated profile", contract.ErrTokenProfileMismatch)
	}
	if !claims.HasPerson() || claims.PersonID() == "" {
		return fmt.Errorf("%w: resource_delegated token requires person subject", contract.ErrMissingClaim)
	}
	if strings.TrimSpace(claims.TenantID) == "" {
		return fmt.Errorf("%w: resource_delegated token requires non-empty %s", contract.ErrMissingClaim, contract.ClaimTenantID)
	}
	if strings.TrimSpace(claims.UserID) == "" {
		return fmt.Errorf("%w: resource_delegated token requires non-empty %s (tenant member)", contract.ErrMissingClaim, contract.ClaimUserID)
	}
	return nil
}

// checkResourceClientCredentialsToken 校验 resource_client_credentials 令牌的
// profile 不变量（服务账号经 client_credentials 签发的资源 access token）：
//   - 共用不变量（typ=at+jwt、唯一 aud，见 checkResourceProfileCommon）；
//   - sub 必须是 sa:<iam_user.id> 且可解析（ParseServiceAccountSubject 非空）；
//   - tenant_id、client_id 必须非空；
//   - 出现 person_id 即拒（机器没有自然人主体）；
//   - 不要求 token_usage（新契约不写该 claim）。
//
// 「scope 非空」由 ResourceVerifier.Verify 的后置检查统一强制（两种资源 profile 都要）；
// generic Verifier 显式接受该 profile 时允许空 scope（只证明身份，设计 §1.1 普通 API 语义）。
func checkResourceClientCredentialsToken(token *jwt.Token, claims *contract.TokenClaims) error {
	if err := checkResourceProfileCommon(token, claims, contract.TokenProfileResourceClientCredentials); err != nil {
		return err
	}
	if claims.PersonIDClaim != "" {
		return fmt.Errorf("%w: resource_client_credentials token must not carry %s", contract.ErrTokenProfileMismatch, contract.ClaimPersonID)
	}
	if strings.HasPrefix(claims.Subject, contract.PersonSubjectPrefix) {
		return fmt.Errorf("%w: resource_client_credentials token requires %s<id> subject, got person subject", contract.ErrMissingClaim, contract.ServiceAccountSubjectPrefix)
	}
	if _, ok := contract.ParseServiceAccountSubject(claims.Subject); !ok {
		return fmt.Errorf("%w: resource_client_credentials token requires sub=%s<id>", contract.ErrMissingClaim, contract.ServiceAccountSubjectPrefix)
	}
	if strings.TrimSpace(claims.TenantID) == "" {
		return fmt.Errorf("%w: resource_client_credentials token requires non-empty %s", contract.ErrMissingClaim, contract.ClaimTenantID)
	}
	if strings.TrimSpace(claims.ClientID) == "" {
		return fmt.Errorf("%w: resource_client_credentials token requires non-empty %s", contract.ErrMissingClaim, contract.ClaimClientID)
	}
	return nil
}

// isAccessTokenTyp 按 RFC 9068 §4 判定 access token typ：at+jwt 或 application/at+jwt
// （媒体类型大小写不敏感）。其它值（包括旧 ID Token / access token 的 JWT）一律拒绝。
func isAccessTokenTyp(typ string) bool {
	return strings.EqualFold(typ, contract.AccessTokenTyp) || strings.EqualFold(typ, contract.AccessTokenTypMediaType)
}

// verifyHeader 在验签之前检查保护头策略：kid 必填 + 禁止 jwk/jku/x5u。
//
// 头检查与签名算法校验都在 keyFunc 内完成，因为 jwt/v5 只在取键回调里
// 暴露 token.Header。
func checkForbiddenHeaders(token *jwt.Token) error {
	if token == nil {
		return contract.ErrMalformedToken
	}
	for _, key := range forbiddenHeaderKeys {
		if _, ok := token.Header[key]; ok {
			return fmt.Errorf("%w: %s", contract.ErrUnauthorizedHeader, key)
		}
	}
	return nil
}

// resolveKey 是 jwt.Keyfunc：做头部策略检查 + 按 kid 取公钥。
func (v *Verifier) resolveKey(token *jwt.Token) (any, error) {
	if err := checkForbiddenHeaders(token); err != nil {
		return nil, err
	}
	kid, _ := token.Header["kid"].(string)
	if strings.TrimSpace(kid) == "" {
		return nil, contract.ErrMissingKid
	}
	key, err := v.cfg.keySource.PublicKey(v.verifyContext(), kid)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, fmt.Errorf("%w: %s", contract.ErrUnknownKid, kid)
	}
	return key, nil
}

// setVerifyContext / verifyContext / clearVerifyContext 在 Keyfunc 与 Verify 之间
// 传递请求上下文（jwt/v5 的 Keyfunc 签名不接收 context）。
func (v *Verifier) setVerifyContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	v.ctxMu.Lock()
	v.ctx = ctx
	v.ctxMu.Unlock()
}

func (v *Verifier) verifyContext() context.Context {
	v.ctxMu.Lock()
	defer v.ctxMu.Unlock()
	if v.ctx == nil {
		return context.Background()
	}
	return v.ctx
}

func (v *Verifier) clearVerifyContext() {
	v.ctxMu.Lock()
	v.ctx = nil
	v.ctxMu.Unlock()
}

// identityFromClaims 由 claims 构建身份，并做人/机器令牌的必需 claim 校验。
func (v *Verifier) identityFromClaims(claims *contract.TokenClaims) (*Identity, error) {
	// 既非 person 也非 machine 的 token（如仅有 client_id 的令牌）拒绝。
	if !claims.HasPerson() && !claims.IsMachine() {
		return nil, fmt.Errorf("%w: neither person nor machine token", contract.ErrMissingClaim)
	}
	// tenant_id **不是**令牌有效性条件，而是「租户作用域」这一上下文条件：
	// 签发侧在 person→租户映射不唯一时本就不写该 claim，若在这里拒绝，
	// 需要租户的接口只能拿到 401（无法区分"令牌坏"与"缺上下文"）。
	// 因此按声明式语义处理：验签只回答"令牌是否可信、主体是谁"；
	// 需要租户的调用方（如目录 API）自行判定并返回 403。
	return &Identity{
		PersonID:     claims.PersonID(),
		TenantID:     claims.TenantID,
		UserID:       claims.UserID,
		ClientID:     claims.ClientID,
		IsMachine:    claims.IsMachine(),
		SessionID:    claims.SessionID,
		Scopes:       parseScopes(claims),
		Groups:       claims.Groups,
		TokenProfile: claims.EffectiveTokenProfile(),
	}, nil
}

// parseScopes 解析标准 scope 声明（RFC 6749 §3.3，空格分隔）。
// 缺失时返回 nil，调用方按"无 scope" fail-closed 判定。
func parseScopes(claims *contract.TokenClaims) []string {
	if claims == nil {
		return nil
	}
	if strings.TrimSpace(claims.Scope) == "" {
		return nil
	}
	fields := strings.Fields(claims.Scope)
	if len(fields) == 0 {
		return nil
	}
	return fields
}

// classifyJWTError 把 jwt/v5 的错误映射为契约 sentinel 错误，
// 让消费者用 errors.Is 分支而不是解析错误字符串。
func classifyJWTError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jwt.ErrTokenExpired):
		return contract.ErrExpired
	case errors.Is(err, jwt.ErrTokenNotValidYet):
		return contract.ErrNotYetValid
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return contract.ErrBadIssuer
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return contract.ErrBadAudience
	case errors.Is(err, jwt.ErrTokenMalformed):
		return contract.ErrMalformedToken
	case errors.Is(err, contract.ErrMissingKid),
		errors.Is(err, contract.ErrUnknownKid),
		errors.Is(err, contract.ErrUnauthorizedHeader),
		errors.Is(err, contract.ErrKeySourceUnavailable):
		return err
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		// 算法不在允许列表时 jwt/v5 也报 ErrTokenSignatureInvalid，这里按更精确的语义拆分：
		// keyfunc 成功返回说明 alg 已通过白名单，故仅剩签名不匹配。
		return contract.ErrBadSignature
	case errors.Is(err, jwt.ErrTokenRequiredClaimMissing):
		return fmt.Errorf("%w: %v", contract.ErrMissingClaim, err)
	case errors.Is(err, jwt.ErrTokenUnverifiable):
		return contract.ErrBadSignature
	default:
		return fmt.Errorf("%w: %v", contract.ErrMalformedToken, err)
	}
}
