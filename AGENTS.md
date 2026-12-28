# AGENTS.md - GoArk 代码库开发指南

本文档为在此代码库中工作的 AI 代理提供开发规范和命令参考。

## 项目概述

GoArk 是一个基于 Gin + GORM 的多应用后端项目，采用前后端分离架构。IAM 后端拆分为四个应用（`auth`/`platformadmin`/`tenantadmin`/`gateway`；原 `rpapi` 的只读目录 API 已并入内部 `pkg/appassembly` 的 `DomainDirectory` 域），共享公共层 `pkg`、对外 SDK `sdk`（仅 `rp`）、最底层契约 module `contract`，并以仓库根 `go.work` 作为 Go workspace 管理 8 个模块（contract、pkg、sdk、apps/auth、apps/gateway、apps/platformadmin、apps/tenantadmin、apps/domainctl）。内部包 `pkg/appassembly` 把 auth/platformadmin/tenantadmin 三域 + 目录域封装为可实例化、可按域裁剪的**内部装配层**（原 `sdk/server` 门面内部化而来，**不对外发布**，仅供 ark-iam 自身「多 app 装配」形态使用，`appassembly.New + Mount + MountConfig + RunMigrations`），`apps/gateway` 是它的「全量使用者」。

> **模块依赖方向（单向 DAG，无环）**：`contract`（仅 stdlib + jwt，无 ark-iam 依赖）← `pkg` ← `sdk`；`apps/*` → `contract`、`pkg`。`pkg` **不得**依赖 `sdk`（验签经 `contract.Verifier`/`contract.KeySource` 接口由 `pkg/appassembly` 注入）；`pkg/appassembly` 是唯一 import `apps/*`+`pkg` 的地方。守卫：`make sdk-check-deps`（依赖白名单）+ `make sdk-check-graph`（module 依赖方向）。

## 项目结构

```
ark-iam/
├── apps/                  # 全部应用（Go 后端 + React 前端，去壳后平铺）
│   ├── auth/              # 认证网关（登录/注册/token/OIDC），:8081，Go module
│   ├── platformadmin/     # 平台管理，:8082，Go module
│   ├── tenantadmin/       # 租户自服务，:8083，Go module
│   ├── gateway/           # 聚合应用（挂载 auth/platformadmin/tenantadmin + 目录域，单体部署），:8100，Go module
│   ├── domainctl/         # 域名自动化后台编排进程，Go module
│   ├── login-web/         # 登录门户前端（:4000）
│   ├── platform-admin-web/# 平台管理台前端（:4001）
│   └── tenant-admin-web/  # 租户管理台前端（:4002）
├── packages/              # 前端共享包（pnpm workspace：types/api/auth/ui 等）
├── pkg/                   # Go 公共层（model/dao/object/core/credential/…，仅依赖 contract）
├── sdk/                   # 对外 SDK + 门面（rp 验签/M2M/登出/目录客户端 + server 门面 + DomainDirectory）
├── contract/              # 最底层契约 module（仅 stdlib + jwt）
├── examples/              # 示例（内嵌形态最小可运行工程）
├── e2e/                   # 端到端测试
├── docs/                  # 文档目录
├── config/                # 配置目录
├── go.work                # Go workspace（use 各 Go module：contract/pkg/sdk/apps/*）
├── package.json           # 前端 workspace 根 package（pnpm）
├── pnpm-workspace.yaml    # pnpm workspace 配置
├── Makefile               # 根目录 Makefile
├── AGENTS.md              # 开发规范
└── README.md
```

## 构建与运行命令

所有命令在项目根目录下执行。有效 `APP` 取值为 `auth | platformadmin | tenantadmin | gateway`（原 `rpapi` 已并入 `pkg/appassembly` 的 `DomainDirectory` 域，不再有独立 app）：

```bash
# 列出所有可用应用
make list-apps

# 构建指定应用
make build APP=auth
make build APP=gateway

# 运行指定应用（开发调试；gateway 单进程聚合四者）
make run APP=auth
make run APP=gateway

# 下载依赖
make deps

# 清理构建产物
make clean
```

应用端口：auth 8081、platformadmin 8082、tenantadmin 8083、gateway 8100（目录域 `/v1/rp/directory/*` 随 gateway 挂载，无独立端口）。

## 测试命令

```bash
# 运行指定应用的测试（推荐；gateway 只做聚合、无测试用例，请用 auth/platformadmin/tenantadmin）
make test APP=auth

# 注意：根 go.work 逐个 use 各模块目录（contract、pkg、sdk、apps/*）。
# `go test ./...` 从根跑会报 "directory prefix . does not contain modules listed in go.work"，
# 必须显式列出各模块目录（或在模块目录内跑 ./...）。

# 运行所有模块的测试（apps 各域 + 共享层 + sdk + contract）
go test ./apps/auth/... ./apps/gateway/... ./apps/platformadmin/... ./apps/tenantadmin/... ./pkg/... ./sdk/... ./contract/...

# 等价的模块内写法
cd apps/auth && go test ./...

# 运行单个测试函数（共享层领域能力）
cd pkg && go test ./core/user/ -run TestCreate_NewPersonWithDeptRelations -v

# 运行单个测试函数（凭证摘要契约）
cd pkg && go test ./credential/ -run TestHashSecret_Golden -v

# 运行特定包测试
cd apps/auth && go test ./internal/router/... -v

# 生成测试覆盖率报告
cd apps/platformadmin && go test ./internal/... -coverprofile=coverage.out
go tool cover -html=coverage.out
```

## Go 子模块 tag 发版规则

Go 子模块按 module（`go.mod` 所在目录）打注记 tag，格式 `<module-dir>/vX.Y.Z`；**不是每个 package 一个 tag**。唯一清单是 [`scripts/release-go-modules.tsv`](scripts/release-go-modules.tsv)（`policy=tag` 需要子 tag；`policy=internal` 为可执行入口/后台进程/示例/E2E，不发布子 tag）。当前需要子 tag 的模块：`contract`、`pkg`、`sdk`、`apps/auth`、`apps/platformadmin`、`apps/tenantadmin`。

每次发版（推根 `vX.Y.Z` tag 之前）必须执行：

1. **发版前预检**：根目录执行 `make release-check-go-modules`（等价 `bash scripts/check-go-module-tags.sh --ref <ref>`）。脚本按清单逐个比较「最新 `<dir>/v*` tag → 目标 ref」：Module 目录内除 `go.sum` 外有改动即报 `PENDING` 并以非 0 退出；`go.work` 新增 module 未登记清单直接报错；`go.mod` 内部 `require` 落后于依赖模块最新 tag 且依赖在该区间有 `go.mod`/`go.sum` 之外的代码变更时输出 `WARN`。
2. **有改动必须打 tag**：`PENDING` 的 module 必须在本发布窗口打 `<dir>/vX.Y.Z` 注记 tag（`git tag -a --cleanup=verbatim ... -F <msg>`，正文首行 `release: <tag>`，后续为中文摘要 + 原始变更记录折叠块，与根 `v*` tag 同一套标准）；仅文档/测试/`go.sum` 变化或无对外 API 变化而决定不发时，必须在发版 PR/回执中显式写 `no-subtag: <module> <原因>`，不能静默漏掉。
3. **依赖对齐与独立验证**：打 tag 前把本批 module 的 `go.mod` 内部 `require` 升到同批可用版本（`contract`、`apps/*`、`pkg`、`sdk` 互相依赖）；每个新 tag 前在 `GOWORK=off` 下验证 `go build ./...`（`contract`/`sdk` 跑 `go test ./...`，`sdk` 另跑 `bash sdk/scripts/check-deps.sh`），确认外部消费者可独立解析；参考 `sdk/v0.8.0` 配套 `contract/v0.2.0`。
4. **tag 顺序与推送**：按依赖方向先 `contract` → 再 `apps/*`/`pkg` → 最后 `sdk`；**所有子模块 tag 必须先于根 `v*` tag 推送**。`.github/workflows/release.yml` 的 `Audit Go submodule tags` 步骤会在 npm 发布前重跑预检，缺子 tag 会阻断发布（补推子模块 tag 后 `workflow_dispatch` 重跑同一版本）。
5. **回执**：发版回执/PR 说明必须列出本次打出的全部子模块 tag（与根 tag 一起）；未列出的子模块视为漏发。

`apps/gateway`、`apps/domainctl`、`examples/*`、`e2e/*` 在清单中为 `internal`，不要为它们打发布 tag；若将来需要作为外部 module 发布，先在清单里改成 `policy=tag` 并确认 tag 前缀。

## Lint 和代码检查

```bash
# 运行 golangci-lint
make lint

# 仅运行特定 linter
golangci-lint run ./... --disable-all -E golint,errcheck,staticcheck

# go vet（同样按模块逐个执行）
for m in apps/auth apps/gateway apps/platformadmin apps/tenantadmin pkg sdk contract; do (cd $m && go vet ./...); done
```

## 代码规范

### 总体原则：设计优先，而非最小改动

在动手前先确定正确的设计，再据此实现；**不要把「改动更小」当作选型的理由**。

- **设计优先**：优先选择结构上正确、边界清晰、长期可维护的实现——即使它需要重构既有代码、调整目录/接口/数据模型，或改动多个模块。当一个变更只有靠「沿着旧结构打补丁」才能落下去时，说明设计本身需要先修正。
- **允许破坏性 / 大范围调整**：允许删除、重命名、迁移、重构，允许触及跨模块、跨层、跨前后端的改动，也允许推翻旧的实现。以目标设计为准，不做无谓的兼容层、不保留仅供过渡的旧分支（详见下文「数据库 Schema 变更约定（按新项目处理）」——本项目按全新库维护，不为存量兼容）。
- **不追求最小 diff**：评审关注点应是「设计是否正确、边界是否干净」，而不是「改了多少行」。为了少改几行而留下错误的抽象、重复实现或临时绕过，属于被明确劝阻的做法。
- **方案要「主流、合理、终局」**：允许大改、也接受大成本，但方向必须经得起这三条判据——① **符合业界主流方案**（不造偏门轮子、不与社区通行做法为敌；能复用成熟组件/惯例就复用，能对齐业界演进方向就对齐）；② **合理**（解决真实问题、边界清楚、代价与收益相称，不为「大改」而大改）；③ **终局**（按目标形态一次到位，不做「先这样、以后再说」的阶段性妥协；不以临时绕过或过渡态收尾）。偏离主流或只能做到阶段性方案时，必须在方案里写明理由与后续演进路径，而不是默默妥协。

**仍然强制的例外**——以下约束不因「设计优先、允许大改」而放宽，与上面冲突时以本文其他章节为准：

- 模块依赖方向（单向 DAG、无环）与 `pkg` 不得依赖 `sdk` 等分层约束；
- 租户作用域 fail-closed、身份走 DTO 不走 ctx 等安全 / 边界不变量；
- 字典枚举、JSON 列写路径、错误处理与 err 分离等强制编码规则；
- Git 分支保护、提交署名、过程性文档与产物落盘等流程约束；
- 用户本次任务明确指定的做法、以及项目自身的特殊约定。

遇到「大改」与上述例外/用户意图冲突时，先与用户确认，不要自行取舍。

### 项目结构

```
apps/
├── auth/                       # 认证网关
│   ├── cmd/                    # 入口函数
│   ├── internal/
│   │   ├── controller/ctrxxx/   # 控制器层 (ctr 前缀)
│   │   ├── service/svcxxx/      # 服务层 (svc 前缀)
│   │   ├── core/oidcop/         # 领域层容器（core 只承载领域层）；oidcop = OIDC Provider 领域层（op.Storage 适配/协议态/持久化/客户端适配）
│   │   ├── dto/dtoxxx/          # DTO 层
│   │   ├── router/              # 路由注册
│   │   └── middleware/          # 中间件
│   ├── model/               # 数据模型
│   └── dao/                 # 数据访问层
├── platformadmin/              # 平台管理（结构同 auth）
├── tenantadmin/                # 租户自服务（结构同 auth）
├── gateway/                    # 聚合应用（挂载 auth/platformadmin/tenantadmin + 目录域）
pkg/                          # 公共层（跨应用共享，见下方「公共层约定」）
sdk/                          # 对外 SDK（独立 module：rp + server；依赖白名单见 sdk/README.md）
contract/                     # 最底层契约 module（仅 stdlib + jwt）
```

> **公共层约定（`pkg/`）**：与应用内层级一一对应，**共享即上提同名目录**——`internal/middleware` ↔ `pkg/middleware`、`internal/core/<域>` ↔ `pkg/core/<域>`、`dto/dto<域>` ↔ `object/obj<域>`；跨应用共享的 model/dao/object 直接平铺在 `pkg/model`、`pkg/dao`、`pkg/object`（**不再套业务域容器**：模块路径 `github.com/morehao/ark-iam/pkg` 已表达域名，套一层会重复且与 `pkg/oidckit`、`pkg/seed` 等兄弟包边界矛盾）。
>
> 公共层**禁止**复用应用侧 `svc` 前缀：`svc` 专指应用内服务层，编排不外提；共享层只承载领域不变式（跨表、在调用方事务内、返回实体/哨兵错误）与基础能力，可复用的领域不变式下沉 `pkg/core/<域>`，其余留在各应用。凭证（口令强度 / 临时口令 / API Key·OAuth client secret·refresh token 的生成与摘要）统一在 `pkg/credential`，**全系统只允许一份摘要实现**；请求级身份的**读写契约**在 `pkg/identity`（写侧由鉴权中间件调用，读侧供业务/策略层取值——策略层因此**不依赖** `pkg/middleware`，它回答的是"该身份是否有权做这件事"）；OIDC 鉴权中间件在 `pkg/middleware/oidc_auth.go`，RP 侧 OIDC 能力（公钥来源装配 + back-channel logout 接收端）在 `pkg/oidckit`。
>
> **领域层容器约定**：应用内领域层统一放 `internal/core/<领域名>`（当前为 `oidcop`）。`core` 只承载绑定框架/协议的领域逻辑，禁止放置工具与辅助代码；`op` 为 OpenID Provider 术语（对应 RP 侧 `pkg/oidckit`），非领域层通用后缀，其他领域层按领域名命名（如 `core/session`）。公共层同理：`pkg/core/<域>` 是平铺的领域层容器，**只放领域不变式，不放工具与辅助代码**（工具/基础能力直接放 `pkg/<name>`）。
>
> **OIDC 分层约定**：OP（Provider）侧领域层在 `apps/auth/internal/core/oidcop`（仅 auth 使用，绑定 auth 实体与 zitadel op 框架）。**RP 侧 OIDC 能力的唯一事实源是 `contract`（最底层契约 module：claim/Identity/logout/目录 DTO/验签接口）+ `sdk`（`sdk/rp` 验签/M2M/登出/目录客户端）**，它面向外部应用，依赖白名单只有标准库 + `jwt/v5`（`make sdk-check-deps` 强制），禁止引入 gin/gorm/redis/go-oidc/go-jose；`pkg/object/objauth`、`pkg/oidckit` 只是指向 `sdk` 的**类型别名与 gin 薄壳**（外加把 `oidc.*` 配置装配成 `contract.KeySource`，见 `pkg/oidckit/keys.go`，具体实现由 `pkg/appassembly` 注入），不得再新增 RP 侧实现。若未来出现第二个 OP 消费者，将 `oidcop` 上提。

### 命名规范

- **包名**: 纯小写，无下划线连线，简短且按业务领域划分，如 `svcuser`（用户服务）、`svcrole`（角色服务）
- **接口名**: 以 `I` 结尾或使用角色后缀，如 `UserSvc`, `UserCtr`
- **结构体**: 导出使用大驼峰 `UserSvc`，非导出使用小驼峰 `userSvc`
- **文件命名**: 小写下划线，如 `user_service.go`，测试文件 `*_test.go`
- **数据库表**: 下划线命名，如 `department_user`
- **编码规则（`code` 类字段）**: 两套规则**刻意不同**，不要混用——`application.code`（应用编码，`model.AppCodePattern`，`^[a-z][a-z0-9_]*$`）允许数字；`application_client.code`（= OIDC `client_id`，`model.ClientCodePattern`，`^[a-z][a-z_]*$`）**仅小写字母与下划线、不允许数字**，两者都禁连字符。客户端 `code` 是**创建时的必填入参**（`ApplicationClientCreateReq.Code`，服务端不再生成），且**前后端各校验一份**：前端表单 `pattern`（`platform-admin-web/src/pages/oauthClient` 的 `CLIENT_CODE_PATTERN`）+ 后端 service 入口（`model.IsValidClientCode` → `ApplicationClientCodeInvalidError`）。正则跨语言无法共享，**改一处必须同步另一处**并补两侧回归。内置 `client_id` 常量在 `pkg/model`（`SeedBuiltinClientPlatformAdminWeb` / `SeedBuiltinClientTenantAdminWeb`）：它同时是网关 aud 白名单、back-channel logout 客户端识别与前端 `VITE_OIDC_CLIENT_ID` 默认值的取值来源。这两个编码在字段权威矩阵里是 `immutable`（`SeedFieldImmutable`）：L1 首次引导创建时按 `ClientCodePattern` 写入，此后控制台拒改（报 `100823`，见 `svcapplicationclient`）。**旧实现里「存量库的连字符编码由 `pkg/seed` legacy 改名分支原地迁移」的那条分支已随启动期播种一并删除**——本项目按全新库维护，不存在需要原地改名的存量行，老部署只能自行改回或删库重建。
- **`code` 的可改性由「谁按它认行」决定**（见 `docs/design/system-design.md` §4.5「种子数据与字段权威」）：**菜单 `code` 与归属应用、自建应用 `code`、用户自建客户端 `code` 全部可改**——种子按不可见的**种子身份键 `seed_key`**（`menu`/`application` 上的内部列，创建时写入后不变，控制台不可见不可写）认行，租户开通（`ProvisionTenantAdmin`）也按它定位；**内置应用 `code` 与内置客户端 `code`（= `client_id`）保持只读**——内置应用的编码仍是各自控制台菜单入口的定位值（`svcpermission.MyTree` 按 `platform_admin` 查应用、tenantadmin `loadConsoleApps` 只保留 `tenant_admin`），内置客户端编码同时是网关 aud 白名单与前端构建期默认值，两者从控制台改名都会当场把对应控制台锁死且界面无法自救（真要换属版本级动作）。新增按编码认行的代码前，先确认该编码是否属于上述"可改"集合。

### 模块划分规范

**按业务领域划分模块，而非按单表划分。**

每个业务领域包含该领域相关的实体、DTO、Service、Controller，放在同一层级目录下。

示例：用户领域（user）包含用户基本信息、用户身份、用户部门关系、用户登录日志等：

```
apps/platformadmin/
├── model/user.go              # 用户领域所有实体
├── dao/user.go               # 用户领域所有数据访问
├── object/user.go            # 用户领域基础对象
└── internal/
    ├── dto/user/             # 用户领域所有 DTO（包含身份、部门关系等）
    │   ├── request.go
    │   └── response.go
    ├── service/svcuser/      # 用户领域服务
    │   └── user.go
    └── controller/ctruser/   # 用户领域控制器
        └── user.go
```

错误码和路由也按领域划分：
- 一个业务领域共享一套错误码段（如 user 领域用 1005XX）
- 路由按领域注册（如 `/v1/platform/users/*` 下包含用户及其相关操作）

### 常量定义规范

**凡字典字符串，禁止硬编码，均需定义成常量。**

| 常量类型 | 存放位置 | 说明 |
|---------|---------|------|
| 数据表名常量 | `model/*.go` | 定义在对应结构体文件 |
| 数据库存储的枚举值 | `model/*.go` | 定义在对应结构体文件 |
| 字典值常量 | `model/*.go` | 所有字典字符串定义成常量 |
| 应用层常量（前端专用） | `internal/constant/` | 状态映射等前端专用常量 |

#### 强类型字符串枚举（字典常量全链路复用）

**凡定义成常量的一组字典字符串，必须声明具名类型，并让实体/DAO/DTO/Service/测试全链路复用该类型与常量。**

```go
// model/department_user.go
// 具名类型 + 常量（禁止硬编码、禁止在其他层裸写字符串）
type DeptUserRelationType string

const (
    DeptUserRelationPrimary   DeptUserRelationType = "primary"   // 行政主部门，每用户至多 1 行
    DeptUserRelationSecondary DeptUserRelationType = "secondary" // 跨部门参与，可多条
    DeptUserRelationLeader    DeptUserRelationType = "leader"    // 负责人，可多条
)
```

**硬规则（新增字典枚举必守）：**

1. **字段类型用具名类型，不用 `string`**：实体、DAO Cond、DTO 请求/响应的枚举字段一律声明为该具名类型（如 `RelationType DeptUserRelationType`），而非 `string`——编译期即可杜绝拼错枚举值。
2. **全链路用常量**：赋值、传参、比较一律引用常量，如 `model.DeptUserRelationPrimary`，**禁止** `string(model.DeptUserRelationX)` 强转、**禁止**显式类型转换换别的枚举类型、**禁止**裸字面量 `"primary"`/`"admin"` 出现在非定义处。
3. **非法值校验归 service**：请求来自前端（JSON/form 绑定原始类型），service 入口用 `switch` + 常量白名单判合法，非法返回对应功能级错误码；合法值命中常量直接使用。
4. **JSON/DB 向下兼容**：具名类型的底层是 `string`，JSON 序列化仍是普通字符串、gorm 存 varchar，前端和数据库均无感知；DTO 包允许 import `pkg/model`（单向下游，无环）。
5. **布尔语义一律枚举化，禁止 Go `bool` 承载字典语义**：表达开/关的列（`...Flag` / `...Policy`，如 `menu.hidden`、`application.allow_join_by_invite`、`application_client.require_pkce`、`connector.allow_account_link`）一律 `varchar(16)` + 具名类型 + `enable`/`disable` 常量，**禁止** `bool`、`0/1`、`type:boolean`；**真值判断是错误写法**——比较必须写 `== XxxEnable`（`'disable'` 是非空字符串、真值恒为 true，`if x` 会把停用当启用，前端同理）。历史布尔列的改名与去 `is_`/`is_verified` 前缀一并按此收敛（如 `person.is_suspended` → `person.status`、`user.is_owner` → `owner_type`、`domain.is_verified` → `verification_status`）。
6. **JSON 列必须显式化**：列一律 `type:json` + `serializer:json` 且用**具名载具类型**（如 `RoleTemplateItemList`、`ConnectorConfig`、`RedirectURIList`），**禁止** `datatypes.JSON`、`json.RawMessage`、`[]byte`、`map[string]any`、`any` 承载；写路径只允许 `Create(entity)` 与 `pkg/dao.UpdateFields`（`Select(fields).Updates(entity)`），**禁止** `UpdateMap`、`Update("col", v)`、`UpdateColumn` 写 JSON 列——它们绕过 serializer，会静默写入 `map[...]`/`[123 34 ...]` 脏值且不报错；nil 切片入库前归一为空切片`[]T{}`。

#### 数据表常量（model 层）

```go
// model/department.go

// 数据表名
const TableNameDepartment = "department"

// 业务枚举类型
type DeptStatus string

// 字典值常量（禁止硬编码）
const (
    DeptStatusActive   DeptStatus = "active"
    DeptStatusInactive DeptStatus = "inactive"
)

func (DepartmentEntity) TableName() string {
    return TableNameDepartment
}
```

#### 应用层常量（internal/constant/）

前端专用的状态映射等常量，放在应用的 `internal/constant/` 目录下：

```go
// apps/platformadmin/internal/constant/status.go
package constant

const (
    StatusEnabled  = "enable"
    StatusDisabled = "disable"
)

var StatusTextMap = map[string]string{
    StatusEnabled:  "启用",
    StatusDisabled: "停用",
}
```

### Import 排序

按以下顺序分组，无空行分隔：

1. 标准库 (`fmt`, `strings`, `time`...)
2. 第三方库 (`github.com/gin-gonic/gin`, `github.com/stretchr/testify`...)
3. 项目内部包 (`github.com/morehao/ark-iam/apps/platformadmin/...`, `github.com/morehao/ark-iam/pkg/...`)
4. 关联库 (`github.com/morehao/golib/...`)

```go
import (
    "strings"

    "github.com/gin-gonic/gin"
    "github.com/stretchr/testify"

    "github.com/morehao/ark-iam/platformadmin/internal/dto/dtouser"
    "github.com/morehao/ark-iam/pkg/code"
    "github.com/morehao/ark-iam/sdk/rp"
    "github.com/morehao/golib/glog"
)
```

### 接口定义与依赖注入

使用接口定义服务层，通过构造函数注入：

```go
type UserSvc interface {
    // service 只收 context.Context：身份在 req.Operator 里（controller 填），
    // 租户作用域随 ctx 传递。
    Create(ctx context.Context, req *dtouser.UserCreateReq) (*dtouser.UserCreateResp, error)
}

type userSvc struct {
}

var _ UserSvc = (*userSvc)(nil)  // 编译时接口检查

func NewUserSvc() UserSvc {
    return &userSvc{}
}
```

### 服务层数据访问与测试约定

- **服务层直接调用 `dao.NewXxxDao()`**，不定义 repository 接口/adapter/函数变量等中间层；跨表操作在调用点直接使用对应 dao。
- **ID 字段命名**：Go 字段与 JSON tag 一律 `ID` 全大写（`userID`、`roleID`、`appID`、`connectorID`），禁止 `roleId`/`appId` 等小写 d 写法；路由 path 参数（`:roleID`）与 swagger 注解同步。**path 是 ID 的唯一来源**：凡带 `uri:"xxxID"` 的字段，DTO tag 用 `json:"-" uri:"xxxID"`（禁止挂 `json:"xxxID"`/`form:"xxxID"`，防 body/query 覆盖 path 造成参数污染）。
- **DTO 命名**：统一 `<业务名词><动词>Req/Resp`（如 `UserCreateReq`、`DomainCreateReq`），禁止 `CreateDomainReq`、裸 `CreateReq` 等变体。
- **DTO ID 类型**：统一 `string`（字符串主键，UUID v7，由 `gormdao.BaseEntity` 自动生成；见 `docs/design/system-design.md` §4.1），禁止 `uint`/`uint64`。
- **前后端时间交互**：前后端交互的所有时间字段统一使用**秒级 int64 时间戳**（Unix 秒，即 `.Unix()`）。包括新建、编辑、筛选、展示等一切 DTO 请求与响应字段，禁止用 `string` 承载格式化时间（如 `"2006-01-02 15:04:05"`）。出参可空时间用指针 `*int64`（无值返回 `null`），入参可空时间用 `int64`（无值传 `0`）；`gobject.OperatorBaseInfo` 内嵌的 `CreatedAt`/`UpdatedAt` 已是 int64，禁止覆盖为 string。service 层出参用 `x.Unix()`，入参解析用 `time.Unix(req.ExpiredAt, 0)`。
- **单元测试**：统一使用各 app `testutil.SetupSQLite(t, entities...)`（内存 SQLite 注册为全局 iam 库），服务内部 `dao.NewXxxDao()` 自动落测试库，直接断言真实 dao 行为；不写 stub/注入 seam。注意 sqlite 对 `not null` JSON 列（`application.role_template`、`application_client.redirect_uris`、`connector.config`、`refresh_token.scopes` 等）与 `joined_at` 需要显式播种值。

### 错误处理

- 使用统一的错误码包 `github.com/morehao/ark-iam/pkg/code`
- 业务错误通过 `code.GetError(code.XXXError)` 返回
- 错误日志使用 `glog.Errorf(ctx, "[module.Method] msg, err:%v", err)`

```go
if err != nil {
    glog.Errorf(ctx, "[svcuser.Create] daoUser GetByID fail, err:%v, req:%s", err, gutil.ToJsonString(req))
    return nil, code.GetError(code.UserCreateError)
}
```

#### err 判断与业务边界判断必须分离

`err != nil` 属于**不可预期的系统错误**（数据库/网络/IO 等），无论来自 DAO 还是任何会返回 error 的调用，都必须**先单独判断**，记录日志后返回该操作的功能级错误码；**不得**与可预期的业务边界判断（如结果为 nil、主键为空、不属于当前租户、列表长度不匹配）混在同一个 `if` 里。混写会掩盖真实根因（把系统错误伪装成"XX 不存在/不匹配"）且丢失错误日志。

- 不可预期错误（`err != nil`）→ 单独 `if`，`glog.Errorf` 后返回功能级错误码（`CreateError`/`UpdateError`/`DeleteError`/`GetDetailError` 等）
- 可预期业务边界（`entity == nil`/`ID == ""`/`TenantID != tenantID`/`len != 0` 等）→ 单独 `if`，返回 `NotExistError` 等业务错误码

错误示范（err 与边界混写）：

```go
// 错误：系统错误被掩盖为 DepartmentNotExistError，且未记日志
parent, err := dao.NewDepartmentDao().GetByID(ctx, req.DepartmentID)
if err != nil || !departmentVisibleToTenant(parent, tenantID) {
    return nil, code.GetError(code.DepartmentNotExistError)
}
```

正确示范（分离）：

```go
parent, err := dao.NewDepartmentDao().GetByID(ctx, req.DepartmentID)
if err != nil {
    glog.Errorf(ctx, "[svcdepartment.Children] dao GetByID fail, err:%v, req:%s", err, gutil.ToJsonString(req))
    return nil, code.GetError(code.DepartmentGetPageListError)
}
if !departmentVisibleToTenant(parent, tenantID) {
    return nil, code.GetError(code.DepartmentNotExistError)
}
```

### 事务处理

使用 `dbclient` 封装的事务：

```go
txErr := dbclient.IamDB(ctx).Transaction(func(tx *gorm.DB) error {
    result, err = user.CreatePersonWithUser(ctx, tx, params)
    if err != nil {
        return err
    }
    return nil
})
if txErr != nil {
    glog.Errorf(ctx, "[svcuser.Create] Transaction fail, err:%v", txErr)
    return nil, code.GetError(code.UserCreateError)
}
```

### 上下文传递与租户作用域（must）

含 `tenant_id` 列的表，其 SELECT/UPDATE/DELETE 由租户隔离插件（`pkg/dbclient/tenant_scope.go`）自动注入 `tenant_id = ?`；**ctx 未声明作用域时 fail-closed 报错**（`dbclient.ErrTenantScopeMissing`），绝不静默放行成跨租户读。

1. **controller 是唯一转换点，内层只收 `context.Context`**（2026-10-27 边界调整，见 `docs/design/context-and-tenant-scope.md`）：
   - **controller / middleware** 用 `ctx.Request.Context()` 做**唯一一次**载体转换，此后 service → dao → 第三方（OIDC provider、glog、限流器）一律收纯 `context.Context`；生产引擎**不再开启** `engine.ContextWithFallback`。
   - **身份（谁在操作）走 DTO，不走 ctx**：controller 调 `identity.OperatorFromGin(ctx)` 填进请求 DTO 的 `Operator objidentity.Operator` 字段（该字段 `json:"-"`，客户端不可伪造；值嵌入、非指针），service 只读 `req.Operator`。没有 DTO 的方法用显式 `operator objidentity.Operator` 参数。依据 golib v1.33.0 `biz/gcontext/README.md`「身份不经过 context」。
   - **service / dao / core / audit 禁止 import `gincontext`、`pkg/identity`，禁止出现 `*gin.Context`**（由 `pkg/dbclient/design_guard_test.go` 的可执行守卫强制）。
   - **租户作用域**随 ctx 传递：service 用 `dbclient.TenantIDFromContext(ctx)` 读当前租户，**不要**把 tenantID 塞进每个 DTO。
   - 异步/后台续跑用 `gincontext.AsyncContext(ctx)`：它保留取值与作用域，**但不带走 gin Keys 里的身份**——入队时须把 operator 放进任务载荷。
2. **作用域只能显式声明**，禁止用"ctx 碰巧没有作用域"表达跨租户可见：
   - 当前租户：中间件调用一次 `gincontext.SetTenantScope(ctx, gcontext.CurrentScope(tenantID))`（写入请求上下文，并投影 gin Keys 供 `gincontext.Get*String` 读取）；
   - 指定它租户：`dbclient.ExplicitTenantContext(ctx, tenantID)`（写在具名 dao 方法内，调用方零判断）；
   - 跨全部租户：`dbclient.CrossTenantContext(ctx)`（按全局唯一键反查、自然人级操作、首次初始化引导 `svcinstall`）；
   - 非请求入口（初始化引导、worker、后台任务）：显式 `gcontext.WithTenantScope(ctx, gcontext.AllScope()/CurrentScope(tenantID))`。
3. **新增不含 `tenant_id` 的全局表**必须同步登记到 `pkg/dbclient/gorm.go` 的 `tenantScopeSkipTables`，否则带租户上下文查询会报 `no such column`。
4. **测试同样受约束**：`testutil.SetupSQLite` 挂载同一份插件，测试里对租户表的断言查询也必须带作用域（用被测服务同一个请求 ctx，或 `dbclient.CrossTenantContext(...)` 显式跨租户）。测试调 service 时传 `requestCtx(ginCtx)`（= `ginCtx.Request.Context()`，各 service 测试包有同名助手）并设置 `req.Operator`；service 单测优先直接用 `dbclient.CurrentTenantContext(context.Background(), tenantID)`，不必造 gin 引擎。
5. 灰度回退仅有 `dbclient.SetMissingTenantScopeMode(dbclient.MissingTenantScopeWarn)` 一个开关（只告警不拦截），**不得**作为长期方案。

### Controller 返回模式

统一使用 `gincontext` 封装响应：

```go
func (ctr *userCtr) Create(ctx *gin.Context) {
    var req dtouser.UserCreateReq
    if err := ctx.ShouldBindJSON(&req); err != nil {
        gincontext.Fail(ctx, err)
        return
    }
    // 身份填进 DTO（客户端不可伪造），再把纯 ctx 交给 service。
    req.Operator = identity.OperatorFromGin(ctx)
    res, err := ctr.userSvc.Create(ctx.Request.Context(), &req)
    if err != nil {
        gincontext.Fail(ctx, err)
        return
    }
    gincontext.Success(ctx, res)
}
```

### API 路由规范

采用**规则化混合**风格（REST 资源式为主 + 显式动作式补充）。完整规范即下方三条硬规则与命名/方法/关联/层级约定；接口清单与端点总览见 `docs/design/api-reference.md`。

**三条硬规则（新增路由必须按序判定）**：

- **R1 资源 CRUD → REST**：资源的增删改查/列表/详情/树，用「集合 + 方法 + ID」表达。路径格式 `/{版本}/{服务标识}/{资源}[/{id}[/{子资源}]]`（如 `/v1/platform/users/{userID}/identities`；`服务标识` 即应用标识段：auth → `/v1/auth`、platformadmin → `/v1/platform`、tenantadmin → `/v1/tenant`、目录域（原 rpapi，现随 pkg/appassembly 的 DomainDirectory）→ `/v1/rp`，各服务标识路径互不相同；资源名可跨应用复用，由服务标识段区分归属）
- **R2 业务动作 → 动作子路径**：状态流转/触发副作用类操作用 `POST /资源/{id}/动作`（如 `POST /v1/tenant/api-keys/{apiKeyID}/revoke`）；认证/会话类动作挂 `/v1/auth` 动作式专用段（`joinTenant`/`logout`/`logoutAll`/`userinfo`；`register` 已下线，自助注册走 `/oidc/registerPerson` + `/oidc/createTenant`）
- **R3 标准协议 → 专用前缀**：`/oidc/*`、back-channel logout、docs 不走业务路由规范，保持不动

**资源命名**：复数 + kebab-case（`users`、`application-clients`、`api-keys`、`tenant-applications`），禁止驼峰（`applicationClient`）。ID 路径参数一律 `{xxxID}` 全大写（`{userID}`、`{roleID}`、`{appID}`），与 DTO JSON tag 及 swagger 注解同步。

**HTTP 方法语义**：`GET` 查询（含分页列表）／`POST` 创建与动作子路径（`/id/action`）／`PUT` 全量更新与批量授权（全量替换集合）／`PATCH` 局部更新（如状态）／`DELETE` 删除。**禁止** `POST /xxx/delete`、`POST /xxx/update`、`POST /xxx/pageList` 等动作式写法。

**关联建模**：从属资源用子资源（`/users/{userID}/identities`）；多对多关联用父资源子集合两端视角（`/users/{userID}/roles` 与 `/roles/{roleID}/menus`，服务账号对应 `/machine-users/{machineUserID}/roles`），批量授权 = `PUT` 集合全量替换；跨父资源检索保留顶层只读资源（`/v1/platform/user-identities`、`/v1/platform/login-logs`）。

**层级限制**：集合层级 ≤ 3（路径段 ≤ 6：`v1 / service / collection / {id} / subcollection / {id}`），禁止更深嵌套。

**当前用户资源**：`/v1/auth/me`（原 person）、`/v1/auth/me/tenants`（原 myTenants）、`/v1/auth/me/sessions`（原 user/sessions）。

#### 路由示例

| 资源 | 操作 | 完整路径 |
|------|------|----------|
| user | 创建 | `POST /v1/platform/users` |
| department | 创建部门节点 | `POST /v1/tenant/departments` |
| department | 部门树 | `GET /v1/tenant/departments/tree` |
| apiKey | 吊销（动作） | `POST /v1/tenant/api-keys/{apiKeyID}/revoke` |
| 认证操作 | 加入租户（动作） | `POST /v1/auth/joinTenant`（auth 应用认证操作直接挂服务段，避免 `/v1/auth/auth/*`）；自助**注册**不在业务路由，收口在协议端点 `POST /oidc/registerPerson` + `POST /oidc/createTenant` |

#### 路由注册

各业务 app 通过 `ginserver.NewRouterGroups(engine, "<服务标识>", ...)` 注册应用前缀（auth: `"auth"`、platformadmin: `"platform"`、tenantadmin: `"tenant"`、目录域（原 rpapi）: `"rp"`），然后在 `router/router.go` 中按版本 `MustGetGroup(ginserver.ApiVersionV1)` 注册各模块路由：

```go
routerGroups := ginserver.NewRouterGroups(engine, "platform", []ginserver.VersionGroup{{
    Version: ginserver.ApiVersionV1,
    // ...
}})
```

在各个路由文件中使用 gin 的路由注册方法（统一按「create → list → tree/detail → update → delete → 动作/子资源」顺序排列）：

```go
func userRouter(groups *ginserver.RouterGroups) {
    v1RouterGroup := groups.MustGetGroup(ginserver.ApiVersionV1)
    v1RouterGroup.POST("/users", userCtr.Create)
    v1RouterGroup.GET("/users", userCtr.PageList)
    v1RouterGroup.GET("/users/:userID", userCtr.Detail)
    v1RouterGroup.PUT("/users/:userID", userCtr.Update)
    v1RouterGroup.PATCH("/users/:userID", userCtr.UpdateStatus)
    v1RouterGroup.DELETE("/users/:userID", userCtr.Delete)
    v1RouterGroup.GET("/users/:userID/identities", userCtr.GetUserIdentityByUser)
}
```

### Swagger 文档

使用 Swag Go 注解，需包含以下注释：

```go
// @Tags 用户管理
// @Summary 创建用户管理
// @accept application/json
// @Produce application/json
// @Param req body dtouser.UserCreateReq true "创建用户管理"
// @Success 200 {object} gincontext.DtoRender{data=dtouser.UserCreateResp}
// @Router /v1/platform/users [post]
```

生成文档：

```bash
make swag APP=auth
```

### 测试规范

- 测试文件放在同包或 `testutil` 包中
- 使用 `testutil.Initialize()` 初始化测试环境
- 使用标准库 `testing` 包和 `testify/assert`

```go
package svcuser

import (
    "testing"

    "github.com/morehao/golib/gcrypto"
)

func TestGeneratePassword(t *testing.T) {
    hash, err := gcrypto.GeneratePasswordHash("password")
    if err != nil {
        t.Fatalf("GeneratePasswordHash failed: %v", err)
    }
    if err := gcrypto.ComparePasswordHash(hash, "password"); err != nil {
        t.Errorf("ComparePasswordHash failed: %v", err)
    }
}
```

### 测试失败的处理：不得「为了通过」而修改业务代码

测试失败时先分清性质再动手——**禁止为了单纯让测试变绿而修改业务代码**（放宽/绕过门禁、为测试加 dev-only 假实现或假探针、改产品默认值来迁就测试等）。只有确认**业务代码本身有问题**才允许改业务代码，并且要补对应回归测试、在说明里写清「为什么是缺陷」。

先归类，再选对策：

- **业务缺陷** → 才改业务代码（最小修复 + 回归测试）。
- **测试过时 / 写错**（例如后续给链路加了门禁、旧用例没同步）→ 改测试：收窄断言、按新语义改写、或标 skip 并在注释里写清依赖；不要为了让旧断言成立去放宽或伪造产品路径。
- **测试编排与产品行为不匹配**（如登录限流、并发约束等环境因素）→ 改测试夹具：用产品已有的运行期配置（如「登录安全」设置 API）在测试里设定，不改产品默认值。
- **覆盖缺口**（该能力在本仓本就不存在，属部署侧/未交付）→ 单独立项确认是否补实现，不能为了过测试临时造一个假实现。

同时：`retries` 调大、无条件 `skip`、删掉断言都不算修复，只能掩盖问题。

### 数据库 Schema 变更约定（按新项目处理）

本项目按**全新项目**维护 schema，**不写数据迁移脚本**：`AutoMigrate` 只新增缺失的表/列/索引，**不删不改**既有结构（`db.auto_migrate`）；**启动期不写任何数据**，`pkg/seed` 的写通道只剩一次性的 `Bootstrap`（由初始化页面 `POST /install/initialize` 触发，落库后永久自锁，见 `docs/design/system-design.md` §4.5）。因此**列/表下线（删字段、改名、类型或语义替换）一律按新项目处理**：

- **下线即彻底删代码**：model 字段、DAO Cond、DTO/object、service、controller/router、前端类型与 `docs/design` 同步删除，并全仓 `grep` 确认零残留（参考 `tenant.is_suspended` → `tenant.status`、`system` 模块下线）。
- **内置菜单的下线/调整全归运维**：`seedMenus` 只在 **L1 首次引导**写入一次，此后不再有任何内置数据写入。因此菜单下线只需删代码定义，**不存在"存量库残留死链菜单"这回事**——旧实现里的 `retiredMenus` 退役清单、`pruneRetiredMenus` 清理、菜单软删墓碑跳过（`menuSeedKeyRemoved`）等机制已全部删除。反过来，**版本升级新增的内置菜单也不会自动下发**：由 `make print-builtin-menus` 输出完整 15 字段清单，运维在「菜单管理」页照单补录（判断依据是「base 版 `builtinMenuDefs` 与当前定义的差集」——`seedMenus` 只创建不更新，全新库测试永远测不出这类差异）。
- **菜单的"行"归运维**（见 `docs/design/system-design.md` §4.5）：控制台可新增根菜单/子菜单、可删除任意菜单（含内置菜单）。删除是软删除，软删行仍带 `seed_key`，等于"该菜单已被人为下线"。**L1 只在库未初始化时按 `seed_key` 认行创建**，因此不要假设"内置菜单行一定存在"；库已初始化后种子永久自锁，从控制台删除后不会有任何东西把它建回来。
- **禁止在代码里写兼容旧库的分支**：不加回填、不加 `DROP COLUMN`、不引入 `information_schema`/`Migrator()` 判定——这会污染 AutoMigrate「只增不删」的契约，且对新项目零收益。旧实现里的 legacy 改名分支（菜单/应用/客户端编码的原地迁移）、字段收敛（`reconcileFields`）与一次性改名清单（`seedMigrations`）已随启动期播种一并删除。
- **旧库残留列/表属预期**（不再是事实源、不被读写），处置方式是**开发/测试库删库重建**：重建后 AutoMigrate 建出目标结构、再由初始化页面写入内置数据（见 `docs/design/run-and-deploy.md` §2.3 删库重建、§2.4 首次初始化）。
- **改名列 / 改类型的列不能靠 AutoMigrate 过渡**：AutoMigrate 不会转换既有列，旧列原样留着、新列取列默认值；即使手工 `ALTER COLUMN ... TYPE varchar USING bool::varchar`，`true`/`false` 也**不是合法枚举值**（读取端按 `active`/`suspended`、`enable`/`disable` 判定会全部落到默认分支）。因此布尔→枚举这类改造必须删库重建；确需保全数据时先导出、按新枚举口径人工映射再导入（`docs/design/run-and-deploy.md` §2.3）。
- **内置数据的字段权威矩阵只有两条语义**（单一写者，见 `pkg/model/seed_authority.go` 与 `docs/design/system-design.md` §4.5）：`immutable`（`SeedFieldImmutable`，L1 创建时写入、此后**控制台必须拒写**）/ `create_only`（`SeedFieldCreateOnly`，只播种，归运维，种子不回写）。旧的 `reconcile`/`migrate_once` 两条已随跨版本写入一并删除——L1 只跑一次、之后永久自锁，**不存在"下次初始化被收回"的双写者**，因此不需要字段收敛与一次性改名。矩阵今天只承担**声明 + 控制台拒写依据**两个职责（执行体是各 service 的拒写点，不是 `pkg/seed`）：未声明的字段一律视为 `create_only`。
- **`immutable` 的准入判据**（见 `docs/design/system-design.md` §4.5）：只有「被控制台改写后会导致鉴权被绕过或控制台自我锁死」的字段才准入，共两类——**安全不变式**（`source` 内置标记、`role.admin_type`、平台租户 `status`、`user.source`）与**身份编码**（内置应用 `code`、内置客户端 `code` = `client_id`）。展示、结构、编码类字段一律 `create_only` 归运维——种子不回写；`immutable` 字段必须在控制台有对应拒写点（如内置应用/客户端 `code` 报 `100749`/`100823`、平台租户 `status` 拒挂起），**禁止**在 `pkg/seed` 或 service 里硬编码字段归属而不登记矩阵。
- **确需保全旧数据时**，把一次性 SQL 写进部署文档交执行方在升级前运行，而不是塞进启动流程。

### 代码生成

项目使用 `gocli` 工具进行代码生成：

```bash
# 生成 API 路由和控制器
make codegen APP=auth COMMAND=api

# 生成模块代码
make codegen APP=auth COMMAND=module

# 生成模型代码
make codegen APP=auth COMMAND=model
```

### Docker 支持

```bash
# 构建 Docker 镜像
make docker-build APP=auth

# 运行 Docker 容器
make docker-run APP=auth
```

## 前端规范

前端为 pnpm monorepo（根目录）：`packages/{types,api,auth,ui}` 为共享包，`apps/{login-web,platform-admin-web,tenant-admin-web}` 为业务应用。统一视觉语言与设计令牌见根目录 `DESIGN.md`（代码事实源为 `packages/ui/src/theme.ts` 的 `tokens`），业务页面一律复用 `@ark-iam/ui` 共享组件，禁止硬编码色值与自造样式。

### 列表页操作列规范（操作列收敛 + 名称即详情入口）

所有列表页（Table）的操作列遵守以下硬规则。规范细节同步维护在 `DESIGN.md` §7.3，实现统一收敛到 `@ark-iam/ui` 的 `actionColumn`（内部 `RowActions`）与 `nameColumn`（内部 `NameLink`）。

**R1 操作列一律用 `actionColumn` 声明：最多横排 3 个操作，超过即纵向展开为「更多」下拉，且始终 `fixed: 'right'`。**

- 操作数 ≤ `max`（默认 3）：全部横排；危险操作加 `danger`。
- **`variant` 必须显式传 `'icon'`（图标 + 文字），且每个 `RowAction` 必须补语义 `icon`**：项目既定风格是「图标在左 + 文字」（`EditOutlined` 编辑 / `DeleteOutlined` 删除 / `LockOutlined` 吊销 / `RollbackOutlined` 重置 …），**禁止退回纯文字 link（`variant` 缺省为 `'text'`，那是不合规的历史形态）**。硬规则细节见 `DESIGN.md` §7.3「操作列按钮图标化」。写 `actionColumn` 时缺 `variant:'icon'` 或 `RowAction` 缺 `icon`，会被判为不规范（曾出现设置页只写 `Button type=link` 裸「编辑 删除」的违规）。
- 操作数 > `max`：保留前 `max-1` 个高频操作横排，其余收进「更多」下拉（菜单项纵向排列），避免操作列被撑宽、行内按钮挤成一团。这是后台表格的主流做法，与 Ant Design Table 官方「操作」示例的 `Delete + More actions` 形态一致。
- **操作列永远 `fixed: 'right'`**：由 `actionColumn` 统一保证，横向滚动时钉在右侧，杜绝「操作列要横滑很久才看得到」。
- **列宽由 `actionColumnWidth(max)` 自动给出**，页面**禁止**手写 `width: 120/200/240`；横排按钮文案保持简短（≤4 个汉字），文案更长时降低 `max` 让它落入「更多」下拉，或显式传 `width`。
- 统一用 `actionColumn` 渲染，**禁止**在页面内手写 `Space + Button/Popconfirm` 拼装操作列，也禁止给操作列另写 `title`/`key`/`width`/`fixed`：

```tsx
import { actionColumn } from '@ark-iam/ui'

actionColumn<TenantItem>({
  max: 2,
  actions: (r) => [
    { key: 'edit', label: '编辑', onClick: () => handleEdit(r) },
    { key: 'roles', label: '授权角色', onClick: () => handleAuth(r) },
    { key: 'reset', label: '重置密码', onClick: () => handleReset(r) },
    { key: 'delete', label: '删除', danger: true, confirm: '确认删除？', onClick: () => void handleDelete(r) },
  ],
})
```

- 二次确认统一通过 `RowAction.confirm` 声明：横排操作用 `Popconfirm` 就地气泡确认，下拉菜单项用 `Modal.confirm`（下拉会先关闭，气泡无法稳定锚定）。页面不得再自行包裹 `Popconfirm`。
- 运行时隐藏某操作（如已吊销密钥不再展示「吊销」）用 `RowAction.hidden`，不要写条件 JSX 破坏操作数量统计。
- 操作列表顺序按重要程度从高到低排列，被收起的是次要/危险操作。

**R2 详情通过点击名称进入，名称必须有可点击的 UI 展示。**

- 列表不再提供独立的「详情」操作按钮，详情入口收敛到名称列：名称渲染为主色链接（hover 下划线 + 手型光标），让用户一眼看出可点击。
- 统一用 `nameColumn`（内部 `NameLink`）：`nameColumn<T>({ title: '名称', dataIndex: 'name', onClick: (r) => void openDetail(r) })`；名称过长自动省略号截断并悬浮展示全称，编码/日志键类名称传 `monospace`。
- 名称成为详情入口后，操作列删除「详情」项；若某表删除「详情」后已无任何操作，则整体移除操作列（`scroll.x` 由 `tableScrollX` 自动收窄，无需手改）。

### 列表页列宽与横向滚动规范（列宽收敛 + 操作列常驻）

这是「列建得太宽 → 一进列表就有横向滚动条 → 操作列要横滑很久才看到」的根因治理，规范细节见 `DESIGN.md` §7.3。

- **列宽优先取共享常量或列工厂**：`ID_COL_WIDTH`(130) / `NAME_COL_WIDTH`(180) / `CODE_COL_WIDTH`(150) / `TAG_COL_WIDTH`(110) / `STATUS_COL_WIDTH`(100) / `COUNT_COL_WIDTH`(90) / `TEXT_COL_WIDTH`(200) / `LONG_TEXT_COL_WIDTH`(320)，或直接用 `idColumn` / `nameColumn` / `textColumn` / `timeColumn` / `actionColumn` 工厂。常量不合适时可在调用处传显式 `width`（`scroll.x` 由 `tableScrollX` 求和，不会漂移），但**同类列在各页必须同宽**，禁止同一字段一处 150、一处 180，也禁止与内容无关的整百凑数宽度。
- **所有列都必须有显式列宽**：`tableLayout="fixed"` 下没有宽度的列会被压扁，因此即使是自由文本列也要给 `TEXT_COL_WIDTH` / `LONG_TEXT_COL_WIDTH`。
- **Table 必须写 `tableLayout="fixed"`**：auto 布局下列宽只是建议值，长文本会把列撑开，`EllipsisCell` / `TimeCell` 的省略号与 `nowrap` 都会失效。
- **`scroll.x` 必须写 `scroll={tableScrollX(columns)}`**（由列宽求和得出），**禁止手写 `scroll={{ x: 1490 }}`**：手写值会随列增删漂移（历史 bug：API Key 页实际合计 1580 却仍写 1520），且写大了会让本可放下的表格强制出现横滚条。总宽小于容器时表格按 `min-width: 100%` 铺满，不留白也无滚动条。
- **文本列一律走 `textColumn`**（内部 `EllipsisCell`：超长省略号截断 + 悬浮全文），等宽语义（编码 / key / 域名 / IP）传 `monospace: true`；不要用裸 `<span>` + 手写样式，也不要用裸字符串 render（长文本会换行撑高行、或把列撑宽）。

### 列表页时间列规范（创建时间 + 更新时间）

所有列表页（Table）的时间列遵守以下硬规则，规范细节同步维护在 `DESIGN.md` §7.3。

**R3 一律展示「创建时间」，可编辑业务主体同时展示「更新时间」。**

- 所有列表页必须有**创建时间**列；记录本身可被编辑/状态流转的**业务主体**（租户、应用、OAuth 客户端、域名、租户应用、菜单、角色、成员、服务账号、部门、API Key 等）还必须同时有**更新时间**列。
- 后端列表 DTO 必须同步回传 `createdAt`/`updatedAt`（秒级 int64 时间戳）：DTO 加字段、service 出参用 `x.Unix()` 赋值、并补测试断言两个字段均 `> 0`（参考 `TestTenantPageListReturnsTimeFields`）。**禁止前端用其他字段派生更新时间**。
- **纯追加型 / 不可变记录不设更新时间列**：审计日志、登录日志、客户端密钥（OAuth Secret）、第三方身份绑定等 `updated_at` 恒等于 `created_at`，展示无意义。这类记录若已有事件时间列（如登录日志的「登录时间」）即视为已承担创建时间语义，不再重复加「创建时间」列。
- 时间列一律用 `timeColumn<T>({ title, dataIndex })`（列宽由 `TIME_COL_WIDTH` / `TIME_COL_WIDTH_RELATIVE` 给，禁止手写 150/160/170 造成折行）；两列位置统一在状态列之后、操作列之前（`scroll.x` 由 `tableScrollX(columns)` 自动跟随，无需手改）。
- 可空时间（`过期时间`/`最后使用`/`验证时间`）用 `placeholder` 表达空值语义，次要时间用 `relative: true`；`创建时间`/`更新时间` 一律绝对时间。

### 原型（Prototype）约定：静态 HTML 交付，不起常驻服务

改版/新设计先出原型评审，原型**不进入产品代码**，也不该依赖常驻 dev server。约定如下：

- **原型产物 = 静态 HTML**：评审通过后，原型以可离线打开的静态页面形态沉淀，放在 `.dsh/tmp/`（整体被 `.gitignore` 忽略，不入库；见全局指令「过程性 HTML / SVG 产物」）。**评审结束后停掉临时 dev server**，不在后台常驻 `vite dev`。
- **构建方式**：原型在 `.dsh/tmp/<topic>/` 下用 vite 独立工程（复用 `apps/*/node_modules` 做软链即可，无需装依赖），`vite build --base=./` 产出 `dist/`。产物拷到 `.dsh/tmp/proto-dist/` 等固定目录。
- **打开方式**：`file://` 直接双击打开即可（原型页用 query 参数切形态，不用依赖服务端路由）；因浏览器对 `file://` 的 ES module CORS 限制，若产物是分包 `assets/*.js`，改用 `vite preview` 或本地静态服务器查看，或在 vite 里内联成单文件。**不要为此长期起后台服务**。
- **不承诺可交互常驻**：原型只用于评审对照（形态、配色、交互示意），不是可交付产品；需要在线演示时临时起服务、看完即停。
- 原型落点与结论写进 `.dsh/docs/specs/<YYYY-MM-DD>-<topic>-design.md`（见全局「过程性文档」），代码落地另出执行计划到 `.dsh/docs/plans/`。

## 常用工具

- **依赖管理**: go mod
- **API 文档**: swag (Swag Go)
- **代码生成**: gocli
- **数据库**: GORM with PostgreSQL（主库，启动时 AutoMigrate 自动建表、**不写任何数据**；内置数据由初始化页面 `POST /install/initialize` 一次性引导），测试用 SQLite
- **RP SDK**: `sdk`（独立 module，依赖白名单；`make test-sdk` / `make sdk-check-deps` / `make sdk-check-graph`，用法见 `sdk/README.md`）
- **内部装配层（不对外）**: `pkg/appassembly`（`appassembly.New + Mount + MountConfig + RunMigrations`，为 ark-iam 自身多 app 装配服务；原 `sdk/server` 门面内部化而来，外部应用请走 `sdk/rp`，示例见 `examples/rp-gin`）
- **契约 module**: `contract`（最底层独立 module，仅 stdlib + jwt，仅数据契约与验签接口）
- **缓存**: Redis
- **链路追踪**: OpenTelemetry
- **日志**: golib/glog
