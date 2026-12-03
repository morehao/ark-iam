# 上下文传递与租户作用域

> 本文是「ctx 怎么传、租户隔离怎么生效、跨租户查询怎么写」的唯一权威文档；结论同步维护在 `AGENTS.md`「上下文传递与租户作用域（must）」与 `system-design.md` §7.1。
>
> 前提事实：含 `tenant_id` 列的表，其 SELECT/UPDATE/DELETE 由租户隔离插件（`pkg/dbclient/tenant_scope.go`）自动注入 `tenant_id = ?`；**ctx 未声明作用域时 fail-closed 报错**（`dbclient.ErrTenantScopeMissing`），绝不静默放行成跨租户读。

---

## 目录

1. [规范（写代码看这里）](#1-规范写代码看这里)
2. [测试约束](#2-测试约束)
3. [机制：作用域如何驱动隔离](#3-机制作用域如何驱动隔离)
4. [常见错误写法 vs 正确写法](#4-常见错误写法-vs-正确写法)
5. [守卫测试（可执行红线）](#5-守卫测试可执行红线)
6. [术语与关键代码索引](#6-术语与关键代码索引)

---

## 1. 规范（写代码看这里）

### 规则 1：controller 是唯一转换点，内层只收 `context.Context`

- **载体**：controller / middleware 用 `ctx.Request.Context()` 做**唯一一次**载体转换，此后 service → dao → 第三方（OIDC provider、glog、限流器）一律收纯 `context.Context`；生产引擎**不开启** `engine.ContextWithFallback`。
- **身份（谁在操作）走 DTO，不走 ctx**：controller 调 `identity.OperatorFromGin(ctx)` 填进请求 DTO 的 `Operator objidentity.Operator` 字段（`json:"-"`，客户端不可伪造；值嵌入、非指针），service 只读 `req.Operator`；没有 DTO 的方法用显式 `operator objidentity.Operator` 参数。
- **内层禁止 gin**：service / dao / core / audit 不得出现 `*gin.Context`，不得 import `gincontext` 与 `pkg/identity`（由 §5 的可执行守卫强制）。
- **租户作用域随 ctx 传递**：service 用 `dbclient.TenantIDFromContext(ctx)` 读当前租户，**不要**把 tenantID 塞进每个 DTO。
- **异步续跑**：用 `gincontext.AsyncContext(ctx)`——它保留取值与作用域，**但不带走 gin Keys 里的身份**，入队时须把 operator 放进任务载荷。
- **必须跨 `http.Handler` 边界搬运值**（如 zitadel `op.Provider` 只能看到 `*http.Request`）：用 `gincontext.WithRequestValue(ctx, key, value)`（全仓唯一的请求上下文写入口）。

身份与租户的分工是固定的两条线：

| 数据 | 来源 | 进入 service 的方式 |
|---|---|---|
| 操作人 userID / personID | access token → gin Keys | DTO 的 `Operator.UserID/PersonID`（或显式 `operator objidentity.Operator` 参数） |
| clientIP / userAgent | gin ctx | DTO 的 `Operator.ClientIP/UserAgent`（登录日志、审计需要） |
| OIDC client_id | `pkg/identity`（gin Keys 写侧） | DTO 字段（目前只有 `JoinTenantReq.ClientID` 需要） |
| 当前租户 ID | 中间件写入的**类型化租户作用域** | `dbclient.TenantIDFromContext(ctx)`；**不要**塞进每个 DTO |
| requestID / trace | gin Keys / 请求上下文 | 横切值，service 不读；日志从 ctx 取 |

| 场景 | 写法 |
|---|---|
| controller 调 service | `req.Operator = identity.OperatorFromGin(ctx)`，然后 `svc.X(ctx.Request.Context(), &req)` |
| service / dao / core / audit | 只出现 `context.Context`；身份读 `req.Operator`，租户读 `dbclient.TenantIDFromContext(ctx)` |
| 异步 / 后台续跑 | `gincontext.AsyncContext(ctx)` 带走取值与作用域、**不带走身份**——operator 必须进任务载荷 |
| 跨 `http.Handler` 搬运值 | `gincontext.WithRequestValue(ctx, key, value)` |

### 规则 2：作用域只能显式声明

禁止用「ctx 恰好没有作用域」表达跨租户可见——那会让上游一旦带上租户就变成静默误过滤（少读不报错、UPDATE 命中 0 行不报错）。

| 语义 | 声明方式 | 典型位置 |
|---|---|---|
| 当前租户（默认） | `gincontext.SetTenantScope(ctx, gcontext.CurrentScope(tenantID))` | 认证中间件写一次：`pkg/middleware/oidc_auth.go`（OIDC claims）、`pkg/middleware/apikey_auth.go`（API Key 归属租户） |
| 指定它租户 | `dbclient.ExplicitTenantContext(ctx, tenantID)` | 加入租户、平台侧运维他人租户、新建租户的根部门/成员/权限 |
| 跨全部租户 | `dbclient.CrossTenantContext(ctx)` | 按全局唯一键（client_id、API Key 摘要、refresh token 摘要、行 ID）反查、自然人级全局登出 |
| 非请求入口 | `gcontext.WithTenantScope(ctx, gcontext.AllScope()/CurrentScope(tenantID))` | 初始化引导 `svcinstall`、后台 worker、审计写入；`dbclient.CurrentTenantContext(ctx, tenantID)` 是非请求入口声明「当前租户」的便捷写法 |

`dbclient.ExplicitTenantContext(ctx, "")` **不等于**「所有租户」：显式作用域 tenantID 为空时判定为未声明，同样 fail-closed。

### 规则 3：新增全局表必须登记（双向守卫）

不含 `tenant_id` 列的新表要同步登记到 `pkg/dbclient/gorm.go` 的 `tenantScopeSkipTables`（当前：`person`、`person_email_verification`、`tenant`、`application`、`menu`、`user_identity`、`application_client_secret`、`connector`、`domain_ownership`），否则带租户上下文的查询会报 `no such column`。外部组件自建、非 `pkg/model` 实体的全局表登记在 `componentSkipTables`（当前：`core_setting`），与前者运行时合并生效。

登记清单由 `pkg/dbclient/tenant_scope_registry_test.go` 的 `TestTenantScopeSkipTablesRegistryMatchesEntities` 双向守卫，三种偏差都直接失败：

1. 实体声明了 `tenant_id` 却登记为跳过 → 该表的租户过滤被整体关闭（静默的隔离失效，比漏登记更危险）；
2. 实体未声明 `tenant_id` 却漏登记 → 带租户上下文的查询注入 `tenant_id` 过滤并报 no such column；
3. 登记了 `model.AllEntities()` 里不存在的表 → 陈旧登记或拼写错误。

守卫不修正任何一侧：不一致即失败，由人决定补登记还是移出清单。

---

## 2. 测试约束

`testutil.SetupSQLite` → `dbclient.RegisterDBForTest` 挂载**与生产同一份**租户隔离插件，测试里对租户表的断言查询同样必须带作用域：优先复用被测服务同一个**请求 ctx**；确需跨租户时显式 `dbclient.CrossTenantContext(...)` 并写一行理由。**禁止**用 `SetMissingTenantScopeMode(Warn)`、禁止跳过/弱化断言来「修绿」。

service 测试的写法与 controller 同构（各 service 测试包都有同名助手 `requestCtx` / `operatorOf`）：

```go
ginCtx := newTestCtx("t1", "op")                  // 写入租户作用域 + userID，并挂上 Request
req := &dtotenant.XxxCreateReq{ /* ... */ }
req.Operator = operatorOf(ginCtx)                 // 等价于 controller 的 identity.OperatorFromGin
svc.Create(requestCtx(ginCtx), req)               // requestCtx = ginCtx.Request.Context()
```

也可以完全绕开 gin 造上下文：`ctx, op := testutil.NewRequestCtx("t1", "op")`（`apps/platformadmin/testutil`），或直接 `dbclient.CurrentTenantContext(context.Background(), tenantID)`。

---

## 3. 机制：作用域如何驱动隔离

```mermaid
flowchart LR
    MW["中间件：<br>写入当前租户作用域"]
    RC["请求上下文：<br>gcontext.TenantScope 类型化载体"]
    GK["gin Keys：<br>gcontext.KeyTenantID 投影载体"]
    RES["tenantScopeResolver<br>返回 value / inject / declared"]
    MISS{"作用域已声明？"}
    PLUG["gormplugin<br>query 与 update 与 delete 注入 tenant_id 条件"]
    ERR["fail-closed<br>ErrTenantScopeMissing，不执行 SQL"]
    MW --> RC
    MW --> GK
    RC --> RES
    GK --> RES
    RES --> MISS
    MISS -- 是 --> PLUG
    MISS -- 否 --> ERR
```

| 组件 | 位置 | 说明 |
|---|---|---|
| 作用域值 | golib `biz/gcontext/scope.go` | `TenantScope{Kind,TenantID}`，`Kind ∈ {Current, Explicit, All}`；`TenantScopeFilter(ctx) (value, inject, declared)` 是「三类作用域 → 是否注入」的唯一翻译点 |
| 写入 / 异步 / 搬运 | golib `biz/gcontext/gincontext/scope.go` | `SetTenantScope`（写请求上下文，**仅对 Current** 投影 gin Keys）、`AsyncContext`/`AsyncContextWithTimeout`、`WithRequestValue` |
| 数据层 | ark-iam `pkg/dbclient/tenant_scope.go` | 三元 resolver（类型化优先，gin Keys 兜底）+ `handleMissingTenantScope`（默认报错，可切告警）+ `CrossTenantContext`/`ExplicitTenantContext`/`CurrentTenantContext` |
| 插件实现 | golib `dbaccess/gormplugin/scope.go` | `ScopeConfig{FieldName, Resolver, MissingScope, SkipTables}`；条件用 `clause.Column`（PG 生成 `"table"."tenant_id"`，方言安全）；**不覆盖 INSERT**（`tenant_id` 由实体显式赋值） |
| 挂载 | ark-iam `pkg/dbclient/gorm.go` | `UseTenantScopePlugin(db)` 服务与测试共用；`RegisterDBForTest` 同配置挂载（测试库与生产同隔离） |

**两层载体**：规范声明是请求上下文里的类型化作用域——跨 `http.Handler` 的协议层（zitadel `op.Storage`）、异步任务、第三方库同样可见，因此 OIDC 协议层不需要任何桥接代码。`SetTenantScope` 同时对 Current 投影 gin Keys，让 `gincontext.Get*String` 的既有读取点继续可用。代价是当类型化作用域缺失、只剩投影时，隔离结果由投影决定——由「唯一写入点 + fail-closed + 守卫测试 + 两类载体一致性测试」兜底。

**载体断言为 0**：`pkg/dbclient` 不对 ctx 做 `ctx.(*gin.Context)` 之类的动态类型断言，隔离不随调用方 ctx 类型变化。

**缺失作用域的处置开关**：`dbclient.SetMissingTenantScopeMode(dbclient.MissingTenantScopeWarn)` 把「未声明作用域」降级为告警放行，仅供测试与紧急回退，**不作为常规配置**。

---

## 4. 常见错误写法 vs 正确写法

### 4.1 用 ctx 类型表达作用域

```go
// ✗ 同一个方法，传哪种 ctx 决定要不要隔离；且不报错
userDao.GetListByCond(ctx, cond)                   // 注入 tenant_id = 当前租户
userDao.GetListByCond(ctx.Request.Context(), cond) // 不过滤，全租户

// ✓ 作用域由调用点显式声明，ctx 只有一种传法
userDao.GetListByCond(ctx, cond)                                                      // 当前租户（中间件已写）
dao.NewUserDao().GetByCond(dbclient.CrossTenantContext(ctx), &dao.UserCond{ /* … */ })              // 全局唯一键反查
dao.NewUserDao().GetByCond(dbclient.ExplicitTenantContext(ctx, tid), &dao.UserCond{ /* … */ })      // 指定租户
```

### 4.2 身份从 ctx 捞而不是走 DTO

```go
// ✗ service 里读 gin 上下文：内层重新依赖 gin，异步路径静默丢身份
func (svc *userSvc) Create(ctx *gin.Context) (*Resp, error) {
    userID := gincontext.GetUserIDString(ctx)
    /* … */
}

// ✓ 身份是显式业务输入：controller 用 identity.OperatorFromGin 填一次 DTO
req.Operator = identity.OperatorFromGin(ginCtx)
svc.Create(ginCtx.Request.Context(), &req)
```

### 4.3 用「没有作用域」表达跨租户

```go
// ✗ 依赖 ctx 缺省实现跨租户：上游一旦带上租户就静默误过滤（该查询按 (issuer, code) 跨租户定位）
client, err := dao.NewApplicationClientDao().GetByCond(context.Background(),
    &dao.ApplicationClientCond{Code: code, Issuer: issuer})

// ✓ 显式声明跨全部租户（按全局唯一键反查的唯一写法）
client, err := dao.NewApplicationClientDao().GetByCond(dbclient.CrossTenantContext(ctx),
    &dao.ApplicationClientCond{Code: code, Issuer: issuer})
```

### 4.4 新增全局表忘了登记

```go
// ✗ 新表的实体没有 tenant_id 列，却只在 pkg/model 里加了定义
type XxxEntity struct { /* 无 tenant_id 列 */ }

// ✓ 同步登记到 pkg/dbclient/gorm.go 的 tenantScopeSkipTables（注释写清「为何是全局表」）
var tenantScopeSkipTables = []string{
    /* … */
    model.TableNameXxx, // pkg/model 里声明的表名常量
}
```

登记后由 `TestTenantScopeSkipTablesRegistryMatchesEntities` 双向校验：少登记（查询报 `no such column`）与多登记（该表隔离被整体关闭）都会让测试失败。

---

## 5. 守卫测试（可执行红线）

四条红线都在 `pkg/dbclient/design_guard_test.go`，扫的是**真实源码**：约束被打破时测试当场失败并报出 `文件:行号`；只扫非测试 `.go`，注释行不计违规（守卫扫「代码是否违规」，不扫文档说明）。

| 红线 | 测试函数 | 判定口径 |
|---|---|---|
| ① 内层零 gin | `TestServiceLayerHasNoGinDependency` | 扫描内层目录（各 app 的 `internal/service`、`internal/core`、`internal/dao`，以及 `pkg/audit`、`pkg/core`、`pkg/dao`、`pkg/model`、`pkg/seed`、`pkg/dbclient`、`pkg/credential`、`pkg/code`、`pkg/config`、`pkg/object`）：出现 `*gin.Context` 或 `gincontext` 即失败 |
| ② 唯一转换点 | `TestRequestContextOnlyAtControllerBoundary` | 扫描 `pkg`、`apps` 全部非测试 `.go`：`.Request.Context()` 只允许出现在 `controller`/`middleware` 目录、文件名为 `controller.go` 的入站适配文件，以及 gin 适配/夹具包（`pkg/identity`、`pkg/appassembly`、`pkg/sso`、`pkg/oidckit`、`pkg/middleware`、`pkg/testsetup`、`apps/auth/internal/middleware`、各 `testutil`） |
| ③ 业务层不 import gin 侧身份 | `TestBusinessLayerDoesNotImportGinIdentity` | 内层目录不得 import `github.com/morehao/ark-iam/pkg/identity`（否则业务层绕过 DTO 重新从上下文捞身份） |
| ④ 隔离层与 gin 解耦 | `TestTenantScopeLayerDoesNotDependOnGin` | `pkg/dbclient` 非测试代码不得 import `gin-gonic/gin`、不得出现 `.(*gin.Context)` 断言 |

**机制测试**（`pkg/dbclient/tenant_scope_enforcement_test.go`）：`TestTenantScopeMissingFailsClosed`（报 `ErrTenantScopeMissing` 且 SQL 未执行）、`TestTenantScopeGinCtxEqualsRequestContext`（同一请求下两类载体生成的 SQL 与 Vars 逐字节相同）、`TestTenantScopeGinKeyProjectionAlsoDeclares`（只剩投影时仍声明作用域）、`TestTenantScopeAsyncContextKeepsScope`、`TestTenantScopeTypedCarrierOnGinContext`、`TestTenantScopeMissingWarnModeIsReversible`。

**协议层不退化**：`apps/auth/core/oidcop/protocol_scope_test.go` 的 `TestProtocolStoreDeclaresTenantScope` 用零作用域纯 ctx 覆盖协议层三类查询，新增协议层 DAO 访问时应在该测试里补断言。

---

## 6. 术语与关键代码索引

| 术语 | 释义 |
|---|---|
| tenant scope / 租户作用域 | 一次数据访问「是否被限定在某租户内」的语义；由 ctx 携带、在调用点显式声明 |
| 类型化载体 | 请求上下文里的 `gcontext.TenantScope` 值（规范声明，跨 `http.Handler` 可见） |
| 投影载体 | 同一 helper 写入 gin Keys 的 `gcontext.KeyTenantID`（兼容 `gincontext.Get*String` 的既有读取点） |
| fail-closed | 未声明作用域时拒绝执行 SQL 并返回 `ErrTenantScopeMissing`，而非静默放行 |
| 载体断言 | 对 ctx 做 `ctx.(*gin.Context)` 之类的动态类型断言——本设计全仓为 0 |

| 能力 | 位置 |
|---|---|
| 作用域类型与翻译 | golib `biz/gcontext/scope.go` |
| gin 写入 / 异步 / 跨 handler 搬运 | golib `biz/gcontext/gincontext/scope.go` |
| 插件与 fail-closed 钩子 | golib `dbaccess/gormplugin/scope.go` |
| resolver、显式声明原语、测试库挂载 | `pkg/dbclient/tenant_scope.go`、`pkg/dbclient/gorm.go` |
| 写入点（认证中间件） | `pkg/middleware/oidc_auth.go`、`pkg/middleware/apikey_auth.go` |
| 身份搬运（controller → DTO） | `pkg/identity/operator.go`、`pkg/object/objidentity/operator.go` |
| 接入规则（must） | `AGENTS.md`「上下文传递与租户作用域（must）」 |
| 安全设计定位 | `docs/design/system-design.md` §7.1 |
| 红线守卫与机制测试 | `pkg/dbclient/design_guard_test.go`、`pkg/dbclient/tenant_scope_enforcement_test.go`、`pkg/dbclient/tenant_scope_registry_test.go` |
