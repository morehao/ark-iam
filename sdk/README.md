# ark-iam/sdk —— RP 侧 OIDC 能力 SDK

面向**外部应用（RP）**的 OIDC 接入 SDK，也是本仓内置应用（`auth`/`platformadmin`/`tenantadmin`，
以及其内部装配使用同一份 `rp` 实现）使用的同一份实现（dogfooding：内置应用能用的能力，外部应用同样可用）。

## 职责边界（对外发什么 / 不发什么）

| 层次 | 归属 | 职责 | 是否对外发布 |
|---|---|---|---|
| **验签引擎** `sdk/rp` | 本 SDK | 本地验签：JWT → `contract.Identity`；另含 M2M / introspect / revoke / userinfo / 登出 / 目录 | **是** |
| **gin 中间件 / 框架胶水** | **消费方自写** | 取 Bearer → `Verifier.Verify` → `rp.WithIdentity` 注入 → 401；约 20 行，见下文「Gin 接入」 | 否（不放进 `sdk`，保持框架无关） |
| **服务端装配** | ark-iam 内部 `pkg/appassembly` | DB/Redis/setting 初始化、域依赖闭合、路由编排 | **否**（原 `sdk/server` 内部化而来，不再对外） |

> 一句话：`sdk` **只对外发验签引擎 `rp`**；gin 中间件由消费方自写；
> 服务端装配（原 `sdk/server`）已内部化到 `pkg/appassembly`，不再是本 SDK 的对外能力。

- **框架无关**：只依赖 Go 标准库与 `github.com/golang-jwt/jwt/v5`（测试另加 `testify`）。
  没有 gin/gorm/redis/go-oidc/go-jose 依赖，由 `scripts/check-deps.sh` 强制校验（`make sdk-check-deps`）。
  框架绑定（gin 中间件等）由消费方自己写 20 行——见下文「Gin 接入」。
- **不共享 IAM 的数据库与 Redis**：验签全程本地完成（JWKS 预取 + 内存 kid 查表），
  业务请求路径上**绝不访问 OP**。
- **fail-closed**：任何无法建立密钥集/校验器的情况都必须落到 401，不允许静默放行。

```
contract/         # 独立 module（github.com/morehao/ark-iam/contract）：claim 契约（双端单一事实源）、
                  #   Identity、错误分类、back-channel logout 事件常量、KeySource/Verifier 接口、目录 DTO
sdk/
└── rp/           # RP 侧能力（实现 contract.Verifier / contract.KeySource），本模块唯一对外能力
    ├── keys.go       # KeySource：JWKS 预取 / kid 查表 / 限频刷新 / 磁盘兜底
    ├── verifier.go   # 本地验签 → Identity（person/machine、租户、scope、groups、profile 策略）
    ├── resource_verifier.go # MCP 资源显式入口（只收 resource_delegated）
    ├── verifier_jwks.go # NewVerifierFromJWKS / NewResourceVerifierFromJWKS 便捷入口
    ├── client_credentials.go  # M2M 令牌自动续期（距 exp 60s 换新）
    ├── introspect/   # RFC 7662 introspection 客户端
    ├── revoke/       # RFC 7009 撤销客户端
    ├── userinfo/     # userinfo 客户端（展示用途，勿放鉴权/审计关键路径）
    ├── logout/       # back-channel logout 接收端（jti 去重 + 会话撤销）
    └── directory/    # 只读目录客户端（TTL 缓存 / ETag 304 / 批量 / single-flight）
```

## 安装

本仓根级 `go.work` 已包含 `./sdk`（模块目录 `sdk/`，与模块名 `github.com/morehao/ark-iam/sdk` 对齐，可被外部 `go get`）。
外部应用按需引入：

```bash
go get github.com/morehao/ark-iam/sdk@v0.4.0
```

```
require github.com/morehao/ark-iam/sdk v0.4.0
```

样例见 [`../examples/rp-gin/`](../examples/rp-gin/)（独立模块，不用 replace）。

## 1. 本地验签（认证）与授权判定

```go
import (
    "github.com/morehao/ark-iam/sdk/rp"
    "github.com/morehao/ark-iam/contract"
)

// 传 issuer：SDK 用标准 discovery 解析 jwks_uri（也可直接给显式端点，如
// "https://iam.example.com/oidc/keys" 或 ".../jwks.json"，会原样使用）。
keys, err := rp.NewKeys(ctx, "https://iam.example.com/oidc")
if err != nil { /* 启动即失败，别把服务放起来 */ }
defer keys.Close()

verifier := rp.NewVerifier(keys,
    rp.WithIssuer("https://iam.example.com/oidc"),
    rp.WithAudiences("your-client-id"), // aud 收紧：拒绝其它 client 的令牌
)
// DefaultLeeway = 30s，DefaultAlgorithms = RS256，均按需覆盖。

identity, err := verifier.Verify(ctx, rawToken)
switch {
case err == nil:
case errors.Is(err, contract.ErrExpired):          // 401
case errors.Is(err, contract.ErrBadAudience):      // 401
case errors.Is(err, contract.ErrKeySourceUnavailable): // 503（密钥集不可用，别当成 401 掩盖）
default:                                            // 401
}

// ⚠️ Verify 只做身份与令牌完整性校验（认证），**不是授权**：Verify 成功只说明令牌可信、主体是谁。
// 每个 RP 必须按自己的资源要求显式做授权判定：
if !identity.HasScope("directory.read") { /* 403 */ }
if identity.IsMachine && !identity.HasGroup("operator") { /* 403 */ }
// 或组合门禁（返回 nil 才放行；错误可 errors.Is 比较 contract.ErrMissingScope / contract.ErrMissingGroup）：
if err := identity.RequireScopeAndGroup("directory.read", "operator"); err != nil { /* 403 */ }
```

`rp.Identity` 字段：

| 字段 | 含义 |
|---|---|
| `PersonID` | 自然人 ID（人令牌；`sub` 去掉 `person:` 前缀） |
| `UserID` | **机器主体/租户成员主键**，写审计操作者列的唯一口径 |
| `TenantID` | 租户作用域，**一律来自令牌**，不接受入参指定 |
| `ClientID` | 令牌的 `client_id` |
| `IsMachine` | 是否机器凭证（`token_usage=machine`） |
| `SessionID` | SSO 会话标识（`sid`），用于会话粒度登出 |
| `Scopes` | 标准 `scope` 声明（空格分隔），`HasScope("...")` |
| `Groups` | 服务账号在 `resource.app_id` 下的角色 code 去重集合（仅 app-bound 资源），`HasGroup("...")` |
| `TokenProfile` | 令牌 profile：旧令牌无 `token_profile` claim 时为 `legacy`；MCP 用户委托令牌为 `resource_delegated`（只能经显式资源入口校验） |

**`tenant_id` 不是令牌有效性条件**：签发侧在「自然人 → 租户映射不唯一」时不写该 claim，
因此验签会照常通过、`Identity.TenantID` 为空。需要租户的接口必须自行判定并返回 **403**，
不得依赖 `dbclient.ErrTenantScopeMissing` 冒成 500。

### 1.1 令牌 profile 策略（单 issuer：legacy vs `resource_delegated`）

平台 issuer 同时签发既有 OIDC / 服务账号 access token 与 MCP 用户委托 access token。
两类令牌可能同 `iss`、同 `aud`、同签名密钥，**不能只凭 `aud` 区分**；区分判据是私有
claim `token_profile`（常量见 `contract.ClaimTokenProfile`）：

| profile | 令牌形态 | 谁签发 |
|---|---|---|
| `legacy`（`contract.TokenProfileLegacy`） | 旧令牌没有 `token_profile` claim，或显式 `token_profile=legacy`；header `typ=JWT` | 既有 OIDC / 服务账号（`client_credentials`） |
| `resource_delegated`（`contract.TokenProfileResourceDelegated`） | 显式 `token_profile=resource_delegated`；header `typ=at+jwt`（RFC 9068）；`aud` 唯一为资源 URI | 新增 MCP 用户委托授权 |

**默认策略：只接受 legacy。** 未传 profile 选项的 `rp.NewVerifier`（以及内置 `pkg/middleware`
装配的 verifier）不会接受新资源令牌：即使同 issuer / 同 aud / 同签名密钥，看到
`resource_delegated` 或未知 `token_profile` 会分别返回 `contract.ErrTokenProfileMismatch` /
`contract.ErrUnknownTokenProfile`（均为 401）。旧令牌默认行为不变（`legacy` 仍按原规则验签）。
只有**没有** `token_profile` claim 的旧令牌才按 legacy 处理；显式空字符串 / `null` 或其它
未知值按 `ErrUnknownTokenProfile` fail-closed 拒绝，不会静默回退 legacy。

> 调用方审计（T9）：本仓内置装配（`apps/*/app.go` 的 `verifierBuilder`、经
> `pkg/appassembly` 注入的 `VerifierBuilder`、`examples/rp-gin` 示例）均未传 profile
> 选项，保持默认 legacy；既有 OIDC / 服务账号 / 目录 API 调用方无需改动。只有新增的
> MCP 资源服务器使用 `NewResourceVerifierFromJWKS` / `NewResourceVerifier`。

#### MCP 资源服务器：使用显式 `ResourceVerifier` 入口

MCP 资源（业务 MCP Server）不要复用默认 legacy 的 Verifier/内置 OIDC 中间件，而是用
独立入口只接受 `resource_delegated`。推荐一步到位的 `NewResourceVerifierFromJWKS`
（内部 `rp.NewKeys` 同步预取 JWKS → `rp.NewResourceVerifier`，options 透传）：

```go
resourceVerifier, keys, err := rp.NewResourceVerifierFromJWKS(
    ctx,
    "https://iam.example.com/oidc/keys",       // JWKS 端点；传 issuer 也行（走 discovery）
    "https://iam.example.com/oidc",           // 平台 issuer（精确匹配 iss）
    "https://mcp.example.com/orders",          // 本资源的规范 URI（唯一 aud）
    rp.WithResourceRequiredScopes("orders:read"), // 可选：资源级必配 scope
)
if err != nil { /* 启动即失败（配置缺失 / JWKS 预取失败），不要放行 */ }
defer keys.Close()

identity, err := resourceVerifier.Verify(ctx, rawToken)
switch {
case err == nil:
    // 令牌可信：TenantID / UserID（租户成员）/ PersonID / Scopes 可用于调用方自己的业务授权。
case errors.Is(err, contract.ErrMissingScope):
    // 403 insufficient_scope（缺 WithResourceRequiredScopes 指定的 scope）
case errors.Is(err, contract.ErrKeySourceUnavailable):
    // 503
default:
    // 401 invalid_token：ErrTokenProfileMismatch / ErrUnknownTokenProfile /
    // ErrBadTokenType / ErrBadAudience / ErrMissingClaim / ErrExpired / ...
}
```

> 需要自建 `KeySource`（自定义 HTTP client、`WithJWKSFallback` 落盘兜底、调整刷新间隔等）时，
> 先 `keys, err := rp.NewKeys(ctx, jwksURL, keysOpts...)`，再
> `rp.NewResourceVerifier(keys, issuer, resource, resourceOpts...)`；校验策略与
> `NewResourceVerifierFromJWKS` 完全相同。**通用入口 `rp.NewVerifierFromJWKS` / `rp.NewVerifier`
> 仍默认 legacy，不会接受 `resource_delegated` 令牌**；其 `opts` 支持 `WithTokenProfile` /
> `WithTokenProfiles` 显式选择 profile。

`NewResourceVerifier` 强制校验（缺任何一项即拒绝，旧服务账号 / 旧 access token 无法通过）：

- header `typ=at+jwt`（RFC 9068 允许的 `application/at+jwt` 也接受；`JWT` / 缺失 / 其它值
  返回 `contract.ErrBadTokenType`）；
- `iss` 精确等于构造时 issuer；`aud` **恰好一个**且等于构造时 resource URI；
- `token_profile=resource_delegated`（旧令牌无 claim → `ErrTokenProfileMismatch`）；
- 自然人的 `sub=person:<person_id>`（`person_id` claim 可选）、非空 `tenant_id`、非空
  `user_id`（租户成员 `iam_user.id`）、非空 `scope`（缺失返回 `contract.ErrMissingClaim`）；
- 有效期 `exp` / `nbf`（默认 `DefaultLeeway=30s`，可 `WithResourceLeeway` 覆盖）；
- 可选 `WithResourceRequiredScopes(...)` 的 scope 前置校验（`contract.ErrMissingScope`）。

调用方仍需自行做**业务授权**（工具级权限、对象归属、租户内角色等）；`ResourceVerifier`
只回答"令牌是否可信、属于哪个租户成员、被授予哪些 scope"。对单个工具要求的 scope 可直接
用 `identity.HasScope("...")` 判断。

#### 通用 Verifier 的显式 profile 选项

```go
// 只接受新资源令牌（同时必须配置 WithIssuer / WithAudiences，否则 fail-closed 返回 ErrVerifierConfig）
verifier := rp.NewVerifier(keys,
    rp.WithIssuer("https://iam.example.com/oidc"),
    rp.WithAudiences("https://mcp.example.com/orders"),
    rp.WithTokenProfile(contract.TokenProfileResourceDelegated),
)

// "两种都收"必须显式写出完整集合（默认绝不两种都收）
both := rp.NewVerifier(keys,
    rp.WithIssuer("https://iam.example.com/oidc"),
    rp.WithAudiences("legacy-client-id", "https://mcp.example.com/orders"),
    rp.WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceDelegated),
)
```

任何 profile 策略下，未知 `token_profile` 一律拒绝；`resource_delegated` 令牌无论是否与
legacy 一起被接受，都执行上述 typ / 唯一 aud / 成员 / scope 校验。
`WithTokenProfiles()` 空集合或包含未知 profile 的期望配置会返回 `rp.ErrVerifierConfig`
（fail-closed，不接受任何令牌），不会回退默认 legacy。

**已知未覆盖（V2 设计登记）**：旧 ID Token 同样没有 `token_profile` 且旧 issuer 使用
`typ=JWT`，与旧 access token 形态无法由默认 legacy 策略区分；`sdk/rp` 只处理 access
token，ID Token 应由 OIDC RP 的 ID Token 入口验证。旧资源侧必须配置精确 `aud`，且不得把
ID Token 送入 access-token 验签入口。彻底区分需另立旧令牌 `token_use` 迁移，本期不改变
旧令牌格式。

## 2. Gin 接入（消费方自写，约 20 行）

```go
func OIDCAuth(verifier *rp.Verifier) gin.HandlerFunc {
    return func(c *gin.Context) {
        raw := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
        if raw == "" { c.AbortWithStatusJSON(401, gin.H{"code": 401}); return }
        identity, err := verifier.Verify(c.Request.Context(), raw)
        if err != nil { c.AbortWithStatusJSON(401, gin.H{"code": 401}); return }
        c.Set("identity", identity)
        c.Next()
    }
}
```

完整可运行范本见 [`../examples/rp-gin/`](../examples/rp-gin/)（正式 RP 范本，含身份注入 + 业务映射示范）。

> MCP 资源服务器同样套用这个 20 行中间件骨架，只需把 `*rp.Verifier` 换成 `*rp.ResourceVerifier`
> （构造见 §1.1 的 `NewResourceVerifierFromJWKS`）：`contract.ErrMissingScope` 映射 403
> `insufficient_scope`，其余验签/profile 错误映射 401 `invalid_token`。

> ⚠️ `pkg/middleware/oidc_auth.go` 是 ark-iam **内置服务端专用**中间件（绑定本仓
> dao/identity/oidckit + gorm/redis，并把身份按本仓口径写入 gcontext），**不要**把它当 RP
> 中间件引入。外部 RP 请按上文自写 20 行中间件；「令牌身份 → 本地业务身份」的映射也由消费方自加。

## 3. 服务账号机器凭证（M2M）

服务账号是独立的 OAuth client（`client_id = sa_<iam_user.id>`）。用服务账号凭据走
`POST /oidc/oauth/token`（`grant_type=client_credentials`）：`resource` **必填**（已登记的
API 资源 audience，决定令牌 `aud`），`scope` 可选（必须在该 SA 已授 scope 子集内）。
令牌 TTL 900s 且无 refresh，`TokenClient` 距 exp 60s 自动换新。

client_secret 模式：

```go
tc, err := rp.NewTokenClient(rp.ClientCredentialsConfig{
    TokenURL:     "https://iam.example.com/oidc/oauth/token",
    ClientID:     "sa_<iam_user.id>",
    ClientSecret: "…",
    Resource:     "rpapi",                    // 必填；缺省在 NewTokenClient 构造时即报错
    Scopes:       []string{"directory.read"}, // 可选
}, nil)
```

private_key_jwt 断言模式（与 `ClientSecret` 二选一；构造时校验私钥与算法匹配）：

```go
tc, err := rp.NewTokenClient(rp.ClientCredentialsConfig{
    TokenURL:         "https://iam.example.com/oidc/oauth/token",
    ClientID:         "sa_<iam_user.id>",
    PrivateKeyPEM:    string(privateKeyPEM), // RSA → rp.SigningAlgorithmRS256；P-256 EC → SigningAlgorithmES256
    KeyID:            "<credential.id>",      // 凭据 ID，作为 client_assertion 的 JWT 头 kid
    SigningAlgorithm: rp.SigningAlgorithmRS256,
    Resource:         "rpapi",
}, nil)
// 断言模式发送 client_assertion_type + client_assertion + client_id，不发送 client_secret。

client, err := directory.New(directory.Config{
    BaseURL: "https://iam.example.com/v1/rp",
    Tokens:  tc, // 实现 rp.TokenProvider（Token(ctx) / Invalidate()）两方法接口；距 exp 60s 自动换新
})
```

> ⚠️ 每个 RP 必须显式校验自己需要的 `scope` / `groups`（`identity.HasScope`、`identity.HasGroup`、
> `identity.RequireScopeAndGroup`）；`Verify` 只做认证与令牌完整性校验，**不是授权**。
> 目录 API 的 `directory.read` 是例子。空 scope 的机器 token 只证明身份，不代表任何 API 能力。

外部主体换取（`POST /v1/auth/external/exchange`）：`rp.NewExchanger` 只收 `BaseURL` 与 `TokenProvider`，
直接注入上面的 `*rp.TokenClient`（配 `Resource: "iam_exchange"`、`Scopes: []string{"external:exchange"}`）。
`Exchange` 每次取 Bearer token，401 时 `Invalidate()` 后**只重试一次**，其它错误不重试、不降级、不自签。

## 4. 只读目录（推荐：后台展示取姓名/部门）

```go
member, err := client.Member(ctx, userID)
members, err := client.Members(ctx, []string{id1, id2}) // ≤100，批量
tree, err := client.DepartmentTree(ctx)
roles, err := client.Roles(ctx) // roles 上限 500，client.RolesTruncated() 查询是否截断
```

- 缓存：成员 60s / 部门树与角色 300s；ETag + `If-None-Match` → 304（省带宽，不省 DB 查询）。
- 降级：**仅**连接失败/超时/5xx 返回 stale（`StaleOnError`，上限 5 分钟）；
  **401/403/404 一律透传、绝不降级**——否则客户端被撤销或 scope 被收紧后会用旧缓存继续放行。
- 无缓存且目录不可用 → `directory.ErrUnavailable`。
- ⚠️ **绝不用 `Member.Status` 做放行/拒绝判定**：挂起与否由令牌侧决定，目录只服务展示。

### 4.1 目录在线搜索（POST /v1/rp/directory/*/search）

`client.SearchMembers` / `SearchDepartments` / `SearchRoles` / `SearchDepartmentMemberships` /
`SearchRoleAssignments` 返回具名分页结果（`{list, page}`）。它们走**只读 POST**（D5 例外），
**默认无缓存、无 stale、无自动重试**，不会读写旧成员缓存。需要新增的细粒度 scope（**带
`directory.` 前缀**，旧 `directory.read` 不自动升级）：

| scope | 适用 |
|---|---|
| `directory.members:search` | 成员枚举、组合查询（`SearchMembers` 始终需要） |
| `directory.contacts:lookup` | `email` 或 `phone` 叶子额外需要（两者共享） |
| `directory.departments:read` | 部门搜索、部门谓词与展开 |
| `directory.roles:read` | 角色搜索、角色谓词与展开（叠加服务端授权应用集合） |

```go
import mf "github.com/morehao/ark-iam/sdk/rp/directory/memberfilter"

res, err := client.SearchMembers(ctx, &directory.MemberSearchReq{
    Filter: mf.And(
        mf.PhoneEquals(phone),
        mf.StatusIs(directory.MemberStatusActive),
        mf.Department(directory.MemberDepartmentFilter{
            DepartmentIDs: []string{deptID},
            Scope:         directory.DepartmentScopeSubtree,
            RelationTypes: []directory.DepartmentRelationType{directory.DepartmentRelationPrimary},
        }),
    ),
    Expand: []directory.MemberExpand{directory.MemberExpandDepartments},
    Page:   directory.PageRequest{Limit: 20},
})
```

按联系方式定位的便捷方法（调用 `SearchMembers` 一次、`limit=2`）：

```go
m, err := client.MemberByPhone(ctx, phone) // 或 MemberByEmail(ctx, email)
// 0 条 → directory.ErrNotFound；1 条 → 摘要；≥2 条 → directory.ErrAmbiguous；
// 仅在 HTTP 成功后判断条数：403 或路由 404 绝不当作"成员不存在"。
```

错误分类（`errors.Is`）：`ErrInvalidFilter` / `ErrQueryTooComplex` / `ErrInvalidCursor` /
`ErrExpandLimit`（400 细分）、`ErrUnauthorized`(401)、`ErrForbidden`(403)、
`ErrTooManyRequests`（429，`errors.As` 取 `*RateLimitError.RetryAfter`）、
`ErrUnavailable`(503)、`ErrSearchUnsupported`（搜索端点未上线的路由 404）。
**目录搜索只服务展示，不用作鉴权判定**；业务长期引用 `userID`。

## 5. 单点登出（back-channel logout）

外部应用需实现 `POST <backChannelLogoutPath>`（URI 在客户端注册时声明）：

```go
receiver := logout.NewReceiver(
    logout.WithKeySource(keys),
    logout.WithIssuer("https://iam.example.com/oidc"),
    logout.WithClientID("your-client-id"),
    logout.WithSessionRevoker(func(ctx context.Context, claims *contract.LogoutTokenClaims) error {
        return revokeSessions(ctx, claims.SessionID) // 先撤销，成功了再记录 jti
    }),
)
http.Handle("/bc-logout", receiver) // 正确状态码：200/400/500
```

`receiver.Handle(ctx, tokenStr)` 是唯一实现，gin 壳只做参数搬运（见 `pkg/oidckit`）。

## 6. 验证与自检

```bash
make test-sdk          # cd contract && go test ./...（契约）+ cd sdk && go test ./...（RP 核心）
make sdk-check-deps    # 依赖白名单（拒绝 gorm/redis/gin/go-oidc/go-jose）
```

## 7. `/v1/auth/*` 不是 RP 契约

`/v1/auth/*` 是 OP 自身的业务 API（服务登录前端），**不是**给 RP 的正式契约。
长期能力请用 `/v1/rp/directory/*`（见 `docs/design/api-reference.md`）。
