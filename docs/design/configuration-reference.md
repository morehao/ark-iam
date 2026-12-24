# 配置参考（Configuration Reference）

> 本文说明 Ark IAM 各应用 `config.yaml` 的配置项。四个应用（auth / platformadmin / tenantadmin / gateway）共享同一套 `pkg/config.Config` 结构，差异主要在 `server.name/port`、OIDC 相关项，以及**仅 auth 生效**的登录限流（`security.login.ratePerMinute` / `burst`）、`server.trustedProxies`（四个应用均读取并调用 `SetTrustedProxies`，见 §2）、**仅 platformadmin / tenantadmin 各自声明**的 `oidc.backChannelLogoutPath`、**仅 auth / gateway 声明**的 `oidc.consoles`、**仅 gateway 声明且仅 gateway 组合根读取**的 Host 解析与 D 专用实例拓扑项（`oidc.pinnedTenant`/`oidc.dedicatedD`/`oidc.hostBindingKillSwitch`，四个应用 `oidc` 段的实际声明差异见 §1.3）。RP 侧（含外部应用）的 OIDC/目录能力另由 `sdk` 提供，旋钮见 §11；「装配进单个进程」的形态改用内部 `pkg/appassembly` 的 `appassembly.Config`（精简字段 + 可选透传完整 `pkgconfig.Config`，仅限 ark-iam 自身 app），见 §12。
>
> 配置加载顺序：环境变量 `APP_CONFIG_PATH` 指定路径 → 相对**当前工作目录**的 `../config/config.yaml` → **可执行文件所在目录的上一级** `config/config.yaml`；三者皆无时仍按相对路径加载并启动失败（panic）。引导令牌有两个来源——环境变量 `BOOTSTRAP_TOKEN`（高优先级）与 YAML 的 `install.bootstrapToken`（回落），见 §1.1 / §1.2。

---

## 目录

1. [配置总览](#1-配置总览)
2. [server（服务）](#2-server服务)
3. [log（日志）](#3-log日志)
4. [trace（链路追踪）](#4-trace链路追踪)
5. [db_configs（数据库）](#5-db_configs数据库)
6. [redis_config（缓存）](#6-redis_config缓存)
7. [security（登录安全）](#7-security登录安全)
8. [oidc（OIDC/SSO）](#8-oidcoidcssso)
9. [其他（jwt / client / masterKey）](#9-其他jwt--client--masterkey)
10. [环境差异要点](#10-环境差异要点)
11. [RP SDK 客户端配置（sdk/rp）](#11-rp-sdk-客户端配置sdkrp)
12. [内部装配配置（appassembly.Config）](#12-内部装配配置appassemblyconfig)

---

## 1. 配置总览

```yaml
server:
  name: auth            # 服务名（auth/platformadmin/tenantadmin/gateway）
  port: 8081
  env: dev              # dev / prod 等
  trustedProxies: []    # 可信反向代理 CIDR（仅 auth 生效；留空 = 不信任任何代理）

log:
  default: {...}        # 应用日志
  gorm: {...}           # GORM SQL 日志
  redis: {...}          # Redis 调用日志

trace:
  enable: true
  otlp:
    endpoint: "127.0.0.1:4317"

db:
  auto_migrate: true   # 启动时基于 GORM AutoMigrate 自动建表/增量同步（幂等，只增不删）
                       # 启动期不写任何数据；内置数据由安装页 POST /install/initialize 一次性引导
                       # 没有“启动时播种”开关，见 §5.1

db_configs:
  - dsn: "postgres://postgres:123456@127.0.0.1:5432/iam?sslmode=disable&TimeZone=Asia/Shanghai"
    service: iam
    max_open_conns: 100
    max_idle_conns: 10

redis_config:
  service: iam
  addr: 127.0.0.1:6379
  db: 0

security:
  login:
    maxFailures: 5
    windowSec: 300
    lockSec: 900
    ratePerMinute: 30   # 登录/改密接口按 IP 每分钟令牌数（仅 auth 生效）
    burst: 10           # 令牌桶突发容量（仅 auth 生效）

jwt:
  signKey: ""           # 已废弃（令牌统一为 OIDC RS256），仅保留结构兼容，可安全移除

oidc:
  issuer: "http://localhost:8081/oidc"
  # jwksURL 是 RP 侧取公钥的**显式端点**；留空时按 issuer 解析（标准 discovery 的
  # jwks_uri 优先，本仓 OP 即 {issuer}/keys）
  jwksURL: ""
  # audiences 是 per-app 的 aud 白名单；留空＝该域不校验 aud。
  # 当前只有目录域（/v1/rp/directory/*）消费它：gateway 配置里为目录域声明 ["rpapi"]；
  # platform / tenant 控制台组的 aud 在代码里固定为内置 client 常量，不读该键（详见 §8.3）
  audiences: []
  # 多签名密钥（配置后优先于下方 legacy 单 key 三元组）
  keys:
    - kid: "dev-oidc-key"                      # 留空则按公钥派生
      privateKeyPath: "config/oidc-dev-key.pem"
      privateKeyPEM: ""
      active: true                             # 恰好一个 active
  frontendLoginURL: "http://localhost:4000/login"
  # legacy 单 key（与上面的 keys 二选一，等价于 keys 只有一项且 active: true）
  # signingPrivateKeyPath: "config/oidc-dev-key.pem"
  # signingPrivateKeyPEM: ""
  # signingKeyID: "dev-oidc-key"
  encryptionKey: "oidc-dev-encryption-key-32bytes"
  encryptionKeyID: "dev-enc-key"
  allowInsecure: true
  authRequestTTL: 600
  authCodeTTL: 300
  spentCodeTTL: 86400
  sessionTTL: 86400
  cookieSecure: false
  cookieSameSite: lax
  enableSSOSessionValidation: false
  # MCP 用户委托授权（resource_delegated profile）总开关：默认 false。
  # 只对平台 issuer 生效，且只在承载 OP 的 auth / gateway 进程读取；D 专用实例不路由资源 profile。
  resourceProfileEnabled: false
  # 资源同意入口 /oauth/resource/consent 额外允许的跨源 Origin（完整 scheme://host）；
  # 留空 = 仅同源；oidc.frontendLoginURL 的 origin 会自动并入白名单（去重、小写）。
  resourceConsentAllowedOrigins: []
  # Host 解析常开（v3 去开关，无 enableHostBinding）。以下拓扑项决定 D 承载：
  # D 专用实例必填 pinnedTenant（缺 pin 拒绝启动）；公共 gateway 留空。
  dedicatedD: false        # 本进程是否 D 专用实例（true 时 pinnedTenant 必填）
  pinnedTenant: ""         # D 专用实例绑定的租户 id（也可 env IAM_PINNED_TENANT）
  hostBindingKillSwitch: false  # D 流量 kill-switch（只摘 D 流量 503，不跳 resolver）；见 §8.5
  # platformadmin 声明 /bc-logout/platform、tenantadmin 声明 /bc-logout/tenant；
  # auth / gateway 未声明（gateway 由 pkg/appassembly 按内置常量挂两条接收端）
  backChannelLogoutPath: "/bc-logout/platform"
  # 两个内置控制台的 OIDC 回调地址：① 首次引导创建内置 OAuth 客户端；② /config.json
  # 运行时据此判定该返回哪个控制台的 client_id（留空则用内置默认值 :4001/:4002，详见 §8.4）
  consoles:
    platformAdminWeb:
      redirectURIs: ["http://localhost:4001/auth/callback"]
      postLogoutRedirectURIs: ["http://localhost:4001/login"]
      # backChannelLogoutURI: ""   # 留空按 issuer 派生
    tenantAdminWeb:
      redirectURIs: ["http://localhost:4002/auth/callback"]
      postLogoutRedirectURIs: ["http://localhost:4002/login"]
```

### 1.1 环境变量

| 变量 | 说明 |
|---|---|
| `APP_CONFIG_PATH` | 指定 `config.yaml` 路径，优先级最高（见文首加载顺序） |
| `BOOTSTRAP_TOKEN` | **首次初始化引导的一次性令牌**（仅 auth / gateway 消费）：`POST /install/initialize` 必须携带匹配的请求头 `X-Bootstrap-Token`；两个来源都为空时该端点整体不可用——`GET /install/status` 回 `tokenRequired=false`，提交返回 HTTP 503（`107002`），这是 fail-closed。**优先级高于 `install.bootstrapToken`**，因此置空此变量会自动回落到配置文件；只在全新库引导期间需要，完成初始化后应从运行环境移除（引导流程见 `run-and-deploy.md` §2.4） |

> 以上两个变量属各应用（auth / platformadmin / tenantadmin / gateway）的 `config.yaml` 加载/引导链路。另有独立后台进程 `apps/domainctl`（域名自动化编排，**不读 `config.yaml`**），它直接读两个进程环境变量：`IAM_DSN`（必填，IAM 主库 DSN，如 `postgres://...`）与 `INTERVAL_SECONDS`（可选，轮询间隔秒数，默认 60），见 `apps/domainctl/main.go`。

### 1.2 install（首次初始化引导）

| 配置项 | 说明 | 默认 |
|---|---|---|
| `install.bootstrapToken` | 引导令牌的**配置文件来源**，即 `BOOTSTRAP_TOKEN` 的回落值。取值时两侧都做首尾空白归一（`export T=$(cat file)` 带尾随换行也能用）；空白视同"此来源未提供"，继续回落，因此 `BOOTSTRAP_TOKEN=" "` 不会把配置里的有效令牌遮成"未配置" | 空（即只能靠环境变量） |

典型写法（仅 auth / gateway 需要；本地开发可写死，生产**建议留空**只走环境变量）：

```yaml
install:
  bootstrapToken: "dev-bootstrap-token"
```

令牌等价于"创建平台管理员"的权限，因此**环境变量优先**：生产用环境变量或密钥管理覆盖，不必先改文件——而 `config.yaml` 在本仓库是入库的（含库口令与 dev 私钥），把长期有效的令牌留在里面等于把它连同代码一起分发。无论来自哪个来源，初始化完成后都应移除。

### 1.3 四个应用 `oidc` 段的实际声明差异

四个应用共用同一个 `OIDC` 结构体，但 `config.yaml` 里**实际声明的键**不同；未声明的键取 Go 零值，不会报错。以下按仓库内四份 `config.yaml` 逐一核对：

| 配置项 | auth | platformadmin | tenantadmin | gateway | 说明 |
|---|---|---|---|---|---|
| `issuer` | `http://localhost:8081/oidc` | `http://localhost:8081/oidc`（指向 auth 的 OP） | 同 platformadmin | `http://localhost:8100/oidc` | 每个进程都要能解析到同一个 OP issuer |
| `frontendLoginURL` | ✓ | ✓ | ✓ | ✓ | 登录门户地址 |
| `consoles` | ✓ | — | — | ✓ | 未声明的进程里 `/config.json` 的 `clientId` 恒回退 `platform_admin_web`（§8.4） |
| `signingKeyID` / `signingPrivateKeyPath` / `signingPrivateKeyPEM` | ✓（单 key） | ✓ | ✓ | ✓ | 四份都用 legacy 单 key 三元组；`oidc.keys` 列表均未使用 |
| `encryptionKey` / `encryptionKeyID` | ✓ | ✓ | ✓ | ✓ | 授权码加密密钥 |
| `allowInsecure` | ✓ | ✓ | ✓ | ✓ | dev 配置均为 `true` |
| `authRequestTTL` / `authCodeTTL` / `spentCodeTTL` / `sessionTTL` | ✓ | ✓ | ✓ | ✓ | 协议态 TTL |
| `cookieSecure` / `cookieSameSite` | ✓ | — | — | ✓ | 只有承载 OP 的进程（auth / gateway）写 SSO Cookie |
| `enableSSOSessionValidation` | — | ✓ `true` | ✓ `true` | ✓ `true` | 读取点是 `pkg/appassembly` 的 platform / tenant 路由组；auth 的 `/v1/auth/*` 在代码里恒做 SSO 会话活性校验，不读该开关 |
| `backChannelLogoutPath` | — | ✓ `/bc-logout/platform` | ✓ `/bc-logout/tenant` | — | gateway 聚合时由 `pkg/appassembly` 按内置常量挂两条接收端，不读该键 |
| `audiences` | — | — | — | ✓ `["rpapi"]` | 只有目录域（`/v1/rp/directory/*`）消费该白名单（§8.3） |
| `dedicatedD` / `pinnedTenant` / `hostBindingKillSwitch` | — | — | — | ✓ | **仅 gateway 组合根读取**；D 专用实例拓扑与 kill-switch 语义见 §8.5 |
| `resourceProfileEnabled` / `resourceConsentAllowedOrigins` | — | — | — | — | 四份 `config.yaml` 均未声明，取 Go 零值（`false` / 空 = 同源）。只有承载 OP 的平台实例（auth / gateway 的 auth 域）读取，见 §8.6；D 专用实例不路由资源 profile |
| `jwksURL` / `corsAllowOrigins` / `cookieDomain` / `enforceAppAccess` | — | — | — | — | 四份 `config.yaml` 均未声明，取代码默认（空 / 空=回显请求 Origin / 空=host-only Cookie / `false`） |

---

## 2. server（服务）

| 配置项 | 说明 | 默认 |
|---|---|---|
| `name` | 服务名，用于日志/追踪标识 | auth 等 |
| `port` | HTTP 监听端口（auth 8081 / platformadmin 8082 / tenantadmin 8083 / gateway 8100） | - |
| `env` | 环境标识：`dev`/`prod`。`dev` 启用 Swagger 文档、允许临时密钥、允许 insecure OIDC | 空 |
| `trustedProxies` | 可信反向代理 CIDR 列表（如 `["10.0.0.0/8"]`）。配置后 gin 仅从这些代理透传的 `X-Forwarded-For` 取客户端 IP；**未配置则不信任任何代理**，直接使用 `RemoteAddr`，防止伪造 `X-Forwarded-For` 绕过按 IP 的限流与登录锁定。**四个应用（auth / platformadmin / tenantadmin / gateway）的 `cmd/main.go` 均读取并调用 `engine.SetTrustedProxies`，各自生效** | 空 |

---

## 3. log（日志）

基于 `glog`（zap 内核）。每个命名日志（`default`/`gorm`/`redis`）独立配置：

| 配置项 | 说明 |
|---|---|
| `service` / `module` | 日志归属标识 |
| `level` | debug / info / warn / error |
| `logger_type` | zap |
| `writers` | 输出目标列表：`type: console`（控制台）/ `type: file`（文件）。`file` 支持 `dir`、`file_name`、`level`（覆盖全局级别）、`max_size`、`max_backups`、`max_age`、`compress`、`wf_only`（仅 warn/fatal/error 落盘） |
| `enable_otel_trace` | 是否输出 OpenTelemetry trace 关联字段 |
| `extra_keys` | 附加 context key（如 `requestID`） |

---

## 4. trace（链路追踪）

| 配置项 | 说明 |
|---|---|
| `enable` | 是否启用 |
| `service_version` | 服务版本标签 |
| `sampler` | `traceidratio`（按比例采样）等 |
| `trace_id_ratio` | 采样比例（1.0 = 全采样） |
| `otlp.endpoint` | OTLP gRPC Collector 地址（默认 `127.0.0.1:4317`） |
| `otlp.insecure` | 是否明文传输 |
| `otlp.timeout` | 上报超时 |

> 初始化失败自动降级为 disabled 模式，不影响服务启动。

---

## 5. db_configs（数据库）

| 配置项 | 说明 |
|---|---|
| `dsn` | 连接串（带 scheme 的 URI：`postgres://user:pass@host:port/db?sslmode=disable&TimeZone=Asia/Shanghai`；同段内 `url` 旧键已废弃，写 `url` 会导致 DSN 为空、启动报 `no registered dialector matches dsn`） |
| `service` | 库服务名（本系统 `iam`），应用通过 `dbclient.IamDB(ctx)` 访问 |
| `max_idle_conns` / `max_open_conns` | 连接池空闲 / 最大连接数 |
| `conn_max_lifetime` | 连接最大存活时长 |
| `max_sql_len` | SQL 日志截断长度 |
| `slow_threshold` | 慢 SQL 阈值（超过按慢查询记录） |

## 5.1 db（启动行为）

| 配置项 | 说明 |
|---|---|
| `auto_migrate` | 启动时基于 GORM AutoMigrate 自动创建/增量同步全部数据表（幂等）。**只新增缺失的表/列/索引，不删列、不改名**；但 GORM 会同步既有列的类型/默认值/非空约束。列 / 表下线一律删代码 + 删库重建（见 `system-design.md` §4.1） |

> **没有"启动时播种"开关**：配置结构体里不存在 `db.seed`（各应用 `config.yaml` 也没有 `seed` 键）。启动期只做 `auto_migrate`、**不写任何数据**；内置数据（平台租户、根部门、两个内置应用 `platform_admin`/`tenant_admin`、内置角色与菜单、租户应用开通、内置管理员、两个内置 OAuth 客户端、内置 app-less API 资源 `rpapi` / `iam_exchange`）由安装页 `POST /install/initialize` 在**单事务**内一次性写入，成功后端点永久自锁。因此不存在"打开开关补种子 / 关掉开关跳过种子"的配置，内置数据清单与首次引导流程见 `run-and-deploy.md` §2.4 与 `system-design.md` §4.5。

> 多租户预留：`tenant.db_user` 字段支持按租户路由数据库用户（当前未启用分库）。

---

## 6. redis_config（缓存）

| 配置项 | 说明 |
|---|---|
| `service` | `iam` |
| `addr` | `host:port` |
| `password` / `db` | 认证与库号 |
| `dial_timeout` / `read_timeout` / `write_timeout` | 连接超时 |

> **重要**：SSO 会话、授权状态、令牌元数据、SLO 队列都依赖 Redis。启用"登出即失效"（`enableSSOSessionValidation`）的业务应用必须与 auth **共享同一认证 Redis**。

---

## 7. security（登录安全）

| 配置项 | 说明 | 默认 |
|---|---|---|
| `login.maxFailures` | 窗口内最大失败次数 | 5 |
| `login.windowSec` | 失败计数窗口（秒） | 300 |
| `login.lockSec` | 锁定时间（秒） | 900 |
| `login.ratePerMinute` | 登录 / 改密接口按 IP 每分钟令牌数（**仅 auth 生效**） | 30 |
| `login.burst` | 令牌桶突发容量（**仅 auth 生效**） | 10 |

达到阈值后锁定，返回 `LoginLockedError`；成功登录清零计数。**IP 维度无条件锁定；person 维度只在触发锁定的来源 IP 上被拒绝**（避免攻击者用错误口令把他人账号锁死）。

`ratePerMinute` / `burst` 用 golib 令牌桶限流挂载在 `POST /oidc/login` 与 `POST /v1/auth/me/changePassword` 上；Redis 不可用时 **fail-open**（放行不报错）。

---

## 8. oidc（OIDC/SSO）

| 配置项 | 说明 | 默认 |
|---|---|---|
| `issuer` | OIDC issuer（派生全部端点）。生产必须为正式域名 | `http://localhost:{port}/oidc` |
| `frontendLoginURL` | 登录门户地址（跳转与 logged-out 落地） | `http://localhost:4000/login` |
| `signingKeyID` | 签名密钥 kid（**legacy 单 key**，等价于 `keys` 只有一项） | 留空时按公钥派生 |
| `signingPrivateKeyPath` | 签名私钥 PEM 文件路径（PKCS#1/PKCS#8，**legacy 单 key**） | - |
| `signingPrivateKeyPEM` | 签名私钥 PEM 内联（**legacy 单 key**，与 path 二选一，PEM 优先） | - |
| `keys` | **签名密钥列表（多 key）**：每项 `kid`（可省）/`privateKeyPath`/`privateKeyPEM`/`active`；配置后**优先于**上面三个单 key 字段 | 空（回退单 key 三元组） |
| `jwksURL` | RP 侧（含内置应用）获取 OP 公钥的**显式端点**（末段为 `keys`/`jwks` 或以 `.json` 结尾）；留空时按 `issuer` 解析：标准 discovery 的 `jwks_uri` → `{issuer}/keys` → `{issuer}/.well-known/jwks.json`（**本仓 OP 发布在 `{issuer}/keys`**）；gateway 单体部署下注入进程内 key set，完全无网络调用 | 空 |
| `audiences` | `aud` 白名单，**只有目录域（`/v1/rp/directory/*`）消费**：目录中间件用它构造 verifier 的 aud 集合并做 aud 收紧。platform / tenant 两个控制台路由组的 aud 在代码里固定为内置 client 常量（`platform_admin_web` / `tenant_admin_web`），不读该键；auth 的 `/v1/auth/*` 只校验 issuer、不校验 aud。留空＝目录域不校验 aud；gateway 为目录域声明 `["rpapi"]`（该值是内置 app-less API 资源 `rpapi` 的 audience） | 空 |
| `encryptionKey` | 授权码加密密钥（非 dev 必须显式配置，fail-closed） | - |
| `encryptionKeyID` | 加密密钥 kid | enc-key-1 |
| `allowInsecure` | 允许非 HTTPS（dev 才应开启） | false |
| `authRequestTTL` | 授权请求有效期（秒） | 600 |
| `authCodeTTL` | 授权码有效期（秒） | 300 |
| `spentCodeTTL` | 已消费授权码留存（秒） | 86400 |
| `sessionTTL` | SSO 会话 TTL（秒，同时是 Cookie Max-Age） | 86400 |
| `cookieSecure` | SSO Cookie `Secure` 标志，生产（HTTPS）必须 true | false |
| `cookieSameSite` | SSO Cookie SameSite：`lax`/`strict`/`none`（跨站 SSO 需 none + Secure） | lax |
| `cookieDomain` | SSO Cookie Domain（跨子域共享时设置） | 空 |
| `corsAllowOrigins` | `/oidc/*` 的 CORS 白名单（完整 origin 列表，带凭证）。留空 = 动态回显请求 Origin（带凭证），只适合内网/单租户；公网多租户应显式配。**三个自定义页面地址（`loginPageURL` / `noAppAccessPageURL` / `loggedOutPageURL`）跨源时，该 origin 必须显式列入，否则该页分流按未配置处理、回落默认页**（fail-closed） | 空 |
| `resourceProfileEnabled` | **MCP 用户委托授权（`resource_delegated` profile）总开关**。`false`：`/oidc/authorize` 上带 `resource` 的请求直接返回 404 JSON `invalid_request`（`resource authorization profile is disabled`，不回落旧 OIDC 签发）；`/oauth/resource/consent` 的 GET/POST 同样 404；资源 token 的换码/刷新/撤销/内省不路由资源 profile。旧 OIDC 行为不变；issuer 级元数据能力（RFC 9207、CIMD）不随本开关撤回。**仅承载 OP 的平台实例（auth / gateway）读取**，只对平台 issuer 生效；D 专用实例不构建 adapter、不挂 consent，自定义域 Host 请求不进入资源 profile（§8.5）。开启前置：Redis 可用 + `oidc.keys` 有 active 签名 key；缺失时启动期 fail-closed（panic）。详见 §8.6 | false |
| `resourceConsentAllowedOrigins` | 资源同意入口 `/oauth/resource/consent` **额外**允许的跨源 Origin 白名单（完整 `scheme://host`，如 `https://admin.example.com`）。同源始终允许；`oidc.frontendLoginURL` 的 origin 会自动并入（去重、统一小写），因为同意页由 login-web 托管；留空 = 仅同源 + login-web origin。该入口使用独立严格 CORS，**不继承** `/oidc/*` 的 `corsAllowOrigins` / 动态回显 | 空 |
| `enableSSOSessionValidation` | 是否开启请求粒度 SSO 会话活性校验（需共享 Redis）。读取点是 `pkg/appassembly` 的 platform / tenant 路由组 | false |
| `dedicatedD` / `pinnedTenant` / `hostBindingKillSwitch` | D 专用实例拓扑三件套（**仅 gateway 组合根读取**）：`dedicatedD=true` 标记 D 专用实例（此时 `pinnedTenant` 必填、缺则拒绝启动），`pinnedTenant` 绑定该实例承载的租户，`hostBindingKillSwitch=true` 只对 D 专用实例摘 D 流量返 503（不跳 resolver、不回退公共 gateway）。Host 解析本身**常开**（v3 去开关）。详见 §8.5 | `dedicatedD=false` / `pinnedTenant=""` / `hostBindingKillSwitch=false` |
| `enforceAppAccess` | 是否开启**应用准入门禁**（`iam_user_application`）：登录期（`CompleteLogin`/`SelectTenant`/静默登录）与令牌签发兜底（`personPrivateClaims`）按判定式 `application.Usable` 校验，失败 fail-closed（登录期报 `110016`；授权码流 `access_denied`、刷新流 `invalid_grant`；静默登录渲染无权限页）。**关闭时准入数据照常写入但读取点不生效**。按「铺数据 → 观察 → 开门禁」三步上线，回滚只需改回 `false`；长期保留属技术债，见 [run-and-deploy.md](run-and-deploy.md) §2.5 | false |
| `backChannelLogoutPath` | 本应用 back-channel logout 接收端基础路径（挂载在 `/oidc` 组下） | platformadmin 兜底 `/bc-logout/platform`、tenantadmin 兜底 `/bc-logout/tenant`；`pkg/oidckit` 通用兜底 `/oidc/bc-logout`；auth / gateway 未配置 |
| `consoles` | **两个内置控制台的入口与 OIDC 回调地址**（`platformAdminWeb`/`tenantAdminWeb`，各含 `initiateLoginURI`（浏览器入口，RFC 7591）/ `redirectURIs` / `postLogoutRedirectURIs` / `backChannelLogoutURI`）；三处消费：首次引导写内置 OAuth 客户端、`/config.json` 运行时判定返回哪个控制台的 `client_id`、`/config.json` 与 `/install/status` 下发控制台入口（留空＝内置默认值，见 §8.4） | 空（回落 `:4001`/`:4002` 本地默认） |

### 8.1 签名密钥（多 key、轮换与启动校验）

`oidc.keys` 是签名密钥列表；**配置了 `keys` 就忽略三个单 key 字段**。每项字段：

| 字段 | 说明 | 默认 |
|---|---|---|
| `kid` | 密钥标识（JWKS 的 `kid`）。留空时按公钥派生 `base64url(sha256(publicKey.N)[:16])`（RFC 7638 thumbprint 风格），避免"换 key 忘改 kid" | 派生 |
| `privateKeyPath` | RSA 私钥 PEM 文件路径（PKCS#1 / PKCS#8） | - |
| `privateKeyPEM` | 内联 RSA 私钥 PEM（与 `privateKeyPath` 二选一，**PEM 优先**） | - |
| `active` | 是否为当前签发用 key | false |

例行零中断轮换（追加 → 切 `active` → 等 ≥2×JWKS 缓存 TTL（默认 10 分钟，见 §11.1）→ 摘除旧 key）：

```yaml
oidc:
  issuer: "https://iam.example.com/oidc"
  keys:
    - kid: "2026-09"
      privateKeyPath: "config/oidc-2026-09.pem"
      active: true               # 新令牌用该 key 签发
    - kid: "2026-03"
      privateKeyPath: "config/oidc-2026-03.pem"
      active: false              # 过渡期继续发布，供存量令牌验签
```

紧急轮换（疑似私钥泄露）= 追加新 key + 切 `active` + **立即删除旧 key 条目**（旧令牌当场失效）。`/oidc/keys` 发布**全部**配置的公钥（含 `active: false` 的过渡 key），SDK 按 `kid` 取键，因此轮换不需要重启 RP。

**MCP 资源 access token 的签名密钥（`resource_delegated` profile）**：资源 profile 复用既有 issuer 的**同一套 key ring 与同一个 `/oidc/keys`**，当前实现直接复用既有 OIDC 的 **active 签名 key 与 `kid`** 签发（`ctr.Provider().SigningKey` → `oauthas.Config.SigningKey/SigningKeyID`）；**没有独立的资源 key 配置项/独立 `kid` 配置**，也不存在 `/oauth-as/jwks` 或第二套发布路径。旧 OIDC 的 `kid` 与验签行为不变。轮换时旧 `kid` 的保留窗口必须覆盖资源 access token 的 TTL（默认且上限 900s，见 §8.6）以及旧 OIDC 令牌的有效期；操作见 [signing-key-rotation-runbook.md](signing-key-rotation-runbook.md)。

**单 key 等价写法**：三个单 key 字段仍然可用，等价于"`keys` 只有一项且 `active: true`"（`signingKeyID` 给 kid，`signingPrivateKeyPath` / `signingPrivateKeyPEM` 二选一给私钥）：

```yaml
oidc:                                  # 与上面的 keys 列表等价
  signingKeyID: "dev-oidc-key"
  signingPrivateKeyPath: "config/oidc-dev-key.pem"
  signingPrivateKeyPEM: ""
```

**启动期校验（配置错误即拒绝启动，fail-closed）**：

| 规则 | 说明 |
|---|---|
| 恰好一个 active | `keys` 中 0 个或多个 `active: true` 都是配置错误（不猜测） |
| kid 唯一 | 列表内 kid（含派生值）重复即报错——否则验签方会按 kid 取到错误公钥 |
| 每项必须有私钥 | 每项须给 `privateKeyPath` 或 `privateKeyPEM`，两者皆空即报错 |
| 非 dev 必须配置 | 非 dev 环境未配置任何密钥时**拒绝启动**；dev 会自动生成临时密钥（显式配了 `privateKeyPath` 时写回该路径） |
| 非 dev 不自动生成 | 显式配了路径但文件缺失时，非 dev 同样拒绝启动（dev 才自动生成）——避免重启换 kid 使全部令牌失效、各 RP 公钥失同步 |
| 加密密钥 | `encryptionKey` 非 dev 必须显式配置（缺省测试密钥是公开常量）；`encryptionKeyID` 缺省 `enc-key-1` |

RP 侧取公钥的正路是 `oidckit.ResolveKeySource(injected, conf)` / `oidckit.NewKeySourceFromConfig(conf)`（装配在 `pkg/oidckit/keys.go`）：gateway 单体部署下由 auth 注入**进程内 key set**（`OIDCStorage.PublishedKeys()` → `rp.NewKeysFromSet`，零网络调用、跟随多 key 轮换）；独立部署则优先 `oidc.jwksURL`（显式端点，原样使用），其次 `issuer`（SDK 解析端点并**同步预取**：标准 discovery 的 `jwks_uri` → `{issuer}/keys` → `{issuer}/.well-known/jwks.json`；**本仓 OP（zitadel/oidc）发布在 `{issuer}/keys`**，它不提供 `{issuer}/.well-known/jwks.json`），最后回退到本地配置签名密钥导出的快照（会告警：OP 轮换后需重启才生效，生产应配 `jwksURL`）；三者皆无则启动失败（fail-closed）。客户端**必须**在 JWT 头带 `kid`，并拒绝 `jwk`/`jku`/`x5u` 头。（本地签名密钥快照只作无 JWKS 端点时的兜底。）

### 8.2 SSO Cookie 拓扑选择

```mermaid
flowchart TB
    DEPLOY{"部署拓扑"}
    DEPLOY -->|"同站（同域名不同端口）"| LAX["SameSite=Lax<br/>Secure=false（HTTP dev）"]
    DEPLOY -->|"同站 HTTPS"| LAX2["SameSite=Lax + Secure=true"]
    DEPLOY -->|"跨站（不同域名）"| NONE["SameSite=None + Secure=true<br/>（必须 HTTPS）"]
    DEPLOY -->|"跨子域"| DOMAIN["cookieDomain=.example.com<br/>+ Secure"]
```

**自定义页面地址（`application_client.login_page_url` / `no_app_access_page_url` / `logged_out_page_url`）的 CORS 约束**：页面 origin 与 issuer origin 不同时（跨源），该 origin 必须显式列入 `oidc.corsAllowOrigins`；未列入 → 该页回落默认（登录页回落统一登录页、无应用准入提示页回落 403 静态页、登出落地页回落 `/oidc/logged-out`）（fail-closed，不再依赖「白名单空 = 动态回显任意 Origin」）。同源无需 CORS。Cookie 仍受本节的 SameSite / CookieDomain 约束（跨站需 `none` + `secure`）。

### 8.3 aud 白名单与 JWKS 地址（以目录域为例）

`oidc.audiences` 是 **per-app** 的 `aud` 白名单：留空表示该域不校验 aud；一旦声明，被覆盖的域里 access token 的 `aud` 必须命中其中之一，否则按无效令牌拒绝。多 issuer 部署下它仍然是 per-app 白名单，不会变成「按 Host 动态集合」。各路由组的 aud 判定来源：

| 路由组 | aud 判定来源 |
|---|---|
| `/v1/rp/directory/*`（目录域） | `oidc.audiences`（gateway 声明 `["rpapi"]`）；留空则不做 aud 收紧 |
| `/v1/platform/*` | 代码固定为内置 client `platform_admin_web`；命中 Host binding 且 `iam_console_binding.audience` 非空时改用该值 |
| `/v1/tenant/*` | 代码固定为内置 client `tenant_admin_web`；命中 Host binding 且 binding 的 `audience` 非空时改用该值（D 租户 binding 的取值是 `tenant_console`） |
| `/v1/auth/*` | 只校验 issuer（OP 自身），不校验 aud |

`gateway` 聚合部署的 `oidc` 段即范例（与仓库内 `apps/gateway/config/config.yaml` 一致）：

```yaml
oidc:
  issuer: "http://localhost:8100/oidc"          # gateway 自己的 OP issuer
  audiences:
    - "rpapi"                                   # 只对目录域生效；该值是内置 app-less API 资源 rpapi 的 audience
  enableSSOSessionValidation: true
  dedicatedD: false              # D 专用实例标记（true 时 pinnedTenant 必填），见 §8.5
  pinnedTenant: ""              # D 专用实例绑定的租户 id
  hostBindingKillSwitch: false  # D 流量 kill-switch
  # 不需要配 jwksURL：目录域与 platform/tenant 组同进程，由 auth 注入进程内 key set
```

> 目录域（`/v1/rp/directory/*`）的 verifier 与 aud 收紧都只读 `oidc.audiences`；它不参与 Host binding 的 issuer/audience 覆盖，且 D Host 访问 `/v1/rp/*` 会被 Host 白名单直接 404（目录调用只从平台 Host 进入）。
> gateway 单体部署时由 auth 注入**进程内 key set**，不产生网络调用；`jwksURL` 不生效也不需要配置。
> **`audiences` 仍要配**：不配则 `/v1/rp/directory/*` 在 gateway 下会跳过 aud 收紧。

### 8.4 consoles（内置控制台入口与回调地址）

`oidc.consoles` 声明两个内置控制台（`platform_admin_web` / `tenant_admin_web`）的**浏览器入口**与 OIDC 回调地址，当前只有 `auth` 与 `gateway` 的 `config.yaml` 有这一节。它有三处消费：

1. **首次引导**：`POST /install/initialize` 把 `redirectURIs` / `postLogoutRedirectURIs` / `backChannelLogoutURI` 写进内置 OAuth 客户端的对应列；
2. **运行时 `/config.json`**：`resolveConsoleClientID` 用它判定当前请求该返回哪个控制台的 `client_id`（单进程聚合时 `/config.json` 只有一个端点，但两个控制台是两个 SPA、各有独立 `client_id`）；
3. **入口下发**：`/config.json` 的 `consoles` 字段与 `/install/status` 的 `consoles` 都返回 `initiateLoginURI`，供登录页（缺 `authRequestID` 时自动跳转）与初始化页（"稍后从哪登录"）使用。

> **入口不能由回调地址反推**（2026-12-02 线上事故）：早期实现取 `postLogoutRedirectURIs[0]` 当入口，
> 而它是 `<origin>/login`——单独打开缺 `authRequestID`，是死路。`initiateLoginURI` 必须是显式字段，
> 语义对齐 RFC 7591 的 `initiate_login_uri`（"供第三方发起登录的 https URI"）。

```yaml
oidc:
  consoles:
    platformAdminWeb:
      initiateLoginURI: "http://localhost:4001"     # 浏览器入口（打开即发起授权）
      redirectURIs: ["http://localhost:4001/auth/callback"]
      postLogoutRedirectURIs: ["http://localhost:4001/login"]
      backChannelLogoutURI: ""     # 留空按 issuer + model.SeedBackChannelLogoutPath* 派生
    tenantAdminWeb:
      initiateLoginURI: "http://localhost:4002"
      redirectURIs: ["http://localhost:4002/auth/callback"]
      postLogoutRedirectURIs: ["http://localhost:4002/login"]
```

- **`initiateLoginURI` 是浏览器入口**，不是回调：形如 `https://iam-platform.example.com`（可含子路径），
  打开后由控制台 SPA 自动 `signinRedirect` 进入 `/oidc/authorize`。省略时按 `redirectURIs[0]` 的 origin
  兜底（仅兼容存量配置），再不行用 `postLogoutRedirectURIs[0]`，**新部署应显式配置**；
- **启动期 fail-closed 校验**（`pkg/config.Config.ValidateConsoles`，`appassembly.New` 调用）：
  `redirectURIs` 非空；每条回调与入口都必须是 https（dev 允许 http）；每条回调必须与入口**同源**；
  至少一条回调以 `/auth/callback` 结尾（该 path 由 `/config.json` 的 `callbackPath` 固定下发）。
  任一不满足直接拒绝启动——配错的表现是"控制台登不进"，越早失败越好；
- **地址一律写完整 URL**，不做 origin 派生——配置写什么就写什么；
- **留空回落内置默认值**（本地开发端口 4001/4002 的那组），与内置缺省值一致，因此本地开发无需配置；
- 三个字段的判定分三种：字段缺失（`nil`）→ 回落默认；显式配置（含空数组）→ 原样保留；元素为空串 → 回落默认（避免写入无效回调地址）；
- **`redirectURIs` 不回写已落库的客户端**：`POST /install/initialize` 只在创建内置客户端时写入一次，之后改配置**不会回写**（这些列归运维，可在 OAuth 客户端页面改）。若部署形态变化（换域名/端口），要么在引导前配好，要么引导后在控制台改；
- **`/config.json` 的 clientId 判定链**（每次请求实时读取，改配置立即生效）：
  1. 取请求来源 origin：`Origin` 优先，缺省用 `Referer`，解析出 `scheme://host`（非法 URL / 缺 scheme-host 视为无来源）；
  2. 先与 `tenantAdminWeb.redirectURIs` 比对，命中 → 返回 `tenant_admin_web`；
  3. 再与 `platformAdminWeb.redirectURIs` 比对，命中 → 返回 `platform_admin_web`；
  4. 只比 `scheme://host`，**忽略 path**（页面路径与回调路径不同也能命中）；两个控制台**同 host** 时租户优先（先比对租户）；
  5. 都不命中 / 无来源 / 配置为空 / 进程未声明该节 → 回退 `platform_admin_web`（例如分体部署的 platformadmin / tenantadmin 进程，其 `config.yaml` 没有 `consoles` 节，`/config.json` 恒返回平台 client）。判定矩阵的回归用例见 `pkg/appassembly/config_endpoint_resolve_test.go`；
- **分体部署要显式配 `backChannelLogoutURI`**：auth 与 platformadmin/tenantadmin 不同主机时，单靠 `issuer` 派生不出正确的接收端地址。

### 8.5 Host 解析（常开）与 D 专用实例拓扑（v3 去开关）

> **术语**：「D 租户」= `isolation_mode=dedicated` 的专属租户（自有 primary 域名 + 独立 issuer）；**「D 专用实例」**= 用 `dedicatedD=true` + `pinnedTenant=<某 D 租户 id>` 钉死、**只承载该租户域名/issuer 流量**的 gateway 专用进程（本章其余「D 专用实例」均指后者）。
>
> v3 已删除 `oidc.enableHostBinding`。Host 解析中间件在 gateway 组合根**恒挂载**；拓扑由
> `appassembly.Config.PinnedTenant` / `DedicatedD` 与 `oidc.hostBindingKillSwitch` 决定。

| 项 | 内容 |
|---|---|
| 常开 | Host 解析中间件在 gateway 组合根 `apps/gateway/app/app.go` **恒挂载**（`application.MountHostResolver(engine)`，须在 `application.Mount` 之前）。auth/platformadmin/tenantadmin 独立进程不挂 D 解析（各自单 issuer 子集） |
| 归一化 | Host 经 `pkg/core/tenantdomain.NormalizeHost` 单入口（小写、去端口、去末尾点、punycode）归一化。**binding 查找先按「保留端口」的 hostWithPort（小写/去尾点，不去端口）精确匹配**（dev 同 hostname 多端口 localhost:8100/4001/4002），未命中再回退 NormalizeHost 的去端口值（生产域名无端口，两者一致） |
| 解析顺序 | ① 查 `iam_console_binding`（跨租户、未删除）取 **status=enable** 的行 → issuer/client_id/audience 取该行；② 未命中再查 `iam_domain`：`alias + active` 浏览器入口 GET/HEAD → 302 到 `https://<target.domain><原 path+query>`（target 须同租户/active/primary/有可用 binding；协议路径不跨 Host；其它方法 405）；`primary + active` 但无 enable binding → 404；其它状态 → 404；③ 完全未知 Host → 404，**不回退中央 issuer** |
| 拓扑·公共 gateway（`PinnedTenant` 空） | 只接受 platform/central Host；收到 D 类型 Host（kind=tenant 或 D 域行）→ **显式 404** |
| 拓扑·D 专用实例（`PinnedTenant` 非空 + `DedicatedD=true`） | 只接受**本租户** primary / 登录 alias / 旧 issuer 只读 Host / B6 受限探测，其它（platform/central、他租户 D、未知）→ 404；D Host 走**显式允许清单、默认拒绝**（仅 `/v1/auth/*`、`/oidc/*`、`/v1/tenant/*`、`/config.json`、健康端点） |
| 缺 pin 拒绝启动 | `DedicatedD=true` 但 `PinnedTenant` 为空 → `appassembly.New` 直接报错，进程不启动 |
| kill-switch | `oidc.hostBindingKillSwitch`（env `OIDC_HOST_BINDING_KILL_SWITCH`）默认 `false`=常开。置 `true` 时**只对 D 专用实例摘 D 流量返 503**，不关闭 resolver、不回退公共 gateway、不跳过 Host/pin/路径/issuer 检查；旧 issuer 只读验签流量不受影响 |
| `PinnedTenant` 来源 | `oidc.pinnedTenant` 或 env `IAM_PINNED_TENANT`（env 优先） |
| `DedicatedD` 来源 | `oidc.dedicatedD` 或 env `IAM_DEDICATED_D`（env 优先） |
| 影响面 | ① `/config.json`：issuer/clientId 被 binding 覆盖；② `/oidc/*` 协议栈：OP 的 `IssuerFromRequest` 优先取 `pkg/oidcctx`，`iss`、client 查询、授权码命名空间、SSO 会话与 refresh token issuer 均按请求 Host 生效（back-channel logout 的 `logout_token.iss` 仍用静态 issuer）；③ 鉴权：platform/tenant 路由组期望 issuer 取 binding issuer，aud 取 binding `audience`；④ 目录域不受影响 |
| `/config.json` 的 issuer | 优先级：`oidc.issuer` → `appassembly.Config.Issuer` → 按请求派生 `{scheme}://{Host}{basePath}/oidc`（保留端口）→ 命中 binding 时被 binding 的 issuer 覆盖 |
| 登录跳转的 issuer | 登录流须**整条待在请求 Host 的 issuer 上**：`LoginURL` 用 client 行自身 issuer、`BuildAuthCallbackURL` 用 oidcctx 请求 issuer 拼 `continueURL`；否则 D 域 authorize/callback 落到中央域（回归见 `login_url_issuer_test.go`、`TestBuildAuthCallbackURLUsesRequestIssuer`） |
| 登录页地址 | **中央（静态）issuer**（请求 issuer == `oidc.issuer`）→ 用 `oidc.frontendLoginURL`（login-web 独立部署，本地 dev 在 :4000）；**D 租户动态 issuer** → 派生 `{issuerOrigin}/login`（同域托管）；无 issuer 上下文 → 回落 `oidc.frontendLoginURL`（回归见 `TestLoginPageURLFollowsRequestIssuer`） |
| 平台前端域 binding | `iam-platform`/`iam-tenant` 是平台 issuer 的合法入口 Host，`pkg/seed.seedPlatformConsoleBinding` 首次初始化时为三类 Host 各播一条 `kind=platform` binding；存量库不重跑种子，需手工补 binding |
| 首次上线 | 空库启动即常开，`BootstrapGuard` 放行精确列举的安装入口（`GET /install/status`、`POST /install/initialize`）与 `/oidc` 健康/发现；完成初始化后 platform binding 就绪。**闸门顺序见 run-and-deploy §5.1**（C3 回填/冻结与存量对账先于任何新 D 发布） |
| 回滚 | 无全局开关回退；受影响 D 专用实例置 `hostBindingKillSwitch=true` 只摘 D 流量（503），resolver 与路径/issuer 隔离仍在 |
| 失败表现 | 未知/越界 Host → 404（含 `/config.json`、`/oidc/healthz`、`/install/status`）；DB 不可达等无法确认权威配置 → **503**，不回落中央。探针须带对应 D 专用实例的 Host（pin 实例须带 pin 租户 Host） |
| 端口与 binding | dev 的 console_binding.host 带端口（seed 写 `url(oidc.issuer).Host` / redirect_uri 的 Host：localhost:8100、localhost:4001、localhost:4002）。resolveHost 先按 `hostWithPort` 精确匹配（命中对应端口那条 binding），未命中再回退去端口归一化 host。修复前（#146 后）归一化去端口 → 三条全塌成 localhost → 404（/install/status 也 404），需手改 binding host；现无需手工 |

### 8.6 MCP 用户委托授权（`resource_delegated` profile）

单 issuer（平台 `oidc.issuer`）下同时承载既有 OIDC 与 MCP 用户委托授权：两者共用同一 issuer、同一个 `/oidc/keys` 与同一套 `oidc.keys` key ring。旧 OIDC / 服务账号令牌没有 `token_profile` claim（legacy）；MCP 资源 access token 显式 `token_profile=resource_delegated`、JWT header `typ=at+jwt`、`aud` 恰为唯一资源 URI，并带非空 `tenant_id` / `user_id`（租户成员）/ 自然人 subject / `scope`。

**路由与元数据（仅平台 issuer）**

| 项 | 行为 |
|---|---|
| 元数据 | 平台 issuer 的 `GET /oidc/.well-known/openid-configuration` 与 `GET /.well-known/oauth-authorization-server/oidc` 返回**同一份快照**（`apps/auth/core/oauthissuer`）；RFC 8414 路径按 `/.well-known/oauth-authorization-server` + issuer.path 推导，位于域名根，不在 `/oidc` 下。自定义域 Host 回落既有 discovery；D 专用实例不构建平台快照、不注册 RFC 8414 |
| 能力声明（非配置） | `authorization_response_iss_parameter_supported: true` 由 `apps/auth/service/svcoidc/provider.go` 的 `AuthorizationResponseIssParameterSupported` 固定开启（RFC 9207，成功/错误授权响应均带 `iss`）；平台快照固定补 `client_id_metadata_document_supported: true`（CIMD）。二者都不随 `resourceProfileEnabled` 撤回，也不提供 YAML 开关 |
| 协议端点 | `/oidc/authorize`（带 `resource` 时整体交给资源 profile，不回落旧 OIDC）、`/oidc/oauth/token`（`authorization_code` / `refresh_token` 按凭证 profile 路由；`client_credentials` 仍固定走既有服务账号处理器）、`/oidc/revoke`、`/oidc/oauth/introspect` |
| 资源同意入口 | `GET/POST/OPTIONS /oauth/resource/consent`：独立路由与严格 CORS（`ConsentCORS` + `ConsentSecurityHeaders`），不继承 `/oidc/*` 的宽 CORS。**不写入发现元数据**。浏览器同意页在 login-web：`oidc.frontendLoginURL` 去尾斜杠 + `/consent`（如 `/login/consent`）；该页从 query 读 `consent_token` 后同源调用 `/oauth/resource/consent` JSON API。`frontendLoginURL` 为空时 `ConsentURL` 回落 `{issuer 去 /oidc}/oauth/resource/consent`（仅非浏览器/测试） |
| 不存在的路径 | **没有** `/oauth-as`、`/oauth-as/*`、`/oauth-as/jwks` 或第二套 discovery；不新增签名 key 发布路径 |

**开关与边界**

- `oidc.resourceProfileEnabled`（默认 `false`）：关闭时上述带 `resource` 的 authorize 与同意入口直接 404（JSON `invalid_request`，description `resource authorization profile is disabled`），不回落旧 OIDC；旧 OIDC 行为不变。开启需 Redis 可用 + `oidc.keys` 有 active 签名 key；缺失时启动期 fail-closed（panic）。仅 `auth` / `gateway`（承载 OP）读取；D 专用实例（`dedicatedD=true` 或 `pinnedTenant` 非空）不构建资源 adapter、不挂 consent、不路由资源 profile。
- 资源 profile 协议参数（代码默认，未暴露为 YAML）：access token TTL 默认且上限 **900s**；refresh token 30 天；授权码 10 分钟；一次性 `consentToken` 5 分钟；待同意授权事务 10 分钟。授权码/刷新前实时校验成员、订阅、应用准入、资源启用/验证状态与可授 scope，失败即拒。
- `oauth.quota`（gsetting 运行时配置组，读取接口 `GET /v1/platform/oauth-quota`，默认值见 `apps/platformadmin/service/svcoauthas/common.go`）：`maxResourcesPerTenant=200`、`maxScopesPerResource=32` 在租户创建资源 / scope 时强制；`cimdFetchRatePerMinute=50`、`cimdMaxDocumentBytes=5120`、`cimdFetchTimeoutSeconds=5` 由配额接口与平台台「配额」页展示，但当前 `oauthclient.Resolver` 使用下方代码常量、**未接入这些 CIMD 配额值**（实际无按 host 的 CIMD 抓取限流实现）。

**CIMD（URL `client_id`）当前代码常量与限制**（`apps/auth/core/oauthclient/cimd.go`，未暴露为 YAML）：

| 常量 / 限制 | 值 |
|---|---|
| 文档缓存 TTL / 抓取总超时 / 响应体上限 | 5 分钟 / 5 秒 / 5 KiB（5120 字节，解压后；`DefaultCacheTTL` / `DefaultFetchTimeout` / `DefaultMaxBodyBytes`） |
| `client_id` 最大长度 / `client_name` 上限 | 512 字节 / 256 字符（超长截断） |
| `redirect_uris` 数量 / 单条长度上限 | 1–20 条 / 2048 字节 |
| 形态约束 | `client_id` 必须是 HTTPS URL（非根 path、无 userinfo/fragment/点段、不做隐式归一化且与文档内 `client_id` 字节一致）；`token_endpoint_auth_method=none`；`grant_types` 只允许 `authorization_code` / `refresh_token` 且必须含 `authorization_code`（缺省 auth code）；`response_types` 只允许 `code`（缺省 code）；`application_type` 只允许 `web` / `native`（缺省 `web`）；redirect 仅接受 HTTPS 公网或 IP literal loopback（`127.0.0.1` / `[::1]` 的 `http`），不接受 `localhost`、通配符、userinfo、fragment |
| 信任域与抓取 | 来源 host 必须命中 `iam_oauth_trust_domain` 中 `purpose=cimd` 且 `status=enable` 的域（精确匹配，或 `*.example.com` 仅匹配子域、不匹配 apex）；抓取使用 special-use 地址防护 HTTP client（拒绝 loopback/私有/link-local/保留地址、禁 3xx），失败不回落过期缓存；缓存表 `iam_oauth_cimd_client` |
| 旧 OIDC 的 CIMD 准入 | 旧 OIDC 解析 URL `client_id` 后还必须存在启用的 `iam_oauth_cimd_policy` 绑定（`client_id` → `application_client_id`，默认无行即拒）；该绑定**不适用于** `resource_delegated` profile |

---

## 9. 其他（jwt / client / masterKey）

| 配置项 | 说明 |
|---|---|
| `jwt.signKey` | 预留的 JWT 密钥（当前令牌体系以 OIDC RS256 为主，此项保留兼容） |
| `client.httpbingo` | 示例 HTTP 客户端配置（`host` / `retry` / `timeout`，对应 golib `ghttp.Client`；**无 `module` 字段**——YAML 为非严格解析，写了会被静默忽略；当前代码未消费） |
| `es_configs` | Elasticsearch 配置位（`[]dbes.ESConfig`）；应用侧未配置、未消费，仅 `pkg/testsetup` 构造测试配置时读取 |
| `masterKey` | 预留主密钥（加密敏感配置用） |

### 9.1 notify（临时凭据投递通道）

> **配置来源**：notify 位于「运行时配置中心」——由平台管理台「系统设置」页面维护，落库 `core_setting`（分组 `notify`），**保存即生效、无需重启**。下方 `notify.*` 现为 **yaml 首启播种的初始值**：数据库分组为空时由安装接口在引导事务内写入一次，之后**运行时只读数据库、不再读 yaml**（见 §9.3）。

一次性临时口令（建租户 / 建成员 / 重置密码）可通过邮件 / 短信直接投递给账号本人，管理员不再经手明文（见 [system-design.md §5.8](system-design.md) 与 `pkg/notify`）。三层开关：

| 配置项 | 默认 | 说明 |
|---|---|---|
| `notify.enabled` | `false` | **总闸**。`false` = 保持现状（响应回显一次明文、零外部调用）。出厂默认关闭仅用于首启灰度验证（通道可达性 / 模板审批未验证前不误投）；验证通道可用后应置 `true` 成为**目标默认**。 |
| `notify.requireDelivery` | `true` | **失败语义**（仅总闸开时有效）。`true` = 投递失败返回 `NotifyDeliverError`（账号已建、需「重置密码」重试）；`false` = 回退为响应回显明文、`delivered=false`（仅通道故障时的降级）。 |
| `notify.mail.enabled` | `false` | 邮件渠道开关（总闸开时生效）。 |
| `notify.mail.host` / `port` / `from` | — | SMTP 服务器与发件人（`From` 形如 `IAM <no-reply@example.com>`）。 |
| `notify.mail.username` / `password` | — | SMTP 认证。**`password` 生产用环境变量 `NOTIFY_MAIL_PASSWORD`**，配置仅作回落。 |
| `notify.mail.tls` | `true` | 是否用 SMTPS/STARTTLS。 |
| `notify.sms.enabled` | `false` | 短信渠道开关。 |
| `notify.sms.provider` | `""` | 供应商标识（当前实现 `tencent`；空=不启用）。适配器可插拔，见 `pkg/notify/sms.go` 的 `smsFactories`，新增供应商只需实现 `Sender` 并注册工厂。 |
| `notify.sms.accessKeyID` / `accessKeySecret` | — | 供应商凭证（腾讯云 SecretID / SecretKey）。**`accessKeySecret` 生产用环境变量 `NOTIFY_SMS_ACCESS_KEY_SECRET`**。 |
| `notify.sms.signName` / `sdkAppId` / `templateCode` / `region` | — | 短信签名 / 应用 SDKAppID（官方 SDK 必填，形如 `1400000000`）/ 模板 ID / 地域（腾讯云默认 `ap-guangzhou`）。 |

> 发送实现：邮件渠道经 golib `gnotify/email`（底层 `wneessen/go-mail`），短信渠道经 golib `gnotify/sms/tencent`（腾讯云官方 Go SDK）。`pkg/notify` 只保留业务编排（渠道选择 / `requireDelivery` 回退 / `delivered` 与审计），发送细节由 gnotify 承载。

**渠道选择规则**：优先 `person.primary_email`（走邮件），其次 `person.primary_phone`（走短信）；两者皆空或对应渠道未开 → 不可投递，按 `requireDelivery` 分支处理。收件地址只取自然人自带联系方式，绝不从请求参数取（防乱投 / SSRF）。

**配置校验**：`notify.enabled=true` 但 `mail`/`sms` 全关 → 配置错误：`prod` 拒绝启动、`dev` 降级为关闭态并告警（避免「以为开了但什么都没发」的静默漏配）。

## 9.2 环境变化与临时口令交付

`notify.enabled=true` 后，业务响应中的 `initialPassword` / `adminInitialPassword` 在投递成功时为空，响应中带 `delivered` 布尔表达投递结果；前端据此展示「已发送至账号邮箱/短信」或「自动发送失败，请线下转交」。回滚只需把 `notify.enabled` 置回 `false`（无需改代码）。

---

## 9.3 运行时配置中心（系统设置页面）

「系统设置」页面（平台管理台 `/v1/platform/settings`）统一维护**运行时可按参数**，落库 golib `gsetting` 单表 `core_setting`，**保存即生效、无需重启**（限流为下一请求内）。

**分组与字段**：

| 分组 | 字段 | 说明 |
|---|---|---|
| `notify` | `enabled/requireDelivery/mail.*/sms.*` | 见 §9.1；`mail.password`、`sms.accessKeySecret` 加密落库、页面掩码 |
| `security.login` | `maxFailures/windowSec/lockSec/ratePerMinute/burst` | 登录失败锁定阈值 + 登录限流参数；默认 5/300/900/30/10 |

**存储与加密**：
- 复用 golib `gsetting`（AES-256-GCM）。加密密钥来自环境变量 **`GOLIB_AES_KEY`**（生产**必须显式配置**，禁止用 golib 内置默认 key，否则密文等同明文）。
- 敏感项以 `encryption_mode=encrypted` 落库，页面读取返回掩码 `******`，提交掩码表示「不修改」。

**配置来源与优先级**：`环境变量（NOTIFY_MAIL_PASSWORD / NOTIFY_SMS_ACCESS_KEY_SECRET）> 数据库(gsetting) > yaml 首启播种值`。yaml 仅作「首启初始值」；首次安装时由引导事务写入空分组，之后运行时只读数据库。

**准入判据**（哪些配置适合上页面）：运行时可读、改完即生效、不涉及连接重建、非密钥。连接/启动期配置（`db`/`redis_config`/`es_configs`/`server`/`log`/`trace`）与密钥（`masterKey`/`oidc` 签名密钥/`bootstrapToken`/`GOLIB_AES_KEY`）**留在配置文件/密钥管理**，不上页面。

**扩展方式**：扩展一类运行时配置 → 在对应 `pkg/<域>` 提供 `LoadXxxConfig/SaveXxxConfig` + 在 `svcsetting.AllowedGroups` 登记分组名 + 前端加一个分组表单。通用层（存储/加密/路由/掩码）零改动。

---

## 10. 环境差异要点

| 项 | dev | prod |
|---|---|---|
| OIDC issuer | `http://localhost:8081/oidc` | 正式域名（HTTPS） |
| 签名/加密密钥 | 签名密钥可自动生成（或显式配 `oidc.keys` 多 key）；加密密钥用固定测试常量（仅供 dev） | **必须显式配置**（否则启动失败） |
| `allowInsecure` | 可 true | false |
| `cookieSecure` | false | **true** |
| `cookieSameSite` | lax | 同站 lax / 跨站 none |
| `oidc.audiences` | 可留空（目录域不校验 aud） | 建议为目录域声明白名单（`["rpapi"]`） |
| MCP 资源委托授权 | 按需在完成资源/scope/订阅/客户端 opt-in/域名验证后打开 `oidc.resourceProfileEnabled`（默认 `false`） | 默认 `false`；启用前确认前置数据与 `resourceConsentAllowedOrigins`（同意页跨源时） |
| Host 解析（常开） | 本地默认公共 gateway（无 pin）：Host 解析常开但只承载 platform/central Host；要验证 D Host 需另起 D 专用实例（`dedicatedD=true`+`pinnedTenant`，§8.5） | 公共 gateway 恒常开；D 承载按需起 D 专用实例并设 pin |
| Swagger 文档 | 开启（`/auth/redocs` 等） | 关闭 |
| Gin 模式 | debug | release（`env: prod`） |
| 引导令牌（`BOOTSTRAP_TOKEN` 环境变量 / `install.bootstrapToken`） | 引导全新库时设置（随机长串即可，也可直接用 dev 配置里的 `dev-bootstrap-token`，无需 export） | **仅首次初始化期间设置**，完成引导后立即移除；两个来源都为空时 `/install/initialize` 不可用（`107002`）。生产建议**只**用环境变量/Secret，配置文件留空 |
| `oidc.consoles` | 可留空（回落 :4001/:4002 默认） | 配成正式控制台域名（只在引导时写入内置客户端，之后改配置不回写） |

---

## 11. RP SDK 客户端配置（`sdk/rp`）

外部应用（RP）经独立 module `sdk` 接入（安装与用法见 [sdk/README.md](../../sdk/README.md)，依赖白名单由 `make sdk-check-deps` 强制；契约在 `contract` 独立 module）。以下旋钮是**程序化参数**（Go option / `Config` 字段），**不在 `config.yaml`**；本仓内置应用把同一批能力经 `pkg/middleware` 暴露给 `oidc.*` 配置（§8）。

### 11.1 验签（`rp.NewKeys` / `rp.NewVerifier` / `rp.NewResourceVerifier*`）

| 旋钮 | 说明 | 默认 |
|---|---|---|
| `WithJWKSTTL` | JWKS 内存缓存的后台刷新周期 | 10 分钟 |
| `WithMinRefreshInterval` | 未知 `kid` 触发的即时刷新限速窗口 | 1 次/分钟 |
| `WithMaxKeyAge` | 拉取失败时保留旧 key 的最长容忍时长；超过即视为密钥源不可用（fail-closed） | 24 小时 |
| `WithJWKSFallback(path)` | 落盘 JWKS 兜底文件：远端不可用时读取，成功刷新后写回（0600） | 关闭 |
| `WithHTTPClient` | 注入自定义 HTTP 客户端（JWKS 拉取单次超时默认 3s） | 默认客户端 |
| `WithLogger` | 最小日志接口（`Debugf`/`Warnf`），未注入时静默 | 静默 |
| `WithIssuer` | 期望的 OP issuer，设置后 `iss` 必须精确匹配 | 不校验 |
| `WithAudiences` | 认可的 `aud` 集合，设置后必须命中其一 | 不校验 |
| `WithLeeway` | 时钟容差（`exp`/`nbf`） | 30s |
| `WithAlgorithms` | 允许的签名算法白名单 | RS256 |
| `WithKeySource` | 注入密钥来源（`NewVerifier` 必填，缺失即全部拒绝） | 必填 |
| `WithTokenProfile(profile)` | 设置**显式期望的 token profile**（单值，覆盖默认）。默认（不传）只接受 legacy：无 `token_profile` 或显式 `legacy` 的旧 access token；看到 `resource_delegated` → `contract.ErrTokenProfileMismatch`，未知/显式空 `token_profile` → `contract.ErrUnknownTokenProfile`。传 `contract.TokenProfileResourceDelegated` 时只接受新资源令牌，额外强制 header `typ=at+jwt`、恰一个 `aud`、自然人 `sub=person:<id>`、非空 `tenant_id`/`user_id`/`scope`，且必须已配 `WithIssuer` + `WithAudiences`（否则 `ErrVerifierConfig` fail-closed） | legacy |
| `WithTokenProfiles(profiles...)` | 显式设置可接受的 profile 集合（如同时接受 `legacy` 与 `resource_delegated` 必须显式列出）；空集合或包含未知值 → `rp.ErrVerifierConfig`，不放行任何令牌 | 未调用时仅 legacy |
| `NewResourceVerifierFromJWKS(ctx, jwksURL, issuer, resource, opts...)` | MCP 资源服务器便捷入口：内部 `rp.NewKeys` 同步预取 JWKS → `rp.NewResourceVerifier` → 返回 `(*ResourceVerifier, *Keys, error)`；必需 `issuer`（精确 `iss`）与 `resource`（唯一 `aud`），空值/空 URL 在发起网络请求前以 `ErrVerifierConfig` 失败；`NewKeys` 预取失败 fail-fast；返回的 `*Keys` 需 `Close()`。`opts` 为 `ResourceVerifierOption` 透传 | — |
| `NewResourceVerifier(ks, issuer, resource, opts...)` | 显式 MCP 资源入口（`*ResourceVerifier`，实现 `contract.Verifier`）：**只接受** `token_profile=resource_delegated`，拒绝 legacy/旧服务账号 token、未知 profile、错误 `typ`、非唯一/错误 `aud`、缺 `tenant_id`/`user_id`/自然人 subject/`scope`；可选 `WithResourceRequiredScopes(...)`（缺 scope → `contract.ErrMissingScope`，调用方按 403 `insufficient_scope`）、`WithResourceLeeway(d)`、`WithResourceAlgorithms(...)` | — |

`rp.NewKeys` **启动即同步预取一次**；失败时若配置了 `WithJWKSFallback` 且文件有效则用它，否则返回错误（fail-fast，避免"服务起来了但全部 401"）。注意 `WithJWKSFallback` 缓存的是**公钥**，与目录客户端的 `StaleOnError`（缓存目录数据）不是一回事。

**令牌 profile 策略（单 issuer）**：旧 OIDC / 服务账号 access token 为 legacy（无 `token_profile`）；MCP 用户委托 access token 为 `resource_delegated`（`typ=at+jwt`、`token_profile=resource_delegated`、`aud` 唯一为资源 URI，且带 `tenant_id` / `user_id`（租户成员）/ `person:` sub / `scope`）。**`NewVerifier` / `NewVerifierFromJWKS` 默认 legacy，不会接受新资源令牌**；旧调用无需修改。MCP 资源服务器用 `NewResourceVerifierFromJWKS` 或 `NewResourceVerifier`，只接受 `resource_delegated`；要同时接受两种 profile 必须显式 `WithTokenProfiles(legacy, resource_delegated)`。显式空/未知 `token_profile` 在两种策略下都按 `ErrUnknownTokenProfile` fail-closed（不回退 legacy）。

```go
resourceVerifier, keys, err := rp.NewResourceVerifierFromJWKS(ctx,
    "https://iam.example.com/oidc/keys",     // 也接受 issuer（走 discovery）
    "https://iam.example.com/oidc",          // 平台 issuer
    "https://mcp.example.com/orders",        // 本资源唯一 aud
    rp.WithResourceRequiredScopes("orders:read"),
)
if err != nil { /* 启动失败：配置/预取失败 */ }
defer keys.Close()
identity, err := resourceVerifier.Verify(ctx, rawToken) // ErrMissingScope→403；其余→401
```

**已知未覆盖**：旧 ID Token 与旧 access token 都是无 `token_profile` 的 `typ=JWT` 令牌，默认 legacy 策略无法区分；`sdk/rp` 只处理 access token，ID Token 应由 OIDC RP 的 ID Token 入口验证。旧资源侧必须配置精确 `aud`，不得把 ID Token 送入 access-token 验签入口（彻底区分需另立旧令牌 `token_use` 迁移，本期不改变旧令牌格式）。

### 11.2 只读目录客户端（`sdk/rp/directory.Config`）

对应 `/v1/rp/directory/*`（见 `api-reference.md` §8）：

| 字段 | 说明 | 默认 |
|---|---|---|
| `BaseURL` | 目录 API 根地址（如 `http://iam:8100/v1/rp`，不带尾斜杠；目录域随 gateway 提供） | 必填 |
| `Tokens` | M2M 令牌来源（`rp.TokenClient`，距 `exp` 60s 自动换新） | 必填 |
| `HTTPClient` | 自定义 HTTP 客户端 | connect 1s / 总超时 3s |
| `MemberTTL` | 成员缓存 TTL | 60s |
| `DepartmentTTL` | 部门树缓存 TTL | 300s |
| `RoleTTL` | 角色清单缓存 TTL | 300s |
| `NegativeTTL` | 404 负缓存 TTL（挡穿透） | 30s |
| `StaleOnError` | **仅**连接失败/超时/5xx 时允许返回过期缓存（**401/403/404 一律透传，绝不降级**） | 0（关闭），建议上限 5 分钟 |
| `Retry` | GET 失败后的重试次数（带退避）。字段注释声称默认 1，但 `directory.New` **未填默认值**，实际不配置时为 0（即不重试，`attempts = Retry+1`） | 0（字段注释写作 1） |
| `Metrics` | 可选计数器（缓存命中 / stale / 未命中 / 不可用；额外实现 `NotModifiedMetrics` 可收 304 计数） | nil |

客户端侧批量上限 `directory.MaxBatchIDs = 100`（与服务端一致，超出本地即报 `ErrTooManyIDs`，不静默截断）；目录读取要求的 scope 是 `directory.ScopeRead = "directory.read"`。缓存无命中且目录不可用时返回 `ErrUnavailable`；`Member.Status` **不得**用于放行/拒绝判定（只服务展示）。

---

## 12. 内部装配配置（`appassembly.Config`）

> 本节的「多 app 装配」能力**只服务 ark-iam 自身**（`apps/gateway` 等 4 个 app 的内部装配），由内部包 `pkg/appassembly` 提供，**不对外发布为 SDK**。外部业务应用请走形态 1（`sdk/rp` 本地验签 + 自写中间件）。

「形态 2：把 IAM 装配进单个进程」不使用各应用 `config.yaml`，而是在代码里构造 `pkg/appassembly` 的 `appassembly.Config`（import `internal` 包 `github.com/morehao/ark-iam/pkg/appassembly`，接入要点见 [application-integration-guide.md](application-integration-guide.md) §11）：

```go
app, err := appassembly.New(appassembly.Config{
    Env:     "dev",                                       // dev / prod；prod 触发非 dev 安全校验
    DB:      appassembly.DBConfig{DSN: "postgres://...", Service: "iam"},
    Redis:   &appassembly.RedisConfig{Addr: "127.0.0.1:6379"}, // 可空；配置后桥接为全局 Redis
    Domains: appassembly.DefaultConsoleDomains,                // 空=全量；最小集见接入指南 §11.3
    Raw:     nil,                                         // 可选：透传完整 pkgconfig.Config（OP 需要）
    SameDatabase: true,                                   // IAM 表与业务表同库 → 启用撞名检测
    AllowExistingTables: []string{},                      // 撞名白名单（可选）
    JWKSURL:  "",                                         // 分体部署：远程 JWKS 地址（跨进程验签）
    Issuer:   "",                                         // 分体部署：OP issuer
    KeySource: nil,                                       // 可选：自定义公钥来源
})
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `Env` | 否 | `dev`/`prod`。非 dev 强制 OIDC 签名密钥 + `encryptionKey` + `cookieSecure=true`、`allowInsecure=false`，缺失即 fail-closed |
| `DB.DSN` | **是** | 数据库连接串（postgres/sqlite） |
| `DB.Service` | 否 | 连接服务名，缺省 `iam` |
| `Redis` | 否 | 为空则不连 Redis（OP 协议态/SSO 校验相关能力不可用）；配置后同步注册为全局 `dbclient.RedisCli` |
| `Domains` | 否 | 选择挂载的业务域；空 = 全量 |
| `Raw` | 否 | 完整 `pkgconfig.Config`；auth 的 OP（issuer/签名密钥/cookie/控制台回调）依赖它，不传则按精简字段合成 dev 最小配置 |
| `SameDatabase` | 否 | `true` 时 `RunMigrations` 先做同库撞名检测 |
| `AllowExistingTables` | 否 | 撞名检测白名单 |
| `JWKSURL` / `Issuer` | 否 | 分体部署时独立进程远程拉 JWKS 验签所需的 JWKS 地址 / issuer |
| `KeySource` | 否 | 可选：自定义 OP 公钥来源 |

> 配置加载顺序的差异：`pkg/appassembly` 由**调用方代码**构造配置，不读 `APP_CONFIG_PATH` / `config.yaml`；若需要沿用 `config.yaml`，请自行读取后填入 `Config.Raw`（`apps/gateway` 即如此：直接把 `config.Conf` 作为 `Raw` 传入）。

> **Host 解析与 `/config.json`**：v3 下 `App.MountHostResolver(engine)` 由 gateway 组合根**恒挂载**（须在 `App.Mount` 之前）；拓扑由 `appassembly.Config.PinnedTenant`/`DedicatedD`/`HostBindingKillSwitch` 决定（见 §8.5），不再是配置开关。`App.MountConfig` 注册的 `/config.json` 按 §8.4 下发 `clientId`、按 §8.5 决定 `issuer`。
