# SSO 与 OIDC 概念、协议与流程

> 本文面向希望快速建立 **SSO / OIDC** 知识框架的读者：先讲清"是什么、为什么"，再讲协议细节与端到端流程，最后给出本系统（Ark IAM）中的落地对应。正文以图形（Mermaid）为主、文字为辅。
>
> 配套阅读：[system-design.md](system-design.md)（本系统设计）、[application-integration-guide.md](application-integration-guide.md)（应用接入）。

---

## 目录

1. [什么是 SSO](#1-什么是sso)
2. [为什么需要 OIDC](#2-为什么需要oidc)
3. [OIDC 核心概念](#3-oidc-核心概念)
4. [协议端点](#4-协议端点)
5. [典型流程（时序图）](#5-典型流程时序图)
6. [令牌生命周期（状态图）](#6-令牌生命周期状态图)
7. [单点登出（SLO）](#7-单点登出slo)
8. [安全要点](#8-安全要点)
9. [术语速查](#9-术语速查)

---

## 1. 什么是SSO

**SSO（Single Sign-On，单点登录）** 指用户在企业的一组应用间只需**认证一次**，即可免密访问所有已授权的应用。

```mermaid
flowchart LR
    U["👤 用户"] -->|"1. 首次访问并登录"| A1["应用 A"]
    U -->|"2. 免密访问"| A2["应用 B"]
    U -->|"3. 免密访问"| A3["应用 C"]
    IdP["🔐 统一认证中心<br/>(IAM / IdP)"] --- A1
    IdP --- A2
    IdP --- A3
    subgraph 企业应用域
        A1
        A2
        A3
    end
```

**没有 SSO 时**：每个应用各自维护账号密码，用户要记 N 套口令、重复登录 N 次；应用各自实现认证逻辑，密码散落多处，安全与体验都差。

**有了 SSO 后**：

- 用户只登录一次，后续访问其他应用自动免密（由认证中心下发**会话**或**令牌**证明"已认证"）；
- 认证逻辑收敛到认证中心一处，统一执行密码策略、MFA、风控、审计；
- 支持**一处登出、处处登出（SLO，Single Logout）**，集中吊销会话。

### 1.1 SSO 的几种实现模式

| 模式 | 思路 | 典型协议 | 说明 |
|---|---|---|---|
| **共享会话 Cookie** | 认证中心下发中心会话，各应用同域共享 Cookie | 自定义 / CAS | 仅限同域，跨域需代理 |
| **令牌传递（本系统采用）** | 认证中心签发标准令牌（JWT），应用各自校验 | **OIDC / OAuth 2.0** | 无状态、跨域、标准互操作 |
| **代理认证** | 反向代理统一拦截并注入身份头 | 网关认证 | 适合遗留系统 |

Ark IAM 采用 **OIDC（令牌传递）模式**：认证中心（OP）签发 ID Token / Access Token，业务应用（RP）通过标准协议校验令牌获取用户身份，并依赖中心会话（`iam_sso_session`）实现免密续登。

---

## 2. 为什么需要OIDC

### 2.1 从 OAuth 2.0 到 OpenID Connect

- **OAuth 2.0**（RFC 6749）解决的是**授权**问题："用户允许某个应用代表自己访问资源"（如"允许该应用读取我的照片"）。它只发 **Access Token**，**不关心"你是谁"**。
- **OpenID Connect（OIDC，OpenID Connect Core 1.0）** 在 OAuth 2.0 之上增加**身份层**：新增 **ID Token**（携带用户身份声明）与 **UserInfo 端点**，解决"这个访问者是谁"的**认证**问题。

```
OAuth 2.0（授权）              OIDC（授权 + 认证）
┌──────────────────┐          ┌──────────────────────────┐
│ Access Token     │   + ID   │ Access Token             │
│ 授权访问资源      │ ───────► │ ID Token（你是谁）        │
│ 不知道是谁       │          │ UserInfo 端点             │
└──────────────────┘          │ Discovery 元数据          │
                              └──────────────────────────┘
```

> 一句话：**OIDC = OAuth 2.0 + 身份信息**。凡是"登录"场景，用 OIDC；凡是"授权第三方访问"场景，用 OAuth 2.0。

### 2.2 为什么选 OIDC 而不是自研登录协议

- **标准开放**：RFC / OIDC 规范定义完整，客户端生态成熟（oidc-client-ts、react-oidc-context、spring-security-oidc 等）；
- **互操作**：接入方遵循标准即可接入，不依赖特定 SDK；
- **安全成熟**：授权码 + PKCE、state/nonce、JWT 签名校验等安全机制经过广泛实践检验；
- **可扩展**：支持 Web / 移动端 / 服务端到服务端 / 第三方应用等各类接入形态。

---

## 3. OIDC 核心概念

### 3.1 参与者

```mermaid
flowchart LR
    EU["👤 End User 终端用户"] -->|"认证 / 授权"| AS["🏛 OP<br/>Authorization Server<br/>（认证中心，本系统为 auth 应用）"]
    EU -->|"使用应用"| RP["🖥 RP / Client<br/>Relying Party<br/>（业务应用）"]
    RP -->|"校验 Token 访问资源"| RS["🗄 Resource Server<br/>资源服务器<br/>（业务应用后端 API）"]
    AS -.->|"签发 ID Token / Access Token"| RP
    RS -.->|"可选：Introspection"| AS
```

| 角色 | 全称 | 在本系统中的对应 |
|---|---|---|
| **End User** | 终端用户 | 自然人（person），跨租户的全局身份 |
| **OP / IdP** | OpenID Provider / Identity Provider | `auth` 域的 OIDC Provider（`/oidc`）：分体部署时在 `auth` 进程，聚合部署时随 `gateway` 挂载。同一个 OP 可按请求 Host 以多个 issuer 身份出现（见 §3.7） |
| **RP / Client** | Relying Party | 业务应用前端/后端，如 platform-admin-web、tenant-admin-web（client_id 分别是 `platform_admin_web`、`tenant_admin_web`）；D 租户控制台的 client_id 是 `tenant_console`。RP 在 OP 侧的身份是 `(issuer, code)`，详见 §3.2 |
| **Resource Server** | 资源服务器 | 业务应用后端 API（platformadmin / tenantadmin 等） |
| **Authorization Server** | 授权服务器 | 同 OP，负责认证用户并签发令牌 |

### 3.2 Client 注册信息（客户端配置）

RP 接入前必须在 OP 注册一个 **OAuth Client**，核心注册字段（本系统对应 `application_client` 表）：

| 字段 | 说明 | 本系统默认值 |
|---|---|---|
| `client_id` | 客户端唯一标识（在所属 issuer 内唯一） | 如 `platform_admin_web` |
| `issuer` | 该客户端所属的 OP issuer：中央 issuer 或某个 D 租户 issuer（见 §3.7） | 平台/内置客户端 = 平台 issuer；D 控制台客户端 = 该租户 issuer |
| `client_secret` | 客户端密钥（仅机密客户端需要，库中只存哈希；**要不要发见 §3.6** 的集中判据） | - |
| `redirect_uris` | 授权码回调地址（**必须白名单精确匹配**） | 如 `http://localhost:4001/auth/callback` |
| `grant_types` | 允许的授权类型 | `["authorization_code"]` |
| `response_types` | 允许的响应类型 | `["code"]` |
| `token_endpoint_auth_method` | 令牌端点客户端认证方式（`none` = 公共客户端、无密钥、**必须**配强制 PKCE；判据见 §3.6） | `client_secret_basic` / `client_secret_post` / `none` |
| `post_logout_redirect_uris` | 登出后跳转白名单 | - |
| `back_channel_logout_uri` | 反向通道登出通知地址（SLO，即服务端登出通知） | - |
| `require_pkce` | 是否强制 PKCE（`ClientPKCEPolicy`，`enable`/`disable`） | 默认 `disable`（协议侧始终支持 S256；判定必须写 `== enable`，`'disable'` 真值为 true） |
| `default_scopes` | 默认授权 scope | 列默认 `["openid","profile"]`；两个内置客户端由首次初始化引导写入 `["openid","profile","email"]` |
| `access_token_ttl` / `refresh_token_ttl` | 令牌有效期（秒） | 900 / 2592000 |

> **`client_id` 在库中的落位与命名**：本系统存在 `application_client.code` 列，它就是这里的 `client_id`，
> 与 `application_client.issuer` 组成唯一键 **`(issuer, code)`**——同一编码可在不同 issuer 下各有一行（各自的回调白名单、PKCE 策略、aud）。
> 中文名统一叫**客户端编码**（与 API 字段名 `code` 同构，控制台列表/详情即用此列名）。
> **创建时由调用方填写**（`ApplicationClientCreateReq.code` 必填，控制台表单「客户端编码」），
> **用户自建客户端创建后可改**（`ApplicationClientUpdateReq.code`）；
> **内置客户端只读**——它是网关 aud 白名单与前端 `VITE_OIDC_CLIENT_ID` 的取值来源，
> 从控制台改名会当场把该控制台锁死且界面无法自救（见 [system-design.md](system-design.md) §4.5）。
> **`issuer` 创建后不可变**：写入值为创建请求所在 issuer（服务端取请求上下文的值，不接受 body 传入），更新接口不写该列。
> 应用编码同理：**自建应用可改，内置应用只读**——控制台菜单入口仍按 `platform_admin` / `tenant_admin` 定位，
> 改名会让对应控制台侧边栏失联（`100749`）。
> 内置客户端由首次初始化引导写入可读值（`platform_admin_web` / `tenant_admin_web`，
> 常量在 `model.SeedBuiltinClientPlatformAdminWeb` / `model.SeedBuiltinClientTenantAdminWeb`）；
> D 租户控制台客户端（编码 `tenant_console`，常量 `model.SeedDedicatedConsoleClientCode`）
> 在该租户 primary 域名 activate 时自动创建，issuer 绑该租户 issuer。
> **两套「编码」规则刻意不同**：`application.code`（应用编码）受 `model.AppCodePattern` 约束
> （`^[a-z][a-z0-9_]*$`，允许数字）；客户端编码受 `model.ClientCodePattern` 约束
> （`^[a-z][a-z_]*$`：小写字母开头，**仅小写字母与下划线，不允许数字，禁连字符**）。
> 两者都**前后端各校验一份**（前端表单 `pattern` + 后端 service 入口 `IsValidAppCode` / `IsValidClientCode`，
> 非法值返回领域错误码），正则跨语言无法共享，改一处必须同步另一处。
> 注意 `client_id` 同时是**令牌 audience**：`platformadmin` / `tenantadmin` 的 aud 白名单、
> 反向通道登出的客户端识别、前端 `VITE_OIDC_CLIENT_ID` 默认值都必须与它一致，改名时四处同步
> （前两处引用 `pkg/model` 的种子身份常量，不会漂移）。
> 它也与 `application_client.id`（控制台内部主键，`application_client_secret` / `refresh_token` 等以其为外键）不是一回事。

### 3.3 授权类型（Grant Types）

```mermaid
flowchart TB
    GT["OAuth 2.0 / OIDC 授权类型"] --> AC["authorization_code 授权码<br/>+ PKCE（Web/移动端，推荐）"]
    GT --> CC["client_credentials 客户端凭证<br/>（服务端到服务端，机器凭证）"]
    GT --> RT["refresh_token 刷新令牌<br/>（令牌续期）"]
    GT -.不推荐/未启用.-> IMP["implicit 隐式流"]
    GT -.未实现.-> TE["token_exchange / jwt-bearer"]
    AC -->|"本系统：前端应用"| USE1["react-oidc-context + oidc-client-ts"]
    CC -->|"本系统：服务账号 client_credentials（唯一机器入口）"| USE2["client_credentials + resource（必填）；短时 JWT"]
```

- **authorization_code**：前端 / 原生应用标准流程，配合 **PKCE** 防止授权码拦截。
- **client_credentials**：没有用户参与，应用用自己的凭证直接换令牌，适用于服务间调用、定时任务。
- **refresh_token**：Access Token 过期后用刷新令牌静默换取新令牌，避免频繁重新登录。

### 3.4 Token（令牌）

| 令牌 | 载体 | 用途 | 关键点 |
|---|---|---|---|
| **ID Token** | JWT | 证明"用户是谁" | 必须校验签名、`iss`、`aud`、`nonce`；有效期短（本系统 10 分钟） |
| **Access Token** | JWT（本系统为 JWT，RS256） | 访问业务 API 的凭证 | 携带标准声明 `sub`、`client_id`，以及私有声明 `tenant_id`（有中心会话时含 `sid`）；**服务账号机器令牌**另含 `token_profile=resource_client_credentials`/`user_id`/`scope`/`groups`（app-bound）/`aud`（header `typ=at+jwt`，不写 `token_usage`）；无 `act` |
| **Refresh Token** | 不透明字符串 | 换取新的 Access Token | 库中只存哈希；支持轮换与吊销 |
| **ID Token 声明（Claims）** | JWT 载荷 | 用户身份信息 | `sub`/`iss`/`aud`/`exp`/`iat`/`amr`/`auth_time`/`sid` 等 |

**本系统 Access Token 的声明**（代码在 `pkg/object/objauth`）：

| Claim | 来源 | 含义 |
|---|---|---|
| `sub` | 标准 | 主体标识：人登录为 `person:<personID>`；服务账号机器令牌为 `sa:<iam_user.id>` |
| `iss` | 标准 | 签发该令牌的 issuer：中央 issuer 或某个 D 租户 issuer（见 §3.7）。RP 必须按 `iss` 精确匹配、并按 `iss` 取对应 JWKS |
| `client_id` | 标准（zitadel 写入） | 签发该令牌的 OAuth Client；服务账号机器令牌为 `sa_<iam_user.id>` |
| `tenant_id` | 私有 | 用户当前所在的租户（人登录令牌） |
| `sid` | 私有 | 中心会话 ID（有 SSO 会话时写入，用于反向通道登出定位） |
| `user_id` | 私有 | 租户内成员 ID（人令牌）；**服务账号机器令牌 = `iam_user.id`** |
| `token_profile` | 私有 | 签发 profile：`resource_delegated`（MCP 用户委托）/ `resource_client_credentials`（服务账号 `client_credentials` 令牌）；旧 OIDC 登录令牌不写该声明（按 legacy）。`token_usage` 已退出判据、新契约不写 |
| `groups` | 私有 | 服务账号在 `aud` 对应应用内的角色 code 去重集合（JSON `[]string`，仅 app-bound 资源出现；空集合省略） |
| `aud` | 标准 | 机器令牌 = `api_resource.audience`（单值）；`exp-iat=900`、无 `refresh_token` |

> 业务中间件并不读取 `user_id` claim 来定位成员，而是用 `(tenant_id, personID)` 反查该 person 在本租户的成员记录。

> ⚠️ **`sub` 的稳定性与生命周期**：`sub = person:<personID>`，其中 `<personID>` 就是 `person` 表主键（UUID v7，随行创建生成），因此 **`sub` 与 person 行同生命周期**。生产环境该行不会被重建，同一自然人的 `sub` 长期稳定；但**删库重建（见 `run-and-deploy.md` §2.3）会生成新的 personID**，`sub` 随之改变，带来两类后果：
>
> 1. **RP 侧绑定全部失效**：外部应用按 `sub` 保存的账号关联（Gitea 的 `external_login_user`、RustFS 的 OIDC 绑定等）指向旧 personID，重建后 RP 会重新建号，或落到「关联账号/绑定已有账号」流程；
> 2. **userinfo 静默降级**：重建前建立的中心会话仍指向旧 personID，`SetUserinfoFromToken` 查不到 person 时只写入 `sub` 并返回（不报错），下游会收到"缺少 email/preferred_username"这类**间接**错误——排查时不要误判为 scope 或 client secret 问题，先核对会话里的 personID 是否还存在。
>
> 系统没有独立于主键的稳定 subject 标识：`sub` 就是 person 主键本身。需要跨库重建保持 RP 绑定时，只能在 RP 侧按其它稳定属性（如 email）重新关联。

#### 3.4.1 令牌 profile：旧 OIDC 与 MCP 资源委托令牌

单 issuer（平台 issuer）下，旧 OIDC / 服务账号 / MCP 用户委托三类令牌共用同一个 `iss`、同一套签名密钥与同一个 `/oidc/keys`；仅凭 `aud` 不足以区分。系统用 access token 的 **`token_profile`** 私有 claim 做显式 profile 隔离：

| 令牌 | header `typ` | `token_profile` | `aud` | 主体与必填 claim | 用途与有效期 |
|---|---|---|---|---|---|
| 旧 OIDC 用户 access token（legacy） | 非资源 profile 要求 | 无该 claim（等价 `legacy`） | 客户端 `client_id` | `sub=person:<id>`；`tenant_id`/`user_id`（映射唯一时）/`person_id`；有中心会话时 `sid` | 访问旧 RP 业务 API；默认 15 分钟（客户端 `access_token_ttl` 可配） |
| 服务账号机器令牌（`resource_client_credentials`） | `at+jwt`（RFC 9068） | `resource_client_credentials` | 单个 `api_resource.audience` | `sub=sa:<iam_user.id>`；`tenant_id`/`user_id`/`scope`/`groups`（app-bound）；不写 `token_usage`/`person_id` | M2M / 目录 API（普通 API 调用方需显式 `WithTokenProfiles`）/ MCP（资源需 `WithAcceptedTokenProfiles` 显式接受）；固定 900s、无 refresh |
| MCP 用户委托 access token（`resource_delegated`） | `at+jwt`（RFC 9068） | **`resource_delegated`** | **唯一** = 资源规范 URI（RFC 8707） | `sub=person:<id>`；`tenant_id`（使用租户）；`user_id`（租户成员 `iam_user.id`）；`person_id`；非空 `scope`；`client_id`（预注册 `code` 或 CIMD URL） | 访问 MCP 资源服务器；TTL ≤ 900s（`accessTokenTTL` 钳制），有 refresh（30 天，需 `offline_access`） |
| ID Token | — | 不适用 | 客户端 `client_id` | `sub`/`amr`/`auth_time`/`sid`/`groups` 等 | **只证明「用户是谁」**，不是 API 凭证；10 分钟 |

- **双向隔离**：`sdk/rp` 的通用 `Verifier` 默认只接受 legacy（无 `token_profile` 或显式 `legacy`），收到 `resource_delegated` 即以 `ErrTokenProfileMismatch` 拒绝；MCP 资源必须显式用 `ResourceVerifier`，它只接受 `resource_delegated`，并强制 `typ=at+jwt`、唯一 `aud`、`tenant_id`/`user_id`/自然人 subject/`scope`。因此旧服务账号令牌即使 `aud` 恰好等于资源 URI，也被 MCP 资源拒绝；旧 RP 的默认验签也不能接受新资源令牌。
- **未知 profile 一律 fail-closed**：`token_profile` 显式为空串或不在 `legacy`/`resource_delegated` 内 → `ErrUnknownTokenProfile`，不按 legacy 放行；需要同时接受两种 profile 的通用场景必须显式 `WithTokenProfiles(...)` 写全集合。
- **资源 profile 没有 ID Token**：授权码 + `resource` 不返回 `id_token`，`openid` 与 `resource` 同请求被拒绝（`invalid_request`）；需要用户身份与资源访问的客户端使用既有旧 OIDC 登录与资源授权两套流程，不混合。
- 资源 access token 的撤销：`POST /oidc/revoke`（RFC 7009）或管理面撤销 grant 后，刷新/在线内省立即失效；**已签发的离线 JWT 最晚到 `exp`（≤900s）失效**。资源 profile 的撤销按 grant / 刷新族处理，不复用旧 OIDC 的单点登出会话链路（两套令牌状态独立）。

### 3.5 Scope 与 Claims

- **Scope** 是权限范围：`openid`（必须，声明启用 OIDC）、`profile`、`email`、`phone`、`offline_access`（允许发 Refresh Token）等。
- **Claims** 是 ID Token / UserInfo 中的身份声明，按 scope 裁剪返回。
- **旧 OIDC 登录**：`application_client.default_scopes`（加标准 `openid`/`profile`/`email`/`phone`）决定客户端可请求的 scope，用于 ID Token / UserInfo 的声明裁剪。
- **MCP 资源委托授权**：scope 不由客户端默认 scope 定义，而由资源归属租户在 `iam_api_resource_scope` 定义、使用租户在 `iam_tenant_api_resource` 订阅、用户在同意页逐次同意；授权与换码时实时校验 `请求 scope ⊆ grant.scopes ⊆ 当前启用资源 scope ∪ {offline_access}`（至少一个资源 scope；`offline_access` 用于签发 refresh）。见 §5.5。
- IAM 不做通用业务权限引擎：工具级权限、对象归属、租户内角色等仍由业务应用自行判定；IAM 只维护服务账号与 MCP 两类令牌的受众/scope 目录。

### 3.6 客户端类型与凭据选择：什么时候需要 `client_secret`

> 本节是「某个接入方到底要不要密钥」的**集中判据**。其他文档只给结论或操作步骤
> （[application-integration-guide.md](application-integration-guide.md) §3.2/§3.3、[api-reference.md](api-reference.md) §3.3），
> 判据与规范依据以本节为准。

**一句话判据**：看这个客户端**有没有一个"用户拿不到代码与配置"的运行位置**。
有 → 机密客户端，发密钥；没有 → 公共客户端，**不发密钥**、改用 PKCE。

```mermaid
flowchart TB
    Q["客户端代码 / 配置<br/>用户能拿到吗？"] -->|"不能<br/>（服务端进程）"| CONF["机密客户端 confidential<br/>token_endpoint_auth_method<br/>= client_secret_basic / client_secret_post"]
    Q -->|"能<br/>（浏览器 / 移动端 App）"| PUB["公共客户端 public<br/>token_endpoint_auth_method = none<br/>+ 强制 PKCE + redirect_uri 精确白名单"]
    CONF --> CONF2["发放 client_secret<br/>（库中只存哈希）"]
    PUB --> PUB2["不发 client_secret<br/>（发了也无效，且违反规范）"]
```

#### 3.6.1 决策表

| 接入形态 | 客户端类型 | `token_endpoint_auth_method` | 需要 `client_secret`？ | 靠什么保护 |
|---|---|---|---|---|
| 浏览器 SPA（本系统两个控制台） | public | `none` | **不需要**（且不得发） | PKCE（`require_pkce=enable`）+ redirect_uri 精确白名单 + 令牌短 TTL + refresh 轮换 |
| 移动端 / 桌面 App | public | `none` | **不需要**（且不得发） | 同上 + 系统浏览器（RFC 8252） |
| 后端服务换取机器令牌（M2M） | confidential | `client_secret_basic` | **必须** | **服务账号**凭据（`client_secret` / `public_key`），走 `grant_type=client_credentials`（§5.3）；`application_client` 不再接受该 grant |
| 后端服务代用户走授权码 | confidential | `client_secret_basic` | **必须** | 密钥 + PKCE（双保险） |
| 浏览器 + 后端组件（BFF） | confidential（**只给后端组件**） | `client_secret_basic` | 后端组件持有，**浏览器侧不持有** | 令牌不落到浏览器（见 §3.6.4） |

#### 3.6.2 为什么浏览器客户端不能持有密钥

规范层面是**两处硬约束**，不是"建议"：

1. **RFC 6749 §2.1** 把 public 定义为"无法保密自身凭据的客户端"，并明确点名 *a web browser-based application*；
   **§10.1** 进一步规定授权服务器 **MUST NOT issue client passwords or other client credentials to native
   application or user-agent-based application clients for the purpose of client authentication**——
   即"给 SPA 发密钥"本身是规范禁止的行为。
2. **RFC 10017**（OAuth 2.0 for Browser-Based Applications，BCP 212）**§6.3.3.1**：浏览器客户端是 public 客户端，
   源码要下发给每个用户，*unfit to contain provisioned secrets*；授权服务器 **MUST NOT require client
   authentication of browser-based** 客户端。配套的 **RFC 9700**（OAuth 2.0 安全 BCP）要求授权码流一律配 PKCE，
   隐式流已不推荐。

工程层面还有两条事实：

- **保密在物理上不可能**：Vite/Webpack 会把 `VITE_*` 常量在构建期内联进 JS 产物，任何用户下载 bundle 即可读出；
  密钥等于公开，并随 CDN/缓存扩散到所有用户。
- **密钥在协议侧不产生保护**：RFC 6749 **§2.3** 允许授权服务器 MAY 给 public 客户端建认证方式，但
  **MUST NOT rely on public client authentication for the purpose of identifying the client**——
  即便配了密钥，它也不能作为身份证明，收益为零。

> 换个角度：`client_id` 本身不是秘密（RFC 6749 §2.2），只做标识；公共客户端的安全性来自
> **PKCE + 精确 redirect_uri + 短 TTL + refresh 轮换**，而不是"加一个别人也看得到的密钥"。

#### 3.6.3 本系统落地

- **两个内置控制台客户端**（`platform_admin_web` / `tenant_admin_web`）是浏览器 SPA，登记为 **public + PKCE**：
  `token_endpoint_auth_method=none`、`require_pkce=enable`（首次引导写入，见 `pkg/seed/seed.go`）。
  换令牌与刷新只带 `client_id`（示例见 [api-reference.md](api-reference.md) §3.3）。
- **自建的机密客户端**（如 RustFS 资源服务器）用 `client_secret_basic`，在控制台「客户端密钥」页创建：
  明文**只返回一次**，库中只存哈希与 8 位前缀（`application_client_secret.value_hash` / `value_prefix`），
  支持多把并存、可设过期、可吊销，校验用恒定时间比较。参见 [rustfs-integration-case.md](rustfs-integration-case.md) §5。
- **公共客户端不得走 `client_credentials`**：该授权类型没有用户参与，唯一凭据就是密钥，公共客户端走它等于无认证。
  本系统在 `oidcop` 显式拒绝（`AuthMethodNone` → `ErrInvalidClient`），并有回归测试覆盖。
- **业务 API 的机器凭证用服务账号 `client_credentials`**（`client_id=sa_<iam_user.id>`、`resource` 必填、`scope` 为授权子集；见 §5.3 与 [application-integration-guide.md](application-integration-guide.md) §6）。不要拿内置 `application_client` 的 `client_credentials` 调业务 API（该 grant 已不再接受）。

#### 3.6.4 需要更强保证时的正解：BFF，而不是给 SPA 加密钥

若确实想要"令牌不落到浏览器""刷新令牌不被 XSS 窃取"这一档保护，正确做法是引入 **BFF（Backend for Frontend）**：
由后端作为机密客户端持有密钥与令牌，浏览器只与后端维持 `HttpOnly` Cookie 会话（RFC 10017 §6.1）。
**这不是改一个下拉框能达成的**——给 SPA 加密钥既拿不到这档保护，还会破坏登录（见下）。

> ⚠️ **改内置客户端的认证方式是"自锁"操作**：两个控制台前端只传 `clientID`、不传 `clientSecret`。
> 一旦把内置客户端改成 `client_secret_basic`，token 端点要求客户端认证而前端无法提供 → 登录与静默续期
> 全部 `invalid_client`，**而修复入口恰在该控制台内部**。`require_pkce` 同理不能关：公共客户端不强制 PKCE，
> 等于放弃唯一的替代保护。因此这两项对内置客户端**只读**（见 §3.6.5）。

#### 3.6.5 本系统的强制执行点

| 不变式 | 强制点 | 位置 |
|---|---|---|
| 内置客户端 `code`（= `client_id`）只读 | service 拒写（报 `100823`）+ 字段权威矩阵 `immutable` | `svcapplicationclient.Update` |
| 内置客户端 `source` 只读 | 无控制台写入入口 + 矩阵 `immutable` | `pkg/model/seed_authority.go` |
| 内置客户端 `token_endpoint_auth_method` 必须为 `none` | service 拒写（报 `100825`）+ 矩阵 `immutable`；种子测试断言 `none`；控制台下拉对内置客户端置灰 | `application_client.go` / `seed_authority.go` / `golden_manifest_test.go` / `oauthClient/index.tsx` |
| 内置客户端 `require_pkce` 必须为 `enable` | 同上（拒写、矩阵、控制台开关置灰） | 同上 |
| 公共客户端不得签发密钥 | `CreateSecret` 按机密客户端白名单 fail-closed（报 `100826`）；控制台对 `none` 客户端隐藏「新建密钥」入口并给出说明 | `application_client.go` / `oauthClient/Detail.tsx` |
| `token_endpoint_auth_method` 留空语义 | 留空 = **保持存量**（该列按「有值才写」处理；若写成空串，客户端会落到 fail-closed 的 `private_key_jwt` 分支而静默不可用） | `application_client.go` |

> **拒写点是「拒绝变更」，不是「纠正存量」**：内置行若因直接改库而处于 `client_secret_basic`，
> 控制台不会自动改回，也不会因此拒绝改名。按本项目「全新库维护、不写迁移」口径，
> 存量修正走删库重建（见 [run-and-deploy.md](run-and-deploy.md) §2.3）或直接改库，代码里不留兼容分支。

#### 3.6.6 常见误区

| 误区 | 为什么错 |
|---|---|
| "给 SPA 配个密钥更安全" | 密钥随 bundle 公开，且规范禁止（RFC 6749 §10.1）；收益为零，代价是登录全站不可用 |
| "两个控制台是自家应用，所以能当机密客户端" | **第一方 ≠ 机密**：判据是"代码是否下发给用户"，与归属无关（RFC 10017 §5 明确第一方同样适用） |
| "密钥放环境变量 / 构建参数就不会泄露" | 前端环境变量在**构建期**被内联进静态产物，仍对用户可见 |
| "用内置客户端的 `client_credentials` 调业务 API" | `application_client` 的 `client_credentials` 已不再接受（该令牌既非人令牌也非机器令牌）；应改用**服务账号** `client_credentials`（`client_id=sa_<id>` + `resource`，§5.3） |
| "public 客户端没有 secret，所以不安全" | 它由 PKCE + redirect_uri 白名单 + 短 TTL + refresh 轮换保护，正是 RFC 9700 / RFC 10017 的推荐形态 |

#### 3.6.7 MCP 资源 profile 的客户端类型（预注册 / CIMD / loopback）

资源委托授权不新设一套客户端注册表：客户端仍是 `application_client` 或 URL `client_id`（CIMD），但有三条额外规则：

| 形态 | 客户端类型 | 如何登记 / 解析 | 关键约束 |
|---|---|---|---|
| **预注册客户端** | public（`none`）或 confidential（`client_secret_basic` / `_post`） | 既有 `application_client`：`issuer`=平台 issuer、`status=enable`，且 `allow_resource_authorization=enable`（**默认 `disable`**；未 opt-in 的旧客户端带 `resource` 会被拒 `unauthorized_client`，不回退旧适配器） | `redirect_uris` 精确匹配（HTTPS；公共客户端另支持下文 loopback）；`token_endpoint_auth_method` 仅 none/basic/post；`grant_types` 含 `authorization_code`、`response_types` 含 `code`；**PKCE 强制 S256**（即使客户端自身 `require_pkce=disable`） |
| **CIMD URL 客户端** | 公共（`token_endpoint_auth_method=none`） | `client_id` = 公网 HTTPS 文档 URL（不建 `application_client` 行、不建密钥）；共享 `oauthclient` 解析：来源 host 必须命中 `iam_oauth_trust_domain`（`purpose=cimd`、`status=enable`，支持精确域名与 `*.` 子域），文档缓存 `iam_oauth_cimd_client`（默认 5 分钟），SSRF 防护（拒绝私有/回环/保留地址、禁 3xx 跟随、5s 超时、5 KiB 响应上限），失败即拒、不回落过期缓存 | 文档 `client_id` 必须等于 URL；`redirect_uris` 只能 HTTPS 或 IP literal loopback；`token_endpoint_auth_method` 必须 `none`；`grant_types` 仅 `authorization_code`/`refresh_token` 且必须含 `authorization_code`；`response_types` 仅 `code`；`application_type` 为 `web`/`native`。**资源与 scope 由资源目录决定，文档自声明的 `resource`/额外 `scope` 不生效**；抓取失败/过期缓存/非法元数据一律拒绝 |
| **loopback 原生公共客户端** | public（`none`） | 预注册或 CIMD 客户端登记 loopback redirect（如 `http://127.0.0.1:9999/cb`） | **仅资源 profile**：允许 `http://127.0.0.1:<任意端口>/<path>` 或 `http://[::1]:<任意端口>/<path>` 的端口变化；scheme/host/path/query 精确（不做前缀），host 必须是 IP literal（不接受 `localhost`、`127.0.0.2` 等其它回环），无 userinfo/fragment；公共客户端 + S256 PKCE。旧 OIDC 的 redirect 仍精确匹配，不享受动态端口 |

- **旧 OIDC 的 CIMD 与资源 profile 的 CIMD 是两条策略**：旧 OIDC 必须显式配置 `iam_oauth_cimd_policy`（URL → 绑定 `application_client`）并按绑定策略与 CIMD 文档**取交集**（redirect/grant/response/scope；`token_endpoint_auth_method=none` + S256）；无 policy / 停用 / 绑定失效 / 信任域缺失 / 文档非法一律拒绝。资源 profile 的 CIMD 不查 `iam_oauth_cimd_policy`，直接按信任域 + 资源目录准入。同一 URL 想在两边都可用，需要同时满足两边规则。
- CIMD 不是动态客户端注册（DCR）：本期不实现 DCR；CIMD 文档只提供客户端元数据，不能自授资源/租户/scope 权限。

### 3.7 issuer：同一个 OP 的多个身份来源

**issuer 是 OP 的身份标识**：OIDC 用 `iss` 声明标识「谁签发了这个令牌」。一个 issuer 界定了三件事——discovery 元数据里的端点基址、JWKS 的归属、令牌校验时的精确匹配对象。RP 必须按 `iss` 匹配并按 `iss` 取公钥：拿 A 的公钥集验 B 签发的令牌属于无效校验。

本系统由**同一个 OP、同一套签名密钥**对外提供两种形态的 issuer：

| 维度 | 中央（平台）issuer | D（专属）租户 issuer |
|---|---|---|
| 取值 | 配置项 `oidc.issuer`，如 `http://localhost:8100/oidc`（允许 http、允许带端口、允许带挂载前缀） | `https://<归一化域名>/oidc`（固定 https、**无端口、无路径**；域名取 primary 域名的小写 / punycode 归一化形式） |
| 来源 | 部署配置 | 该租户 primary 域名 activate 时按域名派生，写入 `iam_tenant.issuer`；域名行（`iam_domain`）是事实源，租户列是其派生缓存 |
| 服务对象 | 平台控制台（`platform_admin_web`）、平台 API、目录 API、M2M 凭证、**MCP 资源委托授权（`resource_delegated` profile）** | 该租户域名下的登录与 D 租户控制台（`tenant_console`）；**不承载资源 profile** |
| 端点 / JWKS | `{issuer}/.well-known/openid-configuration`、`{issuer}/keys` | 同一规则，落在该租户域名下；返回的是与中央 issuer **同一组公钥** |

```mermaid
flowchart LR
    REQ["请求（带 Host）"] --> RESOLVE["入口中间件按 Host 解析<br/>console binding / domain"]
    RESOLVE -->|"命中 binding"| ISS["请求级 issuer<br/>写入请求上下文"]
    RESOLVE -->|"未命中"| STATIC["回退启动期静态 issuer<br/>（中央 issuer）"]
    ISS --> OP["OP 协议栈<br/>authorize / token / keys / discovery"]
    STATIC --> OP
    OP --> NS1["client 按 (issuer, code) 定位"]
    OP --> NS2["授权码与已消费标记的键<br/>按 issuer 划分命名空间"]
    OP --> NS3["SSO 会话 / refresh 记录 issuer<br/>并按 issuer 校验与撤销"]
```

**一个 OP 服务多个 issuer 的四个层面**：

1. **请求级 issuer**：入口中间件按请求 Host 解析 `iam_console_binding`（已启用的绑定）/ `iam_domain`（域名状态），把本次请求的 issuer 写入请求上下文（`pkg/oidcctx`）。OP 的 `IssuerFromRequest` 优先读该值，未命中则回退启动期静态 issuer。因此 authorize / token / userinfo / end_session / keys / discovery 在同一个进程里按请求 Host 给出各自的 issuer 与端点地址。
   Host 解析**v3 起常开（`oidc.enableHostBinding` 开关已删除）**：gateway 组合根恒挂载解析中间件，未知 Host 一律 404、不回退中央；独立进程（auth/platformadmin/tenantadmin）不做 Host 解析、恒用配置的静态 issuer。
2. **client 按 `(issuer, code)` 定位**：`application_client` 的 `issuer` 列 + 唯一键 `(issuer, code)`。同一 `code` 可在不同 issuer 下各有一行（各自的 `redirect_uris` 白名单、PKCE 策略、aud）。协议栈内的客户端查询一律带 issuer，跨 issuer 拿同一 `client_id` 串用不成立。
3. **授权码按 issuer 命名空间隔离**：授权码与「已消费」标记的存储键带 issuer——`iam:oidc:auth_code:{issuer}:{code}`、`iam:oidc:auth_code:spent:{issuer}:{code}`。A issuer 签发的 code，在 B issuer 的换令牌请求里既定位不到、也无法重复消费。授权请求本身（`iam:oidc:auth_req:{id}`）仍是全局键，靠创建时记录的状态与 code 命名空间串联。
4. **会话与令牌记录 issuer**：SSO 会话记录所属 issuer，校验时与请求 issuer 比对（不同 issuer 的会话不可复用）；`refresh_token` 与 `session` 审计表带 `issuer` 列，按 `(issuer, token)` / `(issuer, session_id)` 定位与撤销。

> **边界**：签发侧的公钥集与 issuer 无关——所有 issuer 都由同一套签名密钥签发，因此任一域名上的 `{issuer}/keys` 返回同一组公钥。隔离体现在命名空间（client、授权码、会话、令牌 `iss`），不在密钥。
>
> **资源 profile 与 issuer 的边界**：平台 issuer 是唯一承载 MCP 资源委托授权的 issuer——平台 `/.well-known/oauth-authorization-server/oidc` 与平台 OIDC Discovery 同源同字节，均声明 `authorization_response_iss_parameter_supported: true` 与 `client_id_metadata_document_supported: true`，资源 profile 的 authorize/token/revoke/introspect 也只在平台 issuer 上按 profile 路由。**D 租户 issuer 保持既有 OIDC 行为**：不发布上述 CIMD 能力声明、不提供 RFC 8414 路由、不进入资源 profile 路由、不挂同意入口（RFC 9207 `iss` 仍由既有 provider 如实声明与签发）；同一签名密钥与 `/oidc/keys` 仍共享（公钥集与 issuer 无关）。D 专用实例（`dedicatedD` / `pinnedTenant`）不构建资源 profile 适配器、不挂 `/oauth/resource/consent`。不另设独立的 MCP issuer / 第二套 JWKS。

---

## 4. 协议端点

OIDC 端点基于 **issuer（签发者标识）** 派生。本系统的 issuer 有两种：**平台/中央 issuer**（配置项 `oidc.issuer`，如 `http://localhost:8081/oidc`）与每个 D 租户自己的 issuer（`https://<域名>/oidc`，见 §3.7）。客户端访问 `GET {issuer}/.well-known/openid-configuration` 即可发现该 issuer 下的全部端点（Discovery）——同一进程对不同 issuer 给出各自的元数据。

平台 issuer 另有 **RFC 8414** 元数据 `GET /.well-known/oauth-authorization-server/oidc`（路径 = `/.well-known/oauth-authorization-server` + issuer.path）：与平台 OIDC Discovery **同一份 JSON 字节**（同一 `issuer`、端点表与能力声明）；D 租户 issuer 不提供该路由（404）。平台两份元数据都声明 `authorization_response_iss_parameter_supported: true`（RFC 9207）与 `client_id_metadata_document_supported: true`（CIMD）；D 租户既有 Discovery 不声明 CIMD。

```mermaid
flowchart LR
    subgraph OP["OP（/oidc；独立部署在 auth :8081，聚合部署在 gateway :8100）"]
        D["GET /oidc/.well-known/openid-configuration<br/>（平台/自定义域 Discovery）"]
        D4["GET /.well-known/oauth-authorization-server/oidc<br/>（RFC 8414；仅平台 issuer，与平台 Discovery 同字节）"]
        A["GET /oidc/authorize<br/>（认证 + 授权；带 resource → 资源 profile）"]
        T["POST /oidc/oauth/token<br/>（令牌端点；按凭证/grant 路由 profile）"]
        U["GET /oidc/userinfo<br/>（用户信息端点，旧 OIDC）"]
        R["POST /oidc/revoke<br/>（吊销令牌；按 token profile 路由）"]
        I["POST /oidc/oauth/introspect<br/>（令牌检查；按 token profile 路由）"]
        E["GET/POST /oidc/end_session<br/>（登出端点）"]
        K["GET /oidc/keys<br/>（唯一 JWKS 公钥集）"]
        C["GET/POST /oauth/resource/consent<br/>（资源同意 JSON API；不进 discovery）"]
    end
    RP["RP 客户端"] -->|"发现端点"| D
    MCP["MCP 客户端"] -->|"发现（RFC 8414 / OIDC Discovery）"| D4
    RP -->|"发起认证"| A
    MCP -->|"带 resource 发起认证"| A
    RP -->|"换取令牌"| T
    MCP -->|"换取/刷新令牌"| T
    RP -->|"获取用户信息"| U
    RP -->|"主动登出"| E
    MCP -->|"同意页同源 JSON"| C
```

| 端点 | 方法 | 作用 |
|---|---|---|
| `/.well-known/openid-configuration` | GET | 服务发现（平台与自定义域各自 issuer）；平台 issuer 返回与 RFC 8414 同一份快照 |
| `/.well-known/oauth-authorization-server/oidc` | GET | RFC 8414 元数据（路径 = 前缀 + issuer.path）；**仅平台 issuer**，与平台 OIDC Discovery 同字节；自定义域 Host 返回 404 |
| `/authorize` | GET | 旧 OIDC 认证/授权（仅 GET）；**平台 issuer 且 query 带 `resource` 时走资源 profile**：RFC 8707 `resource`（恰好一个、精确匹配目录）、强制 S256 PKCE、同意后返回 `code`+`state`+`iss`，不返回 ID Token；错误 3xx 回已登记 redirect 并带 `error`/`state`/`iss`（未登记 redirect 直接 4xx 不重定向） |
| `/authorize/callback` | GET/POST | 授权回调（登录完成后回跳 OP 继续授权流程） |
| `/oauth/token` | POST | 旧 OIDC：授权码/刷新令牌/客户端凭证；**资源 profile**：`authorization_code` / `refresh_token` 按凭证先定位 profile 再处理（`resource` 必须唯一、精确；失败 `invalid_grant`/`invalid_target`，不回落旧 OIDC）；`grant_type=client_credentials` 固定走服务账号旧路径（即使带 `resource`） |
| `/userinfo` | GET | 返回当前用户的标准声明（按 scope 裁剪）；仅旧 OIDC 人令牌 |
| `/revoke` | POST | RFC 7009 吊销；按 token 所属 profile 路由（资源 profile：撤销刷新族 / 删除 access token 存根；旧 OIDC：吊销 refresh） |
| `/oauth/introspect` | POST | RFC 7662 令牌检查；按 token 所属 profile 路由；需要客户端认证（公共客户端不可调用） |
| `/end_session` | GET/POST | OIDC 前端登出（Session Management / RP-Initiated Logout）；仅旧 OIDC 会话 |
| `/keys` | GET | **唯一 JWKS**：旧 OIDC 与资源 profile 共用同一签名密钥环 / kid；没有第二套 JWKS 或第二套 issuer |
| `/oauth/resource/consent` | GET/POST | **资源同意 JSON API**（独立路由、不写入 discovery）：GET `?consent_token=` 返回 `ResourceConsentContext`（不消费）；POST `{consentToken, decision}`（`approve`/`deny`）→ `{continueURL}`。严格同源/白名单 CORS，不继承 `/oidc/*` 的 CORS；`consentToken` 一次性、绑定 SSO 会话 / 授权事务 / scope 快照、TTL 5 分钟 |

> 本系统还提供了 OIDC 规范之外的辅助端点：`POST /oidc/login`（登录页提交凭证）、`POST /oidc/login/selectTenant`（多租户选择）、`GET /oidc/sso-login`（SSO 免密续登）、`GET /oidc/logged-out`（登出落地页）。详见 [api-reference.md](api-reference.md)。
>
> `/oidc/sso-login` 在「需要重新认证」时默认 302 到统一登录页；若该 OAuth 客户端配了 `loginPageURL`（`application_client.login_page_url`），则 302 到自定义登录页 `loginPageURL?authRequestID=…`（认证仍走同一组 `/oidc/*` 端点）。见 [application-integration-guide.md](application-integration-guide.md) §13。
>
> **资源授权同意页**：`GET /oidc/authorize`（带 `resource`）校验通过后 302 到同意页 `{FrontendLoginURL}/consent?consent_token=…`（默认 `/login/consent`，由 login-web 托管），页面再同源调用 `/oauth/resource/consent` 的 GET（上下文）与 POST（决定）。同意页不是独立协议端点，不写入发现元数据；`prompt=none` 且无既有同意时返回 `consent_required`（不会静默签发）。
>
> **PRM（RFC 9728）不在 IAM**：资源服务器（MCP server）自己发布 `/.well-known/oauth-protected-resource`（`resource` = 资源 URI、`authorization_servers` = [平台 issuer]），并在 401 的 `WWW-Authenticate` 里给出 `resource_metadata` 指引；IAM 不托管 PRM 端点。

**平台 issuer 的请求分发（profile 路由，先路由、再验证、失败不 fallback）**

| 请求 | 路由与规则 |
|---|---|
| `GET /oidc/authorize` 无 `resource` | 旧 OIDC 路径（含登录页 / SSO 静默登录 / 自定义登录页） |
| `GET /oidc/authorize` 含 `resource`（平台 issuer） | **资源 profile**：缺失/空/重复/多值 `resource` → `invalid_target`；`openid`+`resource` → `invalid_request`；非 S256 PKCE → `invalid_request`；均在进入登录/同意前拒绝（错误 3xx 带 `state`/`iss`） |
| 自定义域 issuer 的 `/oidc/*` | 只走既有 OIDC；不进入资源 profile、不构建平台快照 / RFC 8414 / 同意入口（D 专用实例同样不构建资源 profile） |
| `POST /oidc/oauth/token` `grant_type=client_credentials` | 固定服务账号旧路径（不因 `resource` 转为资源 profile） |
| `POST /oidc/oauth/token` `authorization_code` / `refresh_token` | 先按 `code` / `refresh_token` 的摘要或签名在协议状态表定位 profile：命中资源 profile → 资源 handler（失败不回落旧 OIDC）；否则旧 OIDC |
| `POST /oidc/revoke`、`/oidc/oauth/introspect` | 先按 token 定位 profile（已撤销/已删除的 access token 仍按其未验签的 `token_profile` claim 判别路由，验签仍由适配器完成）；命中资源 → 资源 profile，否则旧 OIDC |

> **单一 issuer、两个 profile**：同一 `iss`、同一签名密钥与 `/oidc/keys`、同一组 `/oidc/*` 端点；令牌身份与授权边界由 `token_profile` + `typ` + 唯一 `aud` 表达，不新设 `/oauth-as` 之类的第二 issuer/JWKS。

---

## 5. 典型流程（时序图）

### 5.1 授权码 + PKCE（推荐，前端应用）

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant RP as 业务应用前端 (RP)
    participant OP as 认证中心 (OP / auth)
    participant API as 业务后端 API (Resource Server)

    Note over RP: 生成 code_verifier + code_challenge(S256)
    U->>RP: 点击"登录"
    RP->>RP: 构造 authorize 请求<br/>（含 state、nonce、code_challenge）
    RP->>OP: GET /oidc/authorize?client_id=...<br/>&redirect_uri=...&scope=openid<br/>&code_challenge=...
    alt 已有 SSO 会话（iam_sso_session Cookie）
        OP->>OP: 静默认证（prompt=none / sso-login）
    else 无会话
        OP-->>U: 302 跳转登录页（login-web）
        U->>OP: 填写用户名/密码（POST /oidc/login）
        Note over OP: 校验凭证 → 创建 SSO 会话<br/>→ 写入 iam_sso_session Cookie
        alt 多租户用户
            OP-->>U: 返回租户列表<br/>（requiresTenantSelection=true）
            U->>OP: POST /oidc/login/selectTenant 选择租户
        end
    end
    OP-->>RP: 302 回调<br/>redirect_uri?code=授权码&state=...
    Note over RP: 校验 state（防 CSRF）
    RP->>OP: POST /oidc/oauth/token<br/>（code + code_verifier + client 认证）
    OP-->>RP: 返回 {id_token, access_token,<br/>refresh_token, expires_in}
    Note over RP: 校验 id_token 签名/iss/aud/nonce
    RP->>API: 请求业务接口<br/>（Authorization: Bearer access_token）
    API->>API: 校验令牌<br/>（签名/iss/aud/租户/SSO 会话活性）
    API-->>RP: 业务数据
    RP-->>U: 展示已登录页面
```

**要点**：授权码只在"用户已认证"后签发；`state` 防 CSRF；`nonce` 防重放；`code_verifier` 确保只有持有 PKCE 秘密的客户端能换令牌。

### 5.2 免密续登（SSO 静默认证）

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant RPA as 应用 A (已登录)
    participant RPB as 应用 B (待登录)
    participant OP as 认证中心 (OP)

    Note over U,RPA: 用户已登录应用 A<br/>浏览器持有 iam_sso_session Cookie
    U->>RPB: 访问应用 B
    RPB->>OP: GET /oidc/authorize<br/>（prompt=none 或 sso-login）
    OP->>OP: 校验 SSO 会话 Cookie<br/>（Redis 查询 iam:oidc:sso_session:*）<br/>并比对会话 issuer 与请求 issuer
    OP-->>RPB: 302 回调<br/>redirect_uri?code=...（免密直接发码）
    RPB->>OP: POST /oidc/oauth/token
    OP-->>RPB: id_token + access_token
    RPB-->>U: 直接进入应用 B<br/>（全程无密码输入）
```

### 5.3 client_credentials（服务账号机器凭证）

```mermaid
sequenceDiagram
    autonumber
    participant SVC as 调用方服务 (RP)
    participant OP as 认证中心 (OP)
    participant API as 目标业务 API

    SVC->>OP: POST /oidc/oauth/token<br/>（grant_type=client_credentials<br/>client_secret / private_key_jwt）<br/>+ resource（必填，恰好一个）+ scope（可选）
    OP->>OP: 校验凭据 → resource → scope → CheckUsable（app-bound）→ groups
    OP-->>SVC: access_token（sub=sa:<iam_user.id>、client_id=sa_<id>、<br/>token_profile=resource_client_credentials、typ=at+jwt、aud=resource.audience、scope、groups；exp-iat=900）
    SVC->>API: 请求业务接口<br/>（Authorization: Bearer access_token）
    API->>API: 本地验签 + HasScope/HasGroup 授权判定
    API-->>SVC: 业务数据
```

> 机器 token 唯一入口是服务账号的 `grant_type=client_credentials`：`client_id=sa_<iam_user.id>`，凭据为 `client_secret` 或 `public_key`（private_key_jwt）；`resource` 必填且恰好一个（`iam_api_resource.audience`）；`scope` 必须是授权子集（空合法，只证明身份）；TTL 900 秒、无 refresh token；停用/撤销对新令牌立即生效，已签发令牌最多再活 900 秒。

### 5.4 刷新令牌轮换

```mermaid
sequenceDiagram
    autonumber
    participant RP as 业务应用
    participant OP as 认证中心 (OP)

    Note over RP: access_token 接近过期
    RP->>OP: POST /oidc/oauth/token<br/>（grant_type=refresh_token<br/>+ refresh_token）
    OP->>OP: 校验刷新令牌哈希、有效期、scope 还原
    OP-->>RP: 新 access_token<br/>+ 新 refresh_token（轮换）
    Note over RP,OP: 旧 refresh_token 作废；<br/>登出/全局登出时按 person 吊销全部
```

---

### 5.5 MCP 用户委托授权（资源 profile）时序

与 §5.1 的旧 OIDC 授权码流程**共用平台 issuer 与登录会话**，但目标、令牌与同意入口不同：客户端以 RFC 8707 的 `resource` 指定唯一资源，AS 在用户同意后签发 `aud`=该资源、`token_profile=resource_delegated` 的 access token（**无 ID Token**）；资源服务器用 `sdk/rp` 的 `ResourceVerifier` 只接受该 profile（§3.4.1）。

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户浏览器
    participant C as MCP 客户端
    participant RS as MCP 资源服务器
    participant OP as 平台 issuer（/oidc）
    participant CP as 同意页（login-web /login/consent）

    C->>RS: 无令牌调用
    RS-->>C: 401 + WWW-Authenticate（resource_metadata → RFC 9728 PRM）
    C->>RS: GET /.well-known/oauth-protected-resource（资源服务器发布）
    RS-->>C: authorization_servers=[平台 issuer]，resource=资源 URI
    C->>OP: GET /.well-known/oauth-authorization-server/oidc（或 OIDC Discovery）
    C->>U: 打开 /oidc/authorize?resource=…&code_challenge_method=S256&…
    U->>OP: GET /oidc/authorize（复用既有 iam_sso_session；无会话 → error=login_required）
    OP->>OP: 校验唯一 resource / 无 openid / S256 / 客户端 opt-in 或 CIMD / 实时准入
    OP-->>U: 302 {FrontendLoginURL}/consent?consent_token=…
    U->>CP: 打开同意页
    CP->>OP: GET /oauth/resource/consent?consent_token=…（JSON 上下文，不消费）
    U->>CP: 同意 / 拒绝
    CP->>OP: POST /oauth/resource/consent {consentToken, decision}
    OP->>OP: GETDEL 消费 token；校验会话/授权事务；approve 事务写 grant（version+1、scopes 并集）并签发 code
    OP-->>CP: {continueURL}（approve: code+state+iss；deny: error=access_denied+state+iss）
    CP-->>U: 整页跳转 continueURL
    U-->>C: redirect_uri?code=…&state=…&iss=…
    C->>OP: POST /oidc/oauth/token（authorization_code + code_verifier + resource）
    OP->>OP: 事务内锁 grant：status=active、version=快照、实时准入；消费 code，写 access/refresh
    OP-->>C: access_token（typ=at+jwt, token_profile=resource_delegated, aud=资源）+ refresh_token
    C->>RS: Authorization: Bearer access_token
    RS->>RS: rp.ResourceVerifier 本地验签（typ/token_profile/iss/唯一 aud/tenant_id/user_id/scope）+ 业务授权
    RS-->>C: 200 / 401（令牌无效）/ 403（scope / 业务不允许）
    C->>OP: POST /oidc/oauth/token（refresh_token + resource）
    OP->>OP: 轮换 refresh；重新核对 grant version/status、成员/订阅/应用/资源/scope
    OP-->>C: 新 access_token + 新 refresh_token；旧 refresh 再用即 invalid_grant 并撤销刷新族
    C->>OP: POST /oidc/revoke（client_id + token）
    OP-->>C: 200（撤销刷新族 / access 存根；离线 JWT 最晚 exp ≤900s 失效）
```

**关键规则**（接入细节见 [application-integration-guide.md](application-integration-guide.md) §14）：

- **授权请求**：`response_type=code`、`client_id`、`redirect_uri`、`scope`（至少一个资源 scope；要 refresh 加 `offline_access`）、`state`、`resource`（**恰好一个非空**、精确匹配目录 `audience`）、`code_challenge` + `code_challenge_method=S256`。缺/空/重复/多值 `resource`、`openid`+`resource`、非 S256 均在进入登录/同意前拒绝（错误 3xx 回已登记 redirect，带 `error`/`state`/`iss`；不可信 redirect 直接 4xx 不重定向）。
- **会话与同意**：资源 profile 复用既有 `iam_sso_session`；当前装配的适配器未设置登录跳转（`LoginURL` 为空），无有效会话或未选定租户时直接 `error=login_required` 302 回已登记 redirect（带 `state`/`iss`），客户端需先用既有登录页建立 SSO 后再发起授权。每次资源授权都需要显式同意（不存在自动复用旧同意的静默通过；`prompt=none` → `consent_required`）。浏览器先落到 `{FrontendLoginURL}/consent?consent_token=…`（默认 `/login/consent`），页面用同源 JSON API `GET/POST /oauth/resource/consent` 读取上下文并提交 `{consentToken, decision}`；`consentToken` 一次性（POST 时 `GETDEL`）、绑定当前 SSO 会话 + 授权事务 + scope 快照，TTL 5 分钟；页面只能 `approve`/`deny`，不能扩 scope；拒绝不写 grant（返回 `error=access_denied`）。
- **准入实时**：授权前、同意页加载/提交、换码、刷新都重新检查资源（`resource_kind=mcp`、`status=enable`、`verification_status=verified`、绑定应用合规）、使用租户 active、成员 active、租户订阅（归属租户自用免订阅）、应用准入（`application.CheckUsable`：应用∧租户订阅∧用户准入）、资源 scope 目录（`请求 scope ⊆ grant.scopes ⊆ 当前启用资源 scope ∪ {offline_access}`）。
- **令牌**：资源 access token 见 §3.4.1；`refresh` 必须携带 `resource`（唯一、精确）；scope 只能收窄不能扩大；refresh 轮换、重用检测（撤销整个刷新族）；grant 撤销/版本变化、成员/租户/订阅/应用准入/资源/scope 任一失效 → `invalid_grant`；刷新不 fallback 旧 OIDC。

---

## 6. 令牌生命周期（状态图）

```mermaid
stateDiagram-v2
    [*] --> Active: 签发<br/>（授权码/刷新/客户端凭证）
    Active --> Active: 刷新令牌轮换<br/>（旧令牌作废）
    Active --> Expired: 超过 TTL<br/>（access 900s / id 10min / refresh 30d）
    Active --> Revoked: 主动吊销（/revoke）
    Active --> Revoked: 自然人级登出<br/>（/v1/auth/logout：全部 issuer）
    Active --> Revoked: RP 发起登出<br/>（/oidc/end_session：按请求 issuer）
    Active --> Revoked: 反向通道登出<br/>（SLO：撤销 SSO 会话 + refresh）
    Expired --> [*]
    Revoked --> [*]
```

**本系统令牌失效策略**：

- **Access Token**：JWT 无状态，靠**短 TTL**（默认 900s，客户端可配置）自然过期；业务 API 每次请求还校验 **SSO 会话活性**（`HasActiveSession`），实现登出后近乎即时失效；
- **Refresh Token**：库中存 SHA-256 哈希，支持轮换、按 person 批量吊销；
- **ID Token**：10 分钟短生命周期，主要用于前端身份展示。

**MCP 资源委托授权的状态与撤销**（独立于旧 OIDC 的 SSO 会话 / SLO 链路）：

| 状态对象 | 关键字段 | 生命周期 |
|---|---|---|
| 授权（同意）`iam_oauth_grant` | `status=active/revoked`、`version`（单调 +1）、`scopes`（并集）、`revoked_by`、`revoked_at` | 同意 / 重新同意 / 范围变更 / 撤销都 `version+1`；撤销 `status=revoked`；重新同意复用同一行并回 `active`；任何 version 变化后旧 refresh 族立即 `invalid_grant` |
| 授权码 `iam_oauth_auth_code` | `active=enable/disable`、`expires_at` | 换码成功即置 `disable`（重放 → `invalid_grant` 且撤销刷新族）；过期即废 |
| access token 存根 `iam_oauth_access_token` | 签名摘要、`expires_at`、`grant_id`、`request_id` | 签发即存摘要；RFC 7009 撤销或 grant 撤销时删除；JWT 本体离线有效到 `exp`（≤900s） |
| refresh token `iam_oauth_refresh_token` | `active=enable/disable`、`expires_at`、`grant_id`、`request_id` | 默认 30 天；每次刷新轮换旧 token 置 `disable`；重用 / 撤销 → 同 `request_id` 刷新族全部 `disable`（表无 `tenant_id`，经 `grant_id` 回查租户） |

> 资源 profile 的撤销走 grant 管理面 / RFC 7009，不随旧 OIDC 的 `/v1/auth/logout`、`/oidc/end_session`、back-channel logout 自动撤销；接入方不要把旧 OIDC SLO 当作 MCP 授权撤销手段。

---

## 7. 单点登出（SLO）

### 7.1 两级登出

```mermaid
flowchart TB
    subgraph 登出路径
        A["用户在某应用点击登出"] --> B["前端登出<br/>RP-Initiated Logout<br/>（end_session / 本地清除）"]
        A --> C["反向通道登出<br/>Back-Channel Logout<br/>（服务端到服务端通知）"]
    end
    B --> D["清理本地令牌"]
    C --> E["OP 撤销 SSO 会话<br/>+ 对应的 Refresh Token"]
    E --> F["异步通知各 RP 的<br/>back_channel_logout_uri"]
    F --> G["各 RP 按 sid 作废本地会话"]
```

- **前端登出（Front-Channel）**：用户在应用 A 点击登出 → 调用 OP 登出端点 → OP 清除 SSO 会话 Cookie 并撤销中心会话与令牌（撤销范围由入口决定，见 §7.3）→ 其他应用下次请求因会话已撤销而被拒绝（请求粒度即时生效）。
- **反向通道登出（Back-Channel Logout，又称"背信道登出"，标准 SLO）**：认证中心**不经用户浏览器、直接在服务端**向所有「登记过令牌」的 RP 的 `back_channel_logout_uri` 异步发送签名的 **logout_token**，RP 校验后按 `sid` 作废本地会话——**即使其他应用页面未刷新也能被登出**。

### 7.2 反向通道登出时序

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant RPA as 应用 A（OP 已登记其令牌）
    participant OP as 认证中心 (OP)
    participant Q as Redis 登出队列<br/>iam:oidc:slo_queue
    participant W as logoutWorker（OP 进程内）
    participant RPB as 应用 B

    U->>RPA: 点击"退出登录"
    RPA->>OP: 调用登出端点<br/>（携带 id_token_hint 或会话）
    OP->>OP: 撤销 SSO 会话<br/>（iam:oidc:sso_session:*）<br/>并吊销对应的 refresh_token
    OP->>Q: 入队 back-channel 通知任务<br/>（含 client_id、sid、通知地址）
    Q->>W: 消费任务
    W->>RPB: POST {back_channel_logout_uri}<br/>（Body: logout_token，RS256 签名）
    RPB->>RPB: 校验 logout_token（iss/aud/sid）<br/>→ 作废本地会话
    W-->>OP: 通知成功 → 删除登记（幂等）
    U->>RPB: 刷新应用 B
    RPB-->>U: 已被登出，跳转登录页
```

> `logout_token` 的 `iss` 是 **OP 的静态（中央）issuer**，与用户从哪个租户域登录无关；接收端用静态 issuer 校验（见 §7.3）。

### 7.3 登出与 issuer：撤销范围由入口决定

```mermaid
flowchart TB
    L["用户登出"] --> L1["POST /v1/auth/logout<br/>自然人级：跨全部 issuer / 租户"]
    L --> L2["POST /v1/auth/logoutAll<br/>D 租户域拒绝（业务码 110017）"]
    L --> L3["/oidc/end_session<br/>按请求 issuer 收敛"]
    L1 --> R["服务端撤销 SSO 会话 + refresh token<br/>并入队反向通道登出通知"]
    L2 --> R
    L3 --> R
    R --> BC["反向通道登出<br/>POST /oidc/bc-logout/platform 或 /tenant<br/>logout_token.iss = 静态 issuer"]
```

| 入口 | 撤销范围 | 在 D 租户域上 |
|---|---|---|
| `POST /v1/auth/logout` | **自然人级**：跨该 person 的全部 issuer / 租户撤销 refresh token + SSO 会话，并按登记入队反向通道登出通知 | 允许，不做 issuer 限制 |
| `POST /v1/auth/logoutAll` | 请求 issuer 非空且不等于配置的中央 issuer 时**拒绝**（业务码 `110017`，HTTP 200）；否则等同 `logout` | **拒绝**，返回 `110017` |
| `GET/POST /oidc/end_session` | RP 发起的协议登出：**按请求 issuer** 收敛——只撤该 issuer 的 SSO 会话与该 issuer 的 refresh；请求 issuer 为空（中央 / 未解析）时退化为自然人级 | 允许，只影响该租户域 |

- **`110017` 是业务错误码**（HTTP 200 + 信封 `code`），不是 HTTP 410。语义是「D 租户域不承担跨 issuer 的全局登出」。
- **跨域登录态不共享**：`iam_sso_session` cookie 在不配置 `oidc.cookieDomain` 时是 **host-only**，平台域与各 D 域各自持有自己的会话 cookie；即便 cookie 出现在别的域，会话记录的 issuer 与请求 issuer 不一致也会被拒绝。所以「一处登出、处处登出」靠**服务端撤销 + 请求粒度会话活性校验 + 反向通道登出通知**，不靠共享 cookie。
- **反向通道登出按 client 分两条接收路由，不按 issuer 分发**：OP 侧内置应用注册的接收端是 `POST /oidc/bc-logout/platform` 与 `POST /oidc/bc-logout/tenant`，分别对应内置 client `platform_admin_web` 与 `tenant_admin_web`；两条路由校验的期望 `iss` 恒为配置的静态（中央）issuer。发送端签发 `logout_token` 用的也是该静态 issuer——通知里的 issuer 不随「用户从哪个租户域登录」变化。RP 自建接收端时，`WithIssuer` 填**自己注册 client 时用的那个 issuer**。

---

## 8. 安全要点

```mermaid
flowchart LR
    S1["HTTPS 全链路"] --> S["安全基线"]
    S2["redirect_uri 白名单精确匹配"] --> S
    S3["state / nonce 防 CSRF 与重放"] --> S
    S4["PKCE (S256) 防授权码拦截"] --> S
    S5["JWT 仅 RS256，校验 iss/aud"] --> S
    S6["密钥 fail-closed：生产必须显式配置"] --> S
    S7["令牌/密钥库中只存哈希"] --> S
    S8["Cookie Secure + SameSite 策略"] --> S
    S9["issuer 隔离：client / 授权码 / 会话按 issuer 划命名空间"] --> S
    S10["token_profile 双向隔离 + typ/唯一 aud"] --> S
    S11["同意入口严格 CORS/Origin + 一次性 consentToken"] --> S
    S12["CIMD 信任域 + SSRF 防护 + 失败即拒"] --> S
    S13["loopback 仅资源 profile 公共客户端 + IP literal + S256"] --> S
```

| 措施 | 说明 | 本系统落地 |
|---|---|---|
| HTTPS | 生产必须全链路 HTTPS，令牌不落明文 | 配置 `cookieSecure: true` |
| redirect_uri 校验 | 回调地址必须精确命中注册白名单 | authorize 静默认证前校验回调归属 |
| state / nonce | 防 CSRF / 防令牌重放 | 前端 OIDC SDK 自动生成 |
| PKCE | S256 挑战码，杜绝授权码拦截 | 协议层 `CodeMethodS256: true`，客户端可强制 |
| 签名算法白名单 | 拒绝 HS256 等对称算法混淆 | 校验仅允许 `RS256` |
| iss / aud 校验 | 防止跨 issuer / 跨客户端串用令牌 | RP 中间件 `WithOIDCIssuer` / `WithOIDCAudiences`；多 issuer 时按 `iss` 取对应 JWKS（见 §3.7） |
| issuer 命名空间隔离 | 同一 OP 多 issuer 时，client、授权码、会话互不串用 | 唯一键 `(issuer, code)`、授权码键 `iam:oidc:auth_code:{issuer}:{code}`、会话记录并比对 issuer |
| 会话 cookie 作用域 | 跨域不共享登录态 | `iam_sso_session` 默认 host-only（未配 `oidc.cookieDomain`），各域各自登录 |
| 密钥管理 | 非开发环境未配置密钥直接启动失败 | 签名/加密密钥 fail-closed |
| 令牌存储 | 刷新令牌、客户端密钥只存 SHA-256 哈希 | `pkg/credential.HashSecret`；资源 profile 的授权码 / refresh token 只存摘要，access token 存签名摘要 |
| 令牌 profile 隔离 | 同 issuer / 同密钥 / 同 aud 也不能把旧令牌或服务账号令牌当资源令牌用，反之亦然 | `token_profile`（缺省=legacy、`resource_delegated`）+ header `typ=at+jwt` + 唯一 `aud`；`sdk/rp` 默认 legacy、`ResourceVerifier` 只收 `resource_delegated`；未知 profile fail-closed |
| 同意入口隔离 | 同意页与 `/oidc/*` 的宽 CORS 分开；跨站、重放、会话错配、scope 篡改全部拒绝 | 独立路由 `/oauth/resource/consent` + 严格 Origin（同源或 `resourceConsentAllowedOrigins` ∪ `FrontendLoginURL` origin）+ `Sec-Fetch-Site` 兜底；`consentToken` 一次性（GETDEL）绑定 SSO 会话 / 授权事务 / scope 快照、TTL 5 分钟；页面仅 `approve`/`deny`；`openid`+`resource` 拒；缺/多 `resource` 拒 |
| 资源授权准入 | 资源、租户、成员、订阅、应用准入、scope 任一失效都不能签发 / 续期 | 授权前、同意页加载/提交、换码、刷新实时校验；失效 → `invalid_grant`（资源不可用 → `invalid_target`）；`version` 与行锁保证撤销/轮换互斥 |
| CIMD 安全 | 不能任意 URL 拉元数据、不能自授权限 | 仅公网 HTTPS；`iam_oauth_trust_domain(purpose=cimd,status=enable)` 精确/`*.` 子域；SSRF 防护（拒绝私有/回环/保留地址、禁重定向、5s、5 KiB、默认 5 分钟缓存）；`client_id` 必须等于 URL、`token_endpoint_auth_method=none`；失败即拒不回落过期缓存；资源/scope 只认目录；旧 OIDC 另有 `iam_oauth_cimd_policy` 绑定与交集 |
| loopback 边界 | 原生公共客户端可动态端口，但不能被旧 OIDC / 机密客户端借用 | 仅资源 profile 公共客户端；`127.0.0.1`/`[::1]` IP literal、http、path 精确、动态端口、无 userinfo/fragment、强制 S256；`localhost`/其它 127/8/公网 http 拒绝；旧 OIDC 精确匹配 |
| 撤销实效 | 在线立即拒，离线 JWT 有界 | 撤销 grant 或 RFC 7009：刷新族 disable、access 存根删除、内省 `active:false`；已签发离线 JWT 最晚到 `exp`（≤900s）失效；旧 OIDC SLO 不撤销资源 grant |

### 8.1 已知边界与未覆盖（当前实现）

- **旧 OIDC 的 ID Token 与旧 access token 未按 `token_use` 迁移**：旧链路仍依赖 `iss`/`aud`/`typ` 的组合与受众区分（本系统新资源令牌已用 `token_profile` 显式区分）；不要把旧 access token 或 ID Token 送进 MCP 资源校验。
- 一次授权只支持**一个** `resource`（不做同请求多受众）；`openid` + `resource` 不双发令牌，需要用户身份时走既有旧 OIDC 登录。
- 不做 DCR（动态客户端注册）、工具级权限、per-client 同意页 URL、按租户/自定义域各一份 MCP issuer；CIMD 的 `private_key_jwt` 与额外 native redirect 形态不在本期范围。
- 资源 profile 只挂在**平台 issuer**（公共 gateway / 平台部署）；D 租户自定义域与 D 专用实例不提供；旧 OIDC 的 CIMD 策略绑定（`iam_oauth_cimd_policy`）与资源 profile 的 CIMD 信任域相互独立。
- 资源令牌不携带 `groups`；租户内角色 / 工具级授权由业务端根据 `tenant_id`/`user_id`/`scope` 自行判定。
- 真实第三方 MCP 客户端、原生桌面/CLI 的 loopback 实机、公网 CIMD 文档的兼容性以实际接入联调为准，不在本文作已验证承诺。

---

## 9. 术语速查

| 术语 | 英文 | 说明 |
|---|---|---|
| 单点登录 | SSO | 一次认证，多应用免密通行 |
| 单点登出 | SLO | 一处登出，处处登出 |
| 授权服务器 | Authorization Server / OP | 认证用户、签发令牌 |
| 依赖方 | Relying Party / Client / RP | 接入认证的业务应用 |
| 身份提供商 | Identity Provider / IdP | 提供身份认证的机构/系统 |
| 资源服务器 | Resource Server | 承载受保护 API 的服务 |
| 授权码 | Authorization Code | 授权后回传的一次性凭证 |
| 访问令牌 | Access Token | 访问 API 的短期凭证 |
| ID 令牌 | ID Token | 携带用户身份声明的 JWT |
| 刷新令牌 | Refresh Token | 换取新访问令牌的长期凭证 |
| 声明 | Claim | 令牌中关于主体的键值信息 |
| 范围 | Scope | 请求的权限范围 |
| 公钥集合 | JWKS | JSON Web Key Set，验签公钥 |
| 挑战码 | PKCE code_challenge | 防止授权码被拦截的证明 |
| 发现端点 | Discovery | `.well-known/openid-configuration` 元数据 |
| 反向通道登出（又称背信道登出） | Back-Channel Logout | 认证中心在服务端直接通知各 RP 登出的机制 |
| 会话标识 | sid | SSO 会话 ID，用于登出关联 |
| 签发者标识 | issuer / `iss` | 令牌的签发者标识，决定端点基址、JWKS 归属与精确匹配对象；本系统有中央 issuer 与每租户 D issuer 两种 |
| 中央（平台）issuer | central issuer | 配置项 `oidc.issuer` 的取值，服务平台控制台、平台 API、目录 API 与 M2M |
| D 租户 issuer | dedicated issuer | `https://<归一化域名>/oidc`，由租户 primary 域名派生，服务该租户域下的登录与 D 控制台；不承载 MCP 资源 profile |
| MCP | Model Context Protocol | 面向模型/代理工具调用的协议；MCP 资源服务器用 OAuth 授权流程取得用户委托令牌 |
| 资源指示器 | `resource` / RFC 8707 | 授权/令牌请求中的唯一资源规范 URI，成为资源 access token 的唯一 `aud`；字节精确匹配、缺/多/重复拒绝 |
| 令牌 profile | `token_profile` | access token 的签发 profile：旧 OIDC/服务账号无该 claim（legacy）；MCP 资源令牌显式 `resource_delegated` |
| 资源委托令牌 | `resource_delegated` / `at+jwt` | `token_profile=resource_delegated` 的 access token：`typ=at+jwt`、唯一 `aud`=资源、`sub=person:<id>`、非空 `tenant_id`/`user_id`/`scope`、TTL ≤900s |
| RFC 8414 元数据 | Authorization Server Metadata | `/.well-known/oauth-authorization-server/oidc`，与平台 OIDC Discovery 同字节；仅平台 issuer |
| RFC 9207 `iss` | Authorization Response Issuer Identification | 授权响应（成功/错误）回传 `iss`，客户端用于防 mix-up；平台 issuer 全路径携带 |
| CIMD | Client ID Metadata Document | HTTPS URL 形式的 `client_id`；资源 profile 公共客户端按信任域解析并缓存，无 secret、强制 S256；旧 OIDC 需 `iam_oauth_cimd_policy` 绑定 |
| loopback redirect | RFC 8252 | 资源 profile 公共客户端可用 `http://127.0.0.1:<port>/<path>` 或 `http://[::1]:<port>/<path>`（动态端口、path 精确、S256）；旧 OIDC 不适用 |
| 同意令牌 | `consentToken` | 同意入口一次性令牌（TTL 5 分钟、POST GETDEL），绑定会话 / 授权事务 / scope 快照 |
| PRM | Protected Resource Metadata（RFC 9728） | 资源服务器发布的元数据（`authorization_servers=[平台 issuer]`），IAM 不托管 |
| grant / version | 资源授权记录 | `iam_oauth_grant` 唯一键 + 单调 `version`；同意/范围变化/撤销 `+1`，换码/刷新核对快照，过期即 `invalid_grant` |

> 更多与本系统强相关的术语（租户、自然人、应用、OAuth 客户端、连接器、服务账号凭据等）见 [glossary.md](glossary.md)。
