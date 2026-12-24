# MCP 单 issuer 验收（Go 黑盒骨架）

本目录是 **MCP 用户委托授权（单 issuer）V2 的纯 HTTP 黑盒验收模块**，只依赖 Go 标准库，
不 import 任何 `ark-iam` 生产包。它和 `e2e/` 下的 Playwright 浏览器用例互补：

- `e2e/tests/**`：真实浏览器 / 登录页 / 同意页交互（既有 OIDC SSO 回归，T16 再补 MCP 同意页）；
- `e2e/mcp-auth/**`（本目录）：协议层黑盒 —— 发现元数据、RFC 9207 `iss` 授权响应、令牌 profile 边界、
  同意入口隔离、自定义域 Host 隔离。

> 本模块是 T4 的**失败优先**测试骨架：连到实现前的基线应**红**；`t.Skip` 的用例只是「当前环境/夹具不具备」，
> **不是通过证据**。权威覆盖矩阵见
> `.dsh/docs/plans/2026-12-24-mcp-auth-acceptance-matrix.md`（ignored，不入库）。

## 目录

| 文件 | 覆盖 | 说明 |
|---|---|---|
| `harness_test.go` | — | HTTP / JSON / JWT 解包 / 环境变量夹具（无外部依赖） |
| `metadata_test.go` | V1、V11、V12、V14（元数据） | 两份 discovery 同一快照、issuer/端点、RFC 8414、能力声明、`/oauth-as` 不存在、共享 JWKS、自定义域 Host 隔离 |
| `rfc9207_test.go` | V14、V11（响应）、V2 回归 | 错误授权响应（`prompt=none` 无会话 / 非法 prompt）与成功授权响应的 `iss`；成功流另验旧 OIDC ID Token `iss`/`aud` |
| `consent_isolation_test.go` | V13 | 同意入口挂载、任意 Origin 不回显、跨站无 `consentToken` POST 被拒 |
| `profile_boundary_test.go` | V3、V4、V9（claims 层） | `openid+resource` 拒绝、多/空 resource 拒绝、资源 token claims、legacy vs resource claims 边界 |
| `pending_test.go` | A1–A8、V5–V8、V10、V12 深水区、V13 深水区 | **显式 skip 占位**：依赖真实客户端 / loopback 实机 / 多副本 / 完整同意夹具；T16 替换为真实断言 |

映射到验收 ID 的完整表在验收矩阵中维护。

## 当前验证状态（T11 复跑 @ 集成 HEAD `9017f55`，T6 已合入）

- 主跑：**8 PASS / 2 FAIL / 19 SKIP**（隔离 PG16 + Redis7 + gateway :18101，真实 admin 登录）。
  - PASS：`TestV1_*`（2）、`TestV11_*` 元数据 4 项、`TestV14_RFC9207_ErrorResponseCarriesIss`（`prompt=none` 中间件 + `invalid_request` 两条路径）、`TestV14_RFC9207_SuccessResponseCarriesIss`（登录→code→换码→ID Token）。
  - FAIL（**等待 T7/T8/T12/T13，非 T6 缺陷**）：`TestV13_ConsentRouteMounted`、`TestV13_ConsentPreflightAndCrossSiteOriginIsolated` —— `/oauth/resource/consent` 仍 404。
  - SKIP：资源夹具 env-gated 6 项 + 占位 13 项（T16 解除）。
- 双 Host 附加：`TestV12_CustomHostIsolation` **PASS**（`MCP_VERIFY_CUSTOM_*`；D Host 的 RFC 8414 返回 404 —— hostresolve 的 D-Host 路径白名单只含 `/v1/auth/`、`/oidc/`、`/v1/tenant/`，不含 `/.well-known/`）。
- 已知发布阻塞：discovery 已声明 `client_id_metadata_document_supported=true`，但 CIMD 解析未实现（URL `client_id` → 400 unknown client）；T12/T13 接线前不得发布（详见 T11 证据 / 验收矩阵 R8）。
- 夹具准备：见 `fixtures/README.md`（T16 执行前须等 T7/T8/T12 合入并按实际路由核对）。

## 运行

```bash
cd e2e/mcp-auth

# 1) 编译 + vet（无环境变量时全部 HTTP 用例 skip，退出码 0）
go test ./...
go vet ./...

# 2) 连到已启动的 gateway/auth 实例（推荐本地 gateway :8100，已 /install/initialize）
MCP_VERIFY_BASE_URL=http://localhost:8100 go test -v ./...

# 3) 完整一点：带一个可登录账号（成功 RFC 9207 + 旧 OIDC 回归）
MCP_VERIFY_BASE_URL=http://localhost:8100 \
MCP_VERIFY_USERNAME=admin MCP_VERIFY_PASSWORD=Admin123 \
go test -v ./...

# 4) 只跑某一个验收项
go test -v -run 'TestV1_|TestV11_' ./...
```

> 本目录自带局部 `go.work`（只 `use .`），因此 `go test ./...` 直接使用本模块，不受仓库根
> `go.work` 约束，也不需要把 e2e 夹具加进生产模块表。请**在 `e2e/mcp-auth` 目录内**执行。
>
> 实现在基线时预期失败（这就是失败优先）：`/.well-known/oauth-authorization-server/oidc` 404、
> 两份元数据缺 `authorization_response_iss_parameter_supported` / `client_id_metadata_document_supported`、
> 授权错误响应缺 `iss`、同意入口 404。T1/T6/T12/T13 合入后应逐项转绿。

### 无环境变量时

`newHarness` 在 `MCP_VERIFY_BASE_URL` 为空时 `t.Skip`；`newCustomHostHarness` 在自定义域环境变量为空时 skip；
需要真实资源的用例在对应夹具环境变量为空时 skip。**skip 不算验收通过**：证据表只认「实际执行且通过」的测试。

## 环境变量

| 变量 | 默认 | 用途 |
|---|---|---|
| `MCP_VERIFY_BASE_URL` | 空（未设 → skip） | 传输层 **origin**，如 `http://localhost:8100`（只接受 `scheme://host[:port]`，不带路径；挂载前缀写进 `MCP_VERIFY_ISSUER`，如 `http://host/iam/oidc`） |
| `MCP_VERIFY_ISSUER` | `{BASE_URL}/oidc` | 平台 issuer 精确值（可含挂载前缀，如 `http://host/iam/oidc`） |
| `MCP_VERIFY_OIDC_CLIENT_ID` | `platform_admin_web` | 既有 OIDC 客户端（用于错误/成功授权流） |
| `MCP_VERIFY_OIDC_REDIRECT_URI` | `http://localhost:4001/auth/callback` | 上述客户端登记的 redirect URI |
| `MCP_VERIFY_USERNAME` / `MCP_VERIFY_PASSWORD` | 空（未设 → 成功流 skip） | 一个可登录、非临时密码的账号 |
| `MCP_VERIFY_TENANT_ID` | 空 | 多租户用户登录时选定的租户（空则取返回的第一个） |
| `MCP_VERIFY_CUSTOM_ADDR` | 空 | 自定义域专用实例的本机传输地址（如 `http://127.0.0.1:8201`） |
| `MCP_VERIFY_CUSTOM_HOST` | 空 | 自定义域 Host 头（如 `login.acme.test:8201`）；两者都设才跑 V12 |
| `MCP_VERIFY_CUSTOM_ISSUER` | `http://{CUSTOM_HOST}/oidc` | 期望的自定义域 issuer |
| `MCP_VERIFY_RESOURCE` | 空 | 已登记的 MCP 资源规范 URI（V3/V4 夹具） |
| `MCP_VERIFY_RESOURCE_CLIENT_ID` | 空 | 已 `allow_resource_authorization=enable` 的预注册客户端 |
| `MCP_VERIFY_RESOURCE_REDIRECT_URI` | 空 | 该客户端登记的 redirect URI |
| `MCP_VERIFY_RESOURCE_SCOPE` | `mcp:read` | 资源 scope（用于多 resource 拒绝用例；可按夹具调整） |
| `MCP_VERIFY_RESOURCE_ACCESS_TOKEN` | 空 | T16 完整同意→换码产出的资源 access token（claims 断言） |
| `MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN` | 空 | 旧 `client_credentials` 服务账号 token（claims 边界断言） |
| `MCP_VERIFY_RESOURCE_KID` | 空 | 可选：期望出现在 `/oidc/keys` 的资源签名 `kid` |

`MCP_VERIFY_RESOURCE*` / `*_TOKEN` 的夹具由 T16 准备（资源/scope/订阅/客户端 opt-in/同意流程）。
T4 不造这些数据、不实现同意闭环；没有夹具的用例保持 skip。

### 自定义域（V12）

需要双 Host 部署。仓库已有 `e2e/dualhost/run.sh` 起隔离栈（公共 gateway :8200 + D 专用实例 :8201），
可以在此基础上跑：

```bash
MCP_VERIFY_BASE_URL=http://platform.test:8200 \
MCP_VERIFY_ISSUER=http://platform.test:8200/oidc \
MCP_VERIFY_CUSTOM_ADDR=http://127.0.0.1:8201 \
MCP_VERIFY_CUSTOM_HOST=login.acme.test:8201 \
MCP_VERIFY_CUSTOM_ISSUER=http://login.acme.test:8201/oidc \
go test -v -run TestV12_ ./...
```

（`platform.test` 需能解析到测试机——dualhost 用 Chromium `--host-resolver-rules`；Go 侧可改用
`MCP_VERIFY_BASE_URL=http://127.0.0.1:8200` 但 Host 解析依赖 Host 头，当前平台 harness 不注入 Host 覆盖，
T16 若需要可补 `MCP_VERIFY_HOST`。V12 用例本身只要求 `CUSTOM_ADDR` + `CUSTOM_HOST`，平台侧另需
`BASE_URL` 用于对比 issuer。）

## 设计边界 / 不能由本模块证明的事

- **sdk/rp 验签策略**（默认 legacy 拒新 profile、MCP 显式只收 `resource_delegated`、同 issuer/同 aud/
  同密钥的双向负例，V4/V9）：属 D lane 的 Go 单测（`sdk/rp/**`），本模块只验令牌 claims。
- **真实 MCP 客户端互操作**（A6/V5）、**loopback 实机**（V7）、**多副本/并发撤销**（A8/V8）、
  **压测**：本模块以 skip 占位标注，不能作为实机证据。
- **同意 token 一次性/会话绑定/重放/scope 篡改**（V13 深水区）：需要真实浏览器会话与 `consentToken`，
  由 T16 浏览器用例 + B 的 handler 单测覆盖；本模块只覆盖 CORS 与无 token 跨站 POST 被拒。
- **回滚开关**（V10）：需要第二套关闭 resource profile 的部署。
- 公网 CIMD 文档抓取与 SSRF（V6/V11）：需要真实 HTTPS 文档与信任域；T16 夹具环境验证。

## 基线预期

连到 `649035f`（未实现）的 gateway 时：

- `TestV1_PlatformIssuerDiscoveryAndCanonicalEndpoints` / `TestV11_MetadataDocumentsAreOneSnapshot`：
  RFC 8414 路由 404 → 失败；
- `TestV11_IssuerLevelCapabilitiesDeclared`：缺两个能力字段 → 失败；
- `TestV14_RFC9207_ErrorResponseCarriesIss`：302 有 error/state 但缺 `iss` → 失败；
- `TestV14_RFC9207_SuccessResponseCarriesIss`：登录成功流有 code 但缺 `iss` → 失败；
- `TestV13_ConsentRouteMounted` / `TestV13_ConsentPreflightAndCrossSiteOriginIsolated`：路由 404 → 失败；
- `TestV1_NoLegacyOAuthASPaths` / `TestV11_UnionEnumerationsPreserved` / `TestV11_SharedJWKSIsPublicOnly`：
  基线已满足（否定项/旧能力保留）→ 通过属预期，不表示新功能已实现。

T4 基线实跑记录见 `.dsh/docs/evidence/2026-12-24-mcp-auth-t4-baseline.txt`（ignored）。
