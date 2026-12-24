# sdk/rp —— 资源侧令牌验签与 token profile 契约

> 上游契约：`contract`（`TokenProfile` / `TokenClaims` / `Identity` / 错误 sentinel）。
> 完整 SDK 文档见 [`../README.md`](../README.md)；本文件只记录 `resource_client_credentials`
> profile 与 `ResourceVerifier` 的 accepted-profile 配置。

## token profile（`contract.TokenProfile`）

| profile | 字面量 | 主体 | 说明 |
|---|---|---|---|
| `TokenProfileLegacy` | `legacy` | 自然人（旧 OIDC） | 旧 access token 没有 `token_profile` claim，按 legacy 处理 |
| `TokenProfileResourceDelegated` | `resource_delegated` | 自然人（MCP 用户委托） | `typ=at+jwt`、`sub=person:<id>`、`person_id` 与 sub 一致、`tenant_id`、`user_id`（租户成员）、`scope` |
| `TokenProfileResourceClientCredentials` | `resource_client_credentials` | 服务账号（`client_credentials`） | `typ=at+jwt`、`sub=sa:<iam_user.id>`、`tenant_id`、`client_id`、`scope`；**不写** `token_usage`、**不写** `person_id` |

- `TokenProfile.IsValid()` 收上述三值；`TokenProfile.IsResourceProfile()` 仅对两种资源 profile
  （`resource_delegated` / `resource_client_credentials`）为 true（legacy 永远不是资源 profile）。
- `TokenClaims.EffectiveTokenProfile()` 空值语义不变：没有 `token_profile` claim 的旧令牌
  按 legacy；显式空字符串/未知值原样返回（`IsValid()==false`，由校验方 `ErrUnknownTokenProfile` 拒）。
- `TokenClaims.IsMachine()` / `Identity.IsMachine` 由**已验证的** `token_profile ==
  resource_client_credentials` 推导（`token_usage` 不再是判据；旧 `token_usage=machine`
  legacy 令牌不算 machine）。
- `contract.ErrTokenProfileMismatch`：令牌的 profile 不在本校验器接受集合内。
- `contract.ErrUnknownTokenProfile`：令牌携带契约未知的 `token_profile` 值（任何策略下都拒）。
- `contract.ErrBadTokenType`：资源 profile 要求 header `typ=at+jwt`（或 `application/at+jwt`）。

## `ResourceVerifier` 的 accepted profile 集合（逐资源 opt-in）

```go
// 缺省（不传 WithAcceptedTokenProfiles）⇒ 只接受 resource_delegated（现状不变）。
delegatedOnly, err := rp.NewResourceVerifier(keys, issuer, resource,
    rp.WithResourceRequiredScopes("orders:read"),
)

// 需要服务账号 client_credentials 访问的 MCP 资源才显式声明两个资源 profile：
both, err := rp.NewResourceVerifier(keys, issuer, resource,
    rp.WithResourceRequiredScopes("orders:read"),
    rp.WithAcceptedTokenProfiles(
        contract.TokenProfileResourceDelegated,
        contract.TokenProfileResourceClientCredentials,
    ),
)
```

`WithAcceptedTokenProfiles(profiles ...contract.TokenProfile) ResourceVerifierOption`：

- 不传 ⇒ 只接受 `resource_delegated`（现状不变）；
- 显式传空集合 / `legacy` / 空字符串 / 未知值 ⇒ `NewResourceVerifier` 返回
  `ErrVerifierConfig`（fail-closed，**不**退回默认 delegated，也**不**把 legacy 混入）；
- 合法取值只有 `IsResourceProfile()` 的两个资源 profile。

两种资源 profile 共用同一套 `ResourceVerifier` 不变量（`typ=at+jwt`、`iss` 精确、`aud`
唯一且精确等于 resource、`scope` 非空、`exp/nbf` 含 leeway），分 profile 的主体形状：

- `resource_delegated`：`sub=person:<id>`（`person_id` 与 sub 一致）、`tenant_id`、`user_id`（租户成员）；
- `resource_client_credentials`：`sub=sa:<iam_user.id>`（`ParseServiceAccountSubject` 可解析）、
  `tenant_id`、`client_id` 非空；**出现 `person_id` 即拒**；不要求 `token_usage`。

> 「非空 scope」是 **`ResourceVerifier`（MCP 资源侧）** 的不变量（在 `ResourceVerifier.Verify`
> 的后置检查里强制，空 scope → `contract.ErrMissingClaim`）—— 设计 §1.3。**generic `Verifier`**
> 显式接受资源 profile 时允许空 scope（设计 §1.1：空 scope 沿用普通 API 的「只证明身份」语义，
> 例如服务账号普通 API 路径）。

`ResourceVerifier` 的 `Verify` 之后仍只代表「认证」；授权由 `WithResourceRequiredScopes`
（缺 → `contract.ErrMissingScope`，调用方映射 403 `insufficient_scope`）与调用方自行
`identity.HasScope` / `HasGroup` 判定。

## 通用 `Verifier` 的默认策略

`sdk/rp.Verifier`（`NewVerifier` / `NewVerifierFromJWKS`）**默认仍 legacy、不自动接受新
profile**。需要接受服务账号新 profile 的普通 API 调用方必须显式：

```go
rp.NewVerifier(keys,
    rp.WithIssuer(issuer),
    rp.WithAudiences(audiences...),
    rp.WithTokenProfiles(
        contract.TokenProfileLegacy,
        contract.TokenProfileResourceClientCredentials,
    ),
)
```

期望集合含任一资源 profile 时，必须配置 `WithIssuer` + `WithAudiences`，否则 `Verify`
返回 `ErrVerifierConfig`（fail-closed）。

## `ResourceVerifierFromJWKS` 的 fail-fast

`NewResourceVerifierFromJWKS(ctx, jwksURL, issuer, resource, opts...)` 在发起 JWKS 网络
请求前即校验 issuer/resource 与 accepted profile 集合（非法 ⇒ `ErrVerifierConfig`）。
