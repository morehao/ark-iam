# Ark IAM 系统设计文档

> 本文是 Ark IAM（统一身份认证与访问管理服务）的总体设计文档，涵盖：背景与目标、总体架构（含按 Host 解析 issuer 的多 issuer 运行时）、应用划分、技术栈、数据库设计（含租户自定义域名与控制台 binding）、核心业务流程、新应用接入流程、安全设计与演进方向。
>
> 状态：系统设计单一事实源，描述系统当前就以这种方式运行。｜ 最后更新：2026-11-29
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
| **统一权限模型** | 角色（Role）— 菜单（Menu）；资源级 scope 授权不由 IAM 承载（业务权限点归业务应用，见 §8） |
| **统一登出（SLO）** | 一处登出、处处登出，含标准 Back-Channel Logout |
| **机器凭证** | 支持 API Key / client_credentials 的服务间认证 |
| **可审计** | 登录日志、操作审计日志统一落库 |
| **可扩展** | 支持接入外部身份源（Connector）与第三方应用 |

### 1.3 非目标（当前版本）

- 不做细粒度数据级权限（IAM 只到「角色—菜单」粒度，业务侧细粒度鉴权由业务应用自行实现）；
- 不做完整的 SCIM 用户供给协议（Connector 支持 OIDC/OAuth2 身份源登录）；
- 不做部门架构审批流等 OA 能力；
- 不做按应用、按品牌（branded）划分的 issuer：一个租户只有一个 issuer，多应用/多品牌域通过 alias 或独立租户表达，而不是每应用一个 issuer；
- 不做跨 issuer 的全局登出：D 租户 Host 上的 `/v1/auth/logoutAll` 只返回「不支持」业务码（110017），登出以自然人或 `(tenant, issuer)` 为收敛范围。

---

## 2. 总体架构

### 2.1 架构总览

```mermaid
flowchart TB
    subgraph FE["前端（React 18 + Vite，pnpm monorepo）"]
        LW["login-web :4000<br/>登录门户（非 OIDC Client）"]
        PW["platform-admin-web :4001<br/>平台管理台"]
        TW["tenant-admin-web :4002<br/>租户管理台"]
        OIDCSDK["react-oidc-context / oidc-client-ts<br/>（Authorization Code + PKCE）"]
    end

    subgraph BE["后端（Gin + GORM，Go workspace）"]
        subgraph GATEWAY["gateway :8100（单体聚合部署）"]
            HR["HostResolveMiddleware<br/>（仅 gateway 组合根按 oidc.enableHostBinding 挂载）<br/>平台/中央 Host（oidc.issuer 的 host，如 localhost:8100）<br/>D primary Host（如 login.acme.com）/ alias Host（如 sso.acme.com）<br/>Host → iam_console_binding（enable）→ 未命中再查 iam_domain<br/>→ 写 pkg/oidcctx"]
            AUTH["auth :8081<br/>认证网关 + OIDC Provider"]
            PLAT["platformadmin :8082<br/>平台管理"]
            TENANT["tenantadmin :8083<br/>租户自服务"]
            DIR["DomainDirectory 目录域<br/>（/v1/rp/directory/*）"]
        end
        SDKSERVER["pkg/appassembly 内部装配层<br/>appassembly.New + App.Mount<br/>形态 2：多 app 装配（ark-iam 自身，不对外）"]
        CONTRACT["contract 契约 module<br/>claims / Identity / Verifier·KeySource 接口 / 目录 DTO<br/>（仅 stdlib + jwt）"]
        PKG["pkg 公共层<br/>config / dbclient / middleware / code<br/>model·dao·object / core/&lt;域&gt; / credential<br/>oidckit / identity / sso / audit / seed / testsetup"]
    end

    subgraph INFRA["基础设施"]
        PG[("PostgreSQL<br/>iam 库（主数据 + iam_domain / iam_console_binding）")]
        REDIS[("Redis<br/>SSO 会话 / 授权状态 / 令牌元数据 / SLO 队列")]
        OTLP[("OpenTelemetry Collector<br/>链路追踪")]
    end

    OIDCSDK -->|"/oidc/*"| HR
    LW -->|"POST /oidc/login 等"| HR
    PW -->|"业务请求"| HR
    TW -->|"业务请求"| HR
    HR -->|"命中平台/中央或启用中的租户 Host：协议与认证请求继续"| AUTH
    HR -->|"/v1/platform/*"| PLAT
    HR -->|"/v1/tenant/*"| TENANT
    HR -.->|"alias 命中：302（非 GET/HEAD 405）<br/>未知 Host / 未启用 / 其它域名状态：404"| R["Host 路由层直接返回状态码"]
    AUTH --> PKG
    PLAT --> PKG
    TENANT --> PKG
    DIR --> PKG
    AUTH --> CONTRACT
    PLAT --> CONTRACT
    TENANT --> CONTRACT
    PKG --> CONTRACT
    SDKSERVER -.编排复用各域库.-> AUTH
    SDKSERVER -.编排复用各域库.-> PLAT
    SDKSERVER -.编排复用各域库.-> TENANT
    SDKSERVER -.编排 DomainDirectory.-> DIR
    SDKSERVER --> PKG
    SDKSERVER --> CONTRACT
    PKG --> PG
    PKG --> REDIS
    PKG --> OTLP
```

> **单 issuer 与多 issuer 两种运行时形态**：`auth` / `platformadmin` / `tenantadmin` 作为独立进程运行时是**单 issuer**——issuer 恒取各自 `oidc.issuer` 配置（如 `http://localhost:8081/oidc`），没有任何 Host 解析；只有 `gateway` 聚合进程在 `oidc.enableHostBinding=true` 时于组合根挂上 Host 解析中间件，按请求 Host 选用 D 租户的 issuer（详见 §2.4）。

### 2.2 核心设计决策

| 决策 | 理由 |
|---|---|
| **OIDC 标准协议** | 生态成熟、客户端 SDK 丰富、安全机制经实践检验（见 [sso-oidc-concepts.md](sso-oidc-concepts.md)） |
| **OP（auth）与业务 API（RP）分层** | OP 持有中心会话（Redis），RP 无状态校验令牌，实现请求粒度的"登出即失效" |
| **四应用 + 共享 pkg + contract + pkg/appassembly 内部装配层** | 认证 / 平台管理 / 租户自服务按职责拆分；`gateway` 单体聚合便于单进程部署，也支持分体部署；只读目录能力由 `pkg/appassembly` 的 `DomainDirectory` 域实现（路由在 `/v1/rp/directory/*`，没有独立进程）。各域实现物理归 `apps/*`（可 import 的库包），`pkg/appassembly` 作为其上的内部装配层（**不对外发布**），支持 ark-iam 自身的「多 app 装配」形态；`contract` 为最底层零框架数据契约 module |
| **person + user 两级身份** | person 是跨租户全局身份（用户名/邮箱/手机号全局唯一），user 是租户内成员，天然支持"一人多租户" |
| **JWT Access Token + 短 TTL** | 无状态校验、水平扩展友好；登出失效依赖 SSO 会话活性校验兜底 |
| **Redis 为中心会话存储** | SSO 会话、授权码、令牌元数据、SLO 队列共享同一认证 Redis，支持 auth 多副本 |
| **准入层独立于授权层（`user_application`）** | "能不能进这个应用"与"进去后能做什么"是两件事：租户内存在大量**没有角色概念**的接入应用，若以"有角色"当准入判据，这些应用永远无法只读地授予某个人。因此准入独立成表、成为可用性的唯一事实源，判定式收敛为一条：`application.enable ∧ tenant_application.enable ∧ user_application.enable`（`pkg/core/application`） |
| **按 Host 解析 issuer 的多 issuer 运行时** | 一套代码同时服务平台/中央 issuer 与各 D 租户的自有 issuer：gateway 组合根按 `oidc.enableHostBinding` 挂 Host 解析中间件，每请求解析一次 Host → `iam_console_binding`（只认 `status=enable`）→ 未命中再查 `iam_domain`，把 issuer 写入 `pkg/oidcctx` 作为请求内唯一真源；未命中 enable binding 的 active primary 与完全未知的 Host 一律 404、**不回退中央**，issuer 由数据（active primary 域名行）派生而不是按请求拼装 |
| **issuer 形态固定** | D 租户 issuer 恒为 `https://<primary 域名>/oidc`（固定 https；域名是入库的裸 host 字面量，小写归一，无端口、无路径；唯一实现 `pkg/core/tenantdomain.DeriveIssuer`）；平台/中央 issuer 取 `oidc.issuer` 配置（可 http、可含端口，如 `http://localhost:8100/oidc`）。issuer 是 client、授权码、refresh token、会话审计的隔离维度 |
| **host-only Cookie + 未知 Host 404** | SSO 会话 cookie 不设 Domain（`oidc.cookieDomain` 留空即 host-only），登录 UI 与协议端点必须同 origin；不通过父域 cookie 在自定义域间共享登录态。未知 Host 直接 404，不以中央 issuer 兜底 |
| **业务错误统一 HTTP 200 + 信封 code** | 业务拒绝（租户/D 禁用、D Host 上的跨 issuer 登出、域名状态流转非法等）一律 `gincontext.Fail` 返回 HTTP 200 + 非 0 业务码；只有 Host 路由层直接返回 HTTP 状态码（alias 302、未知/未启用 Host 404、D Host 访问平台路径 404、非 GET/HEAD 访问 alias 405） |

### 2.3 应用内部分层

所有业务应用统一采用 **controller → service →（core）→ dao → model** 分层（`internal/` 目录）：

```mermaid
flowchart TB
    subgraph APP["业务应用（如 platformadmin）"]
        R["router/ 路由注册"]
        C["controller/ctrxxx 控制器<br/>参数绑定、响应封装"]
        S["service/svcxxx 服务层<br/>业务逻辑、事务、审计"]
        CORE["core/&lt;域&gt; 领域层容器<br/>（仅绑定框架/协议的领域逻辑）"]
        DTO["dto/dtoxxx 请求/响应对象"]
    end
    subgraph SHARED["共享层 pkg"]
        D["pkg/dao 数据访问层"]
        M["pkg/model 数据模型"]
        O["pkg/object 领域对象"]
        PC["pkg/core/&lt;域&gt; 可复用领域不变式"]
    end
    R --> C --> S
    S --> CORE
    S --> D
    S --> O
    S --> PC
    C --> DTO
    S --> DTO
    D --> M
```

> `dao/`、`model/`、`object/` **不在应用内**：跨应用共享的实体 / 访问器 / 对象统一在 `pkg/dao`、`pkg/model`、`pkg/object`（模块路径已表达域名，不再套业务域容器）。

- **领域层容器**：绑定框架/协议的领域逻辑放应用内 `internal/core/<域>`（当前仅 auth 的 `internal/core/oidcop`——OP 侧 `op.Storage` 适配 / 协议态 / 持久化 / 客户端适配）；可复用的领域不变式下沉 `pkg/core/<域>`（当前 `person`/`user`/`tenant`/`application`/`menu`/`connector`，以及承载域名 7 态状态机与 D 租户 onboard/offboard 事务编排的 `tenantdomain`），与 `internal/core/<域>` 对称。`core` 只承载领域逻辑，禁止放工具与辅助代码。
- **基础能力**：凭证（口令强度 / 临时口令 / API Key·client secret·refresh token 的生成与摘要）统一在 `pkg/credential`（全系统只允许一份摘要实现）；请求级身份的读写契约在 `pkg/identity`（中间件写、业务/策略层读）；**请求级 issuer 的读写契约在 `pkg/oidcctx`**（入口中间件写、OP/鉴权/`/config.json` 读，缺失即 fail-closed）；OIDC 鉴权中间件在 `pkg/middleware/oidc_auth.go`；RP 侧 OIDC 能力（公钥来源装配 + back-channel logout 接收端）在 `pkg/oidckit`；按 Host 解析 issuer 的运行时在 `pkg/appassembly/hostresolve.go`；内置数据的**一次性**初始化引导在 `pkg/seed.Bootstrap`（触发入口 `apps/auth` 的 `svcinstall`，见 §4.5）；操作审计在 `pkg/audit`；
- 服务层依赖接口 + 构造函数注入，控制器统一 `gincontext.Success/Fail` 返回 `{code, requestID, msg, data}` 信封；
- 数据库访问基于 GORM，事务用 `dbclient.IamDB(ctx).Transaction(...)` 封装。

### 2.4 多 issuer 运行时（按 Host 解析 issuer）

平台/中央与每个 D 租户各自拥有一个 issuer。运行时如何确定「本次请求属于哪个 issuer」由一条链决定：**Host → console binding → 域名 → `pkg/oidcctx` → 各消费方**。

```mermaid
flowchart TB
    REQ["请求到达 gateway"] --> SW{"oidc.enableHostBinding"}
    SW -->|"false（默认）"| STATIC["静态 issuer：oidc.issuer<br/>无 Host 拦截，单 issuer"]
    SW -->|"true"| B["查 iam_console_binding (host, kind)<br/>只认 status=enable"]
    B -->|"命中"| RES["res = {issuer, clientId, audience, kind, tenantId}"]
    B -->|"未命中"| D{"归一化 Host → 查 iam_domain"}
    D -->|"alias + active"| R302["302 到 target primary 域名<br/>保留原 path+query；非 GET/HEAD → 405"]
    D -->|"primary + active（无 enable binding）"| N404["404"]
    D -->|"其它状态 / 完全未知 Host"| N404["404（不回退中央）"]
    RES --> CTX["oidcctx.WithIssuer(请求 ctx)<br/>请求内唯一真源"]
    CTX --> C1["OP：op.IssuerFromRequest → /oidc/* 按请求 issuer<br/>（client 查询、授权码命名空间、会话/refresh 归属）"]
    CTX --> C2["/config.json：binding 的 issuer / clientId 覆盖"]
    CTX --> C3["/v1/{platform,tenant} 鉴权：iss + aud 按请求 issuer / binding.audience"]
    RES --> C4["平台路径白名单：kind ≠ platform/central 时<br/>/v1/platform/、/v1/rp/、/install/ 一律 404"]
```

- **开关与生效范围**：`oidc.enableHostBinding` 默认 `false`。**只有 gateway 聚合进程读取并挂载** `HostResolveMiddleware`（必须在业务路由 Mount 之前），`auth` / `platformadmin` / `tenantadmin` 独立进程既不读该开关、也不做 Host 解析——它们恒为单 issuer。关闭时：全静态 issuer、没有 Host 拦截与 404，`/config.json` 走静态 issuer，鉴权按静态 issuer/aud。开启前提：平台 binding 与内置 client 已由安装页引导写入、目标 D 租户的 binding 已 enable。
- **解析规则**：每请求解析一次（一请求一解析），先读 `iam_console_binding`（跨租户读，**只认 `status=enable`**，`draft`/`disable` 视为未命中）；未命中再按归一化 Host 查 `iam_domain`：`alias + active` → 302 到其 target primary 域名（仅 GET/HEAD，其它方法 405）；`primary + active` 但没有 enable binding → 404（配置缺失，不回退中央）；`disabled`/`retired`/`draft`/`verified`/`tls_ready`/`released` → 404；完全未知 Host → 404。
- **`/config.json`（前端运行期配置的唯一来源）**：`GET /config.json`（根路径）。字段：`issuer`、`apiBase`、`oidcBase`、`installBase`、`loginPath`、`callbackPath`（固定 `/auth/callback`）、`clientId`、`enabledDomains`。其中 `issuer` 按「配置 `oidc.issuer` → 按请求 Host 派生（`{scheme}://{host}/oidc`，host **含端口**，scheme 认 `X-Forwarded-Proto`）→ binding 命中则以 binding 的 `issuer` 覆盖」取值；`clientId` 按请求 `Origin`（其次 `Referer`）的 `scheme://host` 命中平台/租户控制台回调白名单（同一 host 时优先租户控制台），都不命中回退 `platform_admin_web`，binding 命中时再被 binding 的 `client_id` 覆盖。响应回显请求 `Origin`（CORS，仅公开配置、不含密钥）。
- **消费方**：① OIDC provider 的 `op.IssuerFromRequest` 从 `pkg/oidcctx` 取请求 issuer（未命中回退进程静态 issuer），因此 client 归属、授权码、会话与 refresh token 都按请求 issuer 生效；② `/config.json` 在静态 issuer 基础上被 binding 的 `issuer`/`client_id` 覆盖；③ platform/tenant 两组的鉴权中间件用 binding 的 `issuer` 与 `audience` 收紧 iss/aud；④ `kind ≠ platform/central` 的 Host 访问平台专属路径一律 404。
- **issuer 的来源是数据，不是拼装**：D 租户的 issuer 只在 primary 域名 activate 时由 `DeriveIssuer` 从归一化 host 派生并写库；运行时按库里的 issuer 使用，不从请求 Host 现场构造。
- **解析与签发每次都读库**：Host 解析与签发门禁每次直查 DB，不设 host 路由缓存；`iam_tenant.domain_epoch` 是「域名/issuer 变更」的版本号（域名写动作与 issuer 变更同事务 +1），用于标识该租户域名配置的变更序号。

---

## 3. 应用划分与技术栈

### 3.1 后端应用

| 应用 | 服务标识 | 独立端口 | 职责 | 主要领域 |
|---|---|---|---|---|
| **auth** | `auth` | 8081 | 认证网关：登录 / 注册 / 令牌 / OIDC Provider / SSO / SLO / Connector / **系统初始化引导（`/install/*`，R3 专用前缀）**；自助注册与建租户收口在 `/oidc/registerPerson` + `/oidc/createTenant`。**独立进程恒为单 issuer**：issuer 取 `oidc.issuer`，不做 Host 解析 | person、user（成员）、tenant_invite、refresh_token、session、connector、user_identity |
| **platformadmin** | `platform` | 8082 | 平台管理：租户（建租户时自动创建内置管理员、可重置其口令；D 租户另有 offboard）/ 菜单 / 应用 / OAuth 客户端 / **域名（7 态动作端点）** / **console binding（enable/disable）** / 租户应用 / 审计；**不提供 users / roles / api-keys 接口**（用户与角色管理全在租户端） | tenant、domain、console_binding、menu、application、application_client、tenant_application、audit_log |
| **tenantadmin** | `tenant` | 8083 | 租户自服务：部门架构 / 用户与角色 / 服务账号 / 加入邀请 / API 密钥 / 租户菜单 / **应用准入（成员 × 应用）**。**独立进程恒为单 issuer** | department、department_user、user、tenant_invite、role、api_key、user_application |
| **gateway** | 聚合 | 8100 | 单体聚合部署，挂载 auth + platformadmin + tenantadmin + 目录域（`DomainDirectory`）；`oidc.issuer` 取本进程地址（如 `http://localhost:8100/oidc`）。**只有它在 `oidc.enableHostBinding=true` 时挂 Host 解析中间件，按请求 Host 选用 D 租户 issuer（多 issuer）** | 无独立业务 |

> 只读目录 API（`/v1/rp/directory/*`，服务标识段 `rp`）由 `pkg/appassembly` 的 `DomainDirectory` 域实现：`gateway` 全量挂载（`Domains=nil`）时经 `app.MountDirectory` 挂到 `/v1/rp`；没有独立的目录进程。

> 各应用通过 `ginserver.NewRouterGroups(engine, "<服务标识>", ...)` 注册前缀，业务路由形如 `/v1/{auth|platform|tenant}/...`；OIDC 协议端点固定挂在 `/oidc/*`，初始化引导固定挂在 `/install/*`——两者都是 **R3 专用前缀**（标准协议 / 自举入口），不走业务路由规范。未初始化时 `pkg/middleware.BootstrapGuard` 会把业务端点拦成 HTTP 409（错误码 `107004`），只放行 `/install` 与 `/oidc` 的健康/发现/登出端点。

### 3.1.1 pkg/appassembly 内部装配层与 apps 各域库

域实现物理归 `apps`：`apps/{auth,platformadmin,tenantadmin}` 是**可 import 的库包**（各带 `cmd/` 进程入口，保留分体部署），`apps/gateway` 是纯 `cmd/main` 聚合器。内部包 `pkg/appassembly`（`github.com/morehao/ark-iam/pkg/appassembly`，`package appassembly`）是在其上的**内部装配层**，把各域库装配为可实例化、可按域组合的对象，用于 ark-iam 自身的「多 app 装配」形态 2；两种形态共用同一份域实现。`pkg/appassembly` **不对外发布**，外部业务应用无法 `go get` 内嵌（外部接入走形态 1 `sdk/rp`）。装配实现（`import apps/* + pkg`）即在本包内：

| 使用者 | 形态 | 装配方式 |
|---|---|---|
| `apps/gateway` | 形态 1 单独部署（全量域 + 外置前端） | `appassembly.New(全量 Domains) + App.Mount + App.MountDirectory`；目录域复用 `App.KeySource()` 本地验签；`oidc.enableHostBinding=true` 时在 `Mount` 之前先 `MountHostResolver`（按 Host 解析 issuer） |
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
| 后端框架 | Gin + GORM + Go workspace（根 `go.work`，7 个模块：4 个应用 `apps/{auth,platformadmin,tenantadmin,gateway}` + `pkg` + `sdk` + `contract`；目录域 `/v1/rp/directory/*` 由 `pkg/appassembly` 的 `DomainDirectory` 实现，没有独立进程） |
| OIDC Provider | [zitadel/oidc/v3](https://github.com/zitadel/oidc)（`op` 包） |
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
- **字典值全部声明为具名类型 + 常量**（如 `TenantStatus`、`AppSource`、`RoleSource`、`AdminType`、`DeptUserRelationType`），实体/DAO/DTO/service 全链路复用该类型与常量，禁止硬编码字符串与 `string(x)` 强转；非法取值校验归 service 入口；
- **布尔语义一律用枚举表达**：表达字典语义的开/关列（`...Flag` / `...Policy`，如 `menu.hidden`、`application.allow_join_by_invite`、`application_client.require_pkce`、`connector.allow_account_link`）一律是 `varchar(16)` + 具名类型 + `enable`/`disable` 常量，禁止 Go `bool`、禁止 `0/1`、禁止真值判断（比较必须写 `== XxxEnable`，`'disable'` 是非空字符串、真值恒为 true）；
- **JSON 列必须显式化**：列一律 `type:json` 且 `serializer:json` + **具名载具类型**（如 `RoleTemplateItemList`、`ConnectorConfig`、`RedirectURIList`），禁止 `datatypes.JSON`、`json.RawMessage`、`[]byte`、`map[string]any`、`any` 承载；写路径只允许 `Create(entity)` 与 `pkg/dao.UpdateFields`（`Select(fields).Updates(entity)`），**禁止** `UpdateMap`、`Update("col", v)`、`UpdateColumn` 写 JSON 列（它们绕过 serializer，会静默写入脏值）；nil 切片入库前归一为空切片；
- 关联表（多对多）独立建表：`user_role`、`role_menu`、`department_user`；
- **唯一性一律用部分唯一索引表达**（`WHERE deleted_at IS NULL`，软删后可重建同名记录）：GORM AutoMigrate 不支持部分索引，事实源是 `pkg/model/automigrate.go` 的幂等 DDL。多 issuer 相关的唯一性都带作用域——域名 host（排除 `released`）、每租户至多一个 active primary、`iam_application_client (issuer, code)`、`iam_console_binding (host, kind)`、`iam_session (issuer, session_id)`、`iam_tenant.issuer`（仅 dedicated 且非空）；
- 令牌/密钥类敏感字段只存**哈希**（`refresh_token.token`、`application_client_secret.value_hash`、`api_key.key_hash`）；
- 空值可空标识字段存 `NULL`（`person.username/primary_email/primary_phone` 均为可空指针，配唯一索引），避免唯一索引撞空串；可空时间一律用 `*time.Time`（无值即 `NULL`），禁止 `sql.NullTime` 等 `database/sql` 可空包装类型；
- **Schema 按新项目处理**：`AutoMigrate` 只新增缺失的表/列/索引，**不删不改**既有结构；列/表下线即彻底删代码，旧库残留列属预期，处置方式是删库重建（见 §4.5、[run-and-deploy.md](run-and-deploy.md)）。

### 4.2 ER 图

> 图中实体名即**物理表名**（统一 `iam_` 前缀；`user` 是例外——物理表名就是 `user`，PG 保留字，按方言引用）。正文叙述为可读性沿用去掉 `iam_` 前缀的逻辑名（如 `domain` 即 `iam_domain`、`console_binding` 即 `iam_console_binding`、`session` 即 `iam_session`），二者指向同一张表。所有表主键统一为 `varchar(36)` UUID v7（`gormdao.BaseEntity.StringID`），下图不再逐表标注类型细节；`created_at/updated_at/deleted_at` 为所有表共有（`gormdao.BaseEntity`），图中省略；`created_by/updated_by/deleted_by` 只在显式声明这几列的表上出现（本图中 `iam_domain` 三列齐全，`iam_console_binding` 只有 `created_by`/`updated_by`）。`user.user_id` 与 `iam_department_user.user_id`、`iam_user_role.user_id`、`iam_user_application.user_id`、`iam_api_key.owner_user_id` 指向的都是 `user`（**准入的主体是租户账号，不是自然人**：同一自然人在两个租户里的准入互不相干）。
>
> 多 issuer 相关的四张表在三处细节上不同于普通租户表：`iam_domain` 的 `domain` 是唯一键（部分唯一，排除 `released`），`alias` 行经 `target_domain_id` 指向同租户的 `primary` 行；`iam_console_binding` 的 `tenant_id` 是**真实租户 id**（平台行写平台种子租户 `t_platform` 的 id，不用字面量 `platform`），`(host, kind)` 唯一；`iam_session` 以 `(issuer, session_id)` 唯一、`iam_refresh_token` 以 `(issuer, token)` 定位；`iam_application_client` 以 `(issuer, code)` 唯一。`iam_domain` 与 `iam_console_binding` 都保留 `tenant_id` 列但读取走**跨租户作用域**、写入走该行自身租户的显式作用域（见 §7.1）。

```mermaid
erDiagram
    iam_tenant ||--o{ user : "1:N 成员"
    iam_person ||--o{ user : "1:N 成员"
    iam_tenant ||--o{ iam_tenant_invite : "1:N 加入邀请"
    iam_tenant ||--o{ iam_tenant_application : "1:N 开通"
    iam_application ||--o{ iam_tenant_application : "1:N"
    user ||--o{ iam_user_application : "1:N 准入"
    iam_application ||--o{ iam_user_application : "1:N 准入"
    iam_application ||--o{ iam_application_client : "1:N"
    iam_application_client ||--o{ iam_application_client_secret : "1:N"
    iam_tenant ||--o{ iam_department : "1:N 部门树(parent_id 自引用)"
    iam_department ||--o{ iam_department_user : "1:N 关系(primary/secondary/leader)"
    user ||--o{ iam_department_user : "1:N"
    iam_tenant ||--o{ iam_role : "1:N"
    iam_application ||--o{ iam_role : "1:N 作用域"
    user ||--o{ iam_user_role : "1:N"
    iam_role ||--o{ iam_user_role : "1:N"
    iam_role ||--o{ iam_role_menu : "1:N"
    iam_menu ||--o{ iam_role_menu : "1:N"
    iam_application ||--o{ iam_menu : "1:N"
    iam_connector ||--o{ iam_user_identity : "1:N"
    iam_tenant ||--o{ iam_connector : "0:N 默认落租户(default_tenant_id)"
    iam_person ||--o{ iam_user_identity : "1:N"
    iam_tenant ||--o{ iam_domain : "1:N 域名（primary/alias；alias 经 target_domain_id 指向同租户 primary）"
    iam_tenant ||--o{ iam_console_binding : "1:N Host 绑定（平台行归属平台租户）"
    iam_tenant ||--o{ iam_api_key : "1:N"
    user ||--o{ iam_api_key : "1:N 归属主体"
    iam_person ||--o{ iam_refresh_token : "1:N"
    iam_person ||--o{ iam_session : "1:N"
    iam_person ||--o{ iam_user_login_log : "1:N"
    iam_tenant ||--o{ iam_audit_log : "1:N"

    iam_tenant {
        string id PK "UUID v7"
        string code "租户编码 t_<12位hex>，服务端生成，创建后不可改；未删除行内唯一"
        string name
        string type "customer 客户 / platform 平台（分类标识，不参与隔离判定）"
        string status "provisioning 建租中（不可签发）/ active 可服务 / suspended 已挂起（offboard 后）"
        string isolation_mode "dedicated 专属（自定义域 + 独立 issuer）/ shared 共享（中央 issuer）"
        string issuer "D 租户的派生缓存 issuer（事实源为 active primary 域）；dedicated 且非空时唯一"
        bigint domain_epoch "域名/issuer 变更版本号（写动作同事务 +1）"
        string tag
        string db_user
    }
    iam_person {
        string id PK "UUID v7"
        string username UK "全局用户名，可空"
        string primary_email UK "主要邮箱，可空"
        string primary_phone UK "主要手机号，可空"
        string password_encrypted "bcrypt 哈希"
        string password_method "bcrypt"
        string password_status "normal 正常 / must_change 必须先改密（PasswordStatus）"
        string name "姓名"
        string avatar
        string status "active 正常 / suspended 挂起（PersonStatus）"
        datetime last_sign_in_at
    }
    user {
        string id PK "UUID v7（领域实体 UserEntity；物理表名 user 为 PG 保留字，按方言引用）"
        string tenant_id FK
        string person_id FK "服务账号(machine)恒空"
        string user_type "member 真实用户 / machine 服务账号"
        string source "builtin 内置 / manual 手动"
        string name "租户内姓名 / 服务账号名称"
        string description "描述(服务账号用途等)"
        string avatar
        string status "active 正常 / suspended 挂起（UserStatus）"
        string owner_type "owner 租户拥有者 / normal 普通成员（OwnerType）"
        datetime joined_at
        datetime last_sign_in_at
    }
    iam_tenant_invite {
        string id PK "UUID v7"
        string tenant_id FK
        string code "邀请码"
        string status "pending/accepted/revoked"
        datetime expires_at "空为永久"
    }
    iam_application {
        string id PK "UUID v7"
        string code UK "应用编码（可改）"
        string seed_key "种子身份键（内置应用；控制台不可见不可写）"
        string name
        string description
        string logo_url
        string homepage_url
        string source "builtin/first_party/third_party"
        string status "enable/disable"
        int sort
        string allow_person_create_tenant "enable/disable（AppPersonCreateTenantPolicy）"
        string allow_join_by_invite "enable/disable（AppJoinByInvitePolicy）"
        json role_template "应用角色模板：[{code,name}]，具名类型 RoleTemplateItemList（serializer:json），开通应用时物化到各租户"
    }
    iam_application_client {
        string id PK "UUID v7"
        string tenant_id FK
        string app_id FK
        string code "= OIDC client_id（仅小写字母与下划线，创建时必填）；唯一键为 (issuer, code)"
        string issuer "所属 issuer（平台 client=平台 issuer，D client=D issuer）；创建后不可变"
        string name
        json redirect_uris
        json post_logout_redirect_uris
        string back_channel_logout_uri
        json grant_types
        json response_types
        string token_endpoint_auth_method "client_secret_basic/client_secret_post/none"
        json allowed_origins
        string require_pkce "enable/disable（ClientPKCEPolicy）"
        string require_auth_time "enable/disable（ClientAuthTimeClaimPolicy）"
        json default_scopes
        bigint access_token_ttl "秒"
        bigint refresh_token_ttl "秒"
        string source "builtin/first_party/third_party"
        string status "enable/disable"
    }
    iam_application_client_secret {
        string id PK "UUID v7"
        string application_client_id FK
        string name
        string value_hash "密钥哈希"
        string value_prefix
        datetime expired_at
        datetime revoked_at
    }
    iam_tenant_application {
        string id PK "UUID v7"
        string tenant_id FK
        string app_id FK
        string status "enable/disable"
    }
    iam_user_application {
        string id PK "UUID v7"
        string tenant_id FK
        string user_id FK "user.id（成员/服务账号）"
        string app_id FK
        string status "enable/disable（撤销=disable，行保留）"
        string source "manual/role/provision"
    }
    iam_department {
        string id PK "UUID v7"
        string tenant_id FK
        string parent_id "父节点(空为根)"
        string dept_path "祖先链(含自身)"
        int dept_depth "深度(根=1)"
        string name "部门仅有名称，无业务编码"
        int sort
        string status "enable/disable"
    }
    iam_department_user {
        string id PK "UUID v7"
        string tenant_id FK
        string department_id FK
        string user_id FK
        string relation_type "primary/secondary/leader"
    }
    iam_role {
        string id PK "UUID v7"
        string tenant_id FK
        string app_id FK "作用域：租户内按应用"
        string code "跨系统授权契约值（OIDC groups 取值）；仅产品锚点与应用角色模板物化的角色非空"
        string name "应用内唯一"
        string description
        string source "builtin 内置 / custom 自定义"
        string admin_type "admin 管理员 / normal 普通"
    }
    iam_menu {
        string id PK "UUID v7"
        string app_id FK "归属应用（可改；种子按 seed_key 认行）"
        string parent_id
        string name
        string code "菜单编码（可改）"
        string seed_key "种子身份键（内置菜单；控制台不可见不可写）"
        string path
        string icon
        int sort
        string type "directory/menu/button"
        string visibility "public/member/admin"
        string component
        string redirect
        string hidden "enable/disable（MenuHiddenFlag）"
        string external_link "enable/disable（MenuExternalLinkFlag）"
        string keep_alive "enable/disable（MenuKeepAliveFlag）"
        string status "enable/disable"
    }
    iam_user_role {
        string id PK "UUID v7"
        string tenant_id FK
        string user_id FK
        string role_id FK
    }
    iam_role_menu {
        string id PK "UUID v7"
        string tenant_id FK
        string role_id FK
        string menu_id FK
    }
    iam_connector {
        string id PK "UUID v7"
        string tenant_id FK
        string name
        string display_name
        string protocol "OIDC/OAuth2"
        string provider
        string status "enable/disable"
        string allow_auto_create_user "enable/disable（ConnectorAutoCreateUserFlag）"
        string allow_account_link "enable/disable（ConnectorAccountLinkFlag）"
        string sync_profile "enable/disable（ConnectorSyncProfileFlag）"
        string enable_token_storage "enable/disable（ConnectorTokenStorageFlag）"
        json config "连接器配置"
        json claim_mapping "声明映射"
        json domain_policy "域策略"
    }
    iam_user_identity {
        string id PK "UUID v7"
        string person_id FK
        string connector_id FK
        string provider
        string issuer
        string external_subject "外部主体标识"
        json detail "具名类型 UserIdentityDetail（serializer:json）"
    }
    iam_domain {
        string id PK "UUID v7"
        string tenant_id FK "域名归属租户（所有读写按该租户作用域）"
        string domain "裸 host 字面量（小写归一，无 scheme/端口/路径）；非 released 行内唯一"
        string domain_role "primary 主域（issuer 来源）/ alias 别名（302 到 primary）"
        string domain_usage "login 登录宿主 / email 邮箱域 / both 两者"
        string target_domain_id "alias 的目标 primary 行 id（同租户）"
        string status "draft/verified/tls_ready/active/disabled/retired/released"
        string verification_method "manual 人工留证 / dns_txt DNS TXT 挑战"
        string verification_token "DNS TXT 挑战值"
        datetime verified_at "域控证明时间"
        datetime tls_ready_at "证书就绪时间"
        datetime retired_at "退役时间（release 的 90 天隔离期起点）"
        datetime released_at "释放时间（终态，host 可重新登记）"
        string release_approval "正式 release 的审批单号（取消未上线域名不写）"
        string retire_reason "退役原因/审批单"
        string created_by
        string updated_by
        string deleted_by
    }
    iam_console_binding {
        string id PK "UUID v7"
        string host "归一化 Host（裸域名或 host:port）；同 Host 可各有一行 platform/tenant"
        string tenant_id FK "该 Host 的真实租户 id；平台行=平台种子租户 t_platform 的 id"
        string issuer "该 Host 使用的 issuer"
        string client_id "该 Host 控制台的 OIDC client_id"
        string audience "该 Host 业务 API 的 aud"
        string redirect_uri "该 Host 控制台的回调地址"
        string kind "platform 平台 / tenant D 租户 / central 中央"
        string status "draft 建租中（不对外）/ enable 可用 / disable 停用"
        string created_by
        string updated_by
    }
    iam_api_key {
        string id PK "UUID v7"
        string tenant_id FK
        string owner_user_id FK "归属主体：服务账号(machine)"
        string name
        string key_hash "SHA-256 哈希"
        string key_prefix "明文前 7 位，仅列表展示"
        datetime expired_at
        datetime revoked_at
    }
    iam_refresh_token {
        string id PK "UUID v7"
        string person_id FK
        string tenant_id FK
        string issuer "所属 issuer（定位键 (issuer, token)）"
        string user_id FK
        string application_client_id FK
        string session_id "SSO 会话 ID"
        string token "SHA-256 哈希"
        json scopes
        json amr "认证方法引用"
        datetime auth_time "原始认证时间"
        string client_type
        string client_ip
        string user_agent
        datetime expired_at
        datetime revoked_at
        datetime last_rotated_at
    }
    iam_session {
        string id PK "UUID v7（只追加审计表，无状态流转）"
        string person_id FK
        string session_id "SSO 会话 id（唯一键为 (issuer, session_id)）"
        string issuer "所属 issuer"
        string tenant_id FK
        string client_ip
        string user_agent
        datetime login_time
    }
    iam_user_login_log {
        string id PK "UUID v7"
        string person_id FK
        string tenant_id FK
        string user_id FK
        string login_type "password 等"
        string login_ip
        string user_agent
        datetime login_time
    }
    iam_audit_log {
        string id PK "UUID v7"
        string actor_person_id FK
        string actor_user_id FK
        string tenant_id FK
        string client_id
        string action "动作标识（model.AuditAction*）"
        string target_type
        string target_id
        string result "success/failure"
        string ip
        string user_agent
        text detail
    }
```

### 4.3 表说明（按业务域）

#### 身份域（跨租户）

| 表 | 说明 |
|---|---|
| `iam_person` | **自然人**：全局唯一身份。username / primary_email / primary_phone 可空且全局唯一（NULL 不撞唯一索引）；密码 bcrypt 哈希；`password_status`（`PasswordStatus`：normal/must_change）标识"临时密码 / 被重置后必须先改密"（登录链路据此拦截）；`status`（`PersonStatus`：active/suspended）全局挂起 |
| `user` | **租户账号**（领域实体 `UserEntity`，物理表名 `"user"`：`user` 是 PG 保留字）：member=真实用户（person × tenant 成员记录，可登录/入部门）；machine=服务账号（`person_id` 恒空，不可登录/无自然人/不可任部门负责人，但**从属部门**：主部门 primary 必填 + 参与部门 secondary 可多条，仅作角色主体与 API Key 归属）；`source` 区分 builtin（随租户创建由系统生成：平台建租户的管理员 / 自助开通租户的 owner / 首次引导写入的内置管理员）与 manual；`owner_type`（`OwnerType`：owner/normal）仅真实用户可持有；租户内资料仅 name/description/avatar |
| `iam_user_identity` | 外部身份关联：person 在外部 IdP（Connector）的身份映射，`external_subject` 为外部主体标识 |
| `iam_user_login_log` | 登录日志：记录每次登录的时间/IP/UA/类型 |

#### 租户域

| 表 | 说明 |
|---|---|
| `iam_tenant` | 租户：`type` 分 customer/platform（分类标识，不参与隔离判定）；`code` 由服务端自动生成（`t_<12 位随机 hex>`，首次引导写入的平台租户固定为 `t_platform`），创建后不可改、未删除行内唯一；`status` 三值（`TenantStatus`：`provisioning` 建租中不可签发 / `active` 可服务 / `suspended` 已挂起）——`IsActive()` **只认 `active`**，登录租户列表、令牌签发、API Key 鉴权均按它 fail-closed，且是字段权威矩阵里的 `immutable`（平台租户被挂起会整栈失联，控制台拒写）；`isolation_mode`（`TenantIsolationMode`：`dedicated` 专属 = 自定义域 + 独立 issuer / `shared` 共享 = 中央 issuer）只在建租时写入，通用控制台 PUT 不可改；`issuer` 是 D 租户的**派生缓存**（事实源是 `iam_domain` 的 active primary 行），平台/共享租户为空；`domain_epoch` 是域名/issuer 变更版本号 |
| `iam_tenant_invite` | 加入邀请：通道 B 的凭据，`code` 邀请码 + `status`（pending/accepted/revoked）+ 可空 `expires_at` |
| `iam_tenant_application` | **订阅层**：租户-应用开通关系，`status` 开通状态（无 `config` / `granted_scope` 通用 JSON 列）。订阅是**准入的上界**：订阅不满足时该应用下的准入必然无效，但准入行**不做级联删除**（重新订阅即恢复，见权限域 `iam_user_application` 与 §5.4） |
| `iam_domain` | **域名（Host → 租户 → issuer 的事实源）**：`domain` 是裸 host 字面量（入库只做去空白 + 小写归一，不剥离 scheme/端口/路径——调用方须传裸 host；国际化域名按其 punycode 形式传入）；`domain_role` 为 `primary` 主域（issuer 来源，每租户至多一个 active）或 `alias` 别名（经 `target_domain_id` 指向同租户 primary，命中即 302，不签 token）；`domain_usage` 为 `login` 登录宿主 / `email` 邮箱域 / `both`（primary 只能 login/both；email-only alias 允许从 `verified` 直接 active、跳过 tls_ready）；`status` 是单一状态机 7 态（`draft` → `verified` → `tls_ready` → `active` → `disabled` → `retired` → `released`，`active` 是唯一可用态，`retired` 作为墓碑仍占 host，`released` 为终态可重新登记）；`verification_method`（manual/dns_txt）与 `verification_token`、`verified_at`、`tls_ready_at`、`retired_at`、`released_at`、`release_approval`（正式 release 的审批单号）、`retire_reason` 记录每次流转的留证。**租户作用域**：本表含 `tenant_id` 但**不**登记 `tenantScopeSkipTables`，读取一律显式声明作用域（`ExplicitTenantContext` / `CrossTenantContext`），写入用该行自身租户的显式作用域——`tenant_id` 表达「域名归谁」，与「谁在操作」无关；唯一约束与索引语义见本节末「关键唯一约束与索引（多 issuer）」 |
| `iam_console_binding` | **Host → 租户/issuer/client/audience 的绑定事实源**（`/config.json`、鉴权中间件、back-channel 读同一份）：`host` 为归一化 Host（可含端口）、`tenant_id` 是该 Host 的**真实租户 id**（平台行写平台种子租户 `t_platform` 的 id，不用字面量 `platform`）、`issuer`/`client_id`/`audience`/`redirect_uri` 是该 Host 用来服务 OIDC 的参数、`kind`（`ConsoleBindingKind`：`platform` 平台控制台 / `tenant` D 租户控制台 / `central` 中央入口；`central` 与 `platform` 一样放行平台专属路径）、`status`（`ConsoleBindingStatus`：`draft` 建租中不对外 / `enable` 可用 / `disable` 停用）、`created_by`/`updated_by` 为操作人审计列。`(host, kind)` 唯一（未删除行），因此同一 Host 可同时有 platform 与 tenant 两行；读取用 `CrossTenantContext`、写入用 `ExplicitTenantContext(binding.tenant_id)` |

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

> 业务权限点不由 IAM 承载：schema 里没有 `scope` / `resource` / `role_scope` 与 `system`（冗余配置）表，`AutoMigrate` 不创建，代码全仓零引用。

#### 应用与客户端域（OIDC）

| 表 | 说明 |
|---|---|
| `iam_application` | 业务应用定义：编码/名称/描述/来源（`source`：builtin/first_party/third_party）/状态/排序/两个**入口策略**具名枚举开关列（`allow_person_create_tenant` 通道 A：`AppPersonCreateTenantPolicy`、`allow_join_by_invite` 通道 B：`AppJoinByInvitePolicy`，取值 enable/disable；NULL ≡ disable，判定见 §5.1）/`seed_key`（内置应用的种子身份键）/`role_template`（**应用角色模板**：`RoleTemplateItemList`（`[{code,name}]`，`serializer:json`），本应用对外的契约角色清单，见 §5.4；平台侧维护，`create_only`）/**归属** `owner_type`（`AppOwnerType`：platform/tenant）+ `owner_tenant_id`（归属租户 id，`owner_type=tenant` 时非空；内置应用归属平台租户 `t_platform`）——决定**菜单维护权**：只有归属租户能维护该应用菜单，两列均 immutable（见 §4.5）。控制台只能创建 `third_party`（归属租户由创建入参指定） |
| `iam_application_client` | **OAuth/OIDC 客户端**：`code` 即 `client_id`（创建时必填，`^[a-z][a-z_]*$`：小写字母开头，仅小写字母与下划线）、`app_id` 归属、**`issuer` 所属 issuer**（平台 client 绑平台 issuer、D client 绑 D issuer；**创建后不可变**，update 不写该列）、redirect_uris / post_logout_redirect_uris、grant_types、token_endpoint_auth_method、`require_pkce`/`require_auth_time`（`ClientPKCEPolicy`/`ClientAuthTimeClaimPolicy`，enable/disable）、令牌 TTL、来源（`source`）。唯一键是 **`(issuer, code)`**（未删除行）——同一个 `client_id` 可以在不同 issuer 下并存，因此 issuer 是 client 的隔离维度；内置的 `platform_admin_web` / `tenant_admin_web` 绑平台 issuer，D 租户控制台的 client 是 `tenant_console`（primary activate 同事务创建，绑该租户 issuer） |
| `iam_application_client_secret` | 客户端密钥：只存哈希（`value_hash`）+ 前缀（`value_prefix`），支持过期/吊销 |
| `iam_api_key` | API Key 机器凭证：只存哈希（`key_hash`）+ 前缀（`key_prefix`，明文前 7 位，仅列表展示），支持过期/吊销；`owner_user_id` 归属**服务账号**，鉴权按归属服务账号注入身份；明文仅创建时展示一次，管理在租户端（需系统管理能力） |

#### 会话与审计域

| 表 | 说明 |
|---|---|
| `iam_refresh_token` | 刷新令牌：SHA-256 哈希存储；承载 `issuer`/`tenant_id`/`user_id`/`session_id`，还原 scope/amr/auth_time；轮换与吊销字段。**按 `(issuer, token)` 定位**（索引 `iam_idx_refresh_issuer_token`），轮换保持 issuer；按 issuer 撤销时只影响该 issuer 的行 |
| `iam_session` | 会话审计：SSO 会话落库记录，**唯一键为 `(issuer, session_id)`**（同一 session id 可在不同 issuer 下各有一行）。**只追加、无状态列**——撤销时间由 `refresh_token.revoked_at` 承担 |
| `iam_audit_log` | 操作审计：动作、目标、结果、IP/UA、详情 |

> 注：SSO 会话的**活体数据**存 Redis（`iam:oidc:sso_session:*`、`iam:oidc:sso_user_sessions:*`），`session` 表是审计落库；`refresh_token` 与 `session` 通过 `session_id` 关联。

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
| `iam:connector:state:` | String | Connector 外部 IdP 授权 state |
| `iam:login_fail:` / `iam:login_lock:` | String / 计数器 | 登录失败次数与锁定时长（`security.login` 配置） |

> 授权码与已消费标记的 key 直接拼入 issuer（`authCodeKeyIssuer` / `spentCodeKeyIssuer`），这是「同一 `code` 串在不同 issuer 之间不可兑换」的运行时隔离手段之一；另一半是 client 查询按 `(issuer, code)` 定位（见 §4.3）。授权码兑换时按**本次请求的 issuer**（`pkg/oidcctx`）取 key，因此授权码跨 issuer 天然失效。

### 4.5 种子数据与字段权威（single writer per field）

`pkg/seed` 的**唯一写通道是 `Bootstrap`**：它只在「库尚未初始化」时执行一次，由安装页 `POST /install/initialize`（`apps/auth` 的 `/install/*`，见 §3.1）触发，为内置租户 / 根部门 / 两个内置应用（`platform_admin`、`tenant_admin`）/ 两个内置 OAuth 客户端 / **平台 Host 的 console binding** / 菜单 / 角色 / 租户应用开通 / 内置管理员（person + user + 部门关系 + 角色 + **该租户全部订阅应用的准入行**）**一次性**写入初值，并把本次创建明细写进 `Report`（仅用于本次引导的日志核对、不落库；创建动作统一记为 `created`）。**启动期不写任何数据**：`AutoMigrate`（`model.AutoMigrateAll`）只建表，`pkg/seed` 另两个公开函数 `IsInitialized` / `SchemaReady` 只读。初始化在**单个事务**内完成——页面上的三步只是 UI 分步，后端没有分步端点，否则"第一步成功、第二步失败"会留下一个没有管理员的租户且无恢复路径；多副本并发由 Postgres 事务级 advisory lock 串行化（`lockSeed`）。是否已初始化以**平台租户行**为准（`IsInitialized` 查 `model.SeedPlatformTenantCode` = `t_platform`），不依赖任何进程内缓存，因此重启、换副本都不会"忘记"；这也带来**永久自锁**：初始化成功后该端点再调一律 HTTP 409（`InstallationAlreadyInitializedError`），重启也不会解除。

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
   - **fail-closed**：解析不出应用（`client_id` 为空、客户端或应用不存在）一律拒绝；字段为 NULL（未配置）同样视为不允许。（机器凭证通道不注入 person 身份，`JoinTenant` 在其之前即按未认证拒绝，因此走不到本门禁。）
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

**登录发生在哪个 issuer**：登录页与 `/oidc/*` 必须与协议端点同源。gateway 开启 `oidc.enableHostBinding` 时，`/oidc/login`、`selectTenant`、`authorize`、`token` 全部在**本次请求 Host 对应的 issuer** 下进行（D Host 即该租户的 issuer）；独立进程恒为静态 issuer。SSO 会话 cookie 是 host-only，因此在某个自定义域登录不会让另一个自定义域免登录。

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
    OP->>OP: 签发 id_token（RS256）+ access_token（RS256，<br/>含 tenant_id/user_id/client_id/token_usage）
    OP->>RD: 写入 access token 元数据（iam:oidc:at:meta:*）
    OP-->>RP: 令牌
    RP->>API: GET /v1/...（Authorization: Bearer access_token）
    API->>API: OIDC 鉴权中间件：验签（RS256）→<br/>校验 iss/aud → 解析 personID/tenantID
    API->>RD: （可选）SSO 会话活性校验<br/>HasActiveSession（登出即失效）
    alt 机器凭证（x-api-key 或 client_credentials 签发）
        API->>API: 跳过 SSO 会话活性校验（token_usage=machine）
    end
    API-->>RP: 业务数据
```

> **多 issuer 下签发什么**：`iss` 恒为**本次请求的 issuer**（D Host 即该租户 issuer，平台/中央 Host 即配置的静态 issuer）。client 按 `(issuer, code)` 定位；授权码与已消费标记按 issuer 命名空间存取（同为 `issuer` 下的 code 才能兑换）；refresh token 按 `(issuer, token)` 定位且轮换保持 issuer；会话审计写 `(issuer, session_id)`。因此同一个 `client_id` 字符串可以在平台 issuer 与某 D 租户 issuer 下各自存在互不影响的 client 行，令牌也只能在其 issuer 的验签配置下通过校验。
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
> **机器通道（`client_credentials` 与 API Key）不进这道门禁**：它们没有 person 身份、也不该被"人是否被准入"
> 约束，其权限来自服务账号自身的角色与凭证管理（`token_usage=machine`，见 §5.6）。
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

### 5.6 API Key（机器凭证）鉴权

```mermaid
sequenceDiagram
    autonumber
    participant SVC as 后端服务
    participant API as 业务 API
    participant DB as PostgreSQL

    SVC->>API: 请求（Header: x-api-key: <64 位 hex 明文>）
    API->>DB: 按 key_hash 定位 + 校验未过期/未吊销
    API->>DB: 解析归属主体（owner_user_id）<br/>校验租户匹配/未挂起
    API->>API: 注入身份上下文（tenant + owner userID）<br/>owner = 归属服务账号，不是创建人
    API-->>SVC: 业务数据
```

**不受应用准入门禁约束**：API Key（与 `client_credentials` 签发的令牌）走的是 `token_usage=machine` 通道，`oidc.enforceAppAccess` 对它们**不生效**——机器凭证没有 person 身份，其权限边界由服务账号自身的角色与密钥归属决定（`pkg/middleware` 的会话活性校验同样按 `token_usage` 跳过）。因此"撤销某人的应用准入"不会影响任何服务账号的调用。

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
    tls_ready --> active: activate（primary / alias login,both）
    verified --> active: activate（alias usage=email，跳过 tls_ready）
    active --> disabled: disable（仅 alias）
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
| 同上 | alias（usage=email）：verified → active | 可跳过 tls_ready；target 校验同上 |
| `POST /domains/{id}/disable` | alias：active → disabled | **primary 一律拒绝**（active primary 只能经租户 offboard 停用） |
| `POST /domains/{id}/enable` | alias：disabled → active | target 必须仍 active |
| `POST /domains/{id}/retire` | primary：disabled → retired；alias：active/disabled → retired | 写 `retired_at`、`retire_reason`；primary 另要求 tenant=`suspended`，并级联把其 alias 置 `disabled` |
| `POST /domains/{id}/release` | retired → released | `retired_at` 起满 **90 天**且 `approvalTicket` 非空；primary 另要求 tenant=`suspended`；写 `released_at`、`release_approval`。审批单只校验非空并原样落库（不接外部审批系统） |
| `DELETE /domains/{id}` | draft/verified/tls_ready → released | 语义是「取消未上线域名」（CancelDelete），不发审批单；仍被未 released 的 alias 引用时拒绝（业务码 101209） |

**执行口径**：每个动作都在事务内按「锁 `iam_tenant` 行 → 取域名行（该行所属租户作用域）→ 纯状态机校验 → 条件更新（0 行即并发冲突）→ 必要时改 tenant issuer/epoch → 级联 alias」执行；域名动作端点按 `domainID` 跨租户反查后再切到该行租户作用域，所以平台管理员能操作任意租户的域名。错误映射到业务码（`DomainNotExistError` 101203、`DomainTenantSuspendedError` 101208、`DomainStatusInvalidError` 101212、`DomainIssuerTierMismatchError` 101211、`DomainReservedError` 101209 等），HTTP 恒 200。

---

## 6. 新应用接入流程

新业务应用接入 Ark IAM 的总体流程（详细实操见 [application-integration-guide.md](application-integration-guide.md)）：

```mermaid
flowchart TB
    A["1. 准备应用信息<br/>（名称/编码/回调地址/类型）"] --> B["2. 平台创建应用<br/>POST /v1/platform/applications"]
    B --> C["3. 创建 OAuth 客户端<br/>POST /v1/platform/application-clients<br/>（client_id/redirect_uris/grant_types/TTL）"]
    C --> D{"客户端形态"}
    D -->|"前端 SPA（推荐）"| E["4a. 配置授权码 + PKCE<br/>react-oidc-context / oidc-client-ts"]
    D -->|"后端服务"| F["4b. 配置 client_credentials<br/>或 API Key"]
    E --> G["5. 对接令牌校验<br/>后端挂 OIDC 鉴权中间件<br/>（iss/aud/SSO 会话活性）"]
    F --> G
    G --> H["6. 可选：接入 SLO<br/>配置 back_channel_logout_uri<br/>接收 logout_token"]
    H --> I["7. 验收<br/>（SSO 免密 / 登出即失效 / 审计）"]
```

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

```mermaid
flowchart TB
    subgraph 认证安全
        S1["密码 bcrypt + 强度校验"]
        S2["登录风控：5 次/5 分钟锁定 15 分钟"]
        S3["OIDC：PKCE / state / nonce / redirect_uri 白名单"]
        S4["JWT 仅 RS256 + iss/aud 校验"]
    end
    subgraph 存储安全
        S5["令牌/密钥只存 SHA-256 哈希"]
        S6["密钥 fail-closed：非 dev 必须显式配置"]
        S7["Cookie Secure + SameSite"]
    end
    subgraph 会话安全
        S8["SSO 会话 Redis TTL + 滑动续期"]
        S9["登出即失效：请求粒度会话活性校验"]
        S10["SLO 反向通道通知 + logout_token 签名"]
    end
    subgraph 多 issuer 安全
        S11["Host-only Cookie：登录 UI 与协议端点同 origin"]
        S12["未知 / 未启用 Host 404，不回退中央 issuer"]
        S13["平台路径白名单：D Host 访问平台路径 404"]
        S14["issuer 由数据派生；client 按 (issuer, code) 隔离"]
    end
```

| 领域 | 措施 |
|---|---|
| 凭证 | bcrypt 存储；口令强度校验（**≥8 位、上限 128**，且含大小写+数字，见 `pkg/credential`）；临时口令每用户随机、首次登录强制改密；登录风控（`security.login`：5 次失败/300s 窗口/锁定 900s）与按 IP 限流（`ratePerMinute`/`burst`） |
| 协议 | 授权码 + PKCE（S256）；state 防 CSRF；nonce 防重放；redirect_uri 精确白名单；token 端点 client 认证（basic/post/none） |
| 令牌 | 仅 RS256；RP 校验 `iss`/`aud`；Access Token 短 TTL（默认 900s）；Refresh Token 哈希存储 + 轮换 + 按 person 或按 issuer 吊销；ID Token 10min（API Key 机器凭证路径为 1h） |
| 密钥 | 签名/加密密钥生产 fail-closed（未配置直接启动失败）；dev 自动生成临时密钥 |
| 会话 | SSO Cookie `iam_sso_session` 默认不设 Domain（`oidc.cookieDomain` 留空 = host-only，登录 UI 与协议端点同 origin）；不通过父域 cookie 在自定义域之间共享登录态，各 Host 各自登录、各自会话；SameSite 默认 Lax、生产 Secure；Redis 会话 TTL + 活跃续期；登出撤销会话与刷新令牌 |
| 域名与 Host | 多 issuer 运行时的 Host→issuer 解析、平台路径白名单、未知 Host 404、client 按 issuer 隔离见下方「7.2 多 issuer 与自定义域名的安全边界」 |
| 审计 | 登录成功/失败、租户切换、操作动作全量写 `iam_audit_log`；登录写 `iam_user_login_log` |
| 中间件 | OIDC 鉴权：无 token 401、API Key 通道独立（`x-api-key`）、机器凭证豁免 SSO 会话活性校验 |
| 租户隔离 | 见下方「7.1 租户数据隔离（fail-closed）」 |

### 7.1 租户数据隔离（fail-closed）

**机制**：含 `tenant_id` 列的表，其 SELECT/UPDATE/DELETE 由 `pkg/dbclient` 挂载的租户插件（golib `gormplugin`）自动注入 `tenant_id = ?`，条件由**上下文里的租户作用域**决定；不含该列的全局表登记在 `pkg/dbclient/gorm.go` 的 `tenantScopeSkipTables`。

**作用域是一等值**（golib `biz/gcontext`）：`TenantScope{Kind, TenantID}`，`Kind ∈ {Current, Explicit, All}`。

| 声明方式 | 用途 | 写入点 |
|---|---|---|
| `gincontext.SetTenantScope(ctx, gcontext.CurrentScope(tenantID))` | 当前租户（默认） | 认证中间件：`pkg/middleware/oidc_auth.go`（OIDC claims）、`pkg/middleware/apikey_auth.go`（API Key 归属租户）各写一次 |
| `dbclient.ExplicitTenantContext(ctx, tenantID)` | 指定它租户（加入租户、平台侧操作他人租户、新建租户的根部门） | 具名 dao/领域方法内，调用方零判断 |
| `dbclient.CrossTenantContext(ctx)` | 跨全部租户（按 `(issuer, code)` 定位客户端、按邀请码 / API Key 摘要反查、自然人级全局登出、首次初始化引导 `svcinstall`） | 调用点显式书写并注释理由 |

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

---

## 8. 演进方向

- **部门架构增强**：部门/部门与角色联动、批量导入导出；
- **更多授权类型**：`urn:ietf:params:oauth:grant-type:token-exchange`、jwt-bearer（当前显式拒绝，避免虚假宣称）；
- **MFA**：TOTP/短信二次认证（按租户级配置承载）；
- **准入层后续增强**：① 服务账号（M2M）的准入是否纳入同一门禁（当前机器通道豁免，其权限来自服务账号角色与凭证）；② 准入的**到期时间 / 审批流**（当前只有 enable/disable 两态）；③ 目录接口（`/v1/rp/directory/*`）按准入过滤（当前只做应用作用域）；④ 平台侧跨租户的批量准入运维（当前准入的写入口只在租户端，平台侧只回显影响人数）；
- **域名与多 issuer**：域控证明与证书签发的自动化（DNS TXT / ACME）、按邮箱域做登录发现（email 用途域名只登记为域名行，不参与登录发现与 issuer 派生）、品牌级独立 issuer（同一租户多品牌各自登录/会话）、跨 issuer 的统一登出与中央路由发现、共享域（多租户共用一个登录入口）与 shared→dedicated 的迁移路径、每租户独立签名 keyset；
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
| email 域 | `initech.com`（alias + usage=email，target `login.initech.com`） |

| 应用 | callback | 注册在 |
|---|---|---|
| CRM | `https://crm.initech.com/auth/callback` | 该应用的 client 的 `redirect_uris` 白名单 |
| HR | `https://hr.initech.io/auth/callback` | 同上 |
| Payroll | `https://payroll.othervendor.com/oidc/callback` | 同上 |

要点：三个应用三个主域、三个 callback，全部在**同一个 issuer** 下注册；`iam_domain` 里只有 Initech 的 `login.initech.com` / `id.initech.com` / `initech.com` 三行，没有按应用建域。

### A.3 email-only alias：可跳过证书就绪，但不产生新 issuer

`acme.com` 作为 `login.acme.com` 的 alias、`usage=email`：activate 允许从 `verified` 直接到 `active`（不需要 tls-ready），目标 primary 必须 active；它不参与 issuer 派生（issuer 只在 primary 上派生），但作为 Host 命中时仍按「alias + active」被路由（302 到 target 域名），因为 Host 解析只看角色与状态。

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

```mermaid
flowchart LR
    A["sso-oidc-concepts.md<br/>协议概念"] --> B["system-design.md<br/>系统设计（本文）"]
    B --> C["application-integration-guide.md<br/>应用接入"]
    B --> D["api-reference.md<br/>API 参考"]
    B --> E["configuration-reference.md<br/>配置参考"]
    B --> F["run-and-deploy.md<br/>运行部署"]
    B --> G["glossary.md<br/>术语表"]
```
