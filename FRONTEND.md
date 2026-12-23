# Ark IAM Frontend

IAM 管理平台前端，基于 React 18 + Vite + Ant Design 5.x 的 pnpm monorepo。

## 技术栈

- 框架：React 18 + TypeScript（strict）
- 构建工具：Vite 5
- 路由：React Router 7
- 认证：react-oidc-context / oidc-client-ts（OIDC Authorization Code + PKCE）
- UI 组件库：Ant Design 5.x（自定义主题 + 中文语言包）
- HTTP 客户端：Axios（统一 `{code, msg, data}` 信封处理 + 401 兜底登出）

## 设计约定

前端统一视觉风格 / 设计令牌 / 状态组件规范见 [`DESIGN.md`](./DESIGN.md)。令牌代码唯一事实源为 `packages/ui/src/theme.ts` 的 `tokens`（`brand` 为兼容别名），业务页面与组件一律引用 `tokens`/antd token，禁止硬编码色值；状态展示使用共享 `StatusTag/SuspendedTag/VerifiedTag/TypeTag/SourceTag`，时间格式化使用共享 `fmtTime`。

## 项目结构

```
<repo root>/
├── packages/                # 共享包（pnpm workspace）
│   ├── tsconfig/            # 共享 TS 配置
│   ├── types/               # 领域类型（auth / department / platform）
│   ├── api/                 # Axios 实例 + 全量领域 API 资源
│   ├── auth/                # OIDC Provider、租户切换、登出、鉴权守卫
│   └── ui/                  # 设计系统：主题、MainLayout、LoginPage、PageContainer 等
└── apps/                    # 前端应用与后端应用平铺在同一 apps/ 下
    ├── login-web/           # 登录页（:4000）— OP 登录 UI：凭证登录 / 多租户选择（非 OIDC Client）
    ├── platform-admin-web/  # 平台管理后台（:4001）— 用户/角色/菜单/部门/应用/OAuth客户端/租户/API 资源/域名/审计日志
    └── tenant-admin-web/    # 租户管理后台（:4002）— 部门/部门角色/部门用户/部门角色用户/服务账号/凭据/scope
```

依赖方向：`ui → auth → api → types`，业务 app 消费共享包。

## 构建与运行

```bash
# 安装依赖
pnpm install

# 开发模式（单应用）
pnpm dev              # 平台管理（:4001）
pnpm dev:login        # 登录门户（:4000）
pnpm dev:tenant       # 租户管理后台（:4002）

# 同时启动三个应用
pnpm dev:all

# 构建全部 / 单应用
pnpm build
pnpm build:web

# 类型检查
pnpm typecheck

# 测试
pnpm test:all
```

Vite dev server 将 `/v1` 与 `/oidc` 代理到后端网关 `http://localhost:8100`。

## 主要功能

### 平台管理后台（platform-admin-web）
- 菜单管理：菜单树 + CRUD（目录/菜单/按钮）
- 权限域 / 资源：细粒度权限配置
- 应用管理：应用 CRUD + 详情
- OAuth 客户端：客户端 CRUD、密钥轮换（创建即显示明文）
- API 资源：平台管理员维护 API 资源（audience / appID / status）
- 租户管理：租户 CRUD（类型/状态挂起与恢复）
- 租户应用：租户订阅关系管理
- 域名管理：域名 CRUD + 验证状态
- 审计日志：只读查询 + 详情（与菜单管理同属「平台管理」目录）
- 个人中心：个人信息、修改密码、会话管理（撤销单条/全部）
- 租户切换：多租户上下文切换
- **不含用户 / 角色页面**：两者按租户归属，只在租户管理后台管理（平台端不再提供跨租户用户目录与角色视图）

### 租户管理后台（tenant-admin-web）
- 部门管理：部门树 CRUD + 成员关系（primary/secondary/leader）
- 用户管理：真实用户 CRUD/部门/角色/第三方身份绑定/登录日志（原「服务账号」Tab 已迁出为独立一级菜单）
- 服务账号：一级菜单（`/service-account`）；详情五 Tab（凭据 / API 权限 / 角色 / 部门 / 基础信息）；凭据创建（类型选择、一次性 secret 弹窗、public_key/JWK 字段、有效期 30/90/180/365）、撤销、轮换提示；scope 授权；「凭据总览」为服务账号页内二级入口（不占一级导航）
- 角色管理：角色 CRUD、菜单授权、成员分配
- 租户动态菜单树由 `/v1/tenant/menus/tree` 下发

### 登录页（login-web）
- OIDC 凭证登录、多租户选择
- 定位：IAM OP 的登录 UI（非 OIDC Client/RP），凭证直接提交到 OP 内部端点 `/oidc/login`，不参与授权码流程；业务应用（platform-admin-web / tenant-admin-web）才是 OIDC Client

## 认证流程

1. 未登录访问任意页面 → `signinRedirect()` 跳转 `/oidc/authorize`
2. OP 校验 SSO 会话 → 凭证登录（login-web `/oidc/login`）或自动放行（`/oidc/sso-login`）
3. 多租户时选择租户（`/oidc/login/selectTenant`）→ 回跳 `/auth/callback` 拿 token
4. API 请求携带 `Bearer access_token`；401 / token 失效 → 清除本地 user 并回登录页
5. 全局登出：撤销 refresh token + SSO 会话 + back-channel 通知各已登录应用
