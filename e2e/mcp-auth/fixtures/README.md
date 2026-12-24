# T16 资源夹具（准备稿 · 待 T7/T8/T12 合入后冻结）

> 状态：**T11 准备稿**（2026-12-24，@ `9017f55`）。T7/T8/T12 尚未合入：当前**不创建夹具数据、不运行本流程**；
> 下方的管理面路径取自 T8 在制品与当前既有 API，T16 执行前必须按合入后的 route/Swagger 逐项核对。
> 完整方案（实体表、步骤、SQL 兜底、风险）在 ignored 文档
> `.dsh/docs/plans/2026-12-24-mcp-auth-t16-fixture-plan.md`（不入库）。

## 目标

为 `e2e/mcp-auth` 的 env-gated 用例与 T16 黑盒验收准备真实数据：

- 2 个共享租户 A/B + 同一自然人 `mcp_user` 同时属于两者；
- 资源 A/B（`resource_kind=mcp`、`status=enable`、`verification_status=verified`、`owner_tenant_id=A`）；
- 资源 scope（`mcp:read`、`mcp:write`）、租户 B 订阅 A/B；
- 预注册 public 客户端 `mcp_verify_client`（S256、`allow_resource_authorization=enable`）与未 opt-in 的 `mcp_verify_disabled`；
- 完整同意流程产出的资源 access token（`aud`=资源、`token_profile=resource_delegated`、`typ=at+jwt`）；
- 旧服务账号 `client_credentials` token（同 issuer、同 `aud`、无 `token_profile`）；
- （可选）CIMD：公网 HTTPS 文档 + `iam_oauth_trust_domain` + 旧 OIDC `iam_oauth_cimd_policy` 绑定。

**不做**：真实 MCP 客户端 / loopback 实机 / 多副本 / 压测仍为 `[待核实]`；夹具就绪不等于这些项通过。

## 运行时 env（T16 产出，存放 `.dsh/tmp/` 或进程环境，不入库）

| 变量 | 说明 |
|---|---|
| `MCP_VERIFY_BASE_URL` / `MCP_VERIFY_ISSUER` | 平台 gateway origin / 平台 issuer |
| `MCP_VERIFY_USERNAME` / `MCP_VERIFY_PASSWORD` / `MCP_VERIFY_TENANT_ID` | `mcp_user` 与登录选定的租户 |
| `MCP_VERIFY_RESOURCE` | 资源 A 规范 URI（`https://mcp-a.example.test/mcp` 等） |
| `MCP_VERIFY_RESOURCE_B` | 资源 B（T16 新增，用于 A1 多/错配负例） |
| `MCP_VERIFY_RESOURCE_SCOPE` | `mcp:read` |
| `MCP_VERIFY_RESOURCE_CLIENT_ID` | `mcp_verify_client` |
| `MCP_VERIFY_RESOURCE_REDIRECT_URI` | 已登记 loopback，如 `http://127.0.0.1:18765/callback` |
| `MCP_VERIFY_RESOURCE_ACCESS_TOKEN` / `..._REFRESH_TOKEN` | 同意→换码产出 |
| `MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN` | 旧 `client_credentials` token（`resource`=资源 A） |
| `TENANT_A` / `TENANT_B` / `RESOURCE_ID_A` / `RESOURCE_ID_B` / `CLIENT_ROW_ID` | T16 断言/调试用 |
| `MCP_VERIFY_CUSTOM_*` | 双 Host V12 深水（参考 `e2e/dualhost/run.sh` / T11 的 `run-dualhost.sh`） |

## 流程（概要，详见 ignored 方案文档）

1. 隔离 PG16 + Redis7 + gateway → `/install/initialize` → 拿平台 admin token。
2. `POST /v1/platform/tenants` 建 A、B（临时密码按首次登录流程改成测试口令）。
3. `mcp_user` 同时加入 A、B：优先邀请 API（`POST /v1/tenant/invites` + `POST /v1/auth/joinTenant`），否则测试 SQL 在 `iam_user` 为同一 `person_id` 补一行。
4. 租户 A 应用 → `POST /v1/tenant/mcp-resources` 建 A/B（audience 为 https URI）→ 处理 `verification_status=verified`（租户域名命中或测试 SQL）→ `PATCH .../status` 置 `enable`；`POST .../scopes` 建 scope。
5. `POST /v1/platform/application-clients` 建 `mcp_verify_client`（code 只能小写+下划线，不能有数字）；`allow_resource_authorization` 经 T8 写入口或测试 SQL 置 `enable`（当前 `application_client` 列已在 T3 合入）。
6. 租户 B 管理员 `POST /v1/tenant/api-resource-subscriptions` 订阅 A/B。
7. 走完整同意流产 token：`/oidc/authorize`（`resource` + S256）→ 登录 → `/oauth/resource/consent` GET 抓 `consentToken` → POST approve → 回调拿 `code`+`iss` → `POST /oidc/oauth/token` 换码。**T16 必须先读 T12 实现再写脚本**（consentToken 字段名/提交格式未冻结）。
8. 旧服务账号 token：复用 Service Account P0 夹具，`client_credentials` 带 `resource=<资源 A>`。
9. 依次解除 `e2e/mcp-auth` 的 env-gated skip；仍缺环境的保持 `[待核实]`。

## 当前不能做 / 未决

- **T7/T8/T12 未合入**：`/oauth/resource/consent` 当前 404（T11 复跑 2 FAIL），资源 profile 路由/令牌端点未接线（`openid+resource` 仍 302 去 sso-login）；本流程等待 T12。
- **R8 CIMD 声明缺口**：T6 已在 discovery 声明 `client_id_metadata_document_supported=true`，但当前 URL `client_id` → 400 unknown client、无 CIMD resolver。CIMD 夹具必须在 T12/T13 兑现解析后才做；在此之前 CIMD 用例保持 SKIP，**不得发布**也**不得**用本地 HTTP/自签文档冒充。
- 资源 `verification_status=verified` 在本地无真实域名控制权；只能用测试专用 SQL / 域名行种子，T16 证据必须标注「非生产流程」。
- 夹具脚本待 T8 路由冻结后补成可执行版本（放本目录或 `.dsh`），不提前塞假数据、不放宽断言。
