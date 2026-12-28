# Changelog

## [v0.5.6] - 2026-12-28

### Features

- **directory**: 在线目录查询 API 与 Go SDK (#168)
- **auth**: 应用级 + D 租户级登录方式配置开关 (#167)

**Full Changelog**: https://github.com/morehao/ark-iam/compare/v0.5.5...v0.5.6

## [v0.5.5] - 2026-12-25

### Features

- **mcp-auth**: single-issuer MCP authorization and machine identity (#164)
- **service-account**: 服务账号 P0 — 标准 OAuth 2.0 机器身份与统一授权 (#160)

### Docs

- **p0**: 补充服务账号 P0 存量库补数清单与目录 audience 口径 (#162)

**Full Changelog**: https://github.com/morehao/ark-iam/compare/v0.5.4...v0.5.5

## [v0.5.4] - 2026-12-23

### Features

- **deploy**: add k3s kustomize manifests (#156)

### Fixes

- **oidc**: refresh 轮换保留 client 归属与 issuer (#157)

### Docs

- **integration**: split onboarding into two paths and add diagrams (#155)

**Full Changelog**: https://github.com/morehao/ark-iam/compare/v0.5.3...v0.5.4

## [v0.5.3] - 2026-12-17

### Features

- **auth**: 自定义无应用准入 403 页与登出落地页（noAppAccessPageURL / loggedOutPageURL） (#152)

**Full Changelog**: https://github.com/morehao/ark-iam/compare/v0.5.2...v0.5.3

## [Unreleased]

### Features

- **auth**: 新增登录方式配置，采用**「登录标识类型 × 凭证方式」组合模型**（`model.LoginMethod`，形如 `<identifier>_<credential>`）：本期仅实现密码组合 `username_password` / `email_password` / `phone_password`（`model.LoginMethodUsernamePassword` / `LoginMethodEmailPassword` / `LoginMethodPhonePassword`）；验证码组合 `email_otp` / `phone_otp` 尚未实现，配置写入会被拒（旧标识类型值 `username`/`email`/`phone` 也不再是合法登录方式值）。`iam_application` 与 `iam_tenant` 各新增 `allow_username_password_login` / `allow_email_password_login` / `allow_phone_password_login` 三个 `varchar(16)` 具名枚举列（应用侧 `AppUsernamePasswordLoginPolicy` / `AppEmailPasswordLoginPolicy` / `AppPhonePasswordLoginPolicy`，租户侧 `TenantUsernamePasswordLoginPolicy` / `TenantEmailPasswordLoginPolicy` / `TenantPhonePasswordLoginPolicy`；`enable`/`disable`，默认 `enable`；空值/历史行按启用，显式 `disable` 或非法存储值按关闭 fail-closed）；生效集合为**应用级 ∩ D 租户级**（`iam_tenant` 三列仅 dedicated 租户生效，中央/共享 issuer 无租户层；CIMD URL 客户端经绑定应用受应用级约束）。`pkg/core/loginmethod.ClassifyIdentifier` 只判定登录标识类型（与查库分流同一实现），`/oidc/login` 再以 `model.LoginMethodFor(identifierType, password)` 求组合方式，在密码校验前门禁，未开放返回业务码 `110019`（HTTP 200 信封）并写登录失败审计（`detail` 含 `method:<组合方式>, reason:login method not allowed`，如 `method:username_password`）；`/oidc/login-config` 新增 `loginMethods`（组合方式固定顺序 `username_password` → `email_password` → `phone_password`，空数组=无可用方式）；`/oidc/login` 与 `/oidc/login-config` 校验票据固化 issuer 与请求 issuer 一致，防跨 Host 绕过。平台应用与 D 租户管理面新增 `loginMethods` 读写（组合方式取值；应用非法值 `100767`「登录方式配置不合法（当前仅支持 username_password/email_password/phone_password）」；租户仅 D 可写，shared 传非空或非法值报 `100213`「登录方式配置不合法（仅专属域名租户可配置，且当前仅支持 username_password/email_password/phone_password）」）；登录页与平台控制台应用/D 租户表单同步按组合登录方式配置展示与门禁。
- **menu**: 菜单维护权下放到**应用归属租户**。新增 `application.owner_type`/`owner_tenant_id`（归属唯一租户，immutable；内置应用归属平台租户 `t_platform`）；租户侧新增应用菜单维护接口 `POST/GET/PUT/DELETE /v1/tenant/applications/{appID}/menus`（仅归属租户系统管理员可写，非归属报 `100606`）；新增 `GET /v1/tenant/applications/owned`（归属当前租户应用列表）。前端菜单管理页由平台控制台迁到租户控制台；平台管理员维护内置应用菜单改在租户控制台进行。
- **mcp-auth**: 新增 MCP 用户委托授权（单 issuer）：平台 issuer 同时承载既有 OIDC 与 `resource_delegated` profile。新增 RFC 8414 元数据 `GET /.well-known/oauth-authorization-server/oidc`（与 OIDC Discovery 同一快照）；授权成功/错误响应（含 `prompt=none` 中间件路径）返回 RFC 9207 `iss`；`/oidc/authorize` 支持唯一 `resource`（RFC 8707）与 S256 PKCE；新增同意入口 `GET/POST /oauth/resource/consent`（JSON，一次性 `consentToken` 绑定会话/授权请求/scope/TTL）及 login-web 同意页 `/login/consent`（首次/新增权限/拒绝/错误态）；新增资源 access token（`typ=at+jwt`、`token_profile=resource_delegated`、`aud`=唯一资源 URI）与 refresh/revoke/introspect、仅资源 profile 的 loopback 动态端口；CIMD URL 客户端共享解析与旧 OIDC 策略绑定（`iam_oauth_cimd_policy`，旧 OIDC 默认无绑定即拒）；资源 profile 总开关 `oidc.resourceProfileEnabled`（默认 `false`）。
- **mcp-auth**: 新增授权管理面与页面：个人中心「我的授权」、租户台「授权管理」（资源目录 / 自有资源+scope / 授权记录，按条与按资源撤销）、平台台「授权治理」（信任域 / 配额 / 授权审计 / 兜底撤销 / API 资源 scope），以及 `allow_resource_authorization` 客户端 opt-in。新增授权、审计、资源与 scope、订阅、信任域、CIMD 策略管理 API；资源停用、scope 停用、取消订阅、成员挂起、平台兜底撤销与审计联动；内置菜单新增 9 行（授权管理 / 授权治理 2 个目录 + 7 个页面入口，按既有约定由运维补录）。
- **sdk**: `sdk/rp` 新增 MCP 资源显式验签入口 `NewResourceVerifier` / `NewResourceVerifierFromJWKS`（只接受 `resource_delegated`，校验 `typ=at+jwt`、唯一 `aud`、issuer、`tenant_id`/`user_id`/scope 等）；默认 `NewVerifier*` 保持 legacy-only；新增 `WithTokenProfile` / `WithTokenProfiles` 期望 profile 选项。

### Breaking Changes

- **menu**: **删除平台端菜单写接口** `POST /v1/platform/menus`、`PUT/DELETE /v1/platform/menus/{menuID}`（无兼容别名），平台端仅保留只读 `GET /v1/platform/menus*`。菜单写统一走租户侧 `applications/{appID}/menus`。
- **application**: 创建应用入参新增 `ownerTenantID`（第三方应用必填，指定归属租户）；`owner_type`/`owner_tenant_id` 创建后不可改（`ApplicationUpdateReq` 不含该字段）。内置应用改为归属平台租户、`owner_type=tenant`。
- **appassembly**: 域依赖新增 `menu` → `application`；最小集 `DefaultConsoleDomains` 随之携带 `application` 域（外部嵌入如使用该常量，实例将额外挂载 application 域）。
- **db**: 升级 `golib` 至 v1.41.2，适配其破坏性变更 `dbgorm.Config.URL` → `DSN`：配置键同步由 `db_configs[].url` 改为 `dsn`（**连接串的值不变**，仍是带 scheme 的 URI）。漏改 `dsn` 时 DSN 取到空串，启动报 `no registered dialector matches dsn`（gateway 更早一步在前置校验报 `config.DB.DSN is required`）；自写 dialector 需把 `MatchURL`/`ParseURL` 改名为 `MatchDSN`/`ParseDSN`（本仓无自写 dialector）。

### Upgrade Notes

- **mcp-auth / 开关与部署**：`oidc.resourceProfileEnabled` 默认 `false`。关闭时带 `resource` 的授权请求、资源 profile 的 token/revoke/introspect 与同意动作被拒绝且不回落旧 OIDC；旧 OIDC 行为不变，issuer 级元数据能力不随开关撤回。启用前需准备资源/scope/订阅、`allow_resource_authorization=enable` 的预注册客户端或 CIMD 信任域/策略，并保证 login-web 的 `/login/consent` 页面与 `/oauth/resource/consent` API 经同源可达；同意入口默认仅同源，`oidc.frontendLoginURL` 的 origin 自动并入允许列表，额外跨源需配置 `oidc.resourceConsentAllowedOrigins`。
- **sdk/rp**：默认验签器（`NewVerifier` / `NewVerifierFromJWKS` 与既有 `WithIssuer`/`WithAudiences` 调用）只接受 legacy 令牌；带 `token_profile=resource_delegated` 或未知 profile 的新资源令牌会被拒绝。旧 OIDC 与服务账号调用无需修改；MCP 资源服务器必须改用 `NewResourceVerifier` / `NewResourceVerifierFromJWKS`。旧 ID Token 与旧 access token 的用途区分尚未解决——旧资源仍须配置精确 `aud`，且不得把 ID Token 送入 access-token 验签（见 `docs/TODO.md`）。
- **deps**：`github.com/zitadel/oidc/v3` 统一升级到 `v3.56.0`（5 个 go.mod）；新增 `authelia.com/provider/oauth2 v0.4.8`（资源委托 profile 适配器）与 `authelia.com/provider/jose v0.2.1`。旧 OIDC 发现/授权流程保持兼容。

### Docs

- 同步 MCP 用户委托授权（单 issuer）的设计与接入文档（架构 / API / 配置 / 部署 / 接入 / 概念 / 密钥轮换 / 术语）、`sdk/README.md` 显式资源验签指南，以及根 README 中英文的 MCP 与 `e2e/mcp-auth` 入口；新增 `docs/TODO.md` 中本期未做/未核实项。

## [0.3.2] - 2026-11-14

### Features

- **ui**: 前端视觉对齐 ark-go-starter（Ant Design 原生） (#108)

**Full Changelog**: https://github.com/morehao/ark-iam/compare/v0.3.1...v0.3.2

## [v0.1.3] - 2026-11-09

### Features

- IAM 表名与索引名统一加 iam_ 前缀以支持内嵌业务单体 (#83)

### Fixes

- **iam**: /config.json 运行时配置补齐 CORS/issuer/clientId + 文档 (#82)

**Full Changelog**: https://github.com/morehao/ark-iam/compare/v0.1.2...v0.1.3

## [v0.1.2] - 2026-11-06

### Fixes

- **release**: 门面包补 repository 字段并 bump 0.1.2（修复 provenance 校验） (#80)

**Full Changelog**: https://github.com/morehao/ark-iam/compare/v0.1.1...v0.1.2

## [v0.1.1] - 2026-11-06

### Features

- **iam**: 可嵌入 IAM 库 + 前端单门面包 @morehao/ark-iam-react 与 CI 发布链路 (#77)
- **app**: gate console requests by app access and add audit log query (#75)
- **application**: add per-user application access and token gate (#74)
- **oauth-client**: enforce client type invariants and secret policy (#73)
- **seed**: replace startup seeding with a one-time /install bootstrap (#72)
- **oidc**: add rp sdk, rpapi directory api, and signing key rotation (#70)
- **oidc**: add app-scoped groups claim with app-owned role codes (#68)
- **dbclient**: enforce explicit tenant scope with fail-closed isolation (#67)
- **tenant**: provision builtin tenant admin with one-time password (#53)
- **tenant**: add tenant suspension gates and move member management to tenant console (#52)
- **role**: scope role assignment by app; tenant console admin-only (#51)
- **iam**: rework service account ownership and consolidate platform console IA (#50)
- **menu**: extract shared svcmenu and add platform my menu tree (#46)
- **menu**: add role menu visibility control (#45)
- **auth**: add login config policy to gate registration and tenant creation (#44)
- **auth**: add login rate limit and move OIDC wiring to router (#39)
- **tenantadmin**: 组织容器化重构 + 租户角色管理 + 权限域清理 (#36)
- migrate to string-ID primary keys with PostgreSQL support (#35)
- **platformadmin**: 按应用作用域管理菜单并支持租户侧动态菜单 (#29)
- **frontend**: complete and beautify all admin apps + backend fixes (#27)
- **oidc**: real-time unified logout via back-channel + frontend-split shared packages (#26)
- **oidc**: invalidate OIDC tokens after global SSO logout (#22)
- 适配 golib v1.31.0 破坏性变更且修复 lint (#19)
- **e2e**: OIDC SSO 测试完善 — 从8个扩展到约29个用例 (#18)
- **sso-test-app**: 新增退出登录功能，支持本地退出和全局退出 (#16)
- SSO E2E Playwright 迁移 & 前端应用精简 (#15)
- **frontend**: add unified API response handler with error interceptor (#9)
- **auth**: unify password, tenant selection, and sso login flow (#8)
- **iam**: complete register, api-key auth, and domain management
- **iam**: implement cross-tenant person model
- **iam**: unify connector authentication flow
- **iam**: add application secret management (list/create/delete)
- **iam**: add connector factory list and test functionality
- **iam**: add SSO provider list and IdP config management
- **iam**: register role application management routes
- **iam**: add role application management methods to controller
- **iam**: add role application management methods to service
- **iam**: add role application DTOs
- **iam**: register role user management routes
- **iam**: add role user management methods to controller
- **iam**: add role user management methods to service
- **iam**: add role user DTOs
- **iam**: register application role management routes
- **iam**: add application role management methods to controller
- **iam**: add application role management methods to service
- **iam**: add application role DTOs
- **iam**: implement proper SSO code exchange for user info
- **iam**: implement proper SSO authorization URL building
- **iam**: register session routes in user router
- **iam**: add session controller for user session management
- **iam**: add session service for user session management
- **iam**: add session DAO for user session management
- **iam**: add session DTO for user session management
- **iam**: complete controller/service/dto layer restructuring
- **iam**: complete code layer restructuring
- **iam**: complete router layer restructuring
- **iam**: complete object layer restructuring
- **iam**: remove objsystem directory
- **iam**: merge objorganization into objtenant
- **iam**: migrate system.go to objtenant
- **iam**: create objaudit directory and migrate log.go
- **auth**: add authentication module with refresh token and SSO support
- **iam**: add infrastructure for all modules including routers, error codes and swagger docs

### Fixes

- **menu**: order menus by sort so console ordering takes effect (#65)
- **auth**: enforce allow_join_by_invite gate on tenant join (#64)
- **oauth-client**: correct display, app binding, and detail route (#62)
- **ui**: pin list action column and bound column widths (#54)
- **auth/oidc**: 协议合规与主流设计对齐 (#32)
- **oidc**: fix OIDC provider correctness (#11)
- **iam**: enforce tenant-scoped object access
- **iam**: close audit gaps in routing and query binding
- **makefile**: correct MAIN_DIR path to resolve build error
- **iam**: fix object package imports after restructuring

### Refactors

- **oidc**: extract pkg/identity and consolidate rp oidc capability (#71)
- **model**: enforce explicit json and enum column types (#69)
- **seed**: identify seed rows by immutable seed key (#63)
- **seed**: declare field authority and rename seed identities (#61)
- **pkg**: flatten shared layer and merge credential helpers (#60)
- **iam**: type dictionary enums with named string types (#59)
- **iam**: type enums, rename app source, and serve dropdowns server-side (#58)
- **iam**: retire department and role business codes (#57)
- **iam**: rename organization container to department (#56)
- **role**: rename admin_level to admin_type with admin/normal (#55)
- **user**: merge member management into user module (#49)
- **ui**: unify design tokens and extract shared display components (#48)
- **auth**: self-registration via oidc flow and tenant member rework (#43)
- **role**: redesign role dimension and split org management (#42)
- rename gincontext id getters with String suffix (#41)
- **auth**: overhaul auth session, password and OIDC connector flows (#40)
- **oidc**: consolidate oidcop into core and unify identity read (#38)
- **oidc**: route provider protocols with hint-carrying handlers (#37)
- **dao**: add generic id type to gorm dao (#33)
- unify routing path params, DTO tags and swagger docs (#31)
- split API paths by application identifier (#30)
- **oidc**: drop login-web OIDC client, align to OP-hosted login UI (#28)
- **iam-split**: split monolithic IAM into four services (auth/platformadmin/tenantadmin/gateway) (#25)
- split IAM into auth, platformadmin, tenantadmin apps (#17)
- adapt to golib v1.31.1 gormplugin and testkit APIs (#20)
- **oidc**: move protocol state from process memory to Redis (#13)
- **iam**: add /auth prefix to auth route paths
- **session**: migrate session revocation to condition-based approach
- **dao**: align api_key, application_secret and session DAOs with genericdao pattern
- **user**: consolidate user related modules into single user.go
- **iam**: split permission and auth services into domain-specific files with matching controller updates
- **iam**: split permission and tenant controllers into domain-specific files
- **iam**: split user controller and service into domain-specific files
- **iam**: domain-based controller/service restructuring
- **iam**: reorganize layers by business domain
- **iam**: remove underscores from package names and add swagger docs
- **code**: remove legacy error code definitions
- **iam**: update code_gen config for tenant management
- **config**: restructure project layout and update code_gen config
- move project files from backend/ to root level
- **sql**: use singular table names in iam schema
- **sql**: migrate to unified IAM schema with complete audit fields

### Docs

- **design**: rewrite design docs with SSO/OIDC concepts and guides (#34)
- **iam**: restructure design docs and align with implementation (#24)
- add IAM lightweight optimization implementation plan
- add IAM lightweight optimization design spec
- add logto migration priority documentation
- **iam**: merge IAM and Logto API docs for feature gap analysis
- 添加 IAM 应用领域划分实施计划
- 添加 IAM 应用功能领域划分设计文档
- **iam**: supplement missing logto apis mapping documentation
- **iam**: add Logto API mapping document
- add project documentation and configuration files

### Other Changes

- build+refactor: golib v1.33.0 升级、user 表名回归、service 上下文改造、DAO BuildCondition 改用 clause (#76)
- Revert "refactor: split IAM into auth, platformadmin, tenantadmin apps (#17)" (#21)
- Feature/OIDC sso flow (#14)
- Feat/login debug (#12)
- Perf/optimize table schema (#10)
