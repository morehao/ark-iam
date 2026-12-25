// Package contract 是 ark-iam 与 RP（业务应用）之间 OIDC wire 契约的唯一事实源。
//
// 签发侧（OP，apps/auth/internal/core/oidcop）与校验侧（RP，sdk/rp）共享本包，
// 使 claim 改名/改类型在编译期暴露，而不是上线后大面积 401。
//
// 依赖纪律：本包只允许标准库 + github.com/golang-jwt/jwt/v5。
package contract

import (
	"encoding/json"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

// TokenUsage 是 token 用途（私有 claim token_usage 的取值）。
// 空值表示自然人 token（非机器凭证）。
type TokenUsage string

const (
	// TokenUsageMachine 标识服务账号签发的机器 token（client_credentials）。
	TokenUsageMachine TokenUsage = "machine"
)

// TokenProfile 是 access token 的签发 profile（私有 claim token_profile 的取值）。
//
// 单 issuer 下旧 OIDC / 服务账号令牌与新 MCP 用户委托令牌共用同一 issuer、同一把
// 签名密钥，甚至可能有相同 aud；仅凭 aud 不能区分两类令牌。旧令牌不携带
// token_profile（等价于 legacy），resource_delegated 令牌必须显式携带该 claim。
type TokenProfile string

const (
	// TokenProfileLegacy 是既有 OIDC / 服务账号 access token 的 profile。
	// 旧令牌没有 token_profile claim，按 legacy 处理（签发侧无需回填旧令牌格式）。
	TokenProfileLegacy TokenProfile = "legacy"
	// TokenProfileResourceDelegated 是 MCP 用户委托授权签发的资源 access token 的 profile。
	// 该 profile 的令牌必须使用 RFC 9068 JWT profile（header typ=at+jwt）并满足
	// tenant_id / user_id（租户成员）/ 自然人 subject / scope 等资源侧必需 claim。
	TokenProfileResourceDelegated TokenProfile = "resource_delegated"
	// TokenProfileResourceClientCredentials 是服务账号经 OAuth Client Credentials
	// （grant_type=client_credentials）签发的资源 access token 的 profile。
	// 该 profile 的令牌必须使用 RFC 9068 JWT profile（header typ=at+jwt），主体是
	// 服务账号（sub=sa:<iam_user.id>），带 tenant_id / client_id / scope；
	// 不写 token_usage、不写 person_id；不要求 token_usage。
	TokenProfileResourceClientCredentials TokenProfile = "resource_client_credentials"
)

// IsValid 报告 p 是否为契约已知的 profile。空值表示"未声明"（等价 legacy），
// 不由本方法判定；调用方应结合 EffectiveTokenProfile 使用。
func (p TokenProfile) IsValid() bool {
	return p == TokenProfileLegacy || p == TokenProfileResourceDelegated || p == TokenProfileResourceClientCredentials
}

// IsResourceProfile 报告 p 是否为「资源 access token」的 profile：
// resource_delegated 或 resource_client_credentials。两种资源 profile 共用
// typ=at+jwt / iss 精确 / aud 唯一 / scope 非空等资源侧不变量，但主体语义不同
// （自然人委托 vs 服务账号），验签入口必须以显式 profile 集合选定接受面；
// legacy（含没有 token_profile claim 的旧令牌）永远不是资源 profile。
func (p TokenProfile) IsResourceProfile() bool {
	return p == TokenProfileResourceDelegated || p == TokenProfileResourceClientCredentials
}

// claim 名常量：签发与校验两侧共用，禁止在任何一侧裸写字面量。
const (
	// ClaimTokenUsage 是 token 用途 claim 名。
	ClaimTokenUsage = "token_usage"
	// ClaimTokenProfile 是 token profile claim 名（取值见 TokenProfile）。
	// 旧令牌没有该 claim；resource_delegated 令牌必须显式携带。
	ClaimTokenProfile = "token_profile"
	// ClaimTenantID 是租户 claim 名。
	ClaimTenantID = "tenant_id"
	// ClaimUserID 是用户 claim 名（值为 user.id，审计主键）。
	ClaimUserID = "user_id"
	// ClaimClientID 是 client id claim 名。
	ClaimClientID = "client_id"
	// ClaimSessionID 是中心会话标识 claim 名（OIDC 标准的 sid）。
	ClaimSessionID = "sid"
	// ClaimScope 是标准 OAuth scope 声明名（空格分隔）。
	ClaimScope = "scope"
	// ClaimGroups 是服务账号角色组 claim 名：服务账号在 resource.app_id 下
	// 角色 code 的去重集合（仅 app-bound 资源出现）。
	ClaimGroups = "groups"
	// ClaimPersonID 是自然人标识 claim 名（扩展声明；access token 默认集的一部分）。
	ClaimPersonID = "person_id"
)

// JOSE 头与 RFC 9068 access token 的 typ 取值（不是 claim；位于 JWT header）。
const (
	// HeaderTyp 是 JOSE 头中的类型字段名。
	HeaderTyp = "typ"
	// AccessTokenTyp 是 RFC 9068 JWT access token 推荐的 typ 头取值。
	AccessTokenTyp = "at+jwt"
	// AccessTokenTypMediaType 是 RFC 9068 允许的带 media type 前缀的 typ 头取值。
	AccessTokenTypMediaType = "application/at+jwt"
)

// PersonSubjectPrefix 是 OIDC sub 中自然人标识的前缀（如 person:0198d5f6-xxxx）。
const PersonSubjectPrefix = "person:"

// BuildPersonSubject 把自然人 ID 组装为 OIDC sub（person:<id>）。
func BuildPersonSubject(personID string) string {
	return PersonSubjectPrefix + personID
}

// ParsePersonSubject 从 OIDC sub 解析自然人 ID；非 person 前缀或空 ID 返回 false。
func ParsePersonSubject(subject string) (string, bool) {
	if !strings.HasPrefix(subject, PersonSubjectPrefix) {
		return "", false
	}
	raw := strings.TrimPrefix(subject, PersonSubjectPrefix)
	if raw == "" {
		return "", false
	}
	return raw, true
}

// ServiceAccountSubjectPrefix 是 OIDC sub 中服务账号标识的前缀（如 sa:<iam_user.id>）。
const ServiceAccountSubjectPrefix = "sa:"

// BuildServiceAccountSubject 把服务账号 ID（iam_user.id）组装为 OIDC sub（sa:<id>）。
func BuildServiceAccountSubject(serviceAccountID string) string {
	return ServiceAccountSubjectPrefix + serviceAccountID
}

// ParseServiceAccountSubject 从 OIDC sub 解析服务账号 ID（iam_user.id）；
// 非 sa: 前缀或空 ID 返回 false。
func ParseServiceAccountSubject(subject string) (string, bool) {
	if !strings.HasPrefix(subject, ServiceAccountSubjectPrefix) {
		return "", false
	}
	raw := strings.TrimPrefix(subject, ServiceAccountSubjectPrefix)
	if raw == "" {
		return "", false
	}
	return raw, true
}

// TokenClaims 是 OIDC access token 私有 claim 的单一事实源。
//
// 签发侧通过 OIDCPrivateClaims 产出 zitadel op.Storage 所需的扁平 map，
// 消费侧通过 jwt.ParseWithClaims 直接反序列化为该结构，两端共享同一份定义，
// 避免 claim 名/类型在 map 字面量与类型断言之间漂移。
// 自 string-id 改造起，TenantID/UserID 均为字符串主键（UUID v7）。
type TokenClaims struct {
	jwt.RegisteredClaims
	TokenUsage TokenUsage `json:"token_usage,omitempty"`
	// TokenProfile 是 access token 的签发 profile（token_profile）。
	// 旧令牌不携带该 claim（为空），空值按 legacy 处理；resource_delegated 令牌必须显式携带。
	TokenProfile TokenProfile `json:"token_profile,omitempty"`
	// tokenProfileExplicit 记录 wire 上是否显式出现 token_profile（含空字符串），
	// 用于区分"旧令牌没有该 claim"（legacy）与"显式空值/非法值"（未知 profile，fail-closed）。
	tokenProfileExplicit bool
	TenantID             string `json:"tenant_id,omitempty"`
	// UserID 是 user.id（租户成员主键），审计口径与 IAM 自身
	// created_by/updated_by 一致。人令牌由签发侧按 (tenant_id, person_id) 填，
	// 机器令牌为机器账号（user）主键。
	UserID   string `json:"user_id,omitempty"`
	ClientID string `json:"client_id,omitempty"`
	// SessionID 是中心会话标识（OIDC sid）：用于按会话作废与 back-channel 登出匹配。
	SessionID string `json:"sid,omitempty"`
	// PersonIDClaim 是自然人标识的显式声明（与 sub 的 person: 前缀同源，便于下游直读）。
	// 方法 PersonID() 优先返回它，缺失时回退解析 sub。
	PersonIDClaim string `json:"person_id,omitempty"`
	// Scope 是标准 OAuth scope 声明（空格分隔，RFC 6749 §3.3）。
	// 目录 API 等 M2M 权限判定据此进行。
	Scope string `json:"scope,omitempty"`
	// Groups 是服务账号在 resource.app_id 下的角色 code 去重集合（字典序排序）。
	// 仅 app-bound 资源出现；空集合省略；custom role（code 为空）不输出。
	Groups []string `json:"groups,omitempty"`
}

// UnmarshalJSON 在默认字段解码的基础上记录 token_profile 是否显式出现在 wire 上。
//
// 旧令牌没有 token_profile claim（应归为 legacy）；但显式 `"token_profile":""` 或
// 未知值属于非法 profile，不能被当成"没有 claim"而放行（fail-closed）。
func (c *TokenClaims) UnmarshalJSON(data []byte) error {
	type tokenClaimsAlias TokenClaims
	aux := &struct {
		*tokenClaimsAlias
		TokenProfile json.RawMessage `json:"token_profile"`
	}{tokenClaimsAlias: (*tokenClaimsAlias)(c)}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	if len(aux.TokenProfile) == 0 {
		c.TokenProfile = ""
		c.tokenProfileExplicit = false
		return nil
	}
	var raw string
	if err := json.Unmarshal(aux.TokenProfile, &raw); err != nil {
		return err
	}
	c.TokenProfile = TokenProfile(raw)
	c.tokenProfileExplicit = true
	return nil
}

// OIDCPrivateClaims 把强类型编码为 op.Storage 需要的扁平 map（签发侧复用）。
func (c TokenClaims) OIDCPrivateClaims() map[string]any {
	m := make(map[string]any, 9)
	if c.TokenUsage != "" {
		m[ClaimTokenUsage] = c.TokenUsage
	}
	if c.TokenProfile != "" {
		m[ClaimTokenProfile] = c.TokenProfile
	}
	if c.TenantID != "" {
		m[ClaimTenantID] = c.TenantID
	}
	if c.UserID != "" {
		m[ClaimUserID] = c.UserID
	}
	if c.ClientID != "" {
		m[ClaimClientID] = c.ClientID
	}
	if c.SessionID != "" {
		m[ClaimSessionID] = c.SessionID
	}
	if c.PersonIDClaim != "" {
		m[ClaimPersonID] = c.PersonIDClaim
	}
	if c.Scope != "" {
		m[ClaimScope] = c.Scope
	}
	if len(c.Groups) > 0 {
		m[ClaimGroups] = c.Groups
	}
	return m
}

// PersonID 从 Subject（形如 person:<id>）解析自然人 ID；
// 若 token 显式携带 person_id 声明则以它为准。
// 非 person 前缀（如服务账号 sub=sa:<iam_user.id>）返回空字符串。
func (c *TokenClaims) PersonID() string {
	if c == nil {
		return ""
	}
	if c.PersonIDClaim != "" {
		return c.PersonIDClaim
	}
	pid, _ := ParsePersonSubject(c.Subject)
	return pid
}

// IsMachine 判断该 token 是否为机器身份签发（服务账号经 client_credentials）。
//
// 判据由已验证的 token_profile 推导：只有 token_profile=resource_client_credentials 的
// 令牌是机器凭证（token_usage 不再是判据；新 profile 的机器令牌不写 token_usage）。
// 旧 legacy 服务账号令牌（token_usage=machine）不是此契约下的机器身份——它归 legacy，
// 资源侧按 ErrTokenProfileMismatch 拒绝，不再进入任何 machine 判定。
func (c *TokenClaims) IsMachine() bool {
	return c != nil && c.EffectiveTokenProfile() == TokenProfileResourceClientCredentials
}

// EffectiveTokenProfile 返回令牌的有效 profile：没有 token_profile claim 的旧令牌
// 按 legacy 处理；显式 legacy 也归为 legacy；显式空字符串与其它值原样返回
// （IsValid() 为 false，由校验方按未知 profile 拒绝）。
func (c *TokenClaims) EffectiveTokenProfile() TokenProfile {
	if c == nil {
		return TokenProfileLegacy
	}
	if c.TokenProfile == "" && !c.tokenProfileExplicit {
		return TokenProfileLegacy
	}
	return c.TokenProfile
}

// HasPerson 判断是否有自然人 sub（区别于机器凭证）。
func (c *TokenClaims) HasPerson() bool {
	return c != nil && strings.HasPrefix(c.Subject, PersonSubjectPrefix)
}
