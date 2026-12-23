# 接入案例：Headlamp（服务端 Web UI + Kubernetes RBAC）

> 实测环境：Headlamp 0.46.0（in-cluster，Helm）、k3s v1.37.4、ark-iam（平台 issuer）。
> 适用于：自带 OIDC 的第三方 Web 应用，登录由应用后端完成（BFF、机密客户端），
> 并希望用 ark-iam 的应用角色（`groups`）控制下游权限。
> 按通用指南 §1.1 的分类，本案例属于**路径 A：现成支持 OIDC 的应用，页面配置不写代码**（Headlamp 自身不改代码，只配置 OIDC）；
> 它额外需要 kube-apiserver 侧信任 ark-iam，见 §3。通用步骤见 [application-integration-guide.md](application-integration-guide.md)（尤其 §3.5、§4.3）；本文只写 Headlamp 特有的判断与实测值。

## 1. 结论：链路分两段

Headlamp 不用改代码即可接入 ark-iam，但**要让集群 API 认 ark-iam 的令牌**，还必须配 kube-apiserver：

1. **Headlamp ↔ ark-iam**：OIDC 授权码 + PKCE，换回 `id_token`（含 `groups`）。
2. **Headlamp → kube-apiserver**：Headlamp 把 `id_token` 作为 `Authorization: Bearer` 转给 API server；
   API server 必须配置为信任 ark-iam 的 OIDC，再用 `groups` 经 ClusterRoleBinding 做 RBAC。

> 最容易漏的是第 2 段：只配 Headlamp 的 OIDC、不配 API server 时，登录能回到首页，但所有集群请求都会 **401**。

```mermaid
flowchart LR
    U["浏览器"] -->|"① 点「登入」"| HL["Headlamp<br>in-cluster · BFF<br>会话 Cookie"]
    HL -->|"② /oidc/authorize → 登录 → code"| IAM["ark-iam（OP）<br>issuer: https://iam.example.com/oidc"]
    HL -->|"③ code + code_verifier + client_secret<br>→ id_token（含 groups）"| IAM
    HL -->|"④ Bearer id_token"| API["kube-apiserver<br>OIDC 信任 ark-iam"]
    API -.->|"discovery / JWKS（按 issuer）"| IAM
    API -->|"⑤ groups → ClusterRoleBinding"| RBAC["K8s RBAC<br>ark-iam:cluster_admin → cluster-admin"]
```

## 2. 在 ark-iam 建应用、客户端和角色模板

按[通用指南 §3](application-integration-guide.md#3-创建应用与-oauth-客户端)创建：

| 项 | 示例值 | 说明 |
|---|---|---|
| 应用 `code` | `headlamp` | 名字随意；角色的 `groups` 只属于这个应用 |
| 角色模板 `roleTemplate` | `cluster_admin`、`cluster_viewer` | 下游分别是 K8s `cluster-admin`、`view`；模板编码即 `groups` 里的值 |
| 客户端 `code` | `headlamp_web` | 即 `client_id`，同时是令牌的 `aud` |
| `redirectURIs` | `https://headlamp.example.com/oidc-callback` | Headlamp 固定回调路径 `/oidc-callback` |
| `postLogoutRedirectURIs` | `https://headlamp.example.com/encoded-clusters/bWFpbg/login` | 见 §7「登出」；`bWFpbg` 是 cluster 名 `main` 的 base64url |
| `grantTypes` / `responseTypes` | `authorization_code` + `refresh_token` / `code` | 要自动续期就得带 refresh_token |
| `tokenEndpointAuthMethod` | `client_secret_basic` | Headlamp 是服务端换码（BFF），密钥只留在后端 |
| `requirePKCE` | `enable` | 字符串枚举（不能写 `true`）；机密客户端按策略强制 PKCE（默认 enable） |
| `defaultScopes` | `openid` `profile` `email` `offline_access` | 没有 `offline_access` 不会下发 refresh_token |

创建机密客户端后，按[通用指南 §3.3](application-integration-guide.md#33-创建客户端密钥仅机密客户端public-客户端跳过本节)创建一次密钥，明文只显示一次。
在平台管理台给目标租户**订阅**应用，再在租户管理台给成员分配 `cluster_admin` / `cluster_viewer`（或走 API，见[通用指南 §3.5](application-integration-guide.md#35-让应用对用户可用订阅授权与准入)）。
没订阅就没有模板角色可授；只准入不授角色 → 能登录，但 `groups` 为空。

## 3. 让 kube-apiserver 信任 ark-iam

k3s 把 kube-apiserver 参数写在 `/etc/rancher/k3s/config.yaml` 的 `kube-apiserver-arg` 下：

```yaml
kube-apiserver-arg:
  - "oidc-issuer-url=https://iam.example.com/oidc"
  - "oidc-client-id=headlamp_web"            # 必须等于 Headlamp 的 client_id / id_token 的 aud
  - "oidc-username-claim=preferred_username"
  - "oidc-username-prefix=ark-iam:"
  - "oidc-groups-claim=groups"
  - "oidc-groups-prefix=ark-iam:"
  - "oidc-ca-file=/etc/ssl/certs/ca-certificates.crt"   # issuer 是公网 Let's Encrypt 时用系统 CA 即可
  - "oidc-signing-algs=RS256"
```

重启 k3s（`systemctl restart k3s`）后，用 `kubectl get --raw=/readyz` 确认。此时用 ark-iam 的 `id_token` 调 API：

- 认证通过、但还没绑 RBAC → **403**，报错里能看到用户名 **`ark-iam:admin`**（前缀生效）；
- 绑完 RBAC → **200**。

```bash
# 群组名带 oidc-groups-prefix；不设前缀时才是裸的 cluster_admin
kubectl create clusterrolebinding headlamp-ark-iam-admin \
  --clusterrole=cluster-admin --group=ark-iam:cluster_admin
kubectl create clusterrolebinding headlamp-ark-iam-viewer \
  --clusterrole=view --group=ark-iam:cluster_viewer
```

> 验证时别拿带客户端证书的 kubeconfig 直接 `kubectl --token=… auth whoami`：客户端证书仍可能优先，结果会是 `system:admin`，看起来「通过」却其实没用 OIDC 令牌。用 `curl` 直接调 API server，或另建只带 token 的临时 kubeconfig。

## 4. Headlamp 侧 Helm 配置

chart `headlamp-0.46.0` 的 `config.oidc` 会映射成 `-oidc-*` 参数并写进 `oidc` Secret：

```yaml
config:
  oidc:
    issuerURL: "https://iam.example.com/oidc"
    clientID: "headlamp_web"
    clientSecret: "<只写进集群 Secret，用 helm values 文件时要 600 权限>"
    scopes: "profile,email,offline_access"   # Headlamp 自己会补 openid
    callbackURL: "https://headlamp.example.com/oidc-callback"
    usePKCE: true
    autoLogin: false                           # true = 未登录时自动跳 ark-iam
```

- `helm upgrade headlamp headlamp/headlamp -n headlamp --version 0.46.0 -f values.yaml`。
- 升级后 `GET https://headlamp.example.com/config` 里 `clusters[0].auth_type` 应为 `oidc`。
- 保持默认 `useAccessToken: false`：发往 API server 的是 **id_token**。`access_token` 里没有 `groups`（见通用指南 §4.3）。
- `scopes` 中加 `offline_access` 后，Headlamp 在 ID token 到期前会自动用 refresh token 换新（实测 refresh 响应仍带 `groups`）。

## 5. 登录时序（Headlamp 是弹窗 OIDC）

```mermaid
sequenceDiagram
    autonumber
    actor U as 浏览器
    participant HL as Headlamp
    participant OP as ark-iam（OP）
    participant API as kube-apiserver

    U->>HL: 打开 Headlamp，点「登入」
    HL->>U: 弹窗 /oidc?cluster=main&popup=true
    U->>OP: 302 /oidc/authorize（client_id、PKCE、state）
    OP-->>U: 无 SSO 会话时显示统一登录页
    U->>OP: 提交凭证（多租户时选租户）
    OP-->>U: 302 /oidc-callback?code=…&state=…
    U->>HL: GET /oidc-callback
    HL->>OP: 换 token（code + code_verifier + client_secret）
    OP-->>HL: id_token（含 groups）+ refresh_token
    HL->>U: 写会话 Cookie，通知 opener，关弹窗
    U->>HL: 加载 /c/main 概览
    HL->>API: Authorization: Bearer id_token
    API->>API: 验签 + 读 groups → RBAC 授权
    API-->>HL: namespaces / workloads
```

验收（实测）：`GET /clusters/main/me` 返回 `username` 与 `groups:["cluster_admin"]`；带该令牌经 Headlamp 代理调
`GET /clusters/main/api/v1/namespaces?limit=5` 返回 200。再点头像 →「登出」，应回到登录页且不在 ark-iam 旧会话里。

## 6. 踩坑清单

| 现象 | 原因 / 处理 |
|---|---|
| 能登录，但页面所有请求 401 | kube-apiserver 没配 `oidc-issuer-url` / `oidc-client-id`。查 Headlamp 日志里的 `API server rejected the forwarded bearer token (401)` |
| 登录了但 `groups` 为空 | 应用没给该租户订阅（没物化角色）、或没给成员分配角色、或只是「准入」了。见通用指南 §3.5 / Q11 |
| 群组绑定不生效 | 设了 `oidc-groups-prefix=ark-iam:`，ClusterRoleBinding 的 group 必须写全 `ark-iam:cluster_admin`；用 `oidc-groups-claim=groups` 指到 ID token 的 `groups` |
| 登出报 `invalid_request` / `post_logout_redirect_uri invalid` | 登出回跳是 Headlamp 按 `callbackURL` 生成的 `/encoded-clusters/<cluster 的 base64url>/login`，须逐字符登记到 `postLogoutRedirectURIs`；cluster 名 `main` → `bWFpbg` |
| PKCE 被拒 | 本案例 `requirePKCE=enable`（机密客户端可显式关闭），Headlamp values 必须 `usePKCE: true`（默认开启）；仍只接受显式 S256 |
| 用 access_token 看不到 `groups` | `groups` 只在 id_token / `/userinfo`；保持 Headlamp 默认 `useAccessToken=false`，否则 API server 拿到的 access_token 没有 groups |
| 用户能登录，但点了 `登入` 一直留在登录页 | 浏览器可能拦截弹窗（Headlamp 是 popup 登录）；允许本站弹窗，或改用「使用令牌」回退 |
| 只想用 OIDC、不保留 shared admin token | chart 默认创建 `headlamp-admin`（SA → cluster-admin）和「使用令牌」入口；确认回退路径不需要后，把 `clusterRoleBinding.create=false` 并重新 helm upgrade（谨慎） |

## 7. 与通用指南的对应

- 选 confidential/BFF 形态并选 PKCE：通用指南 §1.1、§4.3。
- `groups` 只来自 client 所属应用、且须订阅 + 授角色：§3.4、§3.5、FAQ Q11。
- `redirectURIs` / `postLogoutRedirectURIs` 精确匹配：§3.2、§8.1。
- 登出回跳：Headlamp 的 `callbackURL` 是 `/oidc-callback`，其 `getOIDCPostLogoutRedirectURL` 会把 path 改成
  `/encoded-clusters/<base64url(cluster)>/login`（源码 `backend/cmd/headlamp.go`）；所以白名单要登记这个生成出来的 URL，而不是单纯 `/logged-out`。
