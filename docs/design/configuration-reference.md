# 配置参考（Configuration Reference）

> 本文说明 Ark IAM 各应用 `config.yaml` 的配置项。四个应用（auth / platformadmin / tenantadmin / gateway）共享同一套 `pkg/config.Config` 结构，差异主要在 `server.name/port`、OIDC 相关项，以及**仅 auth 生效**的登录限流（`security.login.ratePerMinute` / `burst`）与 `server.trustedProxies`、**仅 platformadmin / tenantadmin 生效**的 `oidc.backChannelLogoutPath`、**仅 auth / gateway 配置**的 `oidc.consoles`。RP 侧（含外部应用）的 OIDC/目录能力另由 `sdk` 提供，旋钮见 §11；「装配进单个进程」的形态改用内部 `pkg/appassembly` 的 `appassembly.Config`（精简字段 + 可选透传完整 `pkgconfig.Config`，仅限 ark-iam 自身 app），见 §12。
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
                       # （历史配置项 db.seed 已删除，见 §5.1）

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
  # audiences 是本应用接受的 aud 白名单；留空＝不校验 aud
  # 注意 aud 是 per-app 的：gateway 聚合了某个应用，就要在 gateway 配置里为它
  # 声明同样的白名单（目录域 aud）：gateway 配置里声明 ["rpapi"]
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
  backChannelLogoutPath: "/bc-logout/platform"
  # 两个内置控制台的 OIDC 回调地址：**只在首次引导创建内置 OAuth 客户端时使用**
  # （留空则用内置默认值 :4001 / :4002；详见 §8.4）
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
| `BOOTSTRAP_TOKEN` | **首次初始化引导的一次性令牌**（仅 auth / gateway 消费）：`POST /install/initialize` 必须携带匹配的请求头 `X-Bootstrap-Token`；两个来源都为空时该端点整体不可用——`GET /install/status` 回 `tokenRequired=false`，提交返回 HTTP 503（`107002`），这是 fail-closed。**优先级高于 `install.bootstrapToken`**，因此置空此变量会自动回落到配置文件；只在全新库引导阶段需要，完成初始化后应从运行环境移除（引导流程见 `run-and-deploy.md` §2.4） |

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

---

## 2. server（服务）

| 配置项 | 说明 | 默认 |
|---|---|---|
| `name` | 服务名，用于日志/追踪标识 | auth 等 |
| `port` | HTTP 监听端口（auth 8081 / platformadmin 8082 / tenantadmin 8083 / gateway 8100） | - |
| `env` | 环境标识：`dev`/`prod`。`dev` 启用 Swagger 文档、允许临时密钥、允许 insecure OIDC | 空 |
| `trustedProxies` | 可信反向代理 CIDR 列表（如 `["10.0.0.0/8"]`）。配置后 gin 仅从这些代理透传的 `X-Forwarded-For` 取客户端 IP；**未配置则不信任任何代理**，直接使用 `RemoteAddr`，防止伪造 `X-Forwarded-For` 绕过按 IP 的限流与登录锁定。**仅 auth 应用读取并生效**，gateway 聚合部署下该项不生效 | 空 |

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

> **没有"启动时播种"开关**：历史配置项 `db.seed` 已从 `DBConfig` 结构体删除（各应用 `config.yaml` 里的 `seed: true` 也一并移除）。启动期只做 `auto_migrate`、**不写任何数据**；内置数据（平台租户、根部门、两个内置应用 `platform_admin`/`tenant_admin`、内置角色与菜单、租户应用开通、内置管理员、两个内置 OAuth 客户端）由安装页 `POST /install/initialize` 在**单事务**内一次性写入，成功后端点永久自锁。因此不存在"打开开关补种子 / 关掉开关跳过种子"的配置，内置数据清单与首次引导流程见 `run-and-deploy.md` §2.4 与 `system-design.md` §4.5。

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
| `audiences` | 本应用接受的 `aud` 白名单；留空＝**不校验 aud**（auth 的 `/v1/auth/*` 即是）；目录域声明 `["rpapi"]`（aud 值沿用原 rpapi）。**per-app**：gateway 聚合部署时须在 gateway 配置里同样声明 | 空 |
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
| `enableSSOSessionValidation` | 是否开启请求粒度 SSO 会话活性校验（需共享 Redis） | false |
| `enforceAppAccess` | 是否开启**应用准入门禁**（`user_application`）：登录期（`CompleteLogin`/`SelectTenant`/静默登录）与令牌签发兜底（`personPrivateClaims`）按判定式 `application.Usable` 校验，失败 fail-closed（登录期报 `110016`；授权码流 `access_denied`、刷新流 `invalid_grant`；静默登录渲染无权限页）。**关闭时准入数据照常写入但读取点不生效**，行为等价于升级前。分三步灰度上线（铺数据 → 观察 → 开门禁），回滚只需改回 `false`；长期保留属技术债，见 [run-and-deploy.md](run-and-deploy.md) §2.5 | false |
| `backChannelLogoutPath` | 本应用 back-channel logout 接收端基础路径（挂载在 `/oidc` 组下） | platformadmin 兜底 `/bc-logout/platform`、tenantadmin 兜底 `/bc-logout/tenant`；`pkg/oidckit` 通用兜底 `/oidc/bc-logout`；auth / gateway 未配置 |
| `consoles` | **两个内置控制台的 OIDC 回调地址**（`platformAdminWeb`/`tenantAdminWeb`，各含 `redirectURIs`/`postLogoutRedirectURIs`/`backChannelLogoutURI`）；**只在首次引导创建内置 OAuth 客户端时使用**，之后改配置不回写。留空＝内置默认值（见 §8.4） | 空（回落 `:4001`/`:4002` 本地默认） |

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

**零破坏迁移**：三个单 key 字段仍然可用，等价于"`keys` 只有一项且 `active: true`"（`signingKeyID` 给 kid，`signingPrivateKeyPath` / `signingPrivateKeyPEM` 二选一给私钥）：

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

RP 侧取公钥的正路是 `oidckit.ResolveKeySource(injected, conf)` / `oidckit.NewKeySourceFromConfig(conf)`（装配在 `pkg/oidckit/keys.go`）：gateway 单体部署下由 auth 注入**进程内 key set**（`OIDCStorage.PublishedKeys()` → `rp.NewKeysFromSet`，零网络调用、跟随多 key 轮换）；独立部署则优先 `oidc.jwksURL`（显式端点，原样使用），其次 `issuer`（SDK 解析端点并**同步预取**：标准 discovery 的 `jwks_uri` → `{issuer}/keys` → `{issuer}/.well-known/jwks.json`；**本仓 OP（zitadel/oidc）发布在 `{issuer}/keys`**，它不提供 `{issuer}/.well-known/jwks.json`），最后回退到本地配置签名密钥导出的快照（会告警：OP 轮换后需重启才生效，生产应配 `jwksURL`）；三者皆无则启动失败（fail-closed）。客户端**必须**在 JWT 头带 `kid`，并拒绝 `jwk`/`jku`/`x5u` 头。（历史上曾有「启动时钉死一把公钥」的兼容入口，已随本轮收敛删除；本地签名密钥快照只作无 JWKS 端点时的兜底。）

### 8.2 SSO Cookie 拓扑选择

```mermaid
flowchart TB
    DEPLOY{"部署拓扑"}
    DEPLOY -->|"同站（同域名不同端口）"| LAX["SameSite=Lax<br/>Secure=false（HTTP dev）"]
    DEPLOY -->|"同站 HTTPS"| LAX2["SameSite=Lax + Secure=true"]
    DEPLOY -->|"跨站（不同域名）"| NONE["SameSite=None + Secure=true<br/>（必须 HTTPS）"]
    DEPLOY -->|"跨子域"| DOMAIN["cookieDomain=.example.com<br/>+ Secure"]
```

### 8.3 aud 白名单与 JWKS 地址（以目录域为例）

`oidc.audiences` 是 **per-app** 的 `aud` 白名单（按应用声明，不硬编码 client_id）：留空表示**不校验 aud**（`auth` 的 `/v1/auth/*` 就是这种情形——它服务多个内置控制台客户端）；一旦声明，access token 的 `aud` 必须命中其中之一，否则按无效令牌拒绝。

`gateway` 上挂载的目录域（`DomainDirectory`，校验 M2M 令牌时**本地验签、不查库**）的 `oidc` 配置即范例：

```yaml
oidc:
  issuer: "http://localhost:8081/oidc"          # 指向 OP（auth）
  jwksURL: "http://localhost:8081/oidc/keys"    # 显式端点可省一次 discovery；留空则由 SDK 解析
  audiences:
    - "rpapi"                                   # 只接受 aud 命中目录应用 client_id 的 M2M 令牌（aud 值沿用原 rpapi）
  enableSSOSessionValidation: true
  backChannelLogoutPath: ""
```

> gateway 单体部署时由 auth 注入**进程内 key set**，不产生网络调用；此时 `jwksURL` 不生效也不需要配置。
> **但 `audiences` 仍要配**：它是 per-app 的，gateway 配置里为目录域声明 `["rpapi"]`，否则 `/v1/rp/directory/*` 在 gateway 下会跳过 aud 收紧。目录域挂在 gateway 内部时由 auth 注入进程内 key set，不需要 `jwksURL`。

### 8.4 consoles（内置控制台回调地址）

`oidc.consoles` 声明两个内置控制台（`platform_admin_web` / `tenant_admin_web`）的 OIDC 回调地址，当前只有 `auth` 与 `gateway` 的 `config.yaml` 有这一节：

```yaml
oidc:
  consoles:
    platformAdminWeb:
      redirectURIs: ["http://localhost:4001/auth/callback"]
      postLogoutRedirectURIs: ["http://localhost:4001/login"]
      backChannelLogoutURI: ""     # 留空按 issuer + model.SeedBackChannelLogoutPath* 派生
    tenantAdminWeb:
      redirectURIs: ["http://localhost:4002/auth/callback"]
      postLogoutRedirectURIs: ["http://localhost:4002/login"]
```

- **地址一律写完整 URL**，不做 origin 派生——配置写什么就写什么；
- **留空回落内置默认值**（本地开发端口 4001/4002 的那组），与改造前的硬编码值逐字节一致，因此本地开发无需配置；
- 三个字段的判定分三种：字段缺失（`nil`）→ 回落默认；显式配置（含空数组）→ 原样保留；元素为空串 → 回落默认（避免写入无效回调地址）；
- **只在首次引导创建内置 OAuth 客户端时使用**：`POST /install/initialize` 把它写进 `application_client.redirect_uris` 等列，之后改配置**不会回写**（这些列归运维，可在 OAuth 客户端页面改）。若部署形态变化（换域名/端口），要么在引导前配好，要么引导后在控制台改；
- **分体部署要显式配 `backChannelLogoutURI`**：auth 与 platformadmin/tenantadmin 不同主机时，单靠 `issuer` 派生不出正确的接收端地址。

---

## 9. 其他（jwt / client / masterKey）

| 配置项 | 说明 |
|---|---|
| `jwt.signKey` | 预留的 JWT 密钥（当前令牌体系以 OIDC RS256 为主，此项保留兼容） |
| `client.httpbingo` | 示例 HTTP 客户端配置（`host` / `retry` / `timeout`，对应 golib `ghttp.Client`；**无 `module` 字段**——YAML 为非严格解析，写了会被静默忽略；当前代码未消费） |
| `es_configs` | Elasticsearch 配置位（`[]dbes.ESConfig`）；应用侧未配置、未消费，仅 `pkg/testsetup` 构造测试配置时读取 |
| `masterKey` | 预留主密钥（加密敏感配置用） |

### 9.1 notify（临时凭据投递通道）

> **配置来源（2026-11 起）**：notify 已迁至「运行时配置中心」——由平台管理台「系统设置」页面维护，落库 `core_setting`（分组 `notify`），**保存即生效、无需重启**。下方 `notify.*` 现为 **yaml 首启播种的初始值**：数据库分组为空时由安装接口在引导事务内写入一次，之后**运行时只读数据库、不再读 yaml**（见 §9.3）。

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
| `notify.sms.provider` | `""` | 供应商标识（本期实现 `tencent`；空=不启用）。适配器可插拔，见 `pkg/notify/sms.go` 的 `smsFactories`，新增供应商只需实现 `Sender` 并注册工厂。 |
| `notify.sms.accessKeyID` / `accessKeySecret` | — | 供应商凭证（腾讯云 SecretID / SecretKey）。**`accessKeySecret` 生产用环境变量 `NOTIFY_SMS_ACCESS_KEY_SECRET`**。 |
| `notify.sms.signName` / `sdkAppId` / `templateCode` / `region` | — | 短信签名 / 应用 SDKAppID（官方 SDK 必填，形如 `1400000000`）/ 模板 ID / 地域（腾讯云默认 `ap-guangzhou`）。 |

> 发送实现：邮件渠道经 golib `gnotify/email`（底层 `wneessen/go-mail`），短信渠道经 golib `gnotify/sms/tencent`（腾讯云官方 Go SDK）。`pkg/notify` 只保留业务编排（渠道选择 / `requireDelivery` 回退 / `delivered` 与审计），发送细节由 gnotify 承载。

**渠道选择规则**：优先 `person.primary_email`（走邮件），其次 `person.primary_phone`（走短信）；两者皆空或对应渠道未开 → 不可投递，按 `requireDelivery` 分支处理。收件地址只取自然人自带联系方式，绝不从请求参数取（防乱投 / SSRF）。

**配置校验**：`notify.enabled=true` 但 `mail`/`sms` 全关 → 配置错误：`prod` 拒绝启动、`dev` 降级为关闭态并告警（避免「以为开了但什么都没发」的静默漏配）。

## 9.2 环境变化与临时口令交付

`notify.enabled=true` 后，业务响应中的 `initialPassword` / `adminInitialPassword` 在投递成功时为空，新增 `delivered` 布尔表达投递结果；前端据此展示「已发送至账号邮箱/短信」或「自动发送失败，请线下转交」。回滚只需把 `notify.enabled` 置回 `false`（无需改代码）。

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

**扩展方式**：新增一类运行时配置 → 在对应 `pkg/<域>` 提供 `LoadXxxConfig/SaveXxxConfig` + 在 `svcsetting.AllowedGroups` 登记分组名 + 前端加一个分组表单。通用层（存储/加密/路由/掩码）零改动。

---

## 10. 环境差异要点

| 项 | dev | prod |
|---|---|---|
| OIDC issuer | `http://localhost:8081/oidc` | 正式域名（HTTPS） |
| 签名/加密密钥 | 签名密钥可自动生成（或显式配 `oidc.keys` 多 key）；加密密钥用固定测试常量（仅供 dev） | **必须显式配置**（否则启动失败） |
| `allowInsecure` | 可 true | false |
| `cookieSecure` | false | **true** |
| `cookieSameSite` | lax | 同站 lax / 跨站 none |
| `oidc.audiences` | 可留空（不校验 aud） | 建议按应用声明白名单 |
| Swagger 文档 | 开启（`/auth/redocs` 等） | 关闭 |
| Gin 模式 | debug | release（`env: prod`） |
| 引导令牌（`BOOTSTRAP_TOKEN` 环境变量 / `install.bootstrapToken`） | 引导全新库时设置（随机长串即可，也可直接用 dev 配置里的 `dev-bootstrap-token`，无需 export） | **仅首次初始化期间设置**，完成引导后立即移除；两个来源都为空时 `/install/initialize` 不可用（`107002`）。生产建议**只**用环境变量/Secret，配置文件留空 |
| `oidc.consoles` | 可留空（回落 :4001/:4002 默认） | 配成正式控制台域名（只在引导时写入内置客户端，之后改配置不回写） |

---

## 11. RP SDK 客户端配置（`sdk/rp`）

外部应用（RP）经独立 module `sdk` 接入（安装与用法见 [sdk/README.md](../../sdk/README.md)，依赖白名单由 `make sdk-check-deps` 强制；契约在 `contract` 独立 module）。以下旋钮是**程序化参数**（Go option / `Config` 字段），**不在 `config.yaml`**；本仓内置应用把同一批能力经 `pkg/middleware` 暴露给 `oidc.*` 配置（§8）。

### 11.1 验签（`rp.NewKeys` / `rp.NewVerifier`）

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

`rp.NewKeys` **启动即同步预取一次**；失败时若配置了 `WithJWKSFallback` 且文件有效则用它，否则返回错误（fail-fast，避免"服务起来了但全部 401"）。注意 `WithJWKSFallback` 缓存的是**公钥**，与目录客户端的 `StaleOnError`（缓存目录数据）不是一回事。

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
