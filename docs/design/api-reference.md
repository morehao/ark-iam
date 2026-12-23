# API 参考（API Reference）

> 本文给出 Ark IAM 的 API 总览：**初始化引导端点**（`/install/*`）、**OIDC 协议端点**（`/oidc/*`）、**认证端点**（`/v1/auth/*`）、**平台管理端点**（`/v1/platform/*`）、**租户自服务端点**（`/v1/tenant/*`）、**应用目录端点**（`/v1/rp/directory/*`），以及**运行时配置端点**（`/config.json`）、认证与 Host 路由、通用响应信封、路由规范摘要。
>
> 开发环境 Swagger（redoc）：`http://localhost:{port}/{appName}/redocs`（如 `http://localhost:8081/auth/redocs`）。
>
> **多 app 装配形态**：ark-iam 自身用内部 `pkg/appassembly` 把各域装配进同一进程时，下列所有前缀会挂在 `App.Mount(rg)` 传入的路由组下——例如 `engine.Group("/iam")` 时端点变为 `/iam/v1/platform/*`、`/iam/oidc/*`、`/iam/install`。路由与鉴权语义不变，见 [application-integration-guide.md](application-integration-guide.md) §11。

---

## 目录

1. [通用约定](#1-通用约定)
2. [认证、鉴权与 Host 路由](#2-认证鉴权与-host-路由)
3. [OIDC 协议端点](#3-oidc-协议端点oidc)
4. [认证端点（/v1/auth/*）](#4-认证端点v1auth)
5. [平台管理端点（/v1/platform/*）](#5-平台管理端点v1platform)
6. [租户自服务端点（/v1/tenant/*）](#6-租户自服务端点v1tenant)
7. [路由规范摘要](#7-路由规范摘要)
8. [应用目录端点（/v1/rp/directory/*）](#8-应用目录端点v1rpdirectory)
9. [初始化引导端点（/install/*）](#9-初始化引导端点install)
10. [运行时配置端点（/config.json）](#10-运行时配置端点configjson)

---

## 1. 通用约定

### 1.1 服务标识与端口

| 应用 | 服务标识 | 独立端口 | gateway 聚合端口 |
|---|---|---|---|
| auth | `auth` | 8081 | 8100 |
| platformadmin | `platform` | 8082 | 8100 |
| tenantadmin | `tenant` | 8083 | 8100 |
| 目录域（`pkg/appassembly` 的 `DomainDirectory`） | `rp` | —（无独立进程） | 8100 |

> 只读目录 API（`/v1/rp/directory/*`）由 `pkg/appassembly` 的 `DomainDirectory` 域实现，不单独起进程；装配方（只读目录需 `ProcessAll` + `DomainDirectory` 域）经 `app.MountDirectory` 按 `rp` 前缀挂出，gateway 单体部署时即 `/v1/rp/directory/*`（见 §8）。
>
> 服务标识段即路径第一段：auth → `/v1/auth`、platformadmin → `/v1/platform`、tenantadmin → `/v1/tenant`、目录域 → `/v1/rp`。资源名可跨应用复用，由服务标识段区分归属。

### 1.2 响应信封

业务接口统一返回 `{code, requestID, msg, data}`：

```json
{
  "code": 0,
  "requestID": "a1b2c3d4e5f6",
  "msg": "success",
  "data": {}
}
```

- `code=0` 表示成功；非 0 为业务错误码（`pkg/code` 统一维护）；
- **业务错误一律以 HTTP 200 返回**（`gincontext.Fail/Abort` 固定 `http.StatusOK`）：租户/域名/客户端等业务拒绝**没有** 403/410/409 之类的 HTTP 语义，调用方必须以信封 `code` 判定成败，不能依赖 HTTP 状态码；
- `requestID` 为链路追踪 ID，便于按请求排查日志；
- 鉴权中间件（`OIDCAuth`）短路时返回 HTTP 401：`{"code": 401, "msg": "invalid token"}`；
- **例外一：Host 路由层有真实 HTTP 状态码**（只有这一层用状态码表达路由结果）——active alias 302（仅 GET/HEAD，其它方法 405）、未知或未启用 Host 404、D 租户 Host 访问平台专属前缀 404。见 §2.3；
- **例外二：`/install/*` 的失败响应使用真实 HTTP 状态码**（`gincontext.FailWithStatus` 按 `InstallErrorHTTPStatus` 映射，如已初始化 409 / 令牌不匹配 401 / 未配置令牌 503），成功仍是标准信封；未初始化时业务端点还会被守卫短路成 HTTP 409（`107004`）。详见 §9；
- **例外三：`/v1/rp/directory/*` 成功响应返回裸 DTO，不套本信封**（原因见 §8.3）。

### 1.3 路径参数命名

路径参数一律 `{xxxID}` 全大写（`{userID}`、`{roleID}`、`{appID}`、`{connectorID}`、`{tenantID}`、`{domainID}`、`{bindingID}`…），与 DTO JSON tag 及 Swagger 注解同步；**path 是 ID 的唯一来源**，不可被 body/query 覆盖（DTO 上对应字段恒为 `json:"-" uri:"xxxID"`）。

### 1.4 列表时间字段

所有前后端交互的时间字段统一为**秒级 int64 Unix 时间戳**；列表项出参统一回传 `createdAt`/`updatedAt`：

- 记录可被编辑/状态流转的业务主体（租户、应用、OAuth 客户端、域名、租户应用、菜单、角色、成员、服务账号、服务账号凭据）**两者都回传**，前端列表对应展示「创建时间」「更新时间」两列；
- 纯追加型 / 不可变记录（审计日志、登录日志、OAuth Secret、第三方身份绑定）的 `updatedAt` 恒等于 `createdAt`，仅作字段兼容回传，前端不展示「更新时间」列；
- 出参可空时间用指针 `*int64`（无值返回 `null`），入参可空时间用 `int64`（无值传 `0`）。

---

## 2. 认证、鉴权与 Host 路由

### 2.1 鉴权通道

```mermaid
flowchart LR
    REQ["业务请求"] --> AUTH{"鉴权通道"}
    AUTH -->|"Authorization: Bearer access_token"| OIDC["OIDC Access Token<br/>（RS256，校验 iss/aud/会话活性；租户作用域由消费方判定）"]
    OIDC --> PASS["注入 personID / userID / tenantID（可缺）"]
```

| 通道 | 使用方 | 说明 |
|---|---|---|
| `Authorization: Bearer <access_token>` | 登录用户（前端）/ 服务账号（机器）/ 服务端到服务端 | 唯一鉴权通道。OIDC JWT：人令牌 `sub=person:<id>`；**服务账号机器令牌** `sub=sa:<iam_user.id>`、`token_usage=machine`，由 `POST /oidc/oauth/token` 的 `grant_type=client_credentials` 签发（见 §3.4）。私有声明口径见 §2.2 |

**不再有第二条鉴权通道**：`x-api-key` 直连（含 `Authorization: Bearer <原始 API Key>`）已删除，旧 API Key 一律 401。

免鉴权路径（跳过业务鉴权中间件）：`/v1/auth/connectors/callback`（Connector 回调）。**全部 `/oidc/*` 端点直接挂在 engine 上、不经业务鉴权**（鉴权中间件只作用于 `/v1/*`），由协议自身校验（token 端点校验 client 凭据，bc-logout 校验 `logout_token` JWT）。**`/install/*` 同样不经业务鉴权**：`GET /install/status` 公开只读，`POST /install/initialize` 只认请求头 `X-Bootstrap-Token`（与部署侧令牌比对：环境变量 `BOOTSTRAP_TOKEN` 优先、配置项 `install.bootstrapToken` 回落，见 §9）。

> 自助注册不在业务路由：注册与建租户收口在 `/oidc/registerPerson` + `/oidc/createTenant`（见 §3.2）。

### 2.2 Access Token 私有声明

声明契约的**双端单一事实源**是 `contract` 独立 module（`github.com/morehao/ark-iam/contract`，签发侧 OP 与校验侧 RP 共享同一份定义），字段口径如下：

| 声明 | 含义 |
|---|---|
| `sub` | 人令牌为 `person:<personID>`；**服务账号机器令牌（`token_usage=machine`）为 `sa:<iam_user.id>`**（`contract.ServiceAccountSubjectPrefix` / `ParseServiceAccountSubject`） |
| `user_id` | **审计操作者的唯一口径**。人令牌 = `user.id`（与 IAM 自身 `created_by`/`updated_by` 同口径）；**服务账号机器令牌 = `iam_user.id`（服务账号 id）** |
| `person_id` | 自然人 ID（与 `sub` 的 `person:` 前缀同源，便于下游无库访问识别主体）；机器令牌无此声明 |
| `sid` | SSO 中心会话标识，用于按会话作废与 back-channel 登出匹配；机器令牌无此声明 |
| `tenant_id` | 租户作用域。**不是令牌有效性条件**：签发侧在「自然人 → 租户映射不唯一」时**不写**该 claim，验签照常通过、身份里的租户为空。需要租户作用域的下游接口必须自行判定并返回自己的业务错误码，不得让 `dbclient.ErrTenantScopeMissing` 冒成 500 |
| `client_id` | 令牌所属客户端；服务账号机器令牌为 **`sa_<iam_user.id>`**（OAuth client 标识，不再是 key prefix） |
| `token_usage` | `machine` 表示**服务账号机器令牌**（`grant_type=client_credentials` 签发）；缺省为自然人令牌 |
| `scope` | 标准 OAuth scope（空格分隔，RFC 6749 §3.3）；**机器令牌**的 `scope` = 请求的 scope 集合（必须是授权子集；空则省略或为空串）；目录 API 等 M2M 权限据此判定，接收方必须显式用 `Identity.HasScope` 校验 |
| `groups` | **服务账号在 `aud` 对应应用内的角色 code 去重集合**（JSON `[]string`，字典序；**仅 app-bound 资源**出现，空集合省略，custom role（code 空）不出现）；下游用 `Identity.HasGroup` / `RequireScopeAndGroup` 校验 |

> 机器令牌还带标准 `aud` = `api_resource.audience`（单值）与 `exp-iat=900`（固定），无 `refresh_token`。
> `act` / `ActorID` 已删除（创建人只记管理审计，不是代操作主体）。

### 2.3 Host 路由与多 issuer

issuer 有两种形态，互不混用：

| 场景 | issuer 形态 | 来源 |
|---|---|---|
| 平台租户 / 中央（共享）租户 | 取配置项 `oidc.issuer`，**可以是 http、可以带端口**（如 `http://localhost:8100/oidc`） | 静态配置 |
| D（dedicated）租户 | 恒为 `https://<归一化域名>/oidc`：**固定 https、无端口、无额外的路径前缀** | `iam_domain` 的 active primary host 派生 |

Host → issuer/client/audience 的解析**v3 起常开（`oidc.enableHostBinding` 开关已删除）**，且**只有 gateway 组合根挂载解析中间件**（auth / platformadmin / tenantadmin 独立进程不做 Host 解析、恒为静态 issuer）：

- **关闭时**：不做任何 Host 解析，一律静态 `oidc.issuer`；`/config.json` 回退静态 issuer，`/v1/auth`、`/v1/tenant`、`/v1/platform` 按静态 issuer/aud 验签。
- **开启后**（每请求解析一次，结果写入 `pkg/oidcctx` 供 `/config.json`、鉴权、`/oidc/*` 协议栈共用）：

| Host 命中情况 | 行为 |
|---|---|
| `iam_console_binding` 有该 host 且 `status=enable` 的行（`kind` = `platform` / `tenant` / `central`） | 采用该行的 `issuer`/`client_id`/`audience`；`/config.json` 的 issuer/clientId 也以它为准 |
| 无启用 binding，`iam_domain` 为 `alias` 且 `status=active` | **302** 到 `https://<target primary host><原始 path+query>`；仅 GET/HEAD，其它方法 **405** |
| 无启用 binding，`iam_domain` 为 `primary` 且 `status=active` | **404**（primary 缺启用 binding 属配置缺失，不回退中央 issuer） |
| `iam_domain` 存在但状态为 `draft`/`verified`/`tls_ready`/`disabled`/`retired`/`released` | **404** |
| 完全未知 Host | **404**，不回退中央 issuer |

- **平台专属路径前缀**：`/v1/platform/`、`/v1/rp/`、`/install/`。当前 Host 的 binding `kind` 既非 `platform` 也非 `central`（即 D 租户 Host）时一律 **404**；平台/中央 Host 放行。
- Host 归一化沿用请求 `Host` 头：小写、去端口、去末尾点。因此「平台 Host 带端口」与「D 域名裸 host」在 binding 表里是不同的 host 值。
- 解析不到 issuer 时下游必须 fail-closed，不得回退中央 issuer。

> 平台专属前缀的 404 是**路由层**行为（`HostResolveMiddleware`），与 §1.2 的业务错误信封无关。

---

## 3. OIDC 协议端点（/oidc/*）

> 部署于 auth 应用（:8081）与 gateway（:8100）。issuer 形态见 §2.3：平台/中央取 `oidc.issuer`（可 http、可含端口），D 租户恒 `https://<归一化域名>/oidc`。
>
> 下表列出完整路径（均以 `/oidc` 开头）。发现端点的完整路径是 `/oidc/.well-known/openid-configuration`。
>
> `/oidc/*` 统一挂 CORS 中间件（`oidcCORS`）：显式下发 `Access-Control-Allow-Credentials: true`，配置了 `oidc.corsAllowOrigins` 时回显白名单内 Origin，否则动态回显请求 Origin——协议端点要读写 SSO 会话 Cookie，跨站拓扑下必须允许携带凭证。
>
> `oidc.corsAllowOrigins` 同时充当**三个自定义页面地址**（`loginPageURL` / `noAppAccessPageURL` / `loggedOutPageURL`）的跨源信任边界：页面 origin 与 issuer origin 不同时，该 origin 必须显式列入这张白名单，否则该页回落默认（fail-closed，留空 ≠ 放行）。
>
> 同为 R3 专用前缀的 `/install/*`（系统首次引导）**不属于 OIDC 协议**，单独见 §9。

### 3.1 标准端点（zitadel/oidc 提供）

| 端点 | 方法 | 说明 |
|---|---|---|
| `/oidc/.well-known/openid-configuration` | GET | 服务发现元数据 |
| `/oidc/authorize` | GET | 认证与授权端点（返回授权码）；按 OIDC Core §3.1.2.1 **仅 GET**，POST 会 404。挂 `TenantHint` 与静默登录校验（校验跳转目标确为该 client 注册的回调地址） |
| `/oidc/authorize/callback` | GET/POST | 授权回调 |
| `/oidc/oauth/token` | POST | 令牌端点（授权码/刷新/**服务账号 `client_credentials`**）；`grant_type=client_credentials` 的请求**全量分派**给 `ServiceAccountTokenHandler`（不走 zitadel 标准 client_credentials handler，见 §3.4）；`resource` 按 §3.4 的精确规则校验。其它 grant 原样交回 provider |
| `/oidc/oauth/introspect` | POST | Access Token 检查（RFC 7662） |
| `/oidc/userinfo` | GET | 用户信息（按 scope 裁剪） |
| `/oidc/revoke` | POST | 吊销 Refresh Token |
| `/oidc/end_session` | GET/POST | RP-Initiated Logout（先清 SSO Cookie，再交协议处理器）。**登出落地页**：未显式提供 `post_logout_redirect_uri`（默认登出路径 `/oidc/logged-out`）且有 OP 验签过的 `id_token_hint`（`azp` == client）时，若该 client 的 `loggedOutPageURL` 有效 → 302 到它（**无参数、不透传 state**）；**显式 `post_logout_redirect_uri` 永远优先**（OP 校验过后原样 RedirectURI + state），非法时保留 OP 原错误响应（不回退自定义页）；无 hint / 只给 `client_id` → 回落默认 `/oidc/logged-out`。详见 [application-integration-guide.md](application-integration-guide.md) §13.7 |
| `/oidc/keys` | GET | JWKS 公钥集 |
| `/oidc/healthz`、`/oidc/ready` | GET | 健康检查 |

> `/oidc/authorize/callback`、`/oidc/oauth/token`、`/oidc/oauth/introspect`、`/oidc/userinfo`、`/oidc/revoke`、`/oidc/end_session`、`/oidc/keys`、`/oidc/healthz`、`/oidc/ready` 在实现中注册为 `Any`（接受任意方法），上表列的是协议约定方法。

### 3.2 本系统扩展端点（OIDC 规范外，用于登录 UI 与 SSO）

| 端点 | 方法 | 说明 |
|---|---|---|
| `/oidc/login` | POST | 登录页提交凭证（identifier + password + authRequestID）；按 IP 限流。响应 `OIDCLoginResp`：`continueURL`/`sessionID`/`tenantID`/`personID`/`requiresTenantSelection`/`requiresPasswordChange`/`tenants`/`allowPersonCreateTenant`，以及 **`recommendedTenantID`**（S10 邮箱域发现推荐：按**可信邮箱验证记录**在本请求已合法的成员集合内**标记推荐**租户，仅用于界面高亮，**不缩小候选集合、不授权、不改 issuer**；无可信记录/无匹配/多命中时为空） |
| `/oidc/login/selectTenant` | POST | 多租户用户选择租户（authRequestID + tenantID）；SSO 会话在此步建立 |
| `/oidc/login-config` | POST | 登录页前置策略查询（authRequestID）：返回该应用是否允许自助注册 / 自助建租户；另返回 `appName` / `appLogoURL` / `appHomepageURL`（供自定义登录页渲染品牌） |
| `/oidc/registerPerson` | POST | **自助注册自然人**（用户名/邮箱/手机号、密码、姓名）：person find-or-create，返回 `personID` |
| `/oidc/createTenant` | POST | **自助开通租户**（租户名）：按 `application.allow_person_create_tenant`（枚举 `enable`/`disable`，NULL≡`disable`）门禁，事务创建租户 + 根部门 + 内置管理员，返回 `{tenantID, personID}` |
| `/oidc/login/changePassword` | POST | **首次登录强制改密**（authRequestID + currentPassword + newPassword）：`/oidc/login` 对持临时密码的账号返回 `requiresPasswordChange=true` 且不完成授权，改密成功后需重新登录（会话已全局撤销） |
| `/oidc/sso-login` | GET | SSO 免密续登（携带 `iam_sso_session` Cookie，`?authRequestID=`）。**需重新认证**时该 client 配了 `loginPageURL` 且校验通过 → 302 `loginPageURL?authRequestID=…`（否则统一登录页）。**无应用准入**（`ErrSilentLoginNoAppAccess`，静默登录被拒）时该 client 配了 `noAppAccessPageURL` 且校验通过 → **302 `noAppAccessPageURL?error=no_app_access`**（唯一查询参数 `error=no_app_access` 为固定常量，不带 authRequestID / client_id / state；响应带 `Referrer-Policy: no-referrer`；未配置或校验不过 → 原 HTTP 403 + `noAppAccessHTML`） |
| `/oidc/logged-out` | GET | 登出落地页（清除 SSO Cookie 后跳前端登录页）。**行为不变**：直接访问它（哪怕带 `?client_id=xxx`）永远回统一登录页，不走 `loggedOutPageURL`（没有可信 client 上下文） |
| `/oidc/bc-logout/platform`、`/oidc/bc-logout/tenant` | POST | **反向通道登出接收端**（接收端实现在 `pkg/oidckit`）：两条**固定路由按内置 client 区分**（platform → `platform_admin_web`、tenant → `tenant_admin_web`），**不按 issuer 分发**；期望的 `logout_token.iss` 恒为静态配置的 `oidc.issuer`。gateway 聚合时两条都在 `:8100` |
| `/oidc/bc-logout/platform/recent`、`/oidc/bc-logout/tenant/recent` | GET | 最近接收记录（调试 / e2e 断言用） |

> back-channel 接收端的挂载点是「平台域/租户域是否被装配」：装配 platform 域时挂 `/oidc/bc-logout/platform`、装配 tenant 域时挂 `/oidc/bc-logout/tenant`，只装配 auth 域时两条都不挂。

### 3.3 令牌端点示例

内置客户端 `platform_admin_web` / `tenant_admin_web` 是 **public + PKCE**（`token_endpoint_auth_method=none`），不带 client secret，请求里用 `client_id` 标识（为什么这类客户端不发密钥，见 [sso-oidc-concepts.md](sso-oidc-concepts.md) §3.6）：

```bash
# 授权码换令牌（public client + PKCE）
curl -X POST http://localhost:8081/oidc/oauth/token \
  -d "grant_type=authorization_code&client_id=platform_admin_web&code=xxx" \
  -d "redirect_uri=http://localhost:4001/auth/callback&code_verifier=xxx"

# 刷新令牌
curl -X POST http://localhost:8081/oidc/oauth/token \
  -d "grant_type=refresh_token&client_id=platform_admin_web&refresh_token=xxx"
```

自建的 confidential 客户端（`token_endpoint_auth_method=client_secret_basic`）才用 HTTP Basic：`-u "<client_id>:<client_secret>"`。


### 3.4 服务账号 client_credentials 令牌端点

`POST /oidc/oauth/token` 的 `grant_type=client_credentials` 请求**全部**分派到服务账号令牌处理器（`ServiceAccountTokenHandler`）——不走 zitadel 标准 client_credentials 流程，其它 grant 原样交回 provider。`application_client` 不再接受 `client_credentials`（该 grant 被拒）。

**请求参数**

| 参数 | 说明 |
|---|---|
| `grant_type` | 必填 `client_credentials` |
| client 认证 | `client_secret_basic` 或 `client_secret_post`（`client_id` + `client_secret`）；或 `client_id` + `client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer` + `client_assertion`（private_key_jwt；`kid` = credential.id）。两者**二选一**，同时出现 → `invalid_request` |
| `resource` | **必填且恰好一个**；按原始 `application/x-www-form-urlencoded` 的 `r.PostForm["resource"]` 值切片判断（缺失/空串/重复 → `invalid_request`）。值必须是 `iam_api_resource` 的启用 audience（如 `rpapi`、`iam_exchange`）；未知/停用 → `invalid_target`。≤255 字符；与 `audience` **按字节精确比较、大小写敏感**，不规范化、不删尾斜杠；`aud` 写命中 audience 的**原值** |
| `scope` | 可选，空格分隔；每个 scope 必须在该 SA 对该 resource 的 `iam_service_account_scope` 授权集合内 → 否则 `invalid_scope`；空 scope 合法（只证明身份，不代表任何 API 能力）；请求值回写 token 的 `scope` |

**成功响应**（标准 OAuth，无 `pkg/code` 信封）：

```json
{"access_token":"…","token_type":"Bearer","expires_in":900}
```

- `expires_in=900`、`exp-iat=900`（固定）；**无 `refresh_token`**；请求非空 scope 时带回 `scope`。
- `Content-Type: application/json; charset=UTF-8`、`Cache-Control: no-store`、`Pragma: no-cache`。

**错误响应**（body 只有 `error` 与 `error_description`，不返回 error_uri，不透出内部原因；同样 `no-store`）：

| 错误 | HTTP | error_description（固定文案） | 触发 |
|---|---|---|---|
| `invalid_client` | 401（可带 `WWW-Authenticate: Basic realm="token"`） | `client authentication failed` | 凭据错/过期/撤销、服务账号或租户非 active、issuer 不匹配、客户端认证方式混用；对客户端一律同一响应，内部原因只进日志 |
| `invalid_request` | 400 | `invalid token request` | 缺参、空/多个 resource、同时给 client_secret 与 client_assertion、grant_type 不合法 |
| `invalid_target` | 400 | `invalid target` | resource 未知/停用 |
| `invalid_scope` | 400 | `invalid scope` | 请求 scope 非授予子集 |
| `access_denied` | 403 | `access denied` | app-bound 资源无应用准入（本地扩展；不是 RFC 6749 §5.2 的注册错误码） |
| `server_error` | 500 | `server error` | 内部错误（查询/签名等系统错误，不透出细节） |

> **private_key_jwt 断言校验（RFC 7523 最小规则）**：只信存储公钥（`kid=credential.id`），断言头 `alg` 必须精确等于存储 `keyAlgorithm`，出现 `jwk`/`jku`/`x5u`/`x5c` 拒绝；校验签名、`iss == sub == client_id`、`aud` 必须等于本次请求 Host 对应的 token endpoint 绝对 URL（精确字符串）、`exp` 晚于当下且不晚于 now+5 分钟、`iat` 若出现不得晚于 now+60s、`jti` 非空 ≤128 字符；通过后单条原子 `SET oidc:client_assertion:<credentialID>:<jti> 1 NX EX <ceil(exp-now)，至少1秒>` 占位，失败或 Redis 错误 fail-closed `invalid_client`，签名失败不得写 `jti`。
> **状态与吊销窗口**：服务账号/租户状态、凭据状态、resource、scope、应用准入、角色都在**签发时**判定；停用/撤销对**新令牌**立即生效，已签发令牌无状态有效到 `exp`（最多 900 秒），不做每请求 introspection。**管理面仍是业务信封**（HTTP 200 + `pkg/code`），不要与上述 OAuth 端点错误混用。

---

## 4. 认证端点（/v1/auth/*）

> 前缀 `auth`：`/v1/auth/...`。除标注外均需 Bearer 令牌。
>
> **机器 token 路由边界**：`/v1/auth/*` 除 `POST /v1/auth/external/exchange` 外，逐条拒绝机器 token → **403**（身份有效但无权；`pkg/middleware.RejectMachineTokenUnless`，allowlist 只有该路由）。明确列表：`GET /v1/auth/me`、`GET /v1/auth/me/tenants`、`POST /v1/auth/me/changePassword`、`POST /v1/auth/me/email-verification`、`GET/DELETE /v1/auth/me/sessions`、`DELETE /v1/auth/me/sessions/{sessionID}`、`POST /v1/auth/joinTenant`、`POST /v1/auth/logout`、`POST /v1/auth/logoutAll`、`GET /v1/auth/userinfo`、`POST /v1/auth/connectors/{connectorID}/authorize`、`GET /v1/auth/connectors/callback`。person token 行为不变。

### 4.1 当前用户

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/auth/me` | 当前自然人详情 |
| POST | `/v1/auth/me/changePassword` | 修改密码（按 IP 限流） |
| POST | `/v1/auth/me/email-verification` | 发起**可信邮箱验证**：对本人 `primary_email` 发送一次性验证链接（按 IP 限流）。邮箱不由入参指定，只允许验证本人主邮箱（防乱投/SSRF，同 notify 层约束）。未设置 `primary_email` 报 `110041`；无可用发信渠道时**回显** `verifyLink`/`echoToken`（`delivered=false`，仅供无 SMTP 的 dev/测试闭环），有渠道时投递并令二者为空（`delivered=true`）；响应 `{delivered, verifyLink?, echoToken?, expiresAt}`。该链路是「邮箱域发现（可信判定）」的前置——只有 `state=verified` 且未被换绑/撤销的记录才可信 |
| GET | `/v1/auth/me/tenants` | 我的租户列表 |
| GET | `/v1/auth/me/sessions` | 我的会话列表 |
| DELETE | `/v1/auth/me/sessions` | 撤销全部会话 |
| DELETE | `/v1/auth/me/sessions/{sessionID}` | 撤销指定会话 |
| GET | `/v1/auth/email-verification/confirm` | 邮箱验证**回调确认**（**免鉴权**，挂在协议根而非 `/v1/auth` 鉴权组——点邮件链接到达时无 access token）。入参 `?token=`；一次性 token 换 `verified`，成功后该 `(person, 规范化邮箱)` 记录置 `verified`。token 无效/已用报 `110042`、过期报 `110043`、存储错误报 `110044` |

> 邮箱验证的持久化记录表为 `iam_person_email_verification`（`(person_id, normalized_email)` 唯一，`state` 三态 `pending`/`verified`/`revoked`；token 只存 `sha256` 摘要，明文仅在发信一次出现，见 [system-design.md](system-design.md) §4.3）。

### 4.2 认证操作

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/auth/external/exchange` | **外部主体换取**：只接受带 `external:exchange` scope 的机器 token（`IsMachine && HasScope("external:exchange")`，且 `tenant_id` 必须等于目标租户）；仅 `rpapi` scope 或空 scope 的 token 被拒（403），无该 scope 的 SA 即使有其它有效 scope 也被拒。`/v1/auth/*` 其它人类语义路由逐条拒绝机器 token（403） |
| POST | `/v1/auth/joinTenant` | 凭邀请码加入已有租户（通道 B）。门禁：① 应用级 `application.allow_join_by_invite`（枚举 `enable`/`disable`，NULL≡`disable`）——按 access token 的 `client_id` 解析应用后判定，解析不出应用或未配置一律拒绝（fail-closed）；② 邀请本身有效、未过期、未使用。入参只有 `inviteCode`，**不接受 `tenantID`**（落哪个租户由邀请码决定） |
| POST | `/v1/auth/logout` | **自然人级登出**：跨该自然人**全部 issuer / 全部租户**撤销 refresh token、撤销 SSO 会话，并入队 back-channel 登出任务。D Host 上不受限制 |
| POST | `/v1/auth/logoutAll` | 全局登出：仅当「请求 issuer 非空 **且** 不等于配置的中央 issuer `oidc.issuer`」时拒绝，返回业务码 **`110017`**（`AuthLogoutAllDisabledError`，「D 租户不支持全局登出」，**HTTP 200**）；否则等价于 `logout`（自然人级全撤） |
| GET | `/v1/auth/userinfo` | 当前用户信息（personInfo + userInfo） |

> `logoutAll` 的判定条件是「请求 issuer 非空且 ≠ `oidc.issuer`」，因此在无请求级 issuer（独立进程）或请求落在中央 issuer 时它照常执行，行为与 `logout` 一致。登出链路细节见 [system-design.md](system-design.md) §5.5。

### 4.3 Connector（外部身份源，运行时）

> 连接器是**平台级全局对象**：管理面（CRUD/工厂）归平台管理端 `/v1/platform/connectors*`（见 §5.8），
> auth 域只保留登录运行时链路（授权跳转、回调换取身份并签发会话）。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/auth/connectors/{connectorID}/authorize` | 发起连接器授权 |
| GET | `/v1/auth/connectors/callback` | 连接器回调（免鉴权） |

---

## 5. 平台管理端点（/v1/platform/*）

> 前缀 `platform`：`/v1/platform/...`。全部需 Bearer 令牌（平台管理员）。
>
> **控制台准入闸口**：本节的 `/v1/platform/*` 业务端点在鉴权之后、进入业务之前统一判定应用准入，判据是三层全部 enable——`application.status` ∧ `tenant_application.status`（按令牌 `tenant_id`）∧ `user_application.status`（按令牌 `tenant_id` + `user_id`）。任一不满足返回 `110016`（`AuthAppAccessDeniedError`，HTTP 200）；底层查询报错按系统错误上抛，不伪装成 `110016`。闸口在版本组中间件（`VersionGroup.Middlewares`）统一注入，位于 `OIDCAuth` 之后，同组新增路由自动被覆盖、无需逐条声明。`/v1/tenant/*` 为同一口径（成员准入，见 §6）。

### 5.1 用户与身份

> **平台端不提供用户接口**：用户按租户归属，列表/详情/挂起恢复/重置密码/第三方身份/登录日志全部在 `/v1/tenant/users/*`（见 §6）。
> 平台端只保留租户级"监督/干预"能力：租户状态见 §5.3。

### 5.2 角色与权限

> 平台端不提供角色接口：角色按租户归属，CRUD 与授权（成员/菜单）全部在 `/v1/tenant/roles/*`（见 §6）。
> **平台端菜单接口只读**（菜单写归应用归属租户，见 §6 `/v1/tenant/applications/{appID}/menus`）。平台管理员维护内置应用菜单时，以「平台租户（`t_platform`）管理员」身份登录租户控制台操作：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/platform/menus` | 菜单分页（只读审计） |
| GET | `/v1/platform/menus/my` | 当前用户可见菜单树（平台控制台侧边栏） |
| GET | `/v1/platform/menus/tree` | 菜单树（只读审计） |
| GET | `/v1/platform/menus/{menuID}` | 菜单详情（只读） |

> 菜单归属由 `application.owner_type`+`owner_tenant_id` 决定：只有应用归属租户能维护其菜单，见 §6 与 [system-design.md](system-design.md) §4.5。
> 平台端不提供权限点 / 资源字典接口（IAM 的授权粒度到「角色—菜单」，见 [glossary.md](glossary.md) §六）。

### 5.3 租户

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/platform/tenants` | 创建租户（**必带 `admin`**，邮箱/手机至少一个，缺联系方式报 `100521`）。`isolationMode=dedicated` 时必须带 `primaryDomain`（缺失报 `101200`），同事务建 `provisioning` 租户 + primary（`draft`）+ console binding（`draft`），**请求里的 `status` 被忽略、恒为 `provisioning`**；`shared` 时 `status` 归一后落库（空值与非法值一律归一为 `active`）。同事务建根部门 + 内置管理员 user + 租户管理员角色授权；响应 `{tenantID, adminUserID, adminInitialPassword, delivered}` |
| GET | `/v1/platform/tenants` | 租户分页。`name` 按租户名模糊搜索；`status` 按状态精确筛选，合法值 `provisioning`/`active`/`suspended`，留空不筛选、非法值报 `100209`；回传 `createdAt`/`updatedAt` |
| GET | `/v1/platform/tenants/{tenantID}` | 租户详情（含 `code`、`type`、`status`、`isolationMode`、`issuer`——D 租户的派生缓存，S/平台为空串） |
| PUT | `/v1/platform/tenants/{tenantID}` | 更新租户（`name`/`tag`/`dbUser`/`type`/`status`）。**D 租户守卫**：试图改 `isolationMode`（非空且与原值不同）报 `100202`；`status` 归一后与原值不同报 `101212`（D 的状态只由 primary activate / offboard 维护）。通用守卫：挂起当前操作者所在租户报 `100208`；挂起平台租户 `t_platform` 报 `100211` |
| DELETE | `/v1/platform/tenants/{tenantID}` | 删除租户。平台租户（固定编码 `t_platform`）与 `isolationMode=dedicated` 的 D 租户**一律报 `100212`**——前者删掉即整栈控制台失联且无恢复路径，后者停用只能走 offboard |
| POST | `/v1/platform/tenants/{tenantID}/offboard` | **D 租户唯一停用入口**（见下） |
| POST | `/v1/platform/tenants/{tenantID}/builtin-admin/reset-password` | 重置租户内置管理员密码（仅 `source=builtin`，即建租户时由平台创建的管理员；响应 `{userID, initialPassword, delivered}` 并撤销其会话，失败报 `100210`） |

**offboard 语义**（接受 `provisioning`/`active`，其它状态报 `101212`；非 D 租户报 `101208`；租户不存在报 `100205`）：

- 同事务：`tenant → suspended`；active primary → `disabled` 并级联其 alias → `disabled`；未上线域名（`draft`/`verified`/`tls_ready`）→ `released`；清空 `issuer`；`domain_epoch + 1`；该租户全部 console binding `disable` + 软删；D 控制台 client（`tenant_console`）`disable` + 软删；
- 事务提交后：按 `(tenant, issuer)` 收敛撤销 refresh token 与 SSO 会话并入队 back-channel 登出（失败只记日志，不阻断 offboard）；
- offboard **不**退役/释放域名：primary 停在 `disabled`，之后的 `retire`（要求租户已 `suspended`）与 `release`（满 90 天 + 审批单）是独立动作（见 §5.7）。

**租户编码与状态**：

- 编码 `code` 由服务端生成（`t_<12 位随机小写 hex>`，如 `t_3f7a9c1d2e4b`；平台租户固定 `t_platform`），创建/更新入参无需传，创建后不可修改，仅在出参回显；
- `status` 三值：`provisioning`（D 建租中，尚无 active primary，不可签发）/ `active`（正常）/ `suspended`（offboard 后）。**仅 `active`** 允许该租户成员登录与令牌签发/轮换；转入 `suspended` 时立即撤销该租户成员的 refresh token 与 SSO 会话；
- `isolationMode` 二值：`dedicated`（专属：自定义域 + 独立 D issuer）/ `shared`（共享：走中央 issuer）。创建时写入，控制台不可改（写报 `100202`）；
- D 租户的 `PUT` 对**空 `status`** 也会被判为变更：空值先归一为 `active`，因此对 `suspended` 的 D 租户提交空 `status` 同样报 `101212`。

> **建租户的管理员约定**：`admin` 必填且邮箱/手机至少一个；管理员在同事务内创建为 `user.source=builtin`、`owner_type=owner`，绑定根部门与内置「租户管理员」角色（`source=builtin`、`admin_type=admin`；应用/菜单缺失整体回滚并报 `100200`）。`adminInitialPassword` 只在**新建自然人**时可能非空：投递通道启用且投递成功时该字段为空、由 `delivered=true` 表达；通道未启用/投递失败时回退为回显明文。命中已存在自然人时沿用其原密码、不回显凭据（可改用重置内置管理员密码接口兜底）。该管理员首次登录强制改密：`/oidc/login` 返回 `requiresPasswordChange=true`。详见 [system-design.md](system-design.md) §5.8。

### 5.4 控制台 Host 绑定（console-bindings）

`iam_console_binding` 是 Host → 租户/issuer/client/audience/redirect 的**路由事实源**，`/config.json`、`/v1/auth`、`/v1/tenant`、back-channel 都读同一份绑定（运行期解析见 §2.3）：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/platform/console-bindings` | binding 分页。过滤 `host`/`tenantId`/`kind`/`status`；每行 `{id, host, tenantId, issuer, clientId, audience, redirectUri, kind, status, createdAt, updatedAt}` |
| POST | `/v1/platform/console-bindings/{bindingID}/enable` | 启用 binding。前置：租户必须 `active`（否则 `101208`）、`issuer` 非空且**等于** `tenant.issuer`（否则 `101211`）、`clientId` 非空（否则 `101211`）；已启用时幂等成功。更新失败报 `101205` |
| POST | `/v1/platform/console-bindings/{bindingID}/disable` | 停用 binding（可恢复，无前置校验）。offboard 会自动调用 |

> - 没有 create / delete 接口：binding 行由初始化引导（`kind=platform`）与建租/primary activate（`kind=tenant`）产生，删除走 offboard 的 `disable` + 软删；
> - `kind` 三值 `platform`（平台控制台）/ `tenant`（D 租户控制台）/ `central`；`status` 三值 `draft`（建租中，不对外）/ `enable`（可用）/ `disable`（停用可恢复）；
> - 唯一性 `(host, kind)`：同一个 Host 可同时存在 platform 与 tenant 两行，用于同源双控制台；
> - `tenantId` 是真实租户 id（平台行 = 平台租户 id，不是字面量 `platform`）；
> - 错误码：列表失败 `101202`、读单行失败 `101206`、行不存在 `101203`、更新失败 `101205`、租户不可用 `101208`、issuer/client 不一致 `101211`。

### 5.5 租户应用订阅

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/platform/tenant-applications` | 开通租户-应用（**必带 `tenantID`** 指定归属租户；同租户同应用重复订阅报 `100747`，租户不存在报 `100205`，应用不存在报 `100735`），响应 `{tenantAppID}` |
| GET | `/v1/platform/tenant-applications` | 租户应用分页（`tenantID` 按归属租户筛选、留空＝全部租户；`status` 筛选状态）。每行含 `tenantName`/`appName`/`appSource`（判定内置订阅）与 `grantedUserCount`（int64，该租户下已准入本应用且 `user_application.status=enable` 的成员数——订阅一旦停用/删除这些成员即失去访问，作为停用/删除确认文案的影响人数） |
| GET | `/v1/platform/tenant-applications/{tenantAppID}` | 详情 |
| PUT | `/v1/platform/tenant-applications/{tenantAppID}` | 更新（只改 `status`） |
| DELETE | `/v1/platform/tenant-applications/{tenantAppID}` | 删除订阅（订阅不存在报 `100745`；**订阅的是内置应用（`appSource=builtin`）时禁删报 `100756`**——内置订阅删除后对应控制台失去菜单，下线请改 `status=disable`） |

> 平台侧跨租户运维：归属租户来自 `tenantID`/资源本身，不校验 ctx 租户，与 `/v1/platform/tenants` 同一信任模型。

### 5.6 应用与客户端（OIDC 配置）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/platform/applications` | 创建应用（`code` 为下划线连接：小写字母开头，仅含小写字母/数字/下划线，如 `my_app`；非法编码报 `100748`。可选 `roleTemplate`：**应用角色模板** `[{code,name}]`，即本应用对外的跨系统授权契约值（下游策略名取值），开通本应用的租户会自动获得这些角色；`code` 形状非法/模板内重复/名称为空或超长/占用产品锚点编码报 `100765`） |
| GET | `/v1/platform/applications` | 应用分页 |
| GET/PUT/DELETE | `/v1/platform/applications/{appID}` | 应用详情/更新/删除（内置应用 `source=builtin` 禁删报 `100746`；其编码只读报 `100749`——控制台菜单入口按它定位，改名即失去侧边栏。自建应用可改编码，非法值报 `100748`。`roleTemplate` 传 `null` 不修改、传 `[]` 清空、传值全量替换（全量语义见下）；形状非法报 `100765`） |
| POST | `/v1/platform/application-clients` | 创建 OAuth 客户端（`code` 即 `client_id`，创建时必填；`issuer` 取请求上下文的 issuer、不信任 body） |
| GET | `/v1/platform/application-clients` | 客户端分页 |
| GET/PUT/DELETE | `/v1/platform/application-clients/{applicationClientID}` | 详情/更新/删除（内置客户端 `source=builtin`——含三个内置控制台 client——禁删报 `100820`，其编码只读报 `100823`（`client_id` 被控制台与网关按值引用）；其 `tokenEndpointAuthMethod` 与 `requirePKCE` 不可改，报 `100825`——内置控制台是浏览器公共客户端，必须保持 `none`；公共客户端恒强制 PKCE（S256），机密客户端按 `requirePKCE` 策略（默认 enable，可显式 disable）。`tokenEndpointAuthMethod` 非法值报 `100824`，**留空表示不修改**。`issuer` 在整个更新路径上都不写，事实上不可变） |
| GET/POST | `/v1/platform/application-clients/{applicationClientID}/secrets` | 密钥列表/创建（**公共客户端 `token_endpoint_auth_method=none` 不得创建密钥**，报 `100826`：其代码会下发给用户、无法保密凭据（[sso-oidc-concepts.md](sso-oidc-concepts.md) §3.6），且令牌端点不会向其索取认证） |
| DELETE | `/v1/platform/application-clients/{applicationClientID}/secrets/{secretID}` | 删除密钥 |

> 客户端唯一键是 **`(issuer, code)`**（不是全局 `code`）：同一 `code` 可在不同 issuer 下并存（如内置 `tenant_admin_web` 绑平台 issuer，D 控制台的 `tenant_console` 绑 D issuer）。

> **自定义登录页地址（`loginPageURL`，POST/PUT 可写；详情回显）**：空串 = 使用统一登录页。非空必须是 HTTPS 绝对 URL（无 query / fragment / userinfo，≤2048；**dev 或 loopback host 允许 http**），且 origin 与某条已登记的 `redirect_uris` 相同（生产 HTTPS；**不含 `allowedOrigins`**）；非法报 `100827`。内置客户端拒写，报 `100828`。写它即平台授权该 origin 收口令；`/oidc/sso-login` 会在需要重新认证时按该 client 解析并 302 到它。跨源时该 origin 还必须显式列在 `oidc.corsAllowOrigins` 里（否则回落统一登录页）。详见 [application-integration-guide.md](application-integration-guide.md) §13。
>
> **无应用准入提示页地址（`noAppAccessPageURL`，POST/PUT 可写；详情回显）**：空串 = 平台默认 403 静态页（`noAppAccessHTML`）。写路径规则与 `loginPageURL` 同款（HTTPS 绝对 URL、无 query / fragment / userinfo、≤2048、dev 或 loopback host 允许 http、origin 须与某条已登记的 `redirect_uris` 同源、**不含 `allowedOrigins`**、**不得用 `post_logout_redirect_uris` 当授权依据**）；非法报 `100829`，内置客户端拒写报 `100843`。`/oidc/sso-login` 的「无应用准入」分支（`ErrSilentLoginNoAppAccess`）在该 client 配了它且运行期校验通过时 302 到 `noAppAccessPageURL?error=no_app_access`（**唯一查询参数，固定常量**；不带 authRequestID / client_id / state；带 `Referrer-Policy: no-referrer`），否则回落原 HTTP 403 静态页。跨源须显式列 `oidc.corsAllowOrigins`。详见 [application-integration-guide.md](application-integration-guide.md) §13.6。
>
> **登出落地页地址（`loggedOutPageURL`，POST/PUT 可写；详情回显）**：空串 = 原默认落地（`/oidc/logged-out` → 统一登录页）。写路径规则与 `loginPageURL` 同款；非法报 `100844`，内置客户端拒写报 `100845`。`/oidc/end_session` 的**默认登出路径**（未显式提供 `post_logout_redirect_uri`）上，有 OP 验签过的 `id_token_hint`（`azp` == client）且该 client 配置有效 → 302 到它（**无参数、不透传 state**）；**显式 `post_logout_redirect_uri` 永远优先**（保留 state），非法时保留 OP 原错误响应（不回退自定义页）；直接访问 `/oidc/logged-out` 永远统一登录页。跨源须显式列 `oidc.corsAllowOrigins`。三列（`loginPageURL` / `noAppAccessPageURL` / `loggedOutPageURL`）**互相独立、无隐式 fallback**。详见 [application-integration-guide.md](application-integration-guide.md) §13.7。
>
> **`roleTemplate` 的全量语义（撤权操作）**：模板是应用契约角色的**单一事实源**，更新即全量替换——
> 新增的编码会在**所有已开通该应用的租户**里物化出新角色（`source=builtin`、`admin_type=normal`，租户侧只读）；
> 名称变化会同步回写；**从模板移除的编码会连同该角色在各租户的成员授权（`user_role`）与菜单授权（`role_menu`）
> 一并删除**，且不可从控制台恢复（只能重新加回模板并要求租户重新授权）——平台控制台提交前二次确认，
> 直接调 API 的一方需自行确认。若某租户存在同码的**自建**角色，同步只告警跳过、不接管。
> 约束：≤64 项、`code` 形状同角色编码（`^[a-z][a-z0-9_]*$`）且模板内唯一、`name` 非空且 ≤128 字符、
> 不得使用产品锚点编码（`platform_admin`/`tenant_admin`），违反报 `100765`。

### 5.7 域名

> 平台端不提供 API 资源之外的机器凭据接口：API 资源目录由平台端 `/v1/platform/api-resources` 维护（见 §5.11）；服务账号凭据与 scope 的创建/吊销/授权统一在租户自服务 `/v1/tenant/machine-users/{machineUserID}/credentials*` 与 `/scopes`（见 §6）。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/platform/domains` | 创建域名（`{tenantId, domain, domainRole, domainUsage, targetDomain?, verificationMethod?}`，`tenantId`/`domain`/`domainRole`/`domainUsage` 均必填）：落库恒为 `status=draft`、`verificationMethod` 缺省 `manual`。`domainRole` ∈ `primary`/`alias`/`discovery`（否则 `101213`；`branded` 为预留角色、无写入路径）；`domainUsage` ∈ `login`/`email`/`both`（否则 `101212`）。**角色×用途约束**：`discovery`（纯邮箱域发现）必须 `usage=email`、禁设 `targetDomain`、不发 binding、不派生 issuer；`usage=email` 只允许 `discovery`；`primary` 必须 `login`/`both`；`alias` 必须带 `targetDomain` 且能解析为**同租户 primary** 行（否则 `101211`）。**C3 归属（建域即占用 host）**：按历史归属账本判定，曾发布给其他租户的 host 报 `101214`、归属冻结（历史不明/冲突）报 `101215`；从未发布允许首次登记。`domain`/`targetDomain` 传**裸 host**：入库只做 trim + 小写，不剥离 scheme/端口/路径。响应 `{id}` |
| GET | `/v1/platform/domains` | 域名分页（`tenantId`/`domain`/`status`/`domainRole`/`domainUsage` 过滤） |
| GET | `/v1/platform/domains/{domainID}` | 域名详情（`{id, tenantId, domain, domainRole, domainUsage, targetDomainId, status, verificationMethod, verifiedAt, tlsReadyAt, retiredAt, releasedAt, retireReason, releaseApproval, createdAt, updatedAt}`） |
| DELETE | `/v1/platform/domains/{domainID}` | 取消/删除（`draft`/`verified`/`tls_ready` → `released`，不发审批单）；有未 `released` 的 alias 引用时拒绝（`101209`）；`active`/`disabled`/`retired` 不走此路径（alias 先 `disable`、primary 走 offboard，退役后的释放走 `release`） |
| POST | `/v1/platform/domains/{domainID}/verify` | 域控证明 `draft → verified`（`{method?, token?}`） |
| POST | `/v1/platform/domains/{domainID}/tls-ready` | 证书就绪 `verified → tls_ready`（`{certRef?}`） |
| POST | `/v1/platform/domains/{domainID}/activate` | 激活（见下表三路分派） |
| POST | `/v1/platform/domains/{domainID}/switch-primary` | **原子切换租户主域**（v3 §5.9 S11 / 闸门③，入参仅 path `domainID`、无 body）：把目标 `tls_ready` primary 切成当前主域，**同事务**降旧 primary（`active→disabled`，退出签发、进入旧 issuer 只读验签窗口）→ 升新（`tls_ready→active`）→ 重指向全部登录 alias → 切 `tenant.issuer` → 旧 Host binding 置 `disable`、新 Host binding 置 `enable`（若存在）→ 写新域 C3 归属 → `domain_epoch + 1`。前置：目标为 primary 且 `tls_ready`、有 5 分钟内当前代次的就绪回执、新 host/issuer 的 C3 归属允许本租户（曾发布给他人则拒）。当前无 active primary 报 `101212`、目标未就绪报 `101212`；响应 `{domainId}`。**不提供 demotePrimary**（降主域只发生在切换事务内） |
| POST | `/v1/platform/domains/{domainID}/disable` | 停用（仅 alias `active → disabled`；**primary 不允许直接 disable**，只能走 offboard） |
| POST | `/v1/platform/domains/{domainID}/enable` | 恢复（仅 alias `disabled → active`，target 必须 active） |
| POST | `/v1/platform/domains/{domainID}/retire` | 退役（`{reason?}`，写 `retired_at`/`retire_reason`） |
| POST | `/v1/platform/domains/{domainID}/release` | 正式释放 `retired → released`（满 90 天 + `{approvalTicket}`） |

**动作端点的允许转移**（其余组合一律 `101212`）：

| 动作 | 允许的转移 | 附加前置 |
|---|---|---|
| `verify` | `draft → verified` | — |
| `tls-ready` | `verified → tls_ready` | — |
| `activate`（primary） | `tls_ready → active` | 租户为 `provisioning`/`active`；无其它 active primary；`usage` 为 `login`/`both`；成功后同事务置租户 `active` + 写派生 issuer + `domain_epoch + 1`，并创建 D 控制台 client、回填 tenant binding |
| `activate`（alias，`login`/`both`） | `tls_ready → active` | target 必须是同租户 active primary；`domain_epoch + 1` |
| `activate`（discovery，纯邮箱域） | `verified → active`（**跳过 `tls_ready`**） | `domain_role=discovery` 且 `usage=email`；只登记用于邮箱域发现，不接 HTTP、不派生 issuer、不发 binding |
| `switch-primary` | 目标 primary `tls_ready → active`，且原 active primary `active → disabled`（同一事务降旧升新） | 目标为 primary 且 `tls_ready`；有 5 分钟内当前代次就绪回执；新 host/issuer 的 C3 归属允许本租户；当前须已有一个 active primary（否则 `101212`） |
| `disable` | alias `active → disabled` | primary 一律拒绝 |
| `enable` | alias `disabled → active` | target 必须 active |
| `retire` | primary `disabled → retired`；alias `active`/`disabled` → `retired` | primary 退役要求租户已 `suspended`；primary 退役级联其 alias → `disabled` |
| `release` | `retired → released` | `approvalTicket` 非空且 `retired_at` 起满 90 天；primary 还要求租户 `suspended` |

> 动作端点响应为 `{domainId}`（新状态请重取详情）；`release` 的 `approvalTicket` 必填，原样写入 `release_approval`，审批结论由调用方负责。
>
> 域名的 `domain` / `domain_role` / `domain_usage` 创建后不可改（改名 = 退役 + 新登记），**没有通用 PUT**：状态只走动作端点。状态机 7 态：`draft`/`verified`/`tls_ready`/`active`/`disabled`/`retired`/`released`。
>
> **错误码**（`pkg/code` 的 `1012xx` 段）：`101200` 创建失败 / `101201` 删除失败 / `101202` 列表失败 / `101203` 域名不存在 / `101204` 域名已存在 / `101205` 更新失败 / `101206` 详情失败 / `101207` 域名格式非法（host 为空或超过 256 字符）/ `101208` 租户不存在或已挂起 / `101209` 域名保留或不可用 / `101210` 验证失败 / `101211` issuer 或 tier 不匹配（alias 缺 target 或 target 不是同租户 primary）/ `101212` 状态或用途非法 / `101213` 域名角色非法 / `101214` host/issuer 曾被其他租户发布（拒绝跨租户复用）/ `101215` host/issuer 归属冻结（历史不明/冲突）。

### 5.8 身份连接器（平台级全局对象）

> 连接器=「平台信任哪些外部 IdP」的全局配置，与 OAuth 客户端同层，由平台运营端统一管理，**跨租户**（服务端 `dbclient.CrossTenantContext`）。一次认证可进入多租户；`defaultTenantID` 仅表示「自动创建用户默认落租户」，非归属边界。运行时 authorize/callback 仍在 auth（见 §4.3）。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/platform/connectors` | 创建连接器（`defaultTenantID` 可选；`allowAutoCreateUser=enable` 时必填且须为存在租户） |
| GET | `/v1/platform/connectors` | 连接器分页列表（返回 `defaultTenantID`/`defaultTenantName`/`createdAt`/`updatedAt`；按 `defaultTenantID`/`protocol`/`provider`/`status`/`name`/`displayName` 过滤） |
| GET | `/v1/platform/connector-factories` | 连接器工厂列表（支持的协议/提供商） |
| GET | `/v1/platform/connectors/{connectorID}` | 连接器详情（config.clientSecret 脱敏） |
| PUT | `/v1/platform/connectors/{connectorID}` | 更新连接器（`defaultTenantID` 可改，不影响已建用户；secret 回传掩码/空串表示保留原值） |
| DELETE | `/v1/platform/connectors/{connectorID}` | 删除连接器 |

错误码：`100920` 创建失败 / `100921` 删除失败 / `100922` 修改失败 / `100923` 查看详情失败 / `100924` 查看列表失败 / `100925` 连接器不存在 / `100926` 请指定有效的默认落租户。

### 5.9 运行时设置（settings）

「系统设置」页面维护**运行时可按参数**：落库单表、**保存即生效、无需重启**（限流参数下一请求内生效）。分组白名单由服务端声明（`notify` 通知渠道、`security.login` 登录安全），前端通过分组元数据接口渲染下拉与说明，新增一类运行时配置只改服务端。参数口径与投递语义见 [configuration-reference.md](configuration-reference.md) §9.3。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/platform/settings` | 创建配置项（同 `group`+`key` upsert）：`{group, key, value, valueType?, encrypted?, status?, description?}`，分组必须在白名单内 |
| GET | `/v1/platform/settings` | 配置项分页（`group`/`key`/`valueType`/`status` 过滤） |
| GET | `/v1/platform/settings/groups` | 分组元数据列表（`{list:[{group, description}]}`） |
| GET | `/v1/platform/settings/{settingID}` | 配置项详情 |
| PUT | `/v1/platform/settings/{settingID}` | 局部更新（零值字段不更新） |
| PATCH | `/v1/platform/settings/{settingID}/status` | 启停（`{status}`：`enabled`/`disabled`） |
| DELETE | `/v1/platform/settings/{settingID}` | 删除配置项 |

> 敏感项出参 `value` 为掩码 `******`，回存该掩码表示「不修改原值」；每行还回显 `encryptionMode`（`plain`/`encrypted`）。

### 5.10 审计日志

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/platform/audit-logs` | 审计日志分页（只读）。**平台视角跨租户**：`tenantID` 留空＝不限租户，非空＝只看该租户。过滤维度 `tenantID`/`actorPersonID`/`action`/`result`/`startTime`/`endTime`（秒级时间戳；`startTime` 留空默认**近 7 天**、`endTime` 留空不设上界）；`action`/`result` 非法值报 `108002`（不静默返回空集）；`pageSize` 上限 **100**（超出按 100 截断）、缺省 20，`page<=0` 归一为 1；固定 `ORDER BY created_at DESC, id DESC`。查询失败报 `108001` |

---

### 5.11 API 资源（平台管理）

API 资源 = OAuth `resource` / `aud` 的目录（`iam_api_resource`）。`audience` 全局唯一（**含软删行**，软删也不释放）、大小写敏感；`audience` 与 `app_id` 创建后**不可改**。`app_id=''` 表示 app-less 资源（只做 scope 授权，不经应用准入）；**平台 API 不得创建 app-less 资源**（`app_id=''` 只能由内置种子写入：`rpapi`、`iam_exchange`）。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/platform/api-resources` | API 资源列表（平台管理员；可选过滤 `name`（模糊）/ `status`（enable/disable）） |
| POST | `/v1/platform/api-resources` | 创建 API 资源：`{name, audience, appID, status?}`；**`appID` 必填且非空**（不能创建 app-less 资源）；`audience` 全局唯一 |
| PUT | `/v1/platform/api-resources/{apiResourceID}` | 更新 API 资源（`name`/`status` 可改；`audience`、`appID` 不可改） |

---

## 6. 租户自服务端点（/v1/tenant/*）

> 前缀 `tenant`：`/v1/tenant/...`。全部需 Bearer 令牌（租户成员视角，tenant_id 取自令牌）。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/tenant/users` | 租户**真实用户**（member）分页（?keyword= 姓名/用户名/邮箱/手机，?status=active/suspended 枚举筛选，含主部门/角色数） |
| POST | `/v1/tenant/users` | 创建租户真实用户（姓名/主部门 primaryDepartmentID/邮箱/手机；**不含密码**：服务端生成临时密码，响应 `initialPassword` 仅此一次返回；**姓名即自然人信息**：无匹配 person 则按姓名创建，命中 email/phone 复用——复用时密码不变、`initialPassword` 为空；部门归属同事务建立：primaryDepartmentID 单值主部门 + secondaryDepartmentIDs/leaderDepartmentIDs 可选） |
| GET | `/v1/tenant/users/{userID}` | 用户详情（基础信息 + 部门归属 + 角色） |
| PATCH | `/v1/tenant/users/{userID}` | 局部更新（姓名/头像/状态 + primaryDepartmentID 换主部门不可清空 + secondaryDepartmentIDs/leaderDepartmentIDs 全量替换，nil=不变） |
| POST | `/v1/tenant/users/{userID}/reset-password` | 重置密码（无入参，仅 `user_type=member`）：服务端生成临时密码写入关联 person，响应 `initialPassword` 仅此一次返回，并撤销该成员全部会话 |
| GET | `/v1/tenant/users/{userID}/roles` | 用户已分配角色（用户侧授权入口；服务账号走 `/machine-users`） |
| PUT | `/v1/tenant/users/{userID}/roles` | 全量替换用户角色（写角色会在同事务**自动补**该应用下的准入，`source=role`；撤销角色**不**回撤准入） |
| GET | `/v1/tenant/users/{userID}/applications` | 成员的应用准入清单（`list[]` 含 `appID`/`code`/`name`/`appStatus`/`subscribed`/`granted`/`status`/`source`/`roleCount`/`updatedAt`；是「本租户订阅行 ∪ 该成员准入行」的并集；需系统管理能力；查询失败报 `100785`）；明细见本节末「应用准入（准入层）端点明细」 |
| PUT | `/v1/tenant/users/{userID}/applications` | 全量替换成员的应用准入集合（`appIDs` 为必填指针语义，`[]`＝清空全部准入；集合外原本 `enable` 的准入置 `disable`，并在**同一事务**内级联软删该应用下的 `user_role`（不变式 I2）；未订阅报 `100786`、撤销最后一个内置管理员的准入被拒报 `100787`、其他失败报 `100784`；`data` 为字符串；需系统管理能力） |
| GET | `/v1/tenant/users/{userID}/identities` | 用户已绑定的第三方身份列表（身份按 person 归属，借道"该 person 在本租户有 user"做可见性校验） |
| POST | `/v1/tenant/users/{userID}/identities` | 绑定第三方身份 {issuer, identityID, detail?}（租户取自登录上下文，不传 tenantID；同 issuer+identityID 全局唯一） |
| DELETE | `/v1/tenant/users/{userID}/identities/{identityID}` | 解绑第三方身份 |
| GET | `/v1/tenant/users/{userID}/login-logs` | 用户登录日志（只读，租户 + 用户双重过滤） |
| GET | `/v1/tenant/machine-users` | 服务账号分页（?name=&status=active/suspended 枚举筛选，含 primaryDepartmentID/primaryDepartmentName；服务账号=租户内机器主体 user_type=machine，不可登录/无自然人/不可任部门负责人，作为角色主体与凭据归属；OAuth client `client_id=sa_<iam_user.id>`） |
| POST | `/v1/tenant/machine-users` | 创建服务账号 {name,description,primaryDepartmentID(主部门,单值,必传),secondaryDepartmentIDs?(参与部门)}（需系统管理能力 super） |
| GET | `/v1/tenant/machine-users/{machineUserID}` | 服务账号详情（部门归属 departments + 已授权角色 + `clientID`） |
| PUT | `/v1/tenant/machine-users/{machineUserID}` | 更新服务账号（名称/描述 + primaryDepartmentID? 换主部门不可清空 + secondaryDepartmentIDs? 参与部门全量替换,nil=不变） |
| PATCH | `/v1/tenant/machine-users/{machineUserID}` | 挂起/启用（{status}：active/suspended；挂起后**新 token 请求被拒** `invalid_client`，已签发 token 到 `exp` 前仍有效（≤900s 窗口）） |
| DELETE | `/v1/tenant/machine-users/{machineUserID}` | 删除服务账号：**存在未撤销且未过期凭据时拒绝**（沿用删除守卫错误码，文案「仍有有效凭据」）；仅当全部凭据都已撤销/过期才允许，并在**同一事务**内软删凭据、角色关系、部门关系与用户 |
| GET | `/v1/tenant/machine-users/{machineUserID}/roles` | 服务账号已分配角色 |
| PUT | `/v1/tenant/machine-users/{machineUserID}/roles` | 全量替换服务账号角色（**禁止授予 admin_type=admin 的管理员类型角色**） |
| POST | `/v1/tenant/machine-users/{machineUserID}/credentials` | 创建服务账号凭据（需系统管理能力）：`{name, type, expiresAt?, publicKeyJWK?, keyAlgorithm?}`。`type=client_secret` 时服务端生成 32 字节随机 secret，响应**仅本次**回 `credentialID`、`clientID`、`name`、`type`、`secret`（仅 client_secret）、`secretPrefix`、`keyAlgorithm`、`expiresAt`；`type=public_key` 时入参带公开 JWK 且 `keyAlgorithm` 必填（`RS256`/`ES256`，若 JWK 自带 `alg` 必须一致），拒绝全部私钥成员（`d,p,q,dp,dq,qi,oth,k`）；`expiresAt` 缺省 `now+90d`、超过 `now+365d` 拒绝；成功响应 `Cache-Control: no-store` |
| GET | `/v1/tenant/machine-users/{machineUserID}/credentials` | 凭据列表（需系统管理能力）：`credentialID`、`serviceAccountID`、`name`、`type`、`secretPrefix`、`publicKeyFingerprint`、`keyAlgorithm`、`lastUsedAt`、`expiresAt`、`revokedAt`、`createdAt`、`updatedAt`；不返回 secret/hash |
| POST | `/v1/tenant/machine-users/{machineUserID}/credentials/{credentialID}/revoke` | 撤销凭据（需系统管理能力）：幂等置 `revoked_at=now`；已撤销再次调用仍成功；不删行（保留审计） |
| GET | `/v1/tenant/machine-users/{machineUserID}/scopes` | 服务账号 scope 授权（需系统管理能力）：返回 `[{resourceID, name, audience, appID, appName, scopes[]}]` |
| PUT | `/v1/tenant/machine-users/{machineUserID}/scopes` | 全量替换该服务账号的 scope 授权（需系统管理能力）：`{grants:[{resourceID, scopes:[...]}]}`；校验资源启用与 scope 语法；空 `scopes` 等价于不授该资源；事务内先 `SELECT ... FOR UPDATE` 锁该服务账号的 `iam_user` 行，再物理 `DELETE` 旧授权并 `INSERT` 新集合（无 tombstone） |
| GET | `/v1/tenant/api-resources` | 读可授权资源目录（启用资源；app-bound 只展示本租户订阅且可用的应用；app-less 只包含内置租户域资源） |
| POST | `/v1/tenant/invites` | 生成租户加入邀请（返回邀请码，供通道 B 使用） |
| GET | `/v1/tenant/invites` | 邀请分页 |
| DELETE | `/v1/tenant/invites/{inviteID}` | 撤销邀请 |
| GET | `/v1/tenant/applications` | 当前租户订阅且启用的应用列表（角色归属 / 菜单授权 / 应用准入的应用选项，含系统内置应用；响应 `dtotenant.TenantApplicationsResp`，`list[]` 每行 `appID`/`code`/`name`） |
| GET | `/v1/tenant/applications/owned` | 归属当前租户的应用列表（`owner_type=tenant` ∧ `owner_tenant_id=当前租户`，即"我拥有的应用"）——供菜单管理页的应用选择器；需系统管理能力。与上面的 `/applications`（订阅口径，供准入/角色）刻意区分 |
| POST | `/v1/tenant/applications/{appID}/menus` | 创建归属应用菜单（`appID` 仅来自路径，body 不含；**仅应用归属租户的系统管理员**可写，非归属报 `100606`；`app_id` 落库取归属校验得到的权威值） |
| GET | `/v1/tenant/applications/{appID}/menus/tree` | 归属应用菜单树（管理视图，非归属报 `100606`） |
| GET/PUT/DELETE | `/v1/tenant/applications/{appID}/menus/{menuID}` | 菜单详情/更新/删除（**更新禁改 `app_id`**；**删除级联整棵子树**并在同事务内用 `CrossTenantContext` 级联解绑全租户 `role_menu`；`menuID` 必须属于 `appID`，跨应用报 `100605`；非归属报 `100606`） |
| GET | `/v1/tenant/applications/{appID}/users` | 应用视角：被准入使用该应用的成员列表（`list[]` + `total`，仅返回该应用下 `user_application.status=enable` 的准入行；含服务账号；需系统管理能力；`appID` 不存在报 `100735`）；明细见本节末「应用准入（准入层）端点明细」 |
| POST | `/v1/tenant/roles` | 创建角色（**appID 必选**，角色从属于已订阅应用，名称应用内唯一；**请求体不含 `code`**——跨系统授权契约值只能由应用角色模板下发，自建角色编码恒为空串、不进入 OIDC `groups` 声明，见 [system-design.md](system-design.md) §5.4。重名报 `100700`） |
| GET | `/v1/tenant/roles` | 角色分页（?appID=&keyword=&unassigned=，含成员数/菜单数/所属应用名/编码；`keyword` 同时模糊匹配名称与编码；`unassigned=true` 只查未归属应用的系统角色，供角色授权下拉按名称服务端搜索） |
| GET | `/v1/tenant/roles/{roleID}` | 角色详情（含 `code`：模板角色/产品锚点非空，自建角色为空串） |
| PUT | `/v1/tenant/roles/{roleID}` | 更新角色（**仅自建角色，且只改名称/描述**：重名报 `100702`；请求体同样不含 `code`。**内置角色（应用角色模板物化 + 产品锚点）整体只读**，报 `100709`） |
| DELETE | `/v1/tenant/roles/{roleID}` | 删除角色（级联清理成员/菜单关联；**内置角色禁止删除**，报 `100706`） |
| GET | `/v1/tenant/roles/{roleID}/menus` | 角色菜单授权回显（**所属应用的菜单树** + 已授权ID，角色侧授权入口） |
| PUT | `/v1/tenant/roles/{roleID}/menus` | 全量替换角色菜单授权 |
| POST | `/v1/tenant/departments` | 创建部门节点 |
| GET | `/v1/tenant/departments/tree` | 部门树（全量，前端自行组树） |
| GET | `/v1/tenant/departments/{departmentID}/children` | 子节点分页（懒加载；含 each 节点 hasChildren） |
| PUT | `/v1/tenant/departments/{departmentID}` | 更新节点（改 parentID 即移动，含面包屑祖先链校验） |
| PATCH | `/v1/tenant/departments/{departmentID}` | 更新状态（启停用） |
| DELETE | `/v1/tenant/departments/{departmentID}` | 删除节点（有子/成员需 ?cascade=1） |
| GET | `/v1/tenant/departments/{departmentID}/users` | 节点成员分页（?relationType=&keyword=，含用户基础信息；relationType: primary/secondary/leader） |
| POST | `/v1/tenant/departments/{departmentID}/users` | 添加成员关系 {userID, relationType}（primary 每用户至多 1 行） |
| PUT | `/v1/tenant/departments/{departmentID}/users/{userID}` | 更新成员关系（relationType） |
| DELETE | `/v1/tenant/departments/{departmentID}/users/{userID}` | 移除成员关系 |
| GET | `/v1/tenant/menus/tree` | 租户动态菜单树 |

**应用准入（准入层）端点明细**：三层语义为 **订阅**（租户层 `tenant_application`：租户是否开通该应用）→ **准入**（`user_application`：用户是否被准入某应用，**唯一准入事实源**）→ **授权**（应用内角色 / 菜单 `user_role`/`role_menu`）。判定式「可用 ⟺ `application.status=enable` ∧ `tenant_application.status=enable` ∧ `user_application.status=enable`」的**唯一实现**在 `pkg/core/application` 的 `Usable`（表达式）/ `CheckUsable`（点查）。下列三个端点均需系统管理能力（与 `/v1/tenant/users/{userID}/roles` 同口径）；其中成员视角的 `{userID}` 仅支持真实用户（`user_type=machine` 走 `/machine-users`，报 `100841`）。

**`GET /v1/tenant/users/{userID}/applications`**（无查询参数与请求体，`userID` 取自 path）→ `dtotenant.UserApplicationsListResp`，`list[]` 每行：

| 字段 | 类型 | 含义 |
|---|---|---|
| `appID` | string | 应用 ID |
| `code` | string | 应用编码 |
| `name` | string | 应用名称 |
| `appStatus` | string | 应用自身启停状态（`enable`/`disable`） |
| `subscribed` | bool | 本租户是否**订阅且启用**该应用（订阅上界） |
| `granted` | bool | 该成员是否**已准入且启用**（准入门槛） |
| `status` | string | 该成员的准入状态（`enable`/`disable`；**无准入行为空串**） |
| `source` | string | 准入来源（`manual`/`role`/`provision`；**无准入行为空串**） |
| `roleCount` | int64 | 该成员在此应用下的角色数（撤销二次确认文案用） |
| `updatedAt` | int64 | 秒级时间戳；**无准入行时取订阅行时间** |

清单是「本租户订阅行 ∪ 该成员准入行」的**并集**——含未准入的订阅应用，供 UI 呈现全集与选中态；仅有准入行而订阅已被停用/删除的应用同样如实返回。查询失败报 `100785`。

**`PUT /v1/tenant/users/{userID}/applications`**：请求体 `dtotenant.UserApplicationsUpdateReq`，唯一字段 `appIDs`（`[]string`，**必填指针语义**：字段缺失或传 `null` 报参数错误，传 `[]` 是合法的「清空全部准入」）。语义为**全量替换**：集合内 upsert 为 `enable`（`source=manual`）；**集合外且原本 `enable` 的应用置 `status=disable`（保留行）**，并在**同一事务内级联软删该应用下的 `user_role`**（不变式 I2：单向级联，只删被撤销应用的角色绑定，其他应用与角色行本身不动）；目标集合中任一应用「不存在 / 已停用 / 本租户未订阅」时整体拒绝报 `100786`（订阅是准入的上界），且预检先于写库、失败零写入。响应 `data` 为字符串（成功文案）；更新失败（含事务与系统错误兜底）报 `100784`；命中防自锁报 `100787`。相关不变式：写角色在同事务**自动补准入**（I1，`source=role`）而撤销角色**不**回撤准入；取消订阅**不**级联删除准入行（I3，重新订阅即恢复）；门禁只作用于人类令牌（I4，服务账号机器令牌通道豁免）。

**`GET /v1/tenant/applications/{appID}/users`**（`appID` 取自 path）→ `dtotenant.ApplicationUsersListResp`（`list[]` + `total`，**无分页，`total` 即本次返回条数**）：应用视角的**被准入成员**列表，**仅返回该应用下 `user_application.status=enable` 的成员**（含服务账号；不要求订阅当前仍启用）。`list[]` 每行：

| 字段 | 类型 | 含义 |
|---|---|---|
| `userID` | string | 成员 ID（`user.id`） |
| `userType` | string | `member`（真实用户）/ `machine`（服务账号） |
| `name` | string | 租户内姓名 / 服务账号名称 |
| `username` | string | 全局用户名（服务账号恒为空串） |
| `primaryEmail` | string | 主要邮箱（服务账号恒为空串） |
| `status` | string | 成员状态（`active`/`suspended`），仅展示用 |
| `source` | string | 准入来源（`manual`/`role`/`provision`） |
| `roleCount` | int64 | 该成员在此应用下的角色数 |
| `updatedAt` | int64 | 准入行更新时间（秒级时间戳） |

`appID` 不存在报 `100735`；查询失败报 `100785`。

**准入相关错误码**（`pkg/code` 的 `1007xx` 段）：`100784` 应用准入更新失败、`100785` 应用准入清单查询失败、`100786` 应用未订阅（不满足订阅上界）、`100787` 不可撤销最后一个内置管理员的准入（防自锁，不变式 I5）。

---

## 7. 路由规范摘要

规则化混合风格（REST 资源式为主 + 显式动作式补充），三条硬规则：

1. **R1 资源 CRUD → REST**：`/{版本}/{服务标识}/{资源}[/{id}[/{子资源}]]`；
2. **R2 业务动作 → 动作子路径**：`POST /资源/{id}/动作`（如 `/machine-users/{machineUserID}/credentials/{credentialID}/revoke`、`/domains/{domainID}/activate`、`/console-bindings/{bindingID}/enable`）；认证/会话类动作挂 `/v1/auth` 动作段（`joinTenant`/`logout`/`logoutAll`/`userinfo`；自助注册不在业务路由，收口在 `/oidc/registerPerson` + `/oidc/createTenant`）；
3. **R3 标准协议 → 专用前缀**：`/oidc/*`（含 back-channel logout）、**初始化引导 `/install/*`**（自举入口，见 §9）不走业务路由规范。

| 规范 | 说明 |
|---|---|
| 资源命名 | 复数 + kebab-case（`application-clients`、`machine-users`、`api-resources`、`console-bindings`），禁驼峰 |
| 方法语义 | GET 查询 / POST 创建与动作 / PUT 全量更新与批量授权 / PATCH 局部更新 / DELETE 删除 |
| 关联建模 | 从属资源用子资源（`/users/{userID}/identities`）；多对多用双端视角 + `PUT` 全量替换（`/users/{userID}/roles` ↔ `/roles/{roleID}/menus`） |
| 层级限制 | 集合层级 ≤ 3（路径段 ≤ 6） |
| 当前用户 | `/v1/auth/me`、`/v1/auth/me/tenants`、`/v1/auth/me/sessions` |

---

## 8. 应用目录端点（/v1/rp/directory/*）

> 由 `pkg/appassembly` 的 `DomainDirectory` 域提供，`gateway`（:8100）全量挂载时经 `app.MountDirectory` 按 `rp` 前缀挂出；服务标识段为 `rp`，完整前缀 `/v1/rp`。
> 这是给**外部应用（RP）**用的只读目录接口（后台展示取姓名/部门/角色），**不提供任何写操作**。
> 客户端实现见 `sdk/rp/directory`（TTL 缓存 / ETag 304 / 批量 / single-flight），接入说明见 [sdk/README.md](../../sdk/README.md) §4。

### 8.1 鉴权与状态码契约

鉴权链是目录域**自己的一条**，刻意不复用 auth 的宽松链（目录 API 的鉴权缺失会直接变成越权读）：

1. `OIDCAuth`：校验 issuer；并在配置了 `oidc.audiences` 时把 `aud` 收紧到 **目录 API 的 audience**（`gateway` 的 `config.yaml` 中 `oidc.audiences: ["rpapi"]`——外部应用取令牌时 `aud` 即该值；`rpapi` 是内置 app-less API 资源 `iam_api_resource.audience`）；
2. `RequireDirectoryRead`：要求令牌携带 scope `directory.read` **且** `tenant_id` 非空。

**租户作用域一律来自令牌的 `tenant_id`，不接受任何请求参数指定租户**；中间件据此显式声明 ctx 租户作用域，后续实体查询由租户隔离插件按此注入。

| 状态码 | 触发条件 | 响应体 |
|---|---|---|
| 200 | 正常 | 裸 DTO（见 §8.3） |
| 304 | `If-None-Match` 命中当前 `ETag` | 空 |
| 400 | 批量 `ids` 超过 100 | `{code,requestID,msg,data:null}` |
| 401 | 无令牌 / 令牌不可用 / 会话已撤销 | `OIDCAuth` 短路返回 `{"code":401,"msg":"..."}`；`RequireDirectoryRead` 的兜底（未经过 `OIDCAuth`）返回 `{code,requestID,msg,data:null}` |
| 403 | 缺 `directory.read`，或令牌无 `tenant_id` | `{code,requestID,msg,data:null}` |
| 404 | 成员跨租户或不存在 | `{code,requestID,msg,data:null}` |
| 503 | 目录数据不可用（系统错误统一归此档） | `{code,requestID,msg,data:null}` |

> 与 §1.2 的常规业务接口不同：**目录 API 的错误路径以 HTTP 状态码承载语义**（不套"HTTP 200 + 非 0 code"），调用方按 HTTP 状态码分支即可。错误码属 `pkg/code` 的 `1060xx` 段（106003 不存在 / 106004 未认证 / 106005 无权 / 106006 入参非法 / 106007 目录不可用）。

### 8.2 端点总览

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/rp/directory/members/{userID}` | 单个成员摘要；跨租户与不存在都是 404 |
| GET | `/v1/rp/directory/members?ids=a,b,c` | 批量成员摘要；`ids` 逗号分隔（去空白、去空项、去重、保序），**≤100**，超出显式 400 |
| GET | `/v1/rp/directory/departments/tree` | 本租户部门树（**仅 `enable` 节点**） |
| GET | `/v1/rp/directory/roles` | 本租户角色清单；**≤500**，超出置 `truncated:true` |

### 8.3 响应形态：裸 DTO 与 ETag 协商

**成功响应是裸 DTO，不是 `{code,requestID,msg,data}` 信封**。原因是服务端把 `ETag` 算作**序列化后响应体的 sha256**（`"` + `base64url(sha256(body)[:16])` + `"`，用稳定的 `gutil.ToJsonString` 序列化，保证"算哈希的字节"与"发出去的字节"严格同一份）；套信封会让 `requestID` 每次不同、ETag 永不命中，304 也就无从谈起。

每个 200 响应都带：

| 响应头 | 值 | 说明 |
|---|---|---|
| `ETag` | `"<base64url(sha256(body)[:16])>"` | 序列化后响应体的哈希 |
| `Cache-Control` | `private, no-cache` | 带 `Authorization` 的响应显式声明不进共享缓存 |
| `Vary` | `Authorization` | 按令牌维度区分缓存 |

请求带 `If-None-Match` 且与当前 ETag 匹配（支持逗号分隔候选列表与 `W/` 弱前缀，`*` 恒命中）时返回 **304 + 空响应体**——省带宽与反序列化，**不省 DB 查询**（服务端要算哈希必先取数）。

### 8.4 响应结构

**`GET /v1/rp/directory/members/{userID}`** → `Member`：

| 字段 | 类型 | 含义 |
|---|---|---|
| `userID` | string | 租户成员主键（与令牌 `user_id` 同口径） |
| `name` | string | 姓名 |
| `avatar` | string | 头像 |
| `status` | string | `active` / `suspended`。**仅服务展示**：绝不用它做放行/拒绝判定，挂起与否由令牌侧决定 |
| `userType` | string | `member` / `machine` |
| `departmentNames` | []string | 部门名列表（有序；无部门时为空数组，不是 `null`） |

**`GET /v1/rp/directory/members?ids=...`** → `{list:[Member],missing:[id]}`：命中进 `list`，未命中进 `missing`，个别缺项不影响整体成功（200）。**跨租户 id 与不存在的 id 在 `missing` 中不可区分**（刻意防枚举），调用方不得据此推断某 id 是否存在于其它租户。

**`GET /v1/rp/directory/departments/tree`** → `Department[]`：节点 `{id,parentID,name,children?}`，`children` 仅在非空时出现；父节点不可见的节点按根节点处理（不会静默丢掉整棵子树）。

**`GET /v1/rp/directory/roles`** → `{list:[{code,name,appID}],truncated:bool}`：补齐 ID token `groups` 只含编码的缺口；按 `appID` → `code` 排序；列表超过 500 时截断并置 `truncated=true`。

### 8.5 客户端接入

外部应用用 `sdk/rp/directory` 目录客户端（缓存/批量/降级已内置，缓存 TTL 等旋钮见 [configuration-reference.md](configuration-reference.md) §11）：

```go
client, err := directory.New(directory.Config{
    BaseURL: "https://iam.example.com/v1/rp", // 不带尾斜杠
    Tokens:  tc,                              // rp.TokenClient，scope 含 directory.read
})
member, err := client.Member(ctx, userID)
members, err := client.Members(ctx, []string{id1, id2}) // ≤100
tree, err := client.DepartmentTree(ctx)
roles, err := client.Roles(ctx)                          // client.RolesTruncated() 查截断
```

> 按 `sdk/README.md`：目录客户端**不得**进入鉴权中间件或审计写入的关键路径；401/403/404 一律透传、绝不降级（仅连接失败/超时/5xx 可用 stale 缓存）。

---

## 9. 初始化引导端点（/install/*）

> **R3 专用前缀**：与 `/oidc/*` 一样是标准自举入口，不走业务路由规范（不是 REST 资源，也不挂在 `{服务标识}` 段下）；固定注册在 auth（:8081）与 gateway（:8100）上，实现在 `apps/auth` 的 `ctrinstall`/`svcinstall` 与 `pkg/seed.Bootstrap`。这三条硬规则见 §7。
>
> 这是**全新库的首次引导写入口**，与常规业务接口有两点关键差异：
>
> 1. **未初始化时业务端点整体不可用**：`pkg/middleware.BootstrapGuard` 把业务端点短路成 **HTTP 409 + 错误码 `107004`**，只放行 `/install` 与 `/oidc` 的健康检查 / 服务发现 / 登出端点（`BootstrapGuardAllowPrefixes`）。这是引导态的预期行为，不是服务故障。
> 2. **失败响应使用真实 HTTP 状态码**（与 §1.2「HTTP 200 + 非 0 code」不同）：`gincontext.FailWithStatus` 按 `pkg/code.InstallErrorHTTPStatus` 映射——`107000`→409、`107001`→401、`107002`→503、`107003`→500、`107005`→400、`107006`→400。成功仍返回标准信封。

| 方法 | 路径 | 鉴权 | 说明 |
|---|---|---|---|
| GET | `/install/status` | **公开只读** | 返回 `{initialized, tokenRequired, schemaReady, consoles}`：`initialized` 以库内平台租户行为准（不是进程内缓存）；`tokenRequired` 表示服务端是否配置了引导令牌（环境变量或配置项任一非空即 true）；`schemaReady` 表示 `AutoMigrate` 是否已建出核心表（`seed.SchemaReady`）；`consoles` 回显两个内置控制台的**浏览器入口**（`initiateLoginURI`，打开即由 SPA 发起授权；**不是** `/login`，后者需 `authRequestID` 才能渲染）。未初始化时 login-web 的 `InstallGuard` 靠它决定是否把登录入口改道到 `/install` |
| POST | `/install/initialize` | 请求头 `X-Bootstrap-Token` | **全系统唯一的内置数据写入口**：在**单个事务**内写入平台租户、根部门、内置应用与 OAuth 客户端、内置菜单与角色、内置管理员（person + user + 部门关系 + 角色授权）、平台 console binding、租户应用开通以及内置 app-less API 资源（`rpapi`、`iam_exchange`），并返回 `{report, adminUsername, consoles}`（`consoles` 为两个控制台的**浏览器入口** = `oidc.consoles.*.initiateLoginURI`，完成页据此给「下一步」按钮；`loginURL` 字段已随 2026-12 入口修正删除——它指向 `/login`，单独打开缺 `authRequestID` 是死路）；挂 `middleware.BootstrapRateLimit()` 限流 |

**状态码与错误码**：成功 200；已初始化 409（`107000`，永久自锁，重启/换副本都不解除）；令牌缺失或不匹配 401（`107001`）；服务端未配置引导令牌时端点整体不可用、返回 503（`107002`，**fail-closed**）；初始化失败 500（`107003`）；入参非法 400（`107005`）；口令强度不足 400（`107006`）。

**令牌校验先于参数绑定**（顺序是契约，不是实现细节）：绑定失败返回 400/`107005`、令牌失败返回 401/`107001`，若绑定在前，一个**未持令牌**的调用方就能靠"400 还是 401"判断自己的请求参数是否合法——参数校验会成为无需准入即可使用的探测面。因此未通过准入的请求一律 401（即使请求体是非法 JSON），且其参数不进日志。

**请求体 `InstallationInitializeReq`**：

| 字段 | 约束 |
|---|---|
| `adminUsername` | 必填，长度 ≤128 |
| `adminPassword` | 必填，**8–128 位且同时包含大写字母、小写字母与数字**（`credential.ValidateStrength`）；明文不落日志（`LogSafeReq` 已剥离），库中只存 bcrypt 摘要。后端**不预置任何默认口令**，安装页提交什么就是什么 |
| `adminEmail` / `adminPhone` | **至少填一个** |
| `adminName` / `tenantName` / `issuer` | 可空，留空回落内置默认值（平台租户「平台运营中心」、issuer `http://localhost:8100/oidc` 等，见 `pkg/seed.definition.go`） |

> 内置数据只在此处写入一次，成功后端点永久自锁；此后不再有任何启动期写入。引导写入的 **console binding 只有一条**（`kind=platform`，host 取平台 issuer 的 host、**含端口**，client/audience 为 `platform_admin_web`），**不写任何 `kind=tenant` 的 binding**——D 租户的 binding 由建租（`draft`）与 primary activate（回填 client/issuer/audience/redirect）产生（见 §5.4、§5.7）。
>
> 安装页（login-web 的 `/install`，开发端口 4000）把上述入参拆成 3 步（租户 / 管理员 / 内置数据确认），但**只有第 3 步发这一次写请求**——后端没有分步端点，因此不会出现"第一步成功、第二步失败"的半成品库。`BOOTSTRAP_TOKEN` 是**部署期一次性机密**，初始化完成后应从运行环境移除；`/install` 只应在受信网络内可达（部署时建议用 SSH 端口转发打开，见 [run-and-deploy.md](run-and-deploy.md) §2.4）。e2e 通过 `global-setup` 调这两个端点完成引导（令牌 `e2e-bootstrap-token`，管理员口令 `Admin123`，见 `e2e/README.md`）；另有 `pnpm test:fresh` 在**全新库**上用浏览器真走一遍三步向导，并断言完成页回显了写入的 `seed.Report`。

---

## 10. 运行时配置端点（/config.json）

> 由 `pkg/appassembly` 的 `App.MountConfig(engine, basePath)` 注册，路径为 `{basePath}/config.json`；auth / platformadmin / tenantadmin / gateway 四个进程都传 `basePath=""`，因此实际路径恒为 **`GET /config.json`**（内嵌到宿主时随宿主前缀变化，如 `/iam/config.json`）。
>
> 这是前端（登录页/两个管理台，以及独立 origin 的业务应用）启动时拉取的运行期配置来源（issuer / clientId / 各种 base），**只含公开配置、不含任何密钥**，因此放行 CORS：回显请求 `Origin` 并下发 `Vary: Origin`。

| 字段 | 类型 | 含义与取值 |
|---|---|---|
| `issuer` | string | OP 地址（如 `http://localhost:8100/oidc`），解析顺序见下 |
| `apiBase` | string | 业务 API 基址 = `{basePath}/v1` |
| `oidcBase` | string | 协议端点基址 = `{basePath}/oidc` |
| `installBase` | string | 初始化引导基址 = `{basePath}/install` |
| `loginPath` | string | 前端登录页路径 = `{basePath}/login` |
| `callbackPath` | string | 授权回调路径，固定 `/auth/callback`（不带 basePath，由前端拼 `window.location.origin`） |
| `clientId` | string | 本控制台 SPA 的 OIDC `client_id`，解析顺序见下 |
| `enabledDomains` | string[] | 本实例实际挂载的业务域集合；缺省/全量时前端视为全部域可用，据此裁剪菜单与路由入口 |
| `consoles` | object | 两个内置控制台的浏览器入口 `{platformAdminWeb, tenantAdminWeb}`，取自 `oidc.consoles.*.initiateLoginURI`（未配置时按回调 URL 的 origin 兜底）。登录页在缺 `authRequestID` 时据此**自动整页跳转**到控制台入口 |

**issuer 解析顺序**：`oidc.issuer`（配置绝对值，多源部署时即 OP 公网地址）→ 装配配置的 issuer（`appassembly.Config.Issuer`）→ 按请求派生 `{scheme}://{host}{basePath}/oidc`。派生时 scheme 由 `Request.TLS` 或 `X-Forwarded-Proto` 判定，host 用请求 `Host` 头（**带端口**）。

**clientId 解析顺序**：取请求来源 origin（`Origin` 优先、其次 `Referer`，解析出 `scheme://host`）→ 命中 `oidc.consoles.tenantAdminWeb.redirectURIs` 的 origin 返回 `tenant_admin_web` → 再命中 `oidc.consoles.platformAdminWeb.redirectURIs` 返回 `platform_admin_web` → 都不命中（含无配置、无 Origin/Referer、非法 URL）回退 `platform_admin_web`。只比 `scheme://host`、忽略 path，因此同一 host 上两个控制台时优先租户控制台。

**按 Host 的差异**：Host 解析常开，本请求 Host 命中启用中的 console binding 时，`issuer` 与 `clientId` **以 binding 为准**（覆盖上面的静态/派生结果）——于是平台 Host 与 D 租户 Host 各自拿到自己的 issuer 与 `client_id`（D 为 `tenant_console`）。未命中 binding 或独立进程时按上述静态与派生顺序取值，见 §2.3。

> `/config.json` 的响应是**裸 JSON**（不是 `{code,requestID,msg,data}` 信封），前端按字段直接消费；它是公开端点，不需要鉴权，也不受控制台应用准入门禁影响。
>
> **`consoles` 与 `/install/status` 的 `consoles` 是同一份数据**（都来自 `oidc.consoles.*.initiateLoginURI`）：一份是登录页的「我该去哪儿」，一份是初始化页的「稍后从哪登录」。不要在任一侧重新推导入口。
