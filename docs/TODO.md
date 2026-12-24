# 待办清单（TODO / Backlog）

> 本文记录**尚未实施、但已明确方向**的待办项。与 `docs/design/` 的关系：
> `docs/design/` 记录「已落地且与代码一致」的设计事实；本文记录「还没做、但已经知道要怎么做」的事项。
> 某项落地后，结论收敛进 `docs/design/` 对应文档，并从本文移除。
>
> 维护约定：
> - 这里**只放真实未完成的事项**；已完成、已废弃、被重构取代的条目一律删除（历史结论在 git / `docs/design/` 里找，不在本文留档）。
> - 每项必须有「目标 / 要改的文件 / 验收标准」三要素，便于直接接手执行。
> - 前置条件不满足（依赖别的项或外部决策）的，在「说明」里写清阻塞关系，不单列成过时条目。

---

## 目录

1. [P2 管理台前端的内嵌/挂载](#1-p2-管理台前端的内嵌挂载)
2. [P3 后端相关待办](#2-p3-后端相关待办)
3. [生产运维与上线跟进](#3-生产运维与上线跟进)
4. [MCP 用户委托授权（单 issuer）后续项](#4-mcp-用户委托授权单-issuer后续项)

---

## 1. P2 管理台前端的内嵌/挂载

### 1.1 现状

管理台前端由 npm 门面包 `@morehao/ark-iam-react`（含 `console` 子路径的 `IamConsoleApp`）提供，Go 侧零 embed / 零静态托管。本项**只保留唯一可行路线 P2-B**：

### 1.2 唯一路线

| 路线 | 做法 | 代价 |
|---|---|---|
| P2-B 依赖门面包 | 宿主项目用 `IamRoutes` / `IamConsoleApp` 自己渲染路由，不需要 embed | 依赖 `@morehao/ark-iam-react` 已发布；真正的「组件级」形态 |

> 说明：P2-A（三前端按 `base` 重建 + Go embed dist）已随 2026-11 分层倒置重构废弃（`MountFrontend` 已删除），不再保留。只有「完全不想改宿主前端代码」时才需要考虑内嵌，届时另立新项。

---

## 2. P3 后端相关待办

| # | 项 | 说明 | 优先级 |
|---|---|---|---|
| S3 | service 构造的 nil 兜底 | 各 `NewXxxSvc` 保留 `if db == nil { db = dbclient.IamDB }`（兼容旧测试）。可在测试全部改为 `testutil.SetupGetter` 后移除 | P3 |

---

## 3. 生产运维与上线跟进

> 背景：`iam.nohowlab.top` 三 Host 已于 2026-12-02 上线（宿主机 nginx 形态 + compose 自带 PG/Redis +
> Let's Encrypt 多域名证书）。当天在服务器上直接 `docker compose build` 触发内存耗尽，整机失联约 40 分钟，
> 因此内存/容量类加固优先。容器内存上限、应用日志轮转、compose 形态正式化均已落地（结论在对应的部署文档里）。

| # | 项 | 目标 | 要改的文件 | 验收标准 | 优先级 |
|---|---|---|---|---|---|
| O2 | **自动备份** | DB + 配置/密钥/证书每日备份、保留 14 天，且**可恢复**。**2026-12-02 决定暂缓**，恢复该项时按本行执行 | 新增 `deploy/scripts/backup.sh`（随 deploy 目录下发）；服务器 crontab 03:20 | 手动执行一次后 `pg_restore --list` 能读出备份内容；`/opt/ark-iam/backup` 按 14 天滚动；每月一次恢复演练 | P0（**暂缓**） |
| O5 | **证书续期演练** | acme.sh 的 cron 与 `--reloadcmd "systemctl reload nginx"` 只在真实续期时才跑，未验证过 | 无需改代码；在服务器执行 `~/.acme.sh/acme.sh --renew -d nohowlab.top --force` 后检查 `ls -l /opt/ark-iam/certs/` 与 nginx 是否 reload 成功 | 证书文件时间戳更新 + `systemctl status nginx` 正常 + 浏览器证书有效期变化 | P2 |
| O6 | **腾讯云侧告警与快照** | 事件发现速度与整盘级兜底 | 腾讯云控制台：自动快照策略（每天/留 7 天）+ 云监控告警（CPU、**内存**、磁盘使用率） | 控制台可见策略已绑定实例；手动触发一次告警验证通知可达 | P2 |
| O7 | **业务开关决策** | 四项能力默认关闭，需业务侧决定是否启用 | `notify`（邮件/短信通道，需 SMTP/短信参数）、`oidc.enforceAppAccess`（应用准入门槛，需先铺数据）、`oidc.resourceProfileEnabled`（MCP 用户委托授权总开关；启用前需准备资源/scope/订阅、客户端 opt-in 或 CIMD 信任域/策略，并确保同意页与 API 同源可达）、租户自定义域名（D 租户，需 console binding enable 流程 + 按需起 D 专用实例；Host 解析 v3 起常开，已无 `enableHostBinding` 开关可切） | 每项启用后按 `docs/design/configuration-reference.md` §8.5/§10 与 `run-and-deploy.md` §2.5 完成对应验证 | P2 |
| O8 | **MCP 同意入口上线代理** | 生产 nginx 需把同意 API `/oauth/` 代理到 gateway，并确认 login-web 承载页面路由 `/login/consent`（`oidc.frontendLoginURL` 指向 login-web 登录入口）；页面与 API 同源，否则 `GET/POST /oauth/resource/consent` 会落到 SPA 兜底 | `deploy/nginx/iam.conf`、`deploy/nginx/iam-host.conf`（在 SPA 兜底之前加 `location /oauth/ { proxy_pass gateway; }`；按部署形态确认 `/login/consent` 由 login-web 兜底） | 开启 `oidc.resourceProfileEnabled` 后，浏览器访问 `/login/consent?consent_token=...` 能加载同意页；页面同源 `GET/POST /oauth/resource/consent` 命中 gateway JSON API 并完成一次真实同意 | P1 |

---

## 4. MCP 用户委托授权（单 issuer）后续项

> 本期已交付：平台 issuer 单 issuer 同时承载既有 OIDC 与 `resource_delegated` profile、RFC 8414/9207、同意页与一次性 `consentToken`、CIMD URL 客户端（旧 OIDC 需策略绑定）、仅资源 profile 的 loopback、管理面与前端页面。
> 本节只登记**本期明确未做或未核实**的事项；落地后结论收敛进 `docs/design/` 对应文档并从本节删除。
> 明确非目标（无计划，不列入下表）：DCR（MCP 2026-07-28 已废弃）、工具级权限、per-client 同意页 URL、每租户 MCP issuer。

### 4.1 演进待办

| # | 项 | 目标 | 要改的文件 | 验收标准 | 优先级 |
|---|---|---|---|---|---|
| M1 | **单一协议引擎收敛** | 将既有 OIDC（`oidcop` / zitadel）与资源委托（`oauthas` / authelia provider）两套适配器收敛为单一引擎；公开 issuer、端点、JWKS 位置、claim 与客户端注册保持不变 | `apps/auth/core/oidcop/**`、`apps/auth/core/oauthas/**`、`apps/auth/core/oauthissuer/**`、`apps/auth/router/oidc.go`、`apps/auth/router/oauth_issuer.go` | 旧 OIDC 与资源 profile 全量回归 / `e2e/mcp-auth` 全绿；两份发现快照仍同字节；`/oauth-as` 仍不存在；无 profile 混用回退 | P3 |
| M2 | **旧令牌 `token_use` 迁移** | 为旧 OIDC access token / ID Token 增加用途区分并完成迁移，彻底消除无 `token_profile` 旧令牌的用途混淆；当前只有新资源 token 被默认 legacy 拒绝，旧接口仍须精确 `aud` 且不得把 ID Token 送入 access-token 验签 | `contract/claims.go`、`sdk/rp/**`、`apps/auth/core/oidcop/**`、`pkg/middleware/**`、`docs/design/**` | 旧 access token / ID Token 在默认验签入口按用途拒绝；旧 OIDC 与 RP 回归通过；给出兼容/回滚矩阵 | P3 |
| M3 | **同请求多受众** | 支持一次授权返回 ID Token + 资源 access token，或多资源受众；当前 `openid+resource` 直接 `invalid_request`，`resource` 只允许一个 | `apps/auth/core/oauthas/**`、`apps/auth/core/oauthissuer/**`、`apps/auth/router/**`、`contract/**`、`sdk/rp/**` | 多受众授权码 / refresh 的 `aud` / `typ` / `token_profile` 隔离正确；旧单受众与旧 OIDC 不回归；通过发现文档兼容与安全评审 | P3 |
| M4 | **CIMD `private_key_jwt` 与额外 native redirect** | 扩展 CIMD 客户端认证方式（`private_key_jwt`）与额外 native redirect 形态；当前 CIMD 仅支持 `token_endpoint_auth_method=none` + S256 PKCE，以及既有 redirect 规则与仅资源 profile 的 loopback | `apps/auth/core/oauthclient/**`、`apps/auth/core/oauthas/**`、`apps/auth/core/oidcop/**`、`contract/**` | 客户端元数据解析、密钥/断言校验与错签/重放/错 issuer 负例通过；旧 OIDC 策略绑定与资源 profile 均兼容，旧预注册客户端不回归 | P3 |
| M5 | **CIMD 文档异步验证 / 刷新 hook** | 当前 CIMD 文档在授权请求路径同步抓取并写 DB 缓存（TTL），过期或未命中时重新抓取、失败即拒；补充后台预取/异步刷新或管理台主动验证 hook，不阻塞授权请求 | `apps/auth/core/oauthclient/**`、`apps/auth/service/**`（后台任务/worker 入口） | 过期前异步刷新/主动验证生效；抓取失败仍 fail-closed、不回退过期缓存；SSRF/信任域/缓存规则不变；覆盖并发刷新 | P3 |

### 4.2 验证缺口（环境具备后补证，不得用模拟/单测替代）

| # | 项 | 目标 | 要改的文件 / 环境 | 验收标准 | 优先级 |
|---|---|---|---|---|---|
| MV1 | **真实 MCP 客户端互操作** | 用目标真实 MCP 客户端分别经 RFC 8414 与 OIDC Discovery 走通发现 → S256 PKCE → 同意 → 换码 → 调用 → 刷新 | 目标真实客户端（记录版本、发现路径、CIMD 或预注册方式）+ `e2e/mcp-auth` 对应用例 | 留存客户端版本、两条发现路径、授权→调用→刷新日志；只做 HTTP 模拟不算 | P1 |
| MV2 | **loopback 实机** | 真实原生/CLI 客户端经 `127.0.0.1` / `[::1]` loopback 回调（动态端口）完成资源 profile 授权；旧 OIDC 改端口仍被拒 | 本机原生客户端 + 回环回调；`e2e/mcp-auth` 与客户端实测记录 | 动态端口通过、scheme/host/path 负例拒绝、`localhost` 按普通域名（默认不放宽）；记录命令与日志 | P1 |
| MV3 | **多副本（≥2 gateway/auth，共享 PG/Redis）** | 验证资源停用、scope 停用、授权撤销与配置在所有实例立即生效 | ≥2 个 gateway/auth 实例 + 共享 PostgreSQL/Redis | 记录拓扑；实例 A 执行停用/撤销/关开关后，实例 B 立即拒绝换码/刷新与新请求，无“只单实例生效” | P1 |
| MV4 | **压测** | 按性能假设验证 50/100 rps、30 分钟下的 P99、错误率与 DB 连接池 | 预发压测环境 + 压测脚本 | 留存指标、瓶颈与容量结论；单请求/单测不能替代 | P2 |
| MV5 | **CIMD 公网文档与信任域** | 在受控公网 HTTPS CIMD 文档 + 信任域下验证解析、缓存、失败即拒与 SSRF 拒绝；覆盖旧 OIDC 策略绑定与资源 profile 两条链 | 受控公网 HTTPS 文档（可配测试 CA，记录性质）+ 信任域数据 | 成功、URL/host/redirect 不匹配、内网地址/重定向/超限的被拒证据；缓存 TTL 与失败即拒证据 | P2 |
| MV6 | **真实浏览器同意页 E2E** | 从 `/oidc/authorize?resource=...` 经登录进入 `/login/consent`，在真实浏览器完成首次同意、新增权限、拒绝，并验证 `consentToken` 重放与跨站 POST 被拒 | 全栈（gateway + login-web + Redis）+ `e2e/tests/**` 新增 MCP 同意页 Playwright 用例 | 真实会话 cookie 下页面加载、同意/拒绝/错误态；一次性 `consentToken` 重放返回 403；跨站/无 Origin 的 POST 被拒 | P1 |
| MV7 | **关闭 `resourceProfileEnabled` 的部署验证** | 同一镜像关闭开关启动，确认旧 OIDC 与元数据不回归、带 `resource` 的请求被拒、数据保留且已发 token 到 `exp` 失效 | 第二套关闭开关的部署（可本地隔离栈） | 旧 OIDC 成功流与黑盒回归通过；带 `resource` 的请求不落旧路径；数据未清空；重新开启后恢复 | P1 |
| MV8 | **MCP 黑盒资源夹具** | 准备 2 租户、A/B 资源与 scope、订阅、opt-in 客户端、同意产出的资源 token、旧服务账号 token 等 `MCP_VERIFY_RESOURCE*` 夹具，解封 `e2e/mcp-auth` 的 env-gated 用例 | `e2e/mcp-auth/fixtures/**` 与运行环境 env（不落库） | 按 `e2e/mcp-auth/README.md` 的环境变量跑通对应黑盒用例并留存输出；未设 env 的 skip 不算通过 | P1 |
