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
| `prm_test.go` | RFC 9728 PRM | 三个 `/mcp/v1` resource 的 `/.well-known/oauth-protected-resource/...` 文档、`resource`/`authorization_servers`/`scopes_supported`、401 `resource_metadata` 挑战 |
| `pending_test.go` | A1–A8、V5–V8、V10、V12 深水区、V13 深水区 | **显式 skip 占位**：依赖真实客户端 / loopback 实机 / 多副本 / 完整同意夹具；T16 替换为真实断言 |

映射到验收 ID 的完整表在验收矩阵中维护。

## 当前验证状态（T17 最终复验 @ 集成 HEAD `3928f6a`；T16 主流程 @ `3c429cc`）

- **T17 最终复验 @3928f6a（含 `73061cc` 同意审计）**：`TestT16_SetupFixtures` / `TestT16_ResourceProfileEndToEnd` / `TestT16_ConsentTokenIsolationDeep` / `TestT17_ConsentAuditLogs` 全部 PASS；夹具后全套 **15 PASS / 18 SKIP / 0 FAIL**；`consent.approve` DB 3 条 + API `actionType=consent` total=3；`TestConsentAuditApproveAndDeny` 单测 PASS。
- **无夹具主跑（@3c429cc）**：**10 PASS / 19 SKIP / 0 FAIL**（exit 0；T11 的 2 个 `TestV13_*` FAIL 已转绿）。
- **夹具就绪后再跑**：**15 PASS / 16 SKIP / 0 FAIL**（exit 0）——新增 PASS：`TestV4_OpenIDWithResourceRejected`、`TestV4_MultipleOrEmptyResourceRejected`、`TestV3_ResourceAccessTokenClaims`、`TestV4_TokenProfileBoundaryClaims`（资源 subtest）、`TestV11_RFC9207_ResourceProfileErrorResponseCarriesIss`。
- **真实资源授权链路**（`TestT16_ResourceProfileEndToEnd`，需 `MCP_VERIFY_T16_FLOW=1`）：PASS —— 真实登录→authorize(resource)→302 consent_token→JSON consent→approve→code+iss→token→claims→A→B invalid_target→refresh 轮换→我的授权撤销→refresh invalid_grant→重新同意。
- **V13 深水**（`TestT16_ConsentTokenIsolationDeep`）：PASS —— 跨站 Origin 403（token 未消费）、重放 403 invalid_consent_token、无会话 403 login_required。
- **V10 关闭开关**：同 port/issuer 切 `resourceProfileEnabled=false` → 元数据能力不撤回、resource authorize/consent 404 disabled、旧 OIDC 8 PASS、oauth 数据计数不变。
- **V12 双 Host 深水**：`TestV12_CustomHostIsolation` PASS（D 自定义 issuer/JWKS/oauth-as 404/consent 404/RFC 8414 404）；D Host 带 `resource` → 400（未进入 consent/资源 profile）；D discovery 不声明 CIMD。
- **仍 SKIP / `[待核实]`**：真实 MCP 客户端、loopback 实机、真实双租户登录（`SingleMembershipTenantSelector` 要求单租户用户；A2 用包级证据）、多副本、压测、CIMD 公网文档、Playwright 浏览器全量、旧 SA token 黑盒夹具。
- 详细证据（`2026-12-24-mcp-auth-t16-evidence.md` 等在 `.dsh/docs/evidence/`）；夹具步骤见 `fixtures/README.md`。
- 注意：`3c429cc` 之后 lead 又合入 `73061cc`（同意 approve/deny 审计修复）；T16 证据在 `3c429cc` 采集，未在 `73061cc` 重跑，未覆盖审计断言。核心链路不受影响。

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
| `MCP_VERIFY_T17_AUDIT` | 空 | `=1` 时运行 `TestT17_ConsentAuditLogs`（查 `/v1/platform/oauth-audit-logs?actionType=consent`；需平台 admin env 别名 `MCP_VERIFY_T16_ADMIN_*`） |
| `MCP_VERIFY_RESOURCE_B` | 空 | 第二个合法资源（A→B code/refresh 拒绝；T16 新增） |
| `MCP_VERIFY_RESOURCE_REFRESH_TOKEN` | 空 | T16 flow 产出的 refresh token（可选） |
| `MCP_VERIFY_T16_SETUP` | 空 | `=1` 时运行 `TestT16_SetupFixtures`（夹具创建；仅隔离测试环境） |
| `MCP_VERIFY_T16_ENV_OUT` | 空 | setup 写出的夹具 env 文件（只放 `.dsh/tmp`） |
| `MCP_VERIFY_T16_TENANT_USERNAME` / `..._PASSWORD` / `..._TENANT_ID` | 空 | setup 创建的租户 admin（单租户用户）与租户 id |
| `MCP_VERIFY_T16_FLOW` | 空 | `=1` 时运行 `TestT16_ResourceProfileEndToEnd` 与 `TestT16_ConsentTokenIsolationDeep` |
| `MCP_VERIFY_T16_FLOW_ENV_OUT` | 空 | flow 写出 token env（供 claims 用例；只放 `.dsh/tmp`） |
| `MCP_VERIFY_T16_CONSENT_ORIGIN` | `http://localhost:4000` | 同意 POST 的 `Origin`（等于 `frontendLoginURL` origin，自动在同意 CORS 白名单） |
| `MCP_VERIFY_T16_ADMIN_USERNAME` / `..._ADMIN_PASSWORD` | 空 | 平台 admin（`/install/initialize` 的 admin；仅 setup 用） |
| `MCP_VERIFY_T16_PG_CONTAINER` | 空 | setup 用 `docker exec psql` seed `iam_domain` 测试行的隔离 PG 容器名 |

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
