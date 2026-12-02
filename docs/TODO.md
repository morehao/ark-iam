# 待办清单（TODO / Backlog）

> 本文记录**尚未实施、但已明确方向**的待办项。与 `docs/design/` 的关系：
> `docs/design/` 记录「已落地且与代码一致」的设计事实；本文记录「还没做、但已经知道要怎么做」的事项。
> 某项落地后，结论收敛进 `docs/design/` 对应文档，并从本文移除（或标记为已完成）。
>
> 维护约定：每项必须有「目标 / 要改的文件 / 验收标准」三要素，便于直接接手执行。

---

## 目录

1. [P0 前端组件发布为 npm 包（**已完成**）](#1-p0-前端组件发布为-npm-包已完成---2026-11-06)
2. [P2 管理台前端的内嵌/挂载](#2-p2-管理台前端的内嵌挂载)
3. [P3 后端相关待办](#3-p3-后端相关待办)
4. [生产运维与上线跟进（2026-12-02 上线后）](#4-生产运维与上线跟进2026-12-02-上线后)
5. [已完成的记录](#5-已完成的记录)

---

## 1. P0 前端组件发布为 npm 包（**已完成 — 2026-11-06**）

> **状态：已落地（最终采用「单门面包」形态）。** 对外**只发布一个包** `@morehao/ark-iam-react`：它把内部 `@ark-iam/{types,api,auth,ui}` 的代码与类型**打进自身 dist**，以 ESM 子路径 `@morehao/ark-iam-react/{types,api,auth,ui}` 按需暴露，根入口 `@morehao/ark-iam-react` 一把梭。T1~T9 全绿：库构建（ESM + `.d.ts`，含类型自包含 bundle）、入口 `exports` 指向 `dist`、`publishConfig.access=public`、peer/dev 依赖分类、脚本化版本/发布通道（仅门面包）、接入文档、仓外空项目冒烟（tarball 离线 → 外部 vite+react 项目 `actionColumn` 表格渲染 + `createAuthProvider` 登录跳转 PKCE 成功；独立 facade 消费测试：根入口 + 四子路径 runtime/tsc 均过）均通过。
> 运行期配置优先级：**props > `/config.json` > `VITE_*` > 相对默认值**（`/config.json` 由后端 `iam/app_frontend.go` 从 `Config.Raw` 与请求 Host 派生，含 CORS）；仓内 dev 走 `src`（`vite.alias.ts` 的 `arkIamAlias`），发布走 `dist`。
> 发布目标：**公共 npm**，包名 `@morehao/ark-iam-react`，scope `@morehao`（免费 public org）。内部四包不对外发布。以下为原始方案留档。

### 1.1 目标

外部业务项目可以像引第三方库一样引入本仓前端能力：

```bash
pnpm add @ark-iam/ui @ark-iam/auth @ark-iam/api @ark-iam/types
```

```tsx
import { ConfigProvider } from 'antd'
import { themeConfig, MainLayout, actionColumn } from '@ark-iam/ui'
import { AuthProvider } from '@ark-iam/auth'
import { createApiClient } from '@ark-iam/api'
```

### 1.2 现状（不可用的事实）

| 包 | `private` | `main` 指向 | build 脚本 | `files` / `publishConfig` |
|---|---|---|---|---|
| `@ark-iam/ui` | `true` | `./src/index.ts` | 无 | 无 |
| `@ark-iam/auth` | `true` | `./src/index.ts` | 无 | 无 |
| `@ark-iam/api` | `true` | `./src/index.ts` | 无 | 无 |
| `@ark-iam/types` | `true` | `./src/index.ts` | 无 | 无 |

- `main` 指向 **TS 源码**，无构建产物；仅靠 `workspace:*` 在 monorepo 内可消费。
- 外部项目：npm 装不到（private）；源码也不可直接装（未编译的 `.ts` 依赖消费者自行转译 + 对齐 tsconfig/依赖）。

### 1.3 前置解耦（**必须先做，否则发出去也没法用**）

| # | 阻塞点 | 现状 | 要改成 |
|---|---|---|---|
| B1 | API baseURL 硬编码 | `packages/api/src/request.ts`：`axios.create({ baseURL: '/v1' })` + 模块级单例 | 导出 `createApiClient({ baseURL, timeout, headers })`；保留一个默认实例供仓内使用 |
| B2 | OIDC issuer 构建期注入 | `packages/auth/src/config.ts`：`import.meta.env.VITE_OIDC_ISSUER \|\| '/oidc'` | 改为运行时参数：`AuthProvider` 接收 `issuer / clientId / redirectPath / postLogoutRedirectPath`，`VITE_*` 仅作仓内默认值 |
| B3 | `/config.json` 端点无人消费（**已随 2026-11 分层倒置重构解决**：端点改由 `pkg/appassembly.App.MountConfig` 提供，前端 `@morehao/ark-iam-react` 已消费） | `iam/app_frontend.go` 注册了该端点（旧实现，文件已随 `backend/iam` 删除），前端**未读取**（当前是预留/死代码） | 二选一：<br>(a) 前端启动时先拉 `{base}/config.json` 覆盖默认值（推荐，配合 B2）；<br>(b) 若确认不做运行时配置，则从 `MountFrontend` 删除该端点，避免误导 |

### 1.4 任务清单

| # | 任务 | 要改的文件 | 验收标准 |
|---|---|---|---|
| T1 | 为 4 个包加库构建 | `packages/{ui,auth,api,types}/package.json` + 新增 `vite.config.lib.ts`（或 `tsup.config.ts`） | `pnpm --filter './packages/*' build` 产出 `dist/`（ESM + `.d.ts`）；`dist/index.js` 可被 node 解析 |
| T2 | 包入口指向产物 | 同上 | `main`/`module`/`types` 指向 `dist`；`exports` 映射 `dist`；`files: ["dist"]` |
| T3 | 去 private + publishConfig | 同上 | `private` 删除或改 `false`；`publishConfig` 指定 registry 与 `access` |
| T4 | 依赖分类：peer vs dep | 4 个包的 `package.json` | `react`、`react-dom`、`antd`、`@ant-design/icons`、`react-router-dom`（ui/auth 用到的）进 `peerDependencies` + `devDependencies`；避免重复打包 |
| T5 | `types` 包只产声明 | `packages/types` | 产出 `.d.ts`（无 JS 或仅空 ESM），消费者类型可用 |
| T6 | 样式/静态资源随包分发 | `packages/ui`（如有 css） | 若存在 CSS，需在 `exports` 暴露样式入口（`./styles.css`），并在 README 说明需手动引入 |
| T7 | 版本与发布通道 | 仓库根（新增 `changesets` 或脚本） | 能独立给 4 个包打版本；发布到私有 registry / GitHub Packages 成功 |
| T8 | 消费者接入文档 | `docs/design/application-integration-guide.md` 新增「前端组件接入」一节；`packages/ui/README.md`（新建） | 文档给出：安装、`ConfigProvider theme={themeConfig}`、`AuthProvider` 参数、`createApiClient` 用法、最小页面示例 |
| T9 | 冒烟：仓外项目验证 | 新建一个临时仓外 demo（不提交） | 在空目录 `pnpm add` 后，能渲染一个用 `actionColumn` 的表格，且 `AuthProvider` 能完成登录跳转 |

### 1.5 工作量与风险

- 估量：**T1~T9 约 3~5 人日**（含发布通道搭建与仓外冒烟）。
- 风险：
  - **antd 版本耦合**：`ui` 深度依赖 antd 5 的 `ConfigProvider`/`theme`，peer 版本区间过宽会让消费者主题错乱；建议 peer 收紧为 `^5.22`。
  - **设计令牌是代码事实源**（`packages/ui/src/theme.ts`），发布后即成为对外契约，改动需按 semver。
  - **i18n / 文案**：组件内中文文案硬编码，若未来要国际化，需在发布前先抽出。
  - **构建产物与仓内 dev 的双轨**：`workspace:*` 下是否走 `dist` 还是 `src` 需明确（建议 `publishConfig` + `exports` 条件导出，dev 走 src、发布走 dist），否则开发期要频繁 build。

---

## 2. P2 管理台前端的内嵌/挂载

### 2.1 现状

`iam.MountFrontend`（**已随 2026-11 分层倒置重构删除**，Go 侧零 embed / 零静态托管，前端改由 npm 包 `@morehao/ark-iam-react` 提供）目前**只内嵌 login-web 的 `dist`**；两个管理台没有内嵌能力。

原因（已核实）：`platform-admin-web` / `tenant-admin-web` 的 `dist/index.html` 使用**绝对路径** `/assets/...`，挂在子路径（如 `/iam/`）会 404，必须按 `base` 重新构建。

### 2.2 两条路

| 路线 | 做法 | 代价 |
|---|---|---|
| P2-A 重建 + embed（**已废弃**：`MountFrontend` 已随 2026-11 分层倒置重构删除，改走 P2-B 的 npm 门面包） | 三前端按 `base: '/iam/'` 构建，`MountFrontend` 分别托管 login/console；Go 侧多 embed 两个 dist（体积 +2~3MB） | 中；但不解决「组件复用」，只是整应用内嵌 |
| P2-B 依赖 P1 门面包 | 宿主项目用 `IamRoutes` 自己渲染路由，不需要 embed | 依赖 P1；但这是真正的「组件级」形态 |

> 建议：若确定走 npm 包路线（P0/P1），**P2 的 P2-A 可不做**——宿主用门面包自己渲染即可；只有「完全不想改宿主前端代码」时才需要 P2-A。

---

## 3. P3 后端相关待办

| # | 项 | 说明 | 优先级 |
|---|---|---|---|
| S1 | `/config.json` 端点处置 | 见 B3：要么被前端消费，要么删除 | P0（与 P0 绑定） |
| S2 | IAM 实例的全局收敛（**已随 2026-11 分层倒置重构解决**：`backend/iam` 已删除，域实现归 `apps/*` 库包，`pkg/appassembly` 负责编排装配） | 当前 `backend/iam` 仍有包级全局：`iam/auth/config.Conf`、`iam/auth/service/svcdb.DB`、`dbclient.SetIamDB/SetRedis` 桥接。**「一进程一 IAM 实例」语义下安全**，但若未来要「一进程多实例」需彻底实例化 | P3（暂不做） |
| S3 | service 构造的 nil 兜底 | 各 `NewXxxSvc` 保留 `if db == nil { db = dbclient.IamDB }`（兼容旧测试）。可在测试全部改为 `testutil.SetupGetter` 后移除 | P3 |
| S4 | `iam` 域依赖表补全（**已随 2026-11 分层倒置重构迁移**：`domainDeps` 现位于 `pkg/appassembly`） | `domainDeps` 目前只有 `role → menu`；若前端/页面联动发现更多隐式依赖需补 | P2 |

---

## 4. 生产运维与上线跟进（2026-12-02 上线后）

> 背景：`iam.nohowlab.top` 三 Host 已于 2026-12-02 上线（宿主机 nginx 形态 + compose 自带 PG/Redis +
> Let's Encrypt 多域名证书）。当天在服务器上直接 `docker compose build` 触发内存耗尽，整机失联约 40 分钟，
> 因此内存/容量类加固优先。O1（容器内存上限）、O3（日志轮转）、O4（compose 形态）已于上线次日落地，见 §5；本节保留尚未实施项。

| # | 项 | 目标 | 要改的文件 | 验收标准 | 优先级 |
|---|---|---|---|---|---|
| O2 | **自动备份** | DB + 配置/密钥/证书每日备份、保留 14 天，且**可恢复**。**2026-12-02 决定暂缓**，恢复该项时按本行执行 | 新增 `deploy/scripts/backup.sh`（随 deploy 目录下发）；服务器 crontab 03:20 | 手动执行一次后 `pg_restore --list` 能读出备份内容；`/opt/ark-iam/backup` 按 14 天滚动；每月一次恢复演练 | P0（**暂缓**） |
| O5 | **证书续期演练** | acme.sh 的 cron 与 `--reloadcmd "systemctl reload nginx"` 只在真实续期时才跑，未验证过 | 无需改代码；在服务器执行 `~/.acme.sh/acme.sh --renew -d nohowlab.top --force` 后检查 `ls -l /opt/ark-iam/certs/` 与 nginx 是否 reload 成功 | 证书文件时间戳更新 + `systemctl status nginx` 正常 + 浏览器证书有效期变化 | P2 |
| O6 | **腾讯云侧告警与快照** | 事件发现速度与整盘级兜底 | 腾讯云控制台：自动快照策略（每天/留 7 天）+ 云监控告警（CPU、**内存**、磁盘使用率） | 控制台可见策略已绑定实例；手动触发一次告警验证通知可达 | P2 |
| O7 | **业务开关决策** | 三项能力默认关闭，需业务侧决定是否启用 | `notify`（邮件/短信通道，需 SMTP/短信参数）、`oidc.enforceAppAccess`（应用准入门禁，需先铺数据）、`oidc.enableHostBinding`（租户自定义域名，需 binding enable 流程） | 每项启用后按 `docs/design/configuration-reference.md` §8.5/§10 与 `run-and-deploy.md` §2.5 完成对应验证 | P2 |

## 5. 已完成的记录

| 项 | 结论 | 落点 |
|---|---|---|
| `iam.Config.Redis` 未打通（**随 2026-11 分层倒置重构迁移为 `appassembly.Config.Redis`**） | 已修：`initRedis` 建连接后同步注册全局 `dbclient.RedisCli`；`Service` 缺省 `iam` | `pkg/dbclient/redis.go`、`iam/app_db.go`、`iam/redis_bridge_test.go`（旧实现，随 `backend/iam` 删除） |
| e2e 全流程（真实 PG + Redis） | 8 项全通（建表/install/前端/OIDC discovery/授权码全流程/token 访问/负向 401/落库核对） | `.dsh/docs/notes/2026-11-06-iam-e2e-report.md`（本地，未入库） |
| 可嵌入 IAM 库落地（**已被 2026-11 分层倒置重构取代**：`backend/iam` 独立模块彻底删除，能力迁到 `pkg/appassembly` 内部装配层 + `apps/*` 各域库；`go test ./iam/...` 已不适用） | R0~R6 完成，`go test ./iam/...` 25 包全绿 | 历史落点 `backend/iam/`、`backend/iam/README.md`（均已删除） |
| P0 前端组件发布为 npm 包 | 已完成（T1~T9，单门面包 `@morehao/ark-iam-react`）：内部四包代码+类型打进 dist，ESM 子路径 `/types /api /auth /ui` 按需引入，对外只发布一个包；peer/dev 分类、脚本发布通道、接入文档、仓外冒烟（actionColumn 表格 + AuthProvider PKCE 登录跳转）+ facade 独立消费（runtime+tsc）均通过。运行期配置优先级 props > `/config.json` > `VITE_*` > 默认 | 见 `docs/design/application-integration-guide.md` §12、`packages/react/`、`vite.alias.ts`、`scripts/release-packages.mjs` |
| 容器内存上限（O1，2026-12-02） | gateway `mem_limit/memswap_limit=1g` + `pids_limit=512` + `GOMEMLIMIT=800MiB`；postgres 1g；redis 256m + `maxmemory 200mb/noeviction`。实测 `docker inspect` 三项限额生效、`printenv GOMEMLIMIT=800MiB`、redis `maxmemory=209715200/noeviction` | `deploy/docker-compose.yml`、`deploy/docker-compose.bundled.yml` |
| 应用日志轮转（O3，2026-12-02） | 三个 file writer 补 `max_size:100 / max_backups:5 / max_age:30 / compress:true`（不配 `max_backups/max_age` 时 lumberjack 只切不删）。字段合法性用 `yaml KnownFields` 反序列化验证；运行期旋转需积累到 100MB/30 天才可观察 | `deploy/config/config.yaml.example`、服务器 `config/config.yaml` |
| compose 形态正式化（O4，2026-12-02） | nginx 从 base 文件拆到 `docker-compose.nginx.yml`：base 只含 gateway，`COMPOSE_FILE` 按形态组合（仅 base=复用宿主 nginx；+`nginx.yml`=自带 nginx；+`bundled.yml`=自带数据层）。触发原因：`docker compose up -d` 曾把 base 里的 nginx 一起拉起并撞宿主机 80 端口。现 `docker compose config --services` 在宿主 nginx 形态下只列 gateway/postgres/redis | `deploy/docker-compose.yml`、新增 `deploy/docker-compose.nginx.yml`、`.env.example`、`README.md` §0、`tencent-cloud.md` 附 A3 |
| 门面包公共 npm 首发 | `@morehao/ark-iam-react@0.1.0` 已发布到公共 npm（scope `@morehao` = 账号用户级 scope，未建 org），`dist-tags.latest=0.1.0`，外部 `pnpm add @morehao/ark-iam-react` 可用。发布口径：起始版本用 `0.1.0`；曾误发 `1.0.0`/`0.0.0-stage` 已 unpublish 清理。发布前需 `npm login` 并把 registry 指到 `https://registry.npmjs.org`（本机默认是 npmmirror 镜像，不可发布） | 公共 npm registry `@morehao/ark-iam-react`；`packages/react/package.json` |
| P1 页面级门面包（`IamRoutes` / `IamProvider`，**已完成 — 2026-11-14**） | 新增内部包 `packages/console`（页面 + `IamProvider`/`IamRoutes`/`IamConsoleApp`）；两管理台 app 降为 `<IamConsoleApp variant=…>` 薄壳；门面包新增 `@morehao/ark-iam-react/console` 子路径（根入口 re-export）；后端 `/config.json` 新增 `enabledDomains` 域白名单（G4）+ 前端按域裁剪；新增依赖方向守卫 `make frontend-check-deps`。Router 归属终局：Provider/Routes 不内置 Router，`IamConsoleApp` 自托管（D4） | 见 `docs/design/application-integration-guide.md` §12.10、`packages/console/`、`packages/api/src/resources/tenant.ts`、`pkg/appassembly/config_endpoint.go`、`scripts/check-frontend-deps.sh` |
