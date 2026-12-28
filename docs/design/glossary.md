# 术语表（Glossary）

> Ark IAM 相关术语的统一定义。按主题分组；标注 ✅ 的为**本系统内**术语，其余为通用协议/行业术语。

---

## 一、身份与账号

| 术语 | 英文 | 说明 |
|---|---|---|
| 自然人 ✅ | Person | 跨租户的**全局身份**。用户名/邮箱/手机号全局唯一（可空），密码、全局状态（挂起）在此维护。OIDC `sub` 为 `person:<id>`。**"全局"只指唯一性/主体编码/凭据三处，不代表所有应用强制共享身份可见性**——应用差异化由准入（`user_application`）与多 issuer 承担，见 [system-design.md](system-design.md) §4.1「全局 person 与按应用差异化」 |
| 租户成员 ✅ | User | 自然人（person）在某个**租户内**的成员记录（表 `iam_user`——全部 IAM 物理表统一带 `iam_` 前缀以便内嵌到业务单体；领域实体为 `UserEntity`）。租户内姓名/资料/角色、归属类型（`owner_type`：`owner` 拥有者 / `normal` 普通成员）、加入时间 |
| 租户 | Tenant | 独立的客户边界（业务主体的隔离单元）。数据与权限按租户隔离；类型分 `customer`（客户租户）/`platform`（平台租户） |
| 租户类型 | Tenant Type | **分类标识**：`customer` = 外部客户/合作方的独立租户；`platform` = 平台自运营租户。仅用于分类展示，不参与数据隔离与权限判定（隔离一律按 `tenant_id`） |
| 租户编码 ✅ | Tenant Code | 租户的业务编码（`tenant.code`），全局唯一、创建后不可修改。由服务端自动生成，规则 `t_<12 位随机小写 hex>`（如 `t_3f7a9c1d2e4b`），见 `pkg/core/tenant.GenerateCode`；平台租户为固定值 `t_platform`——同前缀、后缀固定可读，因自动生成的随机段只用小写 hex，两者不会冲突 |
| 平台租户 ✅ | Platform Tenant | 首次引导写入的「平台运营中心」租户（编码恒为 `t_platform`）。它是平台控制台自身的宿主租户：平台 `console binding` 的 `tenant_id` 指向它、内置管理员与内置应用订阅挂在它下面。`tenant.status` 在字段权威矩阵里是 `immutable`——挂起报 `100211`、删除报 `100212`（两者都会让整栈控制台失联且无恢复路径） |
| 租户拥有者 | Tenant Owner | 租户的拥有者成员（注册即成为首个拥有者），拥有租户管理权限 |
| 外部身份 | User Identity | person 在外部身份源（Connector）中的身份映射（issuer + external_subject） |
| 多租户 | Multi-tenant | 一个 person 可同时属于多个租户；登录时需选择租户（或由 `tenant` hint 指定） |
| 挂起 | Suspended | person/user 被停用，禁止登录（`person.status` / `user.status` = `suspended`） |
| 启停状态 | Enable Status | 全局统一的「启用/停用」词汇：`enable` 启用 / `disable` 停用。凡表达「这条记录还能不能参与业务」的字段一律用它——`application.status`、`application_client.status`、`tenant_application.status`、`user_application.status`、`department.status`、`connector.status`、`menu.status` 均属此类，禁止再出现 `active`/`inactive`/`enabled` 等同义异写。**布尔开关一律具名枚举化**：同名的 `...Flag` / `...Policy` 列（如 `menu.hidden`、`application_client.require_pkce`、`connector.allow_account_link`）同样是 `enable`/`disable` 的 `varchar(16)` 列 + 具名类型 + 常量，禁止用 Go `bool` 表达字典语义、禁止裸字面量 |
| 租户状态 | Tenant Status | 租户**生命周期**状态（`tenant.status`）三值：`provisioning`（D 建租中，尚无 active primary，不可签发）/ `active`（正常）/ `suspended`（offboard 后）。属生命周期词汇而非启停状态。**仅 `active`** 允许其成员登录、签发与轮换令牌；转入 `suspended` 会撤销成员 refresh token 与 SSO 会话；禁止挂起操作者自己所在的租户（`100208`，不可逆自锁）；D 租户的停用只能走 offboard（`DELETE` 报 `100212`），且 D 的 `status` 不接受通用 `PUT` 改写（改报 `101212`，只由 primary activate / offboard 维护） |
| 隔离模式 ✅ | Isolation Mode | `tenant.isolation_mode` 二值：`shared`（共享：走中央 issuer，可建多个租户共用一套登录入口）/ `dedicated`（专属：自定义域名 + 独立 issuer，即 D 租户）。**create-only**：创建时写入，控制台 `PUT` 改它报 `100202`；D 建租必带 `primaryDomain` 且状态被强制为 `provisioning`。D 租户的 issuer 由 active primary 域名派生并缓存在 `tenant.issuer` |
| D 专用实例 ✅ | Dedicated-D Instance | 用 `dedicatedD=true` + `pinnedTenant=<某 D 租户 id>`（env `IAM_DEDICATED_D` / `IAM_PINNED_TENANT`）**钉死、只承载该 D 租户域名/issuer 流量**的 gateway 专用进程（v3 拓扑「公共 gateway + D 专用实例」中的后者）。只接受本租户 primary / 登录 alias / 旧 issuer 只读 Host / 受限探测，其它 Host（含 platform/central、他租户 D）→ 404；`dedicatedD=true` 但 `pinnedTenant` 空则**拒绝启动**。它是**入口隔离**，不是数据/签名密钥隔离。紧急开关 `oidc.hostBindingKillSwitch`（env `OIDC_HOST_BINDING_KILL_SWITCH`）只对受影响的 D 专用实例摘 D 流量返 503、不关 resolver、不回退公共 gateway。配置见 configuration-reference.md §8.5、拓扑见 run-and-deploy.md §5.1 |

## 二、域名、issuer 与 Host 绑定

| 术语 | 英文 | 说明 |
|---|---|---|
| 域名 ✅ | Domain | `iam_domain` 一行。`domain` 列存**裸 host**（如 `login.acme.com`）：创建入库只做 `TrimSpace` + 小写，**不剥离** scheme/端口/路径——调用方须传裸 host；Host 解析侧另有归一化（小写、去端口、去末尾点）用于比对。`tenant.issuer` 是它的同事务派生缓存，**primary 行才是 host 与 issuer 的事实源** |
| 域名角色 ✅ | Domain Role | `domain.domain_role`：`primary` 主域——每个 active 的 D 租户恰有一个 active primary，是 issuer 的来源；`alias` 别名——302 到 primary，不签发令牌；`discovery` 纯邮箱域发现（v3 新增：只登记邮箱域用于发现归属，不接 HTTP、不 302、不配证书、不派生 issuer，`domain_usage=email` 只允许 discovery）；`branded` 品牌域（预留角色，当前无写入路径）。`primary`/`alias` 创建后不可改（改名 = 退役 + 新登记） |
| 域名用途 ✅ | Domain Usage | `domain.domain_usage`：`login`（登录宿主，可作 issuer / 302 target）/ `email`（邮箱域发现，只登记、不路由不签发）/ `both`。`primary` 必须是 `login` 或 `both`；`email` 用途**只允许 `discovery` 角色**（纯邮箱域发现），其激活**可跳过 `tls_ready`**（`verified` 即可） |
| 域名状态 ✅ | Domain Status | `domain.status` **单一状态机**，7 态：`draft` 已占 host 未验证 / `verified` 域控证明通过 / `tls_ready` 证书就绪 / `active` 唯一可用态（primary 可签发、login/both alias 可 302）/ `disabled` 停止解析与签发，可恢复 / `retired` 墓碑（仍占用 host）/ `released` 释放终态（host 可重新登记）。状态只走动作端点（`verify`/`tls-ready`/`activate`/`switch-primary`/`disable`/`enable`/`retire`/`release`），域名没有通用 `PUT`；`DELETE` 只受理未上线（`draft`/`verified`/`tls_ready`）→ `released` 的取消 |
| 域名变更版本号 ✅ | `domain_epoch` | `iam_tenant.domain_epoch`：域名/issuer 变更版本号，域名或 issuer 变更时同事务 `+1`，作为该租户域名配置的变更序号 |
| issuer ✅ | Issuer | OP 的身份标识，也是令牌 `iss`。两种形态互不混用：**平台/中央**取配置项 `oidc.issuer`（可以是 http、可以带端口，如 `http://localhost:8100/oidc`）；**D 租户**恒为 `https://<归一化域名>/oidc`（固定 https、无端口、无额外路径前缀）。D 的 issuer 由 active primary host 派生（`tenantdomain.DeriveIssuer`），写入 `tenant.issuer` 缓存；client 侧同样带 `issuer` 且创建后不可变，唯一键是 `(issuer, code)`。**平台 issuer 同时承载旧 OIDC 与 MCP 资源委托授权（`resource_delegated` profile）**（同一签名密钥环、同一 `/oidc/keys`）；**D 租户 issuer 只承载既有 OIDC**，不发布 CIMD 能力声明、不提供 RFC 8414、不路由资源 profile |
| 控制台绑定 ✅ | Console Binding | `iam_console_binding`：Host → 租户/issuer/client/audience/redirect 的**路由事实源**，列为 `host` × `kind` × `tenant_id` / `issuer` / `client_id` / `audience` / `redirect_uri`，另有 `status`。`kind` 三值 `platform`（平台控制台）/ `tenant`（D 租户控制台）/ `central`；`status` 三值 `draft`（建租中，不对外）/ `enable`（可用）/ `disable`（停用可恢复）。`(host, kind)` 唯一，因此同一 Host 可同时有 platform 与 tenant 两行表达同源双控制台；`tenant_id` 是真实租户 id（平台行 = 平台租户 id）。行由初始化引导（`kind=platform`）与建租 + primary activate（`kind=tenant`）产生，删除只能经 offboard 的 disable + 软删；保留 `tenant_id` 但**不登记**租户跳过表，读写走显式作用域 |
| Host 绑定解析 ✅ | Host Binding Resolution | 按请求 `Host` 解析 issuer/client/audience 的运行时：**v3 已删除开关 `oidc.enableHostBinding`，解析在 gateway 组合根恒挂载、常开**（只有 gateway 组合根做 Host 解析，auth/platformadmin/tenantadmin 独立进程恒静态 issuer）。每请求解析一次——`iam_console_binding` 命中且 `status=enable` 则取其 issuer/client/audience；未命中再查 `iam_domain`：active alias → 302 到 target（仅 GET/HEAD，其它方法 405）、active primary 缺启用 binding → 404、其它状态 → 404、完全未知 Host → 404（不回退中央 issuer）；`/v1/platform/`、`/v1/rp/`、`/install/` 三个前缀仅 `kind` 为 platform/central 的 Host 可访问，D 租户 Host 访问一律 404。拓扑（公共 gateway + D 专用实例）由 `pinnedTenant`/`dedicatedD`/`hostBindingKillSwitch` 决定 |
| 仅本 Host 的 Cookie ✅ | Host-only Cookie | 写 SSO 会话 Cookie 时不带 `Domain` 属性（配置项 `oidc.cookieDomain` 留空即此形态），浏览器只回传给**设置它的那一个 Host**。因此平台 Host 与 D 租户 Host 各自持有一份互不可见的 SSO 会话；只有显式配置 `cookieDomain` 到父域才会共享 |

## 三、部门与归属

| 术语 | 英文 | 说明 |
|---|---|---|
| 部门 ✅ | Department | 租户内用户归属的容器（树形，可嵌套）。表 `department`，`dept_path`/`dept_depth` 物化祖先链与深度；每租户唯一根部门由建租户时创建 |
| 部门关系 ✅ | Department User | 用户与部门的归属关系（表 `department_user`），`relation_type` 三值：`primary` 行政主部门（每用户至多 1 条）、`secondary` 参与部门（可多条）、`leader` 部门负责人（每部门至多 1 人） |
| 根部门 ✅ | Root Department | 建租户时自动创建的顶级部门节点（`parent_id` 为空），同时是租户管理员的行政主部门 |

## 四、应用与客户端

| 术语 | 英文 | 说明 |
|---|---|---|
| 应用 ✅ | Application | 一个业务系统定义（编码/名称/来源/状态）。如"平台管理台" |
| 应用编码 ✅ | App Code | `application.code`：唯一且**下划线连接**（`model.AppCodePattern`：小写字母开头，仅小写字母/数字/下划线，如 `platform_admin`），连字符/大写被服务端拒绝；**自建应用可改**，**内置应用只读**（控制台菜单入口按 `platform_admin`/`tenant_admin` 定位，改名会当场让对应控制台侧边栏失联，报 `100749`） |
| 客户端编码 ✅ | Client Code (`client_id`) | `application_client.code`，即 OIDC 的 `client_id`（控制台列表/详情与 API 字段同名，都叫「客户端编码」/`code`）：**创建时由调用方填写（必填）**；**用户自建客户端可改**，**内置客户端只读**（其中 `platform_admin_web`/`tenant_admin_web` 同时是网关 aud 白名单与前端构建期默认值的取值来源，改名会当场把该控制台锁死且界面无法自救）。受 `model.ClientCodePattern` 约束——小写字母开头，**仅小写字母与下划线（不允许数字），禁连字符**；前端表单 `pattern` 与后端 service 各校验一份（口径见 [sso-oidc-concepts.md](sso-oidc-concepts.md) §3.2）。与 `application_client.id`（控制台内部主键，供密钥/令牌表外键引用）不是一回事 |
| OAuth 客户端 ✅ | Application Client | 应用下的 OIDC 接入凭证：`client_id`、`issuer`、回调白名单、授权类型、令牌 TTL 等。唯一键是 **`(issuer, code)`**——同一 `code` 可在不同 issuer 下并存；`issuer` 创建时由请求上下文写入（不信任 body），此后不可改 |
| 客户端密钥 ✅ | Client Secret | 机密客户端在令牌端点的认证凭证（库中只存哈希）。公共客户端（`token_endpoint_auth_method=none`）不得创建密钥（报 `100826`） |
| 内置应用 | Built-in App | 平台随产品交付的控制台应用（`application.source=builtin`）：**平台管理后台**与**租户管理后台**两个内置应用（由首次初始化引导写入），受删除保护（报 `100746`）、编码只读（报 `100749`），菜单只在各自所属的控制台呈现 |
| 内置控制台客户端 ✅ | Built-in Console Client | 三个内置 OIDC 客户端，均为 public + PKCE（`token_endpoint_auth_method=none`、`require_pkce=enable`）：`platform_admin_web`（平台管理台，绑平台 issuer）、`tenant_admin_web`（租户管理台，绑平台 issuer）、`tenant_console`（D 租户控制台，issuer 恒为 D 派生 issuer，随 primary activate 同事务创建、随 offboard 软删，redirect 为 `https://<域名>/admin/callback`）。三者都是内置客户端（`source=builtin`），编码只读（报 `100823`）、令牌端点认证方式与强制 PKCE 不可改（报 `100825`，改动会当场锁死对应控制台）；其中前两个的编码还是网关 aud 白名单、back-channel logout 客户端识别与前端构建期默认值的取值来源 |
| 字段权威矩阵 ✅ | Seed Field Authority | 声明内置种子数据每个字段归谁写的唯一真相源（`pkg/model/seed_authority.go`）：`immutable` 首次引导写入后控制台拒写 / `create_only` 只播种、归运维。只有这两条语义，矩阵与各 service 的拒写点共用同一份声明（矩阵本身不写数据）。**immutable 准入判据**：只保留安全不变式（`source`/`admin_type`/平台租户 `status`/`user.source`）与身份编码（内置应用 `code`、内置客户端 `code`），展示、结构与其余编码字段一律归运维。详见 [system-design.md](system-design.md) §4.5 |
| 种子身份键 ✅ | Seed Identity Key (`seed_key`) | `menu` / `application` 上的内部列：内置行的**稳定标识**（= 首次引导定义时的 `code`），创建时写入后不再变化，**控制台不可见也不可写**（API 出参也不返回）。初始化引导（`pkg/seed.Bootstrap`）与租户开通（`ProvisionTenantAdmin`）都以它认行，因此业务字段 `code`（乃至菜单归属应用）可以自由修改而不触发"查不到 → 重建一行"——**例外是内置应用与内置客户端的 `code`**：它们仍被控制台菜单入口 / 网关 aud 边界按值引用，矩阵登记为 `immutable` 且由 service 拒改。控制台自建行恒为空串（部分唯一索引排除空值）。详见 [system-design.md](system-design.md) §4.5 |
| 第一方应用 | First-party App | 平台自建但非内置的应用（`application.source=first_party`），可删除；首次引导不产生该来源，仅运维自建时出现 |
| 第三方应用 | Third-party App | 外部接入应用（`application.source=third_party`）；控制台新建的应用恒为此类 |
| 来源 | Source | 应用/客户端的归属与内置性（`source`：builtin/first_party/third_party）与角色的产生方式（`role.source`：builtin/custom） |
| 回调地址 | Redirect URI | 授权码回传地址，**必须精确白名单匹配**；MCP 资源 profile 的公共客户端另支持严格的 loopback 动态端口规则（见「loopback redirect」），旧 OIDC 不做放宽 |
| 资源授权客户端 opt-in ✅ | `allow_resource_authorization` | `iam_application_client` 上的具名枚举（`enable`/`disable`，**默认 `disable`**）：预注册客户端必须显式为 `enable` 才能发起 MCP 资源委托授权；不影响旧 OIDC 的 `grant_types`/`require_pkce`/`redirect_uris`，也不接受 `client_credentials`。CIMD URL client 不走该列（资源 profile 由信任域 + 资源目录准入判定；旧 OIDC 另需 CIMD policy binding） |
| 资源授权记录 ✅ | Resource Authorization Grant | `iam_oauth_grant` 一行：`(issuer, tenant_id, person_id, client_kind, client_id, resource_id)` 唯一。记录同意的 `scopes` 并集（含 `offline_access`）、`tenant_member_id`、`status`（`active`/`revoked`）、`version`、`revoked_by`（`user`/`tenant`/`platform`/`resource`/`member_removed`）、`granted_at`/`last_granted_at`/`revoked_at`/`last_used_at`。**`version` 是撤销版本**：重新同意、范围变更、撤销都 `+1`；换码/刷新在事务内核对 `status=active` 且 `version` 等于签发时快照，否则 `invalid_grant`。重新同意复用同一行（不新增第二行） |
| 信任域 ✅ | Trust Domain | `iam_oauth_trust_domain` 一行（`domain` × `purpose` × `status`）：CIMD 解析的**来源 host 白名单**。`purpose=cimd` 且 `status=enable` 才允许抓取 URL `client_id` 的元数据文档；支持精确域名与 `*.example.com`（仅子域、不含 apex）；无行/停用即拒绝，不回落缓存 |
| CIMD 策略绑定 ✅ | CIMD Policy Binding | `iam_oauth_cimd_policy` 一行：`client_id`（HTTPS URL）→ `application_client_id`（既有预注册客户端），`status=enable/disable`（无行/停用默认拒绝）。**仅用于旧 OIDC**：启用后旧 OIDC 才接受该 URL client，并把绑定 client 的 redirect_uris / grant_types / response_types / scopes / TTL 与 CIMD 文档声明**取交集**；绑定 client 必须 enable、issuer=平台 issuer、tenant/app 归属合规；强制 `token_endpoint_auth_method=none` + S256 PKCE。资源 profile 的 CIMD 不需要、也不受该策略行约束 |

## 五、协议与令牌

| 术语 | 英文 | 说明 |
|---|---|---|
| 单点登录 | SSO | 一次认证，多应用免密通行 |
| 单点登出 | SLO | 一处登出，处处登出（含反向通道通知）。本系统 `/v1/auth/logout` 是自然人级：跨该自然人**全部 issuer / 租户**撤 refresh token 与 SSO 会话；`/v1/auth/logoutAll` 在请求 issuer 非空且不等于中央 `oidc.issuer`（即 D 租户 Host）时返回业务码 `110017`，其余情况等同 `logout` |
| 授权服务器 / 身份提供商 | OP / IdP | 认证用户并签发令牌的一方（本系统为 auth 应用 `/oidc`，多 issuer 时按请求 Host 决定 `iss`） |
| 依赖方 | RP / Client | 接入认证的业务应用 |
| 资源服务器 | Resource Server | 承载受保护 API 的服务（业务后端） |
| 授权码 | Authorization Code | 授权后经回调回传的一次性凭证，用于换令牌；Redis 中按 `issuer` 命名空间隔离 |
| 访问令牌 | Access Token | 访问 API 的短期凭证（本系统为 RS256 JWT） |
| ID 令牌 | ID Token | 携带用户身份声明的 JWT（本系统 10 分钟有效） |
| 刷新令牌 | Refresh Token | 换取新访问令牌的长期凭证（哈希存储、支持轮换；按 `(issuer, token)` 定位） |
| MCP | Model Context Protocol | 面向模型/代理工具调用的开放协议；MCP 资源服务器（`MCP resource server`）对外提供受保护的能力端点，用 OAuth 2.1 风格的授权流程取得用户委托的访问令牌。本系统的 MCP 支持只覆盖**用户委托授权**（不提供工具级权限、不做 DCR） |
| 资源指示器 | `resource`（RFC 8707） | 授权请求与令牌请求中的**唯一**目标资源规范 URI（`aud` 的来源）；本系统要求恰好一个非空值，**字节精确**匹配已登记的 `iam_api_resource.audience`（不前缀、不大小写归一）。缺失/空/重复/多值 → `invalid_target`；mixing `openid` + `resource` → `invalid_request` |
| 令牌 profile | `token_profile` | access token 的签发 profile 私有 claim：旧 OIDC 登录令牌**不携带**（等价 `legacy`）；`resource_delegated`（MCP 用户委托）与 `resource_client_credentials`（服务账号 `client_credentials`，T7 起）显式携带。同一 issuer、同一签名密钥下靠它区分令牌；`sdk/rp` 默认只接受 legacy，MCP 资源用 `ResourceVerifier`（缺省只 `resource_delegated`；`WithAcceptedTokenProfiles` 逐资源显式 opt-in 两 profile）。未知值一律拒绝 |
| 资源委托令牌 | `resource_delegated` | `token_profile=resource_delegated` 的 MCP 用户委托 access token：JWT header `typ=at+jwt`（RFC 9068）；`iss`=平台 issuer；`aud` **唯一** = 资源 URI；`token_profile=resource_delegated`；`sub=person:<id>`；`tenant_id`（使用租户）、`user_id`（租户成员 `iam_user.id`）、`person_id`、非空 `scope`、`client_id`（预注册 `code` 或 CIMD URL）；TTL ≤ 900s；不含 `token_usage=machine`，不返回 ID Token / refresh 以外的 OIDC 令牌 |
| RFC 8414 元数据 | OAuth 2.0 Authorization Server Metadata | `GET /.well-known/oauth-authorization-server/oidc`（= 前缀 + issuer.path）：与平台 OIDC Discovery **同一份字节**的元数据快照（`issuer`、端点、`authorization_response_iss_parameter_supported`、`client_id_metadata_document_supported`、`grant_types_supported` 含 `client_credentials`、`token_endpoint_auth_methods_supported` 含 `private_key_jwt`/`client_secret_basic` 等）；仅平台 issuer 提供，自定义域 Host 404 |
| RFC 9207 `iss` | Authorization Response Issuer Identification | 授权响应（成功与错误）在 query 中回传 `iss` 参数，客户端必须与期望 issuer 精确比对以防 mix-up；本系统平台 issuer 的成功/错误响应（含 `prompt=none` 路径）都带 `iss` |
| RFC 9068 JWT profile | `at+jwt` | access token 的 JWT profile：header `typ=at+jwt`（或 `application/at+jwt`），必需 `iss`/`exp`/`aud`/`sub`/`client_id`/`iat`/`jti`；本系统的 `resource_delegated` access token 固定使用它 |
| CIMD | Client ID Metadata Document | URL 形式的 `client_id`（HTTPS 文档 URL）：客户端元数据由该 URL 所托管的 JSON 文档声明，无预注册 client 行、无 client secret（`token_endpoint_auth_method=none`）。资源 profile 用共享 `oauthclient` 解析（公网 HTTPS、`purpose=cimd` 信任域、`iam_oauth_cimd_client` 缓存、SSRF 防护、失败即拒），资源/scope 仍由目录决定；旧 OIDC 的 CIMD 还必须命中 `iam_oauth_cimd_policy` 并与绑定 client 取交集 |
| PRM | Protected Resource Metadata（RFC 9728） | 由**资源服务器**（不是 IAM）发布的 `/.well-known/oauth-protected-resource` 元数据，声明 `resource` 与 `authorization_servers`（填平台 issuer）；MCP 客户端据此发现授权服务器。IAM 不托管 PRM 端点 |
| loopback redirect | Loopback Interface Redirection（RFC 8252） | 原生公共客户端用 `http://127.0.0.1:<port>/<path>` 或 `http://[::1]:<port>/<path>` 接收授权码：**仅资源 profile 的公共客户端**允许端口变化；scheme/host/path/query 必须逐字节精确匹配，host 必须是 IP literal（`127.0.0.1` / `[::1]`，不接受 `localhost` / 其它 127/8），无 userinfo/fragment；仍强制 S256 PKCE。旧 OIDC 的 redirect 仍精确匹配、不支持动态端口 |
| 同意令牌 | `consentToken` | 同意入口的一次性令牌（高熵随机串，Redis `oauthas:consent:<token>`，TTL 5 分钟）：绑定当前 SSO 会话 / 授权事务（`authRequestID`）/ scope 快照 / 过期时间。GET 页面可重复读取上下文、不消费；POST 用 `GETDEL` 原子消费，绑定不匹配、重放、过期一律 403。**仅服务端授权事务决定 scope，页面只能提交 `approve`/`deny`** |
| grant（授权记录）✅ | Grant | 见上文「资源授权记录」：`iam_oauth_grant`（唯一键 + `version` + `revoked_by`）；协议侧对应 `iam_oauth_grant_request`（`request_id` ↔ `grant_id`，刷新族沿用同一 `request_id`）。撤销/版本变化使旧 refresh 族立即 `invalid_grant`；已签发离线 JWT 最晚到 `exp`（≤900s）失效 |
| 声明 | Claim | 令牌/UserInfo 中关于主体的键值信息（`sub`/`iss`/`aud`/`tenant_id` 等） |
| 范围 | Scope | 请求的权限范围（`openid`/`profile`/`email`…） |
| PKCE | Proof Key for Code Exchange | 授权码证明密钥（S256），防授权码拦截 |
| 发现端点 | Discovery | `/.well-known/openid-configuration`，声明 issuer 与全部端点 |
| JWKS | JSON Web Key Set | OP 验签公钥集合（`/oidc/keys`） |
| 反向通道登出（又称背信道登出） | Back-Channel Logout | 认证中心不经浏览器、在服务端直接向 RP 的 `back_channel_logout_uri` 推送 `logout_token`。本系统的**接收端**是两条固定路由 `POST /oidc/bc-logout/platform` 与 `/oidc/bc-logout/tenant`：按内置 client（`platform_admin_web` / `tenant_admin_web`）区分，**不按 issuer 分发**，校验期望的 `iss` 恒为静态配置的 `oidc.issuer`；**发送端**的 logout worker 也用该静态 issuer 签发 `logout_token.iss` |
| 登出令牌 | logout_token | SLO 通知令牌（含 `events`、`sid`、`jti`） |
| 会话 ID | sid | SSO 会话标识，用于登出关联与 token 关联 |
| 认证方法引用 | AMR | 认证方法引用（如 `["pwd"]`），还原到 id_token |

## 六、权限模型

| 术语 | 英文 | 说明 |
|---|---|---|
| 准入 ✅ | Entitlement / App Access | **「某用户可否使用某应用」的唯一事实源**（表 `user_application`：`tenant_id`、`user_id`（引用 `user.id`，含成员与服务账号）、`app_id`、`status`、`source`；唯一性靠部分唯一索引 `uk_user_application_active (tenant_id, user_id, app_id) WHERE deleted_at IS NULL`，软删后可重授）。与**订阅**（租户层，表 `tenant_application`：租户是否开通该应用）与**授权**（应用内角色/菜单，表 `user_role`/`role_menu`：进入应用后能做什么）是三层不同语义。判定式 `可用 ⟺ application.status=enable ∧ tenant_application.status=enable ∧ user_application.status=enable`，唯一实现在 `pkg/core/application/access.go` 的 `Usable`（表达式）/`CheckUsable`（点查）；`status` 是具名枚举 `model.UserApplicationStatus`（`enable`/`disable`，撤销＝置 `disable` 且**保留行**），`source` 是具名枚举 `model.UserApplicationSource`（`manual` 手工分配 / `role` 角色授予自动补齐 / `provision` 引导写入）。**与订阅的差别**：订阅是准入的**上界**——未订阅时准入必然无效（违反即拒绝写入，报 `100786`），但已写入的准入行**保留**，重新订阅即自动恢复（不变式 I3，取消订阅不级联删除准入行）。**与授权的差别**：授权不产生可用性，只有准入是门槛——写角色会在同事务**自动补准入**（不变式 I1，`source=role`），而撤销角色**不**回撤准入（单向）。常见误用：把「已订阅」当成「成员可用」、把「有角色」当成「能登录」 |
| 角色 ✅ | Role | 权限载体（租户内、按应用 `app_id` 作用域）。两套标识刻意分离：`code`（**跨系统授权契约值**，即 OIDC `groups` 取值，见下「角色编码」）+ `name`（应用内可读标识，同一应用内唯一）；另以 `source`（builtin 内置 / custom 自定义）区分产生方式、以 `admin_type`（admin / normal）标记**系统管理能力**（内置角色的 `admin_type` 禁改） |
| 角色编码 ✅ | Role Code | 下游按「`claim_prefix` + 编码」认自己的策略名，因此它是契约而非展示名。**只有两个来源**：产品锚点（`platform_admin`/`tenant_admin`）与**应用角色模板**（`application.role_template`，开通应用时物化到各租户）；**租户侧没有写入入口**——自建角色的编码恒为空串、不进入 `groups` 声明。下游策略是全局命名实体（一条策略全租户共用），若允许租户写编码，任何租户管理员都能造出一个撞上既有策略的编码从而自提权，详见 [application-integration-guide.md](application-integration-guide.md) §3.4 |
| 应用角色模板 ✅ | Application Role Template | 应用对外的契约角色清单（`application.role_template` = `[{code,name}]`，≤64 项、编码模板内唯一且不得占用产品锚点）。它是**单一事实源**：开通应用时物化到租户（`source=builtin`、租户侧只读），更新时对已开通租户做差量同步——**移除即从各租户撤下该角色并级联删除其成员/菜单授权**（故平台控制台必须二次确认） |
| 菜单 ✅ | Menu | 前端可访问的菜单/路由（树形，按应用 `app_id` 管理；`visibility` 分 public/member/admin 可见性门槛） |
| 用户-角色 ✅ | User-Role | 用户与角色的多对多关联（表 `user_role`）；属**授权层**——授权不产生可用性：写角色会在同事务**自动补**该应用下的准入（`source=role`），撤销角色**不**回撤准入；某用户能否使用该应用只由「准入」判定（见上） |
| 角色-菜单 ✅ | Role-Menu | 角色可访问菜单的授权（表 `role_menu`）；属**授权层**，是**准入之后**的应用内可见范围，不参与「能否登录/使用该应用」的判定（见上「准入」） |

> 业务资源级的细粒度权限（权限点 Scope / 资源 Resource / 角色-权限点 Role-Scope）**不属于 IAM 的授权模型**；IAM 只维护两类**令牌受众/scope 目录**：① 服务账号 `client_credentials` 的 `iam_api_resource` / `iam_service_account_scope`（机器令牌）；② MCP 用户委托授权的 `iam_api_resource`（`resource_kind=mcp`）/ `iam_api_resource_scope` / `iam_tenant_api_resource`（租户订阅）/ `iam_oauth_grant`（用户同意）。两者都只回答「能否给令牌、令牌带哪些 scope/aud」，**不替代**业务应用的细粒度鉴权（工具级权限、对象归属、租户内角色等仍由业务端自行实现）。

## 七、认证通道与凭证

| 术语 | 英文 | 说明 |
|---|---|---|
| 密码登录 | Password Login | 用户名/邮箱/手机号 + 密码（bcrypt）；对应下方「登录方式」中的密码组合 `username_password` / `email_password` / `phone_password`，受登录方式策略门禁 |
| 登录方式 ✅ | Login Method | **组合模型：登录方式 = 登录标识类型（`LoginIdentifierType`）× 凭证方式（`LoginCredentialType`）**，键为 `<identifier>_<credential>`（`model.LoginMethod`）；同一标识类型可对应多种凭证方式（如 `email_password` 与 `email_otp` 是两个独立方式），不再是单一标识类型。**本期只实现密码组合**：`username_password`（用户名 + 密码）/ `email_password`（邮箱 + 密码）/ `phone_password`（手机号 + 密码）；验证码组合 `email_otp` / `phone_otp` 尚未实现，配置写入会被拒（`NormalizeLoginMethods` 只接纳三种密码组合），旧标识类型值 `username`/`email`/`phone` 也不再是合法方式值；未来验证码落地时新增 `LoginMethod` 常量/枚举、在 `iam_application` 与 `iam_tenant` 各加**独立开关列（默认 `disable`）**与独立登录端点，**不复用密码开关**。`pkg/core/loginmethod.ClassifyIdentifier` 只判定标识类型（含 `@` = `email`；长度 ≥11 且以 `1` 开头 = `phone`；其余非空 = `username`），与查库分流同一实现；`/oidc/login` 再以 `model.LoginMethodFor(identifierType, password)` 求组合方式。策略分两层并取**交集**：应用级 `iam_application.allow_{username,email,phone}_password_login`（按请求 issuer + `client_id` 解析应用；CIMD URL 客户端经绑定策略解析到绑定应用）与 D 租户级 `iam_tenant.allow_{username,email,phone}_password_login`（仅 `isolation_mode=dedicated`，按请求 issuer 命中）；两层都是限制层，任何一层都不能扩大另一层允许范围，交集为空则不允许任何登录方式。开关列均为 `varchar(16)` 具名枚举（`AppUsernamePasswordLoginPolicy` 等 / `TenantUsernamePasswordLoginPolicy` 等）`enable`/`disable`，默认 `enable`；空值/历史行按启用，显式 `disable` 或非法存储值按关闭 fail-closed；D 租户配置随租户保留、不随主域切换/别名变化。生效交集由 `/oidc/login-config` 的 `loginMethods` 下发（组合方式固定顺序 `username_password` → `email_password` → `phone_password`；空数组 = 全部关闭），登录页按此动态展示；`/oidc/login` 在密码校验前门禁（票据 issuer 必须与请求 issuer 一致），未开放返回 `110019`（`AuthLoginMethodNotAllowedError`）并写登录失败审计（`detail` 含 `method:<组合方式>, reason:login method not allowed`） |
| 连接器 | Connector | **平台级全局对象**：外部身份源接入配置（OIDC/OAuth2 驱动；内置工厂提供 Google、GitHub、Microsoft Entra ID）。与 OAuth 客户端同层，由平台运营端统一管理（`/v1/platform/connectors*`，跨租户）；运行时授权/回调在 auth。一次认证可进入多租户，故连接器不归属单个租户 |
| 默认落租户 | Default Tenant | `connector.default_tenant_id`（实体 `DefaultTenantID`）：**自动创建用户时用户默认落在的租户**（准入门），非管理归属边界。仅当 `allow_auto_create_user=enable` 时有意义且必填；为空却开启自动开户则拒绝。仅作 autocreate 落租户决策点，其余为回显 |
| 登录风控 | Login Guard | 失败次数窗口与锁定（默认 5 次/5 分钟/锁 15 分钟） |
| 服务账号 ✅ | Service Account | 租户内的非人类主体（`iam_user.user_type=machine`，`person_id` 恒空、不可登录）；同时是 OAuth client：`client_id=sa_<iam_user.id>`、`sub=sa:<iam_user.id>` |
| 服务账号凭据 ✅ | Service Account Credential | `iam_service_account_credential`：`client_secret`（32 字节随机 secret，库只存 SHA-256 摘要 + 前缀）或 `public_key`（公开 JWK + `keyAlgorithm`，走 private_key_jwt）；一 SA 多凭据并存，`expires_at` 必填（缺省 90 天、最大 365 天）、`last_used_at`、`revoked_at` |
| API 资源 ✅ | API Resource | `iam_api_resource`：OAuth `resource`/`aud` 目录；`audience` 全局唯一（含软删）、大小写敏感、创建后不可改；`app_id` 空串 = app-less 资源（只做 scope 授权，如 `rpapi`、`iam_exchange`），非空 = app-bound（签发时走 `CheckUsable` 并产出 `groups`）。MCP 资源另带 `resource_kind=mcp`（仅 `mcp` 可被用户委托授权）、`owner_tenant_id`（资源归属租户）、`verification_status`（`pending`/`verified`/`failed`；`verified` 才能被授权）与同意页品牌字段（`description`/`logo_url`/`terms_url`/`privacy_url`）；审批/启用由管理面写入，不做启动期 seed |
| 资源 scope ✅ | API Resource Scope | `iam_api_resource_scope`：某 MCP 资源下可授 scope 定义（`resource_id` + `code` + `name`/`description` + `status`，租户作用域列 = 资源归属租户 `owner_tenant_id` 所在租户）。scope token 由资源 owner 维护；停用/删除的 scope 不再授予，grant 中已停用 scope 不续签 |
| 租户资源订阅 ✅ | Tenant API Resource Subscription | `iam_tenant_api_resource`：租户对某 MCP 资源的订阅（`tenant_id` + `resource_id` + `status=enable/disable`）。资源归属租户自用免订阅；其他租户必须持有启用订阅才能被授权/换码/刷新（取消订阅后旧 refresh 立即 `invalid_grant`） |
| scope 授权 ✅ | Service Account Scope | `iam_service_account_scope`：按 `(服务账号, API 资源)` 授予的 scope 集合（一 scope 一行，全量替换物理 DELETE + INSERT）；请求的 `scope` 必须是它的子集 |
| 机器令牌 ✅ | Machine Token | 带 `token_profile=resource_client_credentials` 的令牌，由**服务账号** `client_credentials`（`client_secret` / `private_key_jwt`）签发；`sub=sa:<iam_user.id>`、`client_id=sa_<iam_user.id>`、`aud=resource.audience`、`scope`，app-bound 带 `groups`；header `typ=at+jwt`、TTL 900s、无 refresh token；**不写 `token_usage`**（`Identity.IsMachine` 由已验证 profile 推导） |
| `groups` ✅ | Groups | 服务账号在 `aud` 对应应用内的角色 code 去重集合（JSON `[]string`，字典序）；仅 app-bound 资源出现，空集合省略，custom role 不出现；用 `Identity.HasGroup` / `RequireScopeAndGroup` 判定 |
| 通道 A ✅ | Channel A: Self-Serve Signup | 自助注册自然人并开通自己的租户（`POST /oidc/registerPerson` → `POST /oidc/createTenant`），注册人成为该租户**拥有者**（`user.owner_type=owner`）；门禁是应用级 `application.allow_person_create_tenant`（非全局开关） |
| 通道 B ✅ | Channel B: Join by Invite | 已登录用户凭邀请码加入**已有**租户（`POST /v1/auth/joinTenant`），加入者恒为**普通成员**；门禁是应用级 `application.allow_join_by_invite` 加邀请单自身有效——详见 [system-design.md](system-design.md) §5.1 |
| 入口策略 ✅ | Entry Policy | `application` 上按两条自助通道各一个的**具名枚举开关列**（`allow_person_create_tenant`：`AppPersonCreateTenantPolicy`、`allow_join_by_invite`：`AppJoinByInvitePolicy`，取值 `enable`/`disable`，列类型 `varchar(16)`；NULL ≡ `disable`）；判定时按调用方 `client_id` 解析应用后读取，解析不出应用一律拒绝（fail-closed） |

## 八、基础设施

| 术语 | 英文 | 说明 |
|---|---|---|
| 认证 Redis ✅ | Auth Redis | 存放 SSO 会话/授权状态/令牌元数据/SLO 队列的 Redis（多应用共享） |
| 中心会话 ✅ | SSO Session | Redis 中的认证态（`iam:oidc:sso_session:*`），对应浏览器 `iam_sso_session` Cookie（默认 host-only，见「仅本 Host 的 Cookie」） |
| 会话审计 ✅ | Session Audit | `iam_session` 表只追加记录**会话创建（登录）**，唯一键 `(issuer, session_id)`；该表无状态列，会话撤销时间由 `refresh_token.revoked_at` 承担 |
| 登录日志 ✅ | Login Log | `user_login_log` 表，每次密码登录的 IP/UA/时间 |
| 审计日志 ✅ | Audit Log | `audit_log` 表，业务操作审计（动作/目标/结果/详情） |
| 网关聚合 ✅ | Gateway | gateway 应用（:8100）单进程挂载 auth/platformadmin/tenantadmin + 目录域（`DomainDirectory`）；也是唯一挂载 Host 解析中间件的进程（v3 起常开、开关 `oidc.enableHostBinding` 已删除），并按 `pinnedTenant`/`dedicatedD` 决定是否作为「D 专用实例」 |
| 运行时设置 ✅ | Runtime Setting | 落库单表的运行期可按参数（通知通道、登录安全阈值/限流等），由平台管理台「系统设置」页维护（`/v1/platform/settings*`），**保存即生效、无需重启**；分组白名单由服务端声明，敏感项出参掩码 `******`。详见 [configuration-reference.md](configuration-reference.md) §9.3 |
| 初始化引导 ✅ | Bootstrap | 全新库第一次可用前的一次性写入：安装页 `POST /install/initialize` 触发 `pkg/seed.Bootstrap`，在单事务内写入平台租户 / 根部门 / 内置应用与 OAuth 客户端 / 菜单 / 角色 / 内置管理员 / 平台 console binding / 内置 app-less API 资源（`rpapi`、`iam_exchange`）；成功后端点**永久自锁**（再调报 `107000`），此后启动期不写任何数据 |
| 初始化令牌 ✅ | Bootstrap Token (`BOOTSTRAP_TOKEN`) | 引导写接口的唯一门禁：请求头 `X-Bootstrap-Token` 与部署侧配置的令牌比对。令牌有两个来源，**环境变量 `BOOTSTRAP_TOKEN` 优先、配置项 `install.bootstrapToken` 回落**（两者皆空时端点整体不可用，HTTP 503 / `107002`）；属**部署期一次性机密**，初始化完成后即应移除 |
| 未初始化守卫 ✅ | Bootstrap Guard | `pkg/middleware.BootstrapGuard`：库未初始化时把业务端点拦成 HTTP 409（`107004`），只放行 `/install` 与 `/oidc` 的健康检查 / 服务发现 / 登出端点；已初始化后常驻放行 |
