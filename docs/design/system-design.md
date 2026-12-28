# Ark IAM 系统设计文档

> 本文是 Ark IAM（统一身份认证与访问管理服务）的总体设计文档，涵盖：背景与目标、总体架构（含按 Host 解析 issuer 的多 issuer 运行时）、应用划分、技术栈、数据库设计（含租户自定义域名与控制台 binding）、核心业务流程、新应用接入流程、安全设计与演进方向。
>
> 状态：系统设计单一事实源，描述系统当前就以这种方式运行。｜ 最后更新：2026-12-24
>
> 配套阅读：[sso-oidc-concepts.md](sso-oidc-concepts.md)（SSO/OIDC 协议概念）、[api-reference.md](api-reference.md)（API 清单）、[application-integration-guide.md](application-integration-guide.md)（应用接入实操）、[configuration-reference.md](configuration-reference.md)（配置）。

---

## 目录

1. [背景与目标](#1-背景与目标)
2. [总体架构](#2-总体架构)
3. [应用划分与技术栈](#3-应用划分与技术栈)
4. [数据库设计](#4-数据库设计)
5. [核心业务流程](#5-核心业务流程)
6. [新应用接入流程](#6-新应用接入流程)
7. [安全设计](#7-安全设计)
8. [演进方向](#8-演进方向)
9. [附录 A：域名组合示例（当前支持能力）](#附录-a域名组合示例当前支持能力)
10. [附录 B：文档地图](#附录-b文档地图)

---

## 1. 背景与目标

### 1.1 背景

企业内存在多个独立系统（管理平台、租户自服务平台、业务应用等），传统做法是各系统**各自维护账号体系**，带来一系列问题：

- **体验差**：用户在多个系统重复注册、重复登录、重复修改密码；
- **不安全**：口令散落在各系统，密码策略不统一，缺乏集中审计与风控；
- **难治理**：员工离职/调岗时，难以在多个系统同步禁用账号；
- **无法扩展**：新增一个应用就要重新实现一套认证逻辑。

因此需要建设一个**统一身份认证中心（IAM）**，收敛认证与身份治理能力，各业务应用通过标准协议接入。

### 1.2 目标

| 目标 | 说明 |
|---|---|
| **统一认证（SSO）** | 基于 OIDC 标准协议，一次登录、处处通行 |
| **多租户隔离** | 支持多个客户租户，数据与权限按租户隔离 |
| **租户自定义域名（多 issuer）** | 专属（D）租户可绑定自有域名，issuer 为 `https://<primary 域名>/oidc`；同一租户的 primary 与 alias 域名共享一套登录与同一个 issuer，平台/中央仍使用配置的静态 issuer |
| **多应用管理** | 平台统一管理应用、OAuth 客户端、令牌策略 |
| **统一身份模型** | 自然人（跨租户）与租户成员（租户内）两级身份 |
| **统一权限模型** | 角色（Role）— 菜单（Menu）；另设 API 资源目录（`iam_api_resource`）与每服务账号的 scope 授权（`iam_service_account_scope`）供机器 token 判定（业务权限点仍归业务应用，见 §8） |
| **统一登出（SLO）** | 一处登出、处处登出，含标准 Back-Channel Logout |
| **机器凭证** | 服务账号 `client_credentials`（`client_secret` / `private_key_jwt`）+ `resource` / `scope` / `groups` 的服务间认证 |
| **MCP 用户委托授权（单 issuer）** | 复用既有平台 issuer（`/oidc`）承载 `resource_delegated` 资源 profile：MCP/OAuth 客户端以 `resource`（RFC 8707）+ PKCE S256 经用户登录与同意，获得 `aud` 唯一指向该资源、`token_profile=resource_delegated` 的短时 access token 与可轮换 refresh token；平台的两份发现文档（OIDC Discovery 与 RFC 8414）由同一份元数据快照产出；自定义域与 D 专用实例不承载资源 profile（详见 §5.11） |
| **可审计** | 登录日志、操作审计日志统一落库 |
| **可扩展** | 支持接入外部身份源（Connector）与第三方应用 |

### 1.3 非目标（当前版本）

- 不做细粒度数据级权限（IAM 只到「角色—菜单」粒度，业务侧细粒度鉴权由业务应用自行实现）；
- 不做完整的 SCIM 用户供给协议（Connector 支持 OIDC/OAuth2 身份源登录）；
- 不做部门架构审批流等 OA 能力；
- 不做按应用、按品牌（branded）划分的 issuer：一个租户只有一个 issuer，多应用/多品牌域通过 alias 或独立租户表达，而不是每应用一个 issuer；
- 不做跨 issuer 的全局登出：D 租户 Host 上的 `/v1/auth/logoutAll` 只返回「不支持」业务码（110017），登出以自然人或 `(tenant, issuer)` 为收敛范围。
- **MCP 资源授权**不做动态客户端注册（DCR）、MCP 工具级权限/ABAC 策略引擎、按客户端定制的同意页 URL，也不为每个自定义域或 D 租户另派生 MCP issuer；MCP 资源授权只挂在**平台 issuer** 上。
- 不在同一授权请求里同时返回 ID Token 与资源 access token：`openid` + `resource` 本期一律 `invalid_request`（资源 profile 只发 `resource_delegated` access token 与 refresh token）。
- **不统一协议引擎**：既有 OIDC 仍由 `zitadel/oidc`（v3.56.0）承载，资源 profile 由 `authelia.com/provider/oauth2`（v0.4.8）适配器承载；单 issuer 门面只做元数据与路由，不把两套引擎合并（收敛方向见 §8）。
- CIMD 只支持 `https://` URL 形式的公共客户端（`token_endpoint_auth_method=none` + 强制 PKCE S256）；不支持 `private_key_jwt` 或其它原生客户端 redirect 形态的 CIMD 扩展。
- 不提供公开的 `/oauth-as` issuer、发现或 JWKS 路由（只有平台 issuer 的既有 `/oidc` 端点与新增 RFC 8414 元数据路径）。

---

## 2. 总体架构

### 2.1 架构总览

![架构总览](diagrams/architecture-overview.svg)

> **单 issuer 与多 issuer 两种运行时形态**：`auth` / `platformadmin` / `tenantadmin` 作为独立进程运行时是**单 issuer**——issuer 恒取各自 `oidc.issuer` 配置（如 `http://localhost:8081/oidc`），没有任何 Host 解析；只有 `gateway` 聚合进程在组合根挂上 Host 解析中间件（v3 起常开、开关 `oidc.enableHostBinding` 已删除），按请求 Host 选用 D 租户的 issuer（详见 §2.4）。

### 2.2 核心设计决策

| 决策 | 理由 |
|---|---|
| **OIDC 标准协议** | 生态成熟、客户端 SDK 丰富、安全机制经实践检验（见 [sso-oidc-concepts.md](sso-oidc-concepts.md)） |
| **OP（auth）与业务 API（RP）分层** | OP 持有中心会话（Redis），RP 无状态校验令牌，实现请求粒度的"登出即失效" |
| **四应用 + 共享 pkg + contract + pkg/appassembly 内部装配层** | 认证 / 平台管理 / 租户自服务按职责拆分；`gateway` 单体聚合便于单进程部署，也支持分体部署；只读目录能力由 `pkg/appassembly` 的 `DomainDirectory` 域实现（路由在 `/v1/rp/directory/*`，没有独立进程）。各域实现物理归 `apps/*`（可 import 的库包），`pkg/appassembly` 作为其上的内部装配层（**不对外发布**），支持 ark-iam 自身的「多 app 装配」形态；`contract` 为最底层零框架数据契约 module |
| **person + user 两级身份** | person 是跨租户全局身份（用户名/邮箱/手机号全局唯一），user 是租户内成员，天然支持"一人多租户" |
| **JWT Access Token + 短 TTL** | 无状态校验、水平扩展友好；登出失效依赖 SSO 会话活性校验兜底 |
| **Redis 为中心会话存储** | SSO 会话、授权码、令牌元数据、SLO 队列共享同一认证 Redis，支持 auth 多副本 |
| **单 issuer、双 profile** | 平台 issuer（`oidc.issuer`，仅此一个）同时承载旧 OIDC（`oidcop` + zitadel）与 MCP 资源委托 profile（`oauthas` + Authelia）；按请求是否带 `resource` / 凭证所属 profile **先路由、再验证**，命中后不 fallback 到另一引擎；`/oauth-as` 不再存在 |
| **一份 issuer 描述、两份发现文档** | `oauthissuer` 按旧 OIDC discovery 冻结平台 issuer 元数据快照（追加 issuer 级能力 `client_id_metadata_document_supported:true`），OIDC Discovery（`/oidc/.well-known/openid-configuration`）与 RFC 8414（`/.well-known/oauth-authorization-server/oidc`）返回**同一份字节**；issuer/端点/JWKS 唯一 |
| **issuer 级能力必须两边兑现** | RFC 9207 `iss` 由 zitadel v3.56.0 在成功/错误授权响应中生成（`prompt=none` 的中间件短路错误也按请求 issuer 补上），两个 profile 都带；CIMD（`client_id_metadata_document_supported`）由共享 `oauthclient` 解析同时服务两个 profile，旧 OIDC 另需 `iam_oauth_cimd_policy` 显式绑定 |
| **`token_profile` 边界** | 旧 OIDC 登录令牌不写 `token_profile`（按 legacy 处理）；资源委托 access token 固定 `typ=at+jwt`、`token_profile=resource_delegated`、`aud` 唯一资源；服务账号 `client_credentials` 令牌自 T7 起为 `token_profile=resource_client_credentials`。`sdk/rp` 默认只接受 legacy；MCP 资源验签缺省只接受 `resource_delegated`，可逐资源显式接受 `resource_client_credentials`（内置 `/mcp/v1` 三个资源已显式接受二者），不能仅凭同 issuer/同 aud 互认 |
| **D 专用实例不是平台 issuer** | 是否启用平台快照/RFC 8414/资源 profile 按进程资格判定（`dedicatedD` 或 `pinnedTenant` 有效值，含 env 覆盖），不按 issuer 字符串相等判断：D 专用实例静态 issuer 就是 D issuer，必须回退旧 OIDC discovery、不声明 CIMD、不注册 RFC 8414、不挂资源同意/路由（详见 §2.4） |
| **准入层独立于授权层（`user_application`）** | "能不能进这个应用"与"进去后能做什么"是两件事：租户内存在大量**没有角色概念**的接入应用，若以"有角色"当准入判据，这些应用永远无法只读地授予某个人。因此准入独立成表、成为可用性的唯一事实源，判定式收敛为一条：`application.enable ∧ tenant_application.enable ∧ user_application.enable`（`pkg/core/application`） |
| **按 Host 解析 issuer 的多 issuer 运行时** | 一套代码同时服务平台/中央 issuer 与各 D 租户的自有 issuer：gateway 组合根恒挂 Host 解析中间件（v3 去开关），每请求解析一次 Host → `iam_console_binding`（只认 `status=enable`）→ 未命中再查 `iam_domain`，把 issuer 写入 `pkg/oidcctx` 作为请求内唯一真源；未命中 enable binding 的 active primary 与完全未知的 Host 一律 404、**不回退中央**，issuer 由数据（active primary 域名行）派生而不是按请求拼装 |
| **issuer 形态固定** | D 租户 issuer 恒为 `https://<primary 域名>/oidc`（固定 https；域名是入库的裸 host 字面量，小写归一，无端口、无路径；唯一实现 `pkg/core/tenantdomain.DeriveIssuer`）；平台/中央 issuer 取 `oidc.issuer` 配置（可 http、可含端口，如 `http://localhost:8100/oidc`）。issuer 是 client、授权码、refresh token、会话审计的隔离维度 |
| **host-only Cookie + 未知 Host 404** | SSO 会话 cookie 不设 Domain（`oidc.cookieDomain` 留空即 host-only），登录 UI 与协议端点必须同 origin；不通过父域 cookie 在自定义域间共享登录态。未知 Host 直接 404，不以中央 issuer 兜底 |
| **业务错误统一 HTTP 200 + 信封 code** | 业务拒绝（租户/D 禁用、D Host 上的跨 issuer 登出、域名状态流转非法等）一律 `gincontext.Fail` 返回 HTTP 200 + 非 0 业务码；只有 Host 路由层直接返回 HTTP 状态码（alias 302、未知/未启用 Host 404、D Host 访问平台路径 404、非 GET/HEAD 访问 alias 405） |

### 2.3 应用内部分层

所有业务应用统一采用 **controller → service →（core）→ dao → model** 分层（`internal/` 目录）：

![应用内部分层](diagrams/app-layering.svg)

> `dao/`、`model/`、`object/` **不在应用内**：跨应用共享的实体 / 访问器 / 对象统一在 `pkg/dao`、`pkg/model`、`pkg/object`（模块路径已表达域名，不再套业务域容器）。

- **领域层容器**：绑定框架/协议的领域逻辑放应用内 `internal/core/<域>`——当前 auth 有：`oidcop`（旧 OIDC：`op.Storage` 适配 / 协议态 / 持久化 / 客户端适配）、`oauthissuer`（平台 issuer 统一元数据快照 + RFC 8414 路径推导）、`oauthas`（MCP `resource_delegated` 资源 profile 适配器 / 同意事务 / 协议态存储）、`oauthclient`（两个 profile 共享的 CIMD 解析与 SSRF 防护）；可复用的领域不变式下沉 `pkg/core/<域>`（当前 `person`/`user`/`tenant`/`application`/`menu`/`connector`，以及承载域名 7 态状态机与 D 租户 onboard/offboard 事务编排的 `tenantdomain`），与 `internal/core/<域>` 对称。`core` 只承载领域逻辑，禁止放工具与辅助代码。
- **基础能力**：凭证（口令强度 / 临时口令 / 服务账号凭据（client_secret）·client secret·refresh token 的生成与摘要）统一在 `pkg/credential`（全系统只允许一份摘要实现）；请求级身份的读写契约在 `pkg/identity`（中间件写、业务/策略层读）；**请求级 issuer 的读写契约在 `pkg/oidcctx`**（入口中间件写、OP/鉴权/`/config.json` 读，缺失即 fail-closed）；OIDC 鉴权中间件在 `pkg/middleware/oidc_auth.go`；RP 侧 OIDC 能力（公钥来源装配 + back-channel logout 接收端）在 `pkg/oidckit`；按 Host 解析 issuer 的运行时在 `pkg/appassembly/hostresolve.go`；内置数据的**一次性**初始化引导在 `pkg/seed.Bootstrap`（触发入口 `apps/auth` 的 `svcinstall`，见 §4.5）；操作审计在 `pkg/audit`；
- 服务层依赖接口 + 构造函数注入，控制器统一 `gincontext.Success/Fail` 返回 `{code, requestID, msg, data}` 信封；
- 数据库访问基于 GORM，事务用 `dbclient.IamDB(ctx).Transaction(...)` 封装。

### 2.4 多 issuer 运行时（按 Host 解析 issuer）

平台/中央与每个 D 租户各自拥有一个 issuer。运行时如何确定「本次请求属于哪个 issuer」由一条链决定：**Host → console binding → 域名 → `pkg/oidcctx` → 各消费方**。

![多 issuer 运行时（按 Host 解析 issuer）](diagrams/multi-issuer-runtime.svg)

- **生效范围（v3 去开关）**：Host 解析**常开**，`oidc.enableHostBinding` 开关已删除。**只有 gateway 聚合进程挂载** `HostResolveMiddleware`（必须在业务路由 Mount 之前），`auth` / `platformadmin` / `tenantadmin` 独立进程不做 Host 解析——它们恒为单 issuer。gateway 通过 `pinnedTenant`/`dedicatedD` 决定自身是公共 gateway（只承载 platform/central Host）还是「D 专用实例」（只承载某个 D 租户 Host），`hostBindingKillSwitch` 仅对 D 专用实例摘 D 流量返 503。生效前提：平台 binding 与内置 client 已由安装页引导写入、目标 D 租户的 binding 已 enable。
- **解析规则**：每请求解析一次（一请求一解析），先读 `iam_console_binding`（跨租户读，**只认 `status=enable`**，`draft`/`disable` 视为未命中）；未命中再按归一化 Host 查 `iam_domain`：`alias + active` → 302 到其 target primary 域名（仅 GET/HEAD，其它方法 405）；`primary + active` 但没有 enable binding → 404（配置缺失，不回退中央）；`disabled`/`retired`/`draft`/`verified`/`tls_ready`/`released` → 404；完全未知 Host → 404。
- **`/config.json`（前端运行期配置的唯一来源）**：`GET /config.json`（根路径）。字段：`issuer`、`apiBase`、`oidcBase`、`installBase`、`loginPath`、`callbackPath`（固定 `/auth/callback`）、`clientId`、`enabledDomains`。其中 `issuer` 按「配置 `oidc.issuer` → 按请求 Host 派生（`{scheme}://{host}/oidc`，host **含端口**，scheme 认 `X-Forwarded-Proto`）→ binding 命中则以 binding 的 `issuer` 覆盖」取值；`clientId` 按请求 `Origin`（其次 `Referer`）的 `scheme://host` 命中平台/租户控制台回调白名单（同一 host 时优先租户控制台），都不命中回退 `platform_admin_web`，binding 命中时再被 binding 的 `client_id` 覆盖。响应回显请求 `Origin`（CORS，仅公开配置、不含密钥）。
- **消费方**：① OIDC provider 的 `op.IssuerFromRequest` 从 `pkg/oidcctx` 取请求 issuer（未命中回退进程静态 issuer），因此 client 归属、授权码、会话与 refresh token 都按请求 issuer 生效；② `/config.json` 在静态 issuer 基础上被 binding 的 `issuer`/`client_id` 覆盖；③ platform/tenant 两组的鉴权中间件用 binding 的 `issuer` 与 `audience` 收紧 iss/aud；④ `kind ≠ platform/central` 的 Host 访问平台专属路径一律 404。
- **issuer 的来源是数据，不是拼装**：D 租户的 issuer 只在 primary 域名 activate 时由 `DeriveIssuer` 从归一化 host 派生并写库；运行时按库里的 issuer 使用，不从请求 Host 现场构造。
- **解析与签发每次都读库**：Host 解析与签发门禁每次直查 DB，不设 host 路由缓存；`iam_tenant.domain_epoch` 是「域名/issuer 变更」的版本号（域名写动作与 issuer 变更同事务 +1），用于标识该租户域名配置的变更序号。
- **平台 issuer 是唯一资源授权 issuer**：OIDC Discovery 的平台路径与新增 RFC 8414 元数据由 `oauthissuer.Snapshot` 产出同一份字节（issuer、authorization/token/revocation/introspection/userinfo/end_session 端点、`jwks_uri` 全部是平台 issuer 派生值）；RFC 8414 路径按 RFC 8414 §3 为 `/.well-known/oauth-authorization-server` + issuer 的 path（平台 issuer 后缀 `/oidc` → `/.well-known/oauth-authorization-server/oidc`；内嵌 `/iam/oidc` 时落在根 `/.well-known/oauth-authorization-server/iam/oidc`）。自定义域 Host 继续走既有 provider discovery（各自 issuer，不声明 CIMD；RFC 8414 不提供）；`/oauth/resource/consent` 与资源 profile 路由只在平台 issuer 请求上生效。
- **D 专用实例（`dedicatedD=true` 或 `pinnedTenant` 非空）不启用平台门面**：其静态 issuer 就是 D issuer，因此资格由进程的有效 `dedicatedD`/`pinnedTenant`（`IAM_DEDICATED_D` / `IAM_PINNED_TENANT` env 覆盖优先于 `oidc.dedicatedD`/`oidc.pinnedTenant`）决定，不是「issuer 字符串等于静态 issuer」：不构建 `oauthissuer.Snapshot` → OIDC Discovery 回退旧 provider discovery（D issuer 端点，无 `client_id_metadata_document_supported`，旧 provider 仍如实声明 RFC 9207 能力）、不注册 RFC 8414（404）、不构造资源适配器/不挂 `/oauth/resource/consent`、不调用资源 profile 路由（带 `resource` 也继续旧 OIDC）；`/oidc/keys` 200、`prompt=none` 错误响应的 `iss` 仍为 D issuer。公共 gateway / 平台 issuer 实例才启用快照、RFC 8414 与资源 profile。

---

## 3. 应用划分与技术栈

### 3.1 后端应用

| 应用 | 服务标识 | 独立端口 | 职责 | 主要领域 |
|---|---|---|---|---|
| **auth** | `auth` | 8081 | 认证网关：登录 / 注册 / 令牌 / OIDC Provider / SSO / SLO / Connector / **系统初始化引导（`/install/*`，R3 专用前缀）** / **MCP 资源 profile（`/oidc/authorize`、`/oidc/oauth/token`、`/oidc/revoke`、`/oidc/oauth/introspect` 按 profile 分发）与 RFC 8414 元数据、资源同意 JSON API（`/oauth/resource/consent`）**；自助注册与建租户收口在 `/oidc/registerPerson` + `/oidc/createTenant`。**独立进程恒为单 issuer**：issuer 取 `oidc.issuer`，不做 Host 解析 | person、user（成员）、tenant_invite、refresh_token、session、connector、user_identity、oauth_*、api_resource |
| **platformadmin** | `platform` | 8082 | 平台管理：租户（建租户时自动创建内置管理员、可重置其口令；D 租户另有 offboard）/ 菜单 / 应用 / OAuth 客户端 / **域名（7 态动作端点）** / **console binding（enable/disable）** / 租户应用 / 审计；**不提供 users / roles 接口**（用户与角色管理全在租户端）；**`/v1/platform/api-resources`（API 资源目录）与 MCP 授权治理（资源/scope、平台信任域、CIMD 旧 OIDC 策略、授权记录与平台兜底撤销）** | tenant、domain、console_binding、menu、application、application_client、tenant_application、audit_log、api_resource、oauth_* |
| **tenantadmin** | `tenant` | 8083 | 租户自服务：部门架构 / 用户与角色 / 服务账号（含凭据 / scope）/ 加入邀请 / 租户菜单 / **应用准入（成员 × 应用）** / **MCP 资源与 scope 目录、资源订阅、授权记录与撤销**。**独立进程恒为单 issuer** | department、department_user、user、tenant_invite、role、service_account_credential、service_account_scope、user_application、api_resource、oauth_* |
| **gateway** | 聚合 | 8100 | 单体聚合部署，挂载 auth + platformadmin + tenantadmin + 目录域（`DomainDirectory`）；`oidc.issuer` 取本进程地址（如 `http://localhost:8100/oidc`）。**只有它挂 Host 解析中间件（v3 常开、开关 `oidc.enableHostBinding` 已删），按请求 Host 选用 D 租户 issuer（多 issuer）；按 `pinnedTenant`/`dedicatedD` 决定作公共 gateway 或 D 专用实例** | 无独立业务 |

> 只读目录 API（`/v1/rp/directory/*`，服务标识段 `rp`）由 `pkg/appassembly` 的 `DomainDirectory` 域实现：`gateway` 全量挂载（`Domains=nil`）时经 `app.MountDirectory` 挂到 `/v1/rp`；没有独立的目录进程。
>
> **后台编排进程 `apps/domainctl`**（独立 Go module，无 HTTP 端口、非 `APP` 值）：域名自动化的后台 worker，轮询 `_iam-verify.<host>` TXT 推进 `draft → verified`（归属校验，用权威 NS 直查不经递归缓存），并按就绪实测回执推进 `tls_ready`；运行需 `IAM_DSN`（主库 DSN，必填），`INTERVAL_SECONDS` 缺省 60s 一轮。证书签发/私钥不在其职责内。

> 各应用通过 `ginserver.NewRouterGroups(engine, "<服务标识>", ...)` 注册前缀，业务路由形如 `/v1/{auth|platform|tenant}/...`；OIDC 协议端点固定挂在 `/oidc/*`，初始化引导固定挂在 `/install/*`——两者都是 **R3 专用前缀**（标准协议 / 自举入口），不走业务路由规范。未初始化时 `pkg/middleware.BootstrapGuard` 会把业务端点拦成 HTTP 409（错误码 `107004`），只放行 `/install` 与 `/oidc` 的健康/发现/登出端点。

### 3.1.1 pkg/appassembly 内部装配层与 apps 各域库

域实现物理归 `apps`：`apps/{auth,platformadmin,tenantadmin}` 是**可 import 的库包**（各带 `cmd/` 进程入口，保留分体部署），`apps/gateway` 是纯 `cmd/main` 聚合器。内部包 `pkg/appassembly`（`github.com/morehao/ark-iam/pkg/appassembly`，`package appassembly`）是在其上的**内部装配层**，把各域库装配为可实例化、可按域组合的对象，用于 ark-iam 自身的「多 app 装配」形态 2；两种形态共用同一份域实现。`pkg/appassembly` **不对外发布**，外部业务应用无法 `go get` 内嵌（外部接入走形态 1 `sdk/rp`）。装配实现（`import apps/* + pkg`）即在本包内：

| 使用者 | 形态 | 装配方式 |
|---|---|---|
| `apps/gateway` | 形态 1 单独部署（全量域 + 外置前端） | `appassembly.New(全量 Domains) + App.Mount + App.MountDirectory`；目录域复用 `App.KeySource()` 本地验签；在 `Mount` 之前先 `MountHostResolver`（按 Host 解析 issuer，v3 常开）；公共 gateway 与 D 专用实例的差别由 `pinnedTenant`/`dedicatedD` 决定 |
| ark-iam 自身 app（内部，不对外） | 形态 2 多 app 装配（最小域集） | `appassembly.New(最小 Domains) + App.Mount`，单进程装配 |

> 依赖方向（严格单向 DAG）：进程入口 → `pkg/appassembly` → `apps/*` 各域库 → `pkg` → `contract`。`sdk/rp`、`apps/*`、`pkg` 均只依赖 `contract`（`pkg` 的验签经 `contract.Verifier`/`contract.KeySource` 接口，由 `sdk/rp` 实现、`pkg/appassembly` 注入），**不存在 `pkg → sdk` / `apps → sdk` 反向依赖**，无环。模块依赖方向由 `make sdk-check-graph`（`sdk/scripts/check-module-graph.sh`）强制。

对外契约（内部包，仅 ark-iam 自身 app 使用）：

```go
app, _ := appassembly.New(appassembly.Config{Domains, Env, DB, Redis, Raw, SameDatabase, AllowExistingTables, JWKSURL, Issuer, KeySource})
app.RunMigrations(ctx)          // AutoMigrate（SameDatabase=true 时含同库撞名检测）
app.Mount(engine.Group("/iam")) // 挂 /v1/{platform,tenant,auth} + /oidc + /install，套鉴权中间件
app.MountConfig(engine, "/")    // 挂 /config.json 运行时配置端点（仅出运行期配置，Go 侧不托管静态前端）
```

- `appassembly.Config{Domains []Domain, Env, DB, Redis, SameDatabase, AllowExistingTables, Raw *pkgconfig.Config, JWKSURL, Issuer, KeySource}`。
- `Domain` 枚举与 `DefaultConsoleDomains` 定义在 `pkg/appassembly`。
- **Go 侧零 embed / 零静态托管**：登录 / 管理台前端由 npm 包 `@morehao/ark-iam-react` 提供，Go 侧不内嵌 `dist`，也没有 `MountFrontend`。
- **分体部署**：独立 platformadmin / tenantadmin 进程用 `Config` 的 `JWKSURL` / `Issuer` **远程拉 JWKS 验签**，无需进程内共享私钥。

### 3.2 前端应用

| 应用 | 端口 | 说明 |
|---|---|---|
| login-web | 4000 | 登录门户：凭证登录、首次改密、自助注册/建租户、多租户选择（非 OIDC Client，直接调用 `/oidc/login` 等端点） |
| platform-admin-web | 4001 | 平台管理后台（OIDC Client，client_id `platform_admin_web`，public + PKCE） |
| tenant-admin-web | 4002 | 租户管理后台（OIDC Client，client_id `tenant_admin_web`，public + PKCE） |

前端为 pnpm monorepo：`packages/{types,api,auth,ui}` 为共享包（`@ark-iam/ui` 提供设计令牌与共享组件，令牌事实源是 `packages/ui/src/theme.ts` 的 `tokens`），业务页面一律复用共享组件、禁止硬编码色值；视觉规范见根目录 `DESIGN.md`。

### 3.3 技术栈

| 层 | 技术 |
|---|---|
| 后端框架 | Gin + GORM + Go workspace（根 `go.work`，**8 个模块**：4 个 HTTP 应用 `apps/{auth,platformadmin,tenantadmin,gateway}` + 后台编排进程 `apps/domainctl` + `pkg` + `sdk` + `contract`；目录域 `/v1/rp/directory/*` 由 `pkg/appassembly` 的 `DomainDirectory` 实现，没有独立进程；`apps/domainctl` 是域名自动化后台进程（轮询 `_iam-verify.<host>` TXT 推进 `draft→verified` 与就绪实测，无端口、非 `APP` 值，见 run-and-deploy.md） |
| OIDC Provider（旧 OIDC profile） | [zitadel/oidc/v3](https://github.com/zitadel/oidc) `v3.56.0`（`op` 包）；启用原生 RFC 9207 `AuthorizationResponseIssParameterSupported` |
| MCP 资源 profile | [authelia.com/provider/oauth2](https://github.com/authelia/oauth2) `v0.4.8`（`apps/auth/core/oauthas` 适配器；PKCE S256、唯一 `resource`、授权码/刷新/撤销/内省） |
| JWT | golang-jwt/jwt/v5（RP 校验）、go-jose（logout_token 签名） |
| 数据库 | PostgreSQL（主库，`iam`，启动时 AutoMigrate 自动建表、**不写任何数据**；内置数据由安装页 `/install/initialize` 一次性引导），测试用 SQLite 内存库 |
| 缓存/会话 | Redis（SSO 会话、授权状态、令牌元数据、SLO 队列） |
| 日志 | golib/glog（zap 内核，全链路 requestID / traceID） |
| 链路追踪 | OpenTelemetry（OTLP gRPC Collector） |
| 前端 | React 18 + TypeScript + Vite 5 + Ant Design 5 + react-oidc-context |
| 测试 | Go 标准 testing + testify；Playwright（e2e） |

---

## 4. 数据库设计

### 4.1 设计原则

- 统一前缀/命名：表名小写下划线；主键统一 `gormdao.BaseEntity.StringID`——`varchar(36)` **UUID v7**（时间有序，由 `BaseEntity` 自动生成，DTO 侧一律 `string`），审计字段 `created_by/updated_by/deleted_by`；
- **person 为中心的跨租户模型**：身份类字段（username/email/phone/password）只放 `person`，`user`（物理表 `"user"`）只放租户内成员关系与租户内资料；
- **全局 person 与按应用差异化：边界与取舍**——`person` 的"全局"只体现在三处：① **唯一性**（username/primary_email/primary_phone 全库唯一，部分唯一索引）；② **主体编码**（令牌 `sub = person:<id>`，一个人一个全局 id）；③ **凭据与全局生命周期**（密码、`password_status`、全局 `status` 挂 person，多租户共享一套密码）。**它不意味着"所有应用强制共享同一套身份可见性"**——应用维度的差异化发生在 person **之外**的两层，且都已是现状能力：
  - **应用准入（"某些应用不认这个人的账号"）**：由 `user_application` 准入行 + `oidc.enforceAppAccess` 承担（判定式 `Usable`，见 §5.2/§5.4）。同一自然人可进 A 应用、进不了 B 应用，各应用的角色经 `groups` 按 `application_client.app_id` 划命名空间、互不串味。**不需要改 person 表**。
  - **独立身份域（某应用自成一套 client / 会话 / 令牌）**：由**多 issuer** 承担（`iam_domain`/`iam_console_binding` → 请求 issuer，Host 解析 v3 起常开）。隔离的是 `application_client (issuer, code)`、`refresh_token (issuer, token)`、`session (issuer, session_id)` 等**协议态命名空间**，粒度是**租户/域名（issuer）**，不是单个应用。
  - **明确不做**：**person 表不引入"所属应用 / 作用域"列去放宽唯一性**（即"两个不同应用各有一个 `alice`"）。该诉求的本质是"多个身份域"，正解是上面的多 issuer（把该应用放进独立 issuer 域），而非让 person 退化为"每个应用一撮互不相识的人"——后者会同时击穿 `sub=person:<id>`、密码共享与多租户登录。若确需"同一人在不同应用用不同登录名"，那是新增 **person↔应用登录名别名表**（person 全局唯一性不动），仍非在 person 上加作用域列。
- **字典值全部声明为具名类型 + 常量**（如 `TenantStatus`、`AppSource`、`RoleSource`、`AdminType`、`DeptUserRelationType`），实体/DAO/DTO/service 全链路复用该类型与常量，禁止硬编码字符串与 `string(x)` 强转；非法取值校验归 service 入口；
- **布尔语义一律用枚举表达**：表达字典语义的开/关列（`...Flag` / `...Policy`，如 `menu.hidden`、`application.allow_join_by_invite`、`application_client.require_pkce`、`connector.allow_account_link`）一律是 `varchar(16)` + 具名类型 + `enable`/`disable` 常量，禁止 Go `bool`、禁止 `0/1`、禁止真值判断（比较必须写 `== XxxEnable`，`'disable'` 是非空字符串、真值恒为 true）；
- **JSON 列必须显式化**：列一律 `type:json` 且 `serializer:json` + **具名载具类型**（如 `RoleTemplateItemList`、`ConnectorConfig`、`RedirectURIList`），禁止 `datatypes.JSON`、`json.RawMessage`、`[]byte`、`map[string]any`、`any` 承载；写路径只允许 `Create(entity)` 与 `pkg/dao.UpdateFields`（`Select(fields).Updates(entity)`），**禁止** `UpdateMap`、`Update("col", v)`、`UpdateColumn` 写 JSON 列（它们绕过 serializer，会静默写入脏值）；nil 切片入库前归一为空切片；
- 关联表（多对多）独立建表：`user_role`、`role_menu`、`department_user`；
- **唯一性一律用部分唯一索引表达**（`WHERE deleted_at IS NULL`，软删后可重建同名记录）：GORM AutoMigrate 不支持部分索引，事实源是 `pkg/model/automigrate.go` 的幂等 DDL。多 issuer 相关的唯一性都带作用域——域名 host（排除 `released`）、每租户至多一个 active primary、`iam_application_client (issuer, code)`、`iam_console_binding (host, kind)`、`iam_session (issuer, session_id)`、`iam_tenant.issuer`（仅 dedicated 且非空）；
- 令牌/密钥类敏感字段只存**哈希**（`refresh_token.token`、`application_client_secret.value_hash`、`service_account_credential.secret_hash`）；
- 空值可空标识字段存 `NULL`（`person.username/primary_email/primary_phone` 均为可空指针，配唯一索引），避免唯一索引撞空串；可空时间一律用 `*time.Time`（无值即 `NULL`），禁止 `sql.NullTime` 等 `database/sql` 可空包装类型；
- **Schema 按新项目处理**：`AutoMigrate` 只新增缺失的表/列/索引，**不删不改**既有结构；列/表下线即彻底删代码，旧库残留列属预期，处置方式是删库重建（见 §4.5、[run-and-deploy.md](run-and-deploy.md)）。

### 4.2 ER 图

> **本图为精简版实体关系图：每张表只列主键（`PK`）与逻辑外键（`FK`），不罗列普通字段**（完整字段清单见 §4.3 表说明），避免整库全字段堆叠后过于密集。连线两端标注 `1 : N` 关系基数。

> 图中实体名即**物理表名**（统一 `iam_` 前缀，`iam_user` 亦然——历史上曾是 `user`/`tenant_user`，2026-11 已统一为 `iam_user`；`user` 是 PostgreSQL 保留字，注解与业务里沿用逻辑名 `user`，由 golib gormdao 按方言给 `iam_user` 及相关列加引号）。正文叙述为可读性沿用去掉 `iam_` 前缀的逻辑名（如 `domain` 即 `iam_domain`、`console_binding` 即 `iam_console_binding`、`session` 即 `iam_session`、`user` 即 `iam_user`），二者指向同一张表。所有表主键统一为 `varchar(36)` UUID v7（`gormdao.BaseEntity.StringID`）；`created_at/updated_at/deleted_at` 为所有表共有（`gormdao.BaseEntity`），`created_by/updated_by/deleted_by` 只在显式声明这几列的表上出现——这些通用列在图中省略，详见 §4.3。`iam_user.user_id` 与 `iam_department_user.user_id`、`iam_user_role.user_id`、`iam_user_application.user_id`、`iam_service_account_credential.service_account_id`、`iam_service_account_scope.service_account_id` 指向的都是 `iam_user`（**准入的主体是租户账号，不是自然人**：同一自然人在两个租户里的准入互不相干）。
>
> 多 issuer 相关的四张表在三处细节上不同于普通租户表：`iam_domain` 的 `domain` 是唯一键（部分唯一，排除 `released`），`alias` 行经 `target_domain_id` 指向同租户的 `primary` 行；`iam_console_binding` 的 `tenant_id` 是**真实租户 id**（平台行写平台种子租户 `t_platform` 的 id，不用字面量 `platform`），`(host, kind)` 唯一；`iam_session` 以 `(issuer, session_id)` 唯一、`iam_refresh_token` 以 `(issuer, token)` 定位；`iam_application_client` 以 `(issuer, code)` 唯一。`iam_domain` 与 `iam_console_binding` 都保留 `tenant_id` 列但读取走**跨租户作用域**、写入走该行自身租户的显式作用域（见 §7.1）。另有 `iam_domain_ownership`（C3 历史归属账本，无 `tenant_id`、登记为 skip 表、`(scope, value)` 全局唯一）与 `iam_domain_issuer_retirement`（切主域后旧 issuer 的只读验签窗口，含 `tenant_id`）两张多 issuer 配套表，见 §4.3。

```mermaid
erDiagram
    iam_tenant ||--o{ iam_user : "1:N 成员"
    iam_person ||--o{ iam_user : "1:N 成员"
    iam_tenant ||--o{ iam_tenant_invite : "1:N 加入邀请"
    iam_tenant ||--o{ iam_tenant_application : "1:N 开通"
    iam_application ||--o{ iam_tenant_application : "1:N"
    iam_user ||--o{ iam_user_application : "1:N 准入"
    iam_application ||--o{ iam_user_application : "1:N 准入"
    iam_application ||--o{ iam_application_client : "1:N"
    iam_application_client ||--o{ iam_application_client_secret : "1:N"
    iam_tenant ||--o{ iam_department : "1:N"
    iam_department ||--o{ iam_department_user : "1:N"
    iam_user ||--o{ iam_department_user : "1:N"
    iam_tenant ||--o{ iam_role : "1:N"
    iam_application ||--o{ iam_role : "1:N 作用域"
    iam_user ||--o{ iam_user_role : "1:N"
    iam_role ||--o{ iam_user_role : "1:N"
    iam_role ||--o{ iam_role_menu : "1:N"
    iam_menu ||--o{ iam_role_menu : "1:N"
    iam_application ||--o{ iam_menu : "1:N"
    iam_connector ||--o{ iam_user_identity : "1:N"
    iam_tenant ||--o{ iam_connector : "1:N"
    iam_person ||--o{ iam_user_identity : "1:N"
    iam_tenant ||--o{ iam_domain : "1:N"
    iam_tenant ||--o{ iam_console_binding : "1:N"
    iam_tenant ||--o{ iam_domain_issuer_retirement : "1:N 退下的旧 issuer"
    iam_person ||--o{ iam_person_email_verification : "1:N 可信邮箱"
    iam_user ||--o{ iam_service_account_credential : "1:N 服务账号凭据"
    iam_user ||--o{ iam_service_account_scope : "1:N scope 授权"
    iam_api_resource ||--o{ iam_service_account_scope : "1:N 按资源授予"
    iam_application |o--o{ iam_api_resource : "0..1 可选绑定应用"
    iam_person ||--o{ iam_refresh_token : "1:N"
    iam_person ||--o{ iam_session : "1:N"
    iam_person ||--o{ iam_user_login_log : "1:N"
    iam_tenant ||--o{ iam_audit_log : "1:N"
    iam_person ||--o{ iam_oauth_grant : "1:N 授权"
    iam_tenant ||--o{ iam_oauth_grant : "1:N 使用租户"
    iam_user ||--o{ iam_oauth_grant : "1:N 租户成员"
    iam_api_resource ||--o{ iam_oauth_grant : "1:N 授权资源"
    iam_application_client |o--o{ iam_oauth_grant : "1:N 客户端"
    iam_oauth_grant ||--o{ iam_oauth_grant_request : "1:N request 关联"
    iam_oauth_grant ||--o{ iam_oauth_auth_code : "1:N 授权码"
    iam_oauth_grant ||--o{ iam_oauth_access_token : "1:N access 存根"
    iam_oauth_grant ||--o{ iam_oauth_refresh_token : "1:N 刷新族"
    iam_api_resource ||--o{ iam_api_resource_scope : "1:N scope 目录"
    iam_tenant ||--o{ iam_tenant_api_resource : "1:N 订阅"
    iam_api_resource ||--o{ iam_tenant_api_resource : "1:N 被订阅"
    iam_tenant ||--o{ iam_api_resource_scope : "1:N 归属租户"
    iam_tenant ||--o{ iam_oauth_auth_code : "1:N 使用租户"
    iam_tenant ||--o{ iam_oauth_access_token : "1:N 使用租户"
    iam_tenant ||--o{ iam_oauth_grant_request : "1:N 使用租户"

    iam_tenant {
        string id PK
    }
    iam_person {
        string id PK
    }
    iam_user {
        string id PK
        string tenant_id FK
        string person_id FK
    }
    iam_tenant_invite {
        string id PK
        string tenant_id FK
    }
    iam_application {
        string id PK
    }
    iam_application_client {
        string id PK
        string tenant_id FK
        string app_id FK
        string issuer
        string allow_resource_authorization
    }
    iam_application_client_secret {
        string id PK
        string application_client_id FK
    }
    iam_tenant_application {
        string id PK
        string tenant_id FK
        string app_id FK
    }
    iam_user_application {
        string id PK
        string tenant_id FK
        string user_id FK
        string app_id FK
    }
    iam_department {
        string id PK
        string tenant_id FK
    }
    iam_department_user {
        string id PK
        string tenant_id FK
        string department_id FK
        string user_id FK
    }
    iam_role {
        string id PK
        string tenant_id FK
        string app_id FK
    }
    iam_user_role {
        string id PK
        string tenant_id FK
        string user_id FK
        string role_id FK
    }
    iam_menu {
        string id PK
        string app_id FK
    }
    iam_role_menu {
        string id PK
        string tenant_id FK
        string role_id FK
        string menu_id FK
    }
    iam_connector {
        string id PK
        string tenant_id FK
    }
    iam_user_identity {
        string id PK
        string person_id FK
        string connector_id FK
    }
    iam_domain {
        string id PK
        string tenant_id FK
    }
    iam_console_binding {
        string id PK
        string tenant_id FK
    }
    iam_domain_issuer_retirement {
        string id PK
        string tenant_id FK
    }
    iam_person_email_verification {
        string id PK
        string person_id FK
    }
    iam_service_account_credential {
        string id PK
        string tenant_id FK
        string service_account_id FK
    }
    iam_api_resource {
        string id PK
        string app_id FK
        string audience
        string owner_tenant_id
        string resource_kind
        string verification_status
    }
    iam_service_account_scope {
        string id PK
        string tenant_id FK
        string service_account_id FK
        string resource_id FK
    }
    iam_refresh_token {
        string id PK
        string person_id FK
        string tenant_id FK
        string user_id FK
        string application_client_id FK
    }
    iam_session {
        string id PK
        string person_id FK
        string tenant_id FK
    }
    iam_user_login_log {
        string id PK
        string person_id FK
        string tenant_id FK
        string user_id FK
    }
    iam_audit_log {
        string id PK
        string actor_person_id FK
        string actor_user_id FK
        string tenant_id FK
        string client_id_hash
    }
    iam_api_resource_scope {
        string id PK
        string tenant_id FK
        string resource_id FK
        string code
        string status
    }
    iam_tenant_api_resource {
        string id PK
        string tenant_id FK
        string resource_id FK
        string status
    }
    iam_oauth_grant {
        string id PK
        string issuer
        string tenant_id FK
        string tenant_member_id FK
        string person_id FK
        string client_kind
        string client_id
        string resource_id FK
        string status
        int version
    }
    iam_oauth_grant_request {
        string id PK
        string grant_id FK
        string request_id
        string tenant_id FK
    }
    iam_oauth_auth_code {
        string id PK
        string request_id
        string issuer
        string client_id
        string resource_id FK
        string person_id FK
        string tenant_id FK
        string active
    }
    iam_oauth_access_token {
        string id PK
        string signature
        string request_id
        string grant_id FK
        string issuer
        string client_id
        string resource_id FK
        string tenant_id FK
        string person_id FK
        string user_id FK
    }
    iam_oauth_refresh_token {
        string id PK
        string token_hash
        string request_id
        string grant_id FK
        string active
    }
    iam_oauth_cimd_client {
        string id PK
        string client_id
        string source_host
        string expires_at
    }
    iam_oauth_trust_domain {
        string id PK
        string domain
        string purpose
        string status
    }
    iam_oauth_cimd_policy {
        string id PK
        string client_id
        string application_client_id FK
        string status
    }
```

### 4.3 表说明（按业务域）

#### 身份域（跨租户）

| 表 | 说明 |
|---|---|
| `iam_person` | **自然人**：全局唯一身份。username / primary_email / primary_phone 可空且全局唯一（NULL 不撞唯一索引）；密码 bcrypt 哈希；`password_status`（`PasswordStatus`：normal/must_change）标识"临时密码 / 被重置后必须先改密"（登录链路据此拦截）；`status`（`PersonStatus`：active/suspended）全局挂起 |
| `iam_user` | **租户账号**（领域实体 `UserEntity`，物理表名 `iam_user`；`user` 是 PG 保留字，注解/叙述沿用逻辑名 `user`，由 gormdao 按方言给表名与列加引号）：member=真实用户（person × tenant 成员记录，可登录/入部门）；machine=服务账号（`person_id` 恒空，不可登录/无自然人/不可任部门负责人，但**从属部门**：主部门 primary 必填 + 参与部门 secondary 可多条，仅作角色主体与凭据归属）；`source` 区分 builtin（随租户创建由系统生成：平台建租户的管理员 / 自助开通租户的 owner / 首次引导写入的内置管理员）与 manual；`owner_type`（`OwnerType`：owner/normal）仅真实用户可持有；租户内资料仅 name/description/avatar |
| `iam_user_identity` | 外部身份关联：person 在外部 IdP（Connector）的身份映射，`external_subject` 为外部主体标识 |
| `iam_user_login_log` | 登录日志：记录每次登录的时间/IP/UA/类型 |
| `iam_person_email_verification` | **可信邮箱验证记录**（v3 §5.8 B1 / 邮箱域发现 S10 的前置）：`(person_id, normalized_email)` 唯一（同邮箱对同一 person 至多一条当前记录，换绑 = revoke 旧行 + 新增），`state`（`PersonEmailVerificationState`：`verified` 当前生效 / `pending` 已发起未完成不可信 / `revoked` 已撤销）；验证 token 只存 `sha256` 摘要（`token_hash`，明文仅在发信一次出现、绝不落库/日志），`expires_at`/`consumed_at` 支持过期与一次性消费。`OP` 的 `primary_email` 不作为控制权证明，故需本表独立验证态。本表**无 `tenant_id` 列**（身份域全局，按 `person_id` 归属），登记在 `pkg/dbclient` 的 `tenantScopeSkipTables` |

#### 租户域

| 表 | 说明 |
|---|---|
| `iam_tenant` | 租户：`type` 分 customer/platform（分类标识，不参与隔离判定）；`code` 由服务端自动生成（`t_<12 位随机 hex>`，首次引导写入的平台租户固定为 `t_platform`），创建后不可改、未删除行内唯一；`status` 三值（`TenantStatus`：`provisioning` 建租中不可签发 / `active` 可服务 / `suspended` 已挂起）——`IsActive()` **只认 `active`**，登录租户列表、令牌签发（含服务账号 token）均按它 fail-closed，且是字段权威矩阵里的 `immutable`（平台租户被挂起会整栈失联，控制台拒写）；`isolation_mode`（`TenantIsolationMode`：`dedicated` 专属 = 自定义域 + 独立 issuer / `shared` 共享 = 中央 issuer）只在建租时写入，通用控制台 PUT 不可改；`issuer` 是 D 租户的**派生缓存**（事实源是 `iam_domain` 的 active primary 行），平台/共享租户为空；`domain_epoch` 是域名/issuer 变更版本号；三个**登录方式（密码组合）开关列** `allow_username_password_login` / `allow_email_password_login` / `allow_phone_password_login`（具名枚举 `TenantUsernamePasswordLoginPolicy` / `TenantEmailPasswordLoginPolicy` / `TenantPhonePasswordLoginPolicy`，`varchar(16)`，取值 `enable`/`disable`，默认 `enable`；空值/历史行按启用，显式 `disable` 或非法存储值按关闭 fail-closed）**仅 dedicated（D）租户生效**：请求 issuer 命中该租户 issuer 时与申请应用级策略取**交集**；每一列对应一个「标识类型 × password」组合方式（`username_password` / `email_password` / `phone_password`，见 `model.LoginMethod`），配置随租户保留、不随主域切换/别名变化；未来验证码方式（`email_otp` / `phone_otp`）另加独立开关列（默认 `disable`），不复用这三列；见 §5.2「登录方式门禁」 |
| `iam_tenant_invite` | 加入邀请：通道 B 的凭据，`code` 邀请码 + `status`（pending/accepted/revoked）+ 可空 `expires_at` |
| `iam_tenant_application` | **订阅层**：租户-应用开通关系，`status` 开通状态（无 `config` / `granted_scope` 通用 JSON 列）。订阅是**准入的上界**：订阅不满足时该应用下的准入必然无效，但准入行**不做级联删除**（重新订阅即恢复，见权限域 `iam_user_application` 与 §5.4） |
| `iam_domain` | **域名（Host → 租户 → issuer 的事实源）**：`domain` 是裸 host 字面量（入库只做去空白 + 小写归一，不剥离 scheme/端口/路径——调用方须传裸 host；国际化域名按其 punycode 形式传入）；`domain_role` 为 `primary` 主域（issuer 来源，每租户至多一个 active）/ `alias` 别名（经 `target_domain_id` 指向同租户 primary，命中即 302，不签 token）/ `discovery` 纯邮箱域发现（只登记邮箱域用于归属发现，不接 HTTP、不 302、不派生 issuer、不发 binding）/ `branded` 品牌域（预留角色，无写入路径）；`domain_usage` 为 `login` 登录宿主 / `email` 邮箱域 / `both`（**角色×用途约束**：`discovery` 必须 `usage=email` 且禁设 target；`usage=email` 只允许 `discovery`；`primary` 必须 `login`/`both`；`discovery` 允许从 `verified` 直接 active、跳过 tls_ready）；`status` 是单一状态机 7 态（`draft` → `verified` → `tls_ready` → `active` → `disabled` → `retired` → `released`，`active` 是唯一可用态，`retired` 作为墓碑仍占 host，`released` 为终态可重新登记）；`verification_method`（manual/dns_txt）与 `verification_token`、`verified_at`、`tls_ready_at`、`retired_at`、`released_at`、`release_approval`（正式 release 的审批单号）、`retire_reason` 记录每次流转的留证。**租户作用域**：本表含 `tenant_id` 但**不**登记 `tenantScopeSkipTables`，读取一律显式声明作用域（`ExplicitTenantContext` / `CrossTenantContext`），写入用该行自身租户的显式作用域——`tenant_id` 表达「域名归谁」，与「谁在操作」无关；唯一约束与索引语义见本节末「关键唯一约束与索引（多 issuer）」 |
| `iam_console_binding` | **Host → 租户/issuer/client/audience 的绑定事实源**（`/config.json`、鉴权中间件、back-channel 读同一份）：`host` 为归一化 Host（可含端口）、`tenant_id` 是该 Host 的**真实租户 id**（平台行写平台种子租户 `t_platform` 的 id，不用字面量 `platform`）、`issuer`/`client_id`/`audience`/`redirect_uri` 是该 Host 用来服务 OIDC 的参数、`kind`（`ConsoleBindingKind`：`platform` 平台控制台 / `tenant` D 租户控制台 / `central` 中央入口；`central` 与 `platform` 一样放行平台专属路径）、`status`（`ConsoleBindingStatus`：`draft` 建租中不对外 / `enable` 可用 / `disable` 停用）、`created_by`/`updated_by` 为操作人审计列。`(host, kind)` 唯一（未删除行），因此同一 Host 可同时有 platform 与 tenant 两行；读取用 `CrossTenantContext`、写入用 `ExplicitTenantContext(binding.tenant_id)` |
| `iam_domain_ownership` | **C3 不可变历史归属账本**（v3 §5.5 B5）：某 `scope`（`issuer` 完整 issuer URL / `host` 归一化 Host）上的某个 `value` **首次被某租户发布**时写一行，此后降级/停用/释放/软删**均不删不转**——它是「该 host/issuer 历史上归谁」的唯一事实源，与 `iam_domain` 当前角色无关（全路径按本表历史归属判定）。`(scope, value)` 跨租户全局唯一：保证「曾发布」的 host/issuer 只有原租户能再次使用，「从未发布」的 host 允许任意租户首次登记。`owner_tenant_id` 记录首次发布租户（不可变），`frozen`（`DomainOwnershipFrozen`：`enable` 历史缺失/冲突→冻结，全路径拒绝跨租户转让与发布 / `disable` 正常）。本表**无 `tenant_id` 列**（归属租户存 `owner_tenant_id` 语义列），读走 `CrossTenantContext`，故登记到 `pkg/dbclient` 的 `tenantScopeSkipTables` |
| `iam_domain_issuer_retirement` | **切换主域后退下的旧 issuer 只读验签窗口**（v3 §5.9 S11）：每次 `SwitchPrimaryDomain` 把旧 issuer 退下时写一行，窗口 `[T0, Tend)`——`T0`=切换事务提交点起停签、`Tend`=`Emax + 30s`（`Emax`=已签旧 JWT 的 exp 安全上界，30s 为 RP 验签时钟容差）。窗口内旧 Host 只放行 discovery/JWKS 的 GET/HEAD（返回精确旧 issuer），旧 authorize/token/userinfo/logout 返 410；`Tend` 起旧只读端点也 410。旧 refresh / 在途授权码 / 旧 OP 会话切换即作废（按 issuer+登录代次），回切不复活。旧 JWT 验签依赖共享 keyset 的旧 `kid` 保留至窗口结束 |

#### 部门架构域

| 表 | 说明 |
|---|---|
| `iam_department` | 部门树节点（租户内用户容器）：`parent_id` 树 + `dept_path`/`dept_depth` 物化路径，`status` 启停用。**部门只有名称、无业务编码** |
| `iam_department_user` | 部门关系（多态）：`relation_type` 强类型枚举 primary/secondary/leader（primary 行政主部门至多 1 行/用户） |

#### 权限域

| 表 | 说明 |
|---|---|
| `iam_role` | 角色：租户内 + 按应用（`app_id`）作用域；`source` builtin/custom；`admin_type` admin/normal 是系统管理能力标签（**内置角色整体只读**：禁删、禁编辑——名称/描述/编码一律不可改）。`code` 是**跨系统授权契约值**（`^[a-z][a-z0-9_]*$`）：它是 OIDC ID token `groups` 声明的取值，下游系统按「前缀 + 编码」认自己的策略名（如对象存储 `claim_prefix=iam_` → 策略 `iam_platform_admin`）。**编码只有两个来源，租户侧没有任何写入入口**：① 产品锚点角色（`platform_admin`/`tenant_admin`，`source=builtin && admin_type=admin`，由首次引导或建租户产生）；② **应用角色模板**（`application.role_template`，开通应用时物化到该租户，`source=builtin && admin_type=normal`）。**租户自建角色（`source=custom`）的 `code` 恒为空串、不进入 `groups` 声明**——下游策略是全局命名实体（策略名 = `claim_prefix` + 编码，全租户共用一条、无映射表可回查），若允许租户写编码，任何租户管理员都能造出一个撞上既有策略的编码从而自提权；把契约值收归应用方定义后，「定义值的人」与「在下游供给策略的人」是同一主体，不再需要保留字护栏。**该声明只下发给「本角色所属应用的客户端」**（作用域键 = `application_client.app_id`，见 §5.4）：下游只认自己那个应用的编码，跨应用的角色不会进入其策略命名空间；反之若按租户全量下发，在无关应用里造一个同码角色即可命中下游策略（跨应用越权）。**无 `type`、无 `is_default`** |
| `iam_menu` | 菜单：按应用管理（`app_id`），支持树（`parent_id`）；`type` directory/menu/button；`visibility` public/member/admin 为可见性门槛；`seed_key` 为种子身份键（控制台不可见不可写）。**顺序由 `sort` 唯一决定**（升序，同值按 `code`，见 `pkg/dao.MenuOrderBySort`）：所有面向界面的菜单查询（两端侧边栏、角色授权树、菜单管理树/列表）都必须显式 ORDER BY，缺省顺序数据库不保证、控制台改排序会看不到效果。**维护权归应用归属租户**（经 `application.owner_type/owner_tenant_id` 推导，写入口 `/v1/tenant/applications/{appID}/menus`，见 §4.5）；**无 `tenant_id`、无 `permission`**（菜单本身全局一份，租户按订阅聚合只读消费） |
| `iam_user_application` | **准入层**：用户-应用准入（`user_id` 指向 `user.id`，成员与服务账号同构），是「某用户可否使用某应用」的**唯一事实源**；`status`（`UserApplicationStatus`：enable/disable，撤销=置 disable、行保留以备审计）与 `source`（`UserApplicationSource`：manual 手工分配 / role 由角色授予自动补齐 / provision 引导写入）。唯一性靠部分唯一索引 `iam_uk_user_application_active (tenant_id, user_id, app_id) WHERE deleted_at IS NULL`（软删后可重授，与 `iam_user_role` 的 `iam_uk_user_role_active` 同形）。判定式与不变式（角色授予自动补准入、撤销准入级联软删该应用 `user_role`、取消订阅不级联）见 `pkg/core/application` |
| `iam_user_role` | **授权层**：用户-角色关联（授权**不产生**可用性：有角色而无准入仍不可用；反之写角色会**自动补**准入，撤销角色**不**回撤准入） |
| `iam_role_menu` | 角色-菜单关联（可访问菜单） |

> 业务权限点不由 IAM 承载：**业务级**的 `role_scope` 与 `system`（冗余配置）表仍不存在。P0 新增的 `iam_api_resource` / `iam_service_account_scope` 只承载**机器 token 的 API 资源目录与 scope 授权**（不是业务策略引擎）；`iam_api_resource` 为全局表（登记在 `tenantScopeSkipTables`）。

#### 应用与客户端域（OIDC）

| 表 | 说明 |
|---|---|
| `iam_application` | 业务应用定义：编码/名称/描述/来源（`source`：builtin/first_party/third_party）/状态/排序/两个**入口策略**具名枚举开关列（`allow_person_create_tenant` 通道 A：`AppPersonCreateTenantPolicy`、`allow_join_by_invite` 通道 B：`AppJoinByInvitePolicy`，取值 enable/disable；NULL ≡ disable，判定见 §5.1）/`seed_key`（内置应用的种子身份键）/`role_template`（**应用角色模板**：`RoleTemplateItemList`（`[{code,name}]`，`serializer:json`），本应用对外的契约角色清单，见 §5.4；平台侧维护，`create_only`）/**归属** `owner_type`（`AppOwnerType`：platform/tenant）+ `owner_tenant_id`（归属租户 id，`owner_type=tenant` 时非空；内置应用归属平台租户 `t_platform`）——决定**菜单维护权**：只有归属租户能维护该应用菜单，两列均 immutable（见 §4.5）。控制台只能创建 `third_party`（归属租户由创建入参指定）；三个**登录方式（密码组合）开关列** `allow_username_password_login` / `allow_email_password_login` / `allow_phone_password_login`（具名枚举 `AppUsernamePasswordLoginPolicy` / `AppEmailPasswordLoginPolicy` / `AppPhonePasswordLoginPolicy`，`varchar(16)`，取值 `enable`/`disable`，默认 `enable`；空值/历史行按启用，显式 `disable` 或非法存储值按关闭 fail-closed），每一列对应一个「标识类型 × password」组合方式（`username_password` / `email_password` / `phone_password`，见 `model.LoginMethod`），与 D 租户级开关取交集，见 §5.2「登录方式门禁」；未来验证码方式（`email_otp` / `phone_otp`）另加独立开关列（默认 `disable`），不复用这三列 |
| `iam_application_client` | **OAuth/OIDC 客户端**：`code` 即 `client_id`（创建时必填，`^[a-z][a-z_]*$`：小写字母开头，仅小写字母与下划线）、`app_id` 归属、**`issuer` 所属 issuer**（平台 client 绑平台 issuer、D client 绑 D issuer；**创建后不可变**，update 不写该列）、redirect_uris / post_logout_redirect_uris、grant_types、token_endpoint_auth_method、`require_pkce`/`require_auth_time`（`ClientPKCEPolicy`/`ClientAuthTimeClaimPolicy`，enable/disable）、令牌 TTL、来源（`source`）；**`allow_resource_authorization`**（`ClientResourceAuthorizationPolicy`：enable/disable，默认 `disable`）是资源 profile 的显式 opt-in，不改变旧 OIDC 的 `grant_types`/`require_pkce`/`redirect_uris` 语义。唯一键是 **`(issuer, code)`**（未删除行）——同一个 `client_id` 可以在不同 issuer 下并存，因此 issuer 是 client 的隔离维度；内置的 `platform_admin_web` / `tenant_admin_web` 绑平台 issuer，D 租户控制台的 client 是 `tenant_console`（primary activate 同事务创建，绑该租户 issuer） |
| `iam_application_client_secret` | 客户端密钥：只存哈希（`value_hash`）+ 前缀（`value_prefix`），支持过期/吊销 |
| `iam_service_account_credential` | **服务账号凭据**（新）：`service_account_id` 指向 `iam_user.id`（machine）；`credential_type` = `client_secret` / `public_key`；`secret_hash`（SHA-256 十六进制，仅经 `pkg/credential.HashSecret` 写）+ `secret_prefix`；`public_key_jwk`（具名载具 `ServiceAccountPublicKeyJWK`，公开 JWK 白名单字段）+ `key_algorithm`（RS256/ES256）；`expires_at` 必填（缺省 90 天、最大 365 天）、`last_used_at`、`revoked_at`；可用性判定 `deleted_at IS NULL ∧ revoked_at IS NULL ∧ expires_at > now` |
| `iam_api_resource` | **API 资源（audience 目录）**：`audience` 全局唯一（含软删行）、大小写敏感、创建后不可改；`app_id` 空串 = app-less 资源（只做 scope 授权），创建后不可改；`status` = enable/disable；`app_id=''` 只能由内置种子写入（`rpapi`、`iam_exchange`）；MCP 用户委托授权新增：`resource_kind`（`APIResourceKind`：api/mcp，仅 `mcp` 可被用户委托授权）、`owner_tenant_id`（资源归属租户语义列，从绑定应用的 `owner_tenant_id` 派生；本表是全局表无 `tenant_id`）、`description`/`logo_url`/`terms_url`/`privacy_url`（同意页展示）、`verification_status`（`APIResourceVerificationStatus`：pending/verified/failed）与 `verified_at`/`verified_by`（域名控制权验证；只有 `verified + enable + mcp` 且 `app_id` 非空的资源可被资源 profile 授权） |
| `iam_service_account_scope` | **服务账号 scope 授权**（新）：`(tenant_id, service_account_id, resource_id, scope)` 唯一；全量替换在同一事务内物理 DELETE + INSERT（无 tombstone）；无 `deleted_at` 列 |

#### 会话与审计域

| 表 | 说明 |
|---|---|
| `iam_refresh_token` | 刷新令牌：SHA-256 哈希存储；承载 `issuer`/`tenant_id`/`user_id`/`session_id`，还原 scope/amr/auth_time；轮换与吊销字段。**按 `(issuer, token)` 定位**（索引 `iam_idx_refresh_issuer_token`），轮换保持 issuer；按 issuer 撤销时只影响该 issuer 的行 |
| `iam_session` | 会话审计：SSO 会话落库记录，**唯一键为 `(issuer, session_id)`**（同一 session id 可在不同 issuer 下各有一行）。**只追加、无状态列**——撤销时间由 `refresh_token.revoked_at` 承担 |
| `iam_audit_log` | 操作审计：动作、目标、结果、IP/UA、详情；MCP 管理动作追加 `consent.approve`/`consent.deny`、`oauth_grant.revoke`、`oauth_resource.*`、`oauth_scope.*`、`oauth_trust_domain.*`、`oauth_cimd_policy.*`（`client_id` 列仅 64 字符，CIMD URL 等长 client_id 只写 `client_id_hash = sha256(client_id)`，详情可回查 grant） |

> 注：SSO 会话的**活体数据**存 Redis（`iam:oidc:sso_session:*`、`iam:oidc:sso_user_sessions:*`），`session` 表是审计落库；`refresh_token` 与 `session` 通过 `session_id` 关联。

#### MCP 用户委托授权域（`resource_delegated`）

与旧 OIDC 状态表完全分离（旧表/Redis 不动）；唯一真相源是下列 `iam_oauth_*` / 资源目录表。**租户作用域**：`iam_oauth_grant` / `iam_oauth_grant_request` / `iam_oauth_auth_code` / `iam_oauth_access_token` / `iam_api_resource_scope` / `iam_tenant_api_resource` 带 `tenant_id`，由租户插件自动过滤（`tenant_id` 为**使用租户**；资源归属租户是 `iam_api_resource.owner_tenant_id` 语义列）；`iam_oauth_refresh_token`、`iam_oauth_cimd_client`、`iam_oauth_trust_domain`、`iam_oauth_cimd_policy` 与 `iam_api_resource` 是全局表（无 `tenant_id`），登记在 `pkg/dbclient` 的 `tenantScopeSkipTables`，读走 `CrossTenantContext`/显式作用域。

| 表 | 说明 |
|---|---|
| `iam_api_resource_scope` | **资源 scope 目录**（同意页「权限名/说明」的事实源）：`tenant_id` = 资源归属租户、`resource_id`、`code`（如 `orders:read`）、`name`、`description`、`status` enable/disable；`(resource_id, code)` 未删除行唯一。停用 scope 时同事务收缩已有 grant 的 `scopes` 并 `version+1`；`offline_access` 是标准 scope、不属于资源 scope 目录 |
| `iam_tenant_api_resource` | **租户对资源的订阅**：`tenant_id`、`resource_id`、`status` enable/disable、`subscribed_by`；`(tenant_id, resource_id)` 未删除行唯一。**资源归属租户自用不需要订阅**；其他使用租户必须持有启用订阅才可通过实时准入（见 §5.11） |
| `iam_oauth_grant` | **授权（同意）记录**：一行 = 某 person 在某使用租户 T、通过某客户端（`client_kind`：registered/cimd + `client_id`）在资源 R 上同意的 scope 并集（`scopes` JSON 载具，可含 `offline_access`）。`issuer`、`tenant_id`、`tenant_member_id`、`person_id`、`resource_id`；`status` active/revoked；`version`（同意变更/撤销 +1）；`granted_at`/`last_granted_at`/`revoked_at`/`last_used_at`；`revoked_by`（`OAuthGrantRevokedBy`：user/tenant/platform/resource/member_removed）。**同一 `(issuer, tenant_id, person_id, client_kind, client_id, resource_id)` 仅一行未删除记录**（部分唯一索引 `iam_uk_oauth_grant`）：重新同意复用同一行（`scopes = 已有 ∪ 新请求 ∩ 当前启用 scope`、`status=active`、`version+1`、清空撤销字段），不新增第二行；只有 `active` 且 `version` 与签发时快照一致才可换码/刷新 |
| `iam_oauth_grant_request` | **授权 ↔ 协议 requestID 关联**（追加型，无软删/无 `updated_at`）：`grant_id`、`request_id`（**全表唯一** `iam_uk_oauth_grant_request`，一次授权码换码一个刷新族 id，轮换保持不变）、`tenant_id`；用于按 requestID 反查 grant 做撤销/协议态清理 |
| `iam_oauth_auth_code` | **资源 profile 授权码**（`oauthas` 适配层独占写）：`code_hash`（授权码签名段的 SHA-256，不存原文，唯一 `iam_uk_oauth_auth_code`）、`request_id`、`issuer`、`client_id`（注册客户端 code 或 CIMD URL）、`resource_id`、`person_id`、`tenant_id`、`payload`（`OAuthRequesterPayload` JSON：requested/granted scope、resource、表单参数含 PKCE、登录会话快照、`__ark_grant_version`）、`active` enable/disable、`expires_at`；无软删、无 `updated_at`；签发 → 换码（`active=disable`）→ TTL 过期清理 |
| `iam_oauth_access_token` | **资源 access token 存根**（`oauthas` 独占写）：`signature` = JWT 签名段的 SHA-256（不存原文，唯一 `iam_uk_oauth_access_token`）、`request_id`、`grant_id`、`issuer`、`client_id`、`resource_id`、`tenant_id`（使用租户）、`person_id`、`user_id`（租户成员 `iam_user.id`）、`payload`（scope 等 + grant version 快照）、`expires_at`；撤销即物理删除（无软删）；过期/TTL 清理 |
| `iam_oauth_refresh_token` | **资源 refresh token 刷新族**：`token_hash` = refresh token 签名段 SHA-256（不存原文，唯一 `iam_uk_oauth_refresh_token`）、`request_id`（刷新族 id，轮换不变）、`grant_id`、`access_signature`（同批 access 签名摘要）、`active` enable/disable、`grace_deadline`（可选宽限）、`payload`（scopes/auth_time/amr 等）、`expires_at`。**DDL 无 `tenant_id` 列**（全局表，租户归属经 `grant_id → iam_oauth_grant.tenant_id` 回查）；轮换/撤销置 `active=disable`；TTL 清理 |
| `iam_oauth_cimd_client` | **CIMD 客户端 metadata 缓存**（全局表）：`client_id` 唯一、`metadata`（`CIMDClientMetadata` JSON 白名单载具，外部不可信文本）、`source_host`、`expires_at`、`last_success_at`；无软删，按 `expires_at` 过期 GC（缓存默认 5 分钟） |
| `iam_oauth_trust_domain` | **平台信任域**（全局表）：`domain`（域名或 `*.example.com` 通配域）、`purpose`（`OAuthTrustDomainPurpose`：cimd CIMD 来源域 / resource 资源共享域）、`status` enable/disable、`verified_by`/`note`；`(domain, purpose)` 未删除行唯一（`iam_uk_oauth_trust_domain`）。CIMD 文档抓取只允许命中启用信任域 |
| `iam_oauth_cimd_policy` | **CIMD → 旧 OIDC 显式准入映射**（全局表）：`client_id`（CIMD URL，未删除行唯一 `iam_uk_oauth_cimd_policy`）、`application_client_id`（绑定的既有 `iam_application_client.id`）、`status` enable/disable。默认无行即拒绝旧 OIDC 的 URL `client_id`；绑定行只引用既有客户端配置（grant/response/scope/TTL/状态仍从 `iam_application_client` 取），不适用于资源 profile（资源 profile 直接用共享 CIMD 解析 + 资源目录准入） |

#### 关键唯一约束与索引（多 issuer）

以下全部是**部分唯一索引**（`WHERE deleted_at IS NULL`，软删后可重建同名记录），DDL 在 `pkg/model/automigrate.go`；GORM AutoMigrate 不支持部分索引，因此以显式幂等 DDL 为准：

| 索引 | 列与条件 | 语义 |
|---|---|---|
| `iam_idx_domain_host_unique` | UNIQUE `(domain)` WHERE `status <> 'released'` | host 在未删除且未释放的行内唯一：`retired` 仍占 host，`released` 才释放并允许重新登记 |
| `iam_idx_domain_primary_active_unique` | UNIQUE `(tenant_id)` WHERE `domain_role='primary' AND status='active'` | 每个租户至多一个 active primary——「一个租户一个 issuer」的 DB 兜底（编排侧另有租户行锁） |
| `iam_idx_domain_target` / `iam_idx_domain_tenant_status` | 普通索引 `(tenant_id, target_domain_id)` / `(tenant_id, status)` | alias 级联与 target 校验反查、控制台按状态分页 |
| `iam_idx_tenant_issuer_dedicated_unique` | UNIQUE `(issuer)` WHERE `isolation_mode='dedicated' AND issuer<>''` | 两个 D 租户不得共用 issuer；offboard 清空 issuer 后释放 |
| `iam_idx_console_binding_host_kind_unique` | UNIQUE `(host, kind)` | 同 Host 可各有 platform / tenant 一行；软删后可重建 |
| `iam_idx_application_client_issuer_code_unique` | UNIQUE `(issuer, code)` | 同一 `code` 可跨 issuer 并存，同 issuer 内唯一 |
| `iam_idx_session_issuer_sid_unique` | UNIQUE `(issuer, session_id)` | 会话审计按 issuer 隔离 |
| `iam_idx_refresh_issuer_token` | 普通索引 `(issuer, token)` | refresh token 按 `(issuer, token)` 定位 |
| `iam_idx_person_email_verification_unique` | UNIQUE `(person_id, normalized_email)` WHERE `deleted_at IS NULL` | 同一邮箱对同一 person 至多一条当前可信验证记录 |
| `iam_idx_domain_issuer_retirement_unique` | UNIQUE `(old_issuer)` WHERE `deleted_at IS NULL` | 同一旧 issuer 的只读验签窗口唯一 |
| `iam_idx_domain_ownership_scope_value_unique` | UNIQUE `(scope, value)` WHERE `deleted_at IS NULL` | 某 host/issuer 的历史归属跨租户全局唯一（「曾发布」只能原租户再用） |
| `iam_idx_service_account_credential_sa` | 普通（部分）`(tenant_id, service_account_id)` WHERE `deleted_at IS NULL` | token 签发按 SA 列凭据 / 凭据列表页同前缀分页 |
| `iam_idx_service_account_credential_expiring` | 普通（部分）`(expires_at)` WHERE `deleted_at IS NULL AND revoked_at IS NULL` | 到期指标：按 expires_at 统计 7/30 天内到期的有效凭据 |
| `iam_uk_api_resource_audience` | UNIQUE 全表 `(audience)`（**不带** `deleted_at IS NULL`） | audience 全局唯一（含软删行，软删不释放） |
| `iam_idx_api_resource_app` | 普通（部分）`(app_id, status)` WHERE `deleted_at IS NULL` | 应用详情/授权界面列该应用绑定且启用的资源 |
| `iam_uk_service_account_scope` | UNIQUE 全表 `(tenant_id, service_account_id, resource_id, scope)` | 同一授权不重复；全量替换事务内物理 DELETE + INSERT |
| `iam_uk_api_resource_scope` | UNIQUE `(resource_id, code)` WHERE `deleted_at IS NULL` | 同一资源下 scope code 唯一；软删后释放 |
| `iam_uk_tenant_api_resource` | UNIQUE `(tenant_id, resource_id)` WHERE `deleted_at IS NULL` | 同一租户同一资源至多一条有效订阅 |
| `iam_uk_oauth_grant` | UNIQUE `(issuer, tenant_id, person_id, client_kind, client_id, resource_id)` WHERE `deleted_at IS NULL` | 同一 person/租户/客户端/资源只有一条授权记录（重新同意复用并 `version+1`，不新增行） |
| `iam_uk_oauth_grant_request` | UNIQUE 全表 `(request_id)` | 协议 requestID 全局唯一（追加型表，无软删） |
| `iam_uk_oauth_auth_code` | UNIQUE 全表 `(code_hash)` | 资源 profile 授权码摘要唯一（不存原文） |
| `iam_uk_oauth_access_token` | UNIQUE 全表 `(signature)` | 资源 access token 签名摘要唯一（不存原文） |
| `iam_uk_oauth_refresh_token` | UNIQUE 全表 `(token_hash)` | 资源 refresh token 摘要唯一（不存原文） |
| `iam_uk_oauth_cimd_client_client_id` | UNIQUE 全表 `(client_id)` | CIMD 缓存按 URL `client_id` 唯一 |
| `iam_uk_oauth_trust_domain` | UNIQUE `(domain, purpose)` WHERE `deleted_at IS NULL` | 同一域同一用途至多一条有效信任域 |
| `iam_uk_oauth_cimd_policy` | UNIQUE `(client_id)` WHERE `deleted_at IS NULL` | 一个 CIMD URL 只绑定一个旧 OIDC 策略 |

> MCP 相关普通索引（`iam_idx_*`，全部由 `pkg/model/automigrate.go` 显式幂等 DDL 创建）：资源目录按 kind/归属租户 `(resource_kind, status)`、`(owner_tenant_id, status)`；scope/订阅 `(resource_id, status)`、`(tenant_id, status)`；授权 `(tenant_id, status, last_granted_at)`、`(person_id, tenant_id)`、`(resource_id, status)`、`(client_id)`；协议态 `(request_id)` / `(expires_at)` / `(grant_id)`（授权码、access 存根、refresh 族分别建）与 `iam_oauth_grant_request(grant_id)`、`iam_oauth_cimd_client(expires_at)`。

### 4.4 Redis Key 设计

| Key | 类型 | 说明 |
|---|---|---|
| `iam:oidc:sso_session:<sessionID>` | String | SSO 会话数据（personID、AMR），TTL = sessionTTL（默认 24h） |
| `iam:oidc:sso_user_sessions:<personID>` | Set | 某 person 的全部会话 ID 索引 |
| `iam:oidc:slo_reg:<sessionID>` | Set | 会话级反向通道登出登记（client_id、sid、通知地址），TTL 24h |
| `iam:oidc:slo_queue` | List | 反向通道登出任务 FIFO 队列（LPUSH/BRPOP） |
| `iam:oidc:at:meta:<tokenID>` | String | Access Token 签发元数据（introspection/userinfo 用） |
| `iam:oidc:at:revoked:<tokenID>` | String | Access Token 主动撤销标记（登出即失效） |
| `iam:oidc:auth_req:<authRequestID>` | String | OIDC 授权请求票据（协议态）。**不按 issuer 命名空间隔离**：票据 id 本身全局唯一，issuer 记录在票据内容里 |
| `iam:oidc:auth_code:<issuer>:<code>` | String | 授权码 → 授权请求 id。**按 issuer 命名空间隔离**：A issuer 签出的 code 在 B issuer 下无法定位 |
| `iam:oidc:auth_code:spent:<issuer>:<code>` | String | 已消费授权码的防重放标记（同上按 issuer 隔离） |
| `oauthas:authreq:<requestID>` | String | **资源 profile 待同意授权事务**（`authRequestTx` JSON：client/resource/scopes/redirect/state/会话快照），TTL 默认 10 分钟；同意完成或拒绝后删除。属平台 issuer 的资源 profile，与旧 `iam:oidc:auth_req:*` 分开 |
| `oauthas:consent:<consentToken>` | String | **一次性同意令牌**绑定记录（授权事务 id、session/person/tenant、scopes 快照），TTL 默认 5 分钟。GET 同意上下文只读不消费；POST 用 `GETDEL` 原子消费，已用/过期/重放一律拒绝（`invalid_consent_token`） |
| `oauthas:pkce_used:<sha256(clientID)>:<sha256(code_challenge)>` | String | 资源 profile 的 PKCE challenge 防复用占位（`SET NX`，TTL 到授权码过期，默认 10 分钟）；同一客户端复用同一 challenge 即拒，Redis 不可用时 fail-closed |
| `iam:connector:state:` | String | Connector 外部 IdP 授权 state |
| `iam:login_fail:` / `iam:login_lock:` | String / 计数器 | 登录失败次数与锁定时长（`security.login` 配置） |
| `oidc:client_assertion:<credentialID>:<jti>` | String | private_key_jwt 断言 jti 防重放占位：`SET NX EX <ceil(exp-now)，至少1秒>`；Redis 不可用只让 public_key 认证 fail-closed（client_secret 不受影响）；不可配置 maxmemory 淘汰 |

> 授权码与已消费标记的 key 直接拼入 issuer（`authCodeKeyIssuer` / `spentCodeKeyIssuer`），这是「同一 `code` 串在不同 issuer 之间不可兑换」的运行时隔离手段之一；另一半是 client 查询按 `(issuer, code)` 定位（见 §4.3）。授权码兑换时按**本次请求的 issuer**（`pkg/oidcctx`）取 key，因此授权码跨 issuer 天然失效。
>
> **资源 profile 的协议态不在 Redis 存授权码/令牌原文**：`iam_oauth_auth_code` / `iam_oauth_access_token` / `iam_oauth_refresh_token` 三张 DB 表存哈希/签名摘要与 requester 回放 payload（见 §4.3）；Redis 只承载短 TTL 的授权事务、一次性同意令牌与 PKCE 防复用。同意令牌的生命周期与一次性消费是同意入口的 CSRF/重放边界（见 §7.3）。

### 4.5 种子数据与字段权威（single writer per field）

`pkg/seed` 的**唯一写通道是 `Bootstrap`**：它只在「库尚未初始化」时执行一次，由安装页 `POST /install/initialize`（`apps/auth` 的 `/install/*`，见 §3.1）触发，为内置租户 / 根部门 / 两个内置应用（`platform_admin`、`tenant_admin`）/ 两个内置 OAuth 客户端 / **平台 Host 的 console binding** / 菜单 / 角色 / 租户应用开通 / 内置管理员（person + user + 部门关系 + 角色 + **该租户全部订阅应用的准入行**）/ **内置 app-less API 资源（`rpapi`、`iam_exchange`，`app_id=''`）** **一次性**写入初值，并把本次创建明细写进 `Report`（仅用于本次引导的日志核对、不落库；创建动作统一记为 `created`）。**启动期不写任何数据**：`AutoMigrate`（`model.AutoMigrateAll`）只建表，`pkg/seed` 另两个公开函数 `IsInitialized` / `SchemaReady` 只读。初始化在**单个事务**内完成——页面上的三步只是 UI 分步，后端没有分步端点，否则"第一步成功、第二步失败"会留下一个没有管理员的租户且无恢复路径；多副本并发由 Postgres 事务级 advisory lock 串行化（`lockSeed`）。是否已初始化以**平台租户行**为准（`IsInitialized` 查 `model.SeedPlatformTenantCode` = `t_platform`），不依赖任何进程内缓存，因此重启、换副本都不会"忘记"；这也带来**永久自锁**：初始化成功后该端点再调一律 HTTP 409（`InstallationAlreadyInitializedError`），重启也不会解除。

> **一次写入的后果口径**：种子只在库未初始化时按定义创建一次，此后**没有任何种子写入**——因此系统里不存在"每启动一次就把内置行收敛/补齐"的机制，字段收敛、原地改名、退役清理、软删墓碑跳过这类东西都没有存在理由。内置数据的后续调整一律由运维在各控制台完成。代价（有意接受）：既有菜单行的跨版本结构变更不会自动生效，新增内置菜单由运维按 `make print-builtin-menus` 的清单在「菜单管理」页补录。

核心约定是**每个字段只有一个写者**——矩阵声明在 `pkg/model/seed_authority.go`（`SeedFieldAuthorities`），是"该字段归种子还是归运维"的唯一真相源；它承担**声明 + 控制台拒写依据**两个职责（执行体是各 service 的拒写点，不是 `pkg/seed`）。

两条语义（`SeedFieldMode` 只有这两个取值）：

| 语义 | 写者 | 行为 |
|---|---|---|
| `immutable`（不可变，`SeedFieldImmutable`） | 首次引导（仅创建时） | 首次引导创建时写入，此后**必须保持不变**：控制台对这类字段一律拒写。原因不是"运维改完、下次初始化被收回"（引导只跑一次、之后永久自锁，不存在下一次），而是这些字段本身就是身份 / 安全不变式——被改写会让鉴权边界失效（如 `source` 内置标记、平台租户 `status`）或让对应控制台自我锁死（如内置应用 / 客户端 `code`） |
| `create_only`（只播种，`SeedFieldCreateOnly`） | 运维 | 首次引导只在行不存在时写入初值，此后永不回写；控制台可自由修改 |

**`immutable` 的准入判据**：只有"被控制台改写后会导致鉴权被绕过或控制台自我锁死"的字段才准入，共三类——**安全不变式**：`tenant`/`application`/`application_client` 的 `source`（内置标记）、`role.admin_type`、平台租户 `status`（被挂起整栈失联）、`user.source`、**`application.owner_type` 与 `application.owner_tenant_id`**（应用归属：被改写会造成跨租户归属篡夺 / 越权维护他人应用菜单，属鉴权被绕过）；**身份编码**：内置应用 `code`、内置客户端 `code`（= `client_id`）；**客户端类型不变式**：内置客户端的 `token_endpoint_auth_method` 与 `require_pkce`（浏览器客户端不可持密钥：RFC 6749 §10.1 / RFC 10017 §6.3.3.1——改成机密客户端会当场锁死对应控制台，关掉 PKCE 则丢掉公共客户端唯一的补偿控制）。展示 / 结构类字段（应用名与描述、**应用角色模板 `role_template`**、客户端名、角色名/描述/编码、菜单的名/图标/排序/可见性/路径/组件/层级）一律 `create_only` 归运维；矩阵之外的字段视为 `create_only`。**不接受"跨版本自动改名"的需求**：确需改名由运维在控制台改，或按版本级动作发版。判定谓词是 `model.SeedFieldIsImmutable(entity, field)`，实体不可变字段清单用 `model.SeedImmutableFields(entity)`；`immutable` 字段必须在控制台有对应拒写点（见下方"只读字段"）。

> **应用归属（`owner_type` / `owner_tenant_id`）与菜单维护权**：应用归属唯一租户（`owner_type=tenant` 且 `owner_tenant_id` 非空；内置 `platform_admin`/`tenant_admin` 归属平台租户 `t_platform`）。**菜单维护权 = 应用归属**：只有归属租户的系统管理员能维护该应用菜单（`/v1/tenant/applications/{appID}/menus`，非归属报 `100606`）；其他租户订阅使用但菜单只读。平台端菜单接口只读。这两个字段首次引导创建时写入（控制台建第三方应用固定 `owner_type=tenant`）、此后 immutable；控制台 `ApplicationUpdateReq` 不含这两字段（结构上不可改），改归属 = 删旧建新。

**认行靠不可见的种子身份键，不靠业务编码**：`iam_menu` 与 `iam_application` 各有一个控制台**不可见不可写**的内部列 `seed_key`（创建时写入、此后不变），首次引导按它定位既有行（只按 `seed_key`，不做 `code` 兜底——保留兜底反而会让运维自建的同 code 行被误认领），因此菜单的 `code` 与归属应用、自建应用 / 客户端的 `code` 都可以自由修改而不触发"重复建行"。`seed_key` **只存在于这两张表**；内置 OAuth 客户端按 `code`（= `client_id`）认行，平台 console binding 按 `(host, kind)` 认行。

**平台 console binding 与内置客户端的播种规则**（与平台租户 / 内置应用同批写入）：

| 对象 | 认行键 | 写入内容 | 已存在时 |
|---|---|---|---|
| 平台 console binding | `(host, kind=platform)`，未删除行 | `host = url.Parse(oidc.issuer).Host`（**含端口**，如 `localhost:8100`）、`tenant_id` = 平台种子租户 id、`issuer = oidc.issuer`、`client_id = audience = platform_admin_web`、`redirect_uri` = 平台控制台首个回调、`status=enable` | 跳过，不回写任何字段 |
| 内置客户端 `platform_admin_web` | `code` | app = 内置 `platform_admin` 应用、`issuer = oidc.issuer`、`token_endpoint_auth_method=none`、`require_pkce=enable`、`grant_types=[authorization_code, refresh_token]`、`source=builtin`、`status=enable`，回调/登出地址取 `oidc.consoles.platformAdminWeb` | 跳过，不回写任何字段（名称/回调/TTL 归运维） |
| 内置客户端 `tenant_admin_web` | `code` | app = 内置 `tenant_admin` 应用，其余与 `platform_admin_web` 相同，地址取 `oidc.consoles.tenantAdminWeb` | 同上 |

**D 租户的 binding 与客户端不播种**：不存在 `kind=tenant` 的种子行。D 租户的 binding 由建租时在同一事务写入 `draft` 骨架（`host` = primary 域名，issuer/client/audience/redirect 全空），随后 primary activate 回填 issuer 与 D 控制台 client，`enable` 是独立动作（见 §5.9）；D 控制台 client（`code=tenant_console`）也在 primary activate 同事务创建。

**只读字段**（矩阵登记为 `immutable`，service 侧另有对应的拒写点）：

- **内置应用的 `code`**：各控制台的菜单入口按它定位（platformadmin 的 `MyTree` 按 `platform_admin` 查应用，tenantadmin 的 `loadConsoleApps` 只保留 `tenant_admin`），改名会当场锁死对应控制台且界面无法自救；控制台改名报 `100749`（`ApplicationBuiltInCodeImmutableError`）；
- **内置客户端的 `code`**（= `client_id`：`platform_admin_web` / `tenant_admin_web`）：同时是网关 aud 白名单、back-channel logout 的客户端识别与前端 `VITE_OIDC_CLIENT_ID` 默认值的取值来源。两者定义在 `pkg/model`（`SeedBuiltinClientPlatformAdminWeb` / `SeedBuiltinClientTenantAdminWeb`），更换属版本级动作；控制台改名报 `100823`（`ApplicationClientBuiltInCodeImmutableError`）；
- **内置客户端的 `token_endpoint_auth_method` / `require_pkce`**（浏览器公共客户端的安全不变式）：两个内置控制台是纯浏览器 SPA，**必须**保持 `token_endpoint_auth_method=none` + `require_pkce=enable`——RFC 6749 §10.1 禁止为 user-agent 类客户端签发/要求客户端凭据，RFC 10017 §6.3.3.1 要求浏览器客户端登记为 public 且授权服务器不得对其要求客户端认证。改成 `client_secret_basic`/`post` 会当场锁死该控制台（前端只传 `client_id`、不持密钥，而 token 端点要求认证 → 登录与静默续期全部 `invalid_client`，修复入口又在被锁死的控制台内部）；关掉强制 PKCE 则丢掉公共客户端唯一的补偿控制。控制台改写报 `100825`（`ApplicationClientBuiltInAuthMethodImmutableError`）；**公共客户端一律不得签发密钥**（`CreateSecret` 按机密客户端白名单 fail-closed，报 `100826`）。判据全文见 [sso-oidc-concepts.md](sso-oidc-concepts.md) §3.6；
- **角色的 `code`**（`role.code`，跨系统授权契约值）：**租户侧在结构上没有写入入口**——`dtotenant.RoleCreateReq`/`RoleUpdateReq` 不含该字段，service 创建自建角色时恒写空串、更新只改名称/描述。取值只能由产品锚点（首次引导写入）与应用角色模板（`application.role_template`）产生，见 §5.4。

**菜单的"行"归运维**：控制台可新增根菜单 / 子菜单，也可删除任意菜单（含内置菜单）。删除是**软删除**，软删行仍带 `seed_key`，等于"该菜单已被人为下线"；但首次引导**只在库未初始化时**按 `seed_key` 认行创建，之后永久自锁，因此**不要假设内置菜单行一定存在**，也不要指望从控制台删除后种子会把它建回来。版本级下线只删 `builtinMenuDefs` 中的定义即可；反之，新增内置菜单也不会自动下发，须由运维按 `make print-builtin-menus` 的清单在控制台补录。

> **菜单维护入口在租户控制台**：菜单写能力归**归属租户**（`/v1/tenant/applications/{appID}/menus`，见 `api-reference.md`），平台端菜单接口只读。内置应用（`platform_admin`/`tenant_admin`）归属平台租户 `t_platform`，平台管理员维护其菜单时，以「平台租户管理员」身份**登录租户控制台**（`/menu` 页，内置菜单 `tenant-menu`）操作；平台控制台不提供菜单写页面（只提供「前往租户控制台维护菜单」跳转）。

---

## 5. 核心业务流程

### 5.1 自助开通租户（通道 A：`registerPerson` → `createTenant`）与凭邀请加入租户（通道 B）

注册没有独立的业务端点，全部收口在 OIDC 流程内（login-web 直接调用 `/oidc/*`）。两条通道相互独立，**owner 只由通道 A 或平台建租户产生**，通道 B 加入者永远是普通成员。通道 A 建的是 `isolation_mode=shared` 的普通租户；专属域名（D）租户只能由平台建租户产生（见 §5.9）。

**通道 A：自助注册自然人 + 自助开通租户（`POST /oidc/registerPerson` → `POST /oidc/createTenant`）**

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant LW as login-web（:4000）
    participant A as auth 应用
    participant DB as PostgreSQL

    U->>LW: 填写注册信息（应用策略允许时才展示入口）
    LW->>A: POST /oidc/login-config<br/>（查询该应用是否允许自助注册/建租户）
    A-->>LW: 允许注册 / 允许建租户
    LW->>A: POST /oidc/registerPerson<br/>（用户名/邮箱/手机号、密码、姓名）
    A->>A: 校验密码强度 + 标识唯一（person find-or-create）
    A->>DB: person（bcrypt 密码哈希）
    A-->>LW: { personID }
    LW->>A: POST /oidc/createTenant（租户名）
    A->>A: 校验应用策略 allow_person_create_tenant
    A->>DB: 事务创建 tenant（code 自动生成）+ 根部门 + 内置管理员 user
    A-->>LW: { tenantID, personID }
    LW->>A: POST /oidc/login/selectTenant<br/>（建立 SSO 会话并完成授权）
```

**要点**：

- **门禁是应用级策略，不是全局开关**：是否允许自助注册 / 自助建租户由 `application.allow_person_create_tenant` 与登录页前置查询 `/oidc/login-config` 的返回共同决定；不存在全局的自助注册开关。
- **解析实现与通道 B 共用一份**：`client_id` → 应用 → 读开关统一走 `pkg/core/application`（`GetByClientID` / `AllowsPersonCreateTenant`），禁止各通道各写一套；字段为 NULL（未配置）与解析不出应用都视为不允许（fail-closed）。
- **注册与建租户拆成两步**：`registerPerson` 只做 person 的 find-or-create（复用既有自然人时不覆盖口令、也不置强制改密）；`createTenant` 才落租户、根部门与内置管理员。
- **SSO 会话不在注册时建立**：会话在 `POST /oidc/login/selectTenant` 完成授权时创建，因此注册后仍需走一次登录收尾。
- 通道 A 的注册人自任该新租户的**拥有者**（`owner_type=owner`，`source=builtin`），对标 zitadel `register/org`；**平台建租户同样置 `owner_type=owner` + `source=builtin`**（见 §5.8）。

**通道 B：凭邀请加入已有租户（`POST /v1/auth/joinTenant`）**

```mermaid
sequenceDiagram
    autonumber
    actor U as 已登录用户
    participant A as auth 应用
    participant AT as tenantadmin 应用
    participant DB as PostgreSQL

    AT->>DB: owner/管理员生成邀请<br/>（POST /v1/tenant/invites）
    U->>A: POST /v1/auth/joinTenant<br/>（inviteCode）
    A->>A: 校验应用策略 allow_join_by_invite<br/>（按 token 的 client_id 解析应用）
    A->>A: 校验邀请（有效、未过期、未使用）→ 解析租户
    A->>DB: 查重 user（person_id + tenant_id）
    A->>DB: 事务创建 user（owner_type=normal）+ 标记邀请已用
    A-->>U: { userID }
```

**准入口径**：两条通道（`createTenant` 与 `joinTenant`）都**不自动分配应用准入**——准入是"逐个授权、默认拒绝"，新成员落地后由租户管理员在控制台分配（或在其被授予角色时由角色授予自动补齐准入）；唯一的例外是**内置管理员**：建租户时按该租户全部订阅应用写入 `source=provision` 的准入行，避免管理员开门禁后连自己的控制台都进不去（见 §5.8）。

**要点**：落哪个租户由**邀请码**决定（租户侧授权）；`joinTenant` **禁止裸 `tenantID` 直入**——这是软隔离多租户模型下的必要门禁（对标 keycloak 落当前 realm / zitadel org scope）。加入者永远是普通成员：`owner_type=owner` 只在**自助开通租户或平台建租户**时产生，平台端没有 owner 指派接口，该字段仅用于展示、不参与鉴权。

通道 B 有**两道门禁**，按序判定（见 `apps/auth/service/svcauth/auth.go` 的 `JoinTenant`）：

1. **应用级策略** `application.allow_join_by_invite`：与通道 A 的 `allow_person_create_tenant` 完全对称——按调用方 access token 的 `client_id` 解析出应用，再读该应用的开关（`pkg/core/application.GetByClientID` + `AllowsJoinByInvite`，两条通道共用同一份实现）。
   - **fail-closed**：解析不出应用（`client_id` 为空、客户端或应用不存在）一律拒绝；字段为 NULL（未配置）同样视为不允许。（服务账号机器令牌走不到本门禁：`/v1/auth/*` 除 `external/exchange` 外由 `RejectMachineTokenUnless` 在中途拒绝（403））
   - 该检查**先于邀请解析**：功能关闭时不消费邀请，也不向外暴露"邀请码是否存在"。
   - 拒绝返回 `AuthJoinNotAllowedError`(110013)；解析过程本身出错返回 `AuthJoinPolicyCheckError`(110015)。
   - 开关在 platform-admin-web 的「应用」新建/编辑表单中配置（个人自助创建租户 / 允许邀请加入租户两个开关）。
2. **邀请本身**：存在、`status=pending`、未过期（`expires_at` 为空表示永久）。

### 5.2 密码登录（OIDC 授权码流程中的认证环节）

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant LW as login-web（:4000）
    participant A as auth（OP）
    participant DB as PostgreSQL
    participant RD as Redis
    participant RP as 业务应用（RP）

    U->>LW: 提交用户名/密码（POST /oidc/login，带 authRequestID）
    LW->>A: 转发凭证
    A->>A: 登录方式门禁：identifier 判型（只返回 identifierType）<br/>+ password → 组合方式（<identifier>_password）<br/>生效集合 = 应用级 ∩ D 租户级
    Note over A: 未开放 → 110019（不建会话/不发授权码/写失败审计）
    A->>DB: 按标识解析 person<br/>（用户名/邮箱/手机号）
    A->>RD: 登录风控检查<br/>（失败次数/锁定时长，maxFailures=5/window=300s/lock=900s）
    alt 锁定 / 挂起 / 密码未设置 / 密码错误
        A->>DB: 写审计（failure）+ 登录失败计数
        A-->>U: 对应错误码
    else 校验通过
        A->>DB: 写登录日志 + 更新<br/>last_sign_in_at + 写审计（success）
        A->>RD: 创建 SSO 会话<br/>（iam:oidc:sso_session:*）+ person 索引
        A->>DB: 落 session 审计记录
        alt 多租户用户
            A-->>LW: requiresTenantSelection=true<br/>+ 租户列表
            U->>LW: 选择租户<br/>（POST /oidc/login/selectTenant）
            A->>A: 完成授权请求<br/>（subject=person:123, amr, tenantID）
        else 单租户
            A->>A: 自动选租户，完成授权请求
        end
        A-->>LW: continueURL（/oidc/authorize/callback）
        LW->>A: 携带 iam_sso_session Cookie 回调
        A-->>RP: 302 redirect_uri?code=授权码
    end
```

**登录方式门禁（应用级 ∩ D 租户级）**：`POST /oidc/login` 在**密码校验之前**先判定本次登录的完整**登录方式**并检查其是否在生效集合内。登录方式是**「登录标识类型 × 凭证方式」的组合**（`model.LoginMethod`，形如 `<identifier>_<credential>`），而不是单一的标识类型——同一标识类型可对应多种凭证方式（如 `email_password` 与 `email_otp` 是两种彼此独立的登录方式）。**本期只实现密码组合**：`username_password`（用户名 + 密码）、`email_password`（邮箱 + 密码）、`phone_password`（手机号 + 密码），枚举常量 `model.LoginMethodUsernamePassword` / `LoginMethodEmailPassword` / `LoginMethodPhonePassword`；不涉及 connector 或用户个人设置。

- **标识判型只返回 `identifierType`**：`pkg/core/loginmethod.ClassifyIdentifier` 按 identifier 格式判定登录标识类型（`model.LoginIdentifierType`：含 `@` → `email`；长度 ≥ 11 且以 `1` 开头 → `phone`；其余非空 → `username`；空串返回 `""`，由登录链路按原有必填校验处理）。它**只回答标识类型**，不决定凭证方式；`/oidc/login` 与 `resolvePersonLogin` 共用该判型，保证「被门禁判定的类型」与「实际查库字段」不漂移。
- **组合方式求值**：`/oidc/login` 本次请求的凭证方式恒为 `password`（`model.LoginCredentialPassword`），经 `model.LoginMethodFor(identifierType, password)` 得到组合方式（`username_password` / `email_password` / `phone_password`）；`LoginMethodFor` 对未实现的凭证方式/非法标识返回 `ok=false`（fail-closed，本期仅密码组合）。门禁按组合方式判断是否在生效集合内；后续验证码端点同样经 `LoginMethodFor(identifierType, otp)` 求 `email_otp` / `phone_otp`，不共用密码开关。
- **两层取交集**：`loginmethod.Resolve(ctx, db, requestIssuer, clientID)`（auth 侧经 `ResolveWithApplicationResolver` 注入应用解析器）计算生效集合 = 全部已支持登录方式（`model.AllLoginMethods()`，固定顺序 `username_password` → `email_password` → `phone_password`）∩ **应用级**（按请求 issuer + `client_id` 解析 `iam_application`，读取 `AllowedLoginMethods()`；CIMD URL 客户端经绑定策略解析到绑定应用，不因没有 `application_client.code` 行而绕过应用级限制）∩ **D 租户级**（请求 issuer 命中 `isolation_mode=dedicated` 的 `iam_tenant` 时读取其 `AllowedLoginMethods()`；中央/共享 issuer 没有租户层）。两层都是限制层，任何一层都不能扩大另一层允许的范围；**交集为空**时该应用/域名不允许任何登录方式。未解析到应用或租户属于可预期边界（不报错、该层不施加限制，保持无绑定场景既有行为）；仅 DB 等系统错误按 fail-closed 上抛。
- **存储与默认值**：`iam_application` 与 `iam_tenant` 各新增 `allow_username_password_login` / `allow_email_password_login` / `allow_phone_password_login` 三列（`varchar(16)` 具名枚举 `enable`/`disable`，默认 `enable`；空值/历史行按启用处理，显式 `disable` 或无法识别的非法存储值按关闭 fail-closed）。应用侧枚举为 `AppUsernamePasswordLoginPolicy` / `AppEmailPasswordLoginPolicy` / `AppPhonePasswordLoginPolicy`，租户侧为 `TenantUsernamePasswordLoginPolicy` / `TenantEmailPasswordLoginPolicy` / `TenantPhonePasswordLoginPolicy`。三个列按 `AllowedLoginMethods()` 归一为 `model.LoginMethodList`（按组合方式固定顺序、去重），写路径经 `SetLoginMethods` 把集合回写为三个显式 `enable`/`disable` 值。`iam_tenant` 三列仅 dedicated（D）租户生效，配置随租户保留，**随主域切换/别名保持一致**（配置挂在 `iam_tenant`，按请求 issuer 反查租户读取，不随 `iam_domain` 行变化）。
- **拒绝语义**：不在生效集合内返回业务错误码 `AuthLoginMethodNotAllowedError`(110019)，文案「当前登录方式未开放，请更换登录方式或联系管理员」（HTTP 200 + 标准信封）；**不建 SSO 会话、不签发授权码、不落登录成功审计**，写一条登录失败审计（`action=login`、`result=failure`、`target_type=person`、`detail` 含 `method:<组合方式>, reason:login method not allowed`，如 `method:username_password, reason:login method not allowed`）。策略求值遇到 DB 等系统错误返回 `OIDCServerError` 并记日志。
- **作用边界**：门禁只作用于账密登录入口 `/oidc/login`（凭证校验前）；已建立的 SSO 会话静默续登（`/oidc/sso-login`）、connector 回调、`/oidc/registerPerson` / `/oidc/createTenant` 不受此开关限制，注册/建租户也不按登录方式裁剪字段；不做用户个人设置，不改动已登录会话。
- **登录页前置查询**：`POST /oidc/login-config` 响应新增 `loginMethods`（生效交集，元素为组合方式键，固定顺序 `username_password` → `email_password` → `phone_password`；空数组 = 当前不允许任何登录方式），原有 `allowPersonCreateTenant` / `appName` / `appLogoURL` / `appHomepageURL` 保留。`/oidc/login-config` 与 `/oidc/login` 共用 `loginmethod.Resolve`；策略求值失败 fail-closed（返回 `OIDCServerError`，不把未解析当成「全部允许」下发登录页）。
- **未来 OTP 扩展路径**：验证码登录（`email_otp` / `phone_otp`）**尚未实现**——`model.IsValidLoginMethod` / `NormalizeLoginMethods` 只接纳三种密码组合，配置写入口（平台应用、D 租户）收到 `email_otp` / `phone_otp` 或旧标识类型值 `username`/`email`/`phone` 一律拒绝（`100767` / `100213`）；`LoginMethodFor` 对 `otp` 凭证返回 `ok=false`。落地时须：① 在 `model` 增加 `LoginCredentialOTP`、`LoginMethodEmailOTP = "email_otp"` / `LoginMethodPhoneOTP = "phone_otp"`，并扩展 `LoginMethodFor` / `IsValidLoginMethod` / `AllLoginMethods` 与三个 policy 枚举；② 在 `iam_application` 与 `iam_tenant` 各自**新增独立开关列**（如 `allow_email_otp_login` / `allow_phone_otp_login`，默认 `disable`），**不复用密码开关列**——避免「允许邮箱密码」隐式放行「邮箱验证码」；③ 新增独立的验证码登录端点/流程，以 `LoginMethodFor(identifierType, otp)` 走同一 `loginmethod.Resolve` 交集门禁，并在登录页按凭证方式分组渲染。示例：应用关闭 `email_password` 但开启 `email_otp` 时，邮箱 + 密码仍被拒、邮箱 + 验证码可独立放行。
- **票据 issuer 绑定**：`AuthRequestByID` 按 id 全局读取、不校验 issuer，故 `/oidc/login` 与 `/oidc/login-config` 在求策略前先校验授权票据固化的 `AuthRequest.Issuer` 必须等于本次请求可信 issuer（`oidcctx` Host issuer 优先，单 issuer 回落静态 issuer）；不匹配按无效票据返回 `OIDCSessionNotFound`，不进入密码认证也不下发登录策略，防止把 A Host/issuer 的票据提交到 B Host 导致按错误 issuer 求值而回落全部允许。生产票据由 OP 创建时固化非空 issuer；仅历史/测试夹具的 issuer 为空票据保持兼容（不施加绑定）。
- **请求 issuer**：自定义处理器（`/oidc/login`、`/oidc/login-config`）不经 OP 的 `IssuerInterceptor`，优先取 `pkg/oidcctx`（由入口 Host 解析写入）的请求 issuer，未命中再回落 OP 请求上下文，保持单 issuer / 单元测试旧行为。
- **管理面**：平台应用 create/update/list/detail 增加 `loginMethods`（元素为组合方式 `username_password` / `email_password` / `phone_password`；创建缺省 = 全部允许；更新缺省不修改；`[]` = 全部关闭；非法值报 `100767`，文案「登录方式配置不合法（当前仅支持 username_password/email_password/phone_password）」）；平台租户 create/update/list/detail 增加 `loginMethods`（同样为组合方式取值；仅 D 租户可写，shared 传非空值报 `100213`；创建缺省 = 全部允许；更新缺省不修改；`[]` = 全部关闭；非法值报 `100213`，文案「登录方式配置不合法（仅专属域名租户可配置，且当前仅支持 username_password/email_password/phone_password）」）。平台控制台应用表单与 D 租户表单展示该配置；D 租户编辑时回传只读原 `status` 以通过既有 D 守卫（不改变状态），使 `provisioning`/`suspended` 的 D 租户也可保存登录方式。登录页按 `login-config.loginMethods` 的组合方式动态展示允许的登录方式（并据此推导标识类型），空集合禁用登录并提示；`/oidc/login-config` 求值失败时登录页同样 fail-closed（提示加载失败并禁用登录，不回落为全部允许）。

**登录发生在哪个 issuer**：登录页与 `/oidc/*` 必须与协议端点同源。gateway 常开 Host 解析时，`/oidc/login`、`selectTenant`、`authorize`、`token` 全部在**本次请求 Host 对应的 issuer** 下进行（D Host 即该租户的 issuer）；独立进程恒为静态 issuer。SSO 会话 cookie 是 host-only，因此在某个自定义域登录不会让另一个自定义域免登录。

**租户状态门禁**：登录期只有 `IsActive()`（`status=active`）的租户会出现在租户选择列表、也才能成为默认租户（`provisioning` / `suspended` 一律跳过）；全部租户都不可用时返回 `TenantSuspendedError`。令牌签发期另有一道 `tenantTokenGate`（见 §5.4），因此租户在登录与签发之间被挂起也不会漏发令牌。

**应用准入校验（登录期早拒；开关 `oidc.enforceAppAccess`）**：开关打开时，`POST /oidc/login`（`CompleteLogin`）与多租户用户的 `POST /oidc/login/selectTenant`（`SelectTenant`）在**完成授权请求之前**先按「`client_id` → 应用 → 判定式」校验该成员对本次客户端所属应用的准入（`svcoidc.canUseClientApp` → `application.CheckUsable`）：不满足即返回 `AuthAppAccessDeniedError`(110016)，**不建 SSO 会话、不发授权码、不落登录成功审计**，而是落一条**登录失败审计**（`action=login`、`result=failure`、`target_type=person`、`detail` 带 `reason:no app access` 与 `clientID`）——这条审计是「准入拒绝次数」的唯一查询来源（按 `action`+`result`+`detail` 聚合），也把拒绝挡在流程最早的对外可解释位置。多租户用户的**租户选项同样先按准入过滤**（`filterTenantsByClientApp`）：用户只看到"选了就能进"的租户，而不是选完才被告知无权。解析不出应用（`client_id` 为空 / 客户端不存在 / 客户端未绑定应用）按 **fail-closed** 拒绝。开关**默认 false**：关闭时 `user_application` 照常写入但读取点不生效；打开后登录期与签发期两层同时生效，回滚只需改回 false。

**首次登录强制改密**：登录校验通过后若命中 `person.password_status = must_change`（临时口令，或口令刚被管理员重置），auth **不建立 SSO 会话、也不签发授权码**，而是返回需改密状态；login-web 随即引导调用 `POST /oidc/login/changePassword`（改密后必须重新登录）。已登录用户的自助改密走 `POST /v1/auth/me/changePassword`。

### 5.3 免密续登（SSO）

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant RP as 业务应用
    participant OP as auth（OP）
    participant RD as Redis

    U->>RP: 访问应用（未登录）
    RP->>OP: GET /oidc/authorize<br/>（携带 iam_sso_session Cookie，prompt=none 语义）
    OP->>RD: 校验 SSO 会话<br/>（ValidateSession → personID）
    alt 会话有效
        OP->>OP: 完成授权请求（还原 amr），签发授权码
        OP-->>RP: 302 redirect_uri?code=...
        RP->>OP: POST /oidc/oauth/token
        OP-->>RP: id_token + access_token + refresh_token
        RP-->>U: 直接进入应用（免密）
    else 会话无效/过期
        OP-->>RP: 302 登录页（login-web?authRequestID=...）
        U->>OP: 重新凭证登录（回到 5.2）
    end
```

**应用准入与静默登录的租户选择**：开关打开时，免密续登不再固定取「第一个租户」，而是取**本客户端所属应用下有准入的第一个租户**（`CompleteLoginBySession`，`authRequest.tenant_id` 提示值只在有准入的集合内生效）。若一个可用租户都没有，返回专用哨兵 `ErrSilentLoginNoAppAccess`，由 `SSOLogin` 直接渲染 403 无权限页——**刻意不复用**"重新认证"那条路径（清 cookie 跳登录页）：重新登录仍是同一结论，跳回去会形成登录死循环。静默续登同样按**本次请求 Host 的 issuer** 完成（会话校验、授权码签发与 client 查询都在该 issuer 下），D Host 的 cookie 与平台 Host 的 cookie 互不可见。

### 5.4 令牌签发与校验（RP 侧）

```mermaid
sequenceDiagram
    autonumber
    participant RP as 业务应用前端
    participant OP as auth（OP）
    participant API as 业务后端 API（RP 资源服务器）
    participant RD as Redis

    RP->>OP: POST /oidc/oauth/token<br/>（code + PKCE verifier）
    OP->>OP: 校验授权码、PKCE、client 认证
    OP->>OP: 签发 id_token（RS256）+ access_token（RS256，<br/>含 tenant_id/user_id/client_id）
    OP->>RD: 写入 access token 元数据（iam:oidc:at:meta:*）
    OP-->>RP: 令牌
    RP->>API: GET /v1/...（Authorization: Bearer access_token）
    API->>API: OIDC 鉴权中间件：验签（RS256）→<br/>校验 iss/aud → 解析 personID/tenantID
    API->>RD: （可选）SSO 会话活性校验<br/>HasActiveSession（登出即失效）
    alt 服务账号机器令牌（token_profile=resource_client_credentials，grant_type=client_credentials）
        API->>API: 跳过 SSO 会话活性校验（Identity.IsMachine，由已验证 profile 推导）
    end
    API-->>RP: 业务数据
```

> **多 issuer 下签发什么**：`iss` 恒为**本次请求的 issuer**（D Host 即该租户 issuer，平台/中央 Host 即配置的静态 issuer）。client 按 `(issuer, code)` 定位；授权码与已消费标记按 issuer 命名空间存取（同为 `issuer` 下的 code 才能兑换）；refresh token 按 `(issuer, token)` 定位且轮换保持 issuer；会话审计写 `(issuer, session_id)`。因此同一个 `client_id` 字符串可以在平台 issuer 与某 D 租户 issuer 下各自存在互不影响的 client 行，令牌也只能在其 issuer 的验签配置下通过校验。
>
> **令牌 profile 分流（MCP 资源委托）**：平台 issuer 的 `/oidc/oauth/token` 在验证前按凭证定位 profile——`grant_type=client_credentials` 固定交旧服务账号处理器；其它 grant 按 `code`/`refresh_token` 命中资源 profile 状态表（或已删除 access token 的未验签 `token_profile` 路由判别）→ `oauthas` 适配器，未命中 → 旧 OIDC provider；命中后失败也不回退另一个引擎。资源 profile 的 access token 走 RFC 9068 JWT profile（`typ=at+jwt`、`alg=RS256`、`kid` 复用既有 OIDC active key）、`aud` 恰为唯一资源、带 `token_profile=resource_delegated`、`tenant_id`/`user_id`/`person_id`/`client_id`/`scope`（含 `offline_access` 时）；旧 OIDC 登录令牌不写 `token_profile`（缺省按 legacy）；服务账号 `client_credentials` 令牌自 T7 起统一 `token_profile=resource_client_credentials`（`typ=at+jwt`、`sub=sa:<id>`、无 `token_usage`）。校验侧默认 legacy；MCP 资源显式接受 profile 集合（`resource_delegated` / `resource_client_credentials`）的边界见 §7.3 与 [sdk/README.md](../../sdk/README.md)。完整流程与路由规则见 §5.11。
>
> **签发前门禁**：`tenantTokenGate` 读租户行，`!IsActive()`（即非 `active`）一律拒绝签发/轮换（授权码流报 `access_denied`、刷新流报 `invalid_grant`），且发生在令牌落库/下发之前，不存在"先发出去再撤销"的窗口。
>
> **ID token 声明与 `groups`（跨系统授权契约）**：`IDTokenUserinfoClaimsAssertion()` 必须为 `true`
> （`apps/auth/core/oidcop/client.go`）——zitadel 在 `false` 时会把 `profile`/`email`/`phone`
> 从 ID token 的 scope 里裁掉（`removeUserinfoScopes`），ID token 只剩 `sub`；
> 而只读 ID token 的 RP（对象存储控制台这类）需要 `groups` 与 `preferred_username`。
> `groups` = **本次签发租户内、且属于本次请求客户端所属应用的角色编码**（`model.RoleCode`），在
> `OIDCStorage.SetUserinfoFromRequest` 注入：授权码流取授权票据的租户与 client、刷新流取 refresh token
> 的租户与 client，userinfo 端点则按 access token 元数据的租户与 client 产出；仅随 `profile` scope
> 授权，未请求 `profile` 不产出。**应用作用域（`application_client.app_id`）是声明的命名空间边界**：
> 下游只可能认自己那个应用的角色编码，若把租户内所有应用的编码一起下发，任何应用里的角色都会进入
> 每个下游的策略命名空间（在无关应用里造一个同码角色即可命中下游策略），下游无从分辨来源。
> 客户端未知（记录不存在）或角色读取失败按 **fail-closed** 返回错误拒绝该次签发——宁可登录失败，
> 也不签发作用域不明或缺 `groups` 的令牌让下游把用户当「无策略」静默降权；客户端为空或未绑定应用时
> 视为「无命名空间」而不产出声明（与「租户未定不猜租户」同构）。
>
> **签发期兜底门禁（`oidc.enforceAppAccess` 打开时）**：`personPrivateClaims` 在既有的 `tenantTokenGate`
> 之后追加 `appAccessTokenGate`——授权码流被拒报 `access_denied`、刷新流报 `invalid_grant`，两者都发生在
> 令牌落库/下发之前，因此**不存在"先发出去再撤销"的窗口**。它是登录期早拒的**兜底**而非重复：早拒依赖
> 交互式登录路径，而刷新流、以及准入在签发前一刻被管理员撤销的并发场景只能靠这一层拦住。判定复用同一份
> `pkg/core/application.CheckUsable` 与同一个「客户端 → 应用」解析（`resolveClientAppID`，显式跨租户作用域：
> 该查询发生在租户作用域之外，按 `(issuer, code)` 跨租户反查客户端行）；`client_id` 为空、客户端不存在、客户端未绑定
> 应用一律拒绝并记日志（含 `client_id`/`tenant_id`/`user_id`/`app_id`，供运维定位）。
> **服务账号机器令牌不走 `oidc.enforceAppAccess` 这道人类登录期门禁**：它没有 person 身份；app-bound 资源的准入在**签发时**由 `application.CheckUsable` 强制校验，app-less 资源只做 scope 授权（见 §5.6）。`oidc.enforceAppAccess` 开关不控制服务账号的 resource→app 校验。
>
> **契约值只由应用方定义（这是「前缀隔离不了同码」的根本解）**：下游按「`claim_prefix` + 编码」逐字拼
> 策略名，前缀只隔离命名空间、隔离不了同码——而且策略在下游是**全局命名实体**（一条策略全租户共用，
> 下游没有「角色 ↔ 策略」的映射表可回查），所以「哪个编码会在下游存在一条策略」**只能由应用方说了算**。
> 据此 `role.code` 只有两个来源，租户侧没有任何写入入口（请求 DTO 里没有该字段，service 恒写空串）：
> ①**产品锚点**（`model.productAnchorRoleCodes`：`platform_admin`/`tenant_admin`）写死在制品代码里，
> 语义是「平台自己的策略命名空间」；
> ②**应用角色模板**（`application.role_template` = `[{code,name}]`）：平台侧维护该应用对外的契约角色
> 清单，开通应用时物化到租户（`source=builtin && admin_type=normal`，见 §5.8 建租户流程），租户侧对这些
> 角色整体只读（连改名也拒——名称同样由应用方定义），成员授权仍归租户。
> 租户自建角色（`source=custom`）的 `code` 恒为空串，因此**不可能**撞上模板编码或产品锚点，也就无需保留字护栏。
> 模板是**单一事实源**：更新模板时对每个已开通租户做差量同步——新增物化、改名回写、**移除即从各租户
> 撤下该角色并级联删除其 `user_role`/`role_menu`**（撤权是模板收敛的必然结果，故平台控制台必须二次
> 确认，见 api-reference 的应用更新接口）；若某租户存在同码的**自建**角色，同步只告警跳过、不接管
> （防御性：接管等于悄悄改掉租户自己的角色）。

### 5.5 登出与全局登出（SLO）

登出有三个入口，收敛范围各不相同：`POST /v1/auth/logout` 是**自然人级**，`POST /v1/auth/logoutAll` 在平台/中央 Host 上与它等价、在 D Host 上只返回"不支持"，`/oidc/end_session` 是交给 OIDC provider 的协议化登出（按请求 issuer 收敛）。

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant APPA as 应用 A
    participant A as auth（OP）
    participant DB as PostgreSQL
    participant RD as Redis
    participant W as logoutWorker
    participant APPB as 应用 B（第三方 RP）
    participant API as 业务 API（RP 资源服务器）

    U->>APPA: 点击"退出登录"
    APPA->>A: POST /v1/auth/logout（或 /oidc/end_session）
    alt /v1/auth/logout（自然人级）
        A->>A: 解析 personID，声明跨全部租户作用域
        A->>RD: 先入队 back-channel 通知（slo_queue，依赖 sso_user_sessions 索引）
        A->>DB: 吊销该 person 跨全部 issuer/租户的 refresh_token
        A->>RD: 撤销该 person 全部 SSO 会话
        A->>A: 清除 iam_sso_session Cookie
    else /oidc/end_session（协议化登出）
        A->>A: 清 iam_sso_session Cookie，交 provider 协议处理器
        A->>A: 按请求 issuer 收敛：只撤该 issuer 的 SSO 会话与 refresh
    end
    W->>W: 消费队列签发 logout_token（RS256，15min 有效，iss=静态 oidc.issuer）
    W->>APPB: POST {back_channel_logout_uri}（logout_token）
    APPB->>APPB: 校验并按 sid 作废本地会话
    alt 应用 A 继续访问其它 API
        API->>RD: HasActiveSession=false → 401（请求粒度即时失效）
    end
```

| 入口 | 收敛范围 | 说明 |
|---|---|---|
| `POST /v1/auth/logout` | 该 person 的**全部 issuer / 租户** | 撤跨全部 issuer 的 refresh + SSO 会话并入队 back-channel；D Host 上同样可用，不做 issuer 限制 |
| `POST /v1/auth/logoutAll` | 平台/中央 Host：同 logout | **跨 issuer 全局登出在 D Host 上不提供**：当请求 issuer 非空且 ≠ 配置的中央 `oidc.issuer` 时返回业务码 **110017**（HTTP 200 + 信封 code，不是 HTTP 410/403）；平台/中央 Host 上等价于 logout |
| `ANY /oidc/end_session` | 按请求 issuer | 先清 SSO cookie，再交 provider；会话撤销按请求 issuer 收敛（issuer 非空只撤该 issuer 的 refresh 与 SSO 会话，issuer 为空则退化为自然人级） |

- **back-channel logout 的接收端固定两条**：`POST /oidc/bc-logout/platform` 与 `POST /oidc/bc-logout/tenant`，按**内置 client**（`platform_admin_web` / `tenant_admin_web`）区分而不是按 issuer 分发；两处校验的期望 issuer 恒为配置的静态 `oidc.issuer`。
- **发送端的 `iss` 也是静态值**：logout worker 构造时取进程的静态 issuer，用它签发 logout_token 的 `iss`；队列任务里的 issuer 字段只作记录，不改变签发结果。
- **D 租户的 offboard 以 `(tenant, issuer)` 收敛**：走 `RevokeMemberSessionsByIssuer(tenant, issuer)`——先入队 back-channel，再按 issuer 撤 refresh，再按 issuer 撤 SSO 会话；不做 person 级全撤、不波及其他 issuer（见 §5.9）。共享租户被通用 PUT 挂起时走 `RevokeMemberSessions`，按成员自然人撤销其全部会话凭证。

### 5.6 服务账号机器凭证（client_credentials）与统一授权

服务账号（`iam_user.user_type=machine`）同时是 OAuth client（`client_id=sa_<iam_user.id>`）。机器 token 的唯一入口是 `POST /oidc/oauth/token` 的 `grant_type=client_credentials`（独立 `ServiceAccountTokenHandler` 全量接管；`application_client` 不再接受 `client_credentials`）。

```mermaid
sequenceDiagram
    autonumber
    participant SVC as 调用方服务
    participant OP as auth（令牌端点）
    participant DB as PostgreSQL
    participant RD as Redis

    SVC->>OP: POST /oidc/oauth/token（grant_type=client_credentials；<br/>client_secret_basic/post 或 client_assertion）
    OP->>DB: 按 client_id=sa_<id> 定位 iam_user（CrossTenantContext，一次性）<br/>校验 user_type=machine / status=active / 租户 active / issuer 精确匹配
    OP->>OP: 切 ExplicitTenantContext(tenant_id) → 校验凭据（client_secret 摘要 / public_key 断言）
    OP->>RD: private_key_jwt：jti SET NX EX（占位失败 fail-closed）
    OP->>DB: resource（恰好 1 个，启用 iam_api_resource）→ scope 授权集合校验
    alt resource.app_id 非空
        OP->>DB: application.CheckUsable → 取该 app 角色 code = groups
    else app-less（rpapi / iam_exchange）
        Note over OP: 跳过准入与 groups
    end
    OP-->>SVC: access_token（exp-iat=900；sub=sa:<id>；aud=resource.audience；scope；groups）<br/>无 refresh_token
```

- **统一授权（共享 `ResourceAdmission`）**：`resource` → `iam_api_resource.audience`（必填且唯一、启用）；`scope` 必须是该 SA 对该 resource 的 `iam_service_account_scope` 授权子集（空 scope 合法但只证明身份）；app-bound 资源还须 `application.CheckUsable`（应用启用 ∧ 租户订阅 ∧ `user_application` 准入启用）通过，`groups` = 该 app 的角色 code 去重集合（custom role 不出现）；app-less（`rpapi`、`iam_exchange`）只做 scope 授权。
- **MCP 资源（`resource_kind=mcp`）走与用户委托共用的严格矩阵**（`apps/auth/core/oauthas` 的 `admitResource` + `AdmitForServiceAccount`）：`resource_kind=mcp`、`verification_status=verified`、`app_id`/`owner_tenant_id` 非空、使用租户 active、非归属租户的 `iam_tenant_api_resource` 订阅启用、`application.CheckUsable`（传服务账号 id）、`iam_api_resource_scope` 启用目录 ≥1 resource scope；再加服务账号 active、凭据有效、`iam_service_account_scope` 子集。`resource_kind=api` 的普通服务账号路径授权结果不变。
- **验证**：服务账号 token 的验签不再看 `token_usage`；`Identity.IsMachine` 由已验证 `token_profile=resource_client_credentials` 推导（`sdk/rp`）。MCP 资源用 `NewResourceVerifier(..., WithAcceptedTokenProfiles(...))` 逐资源显式接受 profile 集合（缺省只 `resource_delegated`；内置 `/mcp/v1` 三个资源已显式接受 `resource_delegated` + `resource_client_credentials`）。
- **claims**：`sub=sa:<iam_user.id>`、`client_id=sa_<iam_user.id>`、`tenant_id`、`user_id`、`token_profile=resource_client_credentials`（header `typ=at+jwt`）、`aud=resource.audience`、`scope`、`groups`（仅 app-bound）；**不写 `token_usage`**、无 `act` / `sid` / `person_id`（见 §5.4 令牌签发与 `contract.TokenClaims`）。
- **TTL 与吊销窗口**：访问令牌固定 900 秒（`exp-iat=900`）、**无 refresh token**；服务账号/租户状态、凭据、resource、scope、准入、角色在**签发时**每次强制校验 → 停用/撤销对**新令牌**立即生效，已签发令牌无状态有效到 `exp`（最多 900 秒）；不做每请求 introspection。
- **凭据**：`iam_service_account_credential`（`client_secret` 摘要 / `public_key` 公开 JWK + `key_algorithm`），一 SA 多凭据并存，`expires_at` 必填（缺省 90 天、最大 365 天）、`revoked_at`、`last_used_at`（成功认证节流更新，每凭据 ≤1 次/分钟）；可用性唯一判定 `deleted_at IS NULL ∧ revoked_at IS NULL ∧ expires_at > now`。
- **`/v1/auth/*` 边界**：`/v1/auth/*` 除 `POST /v1/auth/external/exchange` 外逐条拒绝机器 token（403）；`external/exchange` 要求 `IsMachine && HasScope("external:exchange")` 且 `tenant_id` 等于目标租户（显式 scope 授权，无 API Key 放行分支）。
- **不再有 API Key**：`x-api-key` 直连、`iam_api_key`、`apiKeyOpClient`、`application_client` 的 `client_credentials` 均已删除；`api_key.*` 审计枚举仅保留历史行只读。

### 5.7 Connector 外部身份源登录（OIDC/OAuth2 IdP）

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户
    participant A as auth（OP）
    participant EXT as 外部 IdP（如企业微信/Google）
    participant DB as PostgreSQL

    U->>A: 发起 connector 授权<br/>（POST /v1/auth/connectors/{connectorID}/authorize）
    A->>EXT: 跳转外部 IdP 授权<br/>（OAuth2/OIDC connector 驱动）
    EXT-->>A: 回调（code）
    A->>A: connector 驱动换令牌、拉取用户信息
    A->>DB: 按 claim_mapping 匹配 user_identity<br/>（issuer + external_subject）
    alt 已关联
        A->>A: 完成登录（走 SSO 会话建立流程）
    else 未关联
        alt allow_auto_create_user
            A->>DB: 自动创建 person + user_identity
        else allow_account_link
            U->>A: 绑定已有账号（user_identity 关联 person）
        end
    end
```

---

### 5.8 建租户与内置管理员（一次性临时口令 + 首次强制改密）

平台端 `POST /v1/platform/tenants` 建租户时，在**同一事务**内一并创建该租户的**内置管理员成员**，使租户开箱可用（实现：`pkg/core/tenant.CreateTenantWithBuiltinAdmin`）：

```mermaid
sequenceDiagram
    autonumber
    actor P as 平台管理员
    participant PA as platformadmin
    participant DB as PostgreSQL

    P->>PA: POST /v1/platform/tenants<br/>（租户名 + 管理员标识/姓名，管理员入参必填）
    PA->>PA: 校验租户名/编码唯一 + 管理员标识合法
    PA->>PA: credential.GenerateTemporaryPassword()<br/>（每用户随机临时口令，不手填）
    PA->>DB: 事务创建
    PA->>DB: 1) tenant（code 自动生成）
    PA->>DB: 2) 根部门节点
    PA->>DB: 3) user 表（person_id 关联/新建，source=builtin，owner_type=owner）
    PA->>DB: 4) person.password_status = must_change
    PA->>DB: 5) 绑定内置管理员角色 + 根部门 primary 关系 + 应用订阅<br/>+ 各订阅应用的准入（source=provision）
    PA->>DB: 6) 按各订阅应用的 role_template 物化契约角色（source=builtin）
    PA->>DB: commit
    Note over PA: commit 成功后（事务外）按配置投递临时口令
    PA->>PA: notify.DeliverTempPassword(email/phone, 临时口令)<br/>（notify.enabled 决定是否走通道）
    PA-->>P: { tenantID, adminUserID, delivered }
```

**要点**：

- **每个租户都必须有管理员**：建租户的管理员入参为必填，避免出现无人可登录的租户。
- **应用订阅即契约角色物化**：`tenant_application` 落行时（建租户内的订阅、以及平台侧单独开通应用）在同一事务里按该应用的 `role_template` 在租户内 upsert 对应角色（`source=builtin && admin_type=normal`，`description` 标注来源）；租户侧对这些角色只读。模板更新走 `SyncAppRoleTemplateToTenants` 对各已开通租户做差量同步（新增/改名/移除撤权），详见 §5.4。
- **口令不由创建人手填**：服务端用 `pkg/credential.GenerateTemporaryPassword` 生成每用户随机临时口令，全系统口令强度规则一致；库里只存 bcrypt 哈希。
- **临时口令的交付（投递通道）**：临时口令生成后，在**事务提交之后**（投递是外部 IO，绝不放进 DB 事务）由 `pkg/notify` 投递给账号本人（优先其 `primary_email`，其次 `primary_phone`；见配置参考 `notify` 段）。发送实现委托 golib `gnotify`（邮件 `gnotify/email` + 腾讯云官方 SDK `gnotify/sms/tencent`），`pkg/notify` 只保留业务编排（渠道选择 / 失败回退 / `delivered` 与审计）：
  - `notify.enabled=true` 且投递成功 → 响应 `initialPassword/adminInitialPassword` 为空、`delivered=true`，**管理员不经手明文**（目标默认形态）；
  - `notify.enabled=true` 但投递失败 → `requireDelivery=true` 返回 `NotifyDeliverError`（账号已建、需「重置密码」重发）；`requireDelivery=false` 回退为响应回显明文、`delivered=false`（仅通道故障时的降级）；
  - `notify.enabled=false`（出厂默认）→ 响应回显一次明文、`delivered=false`。
  WHO 可见明文的收敛口径见 `pkg/credential` 的 `TODO(delivery)`；投递失败入审计（`delivery=fail`），日志/审计绝不含明文。
- **内置标记 `source=builtin`**：该成员由系统随租户创建生成（区别于控制台手工创建的 `manual`），仅作为后端语义，不在租户控制台展示为可编辑字段。
- **首次登录强制改密**：`person.password_status=must_change`，改密前不建会话、不发令牌（见 §5.2）。
- **口令丢失的兜底**：平台侧提供 `POST /v1/platform/tenants/{tenantID}/builtin-admin/reset-password`，重置后按同一投递规则交付新一次性临时口令（投递成功不回显、失败按 `requireDelivery` 分支）并重新置 `password_status=must_change`。该接口**仅允许作用于 `source=builtin` 的内置管理员**，不得触碰租户手工创建的成员。

---

### 5.9 D 租户（专属域名 + 独立 issuer）的 onboarding 与 offboard

D 租户即 `isolation_mode=dedicated`：拥有自有 primary 域名、由该域名派生的独立 issuer，控制台跑在该域名下。**D 租户只能由平台建租户产生**；自助建租（`POST /oidc/createTenant`）恒为 `shared`。

**onboarding：建租 → verify → tls_ready → activate → binding enable**

```mermaid
sequenceDiagram
    autonumber
    actor P as 平台管理员
    participant PA as platformadmin
    participant DB as PostgreSQL

    P->>PA: POST /v1/platform/tenants<br/>（isolationMode=dedicated + primaryDomain）
    PA->>PA: primaryDomain 必填；status 强制 provisioning（忽略请求值）
    PA->>DB: 同事务：tenant(provisioning) + 根部门 + 内置管理员<br/>+ iam_domain(primary, draft) + iam_console_binding(kind=tenant, draft)<br/>（issuer/client/audience/redirect 全空）
    Note over DB: 未 active 前该 Host 不解析、不签发，binding 不对外
    P->>PA: POST /v1/platform/domains/{domainID}/verify
    PA->>DB: draft → verified（verified_at / verification_method / verification_token）
    P->>PA: POST /v1/platform/domains/{domainID}/tls-ready
    PA->>DB: verified → tls_ready（tls_ready_at）
    P->>PA: POST /v1/platform/domains/{domainID}/activate
    PA->>DB: 同事务：primary tls_ready → active；tenant → active；<br/>issuer 由 primary host 派生（https 加 host 加 /oidc）；domain_epoch + 1；<br/>创建 D 控制台 client（code=tenant_console，issuer=该 issuer）；<br/>回填 tenant binding 的 client_id/issuer/audience/redirect_uri
    P->>PA: POST /v1/platform/console-bindings/{bindingID}/enable
    PA->>PA: 校验 tenant=active、binding.issuer == tenant.issuer、client_id 非空
    PA->>DB: binding.status = enable（此后该 Host 才对外解析）
```

**要点**：

- **一个 D 租户恰一个 active primary**：部分唯一索引兜底，编排侧另加租户行锁；`alias` 必须指向同租户 primary，activate 时 target 必须已 active。
- **primary activate 是上线的唯一入口**：tenant 必须是 `provisioning` 或 `active`；issuer 由域名派生（`tenantdomain.DeriveIssuer`，恒 `https://<归一化 host>/oidc`），并同事务把 tenant 置 `active`、`domain_epoch + 1`。
- **D 控制台 client 与 binding 的收尾都在 activate 事务内**：client 为 `code=tenant_console`、app=内置 `tenant_admin`、`issuer`=D issuer、`redirect_uri=https://<primary host>/admin/callback`、public + 强制 PKCE、`source=builtin`，按 `(tenant_id, code, issuer)` 幂等；该 client 的 `tenant_id` 是 D 租户，而它所属的 `tenant_admin` 应用归平台租户所有——`client.tenant_id == app.owner_tenant_id` 在此**不成立**，是显式例外，写作用域按 D 租户显式声明（`ExplicitTenantContext`），应用表按 `seed_key` 跨租户读。binding 回填 `client_id/issuer/audience`（三者均为 `tenant_console`）与 `redirect_uri`，但**不改 status**。
- **binding 的 enable 是独立动作**：要求 tenant `active`、`binding.issuer` 非空且等于 `tenant.issuer`、`client_id` 非空；已 enable 时幂等返回。`disable` 无前置校验，置 `disable` 即可。
- **通用 PUT / DELETE 的守卫**：D 租户的 `status` 只由 activate / offboard 改（PUT 改 `status` → 业务码 101212），`isolation_mode` 不可改（PUT 改 → 100202）；DELETE D 租户 → 100212（停用只能走 offboard）；挂起平台租户 → 100211，挂起自己所在租户 → 100208。以上均为 HTTP 200 + 信封 code。
- **D 租户级登录方式配置随租户而非域名**：`iam_tenant.allow_{username,email,phone}_password_login` 三列（密码组合登录方式）归属 D 租户本身，仅 `isolation_mode=dedicated` 生效；登录请求按请求 issuer 命中该租户后读取同一份配置，**主域切换（`switch-primary`）与别名（`alias`）都不改变登录方式**（配置不挂在 `iam_domain` 上）。`/oidc/login-config` 与 `/oidc/login` 共用 `loginmethod.Resolve` 按请求 issuer 求值，与申请应用级策略取交集；中央/共享 issuer 没有租户层。

**offboard：`POST /v1/platform/tenants/{tenantID}/offboard`**

```mermaid
sequenceDiagram
    autonumber
    actor P as 平台管理员
    participant PA as platformadmin
    participant DB as PostgreSQL
    participant RD as Redis

    P->>PA: POST /v1/platform/tenants/{tenantID}/offboard
    PA->>PA: 仅 dedicated（否则 101208）；捕获 offboard 前的 issuer（oldIssuer）
    PA->>DB: 同事务：tenant → suspended、issuer 清空、domain_epoch + 1；<br/>active primary → disabled（级联其 alias → disabled）；<br/>draft/verified/tls_ready 域名 → released（不发审批单）；<br/>该租户 binding 全部 disable + 软删；<br/>D 控制台 client（code=tenant_console, issuer=oldIssuer）disable + 软删
    PA->>RD: 提交后：入队 back-channel → 按 (tenant, oldIssuer) 撤 refresh → 撤该 issuer 的 SSO 会话
    PA->>DB: 审计 tenant.offboard
```

**要点**：

- **offboard 是 D 租户的唯一停用入口**：只接受 `provisioning` / `active` → `suspended`；非 dedicated 报 101208；不允许直接 DELETE。
- **primary 停在 `disabled`，不自动退役**：后续 `retire`（要求 tenant=`suspended`）与 `release`（`retired_at` 满 90 天 + 审批单）是独立动作；offboard 不会 retire / release 任何域名。
- **撤销范围收敛在 `(tenant, oldIssuer)`**：不 person 级全撤、不波及其他 issuer；撤销失败只记日志（签发门禁已停、可重试）。
- **同 Host 可重新登记**：offboard 后 primary 走 retire → release 释放 host（host 唯一索引只约束 `status <> 'released'`），binding 已软删，因此同 `(host, kind)` 可在新租户下重建，再走一遍 onboarding。

### 5.10 域名生命周期（7 态 + 动作端点）

域名是「Host → 租户 → issuer」的数据事实源：D 租户的 issuer 由其 active primary 行派生，`iam_tenant.issuer` 只是同事务写下的派生缓存。域名没有通用 PUT 改 `domain/role/usage/status`——改名 = 退役 + 新登记，状态只走动作端点。

```mermaid
stateDiagram-v2
    [*] --> draft: POST /v1/platform/domains
    draft --> verified: POST /domains/{domainID}/verify
    verified --> tls_ready: POST /domains/{domainID}/tls-ready
    tls_ready --> active: activate（primary / alias login,both）/ switch-primary
    verified --> active: activate（discovery 纯邮箱域，跳过 tls_ready）
    active --> disabled: disable（仅 alias）/ switch-primary（旧 primary 被替换）
    disabled --> active: enable（仅 alias，target 须 active）
    active --> retired: retire（alias）
    disabled --> retired: retire（primary 须 tenant=suspended）
    retired --> released: release（90 天 + 审批单）
    draft --> released: DELETE（取消未上线）
    verified --> released: DELETE（取消未上线）
    tls_ready --> released: DELETE（取消未上线）
    released --> [*]
```

| 动作（端点） | 状态转移 | 前置与副作用 |
|---|---|---|
| `POST /domains/{id}/verify` | draft → verified | 写 `verified_at`、`verification_method`、`verification_token`（`manual` 人工留证 / `dns_txt` 挑战） |
| `POST /domains/{id}/tls-ready` | verified → tls_ready | 写 `tls_ready_at` |
| `POST /domains/{id}/activate` | primary：tls_ready → active | usage 必须 `login`/`both`、`target_domain_id` 为空、无其它 active primary、tenant ∈ {provisioning, active}；副作用：tenant → active、issuer 派生、`domain_epoch + 1`、D 控制台收尾（§5.9） |
| 同上 | alias（login/both）：tls_ready → active | 必须带 target，target 是同租户且 active 的 primary；副作用 `domain_epoch + 1` |
| 同上 | discovery（纯邮箱域，usage=email）：verified → active | 可跳过 tls_ready；只启用邮箱域发现，不派生 issuer、不发 binding、不接 HTTP/302 |
| `POST /domains/{id}/switch-primary` | 目标 primary：tls_ready → active；原 active primary：active → disabled | 原子切主域（S11）：持租户写锁，锁内复核当前 active primary、目标须 primary+tls_ready、就绪回执新鲜（5 分钟内当前代次）、C3 归属允许；同事务降旧升新 + 重指向登录 alias + 切 `tenant.issuer` + 旧/新 Host binding `disable`/`enable` + 写新域 C3 归属 + `domain_epoch + 1`，并写旧 issuer 只读验签窗口（`iam_domain_issuer_retirement`）。**不提供 demotePrimary** |
| `POST /domains/{id}/disable` | alias：active → disabled | **primary 一律拒绝**（active primary 只能经租户 offboard 停用） |
| `POST /domains/{id}/enable` | alias：disabled → active | target 必须仍 active |
| `POST /domains/{id}/retire` | primary：disabled → retired；alias：active/disabled → retired | 写 `retired_at`、`retire_reason`；primary 另要求 tenant=`suspended`，并级联把其 alias 置 `disabled` |
| `POST /domains/{id}/release` | retired → released | `retired_at` 起满 **90 天**且 `approvalTicket` 非空；primary 另要求 tenant=`suspended`；写 `released_at`、`release_approval`。审批单只校验非空并原样落库（不接外部审批系统） |
| `DELETE /domains/{id}` | draft/verified/tls_ready → released | 语义是「取消未上线域名」（CancelDelete），不发审批单；仍被未 released 的 alias 引用时拒绝（业务码 101209） |

**执行口径**：每个动作都在事务内按「锁 `iam_tenant` 行 → 取域名行（该行所属租户作用域）→ 纯状态机校验 → 条件更新（0 行即并发冲突）→ 必要时改 tenant issuer/epoch → 级联 alias」执行；域名动作端点按 `domainID` 跨租户反查后再切到该行租户作用域，所以平台管理员能操作任意租户的域名。错误映射到业务码（`DomainNotExistError` 101203、`DomainTenantSuspendedError` 101208、`DomainStatusInvalidError` 101212、`DomainIssuerTierMismatchError` 101211、`DomainReservedError` 101209 等），HTTP 恒 200。

> **域名动作与登录方式配置的边界**：`switch-primary` / 别名只改变 Host→issuer 与路由，不重写 `iam_tenant` 上的登录方式开关；请求最终落在哪个租户 issuer，就读取该租户当前的 `allow_*_password_login` 配置。登录方式配置的写入口只有平台租户 create/update（仅 D 可写），与域名动作端点相互独立。

### 5.11 MCP 用户委托授权（`resource_delegated` profile，单 issuer）

平台 issuer 在既有 OIDC 之外承载 MCP 资源委托授权：MCP/OAuth 客户端代表用户取得**只面向某一个 MCP 资源**的访问令牌。**仍然是同一个平台 issuer**（`oidc.issuer`，如 `https://iam.example.com/oidc`），**不新增 `/oauth-as` issuer 或路由**；旧 OIDC 客户端不因本次能力改变流程与令牌格式。

**客户端侧前置**：第三方 MCP Server（资源服务器，RP 侧）按 RFC 9728 自行发布受保护资源元数据（`authorization_servers=[平台 issuer]`、`resource=<规范 URI>`）；IAM 不代第三方资源托管 PRM。内置 `/mcp/v1` 作为资源服务器已自行发布 PRM（见 §5.11 末）。客户端先取 RFC 8414 或 OIDC Discovery（两者同一描述），再走授权码 + PKCE S256、同意与换码。

**端点（平台 issuer 派生前缀 = `https://<平台 host>/oidc`）**：

| 用途 | 路径 | 说明 |
|---|---|---|
| OIDC Discovery | `GET /oidc/.well-known/openid-configuration` | 平台 Host 返回统一元数据快照（不再是各字段单拼；与 RFC 8414 逐字节一致） |
| RFC 8414 元数据 | `GET /.well-known/oauth-authorization-server/oidc` | 路径按 RFC 8414 §3 = `/.well-known/oauth-authorization-server` + issuer path（内嵌 `/iam/oidc` → `/.well-known/oauth-authorization-server/iam/oidc`）；仅平台 issuer 提供，自定义域/D 专用实例 404 |
| 授权 | `GET /oidc/authorize` | 带 `resource`（任何形态）即进入资源 profile；不带则旧 OIDC；授权码 + PKCE S256（资源 profile 强制）；成功/错误响应均带 RFC 9207 `iss` |
| 令牌 | `POST /oidc/oauth/token` | `client_credentials` → 旧服务账号处理器；其余按凭证 profile → `oauthas` 或旧 OIDC；资源 profile 支持 `authorization_code` / `refresh_token`，需 `resource` |
| 撤销 / 内省 | `POST /oidc/revoke`、`POST /oidc/oauth/introspect` | 按 `token` 的 profile 路由；资源 access token 行删除后仍能识别（未验签 payload 的 `token_profile`） |
| JWKS | `GET /oidc/keys` | 平台 issuer **唯一**密钥发布路径；资源 access token 复用同一 active key/kid，不另发第二套 JWKS |
| 资源同意 JSON API | `GET/POST /oauth/resource/consent` | 独立路由（不进入 discovery、不继承 `/oidc/*` 动态回显 CORS）；GET 返回只读上下文，POST 提交 `{consentToken, decision}`；返回 `{continueURL}`（带 `code`/`state`/`iss` 或错误） |
| 资源同意页面 | login-web `/login/consent` | 浏览器同意页（从 query 读 `consent_token`，同源调用上面的 JSON API）；`ConsentURL` = `oidc.frontendLoginURL` 去尾斜杠 + `/consent`（默认 `http://localhost:4000/login/consent`；`frontendLoginURL` 为空时退回默认派生的 API URL（`/oauth/resource/consent`），仅非浏览器/测试） |

**Profile 路由规则（先路由、再验证；不 fallback）**：

| 请求形态 | 走向 | 约束 |
|---|---|---|
| `/oidc/authorize` 无 `resource` 参数 | 旧 OIDC（`oidcop`） | 与今天完全一致 |
| `/oidc/authorize` 含 `resource`（任意值/数量） | `oauthas.Adapter.Authorize` | `response_type` 只接受 `code`；`resource` 必须恰一个非空且 ≤255；`scope` 恰一个非空且不得含 `openid`（`openid+resource` → `invalid_request`）；强制 PKCE S256；空/重复/多 resource → `invalid_target`；错误直接 3xx 回已登记 `redirect_uri`，带 `error`/`state`/`iss`，**不跳旧登录页**；开关关闭时直接 404（`resource authorization profile is disabled`） |
| `/oidc/oauth/token` `grant_type=client_credentials` | 旧服务账号处理器 | 无论是否带 `resource` 都不进资源 profile |
| `/oidc/oauth/token` 其它 grant | 先按 `code`/`refresh_token` 做 `LookupCredentialProfile` | 命中 `resource_delegated` → `oauthas.Adapter.Token`（失败不回落）；未命中 → 旧 OIDC；资源 profile 凭证不得被旧引擎签发；开关关闭时资源 code/refresh 由旧 handler 返回 `invalid_grant`（无 token 签发） |
| `/oidc/revoke`、`/oidc/oauth/introspect` | 按表单 `token` 做 `LookupCredentialProfile` | 命中资源 profile → `oauthas` 对应 handler；已撤销/删除的 access token 以未验签 `token_profile` 仍路由资源 adapter（不回落旧 OIDC）；否则旧 OIDC |

> 资源 profile 的 `oidc.resourceProfileEnabled` 开关默认 **false**：关闭时停用适配器并拒绝资源 authorize/同意/凭证换码（上表「开关关闭」分支），**不破坏旧 OIDC**；平台 OIDC Discovery 与 RFC 8414 的 issuer 级能力声明（RFC 9207、CIMD）不随开关撤回（仍是真实能力）；数据保留，重新开启后已有授权/协议态继续生效。`oidc.resourceConsentAllowedOrigins` 是同意入口额外的跨源白名单（默认空=仅同源）；构建适配器时会自动并入 `oidc.frontendLoginURL` 的 origin（dev 代理 `changeOrigin` 下浏览器 Origin 即 login-web 的 `http://localhost:4000`），配置项与自动 origin 去重后传入。

**主链路**（MCP Server 的 PRM 由资源侧发布；以下从发现到撤销）：

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户（浏览器）
    participant C as MCP/OAuth 客户端
    participant R as MCP Server（资源服务器 / RP）
    participant I as auth（平台 issuer）
    participant RD as Redis
    participant DB as PostgreSQL

    C->>R: 无令牌请求
    R-->>C: 401 + resource_metadata（RFC 9728 PRM，authorization_servers=[平台 issuer]）
    C->>I: GET OIDC Discovery 或 RFC 8414 元数据
    I-->>C: 同一份元数据快照（issuer / 端点 / jwks_uri / 能力）
    C->>I: GET /oidc/authorize?resource=...&scope=...&code_challenge_method=S256...
    I->>I: 请求含 resource → 资源 profile 预检 / 客户端 / redirect_uri 严格校验
    I->>I: 解析 iam_sso_session → 服务端选定使用租户与成员
    I->>DB: 实时准入（租户/成员/订阅/应用/资源/scope）
    I->>RD: SET oauthas:authreq:<requestID>（10min）
    I->>RD: SET oauthas:consent:<consentToken>（5min）
    I-->>U: 302 到 login-web /login/consent?consent_token=...
    U->>I: GET /oauth/resource/consent?consent_token=...
    I-->>U: 只读同意上下文（客户端/租户/资源/scope 来自服务端事务）
    U->>I: POST /oauth/resource/consent {consentToken, decision}
    I->>RD: GETDEL consent token（一次性；已用/过期即拒）
    alt approve
        I->>DB: 事务：再次实时准入 → upsert iam_oauth_grant（scope 并集、version+1）
        I->>DB: 写 iam_oauth_grant_request + iam_oauth_auth_code
        I-->>U: {continueURL: redirect_uri?code=...&state=...&iss=平台 issuer}
    else deny
        I->>DB: 不写 grant，清理授权事务
        I-->>U: {continueURL: redirect_uri?error=access_denied&state=...&iss=平台 issuer}
    end
    U->>I: 302 回 redirect_uri?code=...&iss=...
    C->>I: POST /oidc/oauth/token（code + code_verifier + resource）
    I->>I: LookupCredentialProfile(code) → resource_delegated → oauthas.Token
    I->>DB: 校验 grant active/version 快照/成员/订阅/scope；消费授权码；写 access 存根与 refresh 族
    I-->>C: access_token（typ=at+jwt, aud=资源, token_profile=resource_delegated）+ refresh_token
    C->>R: Authorization: Bearer access_token
    R->>R: sdk/rp ResourceVerifier：验签 → iss → typ=at+jwt → 唯一 aud → token_profile=resource_delegated → tenant/member/scope
    C->>I: POST /oidc/oauth/token（grant_type=refresh_token）
    I->>DB: 校验 grant/version/实时准入 → 轮换 refresh 族与 access 存根
    C->>I: POST /oidc/revoke 或 /oidc/oauth/introspect
    I->>I: LookupCredentialProfile(token) → oauthas；撤销 refresh 族 / 删 access 存根，内省 active=false
    R-->>U: 业务数据
```

**客户端与准入**：

- 预注册客户端须 `status=enable`、**`allow_resource_authorization=enable`**（默认 disable）、`issuer=平台 issuer`、`grant_types` 含 `authorization_code`、`response_types` 含 `code`、`token_endpoint_auth_method ∈ {none, client_secret_basic, client_secret_post}`；CIMD URL 客户端经共享 `oauthclient` 解析（见 §7.3），资源 profile 下恒为公共客户端（`token_endpoint_auth_method=none`）并使用 PKCE S256，无 client secret。
- **资源与 scope 只来自 IAM 目录**：客户端/CIMD 文档不能自授权限。资源必须 `status=enable`、`resource_kind=mcp`、`verification_status=verified`、`app_id` 非空且 `owner_tenant_id` 非空；scope 必须属于该资源启用 scope（`iam_api_resource_scope`），且至少申请一个资源 scope（`offline_access` 例外，仅用于签发 refresh token）。资源归属租户自用不需要订阅；其他使用租户必须持有启用的 `iam_tenant_api_resource` 订阅。
- **使用租户由服务端会话决定**（`iam_sso_session` cookie，默认 `SingleMembershipTenantSelector`：登录人恰一个有效成员租户自动选定；零个/多个 fail-closed，不采信客户端参数；当前多租户成员的资源 profile 选租户入口未提供，见 §8）。准入判定 = 租户 active ∧ 成员 active 且真实 ∧ 资源/应用可用 ∧ 订阅（非归属租户）∧ `application.CheckUsable`（`application.enable ∧ tenant_application.enable ∧ user_application.enable`，`pkg/core/application`）∧ scope 在启用目录内。**同意前、同意 POST 再次、换码、刷新**都重做实时准入；页面上的 scope 不能扩大服务端授权事务的 scope。
- **redirect_uri**：资源 profile 精确匹配；另仅对**公共客户端**允许严格 loopback IP literal（`http://127.0.0.1[:port]/path` 或 `http://[::1][:port]/path`）的端口变化（scheme/host/path/query 必须逐字节匹配）；`localhost`、其它 127/8、公网 http、通配符、错 path 一律拒绝。旧 OIDC 的精确比较不变。
- **授权码/刷新与 grant 版本**：`iam_oauth_auth_code` 一次性消费（`active=disable`）；`iam_oauth_refresh_token` 轮换（旧行 `active=disable`、签发新 refresh + 新 access 存根）；每个资源 access token 的 `exp` ≤ 900s（`DefaultAccessTokenTTL` 上限），refresh 默认 30 天，授权码 10 分钟，同意令牌 5 分钟，授权事务 10 分钟；`OAuthRequesterPayload.__ark_grant_version` 快照在换码/刷新时与 `iam_oauth_grant.version` 比对，不一致（撤销/范围变化/重新同意）即 `invalid_grant`。
- **撤销**：`iam_oauth_grant.status=revoked`、`version+1`、`revoked_by ∈ {user, tenant, platform, resource, member_removed}`、`revoked_at`；同一事务经 `RevokeGrantTokensWithDB` 停用该 grant 的全部 refresh 族（`active=disable`）并物理删除 access 存根；已撤销行再次撤销幂等（不再 `version+1`）。触发来源：成员本人/租户管理员/平台兜底撤销；**取消订阅**撤销本租户该资源全部 active grant（`revoked_by=tenant`）；**停用/删除资源**撤销该资源全部 active grant（`revoked_by=resource`）；**停用/删除 scope** 同事务从所有 active grant 收缩该 scope 并 `version+1`；**成员挂起**撤销该成员在本租户全部 active grant（`revoked_by=member_removed`）。再次同意复用同一 grant 行（`status=active`、`version+1`、清空 revoked 字段），但被撤销前签发的旧 code/refresh 因版本/状态已失效；重新启用成员/重新订阅不会自动复活已撤销 grant，需重新同意。
- **开关关闭（`oauthas` disabled）**：资源 authorize 返回 404 JSON、同意 GET/POST 404、资源 code/refresh 经旧 handler 拒绝且不签发；旧 OIDC 的 authorize/换码/prompt=none 与元数据不变；重新打开后数据仍在。

**同进程薄 MCP server（`/mcp/v1`，已实现）**：gateway 装配进程内挂独立 `/mcp/v1` 前缀（`pkg/appassembly/mcp`；仅 gateway 挂载），每个 resource 一个 `POST` JSON-RPC 2.0 端点（`initialize` / `tools/list` / `tools/call`）：`/mcp/v1/tenant-directory`（4 工具：`directory.members.get`、`directory.members.batch` → `directory.members:read`；`directory.departments.tree` → `directory.departments:read`；`directory.roles.list` → `directory.roles:read`）、`/mcp/v1/tenant-oauth-governance`（4 工具：`oauth_grants.list`、`oauth_grants.get` → `oauth_grants:read`；`oauth_grants.revoke`、`oauth_grants.revoke_by_resource` → `oauth_grants:revoke`）、`/mcp/v1/tenant-mcp-resource-admin`（7 工具：`mcp_resources.list`、`mcp_resources.get`、`mcp_resources.list_scopes` → `mcp_resources:read`；`mcp_resources.set_status`、`mcp_resources.create_scope`、`mcp_resources.update_scope`、`mcp_resources.delete_scope` → `mcp_resources:manage`）——合计 3 resource / 15 工具 / 7 scope。该路由组**不挂** `OIDCAuth` / `RequireAppAccess`，**不进入** OIDC/OAuth discovery；`/mcp/` 归 `hostresolve` 的协议路径前缀（不 alias 302），D 专用实例/自定义域无 `/mcp/`（fail-closed 404）。每次调用经 gateway 组合根注入的 `sdk/rp.NewResourceVerifier`（`WithResourceRequiredScopes`，进程内 KeySource）显式接受两种资源 profile：`token_profile=resource_delegated`（用户委托）与 `token_profile=resource_client_credentials`（管理员已授资源 scope 的服务账号）；两者都要求 `typ=at+jwt`、`aud` 唯一等于 `https://<tenant-verified-host>/mcp/v1/<resource>`，并各自校验 claims 形状（缺省仍只 `resource_delegated`，由 `AcceptedTokenProfiles` 逐资源 opt-in）。`Identity{UserID,PersonID}` → `Operator`、`Identity.TenantID` → `dbclient.CurrentTenantContext` 后直调既有 service（`pkg/appassembly/directory.DirectorySvc` / `svctenant`，`requireSystemAdmin` 等 L2 原样由 service 判）；缺/坏 token 401 `invalid_token`，缺 scope 403 `insufficient_scope`。每个 resource 还按 RFC 9728 在 `GET /.well-known/oauth-protected-resource/mcp/v1/<resource>` 发布 PRM（`resource`=该资源 audience、`authorization_servers=[平台 issuer]`、`scopes_supported`=该资源启用 scope、`bearer_methods_supported=["header"]`），401/403 的 `WWW-Authenticate` 带 `resource_metadata` 指向它；PRM 不进 OIDC/OAuth discovery。不新增权限码/菜单。

---

## 6. 新应用接入流程

新业务应用接入 Ark IAM 的总体流程（详细实操见 [application-integration-guide.md](application-integration-guide.md)）：

![新应用接入流程](diagrams/app-onboarding.svg)

| 步骤 | 说明 | 关键接口 |
|---|---|---|
| 1. 应用定义 | 应用编码全局唯一，来源为 `third_party`（控制台创建） | `iam_application` 表 |
| 2. 创建应用 | 平台管理员创建应用并配置租户策略 | `POST /v1/platform/applications` |
| 3. 创建客户端 | 一个应用可多个客户端（多端/多环境），**redirect_uri 必须精确白名单** | `POST /v1/platform/application-clients` |
| 4. 前端接入 | Authorization Code + PKCE，`state`/`nonce` 由 SDK 处理 | `/oidc/*` 端点 |
| 5. 后端校验 | `middleware.OIDCAuth` 中间件：验签 + iss/aud + SSO 会话活性（公钥来源由 `pkg/oidckit` 装配） | `pkg/middleware` |
| 6. 单点登出 | 配置 `back_channel_logout_uri` 接收 logout_token（RP 侧接收端，本仓内置实现在 `pkg/oidckit`，platformadmin/tenantadmin 分别挂载 `/oidc/bc-logout/platform`、`/oidc/bc-logout/tenant`） | `back_channel_logout_uri` |
| 7. 验收 | 跨应用免密、一处登出处处登出、审计可查 | - |

> **接入 D 租户的应用**：该应用的 `issuer` 是**租户 issuer**（`https://<primary 域名>/oidc`），不是平台 issuer；token 校验必须按该 issuer 取 JWKS。同一 D 租户下多个应用可以分布在各自的主域（如 `crm.acme.com` / `hr.acme.io`），但都跳同一个租户登录域、共享一个 issuer——回调地址仍按各应用自己的域名逐个登记。应用侧的登录入口一律用租户 primary 域名（或它的 alias），不要直连平台 Host。

---

## 7. 安全设计

![安全措施](diagrams/security-measures.svg)

| 领域 | 措施 |
|---|---|
| 凭证 | bcrypt 存储；口令强度校验（**≥8 位、上限 128**，且含大小写+数字，见 `pkg/credential`）；临时口令每用户随机、首次登录强制改密；登录风控（`security.login`：5 次失败/300s 窗口/锁定 900s）与按 IP 限流（`ratePerMinute`/`burst`） |
| 协议 | 授权码 + PKCE（S256）；state 防 CSRF；nonce 防重放；redirect_uri 精确白名单；token 端点 client 认证（basic/post/none）；**RFC 9207 `iss` 在成功/错误授权响应（含 `prompt=none` 中间件短路）均返回**；平台 OIDC Discovery 与 RFC 8414 同快照；`/oauth-as` 不存在 |
| 令牌 | 仅 RS256；RP 校验 `iss`/`aud`；Access Token 短 TTL（默认 900s）；Refresh Token 哈希存储 + 轮换 + 按 person 或按 issuer 吊销；ID Token 10min；服务账号机器 access token 固定 900s、无 refresh token；**MCP 资源 token 走 `typ=at+jwt` + `token_profile=resource_delegated` + 唯一 `aud`，与 legacy 默认验签双向隔离（§7.3）** |
| 密钥 | 签名/加密密钥生产 fail-closed（未配置直接启动失败）；dev 自动生成临时密钥；MCP 资源 access token 复用平台 issuer 的唯一 active key/kid 与 `/oidc/keys`，不另发第二套 JWKS |
| 会话 | SSO Cookie `iam_sso_session` 默认不设 Domain（`oidc.cookieDomain` 留空 = host-only，登录 UI 与协议端点同 origin）；不通过父域 cookie 在自定义域之间共享登录态，各 Host 各自登录、各自会话；SameSite 默认 Lax、生产 Secure；Redis 会话 TTL + 活跃续期；登出撤销会话与刷新令牌 |
| 域名与 Host | 多 issuer 运行时的 Host→issuer 解析、平台路径白名单、未知 Host 404、client 按 issuer 隔离见下方「7.2 多 issuer 与自定义域名的安全边界」 |
| 审计 | 登录成功/失败、租户切换、操作动作全量写 `iam_audit_log`；登录写 `iam_user_login_log` |
| 中间件 | OIDC 鉴权：无 token 401；**单一 Bearer 通道**（服务账号机器 token 同通道，`Identity.IsMachine`（已验证 `token_profile=resource_client_credentials`）豁免 SSO 会话活性校验）；`/v1/auth/*` 除 `external/exchange` 外拒机器 token（403） |
| 租户隔离 | 见下方「7.1 租户数据隔离（fail-closed）」 |
| MCP 资源授权 | 同意入口严格 CORS/一次性令牌/重放校验、CIMD SSRF 与信任域、loopback、`token_profile` 双向隔离、旧 ID Token/access token 已知缺口、审计摘要见下方「7.3 MCP 资源委托授权安全边界」 |

### 7.1 租户数据隔离（fail-closed）

**机制**：含 `tenant_id` 列的表，其 SELECT/UPDATE/DELETE 由 `pkg/dbclient` 挂载的租户插件（golib `gormplugin`）自动注入 `tenant_id = ?`，条件由**上下文里的租户作用域**决定；不含该列的全局表登记在 `pkg/dbclient/gorm.go` 的 `tenantScopeSkipTables`。

**作用域是一等值**（golib `biz/gcontext`）：`TenantScope{Kind, TenantID}`，`Kind ∈ {Current, Explicit, All}`。

| 声明方式 | 用途 | 写入点 |
|---|---|---|
| `gincontext.SetTenantScope(ctx, gcontext.CurrentScope(tenantID))` | 当前租户（默认） | 认证中间件：`pkg/middleware/oidc_auth.go`（OIDC claims）写一次；服务账号在 `CrossTenantContext` 查 `iam_user` 后立刻 `ExplicitTenantContext`（见 §5.6） |
| `dbclient.ExplicitTenantContext(ctx, tenantID)` | 指定它租户（加入租户、平台侧操作他人租户、新建租户的根部门） | 具名 dao/领域方法内，调用方零判断 |
| `dbclient.CrossTenantContext(ctx)` | 跨全部租户（按 `(issuer, code)` 定位客户端、按邀请码反查、按 `client_id`（`sa_<id>`）查 `iam_user`（token 签发唯一一次）、自然人级全局登出、首次初始化引导 `svcinstall`） | 调用点显式书写并注释理由 |

**fail-closed**：ctx 未声明作用域时，插件拒绝执行 SQL 并返回 `dbclient.ErrTenantScopeMissing`（错误信息含表名与修复指引），**绝不静默放行成跨租户读**。回退开关为 `dbclient.SetMissingTenantScopeMode(dbclient.MissingTenantScopeWarn)`（只告警不拦截）。

**两层载体**：规范存储是**请求上下文**里的类型化作用域（跨 `http.Handler` 的协议层、异步任务同样可见，OIDC provider 的 `op.Storage` 因此零改造）；同一 helper 把当前租户投影到 gin Keys 供 controller/middleware 读取。

**边界约定**：context 只承载横切值（取消/超时、trace、租户作用域、requestID），**身份是业务输入、走 DTO**：

- **controller 是唯一转换点**：`ctx.Request.Context()` 转换一次，此后 service → dao → 第三方一律收纯 `context.Context`；生产引擎不开启 `engine.ContextWithFallback`。
- **身份走 DTO**：controller 用 `identity.OperatorFromGin(ctx)` 填 `req.Operator`（`objidentity.Operator`，字段全 `json:"-"`），service 只读 DTO；没有 DTO 的方法用显式 `operator` 参数。依据 golib `biz/gcontext/README.md`「身份不经过 context」。
- **租户 ID**：service 用 `dbclient.TenantIDFromContext(ctx)` 读当前作用域，不塞进每个 DTO；数据隔离仍由插件按同一份作用域注入，不依赖该返回值。
- **内层零 gin**：service/dao/core/audit 禁止 `*gin.Context`、禁止 import `gincontext` 与 `pkg/identity`（`pkg/dbclient/design_guard_test.go` 三条红线强制）。
- 依据见 [context-and-tenant-scope.md](context-and-tenant-scope.md) 规则 1。

**验收测试**：`pkg/dbclient/tenant_scope_enforcement_test.go` 覆盖「gin ctx 与 `ctx.Request.Context()` 解析逐字节一致」「未声明作用域 fail-closed」「All/Explicit/Current 三类语义」「开关关闭时投影仍生效」「AsyncContext 带走作用域且不继承取消」。

### 7.2 多 issuer 与自定义域名的安全边界

多 issuer 运行时的安全前提是**「issuer 由服务端数据决定，且请求只能落在自己那个 Host 的 issuer 上」**。具体约束：

1. **host-only cookie + 登录 UI 同 origin**：SSO 会话 cookie 的 Domain 留空（`oidc.cookieDomain` 为空），只在签发它的 Host 生效；`/oidc/*` 协议端点与登录页必须同 origin。因此不存在「在平台 Host 登录后自动被某个 D Host 信任」的跨域登录态共享，也不存在父域 cookie 被恶意子域覆盖导致会话投毒的面。`oidc.cookieSameSite` 默认 Lax，生产必须 `cookieSecure=true`。
2. **未知 / 未启用 Host 一律 404，不回退中央**：只有 `status=enable` 的 binding 才能解析出 issuer；active primary 但没有 enable binding、域名处于其它状态、以及完全未知的 Host 全部 404。回退中央会让「打错 Host」变成「在中央 issuer 下登录」，是最容易被利用的一类静默降级。
3. **平台路径白名单**：`kind ≠ platform/central` 的 Host 访问 `/v1/platform/`、`/v1/rp/`、`/install/` 前缀一律 404，D 租户域上不允许出现平台管理面与初始化引导面；`/install/initialize` 另有初始化自锁与限流。
4. **多 issuer 下的 client 隔离**：client 按 `(issuer, code)` 唯一并按 `(issuer, code)` 查询——同一个 `client_id` 字符串在平台与租户可以各有一份互不影响的行；授权码与已消费标记按 issuer 命名空间存取，因此 A issuer 签出的 code 在 B issuer 下无法兑换；refresh token 按 `(issuer, token)` 定位、轮换保持 issuer；会话审计按 `(issuer, session_id)` 唯一。`application_client.issuer` 创建后不可变，普通创建只取请求 ctx 的 issuer、不信任 body，update 不写该列。
5. **issuer 只能来自数据**：D 租户的 issuer 只在 primary activate 时由归一化域名派生并落库（`DeriveIssuer`：恒 `https://`、无端口、无路径后缀差异），运行时从库读取，不按请求 Host 现场拼装——避免「Host 头可控 → issuer 可控 → 令牌 iss 可控」。
6. **登出与撤销按收敛范围执行**：自然人级登出跨全部 issuer/租户；D 租户的 offboard 以 `(tenant, issuer)` 收敛（`RevokeMemberSessionsByIssuer`），不波及其他 issuer；共享租户被挂起时按成员自然人撤销；D Host 不提供跨 issuer 的 `/logoutAll`（返回 110017）。
7. **签发门禁读实体状态**：租户 `IsActive()` 与域名状态在签发前判定（`tenantTokenGate` + 域名 active 才可解析/派生），`domain_epoch` 是域名变更的版本号；运行时没有 host 缓存，因此不存在「缓存旧 issuer 继续签发」的窗口。

### 7.3 MCP 资源委托授权安全边界

**1. 双 profile 的令牌隔离（`token_profile` 双向）**

- 资源 profile 的 access token 固定 `typ=at+jwt`（RFC 9068）；`aud` 恰为唯一资源规范 URI，`iss` 为平台 issuer，`scope` 非空；TTL ≤ 900s；签名复用平台 issuer 的 active key/kid。两个资源 profile：`resource_delegated`（`tenant_id`/`user_id`（租户成员）/`person_id`/`client_id` 非空，`sub=person:`）与 `resource_client_credentials`（`sub=sa:<iam_user.id>` 可解析、`tenant_id`/`client_id` 非空、出现 `person_id` 即拒；**不写 `token_usage`**）。
- 旧 OIDC 登录 access token / ID Token **不携带 `token_profile`**（按 legacy 语义）；服务账号 `client_credentials` token 自 T7 起统一 `token_profile=resource_client_credentials`（`typ=at+jwt`、`sub=sa:<id>`、`tenant_id`/`client_id` 非空、出现 `person_id` 即拒；**不写 `token_usage`**）、固定 900s、无 refresh token。
- `sdk/rp` 的默认 `Verifier` **只接受 legacy**（无 `token_profile`）；看到 `resource_client_credentials` 等非 legacy profile 即拒绝（`ErrTokenProfileMismatch`/`ErrUnknownTokenProfile`），普通 API 调用方需显式 `WithTokenProfiles(legacy, resource_client_credentials)`。MCP 资源必须显式使用 `NewResourceVerifier`（缺省只接受 `resource_delegated`；要接服务账号调用须 `WithAcceptedTokenProfiles(resource_delegated, resource_client_credentials)` 逐资源 opt-in），强制校验 `typ=at+jwt`、`iss`、`aud` 恰等于期望资源、`scope` 非空、各 profile 主体形状，并拒绝未知/缺失/显式空 `token_profile`/`legacy`。**同 issuer、同 aud、同签名密钥也不能让服务账号 token 与用户委托 token 互认**——不能只看 `aud`。
- `client_credentials` 永远走 `ServiceAccountTokenHandler`（即便带 `resource`），其签发的 token 自 T7 起为 `token_profile=resource_client_credentials`；`resource_delegated` 的资源 token 不通过 `client_credentials` 获取。
- **已知缺口**：旧 access token 与 ID Token 都没有 `token_profile`/用途 claim，单靠默认 legacy 策略无法区分二者；旧资源侧必须配置精确 `aud`，不得把 ID Token 送入 access-token 验签入口。彻底区分需引入 `token_use`（未做，见 §8）。ID Token 的 `aud` 仍是客户端，不能当作资源 token。

**2. 同意入口（`/oauth/resource/consent` 与 login-web `/login/consent`）**

- **独立路由、严格 CORS**：不在 `/oidc` 组内，不继承 `/oidc/*` 的动态回显 Origin。仅允许同源（与请求 scheme+host 精确一致）或显式白名单——`oidc.resourceConsentAllowedOrigins` ∪ `oidc.frontendLoginURL` 的 origin（dev 代理 `changeOrigin` 下浏览器 Origin 即 login-web origin）；其他 Origin 的 GET/POST/OPTIONS 一律 403 且不回显 `Access-Control-Allow-Origin`，绝不 `*`。同意入口固定安全头：`Cache-Control: no-store`、`Pragma: no-cache`、`X-Frame-Options: DENY`、`Content-Security-Policy: default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`、`Referrer-Policy: no-referrer`、`X-Content-Type-Options: nosniff`、`Cross-Origin-Resource-Policy: same-origin`。
- **CSRF/来源**：POST 以 `Origin` 为主判定（同源或白名单）；无 `Origin` 时仅当 `Sec-Fetch-Site ∈ {same-origin, none}` 放行，否则拒绝；`Origin: null` 拒绝。
- **一次性同意令牌**：`oauthas:consent:<consentToken>` 默认 5 分钟；GET 只读不消费，POST 用 Redis `GETDEL` 原子消费（已用/过期/重放 → 403 `invalid_consent_token`）；令牌绑定 session / person / tenant / authRequestID / scopes 快照，任一不匹配即拒；授权事务 `oauthas:authreq:<requestID>` 10 分钟。
- **只同意、不扩权**：POST 只接受 `consentToken` + `decision ∈ {approve, deny}`（JSON 或 form，JSON 体 ≤16KiB）；scope、client、tenant 等全部取服务端授权事务快照，页面传入不能扩大授权。approve 前再次实时准入（成员/订阅/应用/资源/scope），事务内行锁 upsert `iam_oauth_grant` 并 `version+1`；deny 不写 grant，返回带 `access_denied`/`state`/`iss` 的继续 URL。
- **不进入 discovery**：同意页面/API 不是 issuer 元数据的一部分，客户端不得从 discovery 发现它。

**3. CIMD（Client ID Metadata Document，共享解析）**

- 仅平台 issuer 启用 CIMD；`client_id` 必须是规范化 `https://` URL：长度 ≤512、无 userinfo/fragment/空白/点段、path 非空且非 `/`；只认 HTTPS。
- **信任域先行**：来源 host 必须命中启用 `iam_oauth_trust_domain(purpose=cimd)`（精确域或 `*.` 通配）；无信任域行默认拒绝。`iam_oauth_trust_domain` 是全局表（无 `tenant_id`）。
- **SSRF 防护**：默认 HTTP 客户端拒绝 loopback/私有/link-local/保留地址（解析后校验并连接已校验 IP）、禁 3xx 重定向；单次抓取 5s 超时、响应体 ≤5 KiB、仅 200、JSON；失败即拒（不回落过期缓存）；成功结果写 `iam_oauth_cimd_client` 缓存 5 分钟，按 `expires_at` GC。元数据被视为不可信文本（展示限长/转义/去 bidi；不能自行授予 scope/resource——许可集合只来自 `iam_api_resource` 目录）。
- **文档最小约束**：`token_endpoint_auth_method=none`（公共客户端，无 secret）、`redirect_uris` 非空且 ≤20 条（https 或严格 loopback http，仅 IP literal `127.0.0.1`/`[::1]`）、`grant_types` 含 `authorization_code`、`response_types` 只允许 `code`、不得声明未受支持的认证方式；资源 profile 下 CIMD 客户端强制 PKCE S256，scope 只能取资源目录启用 scope。
- **旧 OIDC 的 CIMD 显式准入**：除上述共享校验外还必须命中启用 `iam_oauth_cimd_policy`（CIMD URL → 绑定 `application_client`，默认无行即拒）；绑定 client 须 `enable`、`issuer=平台 issuer`、tenant/app 归属合规；有效客户端 = 绑定策略 ∩ CIMD 文档（`redirect_uris`/`grant_types`/`response_types`/allowed scopes 交集；scope = 绑定 `DefaultScopes ∪ 标准 scope` 与文档 scope 的交集；空交集或不能 `code` 即拒）；token 认证方法固定 `none`、强制 PKCE S256；旧 OIDC 的 CIMD refresh token 值带自描述后缀并在刷新/撤销时重新核对 policy 绑定（失败即拒）。**自定义域/D 专用实例不走 CIMD**。

**4. Loopback 与 redirect_uri**

- 资源 profile 的 redirect_uri 先精确匹配（https 或严格 loopback http）；仅**公共客户端**且登记/请求均为严格 loopback IP literal（`http://127.0.0.1[:port]/path`、`http://[::1][:port]/path`）时允许端口变化，scheme/host/`EscapedPath`/`RawQuery` 必须逐字节匹配；`localhost`、其他 127/8、公网 http、通配符、错 path 一律拒绝；`redirect_uri` 长度 ≤2048、禁 userinfo/fragment。
- 授权错误仅在 client 可解析且 `redirect_uri` 通过严格匹配时 3xx 回跳（`error`/`state`/`iss`），否则直接 JSON 错误，不向未登记地址反射。

**5. 密钥与 JWKS**

- 平台 issuer 只有一个 `/oidc/keys` 与一个 key ring（`OIDCStorage.PublishedKeys()`）；MCP 资源 access token 的 `kid` 与旧 OIDC 共用 active key；轮换沿用 `oidc.keys` 多 key 模型，旧 kid 保留至相关 token 过期；只发公钥。D 专用实例/自定义域各自沿用既有 issuer 行为，不新增 `/oauth-as/jwks`。

**6. 审计与凭证最小化**

- MCP 管理/同意/撤销动作写 `iam_audit_log`（`consent.approve`、`consent.deny`、`oauth_grant.revoke`、`oauth_resource.*`、`oauth_scope.*`、`oauth_trust_domain.*`、`oauth_cimd_policy.*`）；`client_id` 列只有 64 字符，CIMD URL 等长 `client_id` 只落 `client_id_hash = sha256(client_id)`（详情可回查 grant），不写原始凭证/授权码/refresh token；`iam_oauth_*` 只存哈希/签名摘要（不存 code/refresh/access 原文）。

**7. 平台资格与开关**

- 资源 profile 与 RFC 8414 只在**非 D 专用实例**（公共 gateway / 平台 issuer）启用；D 专用实例（`dedicatedD` 或 `pinnedTenant` 有效值）与自定义域 Host 不进入资源 profile、不声明 CIMD、不提供同意入口；公共 gateway 的 D Host 仍被 Host 路径白名单拦在 `/.well-known/` 与 `/oauth/resource/consent` 之外。`oidc.resourceProfileEnabled=false` 时资源 authorize/同意/换码按 §5.11 拒绝且不影响旧 OIDC；issuer 级真实能力（RFC 9207）不撤回。

---

## 8. 演进方向

- **部门架构增强**：部门/部门与角色联动、批量导入导出；
- **更多授权类型**：`urn:ietf:params:oauth:grant-type:token-exchange`、jwt-bearer（当前显式拒绝，避免虚假宣称）；
- **MFA**：TOTP/短信二次认证（按租户级配置承载）；
- **准入层后续增强**：① 服务账号 app-bound 资源已在签发时强制 `CheckUsable`（见 §5.6）；② 准入的**到期时间 / 审批流**（当前只有 enable/disable 两态）；③ 目录接口（`/v1/rp/directory/*`）按准入过滤（当前只做应用作用域）；④ 平台侧跨租户的批量准入运维（当前准入的写入口只在租户端，平台侧只回显影响人数）；
- **域名与多 issuer**：域控证明与证书签发的自动化（**TXT 轮询已落地**为后台进程 `apps/domainctl` 推进 `draft→verified`、就绪实测推进 `tls_ready` 回执；ACME 证书签发仍在边缘工具链）、**组织级邮箱域发现已落地为「推荐」**（`pkg/core/persondomain` S10：按可信邮箱验证记录在本请求已合法的成员集合内**标记推荐**租户，绝不缩小候选集合；email 用途域名只登记为域名行、不参与 issuer 派生）、品牌级独立 issuer（同一租户多品牌各自登录/会话）、跨 issuer 的统一登出与中央路由发现、共享域（多租户共用一个登录入口）与 shared→dedicated 的迁移路径、每租户独立签名 keyset；
- **MCP 资源授权增强**：① **单协议引擎收敛**——当前平台 issuer 仍由 `zitadel/oidc`（旧 OIDC）与 `authelia.com/provider/oauth2`（资源 profile）双适配器承载；待单一引擎具备独立受众/多 profile 能力后在门面后收敛，公开 issuer、发现端点、JWKS、令牌 claim 与客户端注册保持不变；② **旧令牌用途区分**——旧 access token / ID Token 都无 `token_profile`，默认 legacy 无法区分；引入 `token_use` 类迁移前旧资源必须配置精确 `aud`（见 §7.3）；③ **多租户资源 profile 选租户入口**——当前默认 `SingleMembershipTenantSelector` 仅在登录人恰一个有效成员租户时自动选定，多租户返回 `login_required`/不猜租户，交互式选租户来源尚未提供；④ **无 SSO 会话的浏览器冷启动**——资源 authorize 在无会话时按 RFC 9207 返回 `login_required` 错误（不设 `LoginURL`、不回退旧 `/login` 页，避免破坏既有登录流），登录页回跳同意页的衔接尚未提供；⑤ 工具级权限/ABAC、动态客户端注册（DCR）与 per-client 同意页 URL 仍属非目标；
- **SCIM 供给**：租户→应用的用户供给协议（准入层落地后它是天然的供给落点）；
- **细粒度授权**：资源级（`resource`/`scope`）的 ABAC 策略引擎；
- **auth 高可用**：共享认证 Redis 已支持多副本，后续补会话一致性看护与优雅降级；
- **前端登录页自定义**：login-web 品牌化、多主题。

---

## 附录 A：域名组合示例（当前支持能力）

以下组合都用域名行/绑定行直接表达「登录在哪里、`iss` 是什么、cookie 落在哪、哪些应用共享登录」。默认 SSO cookie 是 host-only（`oidc.cookieDomain` 留空）；`target` 列是展示用 host，库里存的是同租户 primary 行的 `target_domain_id`。

### A.1 Acme：primary + alias + 多应用不同主域（一个 issuer）

租户 Acme，`isolation_mode=dedicated`。

| 项 | 值 |
|---|---|
| primary（active） | `login.acme.com` |
| `iam_tenant.issuer` | `https://login.acme.com/oidc` |
| 登录页 / 协议端点 | `https://login.acme.com` |
| SSO cookie | host-only `login.acme.com` |
| console binding | `host=login.acme.com`、`kind=tenant`、`status=enable`、`issuer=https://login.acme.com/oidc`、`client_id=tenant_console`、`audience=tenant_console`、`redirect_uri=https://login.acme.com/admin/callback` |

| domain | role | usage | target | 命中行为 |
|---|---|---|---|---|
| `login.acme.com` | primary | login | — | 解析到租户 issuer，正常登录/签发 |
| `sso.acme.com` | alias | login | `login.acme.com` | 302 到 `https://login.acme.com` + 原 path/query（非 GET/HEAD → 405） |

| 应用 | 应用域 | callback | issuer |
|---|---|---|---|
| CRM | `crm.acme.com` | `https://crm.acme.com/auth/callback` | `https://login.acme.com/oidc` |
| HR | `hr.acme.io` | `https://hr.acme.io/auth/callback` | 同上 |
| Billing | `billing.vendor.com` | `https://billing.vendor.com/oidc/callback` | 同上 |

要点：3 个应用分布在 3 个不同主域，但都跳 `login.acme.com`、共享同一个 issuer 与同一套登录态（cookie 在 `login.acme.com`，会话由各应用自己维护）；alias 只做 302，不产生新 issuer、也不需要绑定行。

### A.2 Initech：一租户多应用、不同主域、三个 callback

| 项 | 值 |
|---|---|
| primary（active） | `login.initech.com` |
| issuer | `https://login.initech.com/oidc` |
| alias | `id.initech.com`（target `login.initech.com`） |
| email 域 | `initech.com`（`discovery` + usage=email，纯邮箱域发现，不接 HTTP） |

| 应用 | callback | 注册在 |
|---|---|---|
| CRM | `https://crm.initech.com/auth/callback` | 该应用的 client 的 `redirect_uris` 白名单 |
| HR | `https://hr.initech.io/auth/callback` | 同上 |
| Payroll | `https://payroll.othervendor.com/oidc/callback` | 同上 |

要点：三个应用三个主域、三个 callback，全部在**同一个 issuer** 下注册；`iam_domain` 里只有 Initech 的 `login.initech.com` / `id.initech.com` / `initech.com` 三行，没有按应用建域。

### A.3 纯邮箱域（discovery）：可跳过证书就绪，但不产生新 issuer

纯邮箱域用独立的 `domain_role=discovery`（`domain_usage=email`，不设 `target_domain_id`、不 302）：activate 允许从 `verified` 直接到 `active`（不需要 tls-ready），只启用**邮箱域发现**（S10 推荐的前置），不派生 issuer（issuer 只在 primary 上派生）、不发 binding、不接 HTTP/302。注意它与「alias + login」是两种不同角色——email 用途只允许 discovery 角色（旧的 email-only alias 已由 discovery 取代）。

### A.4 offboard 后同 Host 重新登记

1. `POST /v1/platform/tenants/{tenantID}/offboard`：tenant → `suspended`、issuer 清空、`domain_epoch + 1`、active primary → `disabled`（alias 级联 `disabled`）、binding disable + 软删、`tenant_console` client disable + 软删。
2. `POST /v1/platform/domains/{domainID}/retire`（primary 要求 tenant=`suspended`）：`disabled` → `retired`，写 `retired_at`，host 仍占用。
3. 满 90 天后 `POST /v1/platform/domains/{domainID}/release`（`approvalTicket` 必填）：`retired` → `released`，host 唯一约束解除。
4. 新租户重新登记同一 host：新建 primary（`draft`）+ 新 binding（`draft`），走 verify → tls-ready → activate → enable，issuer 由同一个 host 重新派生（字符串相同，但 `iam_tenant.issuer` 的 dedicated 唯一索引保证不会有两个租户同时持有）。旧租户的域名行保留为 `released` 审计记录。

### A.5 平台中央 host 对照（`localhost:8100`）

| 项 | 值 |
|---|---|
| Host | `localhost:8100`（取 `oidc.issuer` 的 host，**含端口**） |
| issuer | `http://localhost:8100/oidc`（配置值，可 http、可含端口） |
| console binding | `kind=platform`、`status=enable`、`client_id=audience=platform_admin_web`、`tenant_id=平台种子租户 id` |
| 内置 client | `platform_admin_web` / `tenant_admin_web` 都绑平台 issuer |
| 平台路径 | `/v1/platform/`、`/v1/rp/`、`/install/` 放行（kind=platform） |

与 D 租户 Host 的差别：平台 host 由配置派生 issuer、走 `kind=platform` binding；D host 的 issuer 由域名数据派生、走 `kind=tenant` binding 且必须先 enable；同一个 `/v1/platform/` 路径在 D Host 上返回 404。

---

## 附录 B：文档地图

![文档地图](diagrams/doc-map.svg)

- **MCP 用户委托授权**：架构与双 profile 决策见 §2.2、§2.4；数据模型/Redis/路由见 §4.3、§4.4；端到端主链路与准入/同意/撤销见 §5.11；安全边界见 §7.3；演进方向见 §8。API 细节见 [api-reference.md](api-reference.md)；配置项见 [configuration-reference.md](configuration-reference.md)；RP 侧验签（默认 legacy / MCP 显式 `resource_delegated`）见 [sdk/README.md](../../sdk/README.md)。
