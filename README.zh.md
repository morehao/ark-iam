[English](./README.md) | [简体中文](./README.zh.md)

# 项目概述

`ark-iam` 是一个前后端分离的全栈项目，后端基于 [Gin](https://github.com/gin-gonic/gin)，提供分层、可维护、可扩展的服务结构，支持多个应用模块。

IAM 后端拆分为 `apps/` 下的四个应用（auth、platformadmin、tenantadmin、gateway）。其中 auth/platformadmin/tenantadmin 是**可 import 的库包**（各带 `cmd/` 进程入口，保留分体部署）；gateway 是**纯 `cmd/main`** 聚合器（绝不被 import）。原只读目录应用 `rpapi` 已下线——其能力并入内部装配层 `pkg/appassembly` 的 `DomainDirectory` 域（路由仍在 `/v1/rp/directory/*`）。可复用的能力放在**仓库根级**作为独立 Go 模块——`contract/`（框架无关的数据契约模块）、`pkg/`（公共包，含内部装配 `pkg/appassembly`）、`sdk/`（RP 侧 SDK，仅保留 `rp`）——统一由根 `go.work` 管理，并可各自通过 `go get` 引依赖使用。**`sdk/rp` 是唯一对外发布的 RP 集成面**；服务端装配（`pkg/appassembly`，原 `sdk/server` 门面）为内部实现，不再作为对外 SDK 发布。

> **分层倒置（单向 DAG）**：进程入口 → `pkg/appassembly`（内部装配，原 `sdk/server/internal`）→ `apps/*` 各域库 → `pkg` → `contract`。`sdk/rp` 与 `apps/*` 只依赖 `contract`；`pkg` 只依赖 `contract`（验签经 `contract.Verifier`/`contract.KeySource` 接口，由 `sdk/rp` 实现、`pkg/appassembly` 注入）——因此不存在 `pkg → sdk`、也不存在 `apps → sdk` 依赖边。原独立 `iam/` 模块已删除，域实现全部并入 `apps/`；Go 侧不再托管前端静态资源（`MountFrontend` 已删），登录/管理台前端由 npm 包 `@morehao/ark-iam-react` 提供。

---

# 项目特点

* **清晰的项目结构**: 借鉴 [project-layout](https://github.com/golang-standards/project-layout)，遵循分层架构原则，适合团队协作和长期维护。
* **前后端分离**: React 前端 + Vite 构建工具。
* **MCP 用户委托授权（单 issuer）**: 平台 issuer 同时承载 MCP 资源授权——RFC 8414 元数据（`/.well-known/oauth-authorization-server/oidc`，与 OIDC Discovery 同一快照）、RFC 9207 `iss`、PKCE、CIMD URL 客户端（旧 OIDC 需显式策略绑定）、仅资源 profile 的 loopback 重定向，以及资源受众的委托访问令牌（`typ=at+jwt`、`token_profile=resource_delegated`、唯一 `aud` = 资源 URI）；包含同意流程、个人/租户/平台授权管理与审计。默认关闭（`oidc.resourceProfileEnabled`）；MCP 资源服务器须用 `sdk/rp` 的显式 `ResourceVerifier` 入口（`NewResourceVerifier` / `NewResourceVerifierFromJWKS`）验签，默认验签器只接受 legacy 令牌。
* **通用组件集成**: 后端内置 PostgreSQL、Redis 和 Elasticsearch 示例。
* **全链路日志**: 基于 `zap` 的自定义日志包 `glog`，支持 PostgreSQL、Redis、ES 和 HTTP 调用的全链路 trace ID 传播。
* **代码生成工具**: 配套命令行工具 `gocli`，可根据配置生成标准化代码（包括 model、dao、object、dto、code、service、controller、router 各层）。
* **Swagger API 文档**: 使用 `swaggo` 自动生成交互式 API 文档，方便前后端协作和测试。
* **Docker 支持**: 包含基础的 `Dockerfile` 用于容器化部署。
* **Makefile 工具链**: 提供丰富的 make 命令，简化代码构建、运行、生成、Swagger 文档和 Docker 部署。
* **不断完善的 Golib 库**: 通用工具组件通过 [golib](https://github.com/morehao/golib) 包抽象和复用。

---

# 项目结构

```
ark-iam/
├── apps/                  # 全部应用（Go 后端 + React 前端），去壳后平铺到仓库根
│   ├── auth/              # 认证域库 + cmd（登录/会话/OIDC）, :8081
│   ├── platformadmin/     # 平台域库 + cmd（user/role/menu/tenant）, :8082
│   ├── tenantadmin/       # 租户域库 + cmd（department/user/role）, :8083
│   ├── gateway/           # 纯 cmd 聚合器：appassembly.New(Domains=nil) + MountDirectory, :8100
│   ├── domainctl/         # 域名自动化后台进程（轮询 DNS TXT 校验 + 就绪实测）；无端口，独立 go.mod
│   ├── login-web/         # 登录门户前端, :4000
│   ├── platform-admin-web/# 平台管理台前端, :4001
│   └── tenant-admin-web/  # 租户管理台前端, :4002
├── packages/              # 前端共享包（pnpm workspace：types/api/auth/ui）
├── go.work                # 根 Go workspace（contract/ pkg/ sdk/ + apps/*，含 apps/domainctl）
├── contract/              # 框架无关的数据契约模块（github.com/morehao/ark-iam/contract）：claims / Identity / KeySource+Verifier 接口 / 目录 DTO
├── pkg/                   # 公共包模块（github.com/morehao/ark-iam/pkg）— 仅依赖 contract
│   └── appassembly/       # 内部服务端装配层（原 sdk/server）：appassembly.New(Domains)/Mount/MountConfig/RunMigrations；唯一 import apps/* + pkg 的地方
├── sdk/                   # RP 侧 SDK 模块（github.com/morehao/ark-iam/sdk）— 唯一 go get 目标（仅 `rp`）
│   └── rp/                # RP 客户端：验签 / M2M / introspect / revoke / userinfo / 登出 / 目录（实现 contract.Verifier/KeySource）
├── examples/              # 最小内嵌 IAM 示例工程
├── e2e/                   # 端到端测试（Playwright；mcp-auth/ = Go HTTP 黑盒套件）
├── docs/                  # 文档目录
├── config/                # 配置目录
├── package.json           # 前端 workspace 根 package（pnpm）
├── pnpm-workspace.yaml    # pnpm workspace 配置
├── Makefile               # 根目录 Makefile
├── AGENTS.md              # AI 代理开发规范
└── README.md
```

---

# 核心功能

## 后端

### 代码生成

安装 CLI 工具：

```bash
go install github.com/morehao/gocli@latest
```

确保应用目录下存在 `code_gen.yaml` 配置文件，例如 `apps/auth/config/code_gen.yaml`。

运行代码生成命令：

```bash
# 根据表生成完整模块
make codegen APP=auth COMMAND=module

# 仅生成 model 代码
make codegen APP=auth COMMAND=model

# 生成 API 端点代码
make codegen APP=auth COMMAND=api
```

详细文档请参阅 [generate](https://github.com/morehao/gocli?tab=readme-ov-file#generate)。

### API 文档

安装 Swagger 工具：

```bash
go install github.com/swaggo/swag/cmd/swag@latest
```

生成 Swagger 文档：

```bash
make swag APP=auth
```

访问文档（开发模式）：

```
http://localhost:8081/auth/redocs
```

### 项目部署

构建 / 运行 / 测试指定应用。有效 `APP` 取值为 `auth | platformadmin | tenantadmin | gateway`（共享层 `pkg` 无需单独构建）：

```bash
# 列出所有可用应用
make list-apps

# 构建指定应用
make build APP=auth
make build APP=gateway

# 运行指定应用（开发调试）
make run APP=auth
make run APP=platformadmin
make run APP=tenantadmin
make run APP=gateway     # 单进程聚合 auth + platformadmin + tenantadmin

# 运行指定应用的测试
make test APP=gateway
```

应用端口映射：

| 应用 | 端口 |
|------|------|
| auth | 8081 |
| platformadmin | 8082 |
| tenantadmin | 8083 |
| gateway（聚合） | 8100 |

所有应用统一使用 `/v1/{模块}/{操作}` 路由前缀（不含应用名段），OIDC Provider 端点为 `/oidc/*`（在 auth / gateway 上）。

构建 Docker 镜像：

```bash
make docker-build APP=gateway
```

运行容器：

```bash
make docker-run APP=gateway
```

### 快速脚手架新后端项目

安装 `cutter` 工具：

```bash
go install github.com/morehao/gocli@latest
```

在**模板项目根目录（例如 `./`）**下运行：

```bash
gocli cutter -d /goProject/yourAppName
```

这将在 `/goProject` 下创建一个基于当前模板的新项目 `yourAppName`。

更多用法请参阅 [cutter](https://github.com/morehao/gocli)。

---

## 文档入口

- [设计文档](docs/design/README.md)：架构、API、配置、部署与接入指南；含 MCP 用户委托授权（单 issuer）设计。
- [MCP 授权黑盒用例（Go）](./e2e/mcp-auth/README.md)：覆盖发现元数据、RFC 9207 `iss`、令牌 profile 边界、同意入口隔离与自定义域隔离的 HTTP 黑盒套件。用例按环境变量启用——未提供所需环境变量时 skip，不视为通过。
- [SDK README](./sdk/README.md)：RP 侧验签，含 `resource_delegated` 显式入口（`NewResourceVerifier` / `NewResourceVerifierFromJWKS`）与默认 legacy-only 策略。
- [CHANGELOG](./CHANGELOG.md) · [TODO](./docs/TODO.md)：版本变更与已知缺口 / 后续项。

---

## 相关库

所有后端相关组件都在 [golib](https://github.com/morehao/golib) 包中实现。