# Ark IAM 设计文档索引

本目录存放 Ark IAM（统一身份认证与访问管理服务）的设计与使用文档，覆盖 **SSO/OIDC 协议概念**、**系统总体设计**、**API 参考**、**应用接入**、**配置与部署** 等主题。

> 图形优先使用 [Mermaid](https://mermaid.js.org/) 绘制（GitHub / GitLab 等平台可直接渲染），少数场景使用 ASCII 图。
>
> 本目录只描述**当前系统的终局设计**：不保留 redesign 稿、方案评审稿、阶段计划与实施/验收记录；任何改造的结论都直接收敛进下表的长期维护文档。

## 快速导航

| 读者 / 场景 | 想了解什么 | 阅读文档 |
|---|---|---|
| 新同学、整体认知 | IAM 是什么、SSO/OIDC 是什么、总体架构 | [sso-oidc-concepts.md](sso-oidc-concepts.md) → [system-design.md](system-design.md) |
| 产品 / 架构评审 | 背景、架构、数据模型、核心流程、安全 | [system-design.md](system-design.md) 全篇 |
| 业务应用（RP）开发 | 现成支持 OIDC 的应用做页面接入；新项目 / 不支持 OIDC 的项目做代码接入 | [application-integration-guide.md](application-integration-guide.md) §1.1 |
| 接入**存量 / 第三方**应用 | 对方不改代码、自带权限模型、不支持反向通道登出时怎么接 | [rustfs-integration-case.md](rustfs-integration-case.md)、[gitea-integration-case.md](gitea-integration-case.md) |
| 接入**自带 OIDC 的服务端 Web 应用**（BFF） | 服务端换码、机密客户端、`groups` 映射到 Kubernetes RBAC | [headlamp-integration-case.md](headlamp-integration-case.md) |
| 租户自定义域名 / 多 issuer | Host 怎么解析成 issuer、域名 7 态怎么流转、D 租户怎么开通与停用 | [system-design.md](system-design.md) §2.4、§5.9、§5.10、附录 A + [configuration-reference.md](configuration-reference.md) §8.5 + [run-and-deploy.md](run-and-deploy.md) §5 |
| **MCP 用户委托授权（单 issuer）** | 平台 issuer 上的 `resource_delegated` 资源 profile：RFC 8414/RFC 9207、同意页、CIMD、`token_profile` 双向隔离、撤销与安全边界 | [system-design.md](system-design.md) §2.2、§2.4、§5.11、§7.3 + [api-reference.md](api-reference.md) + [sdk/README.md](../../sdk/README.md) |
| 前端开发对接 | 登录页 / 管理台调用哪些接口、OIDC 端点契约、`/config.json` | [api-reference.md](api-reference.md) |
| 后端开发 | 路由规范、接口清单、权限模型、首次初始化引导与字段权威 | [api-reference.md](api-reference.md) → [system-design.md](system-design.md) §4.5 |
| 接入 SDK（RP 侧） | Go 应用如何使用 IAM 的 RP SDK（验签 / M2M / 目录 / 登出） | [sdk/README.md](../../sdk/README.md) |
| 了解 ark-iam 自身的多 app 装配（形态 2，内部，不对外） | IAM 各域如何在同一进程内装配（`pkg/appassembly`，仅限 ark-iam 自身 app；外部应用请走形态 1 sdk/rp） | [application-integration-guide.md](application-integration-guide.md) §11 |
| 后端开发（改数据访问/中间件） | ctx 怎么传、租户隔离怎么生效、跨租户查询怎么写 | [context-and-tenant-scope.md](context-and-tenant-scope.md) |
| 部署运维 | 配置项含义、构建运行、**首次初始化（安装页引导）**、Docker、多 Host 部署、签名密钥轮换 | [configuration-reference.md](configuration-reference.md) + [run-and-deploy.md](run-and-deploy.md) + [signing-key-rotation-runbook.md](signing-key-rotation-runbook.md) |
| 快速查词 | 术语、缩写、角色定义 | [glossary.md](glossary.md) |
| 想知道「还没做什么」 | 前瞻方向与非目标 | [system-design.md](system-design.md) §1.3、§8 + [`docs/TODO.md`](../TODO.md) |

## 文档清单

| 文档 | 职责 |
|---|---|
| [sso-oidc-concepts.md](sso-oidc-concepts.md) | **SSO 与 OIDC 概念、协议、流程说明**（建议先读）。回答：什么是 SSO、OIDC 为什么出现、核心概念（Client / Authorization Server / Token / Scope / Claims / 授权码+PKCE / 刷新令牌 / 单点登出）、**客户端类型与凭据选择（§3.6：什么时候需要 `client_secret` 的集中判据）**、**issuer 的两种形态与多 issuer 语义（§3.7）**、登出与 issuer（§7.3）、协议端点与令牌生命周期 |
| [system-design.md](system-design.md) | **系统设计文档（核心主文档，单一事实源）**。背景与目标、总体架构、应用划分（auth / platformadmin / tenantadmin / gateway；目录能力由 `pkg/appassembly` 的 `DomainDirectory` 域提供）与内部分层、**多 issuer 运行时与 Host 解析（§2.4）**、技术栈、数据库设计（ER 图 + 表说明 + 唯一约束 + Redis Key + **内置数据初始化引导与字段权威矩阵**）、核心业务流程（自助开通租户 / 登录 / SSO / 登出 / 授权 / 令牌签发 / Connector / **建租户与内置管理员** / **D 租户 onboarding 与 offboard** / **域名生命周期** / **MCP 用户委托授权（§5.11：单 issuer 双 profile、RFC 8414 元数据快照、RFC 9207、同意、CIMD、`token_profile`、撤销）**）、路由规范、安全设计（含 **多 issuer 与自定义域名的安全边界**、**MCP 资源委托授权安全边界（§7.3）**）、演进方向、**附录 A 域名组合示例** |
| [application-integration-guide.md](application-integration-guide.md) | **应用接入指南**。先按 §1.1 选两条路径：**路径 A：现成支持 OIDC 的应用（页面配置，不写代码）**；**路径 B：新项目 / 不支持 OIDC 的项目（代码开发接入）**。公共步骤：前置准备、创建应用与 OAuth 客户端、**租户订阅 → 角色授权 → 应用准入（§3.5）**；路径 B：前端授权码 + PKCE（含 **服务端 Web / BFF §4.3**）、后端验签、机器凭证、目录 API、SLO、验收清单、FAQ；另含多 issuer 接入事实（§1.2）、前端组件（§12）与内嵌装配（§11） |
| [rustfs-integration-case.md](rustfs-integration-case.md) | **存量第三方应用接入案例（RustFS）**。自带 canned policy 权限模型、代码不可改、仅支持单向 SLO：契约设计（IAM 角色编码 ↔ 下游策略名）、**下游策略解析为 fail-closed 所推出的供给顺序硬约束**、登出方向不对称与三种 SLO 处置取舍、可复用的接入检查清单 |
| [gitea-integration-case.md](gitea-integration-case.md) | **存量第三方应用接入案例（Gitea）**。自带「组名 → 站点管理员/受限用户」映射、代码不可改、只做 RP 发起登出：与 RustFS 的权限模型原子单位差异（策略名全有或全无 vs 组成员命中）、配置约束（回调/登出回跳精确匹配、`external_id` 与 sub 的一致性）、可复用的接入检查清单 |
| [headlamp-integration-case.md](headlamp-integration-case.md) | **服务端 Web UI 接入案例（Headlamp）**。BFF + 机密客户端 + PKCE；**kube-apiserver 必须信任 ark-iam 的 OIDC**；`groups`（应用角色模板编码）→ Kubernetes ClusterRoleBinding；`encoded-clusters/<cluster b64>/login` 登出回跳；实测踩坑清单 |
| [api-reference.md](api-reference.md) | **API 参考**。端点总览（OIDC 协议端点 / auth 认证端点 / platform 平台管理端点 / tenant 租户自服务端点 / 目录端点 / `/config.json`）、**Host 路由与多 issuer（§2.3）**、认证与鉴权方式、通用响应信封、路由规范摘要 |
| [signing-key-rotation-runbook.md](signing-key-rotation-runbook.md) | **签名密钥轮换运行手册**。最小多 key 模型（`oidc.keys` + 唯一 `active`）、RP 侧取键时序与轮换时延、例行零中断轮换步骤、紧急轮换（泄露）步骤与回滚、常见误操作与回归测试锚点 |
| [configuration-reference.md](configuration-reference.md) | **配置参考**。各应用 `config.yaml` 全量配置项说明（server / log / trace / db_configs / redis_config / security / oidc / jwt / client / password / es_configs / masterKey），含**各 app 的 oidc 段差异矩阵（§1.3）**与 **Host 解析常开 + D 专用实例拓扑（§8.5，v3 去 `enableHostBinding` 开关）** |
| [run-and-deploy.md](run-and-deploy.md) | **运行与部署**。本地开发环境准备、构建运行、测试、**首次初始化（安装页引导）**、Docker、**单进程多 Host / 多 issuer 部署拓扑与多 Host 验证排障（§5）**、常见排障 |
| [context-and-tenant-scope.md](context-and-tenant-scope.md) | **上下文传递与租户作用域（当前生效规则）**。ctx 载体与 controller 唯一转换点、身份走 DTO、租户作用域 fail-closed 与四类显式声明方式、`tenantScopeSkipTables` 登记规则、守卫测试。规则速查见 `AGENTS.md`「上下文传递与租户作用域（must）」，安全定位见 `system-design.md` §7.1 |
| [glossary.md](glossary.md) | **术语表**。SSO / OIDC / IAM / 租户 / 自然人 / 应用 / Client / 令牌 / **域名与 Host 绑定（issuer、console binding、域名角色与用途、域名状态、`domain_epoch`）** 等术语的统一定义 |

## 核心概念速览

- **Ark IAM** 是一个多租户、多应用的统一身份认证服务，对外提供 **OIDC Provider**（基于 [zitadel/oidc](https://github.com/zitadel/oidc)）能力，业务应用作为 **RP（Relying Party）** 通过标准 OIDC 协议接入，实现 **一次登录、处处通行（SSO）** 与 **一处登出、处处登出（SLO）**。
- **单 issuer、双 profile（MCP 用户委托授权）**：平台 issuer（`oidc.issuer`，仅此一个）同时承载既有 OIDC（`apps/auth/core/oidcop` + zitadel/oidc v3.56.0）与 MCP `resource_delegated` 资源 profile（`apps/auth/core/oauthas` + authelia oauth2 v0.4.8）；`apps/auth/core/oauthissuer` 产出**同一份**元数据快照服务 OIDC Discovery（`/oidc/.well-known/openid-configuration`）与 RFC 8414（`/.well-known/oauth-authorization-server/oidc`）。客户端以 `resource`（RFC 8707）+ PKCE S256 经 SSO 会话与同意（浏览器页面 login-web `/login/consent`、JSON API `/oauth/resource/consent`）换得 `aud` 唯一指向该资源、`typ=at+jwt`、`token_profile=resource_delegated` 的短时 access token 与可轮换 refresh token；旧 OIDC / 服务账号 token 不带 `token_profile`，`sdk/rp` 默认只接受 legacy、MCP 资源显式只接受 `resource_delegated`。CIMD 客户端经共享 `oauthclient` 解析（信任域 + SSRF 防护）；`/oauth-as` 不存在。
- 后端由 4 个应用组成：`auth`（认证网关 / OIDC Provider，:8081）、`platformadmin`（平台管理，:8082）、`tenantadmin`（租户自服务，:8083）、`gateway`（单体聚合部署，:8100），共享 `pkg` 公共层；各域实现物理归 `apps/*`（可 import 的库包，各带 `cmd/` 进程入口）。目录能力由 `pkg/appassembly` 的 `DomainDirectory` 域提供（路由 `/v1/rp/directory/*`）。`pkg/appassembly` 是 IAM 自身的**内部装配层**（供「多 app 装配」形态使用，**不对外发布**）。Go workspace（根 `go.work`）管理 **8 个模块**（`contract`、`pkg`、`sdk`、`apps/auth`、`apps/gateway`、`apps/platformadmin`、`apps/tenantadmin`、`apps/domainctl`）。
- **两种部署形态**（不是接入路径，接入路径见指南 §1.1）：形态 1 单独部署 IAM（`gateway`/分体），业务应用通过 `sdk`（`sdk/rp`）验签接入（对外唯一发布形态）；形态 2 用内部 `pkg/appassembly` 把 IAM 各域**装配**进同一进程（**不对外发布，仅限 ark-iam 自身 app**；前端由 npm 包 `@morehao/ark-iam-react` 提供），见 [application-integration-guide.md](application-integration-guide.md) §11。
- **多 issuer**：平台/中央使用配置项 `oidc.issuer` 指定的 issuer；`isolation_mode=dedicated` 的租户拥有自有 primary 域名，并以 `https://<域名>/oidc` 作为该租户的独立 issuer。Host 解析**v3 起常开（`oidc.enableHostBinding` 开关已删除，仅 gateway 组合根挂载）**：请求按 `Host` 解析 `iam_console_binding` → issuer/client/audience，未知 Host 一律 404、不回退中央；拓扑「公共 gateway + D 专用实例」由 `pinnedTenant`/`dedicatedD`/`hostBindingKillSwitch` 决定。**MCP 资源 profile、RFC 8414 与资源同意入口只在平台 issuer（非 D 专用实例）启用**；D 专用实例（`dedicatedD=true` 或 `pinnedTenant` 非空，含 env 覆盖）与自定义域 Host 仍走既有 OIDC（不声明 CIMD、不提供 RFC 8414/资源路由）。详见 [system-design.md](system-design.md) §2.4、§5.11。
- 身份模型为 **自然人（person）+ 租户成员（user，物理表 `iam_user`）**：person 是跨租户的全局身份，user 是 person 在某个租户内的成员记录，一个人可同时属于多个租户。
- 授权模型到「**角色—菜单**」粒度（角色按租户 + 应用作用域，`iam_user_role` / `iam_role_menu` 两张关联表）；资源级权限不在 IAM 承载。
- 前端为 React 18 + Vite + Ant Design 5 的 pnpm monorepo（仓库根 `packages/` + `apps/*-web`），包含登录门户（login-web :4000）、平台管理台（platform-admin-web :4001）、租户管理台（tenant-admin-web :4002）。

## 目录约定

- 文档面向中文读者，术语首次出现时给出英文原文；
- 所有 mermaid 图使用 `mermaid` 代码块包裹；无 mermaid 渲染环境时，图下方附简要文字说明；
- 本目录文档必须与当前代码一致：表格/枚举/端口/默认值以代码为事实源，不从旧文档转抄；
- **只写终局设计**：不写功能变迁、redesign 过程、阶段划分、评审/验收记录；改造结论直接进对应长期文档，过程稿不入库；
- 路径参数统一写作 `{xxxID}`（与代码里 gin 的 `:xxxID` 对应）。
