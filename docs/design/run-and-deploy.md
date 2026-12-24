# 运行与部署指南（Run & Deploy）

> 本文说明 Ark IAM 的本地开发环境、构建运行、测试、Docker 部署与多环境部署要点。

---

## 目录

1. [环境要求](#1-环境要求)
2. [本地开发运行](#2-本地开发运行)
3. [测试](#3-测试)
4. [Docker 部署](#4-docker-部署)
5. [多环境部署拓扑](#5-多环境部署拓扑)
6. [常见排障](#6-常见排障)

---

## 1. 环境要求

| 依赖 | 版本 | 用途 |
|---|---|---|
| Go | 1.27+ | 后端（根 `go.work` 与各 `go.mod` 均声明 1.27.0；Docker 构建镜像 `golang:1.27-alpine`） |
| Node.js | 22+ | 前端 / e2e（pnpm 11 已不支持 Node 18/19/20/21） |
| pnpm | 11+ | 前端 monorepo 依赖管理（`package.json` 的 `packageManager` 锁定 11.1.0） |
| PostgreSQL | 13+ | 主库（库名 `iam`），启动时由 AutoMigrate 自动建表（**只建表、不写数据**）；13+ 才能用 `DROP DATABASE ... WITH (FORCE)` |
| Redis | 5+ | SSO 会话 / 授权状态 / SLO 队列 |
| OpenTelemetry Collector（可选） | - | 链路追踪（默认 `127.0.0.1:4317`） |

---

## 2. 本地开发运行

### 2.1 后端

```bash
# 下载依赖（go.work 全模块）
make deps

# 列出可用应用
make list-apps

# 构建单个应用（产物输出到 output；有效 APP 见下表）
make build APP=auth

# 运行单个应用（auth / platformadmin / tenantadmin / gateway）
make run APP=auth
make run APP=platformadmin
make run APP=tenantadmin

# 单体聚合运行（一个进程挂载 auth/platformadmin/tenantadmin + 目录域，:8100）
make run APP=gateway
```

| 应用 | 端口 | 说明 |
|---|---|---|
| auth | 8081 | 认证 + OIDC Provider（`/oidc`） |
| platformadmin | 8082 | 平台管理 |
| tenantadmin | 8083 | 租户自服务 |
| gateway | 8100 | 聚合部署（推荐日常使用）；同时挂载只读目录域 `/v1/rp/directory/*`（目录域由 `pkg/appassembly` 的 `DomainDirectory` 提供，无独立端口） |

> **另一个 Go 进程：`apps/domainctl`（域名自动化后台编排）**：它不是 HTTP 服务、无端口，也不在 `make build APP=...` / `make run APP=...` 的 `APP` 取值内（`APP` 仍只有 `auth | platformadmin | tenantadmin | gateway`）。它是 `go.work` 中的第 8 个模块，自带 `apps/domainctl/go.mod`，只有一个 `main.go` 入口，需在其目录内单独构建运行：
>
> ```bash
> cd apps/domainctl && go build -o domainctl .
> # 运行：设 IAM_DSN（必填，IAM 主库 DSN）后执行；每 INTERVAL_SECONDS（默认 60）跑一轮
> IAM_DSN="postgres://..." ./domainctl
> ```
>
> 它轮询 `_iam-verify.<host>` TXT 推进域名 draft→verified、并跑就绪实测，启动时同样执行 `AutoMigrate`。

> **两层可复用能力**：`apps/{auth,platformadmin,tenantadmin}` 是**可 import 的域库包**（各带 `cmd/` 进程入口，保留分体部署；`apps/gateway` 是纯 `cmd/main` 聚合器）；内部包 `pkg/appassembly` 是在其上的一层**内部装配层**（`package appassembly`，提供 `appassembly.New` / `App.Mount` / `App.RunMigrations` / `App.MountConfig` / `App.MountDirectory` 等，装配实现即为该包自身；**不对外发布**），仅供 ark-iam 自身各 app 把域库装配进同一进程（不单独起多进程）。**外部业务应用不内嵌该装配层**，走形态 1（`sdk/rp` 本地验签 + 自写中间件）。依赖方向（严格单向 DAG）：进程入口 → `pkg/appassembly` → `apps/*` 各域库 → `pkg` → `contract`；`pkg`、`apps/*`、`sdk/rp` 均只依赖 `contract`（`pkg` 的验签经 `contract.Verifier`/`contract.KeySource` 接口注入），**无 `pkg → sdk` / `apps → sdk` 反向依赖**，由 `make sdk-check-graph` 强制。接入说明见 [application-integration-guide.md](application-integration-guide.md) §11。

### 2.2 前端

```bash
pnpm install

pnpm dev          # platform-admin-web :4001
pnpm dev:login    # login-web :4000
pnpm dev:tenant   # tenant-admin-web :4002
```

> **一键启动（推荐）**：`make dev-all` 同时拉起后端 gateway 与三个前端（Ctrl+C 一并停止）。启动前会自动释放 `:8100` / `:4000`–`:4002` 上的残留进程——上次 `make dev-all` 被强制结束（关终端、`kill -9`、终端崩溃）后 gateway 仍可能占着 :8100，再次启动会因 `bind: address already in use` panic；vite 也会静默顺延端口导致回调和代理对不上。只想排查端口占用可执行 `make dev-free-ports`（加 `NO_KILL=1` 只列出进程、不结束）。

### 2.3 启动顺序与数据准备

```mermaid
flowchart LR
    PG["启动 PostgreSQL<br/>（创建 iam 库）"] --> REDIS["启动 Redis"]
    REDIS --> BE["启动后端 gateway :8100<br/>（AutoMigrate 自动建表，不写任何数据）"]
    BE --> FE["启动前端三个应用<br/>（login-web :4000）"]
    FE --> INSTALL["打开 login-web 的 /install<br/>填入 BOOTSTRAP_TOKEN 完成首次初始化"]
    INSTALL --> TEST["访问 platform-admin-web :4001 验证登录"]
```

**数据准备只有两种来源**：schema 由启动时的 `AutoMigrate` 建出（只增不删），**内置数据由初始化页面一次性写入**——启动期不写任何数据，`pkg/seed` 的唯一写通道 `Bootstrap` 只有 `POST /install/initialize` 一个调用方（详见 §2.4）。因此**全新库的启动顺序必须是「先起后端（带 `BOOTSTRAP_TOKEN`）→ 再打开安装页完成引导」**；未初始化期间业务端点会被 `pkg/middleware.BootstrapGuard` 拦成 HTTP 409（错误码 `107004`），这是预期行为，不是服务故障。

> **为什么启动期不写数据**：内置数据的唯一写者是安装接口 `POST /install/initialize`（单事务、写入后永久自锁），应用启动只建表、纯只读。这样写者唯一、时机明确（部署时由人确认），运维在控制台改过的内置字段也不会在下次重启被回写。代价是内置数据的后续调整全部由运维在控制台完成，不再自动下发（见 §2.6）。

运行时配置表 `core_setting` 由 `RunMigrations`（AutoMigrate）统一建表。关闭 `db.auto_migrate` 时，请在启动服务前完成建表。首次安装由 `POST /install/initialize` 在同一事务中写入尚无配置的 `notify` 和 `security.login` 分组。

> **Schema 变更（列/表下线）**：本项目按新项目处理，不维护数据迁移脚本（AutoMigrate 只增不删，见 `system-design.md` §4.1）。下线列/表后，开发/测试库需**删库重建**。本地 PostgreSQL 跑在 Docker 里（容器名以 `docker ps` 为准，下例为 `postgres18`）：
>
> ```bash
> docker exec -i postgres18 psql -U postgres -d postgres -c "DROP DATABASE IF EXISTS iam WITH (FORCE)"
> docker exec -i postgres18 psql -U postgres -d postgres -c "CREATE DATABASE iam"
> # 然后重启后端：AutoMigrate 重建全部表；再打开 /install 重新完成一次初始化
> ```
>
> `WITH (FORCE)`（PG 13+）会断开仍连着该库的会话，因此后端不必先停。旧库中残留的列/表不再被读写，属预期。确需保全旧数据时，在升级前自行执行一次性 SQL 导出/回填。
>
> **不要试图手工 `ALTER` 过渡**：`AutoMigrate` 不删不改既有列，结构差异（列改名、类型变更、布尔列改枚举）只能靠删库重建收敛；手工改类型后留下的旧值（如布尔 `true`/`false`）不是合法枚举值（枚举取 `active`/`suspended`、`enable`/`disable`），读取端会落到默认分支。确需保全业务数据时，先导出数据、按当前列口径人工映射后再导入。
>
> **重建后若出现登录态异常**（Redis 里仍有指向已消失用户的 SSO 会话），**按前缀**清理本项目的键即可，不要 `FLUSHDB`——本地 Redis 容器常与其它项目共用：
>
> ```bash
> docker exec -i redis7 redis-cli --scan --pattern 'iam:oidc:*' | xargs -r docker exec -i redis7 redis-cli DEL
> ```
>
> **重建会让 RP 侧（Gitea / RustFS 等）的 OIDC 绑定失效——这是预期现象，不是 bug**。OIDC `sub` 为 `person:<personID>`，而 `personID` 是 `iam_person` 表主键、随行创建（见 `sso-oidc-concepts.md` §3.4），因此同一自然人重建后 `sub` 改变：
>
> - RP 侧按 `sub` 存的账号绑定全部失效 → 表现为**重复建号**，或停在 RP 的「关联账号/绑定已有账号」页（Gitea 的典型表现）；
> - 若浏览器仍持有重建前的 IAM 会话（Redis 未清理），授权请求会用**旧** `sub` 找 person，查不到时 userinfo 只返回 `sub`，RP 会报"缺少 email/preferred_username"之类的字段缺失错误——这正是上面按前缀清 `iam:oidc:*` 的原因；
> - 处置：清 Redis 会话后用 IAM 账号重新登录一次，RP 侧重新建号或重新关联即可（本地开发无业务数据，重建绑定最省事）。

### 2.4 首次初始化（安装页引导）

全新库（或按 §2.3 重建后的库）在第一次可用之前必须完成一次初始化：schema 由后端启动时的 `AutoMigrate` 建好，内置数据（平台租户、根部门、两个内置应用与 OAuth 客户端、内置菜单与角色、内置管理员、内置 app-less API 资源 `rpapi` / `iam_exchange`）则由安装页**一次性**写入。这一步必须由部署人员本人完成——不能用脚本绕过，也没有任何"镜像内置默认口令"可用。

1. **准备数据库**：目标库为空；`AutoMigrate` 会在后端启动时自动建表，不需要手工建表，也不需要（也不应该）预置任何数据。
2. **带一次性初始化令牌启动后端**：

   ```bash
   # 令牌是部署期的一次性机密，建议用长随机串；不要写进 config.yaml，也不要进镜像
   export BOOTSTRAP_TOKEN="$(openssl rand -hex 32)"
   make run APP=gateway
   ```

   > 令牌有两个来源：**环境变量 `BOOTSTRAP_TOKEN`（优先）** 与配置项 `install.bootstrapToken`（回落，本地开发的 dev 配置里已有 `dev-bootstrap-token`）。**两个来源都为空时 `/install/initialize` 整体不可用**：`GET /install/status` 回 `tokenRequired=false`，提交返回 HTTP 503（错误码 `107002`）。这是 fail-closed 设计——宁可"没人能初始化"，也不能让一个没有令牌保护的写接口在公网裸奔。生产建议**只**用环境变量/Secret，把 `install.bootstrapToken` 留空：`config.yaml` 入库，长期令牌放在里面会随代码一起分发。

3. **打开安装页**：先启动登录门户（`pnpm dev:login`，:4000，在仓库根执行），浏览器访问 `http://localhost:4000/install`；未初始化时访问 `http://localhost:4000/login` 也会被 `InstallGuard` 自动跳到这里。页面共三步，但**只有第三步发一次写请求**（`POST /install/initialize`，其余校验都在浏览器内完成）：

   1. **租户**：平台租户名称（默认「平台运营中心」，留空由后端取默认值）；
   2. **管理员**：初始管理员用户名、密码、确认密码、姓名、邮箱 / 手机号（邮箱与手机号**至少填一个**）；
   3. **内置数据确认**：核对将写入的内置数据，并粘贴 `BOOTSTRAP_TOKEN` 的值（作为请求头 `X-Bootstrap-Token` 发送，不写入浏览器存储）。

   管理员口令**由运维在这里自己设定**：后端不预置任何默认口令（不存在 `credential.BootstrapAdminPassword` 这类内置口令），服务端按 `credential.ValidateStrength` 校验 **8–128 位且同时包含大写字母、小写字母与数字**，不满足当场拒绝（HTTP 400，错误码 `107006`）。内置控制台的 OIDC 回调地址来自配置 `oidc.consoles`（留空则用内置默认值，见 `configuration-reference.md`）。

4. **确认提交**：后端在**单个事务**内写入全部内置数据，返回管理员用户名、登录地址与控制台入口；页面提示"内置数据已写入，后续启动不会再重复写入"。之后即可用刚设定的账号登录 platform-admin-web（:4001）/ tenant-admin-web（:4002）。

**初始化同时建立 Host 路由的前提数据**：`POST /install/initialize` 在同一事务内除了平台租户、根部门、内置应用/菜单/角色与内置管理员，还会播种两类与多 Host 直接相关的行——

- 两个内置 OIDC 客户端：`platform_admin_web`、`tenant_admin_web`，`issuer` = 平台 issuer（即 `oidc.issuer`），`token_endpoint_auth_method=none`、`require_pkce=enable`、`source=builtin`、`status=enable`；回调地址取 `oidc.consoles`；
- 平台 console binding：`host = url(oidc.issuer).Host`（**含端口**）、`tenant_id` = 平台租户、`issuer` = 平台 issuer、`client_id`/`audience` = `platform_admin_web`、`kind=platform`、`status=enable`。

初始化**不**播种任何 tenant kind binding：建 D 租户时落一条 `draft` binding，primary 域名 activate 时同事务创建 D console client（`tenant_console`）并回填 binding 的 issuer/client_id/audience，再由 `POST /v1/platform/console-bindings/{bindingID}/enable` 启用。

**Host 解析常开（v3 去开关）**：`oidc.enableHostBinding` 已删除，Host 解析中间件在 gateway 组合根**恒挂载**。空库启动时，`BootstrapGuard` 只放行**精确列举**的安装入口（`GET /install/status`、`POST /install/initialize`）与 `/oidc` 健康/发现端点（不放行 `/install/*` 通配）；完成初始化后 platform binding 就绪，各管理入口按 Host 正常登录。**拓扑定死**：公共 gateway 只承载 platform/central Host，收到 D 类型 Host 一律 404；D 域只进对应 `tenant-pin`（`PinnedTenant`）专用实例。部署矩阵、`PinnedTenant`/`DedicatedD`、kill-switch（`hostBindingKillSwitch`，只摘 D 流量返 503、不跳 resolver）见 [configuration-reference.md](configuration-reference.md) §8.5 与 §5.1。

**安全约束（部署必读）**：

- **引导令牌是部署期一次性机密**：只在引导期间设置，初始化完成后应立即从运行环境（若用了配置文件则连同 `install.bootstrapToken`）移除；它不该长期留在生产环境里。
- **`/install` 只应在受信网络内可达**：它不需要登录态，唯一门禁就是这个令牌。若部署机在公网可达，推荐用 **SSH 端口转发**在本地打开，不要把安装页暴露到公网：

  ```bash
  # 在本地机器执行：把部署机的 login-web 与后端端口映射到本地，无需对外暴露 /install
  ssh -N -L 4000:127.0.0.1:4000 -L 8100:127.0.0.1:8100 deploy@<host>
  # 然后本地浏览器访问 http://localhost:4000/install
  ```

  完成初始化后关闭转发；不要在负载均衡 / 反向代理上长期暴露 `/install/*`。
- **端点会永久自锁**：初始化成功后再次调用 `/install/initialize` 一律返回 HTTP 409（错误码 `107000`），重启、换副本都不会解除；`GET /install/status`（公开、只读）回 `initialized=true`，可给部署脚本或监控用来确认状态。
- **完成后的入口是「控制台」，不是 `/login`**：登录页必须由 OIDC 授权请求带着 `authRequestID` 打开，
  直接访问 `/login` 无法登录。因此①初始化完成页的「下一步」按钮与 `/install/status` 回显的 `consoles`
  都是**控制台浏览器入口**（`oidc.consoles.*.initiateLoginURI`，打开后 SPA 自动 `signinRedirect`）；
  ②登录页在缺 `authRequestID` 时会自动整页跳转到该入口，不再展示错误态。
  入口地址必须在 `oidc.consoles` 里显式配置（见 configuration-reference.md §8.4 的启动期校验）。
- **未初始化期间业务端点不可用是预期行为**：`pkg/middleware.BootstrapGuard` 会把业务端点拦成 HTTP 409（错误码 `107004`），只放行精确列举的安装入口（`GET /install/status`、`POST /install/initialize`）与 `/oidc` 的健康检查 / 服务发现 / 登出端点。集成方在初始化前探测收到 409，属正常引导态，不是服务故障。

### 2.5 存量库升级

本项目的 schema 与**写入约束**由代码定义、由启动时的 `AutoMigrate` 收敛到目标结构（幂等，只补建缺失的表/列/索引，不删列、不改名），代码侧**没有迁移脚本**。因此存量库升级只有两条路径：

1. **删库重建 + 重新引导（标准路径）**：开发/测试库一律走这条——按 §2.3 删库重建，`AutoMigrate` 建出当前结构，再按 §2.4 完成 `POST /install/initialize`。内置数据只由这次引导写入，结构差异不需要也不存在逐版本迁移步骤。
2. **需保全数据时的一次性 SQL**：已上线库且不能重建时，由运维在**开门禁前**手工执行 §2.5.2 的 5 条 SQL（回填、前置检查、对账、告知清单）。这类 SQL 只落在部署文档、**不进启动流程**。

#### 2.5.1 代码侧无需迁移，行为由开关控制

准入层的存储是表 `iam_user_application`（列 `tenant_id`、`user_id` 指向 `iam_user.id`——含成员与服务账号、`app_id`、`status`（具名枚举 `enable`/`disable`，撤销 = 置 `disable` 保留行）、`source`（`manual`/`role`/`provision`）），以及部分唯一索引 `iam_uk_user_application_active (tenant_id, user_id, app_id) WHERE deleted_at IS NULL`。**AutoMigrate 只补建缺失的表/列/索引**，因此升级代码本身不需要任何迁移动作。

判定式是单一实现 `pkg/core/application` 的 `Usable` / `CheckUsable`：

> 可用 ⟺ `iam_application.status=enable` ∧ `iam_tenant_application.status=enable` ∧ `iam_user_application.status=enable`

行为由配置开关 **`oidc.enforceAppAccess`** 控制（yaml `oidc.enforceAppAccess`，Go 字段 `pkg/config.Config.OIDC.EnforceAppAccess`，**默认 `false`**）：

| 开关 | 行为 |
|---|---|
| `false`（默认） | 令牌签发与登录链路与关闭态**完全等价**：`iam_user_application` 照常写入，但读取点全部不生效 |
| `true` | 登录期早拒（错误码 `110016`）；登录页租户列表按准入过滤；令牌签发兜底拒绝（授权码流 `access_denied`、刷新流 `invalid_grant`）；静默登录在本客户端所属应用下**无任何有准入的租户**时渲染无权限页（HTTP 403，不走"清 Cookie 回登录页"分支，避免登录死循环） |

因此铺数据期间**不必停服、也不必改代码**：部署新代码（`AutoMigrate` 建表）→ 保持开关关闭 → 执行回填 → 核查与盘点 → 打开开关。回滚只需把 `oidc.enforceAppAccess` 改回 `false` 并重启（表与数据保留，无副作用）；彻底移除能力才需要删表（不可逆，需审批与备份）。

#### 2.5.2 已上线库的一次性回填 SQL

仅在**需要保全旧库数据**时执行；由运维在**开门禁前**依序运行（语句 3 / 4 / 5 是前置检查、对账与盘点，不改数据）：

```sql
-- 1) 现有角色绑定 → 准入（source=role）
INSERT INTO iam_user_application (id, tenant_id, user_id, app_id, status, source, created_at, updated_at)
SELECT gen_random_uuid()::text, ur.tenant_id, ur.user_id, r.app_id, 'enable', 'role', now(), now()
FROM iam_user_role ur JOIN iam_role r ON r.id = ur.role_id AND r.deleted_at IS NULL
WHERE ur.deleted_at IS NULL AND r.app_id <> ''
ON CONFLICT DO NOTHING;

-- 2) 内置管理员：补齐"本租户全部订阅且启用的应用"，避免开门禁后无法自救（source=provision）
INSERT INTO iam_user_application (id, tenant_id, user_id, app_id, status, source, created_at, updated_at)
SELECT gen_random_uuid()::text, ur.tenant_id, ur.user_id, ta.app_id, 'enable', 'provision', now(), now()
FROM iam_user_role ur
JOIN iam_role r  ON r.id = ur.role_id AND r.deleted_at IS NULL
JOIN iam_tenant_application ta ON ta.tenant_id = ur.tenant_id AND ta.status = 'enable' AND ta.deleted_at IS NULL
JOIN iam_application a ON a.id = ta.app_id AND a.status = 'enable' AND a.deleted_at IS NULL
WHERE ur.deleted_at IS NULL AND r.source = 'builtin' AND r.admin_type = 'admin'
ON CONFLICT DO NOTHING;

-- 3) 开门禁前的前置检查：列出未绑定应用的客户端（将因 fail-closed 不可用）
SELECT id, code, app_id FROM iam_application_client WHERE app_id = '' AND deleted_at IS NULL;

-- 4) 对账：应返回 0（存在角色但无准入的行数）
SELECT count(*) FROM iam_user_role ur
JOIN iam_role r ON r.id = ur.role_id AND r.deleted_at IS NULL
LEFT JOIN iam_user_application ua ON ua.tenant_id = ur.tenant_id AND ua.user_id = ur.user_id
     AND ua.app_id = r.app_id AND ua.status = 'enable' AND ua.deleted_at IS NULL
WHERE ur.deleted_at IS NULL AND r.app_id <> '' AND ua.id IS NULL;

-- 5) 【开门禁前的升级告知清单】按判定式干跑：列出开门禁后将失去某应用访问的存量成员
--    口径：租户 active、订阅 enable、应用 enable，但该成员没有 enable 的 grant。
--    （租户/成员已停用者可忽略——他们本来也登不进。）
SELECT u.tenant_id, u.id AS user_id, p.username, a.code AS app_code
FROM iam_user u
JOIN iam_tenant t  ON t.id = u.tenant_id AND t.status = 'active' AND t.deleted_at IS NULL
JOIN iam_person p  ON p.id = u.person_id AND p.deleted_at IS NULL
JOIN iam_tenant_application ta ON ta.tenant_id = u.tenant_id AND ta.status = 'enable' AND ta.deleted_at IS NULL
JOIN iam_application a ON a.id = ta.app_id AND a.status = 'enable' AND a.deleted_at IS NULL
LEFT JOIN iam_user_application ua ON ua.tenant_id = u.tenant_id AND ua.user_id = u.id
     AND ua.app_id = ta.app_id AND ua.status = 'enable' AND ua.deleted_at IS NULL
WHERE u.deleted_at IS NULL AND ua.id IS NULL
ORDER BY u.tenant_id, a.code;
```

**执行顺序**：语句 1 → 2 → 3/4/5。语句 2 在语句 1 之后跑通常只补少量行甚至 0 行——语句 1 已把"有角色者"的准入补齐，只有当某管理员的**订阅应用**超出其角色覆盖范围时语句 2 才追加（两条都是 `ON CONFLICT DO NOTHING`，可重复执行）。**以语句 4 的对账结果为准**：返回 `0` 才算铺数据完成，不要以"插入行数"判断。

两条说明：

1. 回填行的 `id` 用 `gen_random_uuid()`（v4），与 Go 侧 UUIDv7 不一致；**仅影响按 ID 的排序倾向，无功能影响**。若要求一致，改由一次性 Go 脚本执行。
2. **不批量开通**。准入的语义是"逐个授权、默认拒绝"，因此回填**只覆盖语句 1（有角色者）+ 语句 2（内置管理员）**，其余成员的准入由租户管理员在控制台按需分配。**这条口径的代价必须显式承担**：开门禁后，原先靠"订阅即全员可用"获得访问的**无角色成员会失去访问**。处置方式是把语句 5 的清单作为**升级告知与运维工单来源**，而**不得**在代码里补默认开通。

#### 2.5.3 MCP 用户委托授权（`resource_delegated` profile）升级、启用与回滚

**Schema（全部由启动时 AutoMigrate 只增，无手工迁移脚本）**

- 新增表（10 张）：`iam_oauth_grant`、`iam_oauth_grant_request`、`iam_oauth_cimd_client`、`iam_oauth_trust_domain`、`iam_oauth_cimd_policy`、`iam_oauth_auth_code`、`iam_oauth_access_token`、`iam_oauth_refresh_token`、`iam_api_resource_scope`、`iam_tenant_api_resource`；对应普通索引/部分唯一索引（含 `iam_uk_oauth_grant`、`iam_uk_oauth_trust_domain`、`iam_uk_oauth_cimd_policy`）由 `AutoMigrateAll` 一并幂等创建。
- 既有表新增列：`iam_api_resource` 增加 `resource_kind`（`api`/`mcp`，默认 `api`）、`owner_tenant_id`、`description`、`logo_url`、`terms_url`、`privacy_url`、`verification_status`（`pending`/`verified`/`failed`，默认 `pending`）、`verified_at`、`verified_by`；`iam_application_client` 增加 `allow_resource_authorization`（`enable`/`disable`，默认 `disable`）；`iam_audit_log` 增加 `client_id_hash`（`varchar(64)`，CIMD 长 `client_id` 摘要）。
- 全局表 `iam_oauth_cimd_client` / `iam_oauth_trust_domain` / `iam_oauth_cimd_policy`（及既有 `iam_api_resource`）不参与租户插件过滤，已登记 `tenantScopeSkipTables`。**不写迁移脚本**；需要保全数据时按 §2.5.2 的方式做一次性 SQL，不塞进启动流程。
- **启动期 seed**：除 §2.6 新增的内置菜单外，本能力不新增启动期内置数据（资源、scope、订阅、信任域、CIMD 策略与客户端 opt-in 都由管理面写入）；已初始化库无需为此补资源数据，L1 之后新增菜单仍按 §2.6 由运维手工补录。

**启用开关（先备数据，后开开关）**

1. 配置 `oidc.resourceProfileEnabled: true`（默认 `false`）并滚动重启承载 OP 的 `auth` / `gateway`；同时确认 Redis 可用、`oidc.keys` 有 active 签名密钥（任一缺失启动期 fail-closed）。若同意页与后端跨源（如 dev 的 login-web :4000 → gateway :8100），把 login-web origin 配进 `oidc.resourceConsentAllowedOrigins`（`oidc.frontendLoginURL` 的 origin 已自动并入，无需重复；严格 CORS 不继承 `corsAllowOrigins`）。
2. **域名验证**：租户「自有资源」的 `audience` 必须是本租户拥有且已通过验证的域名 host（`iam_domain` 精确命中 `verified` / `tls_ready` / `active`）；资源创建时一次性计算 `verification_status`（命中为 `verified`，否则 `pending`；`pending` 资源不可被订阅、不可签发令牌）。**当前没有单独的资源验证接口或后台回填**，`pending` 不会自动转 `verified`——先完成域名验证，再创建资源；已建 `pending` 资源需删除后重新创建。
3. **资源、scope 与启用**：租户台「授权管理 → 自有资源」创建 MCP 资源（`POST /v1/tenant/mcp-resources`，需绑定一个租户自有且 `enable` 的应用；`audience` 为 HTTPS URL 且全局唯一、创建后不可改），随后配置资源 scope（`/v1/tenant/mcp-resources/{resourceID}/scopes`）并把资源 `status` 置位 `enable`（`PATCH /v1/tenant/mcp-resources/{resourceID}/status`；新资源默认 `disable`）。资源归属租户自用无需订阅。
4. **其他租户订阅**：租户台「资源目录」订阅（`POST /v1/tenant/api-resource-subscriptions`）；仅允许订阅他租户的 `enable` + `verified` MCP 资源（自己的资源不可订阅），订阅状态 `enable` 才可用于准入。
5. **客户端 opt-in**：预注册 OAuth 客户端需把 `allow_resource_authorization` 置为 `enable`（默认 `disable`，OAuth 客户端编辑页/接口），且客户端 `status=enable`、具备 `authorization_code` grant 与已登记 redirect；CIMD（URL `client_id`）不受该列控制。该列不改变旧 OIDC 的 grant/PKCE/redirect 语义，也不影响 `client_credentials`。
6. **CIMD 信任域**：使用 URL `client_id` 时，平台台「授权治理 → 信任域」登记 `purpose=cimd` + `status=enable` 的域（精确或 `*.example.com`，只匹配子域）；旧 OIDC 的 CIMD 还需「CIMD 旧 OIDC 策略」`iam_oauth_cimd_policy` 的启用绑定（资源 profile 不读该绑定）。
7. **用户应用准入**：资源 profile 的实时准入固定调用 `application.CheckUsable`（资源绑定 `app` 启用 ∧ 租户订阅该应用启用 ∧ `iam_user_application` 成员准入启用）；目标用户需对资源绑定应用有可用准入（角色授权或控制台授予），否则换码/刷新失败为 `invalid_grant`。
8. 平台 admin 角色需补录/授权新增菜单（§2.6 的 2026-12-24 清单）；然后按 §2.7 与 §3 的 `e2e/mcp-auth` 步骤核对。

**V10 回滚（关闭 resource profile）**

- 把 `oidc.resourceProfileEnabled` 置回 `false` 并滚动重启 auth/gateway。关闭后平台 issuer 上带 `resource` 的 `/oidc/authorize` 与 `/oauth/resource/consent` 直接拒绝（404 JSON，不回落旧 OIDC）；资源 token 的换码/刷新/撤销/内省不再路由资源 profile；旧 OIDC / 服务账号 / 目录 API 行为不变。
- **已签发的资源 access token 是离线 JWT，仍会按自身 `exp` 在资源服务器侧有效（TTL ≤ 900s），最晚到 `exp` 失效**；refresh 不再可用。**不要删表/清数据**：`iam_oauth_*` 与 `iam_api_resource*` / `iam_tenant_api_resource` 保留；重新开启开关即恢复路由（已撤销的 grant 不会复活，需用户重新同意）。
- **依赖升级回退**：仅当 `zitadel/oidc` v3.56.0 升级本身引发旧 OIDC 回归时，才按 v3.47.5 回退 `go.mod/go.sum` 并关闭 RFC 9207 声明（回退 T1 相关改动）；**回退到 v3.47.5 时不得同时保持资源 profile 启用**（本期资源 profile 发布基线为 v3.56.0 + 原生 RFC 9207）；先保持 `resourceProfileEnabled=false` 回到旧 OIDC 基线，再评估修复。

### 2.6 版本升级时的菜单变更清单

**菜单行归运维**：L1 首次初始化只写入一次内置菜单，之后菜单由「菜单管理」页维护（可新增根菜单/子菜单，可删除任意菜单）。因此**版本升级带来的新菜单不会被自动下发**，升级后需要人工补录。

```bash
# 打印内置菜单的完整 15 字段清单（Markdown 表格）
make print-builtin-menus
```

用法：

1. 升级前先跑一次，留存当前输出的旧清单；
2. 升级后再跑一次，`diff` 两份输出——**新增的行就是需要手工补录的菜单**；
3. 在对应控制台的「菜单管理」页按清单录入：先建 `type=directory` 的父级，再建子菜单（`parentCode` 指向父级的 `code`）；
4. 清单里后 5 列（`redirect` / `hidden` / `externalLink` / `keepAlive` / `status`）是**建表列默认值**，照填即与首次初始化产物一致；
5. 新菜单若属于某个角色的默认可见范围，再去「角色管理」页补授权（目录菜单不需要授权）。

> **不要复用已下线菜单的 `code`**：首次初始化引导按不可见的 `seed_key` 认行，而 `seed_key` 只在创建时写入、之后不变；且库一旦初始化，引导永久自锁，代码里改了 `code` 既不会改动已有行、也不会补建新行。升级新增菜单请用新的 `code`。
>
> **漏补菜单的后果是"导航里看不到"，不是"接口 403"**：菜单不参与 API 鉴权（权限由角色与字段权威决定）。因此漏补只影响可用性，不会造成越权，可以从容补录。

#### 2026-12-24 MCP 用户委托授权：新增内置菜单

MCP 用户委托授权在 `pkg/seed/builtin_menu.go` 新增以下内置菜单（已初始化库不会自动下发，按本节上面的 `make print-builtin-menus` 流程补录；新菜单需为新 `code`，不要复用已下线 code）：

- **平台台（`platform_admin`）**：目录 `grp-oauth`（授权治理，顶级，sort 5）及子菜单 `oauth-trust-domain`（信任域，`/mcp/trust`，sort 1）、`oauth-quota`（配额，`/mcp/quota`，sort 2）、`oauth-audit`（授权审计，`/mcp/audit`，sort 3）、`oauth-revoke`（兜底撤销，`/mcp/revoke`，sort 4）。按 `make print-builtin-menus` 的「授权」清单，把这 4 个叶子授给平台 admin 角色（目录菜单不参与授权）。
- **租户台（`tenant_admin`）**：目录 `grp-mcp`（授权管理，顶级，sort 7）及子菜单 `mcp-catalog`（资源目录，`/mcp/catalog`，sort 1）、`mcp-resources`（自有资源，`/mcp/resources`，sort 2）、`mcp-grants`（授权记录，`/mcp/grants`，sort 3）。按清单把这 3 个叶子授给租户 admin 角色（`pkg/core/tenant.ProvisionMenuSeedKeys` 已包含三个叶子，新建租户自动带；存量租户需手工补授权）。
- 个人中心「我的授权」是个人中心里的 Tab（`packages/ui/src/ProfileCenter.tsx`），不是菜单，不需要补录。
- 菜单只是导航入口，不参与 API 鉴权；漏补只会导致页面导航不可见，不会越权。

#### 2026-12-23 服务账号 P0：存量库补数清单

服务账号 P0 新增的 3 张表（`iam_service_account_credential` / `iam_api_resource` / `iam_service_account_scope`）与 5 条索引由启动时的 `AutoMigrate` 自动建出；**内置数据不会自动下发**，已初始化库需在升级时补做（建议先备份；全部可重跑）：

1. 补齐内置 app-less API 资源：`make ensure-api-resources`（或 `APP_CONFIG_PATH=/path/to/config.yaml make ensure-api-resources`；命令从配置的 `db_configs` 里取 `service=iam` 的 DSN）。成功判据：`SELECT audience, app_id, status FROM iam_api_resource WHERE audience IN ('rpapi','iam_exchange');` 返回两行，均为 `app_id=''`、`status='enable'`；重复执行应返回 `ensure-api-resources: created=0 updated=0 unchanged=2`。
2. 按 §2.6 的 `make print-builtin-menus` 清单补菜单并授权：
   - 新增租户端「服务账号」`service-account`（顶级，`/service-account`，sort 4）与平台端「API 资源」`api-resource`（`grp-app` 下，`/api-resources`，sort 3）；
   - 把 `service-account` 授给各租户的 `tenant_admin` 管理员角色、把 `api-resource` 授给 `platform_admin` 管理员角色；
   - 软删已下线的旧「API密钥」`tenant-api-key` 菜单及其 `iam_role_menu` 授权（存量库由运维下线）。
3. 存量 `iam_application_client.grant_types` 中的 `client_credentials` 已不再被接受（`OIDCClient.GrantTypes` 不映射该值），可清掉；旧 `iam_api_key` 不再被任何代码读写，确认无旧调用方后可按运维清理流程删除该表/行（或按约定留作残留表）。

#### 连接器归属（平台级全局对象）

连接器是**平台级全局对象**：表 `iam_connector` 用 `default_tenant_id` 记录默认归属租户，控制台入口是平台菜单 `{appCode:platform_admin, parentCode:grp-platform, name:身份连接器, code:connector, path:/connector, icon:connector, sort:3, component:/connector/index, type:menu, visibility:admin}`（已授予平台 admin 角色，否则平台侧栏不显示）。

内置菜单不会被"版本升级自动下发"：开发/测试库按 §2.3 删库重建 + §2.4 重新引导后即为该形态；存量库若缺该菜单，按本节上文的 `make print-builtin-menus` 流程补录，并在「菜单管理」页把已下线的旧菜单删除（软删即可）。

> 代码里没有「退役菜单清单」这类启动期自动清理机制：菜单的下线与调整完全由运维在控制台完成（详见 `system-design.md` §4.5）。

### 2.7 验证 OIDC Provider

```bash
# 初始化状态（公开只读；initialized=false 说明还没走 §2.4 的安装页）
curl http://localhost:8100/install/status

# 服务发现
curl http://localhost:8100/oidc/.well-known/openid-configuration

# RFC 8414 元数据（平台 issuer；与上面的 OIDC Discovery 返回同一份快照，逐字节一致）
curl http://localhost:8100/.well-known/oauth-authorization-server/oidc

# JWKS
curl http://localhost:8100/oidc/keys

# 健康检查
curl http://localhost:8100/oidc/healthz
```

核对要点：

- 平台 issuer 的 OIDC Discovery 与 RFC 8414 中 `issuer` 都是平台值，`authorization_endpoint` / `token_endpoint` / `jwks_uri` 等一致，且声明 `authorization_response_iss_parameter_supported: true` 与 `client_id_metadata_document_supported: true`；自定义域 Host 的 `issuer` 是各自 `https://<域名>/oidc`，不声明 CIMD。
- **不存在 `/oauth-as` 公开路由**：`curl -s -o /dev/null -w '%{http_code}\n' http://localhost:8100/oauth-as/authorize` 应为 `404`（不是 200/302）。
- 平台 Host 上资源同意入口存在：`curl -s -i 'http://localhost:8100/oauth/resource/consent'`。`resourceProfileEnabled=false` 时为 404 JSON（`resource authorization profile is disabled`）；开启且无 `consent_token` 时为 403 JSON（`consent_token is required`）——**不是 5xx，也不是 SPA HTML**（若返回 HTML，说明反向代理未把 `/oauth/` 转发到 gateway，见 §4）。
- Host 解析常开后，每个 Host 的 `/.well-known/openid-configuration` 应返回该 Host 自己的 `issuer`；公共 gateway 的 D Host 返 404，跨 Host 验证步骤见 §5.2。

### 2.8 当前结构的不变式核查（按需，不是迁移）

本项目的 schema 与写入约束**没有需要执行的迁移脚本**：`AutoMigrate` 只补建缺失的表/列/索引、启动期不写数据（见 §2.4）。新增的字段校验只体现为**拒写点**——它约束的是"新写入"，**不会自动纠正已落库的存量行**。因此升级前按下面三项核查一次即可，**只有查出违规行才需要修**。

#### 2.8.1 内置 OAuth 客户端必须保持 public + 强制 PKCE

`platform_admin_web` / `tenant_admin_web` 是浏览器 SPA，必须 `token_endpoint_auth_method='none'`
且 `require_pkce='enable'`（RFC 6749 §10.1 / RFC 10017 §6.3.3.1，判据见
[sso-oidc-concepts.md](sso-oidc-concepts.md) §3.6）。控制台不允许修改这两列（报 `100825`）。

```sql
-- 应返回 0 行；有结果即存量行违反不变式（已软删的行不算）
SELECT id, tenant_id, code, name, token_endpoint_auth_method, require_pkce
FROM iam_application_client
WHERE source = 'builtin' AND deleted_at IS NULL
  AND (token_endpoint_auth_method <> 'none' OR require_pkce <> 'enable');
```

- 命中 `require_pkce = 'disable'`：**静默的安全降级**——登录不会坏，只是丢掉了公共客户端唯一的补偿控制。
  成因：`Update` 把该列无条件全量写入时，任何省略 `requirePKCE` 的调用都会把它归一为 `disable`。
- 命中 `token_endpoint_auth_method <> 'none'`：该控制台的登录与静默续期**已经是坏的**（前端只传 `client_id`、
  不持密钥，而 token 端点要求认证 → `invalid_client`）。

> **务必在发布前端之前修**：控制台的认证方式下拉对内置客户端已置灰。若存量值是空串，表单的必填校验会
> 阻止保存，运维将失去"在界面上改回 `none`"这条自救路径（改动前该下拉可编辑，所以能自救）。

```sql
-- 一次性修复：交给执行方在升级前运行（本项目不把这类 SQL 塞进启动流程，见 system-design.md §4.5）
UPDATE iam_application_client
SET token_endpoint_auth_method = 'none', require_pkce = 'enable', updated_at = now()
WHERE source = 'builtin' AND deleted_at IS NULL
  AND (token_endpoint_auth_method <> 'none' OR require_pkce <> 'enable');
```

#### 2.8.2 认证方式不得为空串

`token_endpoint_auth_method` 为空串不是合法枚举：读取端会落到 fail-closed 的 `private_key_jwt` 分支
（`apps/auth/internal/core/oidcop/client.go` 的 `default`），该客户端在令牌端点随之不可用。
空串只可能来自全量写入的行为（省略该字段的 PUT 会把它刷成空串）。

```sql
-- 应返回 0 行
SELECT id, tenant_id, code, name, source, token_endpoint_auth_method
FROM iam_application_client
WHERE token_endpoint_auth_method = '' AND deleted_at IS NULL;
```

修复要按客户端的**真实形态**取值：浏览器 / 移动端 → `none`（并同时 `require_pkce = 'enable'`，
`none` 客户端不强制 PKCE 等于放弃唯一的补偿控制）；服务端 → `client_secret_basic` 或 `client_secret_post`。
**不要一律刷成 `none`**——`none` 意味着该客户端在令牌端点免认证，对服务端接入是降级。

#### 2.8.3 公共客户端名下残留的密钥（可选清理）

为 `none` 客户端签发过的密钥不会被自动清理，但**已无实际效力**：`none` 客户端在令牌端点从不出示
凭据，`client_credentials` 通道也显式拒绝 `AuthMethodNone`（`oidcop/storage.go` 的 `ClientCredentials`），
因此不构成泄露风险，不修也能正常跑。仅作卫生清理：

```sql
-- 列出残留密钥
SELECT s.id, c.code, s.value_prefix, s.created_at
FROM iam_application_client_secret s
JOIN iam_application_client c ON c.id = s.application_client_id
WHERE c.token_endpoint_auth_method = 'none'
  AND s.revoked_at IS NULL AND s.deleted_at IS NULL AND c.deleted_at IS NULL;
```

处置：在客户端详情页逐条「删除密钥」，或 `UPDATE iam_application_client_secret SET revoked_at = now() WHERE id = '...'`
（保留审计痕迹优于物理删除）。

> `iam_application_client` 与 `iam_application_client_secret` 都是软删除（`deleted_at`，来自 `gormdao.BaseEntity`），
> 所以上面的核查 SQL 都显式带 `deleted_at IS NULL`，避免把已删行误算成违规。

## 3. 测试

```bash
# 运行指定应用测试（推荐；gateway 只做聚合、没有测试用例，请用 auth/platformadmin/tenantadmin）
make test APP=auth

# 全量测试（go.work 在仓库根，且按路径逐个 use 模块）
go test ./apps/auth/... ./apps/gateway/... ./apps/platformadmin/... ./apps/tenantadmin/... ./pkg/... ./sdk/... ./contract/...

# 指定包 / 单个用例
cd pkg && go test ./core/user/ -run TestCreate_NewPersonWithDeptRelations -v
cd pkg && go test ./credential/ -run TestHashSecret_Golden -v

# 覆盖率
cd apps/platformadmin && go test ./internal/... -coverprofile=coverage.out
go tool cover -html=coverage.out

# Lint / vet
make lint
for m in apps/auth apps/gateway apps/platformadmin apps/tenantadmin pkg sdk contract; do (cd $m && go vet ./...); done
```

> **为什么不能写 `go test ./...`**：根 `go.work` 用 `use (./contract ./pkg ./sdk ./apps/auth …)` 逐个列出模块，仓库根本身不是模块，因此 `go test ./...` 会报 `directory prefix . does not contain modules listed in go.work`（`./apps/...` 也不行，`apps` 不是模块）。要么显式列出各模块目录（`./contract/... ./pkg/... ./sdk/... ./apps/<app>/...`），要么进入某个模块目录内跑 `./...`（`make lint` 就是用后者遍历模块）。

**单元测试约定**：auth / platformadmin / tenantadmin 各自的 `testutil.SetupSQLite(t, entities...)` 注册内存 SQLite 为全局 iam 库，服务内 `dao.NewXxxDao()` 自动落测试库，直接断言真实 dao 行为（gateway 无 `testutil`，因为它只在 `app.go` 里挂载各应用域；目录域测试在 `pkg/appassembly/directory`）。RP 侧能力另有一套不依赖 DB 的测试：`cd sdk && go test ./...`（`make test-sdk`，另含 `cd contract && go test ./...` 契约测试与 `make test-sdk-server`，后者目标名保留但实际跑 `./pkg/appassembly/...` 装配内核测试）。需要真实 PostgreSQL/Redis 的集成测试用 `pkg/testsetup`（`Initialize`/`Done`/`NewCtx`，读取 `apps/<app>/config/config.yaml`）。

**e2e（Playwright，浏览器全流程）**：

```bash
cd e2e
npm install
npx playwright install chromium
# 前置：PostgreSQL + Redis + 后端（gateway，带 BOOTSTRAP_TOKEN）+ 三个前端应用已启动，
#       且已由 global-setup 通过 /install/initialize 完成首次初始化（见 e2e/README.md）
npx playwright test
```

覆盖场景：首次登录、SSO 免密、登出即失效、双向 SSO、全局登出（SLO）、Cookie 隔离等（详见 `e2e/README.md`）。

**MCP 单 issuer 黑盒验收（`e2e/mcp-auth`，Go、仅标准库、自带局部 `go.work`）**：

```bash
cd e2e/mcp-auth

# 无环境变量：纯编译/协议用例全部 skip，退出码 0（skip 不算通过）
go test ./...

# 连已启动并完成 /install/initialize 的实例（示例：本地 gateway :8100）
MCP_VERIFY_BASE_URL=http://localhost:8100 \
MCP_VERIFY_USERNAME=admin MCP_VERIFY_PASSWORD=Admin123 \
go test -v ./...

# 只跑元数据 / RFC 8414 / 共享 JWKS 等
go test -v -run 'TestV1_|TestV11_|TestV14_' ./...
```

主要环境变量（完整表与 skip 语义见 `e2e/mcp-auth/README.md`）：`MCP_VERIFY_BASE_URL`（origin，如 `http://localhost:8100`）、`MCP_VERIFY_ISSUER`（默认 `{BASE_URL}/oidc`）、`MCP_VERIFY_OIDC_CLIENT_ID` / `MCP_VERIFY_OIDC_REDIRECT_URI`、`MCP_VERIFY_USERNAME` / `MCP_VERIFY_PASSWORD`（成功授权流所需）、`MCP_VERIFY_TENANT_ID`、资源夹具 `MCP_VERIFY_RESOURCE*` / `MCP_VERIFY_RESOURCE_ACCESS_TOKEN` / `MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN`，以及自定义域 `MCP_VERIFY_CUSTOM_ADDR` / `MCP_VERIFY_CUSTOM_HOST` / `MCP_VERIFY_CUSTOM_ISSUER`。**未设置对应 env 的用例只 skip，不能当作通过**；真实 MCP 客户端、loopback 实机、多副本不在本黑盒模块的证明范围（见 `e2e/mcp-auth/README.md` 的边界说明）。

双 Host / 自定义域编排见 `e2e/dualhost/`（`bash e2e/dualhost/run.sh`）；MCP 自定义域用例用 `MCP_VERIFY_CUSTOM_ADDR` + `MCP_VERIFY_CUSTOM_HOST`（如 `login.acme.test:8201`），参考 `e2e/mcp-auth/README.md` 的 V12 示例。

---

## 4. Docker 部署

```bash
# 构建镜像（推荐 gateway 单体）。镜像名为 <app>:<tag>，tag = <最近 git tag>-<short commit>，无 tag 时仅 <short commit>
make docker-build APP=gateway

# 运行容器：PORT 必须等于该应用的监听端口（默认 8099，与容器内端口不一致，会连不上）
make docker-run APP=gateway PORT=8100
make docker-run APP=auth    PORT=8081
```

镜像构成：Dockerfile 位于 `apps/<app>/scripts/Dockerfile`，构建上下文为仓库根 `./`；构建镜像 `golang:1.27-alpine`、运行镜像 `alpine:3.22`；容器名即 `$(APP)`（同名容器会先被删除）；`EXPOSE` 对应各应用端口。

生产容器注意：

- 通过环境变量 `APP_CONFIG_PATH` 挂载生产 `config.yaml`（含正式 issuer、密钥、`cookieSecure: true`）；
- **默认镜像内嵌仓库里的 dev 签名私钥与 dev 加密口令**（Dockerfile 会 `COPY config/oidc-dev-key.pem`，`config.yaml` 内嵌 dev `encryptionKey`）：生产上线前必须替换为外部 Secret 挂载并覆盖这两项；
- 签名私钥与加密密钥通过 Secret 挂载，不写入生产镜像；
- **首次部署额外注入一次性引导令牌**（`BOOTSTRAP_TOKEN`，建议用 Secret 而非明文 env/config），用它在 `/install` 完成初始化后立即移除；`/install` 不要经负载均衡暴露到公网，运维用 SSH 端口转发打开（见 §2.4）；
- 数据库、Redis 使用托管实例，与容器网络隔离。
- **反向代理（MCP 资源授权必需，运维事项，不在 deploy 配置中预置）**：若使用仓库自带的 nginx 配置（`deploy/nginx/iam-host.conf` / `deploy/nginx/iam.conf`），平台 Host 目前只反代 `/v1/`、`/oidc/`、`/config.json`、`/install/*`；启用 `resourceProfileEnabled` 前**必须**在平台 issuer 所在 Host 增补转发到 gateway（`127.0.0.1:8100` 或实际上游）：
  - `location /oauth/`：覆盖同意 JSON API `GET/POST/OPTIONS /oauth/resource/consent`；否则会落到 SPA 兜底返回 HTML / 404。
  - `location = /.well-known/oauth-authorization-server/oidc`：RFC 8414 元数据位于**域名根**（不在 `/oidc` 下）；若代理不到，MCP 客户端按 RFC 8414 发现会拿到 SPA HTML → 发现失败（OIDC Discovery `/oidc/...` 已被现有 `/oidc/` 覆盖）。
  - `proxy.inc` 的 Host / `X-Forwarded-*` 透传参数沿用现有 include 即可；同意页 HTML 由 `frontendLoginURL` 对应前端服务提供（login-web `/login/consent`），不需要 gateway 托管静态资源。D 专用实例不承载资源 profile / consent，不需要 `/oauth/` 代理。
  - 修改后 `nginx -t` 并 reload，按 §2.7 的 `/oauth/resource/consent` 与 RFC 8414 curl 验证（返回 JSON 而非 HTML）。

---

## 5. 多环境部署拓扑

```mermaid
flowchart TB
    subgraph PROD["生产环境"]
        LB["负载均衡 / 网关"]
        subgraph AUTH_CLUS["auth 集群（多副本）"]
            A1["auth-1 :8081"]
            A2["auth-2 :8081"]
        end
        subgraph PLAT_CLUS["platformadmin 集群"]
            PLAT1["platformadmin-1 :8082"]
        end
        subgraph TEN_CLUS["tenantadmin 集群"]
            T1["tenantadmin-1 :8083"]
        end
        REDIS_SHARED[("Redis（认证共享）<br/>SSO 会话/授权状态/SLO 队列")]
        PG[("PostgreSQL")]
    end
    LB --> AUTH_CLUS
    LB --> PLAT_CLUS
    LB --> TEN_CLUS
    AUTH_CLUS --> REDIS_SHARED
    PLAT_CLUS --> REDIS_SHARED
    TEN_CLUS --> REDIS_SHARED
    AUTH_CLUS --> PG
    PLAT_CLUS --> PG
    TEN_CLUS --> PG
```

| 部署形态 | 适用 | 说明 |
|---|---|---|
| **单体聚合**（gateway 单进程） | 小规模/开发 | 一个进程挂载 auth/platformadmin/tenantadmin + 目录域，端口 8100 |
| **分体部署** | 中大规模 | auth / platformadmin / tenantadmin 独立进程独立扩缩容（只读目录 API 随 gateway 提供，无独立进程） |
| **auth 多副本** | 高可用 | 必须共享同一认证 Redis（会话/授权状态），PostgreSQL 主库；`/oidc` 无状态化依赖 Redis |
| **形态 2：内部多 app 装配（ark-iam 自身）** | 单进程合一部署（仅 ark-iam 自身） | ark-iam 各域随同进程装配，**不单独起多进程**；Go 侧用内部 `pkg/appassembly`（`appassembly.New + App.Mount`）把各域库装配进同一进程（**不对外发布**，外部应用请走形态 1），配置项另见 [configuration-reference.md](configuration-reference.md) §12 |

**关键约束**：

- 启用了 `enableSSOSessionValidation` 的所有应用必须**共享同一认证 Redis**；
- `issuer` 必须与最终访问入口一致（负载均衡后仍应是客户端可见的正式域名）；
- 签名密钥在多副本间保持一致（同一文件/同一 PEM 配置），避免 kid 漂移；
- **初始化只需在一个副本上做一次**：是否已初始化以库内平台租户行为准（`seed.IsInitialized`），`BootstrapGuard` 每次探测直接查库，没有进程内状态，因此初始化完成后所有副本在下一次探测即整体放行业务端点；`BOOTSTRAP_TOKEN` 只需在引导期间为"接流量的那一侧"设置；
- **多副本同时提交初始化是安全的**：`seed.Bootstrap` 用 Postgres 事务级 advisory lock 串行化，只有一个副本真正写入，其余得到 `already_initialized`（HTTP 409），不会写出两套内置数据；
- **分体部署先启动 auth**：平台和租户管理进程在启动时解析并预取 OP 公钥。请等 auth 的 discovery/JWKS 端点可达后再启动管理进程。

- **`oidc.consoles` 的回调地址必须与最终访问入口一致**：它在 L1 首次引导时写入内置 OAuth 客户端，之后改配置不会回写（`redirect_uris` 归运维、可在控制台改）；分体部署时 `backChannelLogoutURI` 要显式配置，否则只能按 `issuer` 派生。

### 5.1 多 Host / 多 issuer（v3 定拓扑：公共 gateway + D 专用实例）

> 术语：**「D 专用实例」**= 被 `pinnedTenant`（+`dedicatedD=true`）钉死、只承载某一个 D 专属租户域名/issuer 流量的 gateway 进程；相对地，**公共 gateway** 只承载 platform/central Host、收到 D 类型 Host 一律 404。

```mermaid
flowchart LR
    B["浏览器"] -->|"Host: iam.example.com"| PUB["公共 gateway :8100 (无 pin)"]
    B -->|"Host: id.acme-corp.com"| DED["D 专用实例 :8101 (PinnedTenant=acme)"]
    PUB -->|"kind=platform/central binding"| P["issuer = oidc.issuer"]
    PUB -.->|"D 类型 Host"| X["404（公共不接 D）"]
    DED -->|"kind=tenant binding (同租户)"| D1["issuer = https://id.acme-corp.com/oidc"]
    PUB --> DB[("PostgreSQL<br/>iam_console_binding / iam_domain / iam_tenant")]
    DED --> DB
```

**v3 拓扑定死（去开关 + 生产/控制面分离，见 v3 设计 §5.4 B7）**：

- `oidc.enableHostBinding` 已删除，Host 解析中间件**常开**（gateway 组合根恒挂载）。
- **公共 gateway（`PinnedTenant` 空）**：只接受显式配置的 platform/central Host；收到 D 类型 Host（kind=tenant 或 D 域行）→ **显式 404**，不回退、不承载 D 登录。
- **D 专用实例（`PinnedTenant` 非空 + `DedicatedD: true`）**：只接受**本租户** primary / 登录 alias / 旧 issuer 只读 Host / B6 受限探测，其它 Host（含 platform/central 与他租户 D）→ 404。**缺 pin 拒绝启动**（`DedicatedD=true` 但 `PinnedTenant` 空 → `New` 报错）。tenant-pin 是**入口隔离**，不是数据/签名密钥隔离。
- **kill-switch（`oidc.hostBindingKillSwitch` / env `OIDC_HOST_BINDING_KILL_SWITCH`）**：只对**受影响的 D 专用实例**摘除 D 流量并返 `503`，**不关闭 resolver、不回退公共 gateway、不跳过 Host/pin/路径/issuer 检查**；经核验的旧 issuer 只读验签流量与 D 登录流量分开控制。
- **未知/越界 Host → 404**；无法确认权威配置（DB 不可达等）→ **503**，不回落中央 issuer。

路由数据仍是两张表（`iam_domain_ownership` 为 C3 不可变归属账本，见 §5.1.1）：

| 表 | 行来源 | 作用 |
|---|---|---|
| `iam_console_binding` | 平台行（kind=platform，`POST /install/initialize` 播种）；D 行（kind=tenant，建 D 租户时 draft → primary activate 回填 issuer/client_id/audience → 独立动作 enable） | 命中即按行里的 issuer / client_id / audience 服务；只看 status=enable |
| `iam_domain` | 建租/域名动作写入（7 态 + discovery 角色） | binding 未命中时的兜底：active alias → 302；active primary 无 binding → 404；其它 → 404 |
| `iam_domain_ownership` | 首次发布 primary 同事务写（issuer→租户 / host→租户），不可变、降级/释放/软删不清除 | C3 历史归属：曾发布 host/issuer 拒绝跨租户复用；历史不明/冲突 → frozen |

**issuer 形态差异**（两套 issuer 不是同一种字符串，排障时先对形）：

| Host 类型 | issuer 取值 | 形态 |
|---|---|---|
| 平台 / 中央 | `oidc.issuer`（gateway 配置） | 可 http、可含端口，如 `http://localhost:8100/oidc` |
| D 租户 | `iam_console_binding.issuer`（primary activate 时按 `DeriveIssuer` 写入，与 `iam_tenant.issuer` 一致） | 恒 `https://<归一化域名>/oidc`——**无端口、无 basePath** |

**MCP 资源授权只在公共 / 平台 side**：资源 profile（`resource_delegated`）与资源同意入口只挂在**非 D 专用实例**的平台 issuer 上。D 专用实例（`dedicatedD=true` 或 `pinnedTenant` 非空）不构建平台元数据快照、不注册 RFC 8414、不构造资源 adapter、不挂 `/oauth/resource/consent`、不路由带 `resource` 的资源 profile（即使 D Host 请求带 `resource`，也按自定义域既有 OIDC 处理，不签 MCP 资源 token）；公共 gateway 对 D 类型 Host 仍直接 404。`oidc.resourceProfileEnabled` 只在公共 / 平台实例配置。资源服务器（业务侧）只信任平台 issuer 与 `aud=资源 URI` 的 `resource_delegated` 令牌。

**Cookie 与前端同 origin**：

- `oidc.cookieDomain` 留空时 SSO 会话 Cookie `iam_sso_session` 是 **host-only**：平台 Host 与各 D Host 各持一份会话，不跨 Host 共享。跨站（不同注册域）之间也无法靠 `cookieDomain` 共享，这是浏览器 Cookie 的作用域规则。
- D console client 的回调地址在 primary activate 时固定写为 `https://<D host>/admin/callback`，因此 **D 控制台前端必须与 issuer 同 origin**（同一个 D Host 提供控制台页面、`/config.json`、`/oidc/*` 与 `/admin/callback`）；Go 进程不托管任何前端静态资源，同 origin 由反向代理/前端部署保证。

**请求表现**（Host 已命中）：

| 场景 | 表现 |
|---|---|
| 公共 gateway 收到 platform/central Host（enable） | 全部路径放行（含 `/v1/platform/*`、`/v1/rp/*`、`/install/*`） |
| 公共 gateway 平台 Host：资源授权路径 | `/oauth/resource/consent` 仅在 `resourceProfileEnabled=true` 时提供服务（关闭 404）；`/.well-known/oauth-authorization-server/oidc` 作为平台快照的一部分始终返回，不随开关撤回；旧 OIDC 路径不变 |
| 公共 gateway 收到 D 类型 Host | **404**（公共不接 D） |
| D 专用实例收到本租户 D Host（kind=tenant，enable） | `/v1/auth/*`、`/v1/tenant/*`、`/oidc/*`、`/config.json`、健康端点放行；其它（含 `/v1/platform/*`、`/v1/rp/*`、`/install/*`、`/oauth/*`、`/.well-known/oauth-authorization-server/*`、未知路径）→ **404**（显式允许清单、默认拒绝；D 实例也不注册资源 profile/RFC 8414） |
| D 专用实例收到他租户 D / platform Host | **404** |
| active 的 alias 域名（浏览器入口 GET/HEAD） | GET/HEAD → **302** 到 `https://<target primary 域名><原 path+query>`；协议路径（`/oidc/*` 等）不跨 Host → 404；其它方法 → 405 |
| active primary 域名但其 tenant binding 未 enable | **404**（配置缺失，不回退中央） |
| 域名处于 draft/verified/tls_ready/disabled/retired/released | **404** |
| 完全未知 Host | **404**，不回退中央 issuer |
| D 专用实例 kill-switch 开启 | D 流量 **503**（resolver 仍生效，旧验签只读流量不受影响） |

**上线顺序（闸门，见 v3 设计 §8）**：

1. **闸门①**：修 G1/G2/G3（T0）→ 扩列（T1）→ C3 归属回填/冻结（T6）+ 存量就绪对账（T5）。**在此之前禁止任何新 D 域发布/重分配。**
2. **闸门②**：公共 gateway 拒 D / D 专用实例 pin 生效（T2）→ 路由缓存（T3）→ 邮箱域发现（T7）。
3. **闸门③**：S11 原子切主域（T8）。
4. 建 D 租户 → 域名 `verify` → `tls-ready`（消费实测回执）→ `activate`（同事务产生 D console client 并回填 tenant binding、写 C3 归属）→ `POST /v1/platform/console-bindings/{bindingID}/enable`；按 §5.2 逐项验证后切流量。

**回滚**：不再有「关开关」的全局回退。受影响 D 专用实例置 `hostBindingKillSwitch=true` 只摘 D 流量（503），resolver 与路径/issuer 隔离仍在；静态回退仅限非 D 入口、且仍过 resolver。

> **探针与监控要带平台 Host**：未知 Host 一律 404，`/oidc/healthz`、`/install/status` 也在其内。用 IP / localhost 直连会 404，需按对应 binding 的 host 设置 `Host` 头（D 专用实例须带 pin 租户的 Host）。

### 5.2 多 Host 验证与排障

命令都在 gateway 本机执行（`-H 'Host: …'` 把请求伪装成对应域名；D 域名换成实际已 enable 的 binding.host）：

```bash
# 1) 平台 Host：issuer 应为 oidc.issuer，clientId 应为 platform_admin_web
curl -s http://127.0.0.1:8100/config.json -H 'Host: iam.example.com'

# 2) D Host：issuer 应为 https://<D 域名>/oidc，clientId 应为 tenant_console
curl -s http://127.0.0.1:8100/config.json -H 'Host: login.acme.example'

# 3) 未知 Host：应 404
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8100/config.json -H 'Host: unknown.example.com'

# 4) D Host 访问平台/目录/安装路径：应 404
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8100/v1/platform/tenants -H 'Host: login.acme.example'
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8100/v1/rp/directory/members -H 'Host: login.acme.example'
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8100/install/status -H 'Host: login.acme.example'
#    平台 Host 上同路径应放行（未带令牌时 /v1/platform/* 是业务 401/200，而不是 404）

# 5) 协议栈按 Host 出 issuer：两个 Host 的 issuer 必须不同
curl -s http://127.0.0.1:8100/oidc/.well-known/openid-configuration -H 'Host: iam.example.com'
curl -s http://127.0.0.1:8100/oidc/.well-known/openid-configuration -H 'Host: login.acme.example'

# 6) alias 域名：GET 应 302 到目标 primary；POST 应 405
curl -s -o /dev/null -D - http://127.0.0.1:8100/config.json -H 'Host: alias.acme.example'
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:8100/config.json -H 'Host: alias.acme.example'

# 7) 资源 profile：平台 Host 有 RFC 8414 与 consent（开关关闭 consent 404、开启无 token 403）；D Host 两者 404
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8100/.well-known/oauth-authorization-server/oidc -H 'Host: iam.example.com'   # 200
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8100/.well-known/oauth-authorization-server/oidc -H 'Host: login.acme.example' # 404（D/自定义域）
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8100/oauth/resource/consent -H 'Host: iam.example.com'                          # 403（开启且缺 consent_token）或 404（关闭）
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8100/oauth/resource/consent -H 'Host: login.acme.example'                      # 404（D/自定义域）
```

同一批断言也有自动化回归：

```bash
# 进程内真实装配栈（install 引导 + SQLite 内存库）：/config.json 按 Host、D Host 平台路径 404、未知 Host 404
cd pkg && go test ./appassembly/ -run 'TestE2EDualHost' -v

# /config.json 的 clientId 判定矩阵（Origin > Referer、同 host 优先租户、回退平台）
cd pkg && go test ./appassembly/ -run 'TestResolveConsoleClientID' -v
```

浏览器级双 Host 编排见 `e2e/dualhost/`（v3 拓扑：公共 gateway + D 专用实例）：`bash e2e/dualhost/run.sh` 会起一次性 Docker PG/Redis、以常开 Host 解析启动公共 gateway 与 D 专用实例（`PinnedTenant` 指向 D 租户）、用 Chromium 的 `--host-resolver-rules` 把 `*.test` 映射到 loopback（不改 `/etc/hosts`、不需要证书），断言公共 gateway 拒 D Host、D 专用实例各解析出正确 issuer/clientId、D Host 拒绝平台路径、未知 Host 404、跨域 Cookie 隔离。

| 现象 | 排查 |
|---|---|
| 开启后**所有** Host 都 404（含 `/install/*`、健康检查） | ① 库还没初始化（没有任何 binding）；② 开关刚打开但 binding 的 `status` 是 draft/disable；③ `iam_console_binding.host` 与请求 Host 归一化结果不一致（大小写、末尾点）：binding 查找先按**保留端口**的 hostWithPort 精确匹配、再回退去端口归一化 host（dev 的 localhost:8100/4001/4002 各自命中；已修，无需再手改 binding host） |
| D Host 的 `/config.json` 仍返回平台 issuer | 开关未开（改完必须重启）或该 Host 没命中 enable 的 binding（bind 行不存在 / host 拼写 / 含端口） |
| D Host 访问 `/v1/platform/*`、`/v1/rp/*`、`/install/*` 404 | **预期行为**：这些前缀只允许平台/中央 Host。平台管理走平台 Host，目录 M2M 调用也只在平台 Host 上可用 |
| alias 域名 302 后打不开 | 302 目标固定 `https://<target.domain>`：确认 target 是同租户 active primary、该域名的证书已就绪（否则浏览器报证书错误），且请求原 path 在目标 Host 上存在 |
| 平台 Host 正常、D Host 登录跳转失败 | D console client 的回调是 `https://<D host>/admin/callback`，确认 D 控制台确实部署在该 Host 的同 origin 下（反向代理路由 + 前端构建的 callback 路径一致） |

---

## 6. 常见排障

| 现象 | 排查 |
|---|---|
| 登录后接口 401 | 检查 iss/aud 校验配置、共享 Redis、SSO 会话活性开关（`enableSSOSessionValidation`） |
| `/oidc` 返回 404 | 确认访问的是 auth（:8081）或 gateway（:8100），且 issuer 前缀为 `/oidc` |
| 生产启动失败 | 检查签名/加密密钥是否显式配置（fail-closed）；`cookieSecure` 是否与 HTTPS 匹配 |
| SSO 免密失效 | 检查 `iam_sso_session` Cookie 是否写入（Domain/SameSite/Secure）、Redis 会话是否存在 |
| 跨站无法共享 SSO | 检查 `cookieSameSite: none` + `cookieSecure: true` |
| e2e 失败 | 按 `e2e/README.md` 核对服务映射与首次初始化（e2e 由 `global-setup` 调 `/install/initialize`，需后端带 `BOOTSTRAP_TOKEN`；配置文件里的 `install.bootstrapToken` 亦可作为回落） |
| 业务接口一律 409 | 库还没初始化（错误码 `107004`）：按 §2.4 打开安装页完成引导 |
| `/install/initialize` 返回 503 | 后端未配置引导令牌（环境变量 `BOOTSTRAP_TOKEN` 与配置项 `install.bootstrapToken` 都为空，错误码 `107002`），或未初始化探测超时 |
| `/install/initialize` 返回 409 | 库已初始化且端点永久自锁（错误码 `107000`）；需要重来只能删库重建（§2.3） |
| 令牌验签失败 | 对比 `/oidc/keys` 与 RP 配置公钥是否一致（kid/密钥内容） |
| Host 解析异常（D Host 拿到 404 或平台 issuer / alias 302 打不开） | 见 §5.2：先确认请求落在**正确实例**（公共仅 platform/central、D 域须进 pin 实例），再核对 binding 是否 enable、`host` 是否与请求 Host 归一化结果一致（含端口），按 §5.2 的 `curl -H 'Host: …'` 逐项验证 |
| 未知 Host 返回 404 | 开关开启时的预期行为，且不回退中央 issuer（§5.1）；若期望保留一个兜底入口，请用平台 Host |
| 平台控制台的登录态在 D Host 上不可用 | SSO Cookie `iam_sso_session` 默认是 host-only，平台 Host 与 D Host 各持一份会话，跨 Host 不共享（§5.1） |
| MCP 授权请求返回 404 JSON `resource authorization profile is disabled` | `oidc.resourceProfileEnabled=false`（默认）：在承载 OP 的 auth/gateway 打开并滚动重启；确认请求落在**平台 Host**（D 专用实例不路由资源 profile） |
| MCP 资源接口 401（`invalid_token`） | 用 `sdk/rp` 的 `NewResourceVerifierFromJWKS`/`NewResourceVerifier` 验签：确认 token 是 `token_profile=resource_delegated` 且 header `typ=at+jwt`（旧 access/服务账号 token 无 profile，必拒）；`iss` = 平台 issuer；`aud` 恰为唯一资源 URI；`tenant_id`/`user_id`（租户成员）/ `person:` sub / `scope` 非空；`kid` 在 `/oidc/keys`；未过期。不要用默认 legacy 的 `NewVerifier` 验资源 token（它只接受 legacy） |
| 资源授权 authorize 返回 `invalid_target` | `resource` 必须恰好一个非空 HTTPS URL，且与已登记 MCP 资源的 `audience` 精确一致（大小写敏感）；资源须 `resource_kind=mcp`、`status=enable`、`verification_status=verified`、绑定应用有效且归属租户一致；缺失/空/重复/多值 `resource` 或 `openid+resource` 也被拒（`invalid_request`/`invalid_target`） |
| 资源授权 authorize 返回 `unauthorized_client` / `invalid_client` | 预注册客户端须 `status=enable` 且 `allow_resource_authorization=enable`（默认 `disable`）、具备 `authorization_code` 与已登记 redirect；CIMD URL 客户端须命中的 CIMD 信任域且能抓取到合法文档（旧 OIDC 还须 CIMD 策略绑定）；开关关闭或资源 profile 未启用时不要回落旧 OIDC |
| 换码/刷新返回 `invalid_grant` / 撤销后仍刷新成功 | grant 已撤销或 `version` 变化（成员停用/离职、租户订阅取消、应用准入关闭、资源/scope 停用、用户或平台撤销）；检查 `iam_oauth_grant.status/version`、成员与订阅、`application.CheckUsable`（应用 + 租户应用 + `iam_user_application` 用户准入）、资源/scope 启用；刷新轮换复用检测会撤销整族；换码与刷新都会重新校验，不信任授权时的快照 |
| authorize 返回 `login_required` / 一直进不了同意页 | 资源 profile 复用既有 `/oidc` 登录会话（SSO cookie）；当前装配未注入资源 profile 的登录跳转 `LoginURL`，无有效会话时返回 RFC 9207 `login_required` 错误而不是 302 登录页——先用既有 `/oidc` 登录（或确保浏览器已有 SSO 会话）再发起资源授权；多租户会话需服务端已选定租户，不能由客户端传 `tenant` 定身份 |
| authorize 返回 `consent_required` | `prompt=none` 的资源请求不会静默签发：需交互同意，去掉 `prompt=none` 走同意页；同意页地址为 `frontendLoginURL` + `/consent` |
| 同意页加载 403 / 跨站提交被拒 / 预检无 ACAO | `/oauth/resource/consent` 是独立严格 CORS：同源始终允许；`frontendLoginURL` 的 origin 自动并入；其它来源必须显式写入 `oidc.resourceConsentAllowedOrigins`（完整 `scheme://host`）。它不继承 `/oidc/*` 的 `corsAllowOrigins` 动态回显；`consentToken` 一次性、绑定会话/授权事务/scope，重放或跨站均拒 |
| `/oauth/resource/consent` 返回 SPA HTML 或 404（其他 `/oidc` 正常） | 生产 nginx 未代理 `/oauth/` 到 gateway（仓库自带 nginx 配置未含该 location，见 §4）；同时补 `location = /.well-known/oauth-authorization-server/oidc` 以让 RFC 8414 发现到达 gateway |
| CIMD `client_id` 授权报 `invalid_client`/unknown client | 先核对 `iam_oauth_trust_domain` 有 `purpose=cimd` + `status=enable` 的精确域或 `*.` 子域（apex 不匹配通配）；文档须 HTTPS 公网、`client_id` 与请求 URL 完全一致、`token_endpoint_auth_method=none`、S256 PKCE、合法 redirect 与 grant/response 组合；抓取失败/过期缓存不回落；旧 OIDC 还须启用的 `iam_oauth_cimd_policy` 绑定（资源 profile 不需要该绑定） |
| 平台台「配额」显示 50 次/分钟等但 CIMD 抓取行为没变 | 当前 `oauth.quota` 的 `cimdFetchRatePerMinute` / `cimdMaxDocumentBytes` / `cimdFetchTimeoutSeconds` 仅由 `GET /v1/platform/oauth-quota` 返回展示；实际 `oauthclient.Resolver` 使用代码常量（5s / 5120B / 5min 缓存），未接入按 host 限流；资源/scope 上限（`maxResourcesPerTenant=200` / `maxScopesPerResource=32`）会实际生效（见 `configuration-reference.md` §8.6） |
