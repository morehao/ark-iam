# 签名密钥轮换运行手册（Signing Key Rotation Runbook）

适用范围：OP（`apps/auth`）的 ID token / access token / logout token 以及 MCP 资源 access token（`resource_delegated` profile）的签名密钥。
相关实现：`apps/auth/service/svcoidc/provider.go`、`pkg/config/config.go` 的 `OIDC.Keys`、`sdk/rp/keys.go`（RP 侧 key set 消费）、`sdk/rp/resource_verifier.go` / `verifier_jwks.go`（MCP 资源服务器取键与验签）、`apps/auth/router/oauth_profile_wiring.go`（资源 profile 复用 active key/kid）。

## 0. 结论速览

> **先分清两件事**：本文只讲**签名密钥**轮换（`oidc.keys`，影响"令牌能否被验签"）。
> 另有一条**刷新令牌**轮换（refresh token rotation，RFC 9706）——它由
> `oidcop.PersistentStore` 负责，与签名密钥无关：刷新成功后旧 refresh token 立即撤销，
> 但保留 **10 秒并发宽限窗口**，窗口内同一把旧 token 的重试幂等返回同一把新 token，
> 窗口外按复用攻击撤销整个 token 家族。它**不受**本文任何步骤影响。
>
> **MCP 资源 access token（`resource_delegated`）与旧 OIDC 共用同一 issuer 密钥环与同一
> `/oidc/keys`**：当前实现复用既有 OIDC 的 active 签名 key 与 `kid`，没有独立资源 key
> 配置项，也不存在 `/oauth-as/jwks`。资源服务器用 `sdk/rp.NewResourceVerifierFromJWKS`
> （或 `NewKeys` + `NewResourceVerifier`）从同一个 JWKS 取键，除签名外还强制
> `token_profile=resource_delegated`、`typ=at+jwt`、唯一资源 `aud` 等（见 §2）。

| 场景 | 操作 | 生效时延 | 存量 token |
|---|---|---|---|
| 例行轮换 | 加新 key（`active: false`）→ 等 RP 刷新 → 新 key 置 `active: true` → 观察后摘除旧 key | 到期即生效（分钟级） | 过渡期内继续可用 |
| 紧急轮换（key 泄露） | 直接移除泄露 key（或换新 key 并设为唯一 `active`） | **立即** | 泄露 key 签发的 token 立刻失效 |
| 回滚 | 把配置改回上一份并重启 | 立即 | 视是否已摘除旧 key 而定 |

## 1. 密钥模型（最小多 key）

`oidc.keys` 是签名密钥列表，每项 `SigningKeyConfig`：

```yaml
oidc:
  keys:
    # 过渡期旧 key：仍在 JWKS 里发布，但不再签发新 token
    - kid: "2026-09-a"
      privateKeyPath: "config/oidc-2026-09-a.pem"
    # 当前签发 key：有且仅有一个 active
    - kid: "2026-10-b"
      privateKeyPath: "config/oidc-2026-10-b.pem"
      active: true
```

规则（启动期校验，违反即启动失败，绝不"猜一个"）：

- **恰好一个 `active: true`**：0 个或多个都是配置错误。
- **`kid` 必须唯一**：重复直接拒绝。
- **`kid` 可省略**：省略时按公钥派生 `base64url(sha256(publicKey.N)[:16])`，可复现。
- **单 key 三元组仍可用**（无需改配置）：`signingKeyID` / `signingPrivateKeyPath` / `signingPrivateKeyPEM`
  等价于列表里只有一项且 `active: true`。**不要与 `keys` 同时配置**。
- **非 dev 环境没有可用密钥即启动失败**（fail-closed）；dev 允许生成临时密钥。

发布语义：

- `JWKS`（`{issuer}/keys`，即 discovery 文档声明的 `jwks_uri`）发布**全部** key（含过渡期旧 key），按 `kid` 升序。
- **只有 `active` key 签发新 token**。
- 每个 token 头部必须带 `kid`；RP 按 `kid` 在 key set 里取公钥。
  RP 侧拒绝 `jwk` / `jku` / `x5u` 头（防 SSRF 与密钥替换），算法白名单默认只有 `RS256`。
- **MCP 资源 profile 当前复用既有 active key/kid**（装配时 `ctr.Provider().SigningKey` 同时作为
  `oauthas.Config.SigningKey/SigningKeyID`）；资源 access token 与旧 OIDC 令牌在同一个
  `/oidc/keys` 发布、共用同一 key 集合。**没有独立的资源 key/kid 配置项**，不要为资源 profile
  编写不存在的独立 key 配置；也不存在 `/oauth-as/jwks` 或第二套 JWKS。

## 2. RP 侧取键时序（决定轮换时延）

`sdk/rp/keys.go` 的策略：

| 参数 | 默认值 | 作用 |
|---|---|---|
| startup prefetch | 启动即拉 | 启动拿不到 JWKS 且无磁盘兜底 → 启动失败（fail-closed） |
| 内存 kid 查表 | 命中零网络 | 业务请求路径**不访问 OP** |
| unknown-kid 刷新 | 限频 1 次/分钟 | 遇到没见过的 `kid` 主动刷新一次，防止无脑打爆 OP |
| 后台刷新 | 10 分钟 | 周期性同步 key set（新增 key 的主要发现路径） |
| 最大 key 年龄 | `WithMaxKeyAge`，默认 24h | 超过即视为不可用 → `ErrKeySourceUnavailable`（fail-closed） |
| 磁盘兜底 | `WithJWKSFallback(path)`（可选） | OP 不可达时用最近一次成功结果 |

因此**例行轮换的等待时间 = max(后台刷新周期 10min, unknown-kid 限频 1min)**。
实践上建议：加新 key 后**等待 ≥15 分钟**再切换 `active`。

MCP 资源服务器走同一套 `sdk/rp.Keys`：`NewResourceVerifierFromJWKS` 内部是 `NewKeys` 同步预取 +
`NewResourceVerifier`；缓存 TTL、unknown-kid 刷新（限频 1 次/分钟）、后台刷新、`WithMaxKeyAge`、
`WithJWKSFallback` 与旧 OIDC RP 完全一致。若需要这些 `KeysOption`（自定义 HTTP client / 落盘兜底 /
调整刷新间隔），先 `rp.NewKeys(...)` 再 `rp.NewResourceVerifier(keys, issuer, resource, ...)`。

## 3. 例行轮换（零中断）

1. **生成新密钥对**（不要覆盖旧文件）：

   ```bash
   openssl genrsa -out config/oidc-2026-10-b.pem 2048
   ```

2. **把新 key 加入配置，但 `active` 仍指向旧 key**（`active: false` 或省略）。

3. **滚动重启 auth**（`gateway` 单体部署则重启 gateway）。此时 JWKS 已包含新 key，
   但签发仍用旧 key —— **存量与新增 token 都不受影响**，这是本步骤的意义。

4. **等待 ≥15 分钟**，让所有 RP 完成一次后台刷新（或经 unknown-kid 路径刷新）。

5. **把新 key 置 `active: true`，旧 key 去掉 `active`**，再次滚动重启。
   新签发的 token 开始用新 `kid`；旧 key 仍在 JWKS 中，存量 token 继续可用。

6. **观察一个 access token 生命周期 + 余量**（建议 ≥ 24h，覆盖 refresh token 与
   最长的 ID token 有效期；**资源 access token TTL ≤ 900s，其保留窗口也包含在旧 key 保留期内**）
   后，**从配置中移除旧 key**，再次滚动重启。

7. **验证**：

   ```bash
   # JWKS 只应包含预期数量与 kid
   curl -s http://localhost:8081/oidc/keys | jq '.keys[].kid'

   # 新签发的 token 必须带新 kid
   # （登录一次，解出 header 看 kid）

   # 资源 token 也在同一 JWKS 下验签（sdk/rp 的 resource profile 用例覆盖）：
   # 切换 active 后新签发的 resource_delegated token 的 kid 应为新 kid，
   # 旧 kid 仍在 /oidc/keys 期间存量的旧资源 token 继续可验，直到其 exp（≤900s）或旧 key 摘除。
   ```

> **gateway 单体部署的特别说明**：`auth`、`platformadmin`、`tenantadmin` 与 `auth` 同进程时，
> 内置应用走**进程内 key set**（`OIDCStorage.PublishedKeys()` → `rp.NewKeysFromSet`），
> 没有网络调用、也没有 10 分钟刷新延迟——配置变更随重启立即生效。
> 只有真正独立的 RP 进程才走上面的刷新时序。

## 4. 紧急轮换（key 泄露）

目标：**立即**让泄露 key 签发的 token 失效。

1. 生成新密钥对并按上面的方式配置为唯一 `active` key。
2. **从 `keys` 列表中直接删除泄露的 key**（或把它的文件替换为新密钥内容——
   但更清晰的做法是删除条目 + 新增条目，避免 `kid` 与内容不一致）。
3. 滚动重启 auth/gateway。

重启后 JWKS 不再包含泄露 key，所有 RP 的下一次校验就会因 `ErrUnknownKid` 失败 →
401。注意两点：

- **存量 token 立即失效**，用户需要重新登录；refresh token 也会因签名校验失败而不可用，
  这是紧急轮换的预期代价。
- **MCP 资源 access token 同样立即失效**（按 `kid` 取不到公钥 → `ErrUnknownKid`）；
  资源服务器无需单独配置或重启取键端，下次验签即失败。已授权 grant 不因轮换删除，
  用户需重新授权/重新签发。
- 如果配置了 `WithJWKSFallback(path)`，**必须同时清掉该磁盘缓存文件**，否则 OP 不可达时
  RP 会回落到包含泄露 key 的旧 key set（见第 6 节的两条"轮换不生效"路径）。

## 5. 回滚

- **摘除旧 key 之前**：把配置改回上一份并重启即可，无副作用。
- **已摘除旧 key 之后**：无法恢复此前签发的 token（签名密钥已不在发布列表中）。
  回滚只能让新 token 重新用旧 `kid`，需要把密钥文件与条目一起恢复。
- MCP 资源 token 与旧 OIDC 令牌同理：恢复旧 key 到同一 `oidc.keys`/`/oidc/keys` 后，用该
  `kid` 签发的资源 token 才能重新通过验签；不存在可单独恢复的 `/oauth-as/jwks`。

## 6. 常见误操作

| 误操作 | 后果 |
|---|---|
| 配置多个 `active: true` | 启动失败（不是"随机选一个"） |
| 两个条目 `kid` 重复 | 启动失败 |
| 同时配置 `keys` 与单 key 三元组 | 语义歧义；只保留一种 |
| 加新 key 后立即切 `active` | 部分 RP 还没拿到新 key → 新 token 出现大量 401 |
| 紧急轮换只换文件内容、不换 `kid` | RP 缓存里同 `kid` 的旧公钥继续被使用（`kid` 查表命中即不再刷新）→ **轮换不生效**。必须让 `kid` 变化（或删除条目让派生 kid 变化） |
| 紧急轮换后忘记清 `WithJWKSFallback` 磁盘缓存 | OP 不可达时回落到含泄露 key 的旧 key set |
| 认为 key 年龄兜底会"自动"救场 | `WithMaxKeyAge` 是断网时的 fail-closed 保护，不是轮换机制 |
| 只给旧 OIDC 换 key、忘了资源 token 与旧 OIDC 共用同一 `/oidc/keys` | 资源 token 的 `kid` 也在同一 JWKS 中；换 key 前按本节步骤同时覆盖两类令牌，否则资源服务器验签失败（`ErrUnknownKid`）或旧资源 token 提前失效 |
| 误以为资源 profile 有独立 key/kid 配置，或尝试配置 `/oauth-as/jwks` | 当前没有独立资源 key 配置，资源 token 复用 active key/kid，只发布在 `/oidc/keys`；不存在的 `/oauth-as/jwks` 不会生效；按 `sdk/rp` 的 resource 入口验签即可 |
| 资源 key 与旧 key 混用导致 `kid` 不唯一 | 同一 `kid` 对应两个不同公钥会让 RP 缓存命中错误公钥或验签不一致；启动期 `kid` 唯一校验会拒绝配置 |

## 7. 相关测试（回归锚点）

- `apps/auth/service/svcoidc/provider_keys_test.go`
  `TestLoadSigningKeysMultiKey`：active 唯一性、kid 派生稳定性、重复/缺失/多个 active 均报错。
- `pkg/appassembly/oidc_auth_mw_test.go`
  `TestOIDCMultiKeyRotation`：多 key 并存时存量 token 可用；**摘除旧 key 后立即失效**。
- `pkg/oidckit/keys_test.go`（公钥来源装配）
  `TestDeriveKeyID_Golden`：`kid` 派生算法的固定黄金值；`TestLocalPublicKeys_KidPrecedence`：
  显式 `kid` > 签名 key id > 派生值；`TestNewKeySourceFromConfig_UnreachableJWKSDoesNotFallBack`：
  **JWKS 端点配了但不可用时必须报错，绝不静默回落到本地快照**（静默降级会把"轮换后全 401"
  伪装成"能启动"）；`TestResolveKeySource_InjectedWinsWithoutNetwork`：网关注入时零网络调用。
  其中 `kid` 黄金值与 `svcoidc` 侧同值断言，两处实现因此无法各自漂移。
- `sdk/rp/verifier_test.go`：unknown-kid 触发刷新（`TestKeys_UnknownKidTriggersRefresh`）、
  刷新限频 1/分钟（`TestKeys_RefreshRateLimited`）、拉取失败保留旧 key
  （`TestKeys_RefreshFailureKeepsOldKeys`）、陈旧密钥 fail-closed（`TestKeys_MaxKeyAgeFailClosed`）、
  多 key key set 基准（`BenchmarkVerify_Keyset`）。
- `sdk/rp/verifier_profile_test.go` / `sdk/rp/resource_verifier_jwks_test.go`（MCP 资源 profile 验签）：
  `TestNewResourceVerifierFromJWKS_RealJWKSAndProfileBoundary`（真实 httptest JWKS + 旧 token/profile 边界）、
  `TestNewResourceVerifier_KeyRotationViaJWKSRefresh`（未知 kid 触发刷新后新 key 资源 token 通过、旧 key 仍可用）、
  `TestNewResourceVerifierFromJWKS_UnknownKidFailsClosed`、`TestVerify_ResourceProfileRejectsWrongTyp`、
  `TestVerify_ResourceProfileRejectsLegacyTokenShapes`。
- `e2e/mcp-auth/metadata_test.go`：`TestV11_SharedJWKSIsPublicOnly`（共享 `/oidc/keys` 只发布公钥、
  不含 `/oauth-as/jwks`）；`TestV12_CustomHostIsolation`（自定义域不承载资源 profile）。
