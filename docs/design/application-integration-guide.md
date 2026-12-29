# 应用接入指南（Application Integration Guide）

> 本文指导**业务应用（RP）与 MCP 资源服务器**如何接入 Ark IAM，实现：OIDC 登录（SSO）、令牌校验、单点登出（SLO）、机器凭证（服务账号 client_credentials）、只读目录查询，以及 **MCP 资源服务器接入（用户委托授权，§14）**六种能力。
>
> **先选路径**：目标项目已支持 OIDC → 路径 A（页面配置，不写代码）；新项目或不支持 OIDC → 路径 B（代码开发接入）；**MCP 资源服务器（用户委托授权）→ 路径 C，直接看 §14**（与 A/B 的 OIDC RP 接入分开）。见 §1.1。
>
> 前置阅读：[sso-oidc-concepts.md](sso-oidc-concepts.md)（协议概念）、[system-design.md](system-design.md) §6（接入流程概览）、[`sdk/README.md`](../../sdk/README.md)（RP 侧 OIDC SDK，本文的参考实现）。
>
> RP 侧 OIDC 能力的**唯一事实源**是独立 module `sdk`（其中契约部分独立为最底层 module `contract`，即 claim/Identity/验签接口/目录 DTO；`sdk/rp` 提供验签/M2M/登出/目录客户端并实现 `contract` 的接口）。`contract` 与 `sdk/rp` 框架无关，只依赖标准库与 `jwt/v5`，本仓内置应用与外部应用用的是同一份实现。
>
> 实战案例：[rustfs-integration-case.md](rustfs-integration-case.md) —— 接入一个**代码不可改、自带权限模型、只支持单向 SLO** 的存量第三方应用（RustFS）时的完整走查与踩坑记录；[headlamp-integration-case.md](headlamp-integration-case.md) —— 服务端 Web 应用（BFF、机密客户端）接 OIDC，并把 `groups` 映射为 Kubernetes RBAC 的走查。本文给通用步骤，两篇案例给案例特有的判断与实测值。

---

## 目录

1. [接入总览：两条接入路径](#1-接入总览)
2. [前置准备](#2-前置准备)
3. [创建应用与 OAuth 客户端](#3-创建应用与-oauth-客户端)
4. [前端接入：授权码 + PKCE](#4-前端接入授权码--pkce)
5. [后端接入：令牌校验中间件](#5-后端接入令牌校验中间件)
6. [服务账号机器凭证（client_credentials）](#6-服务账号机器凭证client_credentials)
7. [只读目录 API 接入（M2M）](#7-只读目录-api-接入m2m)
8. [单点登出（SLO）接入](#8-单点登出slo接入)
9. [验收清单](#9-验收清单)
10. [常见问题（FAQ）](#10-常见问题faq)
11. [形态 2：把 IAM 装配进单个进程](#11-形态-2把-iam-装配进单个进程)
12. [前端组件接入（@morehao/ark-iam-react 门面包）](#12-前端组件接入morehaoark-iam-react-门面包)
13. [接入方自定义登录页（loginPageURL）](#13-接入方自定义登录页loginpageurl)（含 13.6 无应用准入提示页、13.7 登出落地页）
14. [MCP 资源服务器与用户委托授权（resource_delegated）](#14-mcp-资源服务器与用户委托授权resource_delegated)

---

## 1. 接入总览

### 1.1 两条接入路径：先看目标项目是否已支持 OIDC

接入分两条 OIDC 路径，先对号入座：**路径 A** 是已经支持 OIDC 的现成应用，只做页面配置、不写代码；**路径 B** 是新项目或不支持 OIDC 的项目，需要写接入代码。两条路径**共用** §2–§3（在 IAM 建应用、OAuth 客户端与密钥）和 §3.5（订阅 → 授权 → 准入）。
>
> **MCP 资源服务器是另一条独立路径（路径 C，§14）**：它不接 OIDC 登录、不把 ID Token 或旧 OIDC access token 当 API 凭证；资源验签缺省只接受平台 issuer 签发的 `token_profile=resource_delegated` access token（要接服务账号须逐资源显式 `WithAcceptedTokenProfiles(resource_delegated, resource_client_credentials)` opt-in；内置 `/mcp/v1` 已显式接受两者）。不要把它当成 §4–§8 的变体。

```mermaid
flowchart TD
    Q{"目标项目已支持 OIDC 吗？"}
    Q -->|"是：Headlamp / Gitea / RustFS ……"| A["路径 A：页面配置，不写代码<br>§3 在 IAM 建应用与客户端<br>→ §3.5 订阅 / 授权 / 准入<br>→ 在目标应用管理页填 OIDC 参数"]
    Q -->|"否：新项目 / 不支持 OIDC"| B["路径 B：代码开发接入<br>§4 前端授权码 + PKCE（含 §4.3 服务端 Web / BFF）<br>§5 后端验签 · §6 机器凭证 · §7 目录 · §8 SLO"]
```

| 对比 | **路径 A：现成支持 OIDC 的项目** | **路径 B：新项目 / 不支持 OIDC 的项目** |
|---|---|---|
| 是否写代码 | 不写：操作 ark-iam 与**目标应用自己的管理页** | 写接入代码并发布 |
| 典型对象 | Headlamp、Gitea、RustFS | 自研 Web 前端、业务后端、开放 API |
| 在 ark-iam 做什么 | 建应用 + OAuth 客户端（§3）→ 订阅、授权/准入（§3.5）→ 记录 issuer / client_id / secret / 回调地址 | 一样（§3、§3.5） |
| 在目标项目做什么 | 在它自己的 OIDC / SSO 配置页填 issuer、client_id、client_secret、redirect_uri、scope、groups claim 名 | 接 OIDC 客户端库或 SDK：SPA（§4.1）或 BFF（§4.3）→ 后端验签（§5）→ SLO（§8） |
| 例子 / 下一步 | 看下面「路径 A」→ [Gitea](gitea-integration-case.md) / [RustFS](rustfs-integration-case.md) / [Headlamp](headlamp-integration-case.md) | 看下面「路径 B」→ 客户端形态选择 → §4 起 |

#### 路径 A：现成支持 OIDC 的应用 —— 页面配置，不写代码

1. **ark-iam 建应用与客户端**（§3）：平台管理台 →「应用接入」→「应用管理」建应用 →「OAuth 客户端」建客户端（`redirectURIs`、`postLogoutRedirectURIs`、`grantTypes`、`defaultScopes`、`requirePKCE`）；机密客户端再创建一次密钥（§3.3，明文只显示一次）。
2. **给租户订阅应用，给成员授权/准入**（§3.5）：平台管理台 →「租户应用」给目标租户订阅；租户管理台 →「角色管理」或用户行操作「应用准入」给成员授权（只做准入不授角色也可以）。订阅后角色模板才会物化到租户；给成员分配角色后，ID token 的 `groups` 才有值。
3. **在目标应用的 OIDC / SSO 配置页填参数**：
   - **Issuer**：`https://<ark-iam 域名>/oidc`（平台 issuer；多租户域见 §1.2）；
   - **Client ID / Client Secret**：客户端的 `code`（如 `headlamp_web`）与 §3.3 的明文（public 客户端不填 secret）；
   - **Redirect URI**：与登记的 `redirectURIs` 逐字符一致；需要「登出回跳」时再把登出回跳地址登记进 `postLogoutRedirectURIs`；
   - **Scopes**：要自动续期加 `offline_access`；下游按组授权时确认它读的是 `groups` 声明（ID token / userinfo）。
4. **按应用补充平台侧配置（如有）**：例如 Headlamp 还要让 kube-apiserver 信任 ark-iam 的 OIDC，并按 `groups` 绑 RBAC —— 见 [Headlamp 案例](headlamp-integration-case.md)。其它应用通常到此即完成。
5. **验收**：首登 → 回跳 → 能访问；需要角色时核对 `groups`；登出回跳正确（§9）。

#### 路径 B：新项目 / 不支持 OIDC 的项目 —— 代码开发接入

在 ark-iam 侧完成同样的 §3 + §3.5 后，按「谁持有令牌 / 谁换码」在下面选一种接入方式，再进 §4–§8 的详细步骤：

```mermaid
flowchart LR
    Q{"谁持有令牌 / 谁换码？"}
    Q -->|"浏览器直连 API：SPA / 移动端"| PUB["public 客户端<br>tokenEndpointAuthMethod=none<br>authorization_code + PKCE（§4.1）"]
    Q -->|"应用后端换码，浏览器只见会话 Cookie"| BFF["confidential 客户端<br>client_secret_basic<br>authorization_code + PKCE（§4.3）"]
    Q -->|"服务到服务，没有用户"| M2M["服务账号 client_credentials 换 token<br>（§6）"]
```

**接入前需明确的问题**：

| 问题 | 影响 |
|---|---|
| **客户端代码会被下发给用户吗？** | 会（浏览器 SPA / 移动端）→ **public 客户端**：`tokenEndpointAuthMethod=none` + 强制 PKCE，**不发密钥**；不会（服务端进程）→ **confidential 客户端**：`client_secret_basic` + 密钥。判据见 [sso-oidc-concepts.md](sso-oidc-concepts.md) §3.6 |
| 应用有前端页面吗？ | 前端用授权码 + PKCE；无前端 → 服务账号 client_credentials（§6） |
| 是自有应用还是第三方应用？ | 来源（`application.source`）：控制台创建恒为 `third_party`；`builtin` 仅由首次初始化引导写入，`first_party` 仅由运维自建产生（**第一方 ≠ 机密客户端**，判据只看代码是否下发） |
| 回调地址是什么？ | `redirect_uri` 必须**精确白名单**（HTTPS 生产必填） |
| 需要免登录串访吗？ | 需要 → 确保与 IAM 同浏览器环境（SSO Cookie 生效） |
| 需要服务端到服务端调用吗？ | 需要 → 申请服务账号 + 凭据（client_secret / public_key）→ §6 |
| 需要展示成员姓名/部门/角色吗？ | 需要 → M2M 机器令牌 + `/v1/rp/directory/*`（§7），**不**复用用户令牌 |

> **部署形态（与接入路径无关）**：本指南面向**外部业务应用**接入已部署的 ark-iam（默认独立部署）。把 IAM 装配进业务进程的「形态 2」仅限 ark-iam 自身、不对外发布，见 §11。

#### 路径 C：MCP 资源服务器（用户委托授权）—— 详见 §14

| 对比 | **路径 C：MCP 资源服务器** |
|---|---|
| 目标 | 让 MCP 客户端以**用户身份**访问某个已登记的 MCP 资源；资源端缺省只接受 `token_profile=resource_delegated` 的 access token（服务账号按显式 `AcceptedTokenProfiles` opt-in） |
| 不做什么 | 不接 OIDC 登录（不用 ID Token 当 API 凭证）；不把旧 OIDC access token / 服务账号 token 当资源令牌；不新建 issuer / JWKS |
| 在 ark-iam 做什么 | 租户登记 MCP 资源与 scope 并启用、验证资源（§14.4）；其他租户订阅资源；预注册客户端设 `allowResourceAuthorization=enable`，或为 CIMD URL 客户端配置 `purpose=cimd` 信任域；用户经同意页授权生成 grant |
| 在业务端做什么 | 发布 RFC 9728 PRM（`authorization_servers=[平台 issuer]`）并返回 401 挑战；用 `sdk/rp.NewResourceVerifierFromJWKS` 做本地验签 + 自己的 scope/业务授权；401/403 语义见 §14.7 |
| 下一步 | 看 §14（客户端/资源/同意流程、Mermaid 时序、验签示例、刷新撤销、已知边界） |

### 1.2 每租户自定义域即 issuer 时的接入事实

> 前提：以下事实对应**承载了 D 租户自定义域**的部署——此时每租户自定义域才作为独立 issuer 出现。v3 起 Host 解析**常开（`oidc.enableHostBinding` 开关已删除）**，拓扑「公共 gateway + D 专用实例」由 `pinnedTenant`/`dedicatedD`/`hostBindingKillSwitch` 决定；只承载 platform/central 的平台部署里，对普通 RP 而言仍只有一个中央 issuer，下述第 2–6 条对纯平台接入方不适用。

平台 issuer 与每个 D（专属）租户的 issuer 是**两套 issuer、同一个 OP**：平台 issuer 取配置项 `oidc.issuer`；D 租户 issuer 固定为 `https://<归一化域名>/oidc`（无端口、无路径），由该租户的 primary 域名派生。租户域名为 alias 时，请求先 302 到 primary 域名，最终落在 primary issuer 上。RP 侧按下面七条事实接入：

1. **issuer / clientId 从 `/config.json` 读，不要硬编码单一 issuer。** 该端点**每次请求按 Host 计算**：命中已启用的控制台绑定时下发绑定的 issuer/clientId，否则下发配置的 issuer 与按来源 Origin/Referer 判定的控制台 clientId（字段与优先级见 §12.3）。多租户场景下，RP 在每个租户域上都应以该域 `/config.json` 的 `issuer` 为准。
2. **同一个 RP 在不同租户域上会看到不同的 `iss`，验签必须按 `iss` 取对应 JWKS。** 每个 issuer 都有各自的 `{issuer}/.well-known/openid-configuration` 与 `{issuer}/keys`，返回的却是**同一组公钥**（同一个 OP、同一套签名密钥）。做法是按 issuer 各建一套 Keys/Verifier（或按 `iss` 索引），`iss` 精确匹配——绝不用 A issuer 的公钥集去验 B issuer 的令牌。
3. **回调地址必须落在对应 client 的 `redirect_uris` 白名单里。** client 的唯一键是 `(issuer, code)`：同一 `code` 在不同 issuer 下各有一行、各有自己的白名单。因此在某个租户域上发起登录并回调，要求该 issuer 下存在该 client 行，且 `redirect_uri` 精确命中该行白名单；平台 issuer 下的白名单不适用于 D issuer。
4. **跨 D 域不共享登录态。** `iam_sso_session` 在不配置 `oidc.cookieDomain` 时是 **host-only** cookie，平台域与各租户域各自保存自己的会话：用户在每个租户域分别登录一次；同一租户域内的多个应用之间仍然免密 SSO。
5. **平台控制台与 D 控制台是两个不同的 client。** 平台控制台用内置 client `platform_admin_web`（平台 issuer）；每个 D 租户自带 client `tenant_console`（该租户 issuer、public + PKCE、回调 `https://<域名>/admin/callback`），由该租户 primary 域名 activate 时自动创建。`/config.json` 按请求来源分别下发对应的 clientId。
6. **平台专属路径只在平台/中央 Host 可达。** `/v1/platform/*`、`/v1/rp/*`、`/install/*` 在 D 租户域上一律 404；只读目录 API（`/v1/rp/directory/*`，§7）属于平台侧的 M2M 能力，请在中央 issuer 的地址上调用。
7. **MCP 资源委托授权只在平台 issuer。** 平台 issuer 同时承载旧 OIDC 与资源 profile（`resource_delegated`）；D 租户 issuer 只承载既有 OIDC：不提供 `/.well-known/oauth-authorization-server/oidc`、不进入资源 profile 路由、不挂 `/oauth/resource/consent`，带 `resource` 的请求不会在该 issuer 上获得资源令牌。资源服务器发布 PRM 时 `authorization_servers` 只填平台 issuer（§14.2）。

```mermaid
flowchart TB
    U["用户浏览器"] -->|"访问 a.tenant-a.com 上的业务应用"| RPA["业务应用（RP）"]
    RPA -->|"GET /config.json（Host=a.tenant-a.com）"| CFG["IAM：issuer=https://a.tenant-a.com/oidc<br>clientId=该 Host 绑定的 client"]
    RPA -->|"引导登录"| OP["同一 OP 的 /oidc/*<br>按请求 Host 解析出该租户 issuer"]
    OP -->|"iss=https://a.tenant-a.com/oidc"| RPA
    RPA -->|"按 iss 校验：取该 issuer 的 /keys<br>（同一组公钥）"| JWT["令牌验签通过"]
    RPA -->|"业务 API 请求"| API["业务后端"]
```

---

## 2. 前置准备

> §2 与 §3 是**两条路径共用**的准备：先在 ark-iam 完成应用、客户端与授权配置；只是「路径 A 不写代码，路径 B 还要继续看 §4–§8」。

1. **IAM 环境可访问**：确定 issuer，例如开发环境 `http://localhost:8081/oidc`（生产为正式域名）。访问 `GET {issuer}/.well-known/openid-configuration` 应返回元数据。
2. **账号**：一个可登录平台管理台（platform-admin-web）的账号，用于创建应用与客户端。
3. **密钥可获取（仅机密客户端）**：`client_secret` 只对**服务端**接入方有意义——创建后只显示一次，库中只存哈希。纯前端（SPA / 移动端）是 public 客户端，**不需要也不应持有密钥**，请跳过此项（判据见 [sso-oidc-concepts.md](sso-oidc-concepts.md) §3.6）。
4. **共享 Redis（可选但推荐）**：需要"登出即失效"的请求粒度校验时，业务后端与 auth 共享同一认证 Redis。

> 提示：平台管理台已提供可视化创建入口；下文同时给出 API 调用方式，便于脚本化/自动化。

---

## 3. 创建应用与 OAuth 客户端

### 3.1 创建应用（Application）

```bash
curl -X POST http://localhost:8082/v1/platform/applications \
  -H "Authorization: Bearer <平台管理员 access_token>" \
  -H "Content-Type: application/json" \
  -d '{
    "code": "my_app",
    "name": "我的业务应用",
    "homepageUrl": "https://my-app.example.com",
    "logoUrl": "https://my-app.example.com/logo.png",
    "ownerTenantID": "<归属租户ID>"
  }'
```

> `code` 即应用编码：**下划线连接**，以小写字母开头，仅含小写字母、数字与下划线（如 `my_app`、`platform_admin`；`AppCodePattern`），连字符/大写会被服务端拒绝。创建入参**不含 `status`**：控制台创建的应用来源固定为 `third_party`、状态固定 `enable`，之后用 `PUT /v1/platform/applications/{appID}` 改状态。
>
> **应用归属（`ownerTenantID`）**：应用归属**唯一租户**（`owner_type=tenant`），该租户才拥有该应用的**菜单维护权**。`ownerTenantID` 必填且须为已存在租户；归属创建后 **immutable**（不可改，改归属=删旧建新）。归属租户的系统管理员在**租户控制台**「菜单管理」页（`/v1/tenant/applications/{appID}/menus`）维护该应用菜单；其他租户订阅使用该应用时菜单只读。若该应用**不需要菜单**（如纯 SSO 接入的 gitea 类应用），建应用后不建任何菜单即可，无需额外配置。
>
> **登录方式配置（`loginMethods`）**：应用可限制允许的登录方式，元素为**组合方式** `username_password` / `email_password` / `phone_password`（`<标识类型>_<password>`；当前仅实现密码组合，验证码 `email_otp` / `phone_otp` 尚未实现且写入会被拒）。create/update 字段 `loginMethods`（省略/`null` 语义见 [api-reference.md](api-reference.md) §5.6）；创建缺省为全部允许，显式 `[]` 为全部关闭，非法值报 `100767`（文案「登录方式配置不合法（当前仅支持 username_password/email_password/phone_password）」）。D（dedicated）租户还可在租户上配置一层 `loginMethods`（同样为组合方式取值；仅 D 可写，非法值报 `100213`），两层取**交集**生效（见 [system-design.md](system-design.md) §5.2）。接入方自定义登录页必须按 `/oidc/login-config` 返回的 `loginMethods` 展示允许的登录方式并据此推导标识类型（§13.3）。

### 3.2 创建 OAuth 客户端（Application Client）

```bash
curl -X POST http://localhost:8082/v1/platform/application-clients \
  -H "Authorization: Bearer <平台管理员 access_token>" \
  -H "Content-Type: application/json" \
  -d '{
    "appID": <上一步返回的 appID>,
    "code": "my_app_web",
    "name": "我的业务应用 Web 端",
    "redirectURIs": ["https://my-app.example.com/callback"],
    "postLogoutRedirectURIs": ["https://my-app.example.com/logged-out"],
    "backChannelLogoutURI": "https://my-app.example.com/oidc/bc-logout",
    "grantTypes": ["authorization_code", "refresh_token"],
    "responseTypes": ["code"],
    "tokenEndpointAuthMethod": "client_secret_basic",
    "requirePKCE": "enable",
    "defaultScopes": ["openid", "profile"],
    "accessTokenTTL": 900,
    "refreshTokenTTL": 2592000,
    "allowResourceAuthorization": "disable"
  }'
# 响应：{"applicationClientID": "<控制台内部主键>", "code": "<OIDC client_id>"}
```

> **MCP 资源 profile 的预注册客户端**：要在本客户端上发起用户委托授权，必须把 `allowResourceAuthorization` 设为 `"enable"`（具名枚举 `enable`/`disable`，**默认 `disable`**）。未 opt-in 的客户端带 `resource` 会被拒 `unauthorized_client`，不会回落旧 OIDC。客户端 `issuer` 仍是**平台 issuer**，不复制第二套 client；`tokenEndpointAuthMethod` 仅 `none` / `client_secret_basic` / `client_secret_post`；资源 profile 对所有客户端强制 S256 PKCE（不依赖 `requirePKCE` 列）。CIMD URL 客户端不在这里创建（§14.3）；旧 OIDC 的 CIMD 策略绑定在平台台 `POST /v1/platform/oauth-cimd-policies` 配置（§14.3）。

> **客户端编码（`code`，即 OIDC `client_id`）是创建时的必填入参**：小写字母开头，**仅含小写字母与下划线**
> （`model.ClientCodePattern`，`^[a-z][a-z_]*$`——不允许数字，禁连字符），前端表单与后端 service 各校验一份，
> 非法值由 service 拒绝并返回业务错误码 `100822`（HTTP 200，错误码在响应体 `code` 字段）。**自建客户端创建后可改**（`ApplicationClientUpdateReq.code`，改名后该 RP 需同步自己的
> `client_id`，其旧令牌按新 aud 失效）；**内置客户端只读**（报 `100823`）。把它填到 RP 配置的 `client_id`（§4.1）。
> 注意两套「编码」规则刻意不同：**应用编码**（`application.code`）受 `AppCodePattern` 约束（允许数字，
> 如 `my_app_2`；自建应用可改、内置应用只读报 `100749`）；**客户端编码**受 `ClientCodePattern` 约束
> （内置客户端为 `platform_admin_web` / `tenant_admin_web`）。
> 由于 `client_id` 同时是令牌 audience，内置客户端编码必须与网关 aud 白名单、前端默认值保持一致
> （前两者已统一引用 `pkg/model` 的 `SeedBuiltinClient*` 常量）。

> **客户端按 `(issuer, code)` 唯一**：`application_client` 有 `issuer` 列，唯一键是 `(issuer, code)`——同一 `code` 可在不同 issuer 下各有一行，各自持有 `redirect_uris` 白名单、PKCE 策略与 aud。`issuer` 由服务端取创建请求所在 issuer 写入（不接受 body 传入），创建后不可变。平台控制台创建的客户端绑定平台 issuer；D 租户控制台的 `tenant_console` 由该租户 primary 域名 activate 时自动创建、绑该租户 issuer。多租户域接入的后果见 §1.2。

| 参数 | 建议值 | 说明 |
|---|---|---|
| `grantTypes` | `["authorization_code","refresh_token"]` | 前端应用标准组合 |
| `responseTypes` | `["code"]` | 授权码模式 |
| `tokenEndpointAuthMethod` | `client_secret_basic` | 机密客户端（服务端）；**纯前端 SPA / 移动端必须 `none` + `requirePKCE: enable`，且不发密钥**——判据见 [sso-oidc-concepts.md](sso-oidc-concepts.md) §3.6 |
| `requirePKCE` | `enable` | 生产建议强制 PKCE；公共客户端（`none`）**必须**开启。取值是字符串 `enable` / `disable`，**不是 JSON 布尔** |
| `redirectURIs` | 精确到路径 | 白名单校验，**多一个字符都不匹配** |
| `backChannelLogoutURI` | 指向自己的接收端点 | 用于 SLO（见 §8） |
| `allowResourceAuthorization` | `disable`（默认） / `enable` | 仅 MCP 资源 profile：预注册客户端 opt-in；不影响旧 OIDC 的 `grantTypes`/`requirePKCE`/`redirectURIs`，也不影响 `client_credentials` |

> ⚠️ 同类的开关字段（`requirePKCE` / `requireAuthTime` 等）都是 `enable` / `disable` 枚举：JSON 里传 `true` 会因类型不匹配而绑定失败，不是「打开」的意思。

### 3.3 创建客户端密钥（**仅机密客户端**；public 客户端跳过本节）

> 是否属于机密客户端见 [sso-oidc-concepts.md](sso-oidc-concepts.md) §3.6 的决策表：
> 纯浏览器 / 移动端是 **public 客户端，不发也不需要密钥**（规范禁止，且密钥随 bundle 公开）。

```bash
curl -X POST http://localhost:8082/v1/platform/application-clients/{applicationClientID}/secrets \
  -H "Authorization: Bearer <token>" -H "Content-Type: application/json" \
  -d '{"name": "prod-key"}'
# 响应字段 secret（明文）只显示一次，妥善保存；列表仅回显 valuePrefix，库中仅存哈希
```

### 3.4 授权声明契约：`groups`（角色编码）

IAM 通过 **ID token 的 `groups` 声明**把"用户在本租户内拥有哪些角色"交给下游系统自己翻译成权限。这是一份**按应用隔离**的契约，对接时必须先理解三件事：

1. **作用域 = 应用**：`groups` 只包含"**本次登录所用客户端所属应用**"下的角色编码（`application_client.app_id`）。
   同一租户里其它应用的角色**不会**出现在声明里——否则任何应用里造一个同码角色都会命中你的策略命名空间。
2. **值是角色编码（`role.code`）**：小写字母开头，仅含小写字母/数字/下划线（`^[a-z][a-z0-9_]*$`）。
   编码是**契约值**，且**由你在应用角色模板里定义一次**（见下）：租户只能把角色授权给成员，不能改编码，
   也不能自建一个带编码的角色——所以声明里出现的值集合，等价于你在模板里声明过的那份清单。
3. **逐条解析，缺一条即拒绝**：多数下游（对象存储这类）按 `策略名 = claim_prefix + 编码` 纯拼接解析。
   **你的模板里有几个编码，就必须在下游有对应几条策略**——本地实测 RustFS：只要选中集合为空、或其中
   任一条策略名在下游不存在，登录直接以 `InvalidRequest: OIDC policy mapping did not resolve to
   current policies` 被拒（不是"忽略认不出的值"、也不是静默降权）。所以**供给策略必须先于声明模板**：
   模板一保存就物化到各租户，此时若策略还没备好，该应用的**所有已授权用户都会立刻登录失败**。

对接步骤：

```text
① 设计你的策略名与编码的对应关系（建议策略名 = 前缀 + 编码，前缀用于跨产品隔离命名空间）
② 在下游为每个编码供给同名策略（策略名 = 前缀 + 编码）——必须先于 ③
③ 在 IAM 侧为「你这个应用」声明角色模板 roleTemplate（编码 + 展示名），开通该应用的租户会自动获得这些角色
④ 在租户控制台把角色授权给成员；用该应用的客户端登录，检查 ID token 的 groups 与下游实际命中的策略集
```

> **`roleTemplate`（应用角色模板）**：下游策略是**全局命名实体**（策略名 = `claim_prefix` + 编码，一条策略
> 全租户共用，下游没有"角色 ↔ 策略"的映射表可回查），所以"某个编码会在下游存在一条策略"这件事只能由
> **应用方**说了算。据此 IAM 把契约值的定义权收归应用：创建/更新应用时声明模板（详见
> [api-reference.md](api-reference.md)），租户侧只能授权成员、不能造值
> （存储层为 `application.role_template` 列，`serializer:json` + 具名类型 `model.RoleTemplateItemList`）——
> 如果允许租户写编码，任何租户管理员都能创建一个同码角色直接拿到你那条策略（跨租户提权）。
>
> ```bash
> curl -X PUT http://localhost:8082/v1/platform/applications/{appID} \
>   -H "Authorization: Bearer <token>" -H "Content-Type: application/json" \
>   -d '{"roleTemplate": [{"code": "console_admin", "name": "控制台管理员"},
>                         {"code": "readonly", "name": "只读用户"}]}'   # null 不修改；[] 清空
> ```
>
> **全量语义与撤权**：模板是单一事实源，更新即全量替换——新增的编码会在**所有已开通该应用的租户**里物化
> 出新角色；改名会同步回写；**从模板移除的编码会连同该角色在各租户的成员授权与菜单授权一并删除**。
> 因此平台控制台在提交前会二次确认，你更新模板时也要按"这是撤权操作"对待。
>
> **供给顺序是硬要求**：先在下游供给同名策略 → 再声明模板 → 再给用户授权。下游逐条解析策略名，只要
> 有一条解析不到就**整次登录被拒**（RustFS 实测报 `OIDC policy mapping did not resolve to current
> policies`），所以反过来的顺序会让该应用的所有已授权用户当场登录失败。
> 产品锚点编码（`platform_admin`/`tenant_admin`）属平台自身的策略命名空间，不得写进你的模板（服务端报 `100765`）。

### 3.5 让应用对用户可用：订阅、授权与准入

创建应用与客户端只是把应用**注册**进 IAM。用户要能实际登录，并在 §3.4 的 `groups` 里拿到角色，还要走完下面这条链路——**少一段的典型症状是「能登录但 groups 为空」或「登录被拒」**：

```mermaid
flowchart TD
    APP["应用 + roleTemplate"] --> SUB["① 平台给租户订阅应用<br>POST /v1/platform/tenant-applications"]
    SUB --> ROLE["② 角色模板物化到该租户<br>iam_role.code = 模板编码"]
    ROLE --> GRANT["③ 租户给成员分配角色<br>PUT /v1/tenant/users/{userID}/roles"]
    GRANT --> ADMIT["自动补成员的应用准入<br>iam_user_application · source=role"]
    ADMIT --> G["登录 → ID token.groups<br>含该应用的角色编码"]
    ONLY["只做应用准入、不分配角色"] --> ADMIT
```

1. **租户订阅应用**（`tenant_application`）——在平台管理台给目标租户开通，或平台管理员调用 `POST /v1/platform/tenant-applications`：
   `{"tenantID":"<目标租户ID>","appID":"<3.1 返回的 appID>"}`。这一步会把 `roleTemplate` 物化到该租户；
   没订阅之前，租户里**没有可授予的角色**，`groups` 也只会是空。
2. **给成员分配角色**（`user_role`）——在租户管理台操作，或租户管理员调用 `GET /v1/tenant/roles?appID=<appID>` 取 `roleID` 后
   `PUT /v1/tenant/users/{userID}/roles`，body `{"appID":"<appID>","roleIDs":["<roleID>"]}`（按应用的**全量替换**语义）。
   写角色会在同一事务自动补该成员的应用准入（`source=role`）。
3. **只准入、不授角色**——应用没有角色时，也可以单独给成员应用准入；租户管理台等价于
   `PUT /v1/tenant/users/{userID}/applications`，body `{"appIDs":[...]}`。注意这是**全量替换**：要把该成员原有的
   其他应用 ID 一并带上，漏传会把那些应用准入停用。
4. **门禁开关**——`oidc.enforceAppAccess` 默认 `false`：此时准入行照写但不拦截；开启后按
   `application.status=enable ∧ tenant_application.status=enable ∧ user_application.status=enable` 判定，
   无准入用户在登录期即被拒（`110016`），不会再发授权码。排查准入问题时先确认该开关处于哪一档。

> 一句话：**订阅是上界、准入是入口、角色才是 `groups` 里的值**。三者是不同层：订阅了但没授角色 →（门禁关闭时）能登录、groups 为空；没订阅 → 没有角色可授；`enforceAppAccess=true` 且没准入 → 登录直接被拒。

---

## 4. 前端接入：授权码 + PKCE

> **本节起是路径 B（代码接入）的详细步骤。** 路径 A（现成 OIDC 应用）不需要写代码——按 §1.1 的 5 步在 ark-iam 和目标应用的管理页配置即可；只有需要额外开发能力（比如前端组件 §12、自定义登录页 §13）再看对应章节。

### 4.1 使用 react-oidc-context（React 应用，与平台管理台同方案）

```tsx
// oidcConfig.ts
import { WebStorageStateStore } from 'oidc-client-ts';

export const oidcConfig = {
  authority: 'http://localhost:8081/oidc',          // issuer
  client_id: '<创建 OAuth 客户端时响应返回的 code>',
  redirect_uri: 'https://my-app.example.com/callback',
  post_logout_redirect_uri: 'https://my-app.example.com/logged-out',
  response_type: 'code',                            // 授权码
  scope: 'openid profile email offline_access',     // openid 必须；offline_access 才会下发 refresh_token
  automaticSilentRenew: true,
  userStore: new WebStorageStateStore({ store: sessionStorage }), // 与平台管理台一致，缩小 XSS 暴露窗口
};

// 说明：refresh_token 仅在 scope 含 `offline_access` 且客户端 grantTypes 含 refresh_token 时才签发（zitadel OP 行为）。

// main.tsx
import { AuthProvider } from 'react-oidc-context';
<AuthProvider {...oidcConfig}>
  <App />
</AuthProvider>

// 组件内
import { useAuth } from 'react-oidc-context';
const auth = useAuth();
if (auth.isLoading) return <div>加载中...</div>;
if (!auth.isAuthenticated) { auth.signinRedirect(); return null; }
// 请求业务 API 时附带 access_token
axios.get('/api/me', { headers: { Authorization: `Bearer ${auth.user?.access_token}` } });
```

### 4.2 流程回顾

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant FE as 业务前端
    participant OP as IAM（OP）
    participant API as 业务后端

    U->>FE: 访问应用
    FE->>OP: signinRedirect → /oidc/authorize<br>（code + PKCE challenge）
    alt 已有 iam_sso_session
        OP-->>FE: 302 回调（免密）
    else 无会话
        OP-->>U: 跳转 login-web 登录
        U->>OP: 凭证登录 / 租户选择
        OP-->>FE: 302 回调 ?code=...
    end
    FE->>OP: 换令牌（code + verifier）
    OP-->>FE: id_token + access_token + refresh_token
    FE->>API: Bearer access_token
    API-->>FE: 业务数据
```

### 4.3 服务端 Web 应用（BFF）：服务端换码，浏览器只拿会话 Cookie

有些外部 Web 应用（例如 Headlamp 这类 in-cluster UI）的登录由应用后端完成：浏览器只跟应用打交道，拿到的是应用自己的会话 Cookie；授权码换 token 也在服务端进行。这仍然走**授权码 + PKCE**，只是客户端是 **confidential** 的，而且换码的是后端：

- 客户端 `tokenEndpointAuthMethod=client_secret_basic`、`requirePKCE=enable`；`client_secret` 只配置在服务端，**不下发到浏览器**。
- 登录回跳已在 `redirectURIs` 里登记的 `https://app.example.com/oidc-callback`；登出回跳也必须在 `postLogoutRedirectURIs` 中**逐字符一致**。
- 要自动续期就带 `offline_access`，并让 `grantTypes` 含 `refresh_token`（§3.2）。
- `groups` 在 **id_token** 与 `/userinfo` 里，`access_token` 里没有——需要角色组的应用请校验 id_token（或调用 userinfo）。

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户浏览器
    participant BFF as 应用后端（BFF）
    participant OP as ark-iam（OP）

    U->>BFF: 访问受保护页面
    BFF-->>U: 302 → OP /oidc/authorize<br>（state、nonce、PKCE challenge）
    U->>OP: GET /oidc/authorize（client_id、redirect_uri、scope）
    OP-->>U: 登录页（无 SSO 会话时）→ 凭证 / 租户选择
    OP-->>U: 302 回 /oidc-callback?code=…&state=…
    U->>BFF: GET /oidc-callback
    BFF->>OP: POST /oidc/oauth/token<br>code + code_verifier + client_secret
    OP-->>BFF: id_token + access_token（+ refresh_token）
    BFF->>BFF: 验签校验 iss/aud/exp/nonce，写会话 Cookie
    BFF-->>U: 302 首页（已登录）
    U->>BFF: 后续请求只带应用会话 Cookie
```

> BFF 的 `state` / `code_verifier`（以及使用了 nonce 时的 `nonce`）必须与发起登录时的服务端会话绑定、一次性使用（多实例放 Redis）；不要在回调里接受未验证的 `redirect_uri`，也不要把浏览器参数直接当身份。完整实测见 [headlamp-integration-case.md](headlamp-integration-case.md)：服务端 Web UI（Headlamp）→ ark-iam → Kubernetes API server 的 OIDC 信任与 `groups`→RBAC。

---

## 5. 后端接入：令牌校验中间件

令牌校验在本应用内**本地完成**：启动时预取一次 OP 的 JWKS，之后请求路径只按令牌头的 `kid` 查内存公钥、**绝不访问 OP**。参考实现是 RP 侧 SDK [`sdk`](../../sdk/README.md)（`sdk/rp`），框架无关；gin 绑定由消费方自己写约 20 行。校验流程：

```mermaid
flowchart TB
    REQ["请求进入"] --> SKIP{"路径在白名单?"}
    SKIP -->|是| NEXT["放行"]
    SKIP -->|否| TOKEN{"带 Bearer token?"}
    TOKEN -->|否| 401
    TOKEN -->|是| JWT["本地验签 RS256（按 kid 取公钥）<br>+ 校验 iss/aud/exp"]
    JWT -->|失败| 401
    JWT -->|成功| SSO{"SSO 会话活性校验<br>（可选，Identity.IsMachine 豁免：已验证 token_profile=resource_client_credentials）"}
    SSO -->|失效| 401
    SSO -->|有效| CTX["注入 rp.Identity<br>（PersonID/UserID/TenantID/Scopes…）"]
    CTX --> NEXT
```

> 业务 API 只接受 `Authorization: Bearer <access_token>`（唯一鉴权通道）。机器调用方按 §6 用服务账号 `client_credentials` 换 token。

**参考实现**（`rp.NewKeys` + `rp.NewVerifier` + 约 20 行 gin 中间件）：

```go
import (
    "context"
    "errors"
    "log"
    "net/http"
    "strings"

    "github.com/gin-gonic/gin"

    "github.com/morehao/ark-iam/contract"
    "github.com/morehao/ark-iam/sdk/rp"
)

// 启动期构造一次；Verifier 可并发复用。Verify 全程本地验签：JWKS 预取 + 内存 kid 查表。
keys, err := rp.NewKeys(context.Background(),
    "http://localhost:8081/oidc", // 传 issuer：SDK 先取 discovery 的 jwks_uri（本仓 OP 为 {issuer}/keys）
)
if err != nil {
    log.Fatalf("init OIDC keys: %v", err) // fail-closed：起不来就别把服务放出去
}
defer keys.Close()

verifier := rp.NewVerifier(keys,
    // iss 精确匹配；aud 收紧到本应用 client_id（创建客户端响应里的 code），拒绝其它 client 的令牌
    rp.WithIssuer("http://localhost:8081/oidc"),
    rp.WithAudiences("<本应用 client_id>"),
)
// 默认：仅 RS256、时钟容差 30s；可用 rp.WithAlgorithms / rp.WithLeeway 覆盖。

// 约 20 行的 gin 中间件（SDK 不含 gin 依赖，绑定由消费方自写）。
func OIDCAuth(verifier *rp.Verifier) gin.HandlerFunc {
    return func(c *gin.Context) {
        raw := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
        if raw == "" {
            c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401})
            return
        }
        identity, err := verifier.Verify(c.Request.Context(), raw)
        if err != nil {
            status := http.StatusUnauthorized
            if errors.Is(err, contract.ErrKeySourceUnavailable) {
                status = http.StatusServiceUnavailable // 密钥集不可用，别伪装成 401
            }
            c.AbortWithStatusJSON(status, gin.H{"code": status})
            return
        }
        // 注入身份：gin 用 c.Set；非 gin 用 rp.WithIdentity(ctx, identity) + rp.IdentityFrom(ctx)。
        c.Set("identity", identity)
        c.Next()
    }
}
```

> **本仓内置应用**的参考实现是 `pkg/middleware/oidc_auth.go`（公钥来源用 `oidckit.NewKeySourceFromConfig` 装配 + `middleware.OIDCAuth`）：除本地验签外，它还做 SSO 会话活性校验，并把 `Identity` 投影到 gin context（`gcontext.KeyPersonID` / `KeyUserID` / `KeyTenantID` / `KeyAuthToken`）供既有处理器读取，完整身份用 `pkg/identity.OIDCIdentityFromContext` 取回（`client_id` 用 `pkg/identity.ClientIDFromContext`）。新代码请用 `middleware.WithOIDCKeySource` / `oidckit.NewKeySourceFromConfig`，或直接按上面的 SDK 写法。

> **多 issuer（每租户自定义域）时的验签**：一个 issuer 一套 `rp.Keys` + `rp.Verifier`。所有 issuer 共用同一组签名公钥，但 `iss` 与 `aud` 的期望值各不相同，**不能**用一个 `WithIssuer` 覆盖全部租户——按令牌的 `iss` 选到对应那套再完整校验，`iss` 不匹配即拒。
>
> ```go
> // 每个 issuer 一套 Keys + Verifier（issuer 来自各租户域 /config.json，见 §1.2）
> type opKeys struct {
>     keys     *rp.Keys
>     verifier *rp.Verifier
> }
>
> func buildOps(issuers []string) (map[string]*opKeys, error) {
>     ops := make(map[string]*opKeys, len(issuers))
>     for _, iss := range issuers {
>         keys, err := rp.NewKeys(context.Background(), iss) // discovery 的 jwks_uri；同一 OP 同一组公钥
>         if err != nil {
>             return nil, fmt.Errorf("init OIDC keys for %s: %w", iss, err)
>         }
>         ops[iss] = &opKeys{
>             keys:     keys,
>             verifier: rp.NewVerifier(keys, rp.WithIssuer(iss), rp.WithAudiences("<该 issuer 下本应用 client_id>")),
>         }
>     }
>     return ops, nil
> }
> ```
>
> 中间件按令牌 payload 里的 `iss` 选 `ops[iss]`，再用对应 `verifier.Verify` 全量校验；未知 `iss` 直接 401。

### 5.1 期望 token profile：默认 legacy，MCP 资源显式 resource_delegated

同一平台 issuer 下，旧 OIDC / 服务账号令牌与新 MCP 资源令牌共用签名密钥；`sdk/rp` 在验签前先按 `token_profile` 判定 profile：

| 校验器 | 构造 | 接受的 profile | 用途 |
|---|---|---|---|
| 通用 `rp.Verifier`（**默认**） | `rp.NewVerifier(keys, rp.WithIssuer(...), rp.WithAudiences(...))` / `rp.NewVerifierFromJWKS(...)` | 仅 **legacy**（无 `token_profile` 或显式 `legacy`） | 旧 OIDC RP / M2M；收到 `resource_delegated` → `contract.ErrTokenProfileMismatch` |
| `rp.ResourceVerifier`（MCP 资源专用） | `rp.NewResourceVerifierFromJWKS(ctx, jwksURL, issuer, resource, ...)` / `rp.NewResourceVerifier(keys, issuer, resource, ...)` | 仅 **`resource_delegated`** | MCP 资源服务器；强制 `aud` 恰为该 resource、`typ=at+jwt`、`sub=person:<id>`、非空 `tenant_id`/`user_id`/`scope` |

- **不能只按 `aud` 判断**：旧服务账号令牌可以 `aud`=资源 URI 但没有 `token_profile`；旧 RP 也能看到同 `iss` 的新资源令牌。必须选对应期望 profile 的入口（通用验签器显式接受多 profile 时用 `WithTokenProfiles(...)` 写全集）。
- 资源委托令牌的 `rp.Identity`：`TokenProfile=resource_delegated`、`IsMachine=false`、`PersonID`/`TenantID`/`UserID`/`ClientID`/`Scopes` 有值；**无 `Groups`**（不等于旧 OIDC 的 `groups` 语义）。`WithResourceRequiredScopes(...)` 的缺失错误映射为 **403**（`contract.ErrMissingScope`），不是 401。
- 完整验签示例、必检 claims 与 401/403/503 映射见 §14.7；旧 OIDC RP 不传 profile 选项即可保持原行为（默认只接受 legacy）。

**`rp.Identity` 字段**（`verifier.Verify` 的返回值）：

| 字段 | 含义 |
|---|---|
| `PersonID` | 自然人 ID（人令牌的 `sub=person:<id>` 或 `person_id` 声明；机器令牌为空） |
| `UserID` | **租户成员主键 `user.id`**（人令牌）/ 机器主体（机器令牌）。写审计 `created_by`/`updated_by` 的唯一口径 |
| `TenantID` | 租户作用域，**一律来自令牌**，不接受入参指定 |
| `ClientID` | 令牌的 `client_id` |
| `IsMachine` | 是否机器凭证（由已验证 `token_profile=resource_client_credentials` 推导；`token_usage` 不再是判据） |
| `SessionID` | SSO 会话标识（`sid`），用于会话粒度登出 |
| `Scopes` | 标准 `scope` 声明（空格分隔），`HasScope("...")` |
| `Groups` | 服务账号在 `aud` 对应应用内的角色 code 集合（`[]string`），用 `HasGroup` / `RequireScopeAndGroup` 判定（`ActorID` 已删除） |

**access token 私有 claim**（契约单一事实源：`contract` 独立 module）：

| claim | 人令牌 | 机器令牌 | 说明 |
|---|---|---|---|
| `sub` | `person:<person_id>` | `sa:<iam_user.id>` | 用 `contract.ParsePersonSubject` / `ParseServiceAccountSubject` 解析 |
| `person_id` | ✅ | — | 自然人 ID 的显式声明 |
| `user_id` | ✅ = `user.id` | ✅ = `iam_user.id`（服务账号） | 审计操作者列取值 |
| `tenant_id` | 映射唯一时 ✅ | ✅（服务账号所属租户） | 租户作用域 |
| `sid` | 有中心会话时 ✅ | — | 会话标识 |
| `token_profile` | — | `resource_client_credentials` | 服务账号机器令牌 profile（`grant_type=client_credentials` 签发；header `typ=at+jwt`）；新契约**不写 `token_usage`** |
| `scope` | ✅ 已授权 scope（空格分隔） | ✅ 空格分隔；机器令牌只含授权子集（空合法，只证明身份） | 人令牌与机器令牌都据此做资源侧本地 scope 判定 |
| `groups` | — | ✅（仅 app-bound 资源） | 该 `aud` 对应应用的角色 code 去重集合（字典序） |
| `client_id` | `application_client.code` | `sa_<iam_user.id>` | 机器令牌的 OAuth client 标识 |

> 机器令牌还带标准 `aud` = `api_resource.audience`（单值）、`exp-iat=900`（固定），无 `refresh_token`；**无 `act`**。

> **`tenant_id` 不是令牌有效性条件**：签发侧在「自然人 → 租户映射不唯一」时**不写**该 claim，验签照常通过、`Identity.TenantID` 为空。因此**需要租户的接口必须自行判定并返回 403**，绝不依赖 `dbclient.ErrTenantScopeMissing` 冒成 500（目录 API 就是这么做的，见 §7.3）。

> **签名密钥轮换**：客户端按令牌头的 `kid` 定位公钥（`kid` 必填；`jwk`/`jku`/`x5u` 头一律拒绝）。例行轮换 = 追加新 key → 切 `active` → 等 ≥2×JWKS TTL → 摘除旧 key；紧急轮换 = 删除旧 key，立即生效。`rp.NewKeys` 遇未知 `kid` 会限速刷新一次 JWKS，**无需重启 RP**。

> **非 Gin 技术栈**（Java/Node/Python）：自行实现等价的本地校验——从 discovery 文档（`{issuer}/.well-known/openid-configuration`）的 `jwks_uri` 取公钥（本仓 OP 为 `{issuer}/keys`，**不是** `{issuer}/.well-known/jwks.json`）、按 `kid` 选键、验 RS256 签名、校验 `iss`/`aud`/`exp`；私有 claim 见上表。业务侧的授权判定由 RP 自行实现：`Verify` 只校验身份与令牌完整性、**不是授权**；RP 必须按自己的资源要求调用 `Identity.HasScope` / `Identity.HasGroup` / `Identity.RequireScopeAndGroup(scope, group)`（无授权返回 sentinel error → 403）。目录 API 的 `RequireDirectoryRead` 是例子（只要求 `directory.read`）。

---

## 6. 服务账号机器凭证（client_credentials）

服务账号是租户内的非人类主体（`iam_user.user_type=machine`），同时是一个 **OAuth 2.0 客户端**：`client_id = sa_<iam_user.id>`。机器调用方只能走 `POST /oidc/oauth/token` 的 `grant_type=client_credentials` 换取短时 JWT（固定 900 秒、无 refresh token），再用与用户令牌同一套 JWKS 本地验签。**`application_client` 不再接受 `client_credentials`**（该 grant 被拒）。

> ⚠️ **服务账号令牌不能访问 MCP 资源**：`client_credentials` 令牌没有 `token_profile`（属于 legacy），即使 `aud` 恰好等于某个 MCP 资源的 `audience`，`sdk/rp.ResourceVerifier` 也会以 `ErrTokenProfileMismatch` 拒绝；反过来，MCP 资源委托令牌也不能通过默认 legacy 验签访问旧 RP。服务账号（§6–§7）与 MCP 用户委托授权（§14）是两套互不替代的授权模型。

### 6.1 准备：服务账号、凭据与 scope

1. 在租户控制台「服务账号」创建/选用服务账号（或 `POST /v1/tenant/machine-users`）。
2. 在服务账号详情「凭据」Tab 创建凭据（或 `POST /v1/tenant/machine-users/{machineUserID}/credentials`）：
   - `type=client_secret`：服务端生成 32 字节随机 secret，响应**仅此一次**返回 `secret`、`clientID`、`credentialID`、`expiresAt`；库里只存 `secret_hash` + 展示前缀；
   - `type=public_key`：上传公开 JWK 并填 `keyAlgorithm`（`RS256` 配 `kty=RSA`、`ES256` 配 `kty=EC`/`P-256`），走 `private_key_jwt`（`kid = credentialID`）；**私钥不经过 IAM**；
   - `expiresAt` 可省略：缺省 `now+90d`，最大 `now+365d`；过期后新 token 请求被拒。
3. 在「API 权限」Tab 给服务账号授 scope（或 `PUT /v1/tenant/machine-users/{machineUserID}/scopes`，全量替换 `{grants:[{resourceID, scopes:[...]}]}`）；scope 按 `(服务账号, API 资源)` 授予。
4. 目标 `resource` 必须是已注册且启用的 API 资源 audience（`iam_api_resource.audience`；内置 `rpapi` / `iam_exchange` 为 app-less）。app-bound 资源还要求该服务账号有该应用的准入（`user_application`），否则 `access_denied`；通过后 token 带该应用的角色 `groups`。

### 6.2 client_credentials 换 token

```bash
# client_secret_basic（推荐：secret 不进 URL）
curl -u "sa_<iam_user.id>:<client_secret>" -X POST http://localhost:8081/oidc/oauth/token \
  -d "grant_type=client_credentials&resource=rpapi&scope=directory.read"

# client_secret_post
curl -X POST http://localhost:8081/oidc/oauth/token \
  -d "grant_type=client_credentials&client_id=sa_<iam_user.id>&client_secret=<client_secret>" \
  -d "resource=rpapi&scope=directory.read"

# private_key_jwt（public_key 凭据）：client_assertion_type + client_assertion；kid=credentialID
curl -X POST http://localhost:8081/oidc/oauth/token \
  -d "grant_type=client_credentials&client_id=sa_<iam_user.id>" \
  -d "client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer&client_assertion=<JWT>" \
  -d "resource=rpapi&scope=directory.read"
```

- `resource` **必填且恰好一个**（缺失/空串/重复 → `invalid_request`）；写入 token 的 `aud` 是命中的 `iam_api_resource.audience` 原值（字节精确、大小写敏感、不规范化）；未知/停用 → `invalid_target`。
- `scope` 可选（空格分隔），必须是该 SA 对该 resource 的授权子集 → 否则 `invalid_scope`。**空 scope 合法**（只证明身份，不代表任何 API 能力）。
- 成功：`200 {"access_token":"…","token_type":"Bearer","expires_in":900}`（+ 可选 `scope`）；`Cache-Control: no-store`；**无 `refresh_token`**。
- 错误：body 只有 `{"error":"...","error_description":"..."}`（无 `pkg/code` 信封）：`invalid_client` 401 / `invalid_request` 400 / `invalid_target` 400 / `invalid_scope` 400 / `access_denied` 403（app-bound 资源无应用准入）。

### 6.3 机器令牌 claims

| claim | 取值 | 说明 |
|---|---|---|
| `sub` | `sa:<iam_user.id>` | 服务账号主体（跨凭据稳定） |
| `client_id` | `sa_<iam_user.id>` | 本次认证的 OAuth client |
| `tenant_id` | 服务账号的租户 ID | 租户作用域来源 |
| `user_id` | `iam_user.id` | 审计操作者口径 |
| `token_profile` | `resource_client_credentials` | 机器令牌 profile（`Identity.IsMachine` 由它推导）；**不写 `token_usage`**；header `typ=at+jwt` |
| `aud` | `api_resource.audience`（单值） | 接收方必须按自己的 audience 严格校验 |
| `scope` | 请求的 scope 集合（空格分隔） | 只含已授子集；空则省略 |
| `groups` | 该 `aud` 对应应用内的角色 code 去重集合（字典序） | 仅 app-bound 资源出现；空集合省略；custom role 不出现 |
| `iss` / `iat` / `exp` / `jti` | issuer / 签发时刻 / 900s 后 / 唯一 id | `exp-iat=900` 固定 |

- **没有 `act` / `sid` / `person_id`，也没有 `token_profile`**（按 legacy 处理）；创建人只记管理审计。
- **`Verify` 只做身份与令牌完整性校验，不是授权**。每个 RP 必须按自己的资源要求用 `Identity.HasScope(scope)` / `Identity.HasGroup(group)` / `Identity.RequireScopeAndGroup(scope, group)` 判定（无授权 → 403）；目录 API 的 `RequireDirectoryRead` 是例子。
- **吊销窗口**：服务账号/租户状态、凭据状态、resource、scope、应用准入、角色都在**签发时**判定——停用/撤销对**新令牌**立即生效，**已签发令牌无状态有效到 `exp`（最多 900 秒）**；不做每请求 introspection，无 refresh token。

**SDK 客户端（自动续期）**：`rp.NewTokenClient` 封装 `grant_type=client_credentials` 的取令牌与缓存（并发安全），距 `exp` 不足 60s 自动换新；`rp/directory` 等子客户端把它作为 `TokenProvider` 注入（§7.1）。

```go
tc, err := rp.NewTokenClient(rp.ClientCredentialsConfig{
    TokenURL:     "http://localhost:8081/oidc/oauth/token",
    ClientID:     "sa_<iam_user.id>",
    ClientSecret: "<凭据创建时返回的 secret>",
    Scopes:       []string{"directory.read"}, // 可选；目录 API 对应 directory.ScopeRead
    Resource:     "rpapi",                     // 必填（构造 fast-fail）：已注册 API 资源 audience
}, nil)
if err != nil {
    log.Fatalf("init token client: %v", err)
}
```

`private_key_jwt` 方式：`ClientCredentialsConfig` 的 `PrivateKeyPEM` + `KeyID`（= credentialID）+ `SigningAlgorithm`（`RS256`/`ES256`）与 `ClientSecret` 二选一，构造时校验；断言模式发送 `client_assertion_type` + `client_assertion`，不发送 secret。

---

## 7. 只读目录 API 接入（M2M）

需要展示成员姓名/头像/部门/角色等**实体信息**时，走只读目录 API。它由 `pkg/appassembly` 的 `DomainDirectory` 域提供，随 `gateway` 单体部署暴露 `/v1/rp/directory/*`（:8100），与业务 API 的鉴权模型不同：只接受 **M2M 机器令牌**，租户作用域**只来自令牌的 `tenant_id`**，不接受任何请求参数指定租户。

> ⚠️ **`/v1/auth/*` 不是 RP 契约**：它是 OP 自身的业务 API（服务登录前端），不是给 RP 的正式接口。实体类查询请一律用 `/v1/rp/directory/*`。

### 7.1 取令牌与建客户端

前提：令牌 `aud` 命中**目录 API 的 audience**（`iam_api_resource.audience` 的 `rpapi`；`gateway` 的 `oidc.audiences` 亦为 `rpapi`），且携带 `directory.read`。取令牌用服务账号 `client_credentials`（§6），再交给目录客户端自动续期：

```go
tc, err := rp.NewTokenClient(rp.ClientCredentialsConfig{
    TokenURL:     "http://localhost:8081/oidc/oauth/token",
    ClientID:     "sa_<iam_user.id>",  // 服务账号 OAuth client 标识
    ClientSecret: "<凭据创建时返回的 secret>",
    Scopes:       []string{directory.ScopeRead}, // "directory.read"
    Resource:     "rpapi",                        // 必填：已注册的 API 资源 audience（iam_api_resource）
}, nil)
if err != nil {
    log.Fatalf("init token client: %v", err)
}

client, err := directory.New(directory.Config{
    BaseURL:      "http://localhost:8100/v1/rp",  // gateway 单体部署
    Tokens:       tc,              // 距 exp 60s 自动换新
    StaleOnError: 5 * time.Minute, // 仅连接失败/超时/5xx 时降级；建议上限 5 分钟
})
if err != nil {
    log.Fatalf("init directory client: %v", err)
}
```

### 7.2 端点

| 端点 | 说明 | 响应 |
|---|---|---|
| `GET /v1/rp/directory/members/{userID}` | 成员摘要 | `{userID,name,avatar,status,userType,departmentNames}` |
| `GET /v1/rp/directory/members?ids=a,b,c` | 批量（≤100，去重保序） | `{"list":[...],"missing":[...]}` |
| `GET /v1/rp/directory/departments/tree` | 本租户部门树（仅启用节点） | `[{id,name,parentID,children?}]` |
| `GET /v1/rp/directory/roles` | 本租户角色清单（≤500） | `{"list":[{code,name,appID}],"truncated":bool}` |

```go
member, err := client.Member(ctx, userID)               // 不存在/跨租户 → directory.ErrNotFound
members, err := client.Members(ctx, []string{id1, id2}) // 结果 map[id]*Member，未命中的 id 不在其中
tree, err := client.DepartmentTree(ctx)
roles, err := client.Roles(ctx)                         // client.RolesTruncated() 报告是否被截断
```

**批量语义**：`missing` 同时包含「不存在」与「跨租户」的 id，**二者刻意不可区分**（防枚举）；id 超过 100 个**显式 400**（SDK 侧提前返回 `directory.ErrTooManyIDs`），**绝不静默截断**——否则调用方会把「没返回」误读成「不存在」。

### 7.3 状态码契约

| 状态码 | 含义 | SDK 错误 |
|---|---|---|
| 401 | 无令牌/令牌无效（验签、`iss`、`aud` 任一不过） | `directory.ErrUnauthorized` |
| 403 | 缺 `directory.read`，或令牌**没有 `tenant_id`** | `directory.ErrForbidden` |
| 404 | 跨租户或不存在（不可区分） | `directory.ErrNotFound` |
| 400 | 批量 id 超过 100 | 带 400 信息的普通 error |
| 503 | 目录暂不可用（连接失败/超时/5xx） | `directory.ErrUnavailable` |

> **4xx 绝不重试、绝不降级**：401/403/404 是授权与可见性结论，用旧缓存「继续放行」会在客户端被撤销或 scope 被收紧后造成越权。**只有**连接失败/超时/5xx 才允许返回过期副本（`StaleOnError`，上限 5 分钟）；无可用缓存时返回 `directory.ErrUnavailable`。

### 7.4 缓存与 ETag

- TTL：成员 **60s**、部门树与角色 **300s**、404 负缓存 **30s**；同 key 并发请求 single-flight。
- 成功响应是**裸 DTO**（不是业务 API 的 `{code,msg,data}` 信封；错误响应仍是 `{code,requestID,msg}`）。服务端按**序列化后的响应体**算 `ETag`，下发 `Cache-Control: private, no-cache` + `Vary: Authorization`，并支持 `If-None-Match` → **304**（省带宽与反序列化，**不省 DB 查询**）。
- 缓存只在**进程内**：多实例各持一份；本进程写后可用 `InvalidateMember(userID)` 主动失效。

> ⚠️ **绝不用缓存里的 `Member.Status` 做放行/拒绝判定**：成员是否可登录由令牌侧决定（挂起租户/成员在签发侧已被拦），目录只服务展示。

### 7.5 不要放进关键路径

目录客户端**不得**出现在鉴权中间件或审计写入的关键路径上（它引入了对 IAM 的可用性依赖）。鉴权只用本地验签的 `rp.Identity`（§5），目录结果只用于展示；审计写 `tenant_id` + `user_id`，姓名等部门字段在写入时快照，避免跨库 JOIN。

### 7.6 在线组合搜索（POST /v1/rp/directory/*/search）

按联系方式、姓名、部门、角色条件递归组合搜索成员/部门/角色/关系（只读 POST 例外，设计见
[`.dsh/docs/specs/2026-12-28-directory-query-design.md`](../../.dsh/docs/specs/2026-12-28-directory-query-design.md)）。
需要额外的细粒度 scope（`directory.members:search`、`directory.contacts:lookup`、
`directory.departments:read`、`directory.roles:read`；旧的 `directory.read` **不**自动升级），
且**无缓存、无 stale、无重试**。示例（`mf` = `sdk/rp/directory/memberfilter`）：

```go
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
// 按联系方式定位（SearchMembers 一次、limit=2）：
m, err := client.MemberByPhone(ctx, phone) // 0→ErrNotFound / 1→摘要 / 多条→ErrAmbiguous
```

- 缺任一所需 scope → 403（目录数据 SQL 为零）；联系方式查询按 (租户, 客户端, 叶子数) 限流 → 429 + `Retry-After`。
- 分页用不透明 `nextCursor`（绑定条件/排序/展开/租户/主体），换租户或改条件复用 → 400 `invalid_cursor`。
- 400 细分 reason：`invalid_filter` / `query_too_complex` / `invalid_cursor` / `expand_limit`；
  503 → `directory.ErrUnavailable`；搜索端点未上线 → `directory.ErrSearchUnsupported`（**不是** `ErrNotFound`）。
- **仅服务展示，不作鉴权判定**；业务长期引用 `userID`。

---

## 8. 单点登出（SLO）接入

### 8.1 前端登出

```tsx
// react-oidc-context
auth.signoutRedirect({ post_logout_redirect_uri: 'https://my-app.example.com/logged-out' });
// 或直接调用 OP 端点
// window.location = 'http://localhost:8081/oidc/end_session?client_id=<client_id>&post_logout_redirect_uri=...'
```

OP 收到登出请求后：清除 `iam_sso_session` Cookie → 撤销该 person 全部 SSO 会话与 Refresh Token → 入队反向通道登出通知。

> ⚠️ **前置条件：`post_logout_redirect_uri` 必须在客户端白名单里**（`application_client.post_logout_redirect_uris`，控制台字段「登出回调地址」）。`/oidc/end_session` 对该参数做**精确匹配**（含末尾斜杠是否一致），不匹配时返回 `400 {"error":"invalid_request","error_description":"post_logout_redirect_uri invalid"}`——**它不会跳回你的应用**，用户只会看到这段 JSON 错误。实践中最容易漏配的形态是「客户端建好了、登出回调地址留空」：登录/令牌一切正常，一点退出就报这个错（Gitea 接入时即如此，补 `["http://localhost:3009/"]` 后恢复 302）。RP 发起登出时建议同时带上 `client_id`（Gitea 的做法：`end_session?client_id=…&post_logout_redirect_uri=<AppURL>/`）。

> 不想带 `post_logout_redirect_uri`（或没有登记登出回调）时，登出默认落在 `/oidc/logged-out` → 统一登录页；可用 OAuth 客户端的 **登出落地页**（`loggedOutPageURL`，§13.7）改为你自己的默认落地页（需 OP 验签过的 `id_token_hint`，且**不透传 state**；显式 `post_logout_redirect_uri` 永远优先）。

### 8.2 反向通道登出接收端

反向通道登出的**唯一实现**在 SDK：`sdk/rp/logout`（`logout.Receiver.Handle`，框架无关、基于 `net/http`）；本仓 Gin 应用用 `pkg/oidckit` 薄壳挂载（只做参数搬运与观测，**不再有第二套验签规则**）。外部应用自行实现 `POST <backChannelLogoutURI>` 即可：

```go
receiver := logout.NewReceiver(
    logout.WithKeySource(keys), // 与 §5 同一个 rp.KeySource
    logout.WithIssuer("http://localhost:8081/oidc"),
    logout.WithClientID("<本应用 client_id>"),
    logout.WithSessionRevoker(func(ctx context.Context, claims *contract.LogoutTokenClaims) error {
        return revokeSessions(ctx, claims.SessionID) // 先撤销，成功了再记录 jti
    }),
)
http.Handle("/oidc/bc-logout", receiver) // 正确状态码：200/400/500
```

**处理顺序是硬要求**（`Handle` 已按此实现，自己实现时务必照抄）：验签与声明校验 → jti 去重（重复投递直接 200，幂等）→ **撤销本地会话** → **撤销成功后才记录 jti**。撤销失败返回 500 且**不记 jti**，OP 的重投才会真正生效；反过来先记 jti 再撤销，会把「撤销失败」误判为「已处理」，这次登出就被永久丢掉。jti 表默认进程内（`MemoryJTIStore`），多实例部署请注入落表实现（存 `logout.HashJTI(jti)` 摘要 + 过期时间）。

本仓 Gin 应用挂载方式：

```go
import "github.com/morehao/ark-iam/pkg/oidckit"

// 挂载接收端点（路径与客户端注册的 backChannelLogoutURI 一致）
group := engine.Group("/oidc")
basePath := Conf.OIDC.BackChannelLogoutPath // 本仓约定 /bc-logout/<app>（如 /bc-logout/platform）；pkg/oidckit 通用兜底为 /oidc/bc-logout
oidckit.RegisterReceiverRoutes(group, basePath, keys, Conf.OIDC.Issuer, "<本应用 client_id>",
    func(ctx *gin.Context, claims *oidckit.LogoutTokenClaims) error {
        // 验签通过后作废本地会话：传 nil 只会验签、不会登出
        return localSessionStore.RevokeBySessionID(ctx.Request.Context(), claims.SessionID)
    })
```

**接收端职责**（`sdk/rp/logout` 已实现）：

```mermaid
sequenceDiagram
    autonumber
    participant OP as IAM（OP）
    participant RP as 业务后端接收端点

    OP->>RP: POST /oidc/bc-logout/myapp（form: logout_token）
    RP->>RP: 验签 RS256（按 kid 取键）+ 校验 iss/aud/exp/iat
    RP->>RP: 校验 events 含 backchannel-logout 事件、nonce 必须不存在
    RP->>RP: 校验 jti/sub 存在；jti 去重（重复投递 200，幂等）
    RP->>RP: 按 sid 作废本地会话
    RP->>RP: 撤销成功后才记录 jti
    RP-->>OP: 200 OK（撤销失败 → 500，OP 重投）
```

> **重要**：logout_token 的校验项必须完整实现，不可仅验签名——`Parse` / `ParseLogoutToken` 的校验项为 `events`、`sub`、`jti`、`aud`、`exp`、`iat` 缺一不可，且 `nonce` 必须不存在。`SessionRevoker` 回调传 `nil` 表示「只验签、不作废本地会话」。

### 8.3 不接入 SLO 的降级行为

即使不配置 `back_channel_logout_uri`，业务 API 在启用 `EnableSSOSessionValidation` 且共享 Redis 时，仍会在**下一次请求**因 SSO 会话已撤销而返回 401（请求粒度登出失效）。反向通道登出接入只是让**已打开页面**也能即时登出。

---

## 9. 验收清单

```mermaid
flowchart LR
    A["✅ 首次登录走 login-web"] --> B["✅ 兄弟应用免密 SSO"]
    B --> C["✅ 登出后兄弟应用请求 401"]
    C --> D["✅ 刷新令牌续期正常"]
    D --> E["✅ 机器凭证可访问且不随登出失效"]
    E --> F["✅ 审计日志可查（登录/登出/操作）"]
    F --> G["✅ 目录 API 可读；401/403/404 透传、不降级"]
    G --> H["✅ MCP 资源：唯一 resource / S256 / 同意 / 资源令牌 claims"]
    H --> I["✅ MCP 资源：ResourceVerifier 通过；旧 SA/旧 OIDC 令牌被拒"]
```

| # | 验收项 | 验证方式 |
|---|---|---|
| 1 | 授权码 + PKCE 登录成功 | 浏览器访问应用 → 跳登录 → 回跳成功 |
| 2 | 回调地址校验 | 篡改 `redirect_uri` 应被拒绝 |
| 3 | SSO 免密 | 先登录平台管理台，再访问本应用（同浏览器）应免密 |
| 4 | 登出即失效 | 任一应用登出 → 本应用刷新 → 跳登录 |
| 5 | 令牌续期 | 等 access_token 过期（默认 15min）自动静默续期 |
| 6 | 机器凭证 | 服务账号 `client_credentials`（`resource`/`scope`）换 token 成功；撤销凭据后**新** token 401，已签发 token 到 `exp` 失效（≤900s） |
| 7 | 审计 | 平台管理台可见本应用相关登录/操作审计 |
| 8 | 生产安全 | issuer 为正式域名、HTTPS、`cookieSecure: true`、密钥非默认 |
| 9 | 目录 API 鉴权 | 用 `aud`=目录 API audience（gateway 配置 `oidc.audiences`，当前值 `rpapi`，对应内置 app-less API 资源 `rpapi`）+ `directory.read` 的机器令牌调 `GET /v1/rp/directory/members/{userID}` → 200 |
| 10 | 目录 scope/租户缺失 | 去掉 `directory.read`、或用无 `tenant_id` 的令牌 → **403**（不是 500） |
| 11 | 目录防枚举 | 查其它租户用户与查不存在用户都返回 404，响应不可区分 |
| 12 | 目录批量与缓存 | >100 个 id → 400；重复请求命中 TTL/ETag → SDK 不再发请求或收到 304 |
| 13 | 多租户域 issuer | 在租户自定义域打开应用：`/config.json` 下发的 `issuer` 为该域 issuer、令牌 `iss` 与之匹配；把令牌拿到另一个租户域校验应被拒（`iss` 不同），且跨域需要各自登录（§1.2） |
| 14 | 应用真实可用（订阅 → 授权 → 准入） | 目标租户已订阅应用（§3.5）；成员已分配该应用的角色；`GET /v1/tenant/roles?appID=…` 能看到模板角色；登录后 ID token 的 `groups` 含所授编码。`enforceAppAccess=true` 时，未准入成员登录被拒（`110016`） |
| 15 | MCP 元数据一致 | 平台 `GET /.well-known/oauth-authorization-server/oidc` 与 `GET /oidc/.well-known/openid-configuration` 字节一致，声明 `authorization_response_iss_parameter_supported: true` 与 `client_id_metadata_document_supported: true`；自定义域 issuer 的 RFC 8414 路由 404 |
| 16 | MCP 授权请求参数 | 缺/空/重复/多值 `resource` → `invalid_target`；`openid`+`resource` → `invalid_request`；缺/非 S256 PKCE → `invalid_request`；错误 3xx 回已登记 redirect 且带 `state`/`iss`；未登记 redirect 4xx 不重定向（§14.5） |
| 17 | MCP 同意流程 | authorize 302 到 `{FrontendLoginURL}/consent?consent_token=…`；同意页 GET 上下文、POST `approve` → `continueURL` 带 `code`/`state`/`iss`；`deny` → `continueURL` 带 `error=access_denied` 且不写 grant；跨站 Origin、重放、会话错配、带 `scope` 篡改均被拒/忽略（§14.5） |
| 18 | MCP 资源令牌 claims | `access_token` 头 `typ=at+jwt`；claim `token_profile=resource_delegated`、`aud` 唯一且等于资源 URI、`iss`=平台 issuer、`sub=person:<id>`、非空 `tenant_id`/`user_id`/`person_id`/`scope`/`client_id`、`exp-iat ≤ 900s`；无 `id_token`（§14.6） |
| 19 | MCP 资源验签 | `rp.NewResourceVerifierFromJWKS(ctx, jwksURL, issuer, resource)` 验签通过；同 issuer 其它资源（`aud` 不同）被拒；旧 OIDC access token / 服务账号 token 被拒（`ErrTokenProfileMismatch`）；旧 `rp.NewVerifier` 默认拒绝新资源令牌（§14.7） |
| 20 | MCP 刷新与重用 | `refresh_token` 换码须带唯一 `resource`；新 access token 的 `aud` 不变；旧 refresh 再用 → `invalid_grant` 且刷新族被撤销；scope 扩张 → `invalid_scope`；缺/错/多 `resource` → `invalid_target`（§14.6） |
| 21 | MCP 撤销与失效 | `POST /oidc/revoke` 或管理面撤销 grant → 刷新立即 `invalid_grant`、内省 `active=false`；已签发离线 JWT 最晚到 `exp`（≤900s）失效（§14.8） |
| 22 | MCP 客户端类型 | 预注册客户端 `allowResourceAuthorization=disable` 时带 `resource` → `unauthorized_client`，`enable` 才能授权；CIMD URL 客户端需 `purpose=cimd` 信任域 + 目录准入；loopback 仅资源 profile 公共客户端允许动态端口（127.0.0.1/[::1]、path 精确），`localhost`/错 path 拒绝；旧 OIDC 的 redirect 仍精确匹配（§14.3） |
| 23 | MCP 开关与 issuer 边界 | `oidc.resourceProfileEnabled=false`：带 `resource` 的 authorize 返回 404 JSON、同意入口 GET/POST 404、资源 code/refresh 不签发（`invalid_grant`）；旧 OIDC 正常、issuer 级元数据能力不撤回、已签发数据保留，重开后恢复；自定义域 issuer 不进入资源 profile、无 RFC 8414/同意入口（§14.1/§14.9） |
| 24 | 服务账号与 MCP 边界 | 服务账号 `client_credentials` 令牌无 `token_profile`，被 `ResourceVerifier` 拒绝；MCP 资源令牌不能通过旧 RP 的默认 legacy 验签；`client_credentials` 不因 `resource` 进入资源 profile（§14.6） |

---

## 10. 常见问题（FAQ）

**Q1：登录成功后一直 401？**
依次排查：issuer 是否与签发一致（`iss` 必须精确匹配；租户自定义域下 `iss` 是该租户域的 issuer，不能拿平台 issuer 的期望值去比，见 §1.2）；`aud` 是否包含本应用 client_id；公钥是否与 auth 签名密钥一致（`/oidc/keys` 与配置的 `SigningPrivateKeyPath`）；SSO 会话校验是否误开启（未共享 Redis 时应关闭 `EnableSSOSessionValidation`）。

**Q2：回调被拒绝（invalid redirect_uri）？**
`redirectURIs` 白名单必须与请求**逐字符一致**（含协议、端口、路径）。检查 trailing slash、大小写、`http/https`。

**Q3：refresh_token 换新后旧 token 还能用吗？**
轮换：每次刷新签发新 refresh_token，旧令牌在**同一次事务**里被撤销。但有一个 **10 秒宽限窗口**处理真实世界的并发：
- 窗口内用**同一把**旧 token 再刷一次（两个标签页同时刷新、响应丢失后客户端重试），不会判为"令牌复用"，而是**幂等返回第一次轮换签发的那把新 refresh_token**——access_token 每次都是新签发的（`jti` 唯一）；
- 窗口外再用旧 token，按 RFC 9706 判为**复用攻击**，该用户**全部** refresh_token 被撤销（token 家族作废），需要重新登录。

所以正常行为是：并发/重试安全，真正的人工重放会被拦下。排查"用户莫名被登出"时，先确认客户端是否在收到新 token 前就丢弃了响应、或是否存在超过 10s 的重复刷新。

**Q4：第三方应用想接入但不想共享 Redis？**
可以：不开启 `EnableSSOSessionValidation`，仅做 JWT 验签 + iss/aud 校验；登出即时性退化为"access_token 过期后失效"。

**Q5：token 里能拿到什么身份信息？**
标准声明：`sub`（人登录为 `person:<id>`）、`client_id`、`scope`、`iss`/`aud`/`exp` 等。私有声明：**人登录令牌**含 `tenant_id`、`user_id`（= `user.id`，审计口径）、`person_id`，有中心会话时另含 `sid`；**机器令牌**含 `token_profile=resource_client_credentials`、`user_id`、`sub=sa:<id>`、`client_id=sa_<id>`、`aud`、`scope`、`groups`（app-bound），header `typ=at+jwt`；**不写 `token_usage`、无 `person_id`**。**没有 `act`**。以上全部映射到 SDK 的 `rp.Identity`（§5），校验后直接读字段即可。`/oidc/userinfo` 按 scope 返回 `name`/`preferred_username`/`email`/`phone`（**不含头像**）。

**Q6：前端如何获取用户资料？**
`GET /v1/auth/userinfo`（`Authorization: Bearer <access_token>`）返回 `personInfo` + `userInfo`（租户内信息）。⚠️ **`/v1/auth/*` 是 OP 自身的业务 API（服务登录前端），不是 RP 的长期契约**——字段与状态码随登录前端演进；RP 的实体类查询请一律用 `/v1/rp/directory/*`（§7）。

**Q7：令牌验签通过，为什么还是 403？**
两种原因（§5、§7.3）：① 令牌缺 `directory.read`（M2M 路径）；② 令牌没有 `tenant_id`——签发侧在「自然人 → 租户映射不唯一」时本就不下发该 claim，验签仍会成功。需要租户的接口必须自行判定并返回 **403**，不能让它变成 500（目录 API 就是这么做的）。

**Q8：查另一个租户的用户为什么返回 404 而不是 403？**
刻意的**防枚举**设计：跨租户 id 与不存在的 id 在响应上完全不可区分（批量的 `missing` 里也混在一起），否则调用方可以逐个探测「某 id 是否存在于其它租户」。所以不要用 403/404 的差异去判断实体归属。

**Q9：目录 API 返回 503 或 stale 数据，能拿旧数据继续鉴权吗？**
不能。目录客户端**只在连接失败/超时/5xx** 且缓存未超过 `StaleOnError`（建议 ≤5 分钟）时返回过期副本；**401/403/404 一律透传、绝不降级**。`Member.Status` 也**不得**用于放行/拒绝——成员是否可登录由令牌侧决定。鉴权路径请只用本地验签的 `rp.Identity`，目录结果只服务展示。

**Q10：OP 轮换签名密钥后，RP 需要重启或重新下发 JWKS 吗？**
不需要。客户端按令牌头的 `kid` 定位公钥（`kid` 必填；`jwk`/`jku`/`x5u` 头一律拒绝），未知 `kid` 会限速触发一次 JWKS 刷新。例行轮换「追加 → 切 `active` → 等 ≥2×JWKS TTL → 摘除」零中断；紧急轮换删除旧 key 后立即生效。（内置应用一律走 JWKS 或 gateway 注入的进程内 key set。）

**Q11：登录成功但 ID token 的 `groups` 是空的？**
按 §3.5 的链路查：① 这个客户端所属的应用有没有给该用户所在租户**订阅**（`tenant_application`，否则租户下没有角色可授）？② 该租户下有没有物化出模板角色（`GET /v1/tenant/roles?appID=…`）？③ 有没有给这个成员**分配角色**（只做准入、不授角色，`groups` 自然为空）？另外 `groups` 只含**本次登录 client 所属应用**的角色编码，其它应用（包括内置 `platform_admin` / `tenant_admin`）的角色不会出现；它在 ID token / `/userinfo`，不在 `access_token`。

**Q12：MCP 资源返回 401，怎么排查？**
按顺序核对：`iss` 是否等于你构造 `ResourceVerifier` 时的**平台 issuer**（不是租户自定义域 issuer，见 §1.2/§14.1）；`aud` 是否恰好一个且等于你构造时的 `resource`（逐字节比较，不做尾斜杠/大小写归一）；JWT header `typ` 是否 `at+jwt`；`token_profile` 是否在该资源显式接受的 profile 集合内（默认仅 `resource_delegated`；服务账号 token 是 `resource_client_credentials`，需资源 `WithAcceptedTokenProfiles` 显式 opt-in 才接受——旧 OIDC access token 会被 `ErrTokenProfileMismatch` 拒绝）；`tenant_id`/`user_id`/`scope` 是否非空；`exp/nbf` 是否在容差内；`kid` 是否在平台 issuer 的 `/oidc/keys`（与旧 OIDC 同一把密钥）；`keys` 是否已 `Close()`/刷新失败。401 还可能是 `WWW-Authenticate` 头或 `resource_metadata` 指到了旧 issuer。排查时不要用旧 OIDC 的 `rp.Verifier` 验资源令牌——它默认只接受 legacy（§14.7）。

**Q13：验签通过但业务返回 403？**
401 只代表「令牌不可信」；403 是「令牌可信但无权」：① 你配置了 `WithResourceRequiredScopes(...)`，但令牌 `scope` 缺该 scope（`contract.ErrMissingScope`）；② 业务自己的授权判定失败（该用户/租户成员对本资源的业务权限不足、工具级权限不足）；③ 资源服务器把 `aud`=/`tenant_id` 当成了业务归属判断——`tenant_id` 是**使用租户**，资源归属租户在资源目录 `owner_tenant_id`，两者不要混（§14.4）。`user_id` 是租户成员 `iam_user.id`，`person_id` 是自然人主键；审计/对象归属用它们与业务数据关联。

**Q14：为什么带 `resource` 的授权被 `invalid_request` / `invalid_target`？**
常见原因：`resource` 缺失、空值、重复或出现多个（必须**恰好一个非空**、逐字节命中已启用且 `verification_status=verified` 的 MCP 资源 `audience`）；同时带了 `openid`（本期不做双令牌，`openid`+`resource` 明确 `invalid_request`）；PKCE 不是 `S256`（缺 `code_challenge` 或 `code_challenge_method=plain`）；`redirect_uri` 不在客户端白名单（资源 profile 的公共客户端只有严格 loopback 规则享受动态端口，`localhost` 不享受）。错误响应按 RFC 9207 带 `iss`/`state`，先解析回跳 query 再查（§14.5）。

**Q15：MCP 资源授权为什么每次都弹同意页？能否免同意？**
当前实现每次资源授权请求都要求显式同意（不存在复用旧同意自动通过）；`prompt=none` 且无同意上下文时返回 `consent_required`。同意会对同一唯一键行 upsert：scope 并集、`version+1`、`last_granted_at`，并使旧 refresh 族因版本快照不一致立即 `invalid_grant`；撤销后重新同意复用同一行并回 `active`。这是「同意即变更、变更即撤销旧刷新族」的有意语义（§14.5）。

**Q16：CIMD URL 客户端为什么被拒？**
分流派查：**资源 profile 的 CIMD** 需要 `client_id` 是公网 HTTPS 文档 URL、来源 host 命中 `iam_oauth_trust_domain(purpose=cimd,status=enable)`（精确域名或 `*.` 子域；`localhost`/IP 仅测试注入放行，不在生产信任规则内）、文档合法（`token_endpoint_auth_method=none`、仅 code/refresh grant、redirect 仅 HTTPS 或 IP literal loopback、`client_id` 与 URL 完全一致、5 KiB 内、5s 内、JSON）、且资源/scope 在目录中启用并被订阅；抓取失败或缓存过期不会回落旧文档。**旧 OIDC 的 CIMD** 还需要 `iam_oauth_cimd_policy` 启用并绑定合规的 `application_client`，且有效 redirect/grant/response/scope 是绑定策略与文档的**交集**；无 policy、停用、绑定 client 停用、issuer 非平台、信任域缺失、文档非法都直接拒绝（不会回退注册表）。注意旧 OIDC CIMD 与资源 profile CIMD 是两套独立校验（§14.3）。

**Q17：`/oauth/resource/consent` 返回 403 或 CSRF 失败？**
按 403 的 `error` / `error_description` 看：`login_required` → 当前请求没有有效 SSO 会话（同意页必须与登录同浏览器会话）；`invalid_consent_token` → token 已过期（TTL 5 分钟）/已 POST 消费（一次性，GETDEL）/与当前会话或授权事务不匹配；`invalid_request` 且描述 origin → `Origin` 不在同源或 `resourceConsentAllowedOrigins` ∪ `FrontendLoginURL` origin 白名单内，或缺失 Origin 且 `Sec-Fetch-Site` 是跨站；`access_denied` → 页面停留期间成员/订阅/应用准入/scope 已变化（重新发起授权）。同意页页面路径是 `{FrontendLoginURL}/consent?consent_token=…`（默认 `/login/consent`），JSON API 是 `/oauth/resource/consent`，二者不要混（§14.5）。

---

## 11. 形态 2：把 IAM 装配进单个进程

> ⚠️ **本形态仅限 ark-iam 自身**（`apps/gateway` 等 app 的内部多 app 装配）。装配层 `pkg/appassembly` **不对外发布**，外部业务应用无法 `go get` 内嵌。外部应用接入请一律走形态 1（`sdk/rp` 本地验签 + 自写中间件，见 `examples/rp-gin`）。

> 适用场景（ark-iam 内部）：单个进程一并提供登录、会话、人员、部门、角色、菜单能力，无需分体起多个 IAM 进程。前端（登录页 / 管理台）复用 npm 包 `@morehao/ark-iam-react`，Go 侧不托管静态。
> 该形态由内部包 `pkg/appassembly`（`package appassembly`）提供，它把 `apps/{auth,platformadmin,tenantadmin}` 各域库与 `pkg/appassembly/directory` 目录域编排装配起来；本节只讲装配要点。

**两种部署形态对比（与 §1.1 的路径 A/B 无关）**：

| 维度 | 形态 1：IAM 单独部署（本文 §2~§10） | 形态 2：把 IAM 内嵌进业务单体（本节） |
|---|---|---|
| 部署单元 | IAM 独立进程（`gateway` 或分体 apps）+ 业务应用，两套 | **只有业务应用一个进程**，IAM 打包进去 |
| 账号数据 | IAM 自己的库 | 业务自己的库（同库、表名不改，可启用撞名检测） |
| 前端 | IAM 托管（login-web / 管理台） | 登录页 `embed` 进业务二进制（管理台可外置） |
| 谁签令牌 | IAM 的 OP | 内嵌的 OP（业务进程内） |
| 业务如何鉴权 | `sdk` 跨域本地验签 | 进程内同一套 `sdk` 验签（或直接读内嵌身份） |
| 适合 | 多项目**共享一套账号**、要统一身份 | 单项目想**零运维自带**账号体系（不单独部署 IAM） |
| 取舍 | 需单独运维 IAM（集中升级、私钥单点） | 私钥散落在业务进程、DDL 由各进程跑、无法多实例共享一套账号 |

> 形态 1 对应 `sdk`（RP 侧验签 SDK，`sdk/rp`，唯一对外发布形态）；形态 2 对应内部 `pkg/appassembly`，**不外发布**，仅限 ark-iam 自身 app。

### 11.1 最小装配

```go
import (
    "context"

    "github.com/gin-gonic/gin"
    "github.com/morehao/ark-iam/pkg/appassembly"
    _ "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite" // 或 postgres
    _ "github.com/morehao/golib/glog/driver/zap"
)

func main() {
    app, err := appassembly.New(appassembly.Config{
        Env:          "dev",
        DB:           appassembly.DBConfig{DSN: "postgres://user:pass@host:5432/mydb?sslmode=disable"},
        Redis:        &appassembly.RedisConfig{Addr: "127.0.0.1:6379"}, // 可空
        Domains:      appassembly.DefaultConsoleDomains,                // 部门/人员/角色/菜单最小集
        SameDatabase: true,                                            // IAM 表与业务表同库 → 启用撞名检测
    })
    if err != nil { panic(err) }
    defer app.Close()

    if err := app.RunMigrations(context.Background()); err != nil { panic(err) }

    engine := gin.New()
    if err := app.Mount(engine.Group("")); err != nil { panic(err) }     // /v1/* + /oidc + /install
    if err := app.MountConfig(engine, ""); err != nil { panic(err) }     // 可选：/config.json 运行期配置端点
    engine.Run(":8080")
}
```

启动后：访问 `/install` 完成一次性初始化（建平台管理员）→ 前端（`@morehao/ark-iam-react`）登录。**空库不能直接登录**，必须先走 `/install`（`BootstrapGuard` 会把业务端点拦成 409 并引导到该页）。Go 侧**不内嵌、不托管任何静态前端**；若需向 npm 前端下发运行期配置（`/config.json`），用 `app.MountConfig(engine, basePath)`。

**挂载顺序**：`MountHostResolver`（仅在启用 Host 绑定时）→ `Mount` → `MountConfig` → `MountDirectory`。

- `MountHostResolver(engine)` 挂的是「按请求 Host 解析 issuer/audience/client」的入口中间件，**必须先于 `Mount`**：它每个请求解析一次并写入 `pkg/oidcctx`，之后 `/config.json`、`/v1/platform|tenant` 的鉴权 aud、`/oidc/*` 协议栈的 issuer 才按请求 Host 生效。晚于 `Mount` 注册会让业务路由先命中、请求级 issuer 不生效。
- 是否挂载它由宿主组合根决定：v3 起 Host 解析**常开**（开关 `oidc.enableHostBinding` 已删除），ark-iam 里只有 `apps/gateway` 的组合根恒挂载，其余分体 app 不做 Host 解析、恒用配置的静态 issuer。
- `MountConfig` 的 `/config.json` 读取的正是 Host 解析结果（命中已启用的控制台绑定时，绑定里的 `issuer`/`client_id` 覆盖配置值），因此两者要成对使用。

```go
// 组合根（ark-iam 的 gateway 即如此）：读配置决定是否启用 Host 解析，顺序如上
if gwconfig.Conf.OIDC.EnableHostBinding {
    application.MountHostResolver(engine) // 必须早于 Mount
}
if err := application.Mount(engine.Group("")); err != nil {
    return err
}
if err := application.MountConfig(engine, ""); err != nil {
    return err
}
```

### 11.2 对外契约

| 方法 | 作用 |
|---|---|
| `appassembly.New(Config) (*App, error)` | 实例化；校验 DSN、域依赖闭合、非 dev 安全配置 |
| `App.RunMigrations(ctx)` | 建表（AutoMigrate 只增不删；`SameDatabase=true` 时含撞名检测） |
| `App.Mount(rg *gin.RouterGroup)` | 按 `Domains` 挂 `/v1/{platform,tenant,auth}` + `/oidc` + `/install`，并套鉴权中间件 |
| `App.MountConfig(engine, basePath)` | 挂 `/config.json` 运行期配置端点（仅出配置，不托管静态前端） |
| `App.MountHostResolver(engine)` | 挂按请求 Host 解析 issuer/audience/client 的入口中间件（结果写入 `pkg/oidcctx`）；**必须先于 `Mount`**；v3 起 Host 解析常开，仅 `apps/gateway` 组合根恒挂载（开关 `oidc.enableHostBinding` 已删除） |
| `App.MountDirectory(engine)` | 挂只读目录 API `/v1/rp/directory/*`（在 `Mount` 之后调用，复用其解析出的 KeySource） |
| `App.DBGetter()` / `App.KeySource()` / `App.Redis()` | 供宿主复用连接 / OP 公钥 / Redis 客户端 |
| `App.Close()` | 释放 DB / Redis |
| `Config{Domains, Env, DB, Redis, SameDatabase, AllowExistingTables, Raw, JWKSURL, Issuer, KeySource}` | 装配参数；`JWKSURL` / `Issuer` 供分体部署远程拉 JWKS 验签 |

挂载在宿主指定前缀下时（如 `engine.Group("/iam")`），所有端点会变成 `/iam/v1/*`、`/iam/oidc/*`、`/iam/install`。

### 11.3 Domains 裁剪

- `Domains` 为空 = **全量**（等同形态 1 的全部控制台能力）。
- `appassembly.DefaultConsoleDomains` = 最小集：`core-auth` + `install` + `person` + `user` + `department` + `role` + `menu`。
- 可选企业级域：`tenant` / `application` / `oauth-client` / `connector` / `domain` / `audit` / `machine-user` / `service-account`（或凭据/scope 所在域，以代码为准） / `api-resource` / `invite` / `tenant-app` / `self-service`。
- 域依赖：`role` 依赖 `menu`，缺则 `appassembly.New` 返回 `ErrDomainDependency`。
- ⚠️ 未选 `application` 域时，`/v1/platform/applications` 等应用管理端点**不会挂载**（404 属预期），需要时显式加 `DomainApplication`。

### 11.4 配置要点与坑

| 项 | 说明 |
|---|---|
| `Config.Redis` | 只需配这一处：`pkg/appassembly` 会把实例 Redis 桥接为全局，OP 协议态存储与 SSO 校验共用同一份（无需额外设置全局） |
| `Config.Raw` | 完整 `pkgconfig.Config`（auth 的 OP 需要 issuer / 签名密钥 / cookie / 控制台回调等完整配置）；不传则按精简字段合成 dev 最小配置 |
| **非 dev 私钥** | `Env != dev` 时必须显式配置 OIDC 签名密钥 + `encryptionKey` + `cookieSecure=true`、`allowInsecure=false`，否则 `appassembly.New` fail-closed；dev 下自动内存生成（不落盘） |
| **同库撞名** | `SameDatabase=true` 时，若目标库已存在同名但缺 `id`/`created_at` 的表 → `ErrTableConflict` fail-fast；确属自有表可用 `Config.AllowExistingTables` 白名单放行 |
| **业务表隔离** | 业务自己的表**不要**用 IAM 的连接查询（会被租户隔离插件注入 `tenant_id`），用业务自己的 gorm 连接 |
| 前端 | Go 侧不托管任何静态；登录 / 管理台统一由 npm 包 `@morehao/ark-iam-react` 在宿主前端渲染，运行时配置由 `App.MountConfig` 的 `/config.json` 下发 |

### 11.5 与形态 1 的关系

- 令牌契约完全一致（同一 `contract` 独立 module），业务侧验签代码两种形态通用。
- 两种形态的 IAM 表结构由同一份 `pkg/model` 定义，SQL 级导出导入即可在两种部署之间搬家；不承诺自动双向同步。
- 「多个项目共享一套账号」只能用形态 1（集中部署）：形态 2 的私钥与 DDL 由各业务进程各自持有。

---

## 12. 前端组件接入（@morehao/ark-iam-react 门面包）

> 本节面向**外部业务前端**（React + antd 6），讲如何把本仓的前端能力当第三方库引入，快速获得统一的**登录跳转（OIDC PKCE）+ 请求封装（401 自动跳登录）+ 列表页操作列（actionColumn）+ 设计令牌（themeConfig）**。
>
> 对外只发布**一个**包 `@morehao/ark-iam-react`（聚合了内部 `@ark-iam/{types,api,auth,ui,login,console,install}`，代码与类型均已打进其 `dist`，消费者无需再装内部包）。它以 **ESM 子路径**暴露各层：`@morehao/ark-iam-react/types`、`/api`、`/auth`、`/ui`、`/login`、`/console`、`/install`，可按需引入以减小打包体积；根入口 `@morehao/ark-iam-react` 只 re-export 基础层 `types / api / auth / ui`（**不含** `login / console / install`，页面级能力走显式子路径）。
>
> 它区别于 §4「手工手写 oidcConfig」：§4 演示的是不依赖本仓包的通用接法；本节演示的是**复用 `@morehao/ark-iam-react` 门面包**的接法——两者都能完成 OIDC 登录，后者更省心、且视觉/交互与本仓控制台一致。
>
> 事实源：`packages/react/src`（聚合壳）与 `packages/{auth,api,ui,types}/src`（实现）。本节所有签名与默认值均以这些源码为准。

### 12.1 安装

```bash
pnpm add @morehao/ark-iam-react
# antd / react / react-dom / react-router-dom 作为 peer 由宿主提供（见 §12.7）：
pnpm add antd@^6.7.0 react@^19.3.1 react-dom@^19.3.1 react-router-dom@^7.15.0
```

对外**只装一个包** `@morehao/ark-iam-react`。它按 ESM 子路径暴露四层能力，可按需引入（减小打包体积）：

| 子路径 | 作用 | 关键导出 |
|---|---|---|
| `@morehao/ark-iam-react/types` | 纯类型与错误码枚举（DTO、`BizCode`），**零重依赖** | `BizCode`、各类 `*Req` / `*Resp` 类型 |
| `@morehao/ark-iam-react/api` | 业务 API 客户端（axios 实例 + 拦截器） | `createApiClient`、默认 `request`、`setUserProvider`、`setSessionExpiredHandler` |
| `@morehao/ark-iam-react/auth` | OIDC 登录（PKCE）+ 租户切换 / 登出钩子 | `createAuthProvider`、`fetchRuntimeConfig`、`useTenantSwitching`、`useLogout`、`useAuthGuard` |
| `@morehao/ark-iam-react/ui` | 设计令牌 + 列表页列工厂 + 骨架组件（重依赖） | `themeConfig`、`tokens`、`actionColumn`、`tableScrollX`、`AppShell`、`MainLayout` 等 |
| `@morehao/ark-iam-react/login` | OP 账密登录页（凭证表单 + 多租户选择 + 自助注册/建租户/改密）+ runtime config / 认证 API / install 错误映射 | `LoginPage`、`ensureRuntimeConfig`、`oidcLogin`、`getInstallStatus`、`resolveInstallError` 等 |
| `@morehao/ark-iam-react/console` | 页面级门面（整站管理台：IamProvider / IamRoutes / IamConsoleApp + 平台/租户页面，见 §12.10） | `IamProvider`、`IamRoutes`、`IamConsoleApp`、`OAUTH_CLIENT_DETAIL_ROUTE` |
| `@morehao/ark-iam-react/install` | `/install` 初始化协议/工具 | `installApi`、`getInstallStatus`、`initializeInstall`、`INSTALL_MESSAGES` 等 |
| `@morehao/ark-iam-react`（根） | 只 re-export 基础层 `types / api / auth / ui`（**不含** `login / console / install`） | 基础层全部导出 |

> 建议：**追求体积时用子路径**（如只 `import { BizCode } from '@morehao/ark-iam-react/types'` 不会拉入 antd）；图省事时从根入口引入基础层（`types/api/auth/ui`），页面级能力（`login/console/install`）仍须走对应子路径。
>
> 与 Go「一个 module 多 package 按需计入二进制」的差异：npm 单包靠 ESM 子路径 + tree-shaking 只能减小**打进 bundle 的 JS**，`node_modules` 安装体积与 peer 约束仍是整包粒度——这是 npm 与 Go 的根本差异，门面包已用子路径把「按需」做到最接近。

### 12.2 全局主题：`ConfigProvider theme={themeConfig}`

`@morehao/ark-iam-react/ui` 的唯一设计令牌事实源是 `themeConfig`（源自 `src/theme.ts` 的 `tokens`）。在应用根节点用 antd 的 `ConfigProvider` 套上它，即可让宿主项目的 antd 组件沿用本仓「冷白工程台」视觉：

```tsx
import { ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import { themeConfig } from '@morehao/ark-iam-react/ui'

<ConfigProvider locale={zhCN} theme={themeConfig}>
  <App />
</ConfigProvider>
```

> 也可直接用 `@morehao/ark-iam-react/ui` 的 `AppShell`（内部已包好 `ConfigProvider` + `themeConfig` + `antd App` 上下文，并注入全局等宽数字等结构性微修正）。若宿主已有自己的 `ConfigProvider`，仅引入 `themeConfig` 复用主题即可。
>
> `themeConfig` 是发布后的对外契约，改动按 semver 处理（见 `DESIGN.md` §10 令牌清单）。

### 12.3 登录：`createAuthProvider(opts)`

`createAuthProvider` 是一个**工厂**：它接收配置对象，**返回一个 `AuthProvider` 组件**（不是直接导出一个裸 `AuthProvider`）。把返回的组件包在应用外层即可获得 OIDC（授权码 + PKCE）登录能力。

```ts
import { createAuthProvider } from '@morehao/ark-iam-react/auth'

const AuthProvider = createAuthProvider({
  clientID: 'my_app_web',        // 控制台应用的 application_client.code（= OIDC client_id）
  // issuer: 'https://iam.example.com/oidc', // 显式指定 OP；不传则按下方优先级解析
})

// <AuthProvider><App /></AuthProvider>
```

**参数（`CreateAuthProviderOptions`，全部可选）**：

| 参数 | 类型 | 说明 |
|---|---|---|
| `clientID` | `string` | OIDC `client_id`（= 控制台 `application_client.code`）。未传时依次回退 `/config.json.clientId` → `VITE_OIDC_CLIENT_ID` → `''` |
| `issuer` | `string` | OP 地址（如 `https://iam.example.com/oidc`）。未传时 `/config.json.issuer` → `VITE_OIDC_ISSUER` → `'/oidc'` |
| `redirectPath` | `string` | 授权回调路径（拼在 `window.location.origin` 后）。未传时 `/config.json.callbackPath` → `'/auth/callback'` |
| `postLogoutRedirectPath` | `string` | 登出后回跳路径。未传时 `'/login'` |
| `scope` | `string` | OIDC `scope`（空格分隔）。未传时 `/config.json.scope` → `VITE_OIDC_SCOPE` → `'openid profile email offline_access'`；需要业务自定义权限时显式追加，并在客户端的 `defaultScopes` 中允许 |
| `getExtraQueryParams` | `() => Record<string, string\|number\|boolean>` | 追加自定义授权请求参数 |
| `useRuntimeConfig` | `boolean` | 是否启动先拉 `/config.json`，**默认 `true`**。无 IAM 托管 / 无该端点时置 `false` |
| `runtimeConfigBase` | `string` | `config.json` 拉取基址，默认 `import.meta.env.BASE_URL` |

**配置优先级（务必理解，`props > /config.json > VITE_* > 相对默认值`）**：

| 字段 | props | `/config.json` | `VITE_*` | 默认值 |
|---|---|---|---|---|
| issuer | `opts.issuer` | `issuer` | `VITE_OIDC_ISSUER` | `'/oidc'` |
| clientId | `opts.clientID` | `clientId` | `VITE_OIDC_CLIENT_ID` | `''` |
| redirectPath | `opts.redirectPath` | `callbackPath` | — | `'/auth/callback'` |
| postLogoutRedirectPath | `opts.postLogoutRedirectPath` | — | — | `'/login'` |
| scope | `opts.scope` | `scope` | `VITE_OIDC_SCOPE` | `'openid profile email offline_access'` |

> **`/config.json` 运行时配置**：当 `useRuntimeConfig` 为 `true`（默认），`AuthProvider` 挂载时会先 `fetch` 一次 `{base}config.json`，**拉取完成前先渲染 `null`**（避免用未就绪配置发起错误授权），完成后再按上表优先级构造 OIDC 配置。该端点由后端 `App.MountConfig` 注册（见 §11.2），结构为：

```json
{
  "issuer": "https://iam.example.com/oidc",
  "apiBase": "/v1",
  "oidcBase": "/oidc",
  "installBase": "/install",
  "loginPath": "/login",
  "callbackPath": "/auth/callback",
  "clientId": "platform_admin_web",
  "enabledDomains": ["core-auth", "install", "person", "user", "department", "role", "menu", "application"]
}
```

> **服务端行为（按请求计算，不是固定常量）**：
>
> - `issuer` 优先级：配置项 `oidc.issuer` → 装配参数的 `Issuer` → 兜底按请求派生 `{scheme}://{host}{basePath}/oidc`（scheme 认 `X-Forwarded-Proto`，host 取请求 `Host`、**含端口**）；若命中已启用的控制台绑定（gateway 常开 Host 解析时），绑定里的 `issuer`/`client_id` **覆盖**上述结果。
> - `clientId`（两个内置控制台是不同应用、各有独立 client 与回调白名单）：按请求来源的 `Origin`（缺省用 `Referer`）解析出 `scheme://host`，命中租户控制台回调白名单 → `tenant_admin_web`，命中平台控制台 → `platform_admin_web`（同一 host 两者都命中时优先租户），都不命中回退 `platform_admin_web`。
> - `apiBase` / `oidcBase` / `installBase` / `loginPath` 会带上挂载前缀；`callbackPath` 固定为 `/auth/callback`（不随前缀变化）。
> - `enabledDomains` 是本实例实际挂载的业务域清单（见 §12.10 的域裁剪）。
> - 响应回显请求 `Origin` 并带 `Vary: Origin`，因此**独立 origin 的业务应用可以跨源读取**；端点只含公开配置，不含任何密钥。
>
> 因此**多数外部接入方无需设置任何 `VITE_*`**，只要提供 `clientID`，或让后端 `/config.json` 下发即可。多租户部署时同一 RP 在不同租户域上会读到不同的 `issuer`/`clientId`——这正是按域发现 issuer 的入口（见 §1.2），不要把它当固定值缓存到构建期。
>
> **`VITE_*` 仅作仓内默认**：`VITE_OIDC_ISSUER` / `VITE_OIDC_CLIENT_ID` 是构建期常量，仅为本仓自托管构建提供便捷覆盖；外部项目不应依赖它们（既不方便也不安全），优先用 props 或运行时 `/config.json`。

**独立的运行时配置读取**：若只需单独取配置（不经 `AuthProvider`），可导出 `fetchRuntimeConfig(base?)`：

```ts
import { fetchRuntimeConfig } from '@morehao/ark-iam-react/auth'

const cfg = await fetchRuntimeConfig() // 失败 resolve null，绝不 reject
// cfg: { issuer?, apiBase?, oidcBase?, callbackPath?, clientId? } | null
```

### 12.4 请求：`createApiClient({ baseURL, timeout, headers })`

`createApiClient` 返回一个**已装配拦截器**的 axios 实例（`AxiosInstance`），拦截逻辑与仓内默认单例完全一致：请求自动带 `Authorization: Bearer <access_token>`；业务码非成功时按 `BizCode` 提示；**401 / 令牌失效自动清本地 user 并跳登录页**；`config.silent = true` 可抑制提示。

```ts
import { createApiClient } from '@morehao/ark-iam-react/api'

export const api = createApiClient({
  baseURL: 'https://iam.example.com/v1', // 默认 '/v1'；外部应用通常指向 IAM 的绝对地址
  timeout: 30000,                        // 默认 30000 ms
  headers: { 'X-Client': 'my-app' },     // 追加到每个请求的静态头
})

// 用法：拦截器已把响应体解包为 data.data
const userinfo = await api.get('/auth/userinfo')
// POST
await api.post('/some/resource', { name: 'x' })
```

**`CreateApiClientOptions`（全部可选）**：

| 参数 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `baseURL` | `string` | `'/v1'` | 业务 API 基址（含版本段） |
| `timeout` | `number` | `30000` | 超时（毫秒） |
| `headers` | `Record<string, string>` | — | 追加的静态请求头 |

> 包内还导出一个默认单例 `request = createApiClient()`（`baseURL: '/v1'`），供与 IAM 同源、API 挂在 `/v1` 下的仓内应用直接使用。外部应用建议自建实例并显式传 `baseURL`。
>
> **令牌注入是自动的**：`request` / `createApiClient` 共享同一份 `userProvider`。使用 `useAuthGuard()`（见 §12.5）后，每次请求都会自动带当前登录用户的 `access_token`，无需手工拼 `Authorization` 头。

### 12.5 最小页面示例（`actionColumn` 表格 + 登录跳转）

下面是一个可运行的最小示例：登录态守卫 → `createApiClient` 拉数据 → `actionColumn` 渲染操作列表格。`actionColumn`/`tableScrollX`/`themeConfig` 均来自 `@morehao/ark-iam-react/ui`。

```tsx
// main.tsx
import React from 'react'
import ReactDOM from 'react-dom/client'
import { ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import { themeConfig } from '@morehao/ark-iam-react/ui'
import { createAuthProvider } from '@morehao/ark-iam-react/auth'
import App from './App'

// 工厂返回 AuthProvider 组件；显式传 clientID。若后端有 /config.json 可省略 issuer/useRuntimeConfig。
const AuthProvider = createAuthProvider({ clientID: 'my_app_web' })

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ConfigProvider locale={zhCN} theme={themeConfig}>
      <AuthProvider>
        <App />
      </AuthProvider>
    </ConfigProvider>
  </React.StrictMode>,
)
```

```tsx
// App.tsx
import { useEffect, useState } from 'react'
import { Table } from 'antd'
import { useAuth } from 'react-oidc-context'
import { useAuthGuard } from '@morehao/ark-iam-react/auth'
import { createApiClient } from '@morehao/ark-iam-react/api'
import { actionColumn, textColumn, nameColumn, tableScrollX } from '@morehao/ark-iam-react/ui'

const api = createApiClient({ baseURL: 'https://iam.example.com/v1' })

interface TenantItem {
  id: string
  name: string
  code: string
}

export default function App() {
  const auth = useAuthGuard() // 注册令牌注入、SSO 探测、401 处理
  const [rows, setRows] = useState<TenantItem[]>([])
  const [loading, setLoading] = useState(false)

  // 未登录 → 触发 OIDC 登录跳转（/oidc/authorize）
  useEffect(() => {
    if (!auth.isLoading && !auth.isAuthenticated) auth.signinRedirect()
  }, [auth.isLoading, auth.isAuthenticated])

  useEffect(() => {
    if (!auth.isAuthenticated) return
    setLoading(true)
    api.get<TenantItem[]>('/tenants')
      .then(setRows)
      .finally(() => setLoading(false))
  }, [auth.isAuthenticated])

  if (auth.isLoading || !auth.isAuthenticated) return null

  const columns = [
    nameColumn<TenantItem>({ title: '名称', dataIndex: 'name', onClick: (r) => console.log('detail', r) }),
    textColumn<TenantItem>({ title: '编码', dataIndex: 'code', monospace: true }),
    actionColumn<TenantItem>({
      max: 2,
      actions: (r) => [
        { key: 'edit', label: '编辑', onClick: () => console.log('edit', r) },
        { key: 'delete', label: '删除', danger: true, confirm: '确认删除？', onClick: () => console.log('del', r) },
      ],
    }),
  ]

  return (
    <Table
      rowKey="id"
      loading={loading}
      dataSource={rows}
      columns={columns}
      tableLayout="fixed"
      scroll={tableScrollX(columns)} // 列宽求和得出的 scroll.x，禁止手写固定值
    />
  )
}
```

要点：

- **登录跳转**：`useAuthGuard()` 内部已注册 `setUserProvider`（令牌注入）与 `setSessionExpiredHandler`（401 时清 user）；未认证时调用 `auth.signinRedirect()` 即跳转 `/oidc/authorize`（授权码 + PKCE）。回调页（默认 `/auth/callback`）由 `AuthProvider` 内部的 `react-oidc-context` 处理。
- **操作列 `actionColumn`**：默认最多横排 3 个、超过即收「更多」下拉、永远 `fixed: 'right'`；支持 `danger`（危险红）、`confirm`（二次确认）、`hidden`（运行时隐藏）。**列宽由 `actionColumnWidth(max)` 自动给出，页面禁止手写 `width/title/key/fixed`**（规范见 `DESIGN.md` §7.3 R1）。
- **列宽/横滚**：所有列用 `@morehao/ark-iam-react/ui` 的列工厂（`idColumn`/`nameColumn`/`textColumn`/`timeColumn`/`actionColumn`），`Table` 写 `tableLayout="fixed"` + `scroll={tableScrollX(columns)}`（规范见 §7.3）。

### 12.6 样式与类型说明

- **样式**：所有包**不含独立 CSS 文件**（含 `./login` 账密页——它用 antd 组件 + 内联 `brand`/`tokens` 表达视觉，与 SSO 入口页同构）。视觉由 antd 组件 + `themeConfig`（token）表达，`AppShell` 内联了少量结构性微修正。因此接入方只需 `ConfigProvider theme={themeConfig}`（或直接使用 `AppShell`），**无需额外引入任何 `.css`**；`./login` 的 `LoginPage` 亦是如此，只需保证外层有 `ConfigProvider`。
- **类型**：包以 TypeScript 源码/声明对外，DTO 与枚举集中在 `@morehao/ark-iam-react/types`（如 `BizCode`：`Success=0`、`Unauthorized`、`TokenInvalid`、`TokenExpired`、`PermissionDenied`…）。业务请求/响应类型直接 `import type { ... } from '@morehao/ark-iam-react/types'`。
- **配置类型**：`CreateAuthProviderOptions`（from `@morehao/ark-iam-react/auth`）、`CreateApiClientOptions`（from `@morehao/ark-iam-react/api`）、`RuntimeConfig`（from `@morehao/ark-iam-react/auth`）、`RowAction` / `ActionColumnConfig` 等（from `@morehao/ark-iam-react/ui`）均为具名导出，宿主可获得完整补全。

### 12.7 peerDependencies 版本口径

`@morehao/ark-iam-react` 的 `ui`/`auth` 层深度依赖 antd 6 的 `ConfigProvider` / `theme` / `Table`，且设计令牌是代码事实源。为避免消费者装出**两份 antd**（主题错乱、Context 断裂），React 生态依赖应声明为 **`peerDependencies`**（宿主提供）而非随包打包：

| 依赖 | 建议 peer 版本 | 说明 |
|---|---|---|
| `antd` | `^6.7.0` | 与 `themeConfig` 使用的 token 对齐；**不要**跨大版本（antd 7 主题契约可能不同） |
| `@ant-design/icons` | `^6.3.4` | 与 antd 6 配套 |
| `react` | `^19.3.1` | React 19 |
| `react-dom` | `^19.3.1` | 与 react 同版本 |
| `react-router-dom` | `^7.15.0` | `AuthProvider` 内部用 `BrowserRouter`；宿主若已有路由需同版本 |
| `oidc-client-ts` / `react-oidc-context` | 由 `@morehao/ark-iam-react` 依赖带入 | 一般不必由宿主重复声明 |

> 口径原则：**UI 框架层（react / react-dom / antd / @ant-design/icons / react-router-dom）走 peer**，由宿主统一版本；**纯逻辑/工具依赖（axios 等）由包自身 dependencies 带入**。这样宿主升级 antd 时不会与本仓包冲突，也避免重复打包。门面包 `@morehao/ark-iam-react` 的对外形态：`main`/`module`/`types`/`exports`（含 `./types ./api ./auth ./ui` 子路径）指向 `dist`、`files: ["dist"]`、`publishConfig.access=public`；UI 框架层依赖在 `@morehao/ark-iam-react` 上声明为 **peerDependencies**（其中 antd/@ant-design/icons/react-router-dom 标 `peerDependenciesMeta.optional`，只引 `/types` 的消费者不强制安装它们）。内部四包作为 `@morehao/ark-iam-react` 的 **devDependencies（`workspace:*`）** 参与构建、**不对外发布**。

### 12.8 包构建、仓内 dev 与发布通道

- **构建（门面包）**：`@morehao/ark-iam-react` 的 `pnpm build` = `vite build --config vite.config.lib.ts && tsc -p tsconfig.build.json && node scripts/bundle-dts.mjs`。
  - 多入口 ESM：`dist/{index,types,api,auth,ui,login,console,install}.js`。
  - **代码打进 dist**：内部 `@ark-iam/{types,api,auth,ui,login,console,install}` 的源码被 rollup **打包进** `@morehao/ark-iam-react` 的 dist（不 external），只有第三方依赖（react/antd/axios/oidc-client-ts/react-oidc-context/react-router-dom 等）external——这样才能做到「对外只一个包」，消费者无需再装内部包。
  - **类型打进 dist**：`bundle-dts.mjs` 把内部各包的 `.d.ts` 复制到 `dist/_types/<pkg>/` 并改写其 `@ark-iam/*` 引用为相对路径，各入口 `d.ts` re-export `./_types/<pkg>/index`，消费者拿到自包含类型（不依赖内部包声明）。
  - 依赖解析注意：`_types/api/*.d.ts` 里 `import ... from 'axios'` 等外部模块需能从 `packages/react` 的 node_modules 解析到（真实 `pnpm install` 会依据 `@morehao/ark-iam-react` 的 dependencies/peer 建立链接；仓内手动联调时可临时软链）。
- **仓内 dev 走 src**：各 app 的 `vite.config.ts` 引入 `vite.alias.ts` 的 `arkIamAlias`，把 `@morehao/ark-iam-react/{types,api,auth,ui}`（及内部 `@ark-iam/*`）alias 到对应包 `src`，开发期无需 build；发布/外部消费走 `dist`。这是「双轨」的唯一约定——不要让仓内 app 直接消费 dist，否则改包就要频繁 build。
- **版本与发布（脚本化，非 changesets）**：`scripts/release-packages.mjs` 仅针对门面包 `@morehao/ark-iam-react` 提供 `version <x.y.z>`（改版本）/ `pack`（build + `pnpm pack` 产 tarball）/ `publish [--registry <url>]`；内部四包（含 `@ark-iam/login`）不单独发布。私有 registry / GitHub Packages 的 `@morehao:registry` 与 token 配置见 `.npmrc` 注释模板。发布 scope 为 **`@morehao`**（公共 npm 免费 org）。

### 12.9 宿主内嵌 OP 时挂账密页（`@morehao/ark-iam-react/login`）

> 适用场景：业务应用**自己就是 OP（ark-iam）的宿主**、需要在其 SPA 里直接渲染 ark-iam 的**账密认证页**（`iam.mode: op` 下 OIDC 把浏览器送到 `{origin}/iam/login?authRequestID=…` 的那一跳）。这是「登录本身」的页面，区别于 §12.3 的 `createAuthProvider`（RP 侧「去登录」的 SSO 入口）。若你的应用只是 OIDC Client（RP），**不应**使用本节，用 §12.3 即可。

`LoginPage` 是**自足组件**：不依赖路由、不依赖 `AuthProvider`/任何 Provider 上下文，挂载时会自行加载运行时配置（`ensureRuntimeConfig()`）。宿主只需负责**路由**与**外层 `ConfigProvider`**。

```tsx
// 1) 路由：把 /iam/login 映射到 LoginPage（不要套 AuthProvider/AuthGuard）
import { Route, Routes } from 'react-router-dom'
import { LoginPage } from '@morehao/ark-iam-react/login'

function App() {
  return (
    <Routes>
      <Route path="/iam/login" element={<LoginPage />} />
      {/* 其余业务路由 */}
    </Routes>
  )
}
```

```tsx
// 2) 外层必须有 ConfigProvider（antd 主题 / locale），否则 antd 组件拿不到主题令牌。
import { ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import { themeConfig } from '@morehao/ark-iam-react/ui'

createRoot(el).render(
  <ConfigProvider locale={zhCN} theme={themeConfig}>
    <BrowserRouter>
      <App />
    </BrowserRouter>
  </ConfigProvider>,
)
```

**Props（全部可选）**：

| Prop | 类型 | 默认 | 说明 |
|---|---|---|---|
| `title` | `string` | 「统一身份认证」 | 品牌区主标题 |
| `subtitle` | `string` | 「统一身份认证平台」 | 品牌区副标题 |
| `basePath` | `string` | 从 `window.location.pathname` 推断（`/iam/login` → `/iam`） | IAM 挂载前缀；用于 `107004` 跳 `{basePath}/install`、请求 `{basePath}/oidc/*`、`{basePath}/install/*` |
| `onLoggedIn` | `(continueURL: string) => void` | `window.location.assign(continueURL)` | 登录成功后拿到 `continueURL` 的回调；默认整页跳回业务应用 |

**关于 `basePath`**：组件默认按当前路径推断挂载前缀，`/iam/login` 会推出 `/iam`，多数情况无需显式传；若宿主把登录页挂在非常规前缀（或做反向代理改写了路径），请显式传 `basePath`（如 `basePath="/iam"`，根挂载传 `basePath=""`）。它必须与后端下发 `config.json` 的前缀一致。

**依赖要求**：`./login` 子路径把 antd / `@ant-design/icons` / react / react-dom 作为 **peer**（由宿主提供，见 §12.7）；`axios` 由包自带，无需宿主显式声明。宿主**不要**把登录页包进 `AuthProvider`——账密页直接向 OP 的 `{basePath}/oidc/login` 提交凭证，不参与授权码流程。

**行为覆盖**：`LoginPage` 覆盖 `login` / `register` / `createTenant` / `changePassword` 四个 mode，行为与 ark-iam 自带的 login-web 完全一致（单一实现），宿主无需重复实现这些分支。



### 12.10 页面级接入（`IamRoutes`，一行挂载整个管理台）

> 适用场景：宿主希望**直接复用 ark-iam 的整套管理台页面**（登录 → 侧栏动态菜单 → 各业务页/详情页），而不是自己搭 `MainLayout`、自己维护「菜单树 → 路由」映射。这是「1 行接入页面级能力」，比 §12.3（只给认证 + 请求封装）、§12.9（只给账密页）更上层。
>
> 子路径：`@morehao/ark-iam-react/console`（须走该显式子路径；根入口只 re-export 基础层 `types/api/auth/ui`，**不含** `IamProvider` / `IamRoutes` / `IamConsoleApp`）。
> 事实源：`packages/console/src/console.tsx`（`IamProvider` / `IamRoutes` / `IamConsoleApp` 与纯函数 `buildMenuItems` / `collectRoutes` / `firstRoutablePath` / `filterByDomains`）。

**三个导出与职责**：

| 导出 | 职责 | 是否自带 Router |
|---|---|---|
| `IamProvider` | 认证外壳（`createAuthProvider`）+ 主题（`AppShell`）。只做「认证 + 主题」，不拥有 Router。 | **否**（要求外层已有 Router） |
| `IamRoutes` | 「菜单树 → 侧栏 + 路由」渲染，行为与 ark-iam 自带控制台等价（含登录失败兜底、空态、spinner）。 | **否**（要求外层已有 Router） |
| `IamConsoleApp` | 自托管入口：`BrowserRouter + IamProvider + IamRoutes` 一把装好。 | 是（内部含 `BrowserRouter`） |

**Router 归属（重要）**：库不拥有 Router。宿主已有 Router 时用 `IamProvider` + `IamRoutes`；**无** Router 的裸站才用 `IamConsoleApp`。**不要**把 `IamConsoleApp` 挂在已有 `BrowserRouter` 里（会「Router 套 Router」报错）。

```tsx
// 形态 A（推荐）：宿主已自建 Router —— 门面包不拥有 Router
import { BrowserRouter } from 'react-router-dom'
import { IamProvider, IamRoutes } from '@morehao/ark-iam-react/console'

createRoot(el).render(
  <BrowserRouter>
    <IamProvider config={{ clientId: 'my_console_web' }}>
      <IamRoutes config={{ variant: 'platform', basePath: '/iam' }} />
    </IamProvider>
  </BrowserRouter>,
)
```

```tsx
// 形态 B：宿主无 Router（裸站 / 独立部署）—— 用自托管入口
import { IamConsoleApp } from '@morehao/ark-iam-react/console'

createRoot(el).render(<IamConsoleApp config={{ variant: 'tenant' }} />)
```

> 仓内两个管理台（`apps/platform-admin-web`、`apps/tenant-admin-web`）就是形态 B 的薄壳：`App.tsx` 直接 `<IamConsoleApp config={{ variant: 'platform' | 'tenant' }} />`。

**`IamConsoleConfig` 字段**：

| 字段 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `clientId` | `string` | `/config.json.clientId` | OIDC client_id（= 控制台应用的 `application_client.code`） |
| `issuer` | `string` | `/config.json.issuer` → `VITE_OIDC_ISSUER` → `/oidc` | OP 地址 |
| `apiBase` | `string` | `/config.json.apiBase` → `/v1` | 业务 API 基址 |
| `enabledDomains` | `string[]` | `/config.json.enabledDomains`（缺省视为全量） | 域白名单：过滤 COMPONENT_MAP，未挂载域的入口（侧栏 + 路由）不渲染 |
| `basePath` | `string` | `/` | 挂载基路径（子路径部署传 `/iam`） |
| `variant` | `'platform' \| 'tenant'` | `'platform'` | 控制台形态：决定 `COMPONENT_MAP`、侧栏标题、登录页副标题 |

**域裁剪（`enabledDomains`）**：后端 `/config.json` 按实例实际挂载的域下发 `enabledDomains`（如仅挂载 `core-auth/install/person/user/department/role/menu/application` 的形态 2 实例不会下发 `oauth-client/tenant/domain/...`）。`IamRoutes` 用该白名单过滤 `COMPONENT_MAP`：未在名单内、且声明了 `domain` 的页面，其侧栏入口与路由都不渲染（直接访问其 path 落空态）。宿主也可用 `config.enabledDomains` 显式覆盖。**props 覆盖 runtime**：`config.enabledDomains` 一旦给出（含空数组）即视为宿主拍板，不再回退 `/config.json`。

**可选 `routes` 覆盖 / 收窄页面集**：`IamRoutes` 还接受可选的 `routes: ConsoleRouteDef[]`，用于替换默认 `COMPONENT_MAP`（`ConsoleRouteDef = { path: string; Component: React.ComponentType; domain?: string }`）。默认全量（按 `variant` 决定），传 `routes` 即以此为准，再叠加 `enabledDomains` 裁剪。

**依赖要求**：`./console` 子路径把 `react / react-dom / antd / @ant-design/icons / react-router-dom` 作为 **peer**（由宿主提供，见 §12.7）；`@ark-iam/{ui,api,auth,types}` 已随门面包打进 dist。宿主记得在入口挂 `ConfigProvider`（或直接用 `AppShell`）——`IamConsoleApp` / `IamProvider` 已内置 `AppShell`（含主题），无需重复包裹。

**子路径部署注意**：若 `basePath='/iam'`，Vite 构建需设 `base:'/iam/'`，否则 `/config.json` 拉取与静态资源路径可能 404——这与 §12 顶部「仓内 dev 走 src」的双轨约定一致。

---

## 13. 接入方自定义登录页（`loginPageURL`）

默认所有接入方共用统一登录页（login-web 的 `LoginPage`）。如果你想让自己的应用使用自己的登录界面（品牌 / 布局 / 域名），可以按 **OAuth 客户端** 配置一个自定义登录页地址：**登录页 UI 由你自建，认证仍全部由 IAM 的 `/oidc/*` 端点完成**。

同一套「按 OAuth 客户端配置页面地址」的能力还覆盖另外两个共享页面（各占一个独立字段，与 `loginPageURL` 互不继承，见 §13.8）：

- **§13.6 无应用准入提示页**（`noAppAccessPageURL`）——把默认的 403 静态页换成你自己的提示页；
- **§13.7 登出落地页**（`loggedOutPageURL`）——把默认登出后的统一登录页换成你自己的落地页。

下文 13.1–13.5 是**自定义登录页**的专属契约；13.6 / 13.7 各自独立成节。三列共用同一套写路径校验与运行期校验链（见 §13.8）。

### 13.1 怎么工作

1. 用户在应用发起授权 → IAM 建 `authRequestID` 票据（Redis，`oidc.authRequestTTL` 默认 600 秒）。
2. `/oidc/sso-login` 仍是唯一入口和判定点：有 SSO 会话且可续登 → 直接回 `continueURL`；**需要重新认证**（无 Cookie / `prompt=login` / `max_age` 超期）→ 302 到 `login_page_url?authRequestID=…`。
3. 你的登录页从查询串读 `authRequestID`，调 `/oidc/*` 完成登录；拿到 `continueURL` 后整页跳转。
4. `/oidc/authorize/callback` → `redirect_uri?code` → 用 code 换 token：与统一登录页完全一样。

`authRequestID` 绑定 `client_id` / `redirect_uri` / PKCE challenge / state / nonce，有效期 600 秒。**不要自己拼 `redirect_uri` 或中转 code**，只用平台返回的 `continueURL`。

### 13.2 配置

平台管理台 → OAuth 客户端 → 编辑 →「自定义登录页地址」（接口字段 `loginPageURL`，空串 = 使用统一登录页）。
写路径规则（服务端强校验）：

- 必须是 **HTTPS** 绝对 URL；不带 query / fragment / userinfo；≤ 2048 字符；
- **例外**：`server.env=dev` 或 loopback host（`localhost` / `127.x` / `::1`）允许 `http`（本地联调 / e2e；仍须与已登记的 http `redirect_uris` 同源）。生产一律 https；
- origin 必须与**该客户端某条已登记的 HTTPS `redirect_uris`** 相同（**不是** `allowedOrigins`——它不是登录信任授权）；
- 内置客户端（`source=builtin`）不可配置：写报 `100828`；运行期即使库里有值也走统一登录页；
- 非法值报 `100827`。

**跨源约束**（登录页 origin 与 issuer origin 不同时必须做）：

- **CORS**：该 origin 必须**显式**列在部署配置 `oidc.corsAllowOrigins` 里，否则 IAM 会回落统一登录页（fail-closed）；同源（与 issuer 同 origin）无需 CORS。留空 ≠ 放行（不再接受「白名单空 = 带凭证动态回显任意 Origin」的旧兜底）。
- **Cookie**：`iam_sso_session` 默认 host-only + SameSite=Lax。同站（同 registrable domain 的子域）可用；不同站需 `cookieSameSite: none` + `cookieSecure: true`，且受浏览器第三方 Cookie 策略影响。最稳的是同站子域，或把登录页挂在 issuer 同域路径下（反代）。
- **多 issuer**：登录页要读**本域** `/config.json` 的 `issuer` / `oidcBase`（不要写死中央 issuer）。
- 请求要带凭据：`credentials: 'include'`（axios `withCredentials: true`）。
- IAM 已为登录相关的 6 个 POST 端点（`/oidc/login`、`/login-config`、`/login/selectTenant`、`/login/changePassword`、`/registerPerson`、`/createTenant`）处理 `OPTIONS` 预检（204 + ACAO），浏览器侧无需额外操作。

### 13.3 自定义登录页最小契约

从查询串取 `authRequestID`（参数名就是它）：

| 步骤 | 调用 | 说明 |
|---|---|---|
| 取策略 / 品牌 | `POST /oidc/login-config` `{authRequestID}` | `loginMethods`、`allowPersonCreateTenant`、`appName`、`appLogoURL`、`appHomepageURL` |
| 提交账密 | `POST /oidc/login` `{authRequestID, identifier, password}` | 返回 `OIDCLoginResp` |
| 选租户 | `POST /oidc/login/selectTenant` `{authRequestID, tenantID}` | `requiresTenantSelection=true` 时 |
| 首次改密 | `POST /oidc/login/changePassword` `{authRequestID, currentPassword, newPassword}` | `requiresPasswordChange=true` 时 |
| 自助注册 | `POST /oidc/registerPerson` | 由 `login-config.allowPersonCreateTenant` 决定是否展示 |
| 建租户 | `POST /oidc/createTenant` → 再 `selectTenant` | 零租户 person + `allowPersonCreateTenant` |
| 完成 | `window.location.assign(resp.continueURL)` | 唯一出口 |

**`POST /oidc/login-config` 返回字段**：

| 字段 | 类型 | 含义 |
|---|---|---|
| `loginMethods` | string[] | 本次登录**生效的登录方式**（**组合方式**，非单一标识类型），固定顺序 `username_password` → `email_password` → `phone_password`；当前仅密码组合，未来验证码为 `email_otp` / `phone_otp`。取值 = 应用级允许集合 ∩ D 租户级允许集合（中央/共享 issuer 无租户层）。**空数组表示当前不允许任何登录方式** |
| `allowPersonCreateTenant` | boolean | 是否允许自助注册 / 自助建租户（通道 A 门禁） |
| `appName` | string | 应用展示名（品牌） |
| `appLogoURL` | string | 应用 Logo（品牌） |
| `appHomepageURL` | string | 应用主页（品牌） |

**自定义登录页必须按 `loginMethods` 展示**：

- `loginMethods` 元素是**组合方式** `<标识类型>_<凭证方式>`（当前只有密码组合）：`username_password` → 标识类型 `username`、`email_password` → `email`、`phone_password` → `phone`。**当前密码组合列表**可按如下方式渲染：从每个组合方式推导出标识类型（如去掉 `_password` 后缀得到 `username` / `email` / `phone` 再映射到中文标签），据此展示允许的输入项与标签/占位符；也可拆分为用户名/邮箱/手机号输入项，只展示当前生效组合对应的项。**不要写死三种标识类型**——当前页面只有密码表单（`identifier + password`），`loginMethods: []` 时禁用登录提交并提示「当前未开放任何登录方式，请联系管理员」。内置 `LoginPage` 用单一 `identifier` 输入框，标签/占位符由生效密码组合推导的标识类型动态决定。
- **未来 OTP 分组**：验证码方式 `email_otp`（邮箱 + 验证码）/ `phone_otp`（手机号 + 验证码）尚未实现，当前不会出现在 `loginMethods` 中，配置写入也会被拒；落地后 `loginMethods` 会同时包含密码组合与验证码组合，页面须按**凭证方式分组**（「密码登录」/「验证码登录」）展示各自允许的标识类型，并分别调用对应的密码/验证码登录端点（不复用密码表单）。同一标识类型可同时存在密码与验证码两种方式，二者开关相互独立。
- `/oidc/login-config` 请求失败（业务错误/网络异常，除 `107004` 跳安装页外）时必须 **fail-closed**：提示「加载登录配置失败，请刷新页面重试」并禁用登录提交，不要回落为三种方式全部允许；该接口还会拒绝与请求 issuer 不一致的授权票据（`OIDCSessionNotFound`）。
- 用户提交的 `identifier` 由 IAM 按固定规则判型（含 `@` → 邮箱；长度 ≥ 11 且以 `1` 开头 → 手机号；其余非空 → 用户名），再与凭证方式（`/oidc/login` 恒为 `password`）组合为完整登录方式；标识判型与查库分流是同一实现，页面输入提示应与该判型一致。
- `/oidc/login` 在**密码校验之前**执行同一登录方式门禁（按组合方式在应用级 ∩ D 租户级生效集合内判定）。未开放时返回业务错误码 **`110019`**（`AuthLoginMethodNotAllowedError`，HTTP 200 + 信封 code，`msg` 为「当前登录方式未开放，请更换登录方式或联系管理员」），**不建 SSO 会话、不签发授权码**，并写登录失败审计；页面展示 `msg`，引导用户改用允许的登录方式或联系管理员。
- 登录方式限制的是**组合方式**（标识类型 × 凭证方式），当前只有密码凭证（`identifier + password`），不涉及 connector、验证码或用户个人设置。

**必须覆盖的 `OIDCLoginResp` 分支**：

| 字段 | 你的页面要做什么 |
|---|---|
| `requiresPasswordChange: true` | 进入改密流程（当前密码 + 新密码），成功后回登录（会话已撤销） |
| `requiresTenantSelection: true` + `tenants[]` | 展示租户列表（`recommendedTenantID` 可高亮）→ `/oidc/login/selectTenant` → `continueURL` |
| `personID` 有值、`tenants` 空、`allowPersonCreateTenant: true` | 引导建租户 `/oidc/createTenant` → `selectTenant` |
| `login-config.allowPersonCreateTenant` | 是否展示自助注册入口 |
| `login-config.loginMethods` | 按允许的**组合方式**推导标识类型渲染密码表单输入项；`[]` 时禁用登录并提示；未来按凭证方式分组展示（见上） |
| `continueURL` | 整页跳转；不要自己拼 `redirect_uri` |
| 非零业务码（HTTP 200 + 信封 code） | 展示 `msg`；107004 = 系统未初始化，去 `/install`；110019 = 当前登录方式未开放 |

> 可以复用 `@ark-iam/login` 导出的 `oidcLogin` / `oidcSelectTenant` / `oidcChangePassword` / `registerPerson` / `createTenant` / `getLoginConfig` 与类型（`packages/login/src/api.ts`），不用自己写请求层。

### 13.4 安全责任

自定义登录页会收到用户输入的明文口令。配置 `loginPageURL` 等于**平台明确审核并授权**该 origin 收集口令（只有平台管理员能写这个字段）。你的登录页需要：HTTPS、无第三方脚本、不把口令写日志、不把口令发给除 IAM `/oidc/*` 之外的任何地方；登录页自身的安全漏洞由接入方负责。

### 13.5 校验清单

- [ ] 控制台保存 `loginPageURL` 成功，重新打开详情能看到
- [ ] 已配的 client：authorize → 302 到 `loginPageURL?authRequestID=…` → 走通登录 → 回到原 `redirect_uri` 拿到 code
- [ ] 未配的 client：还是统一登录页
- [ ] 有有效 SSO Cookie：不弹自定义页，直接续登
- [ ] 多租户 / 临时密码 / 零租户 / 自助注册 四个分支都能过
- [ ] 跨源时：`oidc.corsAllowOrigins` 已含该 origin；真实浏览器里 Cookie 能落下、`/oidc/sso-login` 能静默续登

### 13.6 无应用准入提示页（`noAppAccessPageURL`）

**它是什么**。开启应用准入门禁（`oidc.enforceAppAccess`）后，静默续登（`/oidc/sso-login`）如果在这个客户端所属应用下**找不到任何有准入的租户**，IAM 会渲染一张「你暂无该应用的访问权限」的静态 403 页（`noAppAccessHTML`）。想让这张页用你自己的品牌 / 文案 / 后续引导，就按 OAuth 客户端配一个 **无应用准入提示页** 地址：**页面 UI 由你自建，IAM 只做校验 + 302 重定向**。

| 形态 | 值 |
|---|---|
| 控制台字段 | 「无应用准入提示页地址」（平台管理台 → OAuth 客户端 → 编辑 / 详情） |
| JSON 字段（Create / Update / Detail） | `noAppAccessPageURL` |
| 数据列 | `application_client.no_app_access_page_url`（`varchar(2048) NOT NULL DEFAULT ''`） |
| 空串含义 | 使用平台默认 403 静态页（行为与发布前逐字节一致） |

**触发条件**（唯一入口：`/oidc/sso-login` 的 `ErrSilentLoginNoAppAccess` 分支）：

1. 用户带着 `iam_sso_session` Cookie 调 `/oidc/sso-login?authRequestID=…`；
2. `CompleteLoginBySession` 返回 `ErrSilentLoginNoAppAccess`（本客户端应用下没有任何有准入的租户）；
3. 该 client 配了 `no_app_access_page_url` 且运行期校验通过 → **302 到 `noAppAccessPageURL?error=no_app_access`**；否则 → 原 **HTTP 403 + `noAppAccessHTML`**（逐字节不变）。

**自定义页收到的参数（固定契约，只有这一个）**：

- 唯一查询参数 `error=no_app_access`，**值固定**（IAM 常量，不从请求参数复制）。
- **不带** `authRequestID` / `client_id` / `state` / `tenantID` / `personID` / `redirect_uri` —— 一个都不传。接入方拿不到授权请求句柄。
- 该 302 响应会带 `Referrer-Policy: no-referrer`（防原始 `/oidc/sso-login?authRequestID=…` 经 Referer 泄露）。
- 只用于**展示**：谁都能自己拼出 `?error=no_app_access` 这个 URL，**禁止**据此做权限判断。
- **明确接受 HTTP 状态码变化**：自定义生效时 IAM 返回 **302**；依赖「IAM 一定回 403」的接入方就保持字段为空。
- 这一分支**不签发授权码或令牌、不完成 AuthRequest、不重新进登录流程**（拒绝审计 `writeAppAccessDeniedAudit` 照常写）。

**两道防线**：

- **未配置**（字段为空）→ 原 HTTP 403 + `noAppAccessHTML`；
- **配置了但校验不过** → 同样回落原 403 静态页；
- 403 页**没有认证交互**：它不收口令，不是登录页（要收集口令请用 §13 的 `loginPageURL`）。

**运行期校验（三列共用一条链，见 §13.8）**——以下任一不满足即回落默认 403 页：client 不存在 / 停用 / `source=builtin`；`authRequestID` 的 issuer 与请求 issuer 不一致；URL 结构非法（超 2048、非 https、带 userinfo / query / fragment、空分隔符 `?` `#`）；页面 origin 不再属于该 client 当前登记的 `redirect_uris`；跨源时未列入 `oidc.corsAllowOrigins`。

**写路径规则**（与 `loginPageURL` 完全同款，`pkg/urlsafe.ValidatePageURL` 是唯一事实源）：

- 空串合法（= 清空配置，回落默认 403 页）；非空必须是 **HTTPS 绝对 URL**，无 query / fragment / userinfo，≤ 2048 字符；
- **例外**：`server.env=dev` 或 loopback host（`localhost` / `127.x` / `::1`）允许 `http`；
- origin 必须与**该客户端某条已登记的 HTTPS `redirect_uris`** 相同（**不含** `allowedOrigins`；也不得用 `post_logout_redirect_uris` 当授权依据）；
- 内置客户端（`source=builtin`）拒写：报 **`100843`**；运行期即使库里有值也回落默认页；
- 非法值报 **`100829`**；
- 改 `redirect_uris` 时，同一次更新会**重新校验三个非空页面字段**（含本列）——改掉已登记的回调 origin 会让原有的自定义页地址立刻失信任。

**跨源约束**：与登录页同款——页面 origin 与 issuer origin 不同时，该 origin 必须**显式**列在 `oidc.corsAllowOrigins`，否则回落 403 静态页（fail-closed）；同源无需。留空 ≠ 放行。（这一页是**顶层 302 导航**，不需要 CORS 请求头；`corsAllowOrigins` 在这里作为平台级额外 origin 信任边界，三页一致。）

**校验清单**：

- [ ] 控制台保存「无应用准入提示页地址」成功，重新打开详情能看到
- [ ] `enforceAppAccess=true` 且该 client 应用下无任何有准入的租户 + 已配 `noAppAccessPageURL` → `/oidc/sso-login` 302 到 `noAppAccessPageURL?error=no_app_access`（`Location` 只有这一个 query 参数、带 `Referrer-Policy: no-referrer`）
- [ ] 未配 / 校验不过（脏 URL、跨源未列 `corsAllowOrigins`、client 停用）→ 原 HTTP 403 + 默认静态页
- [ ] 自定义生效时**拿不到** authRequestID（Location 里没有）；无授权码、无令牌
- [ ] 跨源时 `oidc.corsAllowOrigins` 已含该 origin

### 13.7 登出落地页（`loggedOutPageURL`）

**它是什么**。`/oidc/end_session` 完成登出（撤 SSO 会话 + 吊销 refresh + 入队 back-channel logout）后，默认 302 到 `/oidc/logged-out`，再由它 302 到统一登录页（`oidc.frontendLoginURL`）。想让「默认登出」的收尾落在你自建的落地页，就按 OAuth 客户端配一个 **登出落地页**：**它只替换「默认落地」这一跳，不改变协议回调**。

| 形态 | 值 |
|---|---|
| 控制台字段 | 「登出落地页地址」（平台管理台 → OAuth 客户端 → 编辑 / 详情） |
| JSON 字段（Create / Update / Detail） | `loggedOutPageURL` |
| 数据列 | `application_client.logged_out_page_url`（`varchar(2048) NOT NULL DEFAULT ''`） |
| 空串含义 | 原默认落地（`/oidc/logged-out` → 统一登录页） |

**什么情况下才生效**（四条同时满足才用自定义落地页，否则原 `RedirectURI`）：

1. 本次 `/oidc/end_session` **没有显式提供** `post_logout_redirect_uri`（请求元数据 `ExplicitPostLogoutRedirectKey` 判定；不能靠比对 RedirectURI——OP 会把 `state` 合并成 `/oidc/logged-out?state=abc`）；
2. OP 返回的 `RedirectURI` 属**默认登出路径** `/oidc/logged-out`（允许带 OP 合并的 `state` query）；
3. 有 **OP 验签过的** `id_token_hint`：`IDTokenHintClaims.azp` 非空且等于本次 `ClientID`（且 token issuer == 请求可信 issuer）；
4. 该 client 的 `logged_out_page_url` 通过运行期校验（走 §13.8 同一条链）。

**自定义页收到的参数：无**。**不透传 `state`**——只 302 到 `loggedOutPageURL` 的原文，没有 query。

**优先级（拍板）**：

| 优先级 | 条件 | 行为 |
|---|---|---|
| P0 | OP 判定登出请求非法 | 保留 OP 原错误响应（如 `post_logout_redirect_uri invalid` 400），**不得**回退自定义页去绕过校验 |
| P1 | 显式 `post_logout_redirect_uri` 通过 OP 白名单校验 | 用 OP 原 RedirectURI，**保留协议 `state`**（`…?state=…`） |
| P2 | 默认登出路径 ∧ 可信 client ∧ `logged_out_page_url` 有效 | 302 到自定义落地页（不带 state） |
| P3 | 其它 | 原 `/oidc/logged-out` → 统一登录页 |

**要点**：

- **显式 `post_logout_redirect_uri` 永远优先**，自定义字段只替换默认落地路径——要确定性协议回调 + `state`，请用显式 `post_logout_redirect_uri`（该地址必须在 `post_logout_redirect_uris` 白名单内，见 §8.1）。用自定义落地页当「协议回调」是错用：它不带 state。
- **只认 OP 验签过的 `id_token_hint` 的 `azp`**：`IDTokenHintClaims == nil` → 回落；`azp` 空或 `!= ClientID` → 回落。**只给 `client_id` 没 `id_token_hint` 不足以绑定 client**（zitadel 无 hint 时也能按 `client_id` 查到 client，但它证明不了「这次登出属于它」）→ 回落 `/oidc/logged-out` → 统一登录页。
- **直接访问 `/oidc/logged-out`（哪怕带 `?client_id=xxx`）永远统一登录页**——它没有可信 client 上下文，不猜；`LoggedOut` 行为不变。
- 无 hint 但有有效 SSO cookie：原会话撤销照常生效，页面回落统一登录页（不因此改自定义页）。
- 页面解析 / 选择放在原有撤销 + 通知 + 入队**之后**：解析失败 / 未配置 → 原 RedirectURI，**绝不中断登出**；主会话撤销失败或 subject 无法解析 → 也沿用原默认回跳（不会跳「登出成功」页）。
- GET 与 POST 两种 `end_session` 分流一致（都识别显式回调元数据）。
- 多 issuer 同 client code 各配各的（按请求可信 issuer 解析）；两个 client 各自的落地页不串。

**写路径规则 / 跨源约束**：与 §13.6 同款——空串合法；HTTPS 绝对 URL（dev / loopback 例外）、无 query / fragment / userinfo、≤2048；origin 必须等于某条已登记的 `redirect_uris` origin（不含 `allowedOrigins` / 不看 `post_logout_redirect_uris`）；内置客户端拒写；跨源必须已列 `oidc.corsAllowOrigins`，否则回落。本列独立错误码：非法值 **`100844`**，内置客户端拒写 **`100845`**。

**校验清单**：

- [ ] 控制台保存「登出落地页地址」成功，重新打开详情能看到
- [ ] 有效 `id_token_hint`（`azp` 匹配）+ 无显式回调 → 302 到 `loggedOutPageURL`（Location 里无 state）
- [ ] 有效 hint + 合法显式 `post_logout_redirect_uri` → 显式优先、保留 state
- [ ] 显式回调非法 → OP 原 400 错误响应（**不回退**自定义页）
- [ ] 默认登出带 `state` → 正确识别默认路径；自定义页**不带 state**
- [ ] 只给 `client_id` 没 hint → 统一登录页
- [ ] 直接访问 `/oidc/logged-out?client_id=xxx` → 统一登录页
- [ ] client 停用 / builtin / 跨源未列 `corsAllowOrigins` / 脏 URL → 原默认

### 13.8 三列独立：无隐式 fallback

`login_page_url` / `no_app_access_page_url` / `logged_out_page_url` 是 `application_client` 上**三个互相独立的列**，**禁止任何隐式回落 / 继承**（不得 `logged_out_page_url` 空 → 用 `login_page_url`，反之亦然）。每个字段为空 → 就用**它自己**的默认页：

| 字段 | 触发 | 自定义页收到 | 空值回落 |
|---|---|---|---|
| `login_page_url`（§13.1–13.5） | 需要交互式登录 | `authRequestID` | 统一登录页 |
| `no_app_access_page_url`（§13.6） | 静默登录 → 无应用准入 | 固定 `error=no_app_access`（仅此一个） | 原 HTTP 403 静态页 |
| `logged_out_page_url`（§13.7） | 有可信 client 的默认登出回跳 | 无（不透传 state） | 原 `/oidc/logged-out` → 统一登录页 |

**允许**你自己把三列填成同一个 URL（此时页面自己处理「没 authRequestID 的访问」）——这是你的显式选择，不是平台替你继承。

**三列共用一条写路径校验**（`pkg/urlsafe.ValidatePageURL`，唯一事实源）：空串合法；≤2048（TrimSpace 后）；HTTPS 绝对 URL（`server.env=dev` 或 loopback host 允许 http）；无 userinfo / query / fragment（**含空分隔符 `?` `#`**）；origin 必须等于该 client 本次写入后某条 `redirect_uris` 的 origin（**不含** `allowedOrigins`；**不得**用 `post_logout_redirect_uris` 当授权依据）。**改 `redirect_uris` 时同一更新会重新校验全部三个非空字段**。

**三列共用一条运行期校验链**（`pkg/oidcpage.Resolve`）：可信 issuer → `CrossTenantContext` 按 `{code, issuer, status=enable}` 查 client → 不存在 / 停用 / builtin / 字段空 → 回落 → URL 结构复查 → **origin 仍属该 client 现存 `redirect_uris`** → 跨源必须命中 `oidc.corsAllowOrigins` → 任一失败 log + 返回对应默认页。

**错误码**（`pkg/code`，application client 段）：`100827` loginPageURL 非法 / `100828` 内置客户端 loginPageURL 拒写 / **`100829`** noAppAccessPageURL 非法 / **`100843`** 内置客户端 noAppAccessPageURL 拒写 / **`100844`** loggedOutPageURL 非法 / **`100845`** 内置客户端 loggedOutPageURL 拒写。

### 13.9 三列共用的运维提醒

- 上线只多两列（`no_app_access_page_url` / `logged_out_page_url`），默认空串 → 0 行为变化；回滚：清空该 client 字段（一次 PUT）立回默认，或代码回滚（旧代码忽略新列）。
- 不设 feature flag：字段空即关。
- 编辑是全量覆盖（Update 是全量语义）：控制台提交时必须同时带上三列，否则保存会把已配的地址清空。

---

## 14. MCP 资源服务器与用户委托授权（resource_delegated）

> 本节是**路径 C**，面向要给 MCP 客户端提供受保护资源（tools / API）的业务服务（**资源服务器**）及其接入的 **MCP 客户端**。与 §4–§8 的旧 OIDC RP 接入分开：不接 OIDC 登录、不把 ID Token 或旧 OIDC access token 当 API 凭证；资源验签缺省只接受平台 issuer 签发的 `token_profile=resource_delegated` access token，要接服务账号须逐资源显式 `WithAcceptedTokenProfiles(resource_delegated, resource_client_credentials)` opt-in（内置 `/mcp/v1` 三个资源已显式接受两者，并已发布 RFC 9728 PRM）。协议概念见 [sso-oidc-concepts.md](sso-oidc-concepts.md) §3.4.1 / §3.6.7 / §5.5。

### 14.1 与旧 OIDC RP 的边界

| 维度 | 旧 OIDC RP（§4–§8） | MCP 资源服务器（本节） |
|---|---|---|
| 目标 | 用户登录（ID Token）+ 以 `person` 身份访问业务 API | 用户把自己的权限**委托**给 MCP 客户端，访问指定资源 |
| 令牌 | ID Token（10 min）+ 旧 OIDC access token（`aud`=client_id，无 `token_profile`） | 资源 access token（`aud`=唯一资源 URI，`token_profile=resource_delegated`，`typ=at+jwt`，TTL ≤900s；**无 ID Token**） |
| 客户端 | `application_client` | 同一 `application_client`（需 `allowResourceAuthorization=enable`）或 CIMD URL 客户端 |
| 授权范围 | 按 `default_scopes` + 角色 `groups` | 资源目录的 scope（`iam_api_resource_scope`）+ 用户逐次同意生成的 grant |
| 资源发现 | `{issuer}/.well-known/openid-configuration` | 平台 issuer 的 RFC 8414 元数据或 OIDC Discovery；资源服务器另发布 RFC 9728 PRM |
| 校验器 | `rp.Verifier`（默认**只接受 legacy**） | `rp.ResourceVerifier`（**缺省只接受 `resource_delegated`**；显式 `WithAcceptedTokenProfiles` 可加 `resource_client_credentials`） |
| issuer | 平台 issuer 或 D 租户 issuer | **仅平台 issuer**；D 租户 issuer / D 专用实例不提供资源 profile，也不提供 RFC 8414 与同意入口 |
| 撤销 | SSO 会话 / SLO / refresh 轮换 | grant 版本 + 行锁 / RFC 7009 `/oidc/revoke`；与旧 OIDC 的 SLO 链路相互独立 |

**共同点**：同一个平台 issuer（`iss`）、同一套签名密钥与**同一个 `/oidc/keys`**；没有第二个 issuer、没有第二套 JWKS，也不存在 `/oauth-as` 独立授权服务器。

### 14.2 发现、端点与 PRM

| 端点 | 说明 |
|---|---|
| `GET /.well-known/oauth-authorization-server/oidc` | RFC 8414 元数据，**仅平台 issuer**；与平台 `GET /oidc/.well-known/openid-configuration` **同一份 JSON 字节**。本仓平台 issuer 默认 `{origin}/oidc`，路径 = `/.well-known/oauth-authorization-server` + issuer.path；自定义域 Host 请求返回 404 |
| `GET /oidc/.well-known/openid-configuration` | 平台 issuer 与 RFC 8414 同快照；自定义域仍返回该 issuer 既有 Discovery |
| `GET /oidc/authorize` | 带 `resource` → 资源 profile（见 §14.5）；不带 `resource` → 旧 OIDC |
| `POST /oidc/oauth/token` | 资源 profile 的 `authorization_code` / `refresh_token`（见 §14.6） |
| `POST /oidc/revoke`、`POST /oidc/oauth/introspect` | 按 token 所属 profile 路由；见 §14.8 |
| `GET /oidc/keys` | 唯一 JWKS（旧 OIDC 与资源 profile 共用） |
| `GET/POST /oauth/resource/consent` | 资源同意 JSON API（不写入 discovery，见 §14.5）；浏览器页面为 `{FrontendLoginURL}/consent`（默认 `/login/consent`） |

平台两份元数据都声明 `authorization_response_iss_parameter_supported: true` 与 `client_id_metadata_document_supported: true`；`/oauth/resource/consent`、PRM 均不在发现元数据里。

**PRM（RFC 9728）由资源服务器自己发布**：第三方资源服务器在自身域名下提供 `GET /.well-known/oauth-protected-resource`（IAM 不代第三方资源托管 PRM）；内置 `/mcp/v1` 三个 resource 已按 RFC 9728 的 path 规则提供 `GET /.well-known/oauth-protected-resource/mcp/v1/<resource>`，并在 401/403 的 `WWW-Authenticate` 里带 `resource_metadata` 指向它（`resource` = 该资源 audience、`authorization_servers=[平台 issuer]`、`scopes_supported` = 该资源启用 scope、`bearer_methods_supported:["header"]`）。第三方资源服务器示例：

```json
{
  "resource": "https://mcp.example.com/mcp",
  "authorization_servers": ["https://iam.example.com/oidc"]
}
```

- `authorization_servers` 填**平台 issuer**（不是租户自定义域 issuer）；`resource` 必须与登记的 `iam_api_resource.audience` 完全一致。
- 无令牌/令牌无效时返回 `401`，建议在 `WWW-Authenticate: Bearer` 里带 `resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource"`，引导客户端发现 PRM。
- 客户端用 RFC 8414（优先）或 OIDC Discovery 从平台 issuer 取 `authorization_endpoint` / `token_endpoint` / `revocation_endpoint` 等；不要硬编码旧路径或自造端点。

### 14.3 客户端类型与登记

| 形态 | 如何登记 / 解析 | 约束 |
|---|---|---|
| **预注册客户端**（`application_client`） | 同 §3.2 创建客户端（`issuer`=平台 issuer、`status=enable`），另把 `allowResourceAuthorization` 设为 `"enable"`。默认 `"disable"` 时带 `resource` 的授权被拒 `unauthorized_client`，不会回退旧 OIDC | `tokenEndpointAuthMethod`：`none`（public）/`client_secret_basic`/`client_secret_post`；`redirectURIs` 精确（HTTPS；public 另见 loopback）；`grantTypes` 含 `authorization_code`（要 refresh 含 `refresh_token`）；`responseTypes` 含 `code`；资源 profile **强制 S256 PKCE**（不依赖 `requirePKCE` 列）；`client_id` 是该 client 的 `code` |
| **CIMD URL 客户端**（公共客户端） | 不建 `application_client`、不发 secret；`client_id` 就是一个公网 HTTPS 文档 URL。平台台先用 `POST /v1/platform/oauth-trust-domains` 配信任域：`{"domain":"mcp-client.example.com","purpose":"cimd","verifiedBy":"…","note":"…"}`（`purpose=cimd`、`status=enable`；支持精确域名与 `*.example.com` 子域） | 文档必须可公网 HTTPS 抓取（禁 3xx 跟随；默认 5s 超时、5 KiB 响应上限；SSRF 防护拒绝私有/回环/保留地址；缓存 `iam_oauth_cimd_client` 默认 5 分钟，失败/过期不回落）；文档 `client_id` 必须等于 URL；`token_endpoint_auth_method=none`；`redirect_uris` 仅 HTTPS 或 IP literal loopback；`grant_types` 仅 `authorization_code`/`refresh_token` 且必须含 `authorization_code`；`response_types` 仅 `code`；`application_type` 为 `web`/`native`；**资源与 scope 只认目录，文档里的资源/额外 scope 声明无效**；强制 S256 |
| **loopback 原生公共客户端** | 预注册或 CIMD 客户端登记 loopback redirect（如 `http://127.0.0.1:18765/callback`） | **仅资源 profile 的公共客户端**允许 `http://127.0.0.1:<port>/<path>` 或 `http://[::1]:<port>/<path>` 的**端口变化**；scheme/host/path/query 精确（不做前缀）、host 必须是 IP literal（`127.0.0.1`/`[::1]`，不接受 `localhost` 或其它 127/8）、无 userinfo/fragment；强制 S256。旧 OIDC 的 redirect 仍**精确匹配**、不支持动态端口 |

- **旧 OIDC 的 CIMD** 是另一条策略：必须由平台台 `POST /v1/platform/oauth-cimd-policies`（`{"clientID":"https://…/client.json","applicationClientID":"<预注册 client 主键>"}`）启用绑定；旧 OIDC `GetClientByClientID` 才接受该 URL，并把绑定 `application_client` 与 CIMD 文档的 `redirect_uris` / `grant_types` / `response_types` / allowed scopes 取**交集**，TTL/backchannel 取绑定 client，强制 `token_endpoint_auth_method=none` + S256 PKCE；无 policy、policy 停用、绑定 client 停用、issuer 非平台、信任域缺失、文档非法或交集为空一律拒绝（不回退注册表）。资源 profile 的 CIMD 不需要该 policy。
- 本期**不做 DCR**；CIMD 不是 DCR、也不自授权限。

### 14.4 资源、scope、订阅与客户端 opt-in（授权前准备）

1. **准备租户域名**：资源的 `audience` 是用户最终看到的资源 URI（如 `https://mcp.example.com/mcp`，必须是规范 HTTPS URI，精确匹配、全局唯一且含软删行唯一）。**只有 `audience` 的 host 与本租户某条已验证/生效域名（`iam_domain` 的 `verified`/`tls_ready`/`active`）精确相等（大小写不敏感；子域/父域都不自动通过）时，创建资源才会自动置 `verification_status=verified`**；否则为 `pending`，而当前管理面没有把 `pending` 改为 `verified` 的接口——请先完成域名控制权验证，再登记资源（`audience` 全局唯一，含软删行，登记前确认 URI）。
2. **租户登记 MCP 资源**：租户台调用 `POST /v1/tenant/mcp-resources`（需系统管理员）：
   ```json
   {"appID":"<本租户自有且启用的应用 ID>","audience":"https://mcp.example.com/mcp","name":"订单 MCP","description":"…","logoURL":"https://mcp.example.com/logo.png"}
   ```
   响应 `{"resourceID":"…"}`。资源初态 `status=disable`、`verification_status=pending|verified`；随后必须显式启用并确认已验证：
   ```bash
   curl -X PATCH http://localhost:8083/v1/tenant/mcp-resources/<resourceID>/status \
     -H "Authorization: Bearer <租户管理员 token>" -H "Content-Type: application/json" \
     -d '{"status":"enable"}'
   ```
   `verification_status=verified` 且 `status=enable` 才能被授权；`audience`、`appID` 创建后不可改；`logoURL`/`termsURL`/`privacyURL` 决定同意页展示（需与资源同 host 的 HTTPS 或留空）。
3. **定义 scopes**：`POST /v1/tenant/mcp-resources/{resourceID}/scopes`，body `{"code":"orders.read","name":"读取订单","description":"…"}`；scope 是资源下唯一编码，停用/删除后不再授予，grant 中已停用的 scope 不续签。配额（每租户资源数 / 每资源 scope 数）见平台台 `GET /v1/platform/oauth-quota`。
4. **使用租户订阅（资源归属租户自用免订阅）**：其他租户通过 `POST /v1/tenant/api-resource-subscriptions` body `{"resourceID":"…"}` 订阅，`DELETE /v1/tenant/api-resource-subscriptions/{resourceID}` 取消；`GET /v1/tenant/api-resource-subscriptions` 可看可订阅目录；取消订阅后，旧 refresh 立即 `invalid_grant`。
5. **应用准入**：资源绑定应用（`app_id`）与资源归属租户必须归属合规（`app.owner_type=tenant` 且 `app.owner_tenant_id=资源 owner_tenant_id`、应用为 `enable`）；用户还须满足 `enforceAppAccess` 开启时的应用准入（`application.CheckUsable`：应用 ∧ 租户订阅应用 ∧ 用户应用准入，见 §3.5）。使用租户若是资源归属租户，不需要订阅资源本身。
6. **客户端 opt-in**：按 §14.3 给预注册客户端设 `allowResourceAuthorization=enable`，或配置 CIMD 信任域；**不需要**给旧 OIDC 的客户端加 `resource` 到 `grantTypes`。
7. **管理面查看/撤销授权**：个人中心 `GET /v1/auth/me/oauth-grants`、`GET /v1/auth/me/oauth-grants/{grantID}`、`POST /v1/auth/me/oauth-grants/{grantID}/revoke`；租户台 `GET /v1/tenant/oauth-grants`、`POST /v1/tenant/oauth-grants/{grantID}/revoke`、`POST /v1/tenant/oauth-grants/revoke-by-resource`；平台台 `POST /v1/platform/oauth-grants/revoke`（可按 `tenantID`/`personID`/`clientID`/`resourceID` 兜底撤销）。详见 [api-reference.md](api-reference.md)。

### 14.5 授权请求与同意流程

**授权请求**（浏览器导航到平台 issuer 的 `/oidc/authorize`，GET only）：

| 参数 | 要求 |
|---|---|
| `response_type` | `code` |
| `client_id` | 预注册 `code`（需 opt-in）或 CIMD URL |
| `redirect_uri` | 必须精确命中客户端登记（资源 profile 公共客户端可按 §14.3 的 loopback 规则） |
| `scope` | 空格分隔；至少一个该资源下启用的资源 scope；要 refresh 必须包含 `offline_access`（`offline_access` 不是资源 scope，但授权集合必须含它）；不存在的/停用的/未订阅 scope → `invalid_scope` |
| `resource` | **恰好一个非空**，逐字节等于启用且已验证的 `api_resource.audience`；缺失/空/重复/多值 → `invalid_target`；**`openid` 与 `resource` 同请求 → `invalid_request`**（本期不双发令牌） |
| `state` | 建议必带；成功与错误回调原样回传 |
| `code_challenge` / `code_challenge_method` | 必须 `S256`（缺/plain → `invalid_request`） |

- 校验通过后：资源 profile **复用既有 SSO 会话 `iam_sso_session`**（与 §4 同一登录态，不新增登录端点）。当前路由装配没有给资源适配器设置登录跳转（`LoginURL` 为空）：**无有效会话或尚未选定租户时，直接以 `error=login_required` 302 回已登记 redirect**（带 `state`/`iss`），不会自动跳登录页——客户端需先用既有登录页建立 SSO 会话，再重新发起资源授权。有有效会话时创建授权事务并 **302 到同意页** `{FrontendLoginURL}/consent?consent_token=<consentToken>`（默认 `/login/consent`）。**每次资源授权都要显式同意**；`prompt=none` 无既有同意上下文 → 返回 `consent_required`（不静默签发）。
- 授权错误（参数/客户端/scope/resource 校验失败）：在可以信任 `redirect_uri` 时 3xx 回该 redirect，query 带 `error`、`error_description`、`state`、**`iss`**（RFC 9207）；不可信 `redirect_uri` 或未知客户端直接 4xx，不重定向。
- 同意页（login-web）不是独立协议端点：浏览器先落到 `{FrontendLoginURL}/consent?consent_token=…`；页面同源调用 JSON API：
  - `GET /oauth/resource/consent?consent_token=<consentToken>` → `ResourceConsentContext`（**不消费** token，可刷新页面重读；含 client、resource、scope 列表/已授状态、租户/成员等展示信息）；
  - `POST /oauth/resource/consent`，JSON body **只含** `{"consentToken":"…","decision":"approve"|"deny"}`（也兼容 form 编码）→ `200 {"continueURL":"…"}`；`approve` 的 continueURL 带 `code`+`state`+`iss`，`deny` 的 continueURL 带 `error=access_denied`+`state`+`iss`（不写 grant）。
- **consentToken**：高熵一次性令牌（Redis `oauthas:consent:<token>`，TTL 5 分钟）；GET 可重复读、POST 用 `GETDEL` 原子消费；绑定当前 SSO 会话（`sessionID`/`personID`/`tenantID`）、授权事务（`authRequestID`）与 scope 快照；过期、重放、会话或授权事务不匹配 → `403 invalid_consent_token`；无会话 → `403 login_required`；页面只能 `approve`/`deny`，**不能扩 scope**；页面停留期间成员/订阅/应用准入/scope 变化 → `403 access_denied` 或 `invalid_scope`；跨站/非白名单 Origin → `403 invalid_request`（独立路由，不继承 `/oidc/*` 的 CORS）。
- **grant 语义**：`iam_oauth_grant` 按 `(issuer, tenant_id, person_id, client_kind, client_id, resource_id)` 唯一；同意时 `version+1`、`scopes` 取并集（含 `offline_access`）、`status=active`；重新同意复用同一行；任何 scope 变化或重新同意都会使旧 refresh 族（按旧 version 快照）立即失效；撤销后重新同意仍复用同一行并回到 `active`。`iam_oauth_grant_request` 以 `request_id` 关联授权事务（刷新族沿用同一 `request_id`）。

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户浏览器
    participant C as MCP 客户端
    participant OP as 平台 issuer（/oidc）
    participant CP as 同意页（/login/consent）
    participant RS as MCP 资源服务器

    C->>RS: 无令牌调用
    RS-->>C: 401 + WWW-Authenticate（resource_metadata → PRM）
    C->>RS: GET /.well-known/oauth-protected-resource
    RS-->>C: resource=资源 URI, authorization_servers=[平台 issuer]
    C->>OP: GET /.well-known/oauth-authorization-server/oidc（或 OIDC Discovery）
    C->>U: 打开 /oidc/authorize?response_type=code&resource=…&scope=…&code_challenge_method=S256…
    U->>OP: GET /oidc/authorize（需已有 SSO 会话；否则 error=login_required 回 redirect）
    OP->>OP: 校验 resource 唯一/无 openid/S256/客户端 opt-in 或 CIMD/实时准入/scope 目录
    OP-->>U: 302 {FrontendLoginURL}/consent?consent_token=…
    U->>CP: 打开同意页
    CP->>OP: GET /oauth/resource/consent?consent_token=…（JSON 上下文，不消费）
    U->>CP: 同意 / 拒绝
    CP->>OP: POST /oauth/resource/consent {consentToken, decision}
    OP->>OP: GETDEL 消费；校验会话/授权事务/scope；approve → 事务写 grant（version+1、scopes 并集）+ 签发 code
    OP-->>CP: 200 {continueURL}（approve: code+state+iss；deny: error=access_denied）
    CP-->>U: 整页跳转 continueURL
    U-->>C: redirect_uri?code=…&state=…&iss=…
    C->>OP: POST /oidc/oauth/token（authorization_code + code_verifier + resource）
    OP->>OP: 事务锁 grant：active + version 快照 + 实时准入；消费 code
    OP-->>C: access_token（at+jwt, resource_delegated, aud=资源）+ refresh_token
    C->>RS: Authorization: Bearer <access_token>
    RS->>RS: rp.ResourceVerifier 本地验签 + 自己的 scope/业务授权
    RS-->>C: 200 / 401 / 403
```

### 14.6 换码、资源令牌 claims 与刷新

**换码** `POST /oidc/oauth/token`（`application/x-www-form-urlencoded`，无 Bearer）：

| 字段 | 说明 |
|---|---|
| `grant_type` | `authorization_code` |
| `client_id` | 与授权请求相同（预注册 `code` 或 CIMD URL） |
| `code` | 一次性授权码；重放 → `invalid_grant` 并撤销刷新族 |
| `redirect_uri` | 与授权请求相同 |
| `code_verifier` | PKCE 原文（S256 校验；缺失/不符 → `invalid_grant`） |
| `resource` | **必须带**且唯一、精确等于授权时的资源（缺失/不一致 → `invalid_target`） |
| 客户端认证 | `token_endpoint_auth_method=none` 的 public 客户端只带 `client_id`；confidential 按 §3.2（`client_secret_basic`/`_post`）；CIMD 恒为 public |

- 换码时在事务内锁 grant：`status=active` 且 `version` == 授权快照、成员/租户/订阅/应用准入/资源/scope 仍有效；任一不满足 → `invalid_grant`（scope 变化/范围不合法 → `invalid_scope`；资源不可用 → `invalid_target`）；**失败不回落旧 OIDC**。
- 成功响应：`{"access_token":"…","token_type":"Bearer","expires_in":≤900,"scope":"…","refresh_token":"…"}`（只有授权集合含 `offline_access` 且 client grant 允许 `refresh_token` 才发 refresh）；**没有 `id_token`**。`Cache-Control: no-store`。

**资源 access token claims**（`sdk/rp` 的 `ResourceVerifier` 会强制校验加粗项）：

| Claim / 位置 | 值 |
|---|---|
| header `typ` | **`at+jwt`**（RFC 9068；`application/at+jwt` 同义） |
| `iss` | **平台 issuer**（精确匹配；不是租户自定义域 issuer） |
| `aud` | **唯一** = 资源 `audience` 原值（逐字节；不前缀/不归一） |
| `token_profile` | **`resource_delegated`**（旧 OIDC/服务账号令牌没有该 claim → 拒绝） |
| `sub` | **`person:<personID>`**（自然人 subject；非 machine） |
| `tenant_id` | **使用租户 ID**（非空；资源归属租户在目录 `owner_tenant_id`，两者不要混） |
| `user_id` | **租户成员 `iam_user.id`**（非空；审计主键） |
| `person_id` | 自然人主键（与 `sub` 一致） |
| `scope` | **非空**、空格分隔的资源 scope 集合（+ `offline_access`，如有） |
| `client_id` | 预注册 `code` 或 CIMD URL |
| `jti` / `iat` / `nbf` / `exp` | 唯一 id / 签发时刻 / 生效时刻 / 到期；`exp-iat ≤ 900s`（取客户端 `accessTokenTTL` 与 900s 上限的较小值） |
| `token_usage` / `sid` / `groups` | **不携带**（不是服务账号令牌、无 `groups`；不要用 `groups` 判工具权限） |

**刷新** `POST /oidc/oauth/token`：

```bash
curl -X POST http://localhost:8081/oidc/oauth/token \
  -d "grant_type=refresh_token" -d "client_id=<client_id>" \
  -d "refresh_token=<refresh_token>" -d "resource=https://mcp.example.com/mcp"
```

- **`resource` 必须带**且唯一、精确等于原授权资源；缺失/不一致 → `invalid_target`。
- `scope` 可选（空格分隔）：只能是原 grant scopes 的**子集**（不能新增/扩大）→ 否则 `invalid_scope`。
- 成功：新 `access_token`（同 aud/iss/profile；TTL 重新按 900s 上限） + **新 `refresh_token`**（轮换；旧 token 立即作废）；`expires_in` 为剩余有效秒。
- 失败：grant 停用/撤销/`version` 变化、成员/租户/订阅/应用准入/资源/scope 任一失效 → `invalid_grant`；**旧 refresh 重用**（轮换后重放）→ `invalid_grant` 且撤销同一刷新族（`request_id` 维度）；缺/错/多 `resource` → `invalid_target`；客户端认证失败 → `invalid_client`（401）。刷新路径**不回落**旧 OIDC。
- 授权码 + `resource` 流程**不返回** `id_token`；`client_credentials` 始终走服务账号路径（自 T7 起 `token_profile=resource_client_credentials`；缺省只收 `resource_delegated` 的 MCP 资源会拒，须逐资源 `WithAcceptedTokenProfiles` opt-in，内置 `/mcp/v1` 已显式接受，§6）。

### 14.7 资源服务器验签（`sdk/rp`）

**默认策略**：`rp.NewVerifier` / `rp.NewVerifierFromJWKS` 默认只接受 **legacy**（无 `token_profile` 或显式 `legacy`）；收到 `resource_delegated` 返回 `contract.ErrTokenProfileMismatch`。**MCP 资源必须使用 `ResourceVerifier`**（缺省只接受 `resource_delegated`；要接服务账号须 `WithAcceptedTokenProfiles(resource_delegated, resource_client_credentials)` 显式 opt-in）：

```go
import (
    "context"
    "errors"
    "log"
    "net/http"
    "strings"

    "github.com/gin-gonic/gin"

    "github.com/morehao/ark-iam/contract"
    "github.com/morehao/ark-iam/sdk/rp"
)

// 启动期构造一次；ResourceVerifier 可并发复用，全程本地验签（JWKS 预取 + 内存 kid 查表 + 未知 kid 限速刷新）。
// issuer = 平台 issuer；resource = 本资源登记的 audience（逐字节一致）。
verifier, keys, err := rp.NewResourceVerifierFromJWKS(
    context.Background(),
    "https://iam.example.com/oidc/keys",
    "https://iam.example.com/oidc",
    "https://mcp.example.com/mcp",
    rp.WithResourceRequiredScopes("orders.read"), // 可选：访问本 MCP 资源的 scope 前置（缺 → ErrMissingScope → 403）
    // 可选：rp.WithResourceLeeway(30*time.Second) / rp.WithResourceAlgorithms("RS256")
)
if err != nil {
    log.Fatalf("init MCP resource verifier: %v", err) // fail-fast
}
defer keys.Close()

func MCPAuth(v *rp.ResourceVerifier) gin.HandlerFunc {
    return func(c *gin.Context) {
        raw := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
        if raw == "" {
            c.Header("WWW-Authenticate", `Bearer resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource"`)
            c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid_token"})
            return
        }
        identity, err := v.Verify(c.Request.Context(), raw)
        if err != nil {
            switch {
            case errors.Is(err, contract.ErrKeySourceUnavailable):
                c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
            case errors.Is(err, contract.ErrMissingScope):
                // 令牌可信但资源级 scope 不足 → 403 insufficient_scope（不是 401）
                c.Header("WWW-Authenticate", `Bearer error="insufficient_scope", scope="orders.read"`)
                c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "insufficient_scope"})
            default:
                // 过期/坏签名/错 iss/错 aud/typ 或 token_profile 不符/缺必填 claim/未知 kid 等 → 401
                c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
                c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid_token"})
            }
            return
        }
        // 业务授权（不是验签）：用 identity.TenantID / UserID / PersonID / HasScope 做本资源自己的判定；
        // 缺失 → 403，不要把它当 401。
        if !identity.HasScope("orders.read") {
            c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "insufficient_scope"})
            return
        }
        c.Set("identity", identity)
        c.Next()
    }
}
```

- 自建 `KeySource`（自定义 HTTP client、fallback JWKS 等）时：`keys, err := rp.NewKeys(...)` → `verifier, err := rp.NewResourceVerifier(keys, issuer, resource, opts...)`；选项为 `WithResourceRequiredScopes` / `WithResourceLeeway` / `WithResourceAlgorithms`（默认 RS256、30s 容差）。
- 若确有通用场景要同时接受多种 profile，用 `rp.NewVerifierFromJWKS(..., rp.WithIssuer(issuer), rp.WithAudiences(resource), rp.WithTokenProfiles(contract.TokenProfileLegacy, contract.TokenProfileResourceDelegated))` 显式写全集；**不要**把 `ResourceVerifier` 当默认 legacy 校验器使用。
- **必检项（`ResourceVerifier` 已强制）**：RS256（白名单）、header `kid` 存在且可解析、`typ=at+jwt`、`token_profile=resource_delegated`（未知 profile 拒绝）、`iss` 精确、`aud` 唯一且精确、`exp/nbf`（含 leeway）、`sub` 为 `person:<id>`、非空 `tenant_id`/`user_id`（租户成员 ID）/`scope`。错误可用 `errors.Is` 对齐 `contract` sentinel：`ErrTokenProfileMismatch` / `ErrUnknownTokenProfile` / `ErrBadTokenType` / `ErrBadIssuer` / `ErrBadAudience` / `ErrBadSignature` / `ErrExpired` / `ErrNotYetValid` / `ErrUnknownKid` / `ErrMalformedToken` / `ErrMissingClaim` / `ErrKeySourceUnavailable` / `ErrMissingScope`。
- **401 / 403 / 503 语义**：无令牌、过期、坏签名、错 `iss`/`aud`/`typ`/`token_profile`、缺必填 claim、未知 `kid` → **401**（可带 `WWW-Authenticate`）；令牌有效但缺 `WithResourceRequiredScopes` 的 scope 或业务授权不满足 → **403**（`insufficient_scope` / `access_denied`）；密钥源整体不可用 → **503**（不要伪装成 401，也不要用过期 JWKS 强行放行）。
- `identity` 字段：`PersonID`（自然人）、`TenantID`（**使用租户**）、`UserID`（租户成员）、`ClientID`、`Scopes`、`TokenProfile=resource_delegated`；`IsMachine=false`、`Groups` 为空。`WWW-Authenticate` 的具体 `error` 字段是建议写法，资源服务器可按自身框架实现，但 401/403 边界应与上表一致。
- 资源服务器**不要**用 ID Token 或旧 OIDC access token 做认证（`ResourceVerifier` 会拒绝）；旧 RP 也**不要**用默认 `Verifier` 接受资源令牌。

### 14.8 撤销、刷新族与失效边界

- **RFC 7009 撤销**：`POST /oidc/revoke`，form 带 `client_id`、`token`、可选 `token_type_hint=refresh_token|access_token`；只有 token 所属客户端（`client_id` 匹配）可以撤；成功返回 `200`。资源 profile 的 refresh 撤销会撤销该刷新族（`request_id` 维度）并使其立即 `invalid_grant`；access token 撤销删除其存根，内省立即 `active:false`；**已签发的离线 JWT 仍可验签直到 `exp`（≤900s）**，这是无状态 JWT 的固有窗口。
- **管理面与联动撤销 grant**（立即生效）：个人中心（本人授权）`POST /v1/auth/me/oauth-grants/{grantID}/revoke`；租户台 `POST /v1/tenant/oauth-grants/{grantID}/revoke` 或 `POST /v1/tenant/oauth-grants/revoke-by-resource`；平台台 `POST /v1/platform/oauth-grants/revoke`。撤销使 `grant.version+1`、`status=revoked`、`revoked_by` 记录来源（`user` / `tenant` / `platform` / `resource` / `member_removed`；已撤销行再次撤销幂等，不再 `version+1`），同事务停用该 grant 的全部 refresh 族（刷新立即 `invalid_grant`）并删除 access 存根。联动触发：取消订阅 → 该租户该资源全部 active grant `revoked_by=tenant`；停用/删除资源 → 该资源全部 active grant `revoked_by=resource`；停用/删除 scope → 同事务从 active grant 收缩该 scope 并 `version+1`；成员挂起 → 该成员在本租户全部 active grant `revoked_by=member_removed`。重新同意复用同一行（`version+1`、回 `active`），但不会恢复旧 code/refresh；重新启用成员/重新订阅也不会自动复活已撤销 grant，需重新同意。
- **失效边界**：修改/停用资源、scope、订阅、应用准入、成员/租户状态，对**新换码/新刷新**立即生效；已签发 access JWT 无状态有效到 `exp`（≤900s）。`/oidc/revoke` 与 grant 撤销**不依赖**旧 OIDC 的 SSO 会话 / SLO；旧 OIDC 登出（`/oidc/end_session`、`/v1/auth/logout`、back-channel logout）**不会**自动撤销 MCP grant（两套状态独立，见 §14.1）。
- **内省** `POST /oidc/oauth/introspect`：RFC 7662，需要客户端认证（public 客户端不调用）；按 token 所属 profile 返回 `active` 及对应字段；撤销/过期/轮换后 `active:false`。只对持有 token 的前端/测试/自有服务使用，不要作为 MCP 资源每请求的依赖（用本地验签）。

### 14.9 配置、开关与已知边界

| 配置（`oidc.*`） | 默认 | 行为 |
|---|---|---|
| `resourceProfileEnabled` | `false` | 资源委托授权总开关。关闭时：带 `resource` 的 authorize 返回 **404 JSON**（`resource authorization profile is disabled`）、同意入口 GET/POST 404、资源 code/refresh 经旧 handler 拒绝（`invalid_grant`，不签发）；旧 OIDC 行为不变；issuer 级元数据能力（RFC 9207 / CIMD 声明）不撤回；已签发数据保留，重新开启即可恢复（不会删除 grant / token） |
| `resourceConsentAllowedOrigins` | `[]` | 同意入口额外允许的跨源 Origin（完整 origin）；同源始终允许，`FrontendLoginURL` 的 origin 自动并入白名单；不放开任意 Origin |
| `frontendLoginURL` | 本仓默认配置 `http://localhost:4000/login` | 同意页地址 = 去尾斜杠的 `frontendLoginURL` + `/consent`（默认 `/login/consent`）；为空时同意入口沿默认派生的 API URL（仅非浏览器/测试场景） |
| `oidc.corsAllowOrigins` | `[]` | 只作用于 `/oidc/*`；**不**作用于同意入口（同意入口不继承 `/oidc` 的动态回显 CORS） |

- **资源 profile 只挂在平台 issuer**，由非 D 专用实例构造（`dedicatedD`/`pinnedTenant` 实例不构建适配器、不挂 `/oauth/resource/consent`、不注册 RFC 8414）；自定义域 issuer 保持既有 OIDC。平台部署（`gateway` 或独立 `auth`）通过配置开启。
- 旧 OIDC 的 CIMD 策略绑定（`iam_oauth_cimd_policy`）与资源 profile 的 CIMD 信任域（`iam_oauth_trust_domain`）**相互独立**；旧 OIDC CIMD 只在平台 issuer 生效。信任域/配额管理见 [api-reference.md](api-reference.md)；配额接口 `GET /v1/platform/oauth-quota` 返回 `cimdFetchRatePerMinute` / `cimdMaxDocumentBytes` / `cimdFetchTimeoutSeconds` / `maxResourcesPerTenant` / `maxScopesPerResource` 等值；CIMD 抓取实现当前固定 5s 超时 / 5 KiB / 5 分钟缓存，不承诺额外的限流语义。
- **已知未覆盖（当前实现边界）**：不使用租户选择入口的资源 profile 仅按既有登录会话自动选定唯一成员租户（零个/多个租户 fail-closed，不采信客户端参数；多租户成员当前需要先以单成员身份登录，选租户入口未提供）；不做 DCR；一次请求只支持一个 `resource`（不支持多受众）；`openid` + `resource` 不双发令牌；不支持 `request` / `request_uri`（资源 authorize 预检直接拒绝）；旧 OIDC 的 ID Token 与旧 access token 未按 `token_use` 区分（旧链路既有缺口）；不做工具级权限/对象级授权（业务端自行判定）；资源令牌不携带 `groups`；CIMD 不支持 `private_key_jwt`、不扩展额外 native redirect 形态；`pending` 资源没有手工验证接口（依赖域名已验证自动通过）；真实第三方 MCP 客户端、原生 loopback 实机与公网 CIMD 文档的兼容性以实际接入联调为准，不在本文作已验证承诺。
