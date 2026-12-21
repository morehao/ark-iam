# 部署手册（iam.nohowlab.top / 单机 Docker Compose）

> **k3s 部署**：k3s 清单与说明见 [k3s/README.md](k3s/README.md)（Kustomize；业务在 `ark-iam` namespace，PostgreSQL/Redis 在 `middleware`）。本手册是原单机 Docker Compose 部署方式，保留。

> 配套文件：`docker-compose.yml`（应用层）、`docker-compose.bundled.yml`（可选的数据层）、
> `nginx/iam.conf`、`nginx/proxy.inc`、`config/config.yaml.example`、`.env.example`。
> 项目侧机制见 [docs/design/run-and-deploy.md](../docs/design/run-and-deploy.md) 与
> [configuration-reference.md](../docs/design/configuration-reference.md)。
>
> 在**腾讯云**上从零开始？看 [tencent-cloud.md](tencent-cloud.md)：那份是控制台 + 服务器的
> 逐条操作序列（安全组、解析、证书、镜像加速、初始化、上线后动作），本文负责机制与配置语义。

## 0. 目标形态

| Host | 承载 | 反代到 |
|---|---|---|
| `iam.nohowlab.top` | 登录页 + 首次初始化向导（`/login`、`/install`），也是 **OIDC issuer**（`/oidc/*`） | gateway:8100 |
| `iam-platform.nohowlab.top` | 平台管理台（`platform_admin_web`） | gateway:8100 |
| `iam-tenant.nohowlab.top` | 租户管理台（`tenant_admin_web`） | gateway:8100 |
| `nohowlab.top` / `www` | 只做 301 → `https://iam.nohowlab.top` | — |

> 三个 Host 都平铺在裸域下一层，共用一张 `*.nohowlab.top` 泛域名证书。
> **不要**改成 `console.iam.nohowlab.top` 这种二级子域——那需要另外签发 `*.iam.nohowlab.top`。

```
浏览器 ──443──> nginx ──┬─ /            → /opt/ark-iam/web/{login,console,tenant}   (SPA 静态)
                        ├─ /v1/ /oidc/  → gateway:8100
                        └─ /config.json → gateway:8100
gateway:8100 ──> PostgreSQL / Redis     （已有实例，或 compose 自带容器）
```

**反代有两种落地形态，先确认 80/443 归谁**：

| 形态 | nginx 位置 | 配置来源 | compose 组合 | 适用 |
|---|---|---|---|---|
| **A. compose 自带 nginx** | compose 的 `nginx` 服务 | `nginx/iam.conf`（容器内 `/srv/*`） | base + `nginx.yml` | 专用服务器，80/443 空闲 |
| **B. 复用宿主机 nginx** | 宿主机的 `/etc/nginx` | `nginx/iam-host.conf`（root 指 `/opt/ark-iam/web/*`） | 仅 base | 80/443 已被别的站点占用（**本机现状**） |

三个文件按需叠加，`COMPOSE_FILE` 决定启动哪些服务：

```
docker-compose.yml         # gateway（必选）
docker-compose.bundled.yml # 可选：postgres + redis
docker-compose.nginx.yml   # 可选：nginx（80/443 必须空闲，否则端口冲突）
docker-compose.gateway-d.yml # 可选：D 租户自定义登录域的 tenant-pin 专用实例（127.0.0.1:8101）
```

> **v3 多 issuer（D 租户自定义域）**：v3 起公共 gateway 拒绝 kind=tenant 的 D Host（返 404），
> D 域必须由**专用实例**承载。做法：复制 `config/config.yaml` 为 `config-d.yaml`，仅把 oidc 段
> 设为 `dedicatedD: true` + `pinnedTenant: "<该租户id>"`（其余数据库/密钥/issuer 同公共实例），
> 在 `COMPOSE_FILE` 末尾追加 `docker-compose.gateway-d.yml`（监听 8101），并让宿主机 nginx 把该 D 域
> 反代到 `127.0.0.1:8101`（见 `nginx/iam-host.conf` 的 `iam-backup` 段）。每个 D 租户各需一个实例+端口。
> 也可用环境变量 `IAM_DEDICATED_D=true` / `IAM_PINNED_TENANT=<租户id>` 覆盖（优先级 env > yaml），
> 此时可复用同一份 config.yaml 靠 env 区分角色。

> 命名口径：本节按基础设施形态叫「A=compose 自带 nginx / B=复用宿主机 nginx」；
> [tencent-cloud.md](tencent-cloud.md) 的实操手册则把**复用宿主机 nginx（=本节 B，本机现状）**作为
> 推荐主线 A、把 compose 自带 nginx（=本节 A）作为附录主线 B。两处是同一组形态，按「nginx 在 compose
> 还是宿主机」对齐即可。
>
> 复用宿主机 nginx 的完整操作（站点安装、HTTP-01 证书、启动）见 [tencent-cloud.md](tencent-cloud.md)
> §1.4、§5.4；compose 自带 nginx 与泛域名证书见该文「附录 A」。

### 部署事实表（本机上线后的固定事实）

| 项 | 位置 / 值 |
|---|---|
| 源码（镜像构建上下文） | `/opt/ark-iam/src`（宿主 nginx 形态下不参与运行） |
| compose 与 nginx 配置 | `/opt/ark-iam/deploy`；宿主机站点 `/etc/nginx/sites-available/iam.conf` + snippets `iam-proxy.inc` |
| 运行配置 | `/opt/ark-iam/config/config.yaml`（0600） |
| 签名私钥 | `/opt/ark-iam/secrets/oidc-key.pem`（0600，挂到容器 `/app/secrets/`） |
| 证书 | `/opt/ark-iam/certs/{fullchain.pem,privkey.pem}`（acme.sh 签发 + 自动续期） |
| 前端静态 | `/opt/ark-iam/web/{login,console,tenant}` |
| 应用日志 | 容器 `/var/log/ark-iam` → 宿主机 `/opt/ark-iam/logs`（**未配轮转**，见 TODO） |
| 备份目录 | `/opt/ark-iam/backup`（**cron 未配**，见 TODO） |
| 容器 | `ark-iam-gateway-1`(:8100，仅 127.0.0.1)、`ark-iam-postgres-1`、`ark-iam-redis-1` |
| 对外端口 | 仅 80/443（宿主 nginx） |

**为什么控制台必须独立 Host**：`/config.json` 按请求来源（`Referer`/`Origin`）的 `scheme://host`
决定下发哪个 OIDC `client_id`（`pkg/appassembly/config_endpoint.go` 的 `resolveConsoleClientID`）。
两个控制台挤在同一 Host 的不同路径下时，两者都会拿到 `platform_admin_web`，租户控制台登录必败。

**数据层两种模式**（compose 用 `COMPOSE_FILE` 一行切换，详见 §3）：

| 模式 | compose 起什么 | 开关 |
|---|---|---|
| **A. 使用已有 PG / Redis**（默认） | gateway + nginx | `.env` 里 `COMPOSE_FILE` 保持注释 |
| **B. 顺便起一套容器** | gateway + nginx + postgres + redis | `.env` 里 `COMPOSE_FILE=docker-compose.yml:docker-compose.bundled.yml` |

两种模式对 gateway 都是同一份二进制、同一份 `config.yaml`，**只有连接信息不同**。

---

## 1. 上线前确认

1. **DNS**：四条 A 记录指向服务器公网 IP
   ```
   iam.nohowlab.top          A  <公网IP>
   iam-platform.nohowlab.top  A  <公网IP>
   iam-tenant.nohowlab.top   A  <公网IP>
   nohowlab.top              A  <公网IP>     # 只做 301 → iam.nohowlab.top
   ```
   （证书是泛域名也仍需要记录名解析；`www` 可选，`iam.conf` 里 `www` 与裸域都 301 到 `iam`）
2. **安全组 / 防火墙**：放行 `22`、`80`、`443`；**不要**放行 5432 / 6379 / 8100。
3. **证书**：两条路都能用，`fullchain.pem`（含中间证书）与 `privkey.pem` 放到 `/opt/ark-iam/certs/`，文件名固定。
   - **多域名证书（HTTP-01，本机采用）**：acme.sh 一张证书覆盖 5 个名字，无需 DNS API Token，见 [tencent-cloud.md](tencent-cloud.md) §1.4；
   - **腾讯云签发的泛域名证书（DNS-01）**：从控制台下载 Nginx 格式后上传，见下一条。
   ⚠️ `*.nohowlab.top` 只覆盖**一层**子域：`iam.` / `iam-platform.` / `iam-tenant.` 都在覆盖范围内，
   但**不覆盖裸域** `nohowlab.top`（301 那个 Host 需要它）。证书 SAN 应同时包含
   `nohowlab.top` 与 `*.nohowlab.top`。
   ⚠️ 腾讯云的**免费证书是单域名、90 天**（SAN 只有 `nohowlab.top` + `www`），三个子域一个都不覆盖——
   拿到证书先跑下面这条命令，没看到 `DNS:*.nohowlab.top` 就先解决证书再往下走（见
   [tencent-cloud.md](tencent-cloud.md) §1.4 与附录 A.1）。
   核对：`openssl x509 -in fullchain.pem -noout -text | grep -A1 "Subject Alternative Name"`

---

## 2. 服务器初始化

```bash
# Ubuntu / Debian；CentOS 用 dnf install -y docker-ce docker-compose-plugin
curl -fsSL https://get.docker.com | sh
systemctl enable --now docker

# 国内服务器建议配镜像加速（地址在各大云厂商「容器镜像服务」控制台开通）
sudo mkdir -p /etc/docker
sudo tee /etc/docker/daemon.json >/dev/null <<'JSON'
{ "registry-mirrors": ["https://<你的加速器地址>.mirror.aliyuncs.com"] }
JSON
sudo systemctl restart docker

# 目录布局
sudo mkdir -p /opt/ark-iam/{src,config,secrets,web/login,web/console,web/tenant,certs,logs,backup}
sudo chown -R "$USER":"$USER" /opt/ark-iam
```

> 宿主机路径与 compose 文件位置解耦：全部通过 `.env` 的 `SRC_DIR` / `WEB_ROOT` / `CERT_DIR` /
> `IAM_CONFIG` / `IAM_SIGNING_KEY` / `LOG_DIR` 指定，默认就是 `/opt/ark-iam/*`。

---

## 3. 数据层：用已有实例，还是让 compose 自带

### 模式 A：使用已有的 PostgreSQL / Redis（默认）

compose 只起 `gateway` + `nginx`，连接信息由 `config.yaml` 决定。前置条件：

1. **PostgreSQL ≥ 13**，一个**独立库**（建议库名 `iam`）与一个可建表的账号；
   表结构不用手工建——gateway 启动时 `AutoMigrate` 自动建（只增不删）。
   ```sql
   CREATE DATABASE iam;
   CREATE USER iam WITH PASSWORD '...';
   GRANT ALL PRIVILEGES ON DATABASE iam TO iam;
   \c iam
   GRANT ALL ON SCHEMA public TO iam;   -- PG 15+ 起 public schema 默认不再给普通用户建表权
   ```
2. **网络可达**：
   - 远端实例（云 RDS / 另一台机器）：确保安全组放行本机出口，配置里直接写主机名或 IP；
   - 跑在**本机宿主机**上：配置里主机写 `host.docker.internal`（compose 已加 `host-gateway`）。
     若它只监听 `127.0.0.1`，还要放行 docker 网段（`172.16.0.0/12`）或改监听地址，
     否则容器连不进去——这是这种方式最常见的坑。
3. **Redis ≥ 5**，支持「无认证」或「密码认证（AUTH）」。
   共用同一实例没问题（本项目键名带 `iam:` 前缀，如 `iam:oidc:*`），也可换 `db` 索引进一步隔离。
   建议开启持久化（AOF/RDB）：SSO 会话与授权码都在里面，丢了的代价是所有人重新登录。
4. `config.yaml` 里填：
   ```yaml
   db_configs:
     - dsn: "postgres://iam:<口令>@host.docker.internal:5432/iam?sslmode=disable&TimeZone=Asia/Shanghai"
       service: iam
   redis_config:
     addr: host.docker.internal:6379
     password: "<口令>"     # 无口令留空 ""
     db: 0
   ```
   - 云 RDS 通常强制 SSL：`sslmode=require`；
   - 口令含 `@ : / ? #` 等字符要 **URL 编码**，否则 DSN 会错位。

**已知限制**：Redis 只读取 `addr` / `password` / `db`（`pkg/appassembly` 的 `RedisConfig`），
**不支持 ACL 用户名与 TLS（`rediss://`）**。若你的实例强制 ACL 或只开 TLS，需要先扩展该结构体。

### 模式 B：让 compose 顺带起 PG + Redis

```bash
# deploy/.env 里取消注释这一行
COMPOSE_FILE=docker-compose.yml:docker-compose.bundled.yml
# 并设置两个口令
POSTGRES_PASSWORD=<openssl rand -hex 24>
REDIS_PASSWORD=<openssl rand -hex 24>
```

叠加文件会把 `postgres` / `redis` 加进同一个内部网络（**不映射宿主端口**），
并让 gateway 等它们 `healthy` 再启动。此时 `config.yaml` 里主机名写
`postgres:5432` 与 `redis:6379`。

> 切换模式前先备份（`pg_dump`）。`docker compose down` 不会删卷，删数据要显式 `down -v`。

---

## 4. 生成密钥与口令

在服务器上执行，把输出分别填进 `.env` 与 `config.yaml`（**不要把口令写进仓库**）：

```bash
cd /opt/ark-iam/secrets
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out oidc-key.pem
chmod 600 oidc-key.pem

openssl rand -base64 24  # → GOLIB_AES_KEY（32 字符，core_setting 敏感项加密）
openssl rand -hex 32     # → oidc.encryptionKey（授权码加密，SHA-256 派生，任意长串均可）
openssl rand -hex 32     # → jwt.signKey
openssl rand -hex 32     # → BOOTSTRAP_TOKEN（只在首次初始化那一次用）
openssl rand -hex 24     # → POSTGRES_PASSWORD / REDIS_PASSWORD（仅模式 B 需要）
```

> `oidc-key.pem` 是 OP 的签名私钥。**首次初始化之后再换**，RP 侧旧 `kid` 全部失效、
> 已签发 token 都要等过期，务必第一次就定好并纳入备份。

---

## 5. 构建前端并上传

在**本地仓库根**执行（前端只需要静态产物，服务器不需要 Node）：

```bash
nvm use             # 仓库 .nvmrc 锁 Node 26.x；pnpm 12 不支持 Node 20 及以下
pnpm install
pnpm build:login    # → apps/login-web/dist
pnpm build:web      # → apps/platform-admin-web/dist
pnpm build:tenant   # → apps/tenant-admin-web/dist

rsync -az --delete apps/login-web/dist/          root@<HOST>:/opt/ark-iam/web/login/
rsync -az --delete apps/platform-admin-web/dist/ root@<HOST>:/opt/ark-iam/web/console/
rsync -az --delete apps/tenant-admin-web/dist/   root@<HOST>:/opt/ark-iam/web/tenant/
```

> 三个站点都按**根路径**部署（构建时不要设 `base=/xxx/`）：nginx 用 `try_files ... /index.html`
> 兜住 SPA 路由，前端自身按 `window.location` 探测挂载前缀。

---

## 6. 上传后端源码并构建镜像

```bash
# 本地仓库根 → 服务器（只同步源码；密钥/配置/前端产物不参与）
rsync -az --delete \
  --exclude node_modules --exclude .git --exclude .dsh --exclude .tmp \
  --exclude output --exclude 'apps/*/dist' --exclude 'packages/*/dist' \
  ./ root@<HOST>:/opt/ark-iam/src/

# deploy 目录只需同步一次（之后内容相对稳定）
rsync -az deploy/ root@<HOST>:/opt/ark-iam/deploy/
```


> **首选本地构建再传镜像**（服务器不编译）：4 GiB 内存的机器跑全量 Go 编译会把宿主 swap 打满，
> 连 sshd 一起拖死（2026-12-02 实际发生过）。命令见 [tencent-cloud.md](tencent-cloud.md) §6.4。
> 只有在内存 ≥ 8 GiB 的机器上才建议走下面的服务器构建。

服务器上构建（首次会拉 Go 工具链镜像，几分钟）：

```bash
cd /opt/ark-iam/deploy
cp .env.example .env      # 填 GOLIB_AES_KEY；模式 B 再填两个数据层口令
SRC_DIR=/opt/ark-iam/src docker compose build gateway
```

> 服务器拉镜像/编译慢时，可在本地用 buildx 打 linux/amd64 镜像再传：
> ```bash
> docker buildx build --platform linux/amd64 -t ark-iam-gateway:local \
>   -f apps/gateway/scripts/Dockerfile --load .
> docker save ark-iam-gateway:local | gzip | ssh root@<HOST> 'gunzip | docker load'
> ```
> 之后 `docker compose up -d` 会直接用已存在的 `ark-iam-gateway:<IMAGE_TAG>`。

---

## 7. 写配置

```bash
cd /opt/ark-iam
cp /opt/ark-iam/src/deploy/config/config.yaml.example config/config.yaml
chmod 600 config/config.yaml
vim config/config.yaml
```

必改项（文件里以 `CHANGE_ME` 标出）：

| 项 | 值 |
|---|---|
| `db_configs[0].dsn` | 模式 A：已有 PG 的 `host:port/库` 与口令；模式 B：`postgres:5432` |
| `redis_config.addr` / `password` | 模式 A：已有 Redis 地址与口令；模式 B：`redis:6379` + `REDIS_PASSWORD` |
| `oidc.encryptionKey` | 第 4 步生成 |
| `jwt.signKey` | 第 4 步生成 |
| `oidc.issuer` / `oidc.consoles.*` | 已按三个正式域名填好，确认无误 |

同时在 `deploy/.env` 里补：

```bash
SRC_DIR=/opt/ark-iam/src
BOOTSTRAP_TOKEN=<第 4 步生成的随机串>   # 仅首次初始化期间保留
```

> `oidc.consoles` 是"只写一次"的：初始化时写进两个内置 OIDC 客户端的回调白名单，之后改配置
> **不会**回写。要改只能到平台控制台「OAuth 客户端」页手工改 `redirect_uris`。所以先定域名、再初始化。

---

## 8. 首次启动 + 初始化

```bash
cd /opt/ark-iam/deploy
docker compose up -d

docker compose ps
curl -s http://127.0.0.1:8100/install/status
# → {"initialized":false,...} 属正常（业务接口此时被 BootstrapGuard 拦成 409，是预期行为）
```

连不上数据层时先看日志（`docker compose logs --tail=50 gateway`）：

| 日志 | 含义 |
|---|---|
| `connection refused` / `i/o timeout` | 地址或防火墙不对；宿主机上的实例可能只监听 `127.0.0.1` |
| `password authentication failed` | 口令错，或 DSN 未 URL 编码 |
| `no pg_hba.conf entry` | PG 侧未放行 docker 网段 |
| `WRONGPASS` / `NOAUTH` | Redis 口令缺失或错误 |

浏览器打开 **https://iam.nohowlab.top/install**（`nginx/iam.conf` 里 `/install/initialize` 默认只放行
`127.0.0.1` 与一个占位 IP —— 先把它改成你的运维出口 IP，`curl ifconfig.me` 可查）：

1. 租户名（默认「平台运营中心」）；
2. 初始管理员用户名 / 口令 / 姓名 / 邮箱或手机号 —— 口令需 8–128 位、大小写+数字；
3. 核对内置数据 → 粘贴 `BOOTSTRAP_TOKEN` → 提交。

成功后端点**永久自锁**（再次调用 409），页面回显管理员用户名与控制台入口。

---

## 9. 验收

```bash
curl -s https://iam.nohowlab.top/oidc/.well-known/openid-configuration | head -c 400
curl -s https://iam.nohowlab.top/oidc/keys | head -c 200
curl -s https://iam.nohowlab.top/install/status

# 期望：前两条 platform_admin_web，第三条 tenant_admin_web（带 Referer 才是真实浏览器行为）
curl -s https://iam.nohowlab.top/config.json
curl -s -H 'Referer: https://iam-platform.nohowlab.top/login' https://iam-platform.nohowlab.top/config.json
curl -s -H 'Referer: https://iam-tenant.nohowlab.top/login'  https://iam-tenant.nohowlab.top/config.json
```

浏览器侧逐项过：

- [ ] `https://iam.nohowlab.top/login` 能打开（不是 404 / 证书错误）
- [ ] `https://iam-platform.nohowlab.top` 跳登录 → 初始管理员登录成功、侧栏菜单出现
- [ ] `https://iam-tenant.nohowlab.top` 能用同一账号登录（租户管理员视角）
- [ ] 平台控制台登出后，刷新租户控制台立即回登录页（共享 Redis 的会话活性校验生效）
- [ ] 控制台静置超过 token 有效期后仍能续期（iframe 静默续期没被 CSP 挡住）
- [ ] `https://iam-platform.nohowlab.top/config.json` 返回 `clientId: platform_admin_web`

---

## 10. 初始化后收口（必做）

```bash
cd /opt/ark-iam/deploy
sed -i 's/^BOOTSTRAP_TOKEN=.*/BOOTSTRAP_TOKEN=/' .env
docker compose up -d gateway          # 重建容器，环境里不再有令牌
```

再收紧 `nginx/iam.conf` 的 `/install/initialize`：

- 删掉 `allow <你的IP>;`，只留 `allow 127.0.0.1 / ::1` + `deny all`；或整段 `location` 删掉；
- `docker compose exec nginx nginx -t && docker compose exec nginx nginx -s reload`

---

## 11. 日常运维

**升级前端**：本地重新 build → rsync 到 `/opt/ark-iam/web/*`，nginx 直接读磁盘，**不需要 reload**。

**升级后端**：

> ⚠️ **不要在 4 G 内存的机器上跑 `docker compose build`**。7 个 Go 模块全量编译会把宿主内存打满，
> 连 sshd 一起拖死（2026-12-02 实际发生过一次，只能从控制台强制重启）。改用「本地交叉编译 + 传镜像」，
> 命令见 [tencent-cloud.md](tencent-cloud.md) §6.4。

```bash
# 🖥 本地：交叉编译 → 打最小镜像 → save | ssh load（见 [tencent-cloud.md](tencent-cloud.md) §6.4），约 30 秒
docker save ark-iam-gateway:2026-12-15 | gzip -1 | ssh root@<IP> 'gunzip | docker load'

# ☁ 服务器：切 tag 重建（不再 build）
cd /opt/ark-iam/deploy
sed -i 's/^IMAGE_TAG=.*/IMAGE_TAG=2026-12-15/' .env
docker compose up -d gateway
```

**回滚**：旧镜像还在本地，`IMAGE_TAG=<旧版本> docker compose up -d gateway`。

**备份**（每日 cron，含 DB + 配置 + 密钥 + 证书）：

```bash
mkdir -p /opt/ark-iam/backup
cd /opt/ark-iam/deploy

# 模式 B（自带容器）
docker compose exec -T postgres pg_dump -U iam -d iam -Fc > /opt/ark-iam/backup/iam-$(date +%F).dump

# 模式 A（已有实例）：用一次性 pg_dump 容器连过去
docker run --rm --add-host host.docker.internal:host-gateway \
  -e PGPASSWORD='<口令>' postgres:16-alpine \
  pg_dump -h host.docker.internal -U iam -d iam -Fc > /opt/ark-iam/backup/iam-$(date +%F).dump

tar czf /opt/ark-iam/backup/secrets-$(date +%F).tgz -C /opt/ark-iam config secrets certs
```

> 模式 A 下 Redis 的持久化由你自己的实例负责；本系统只依赖它存会话与授权码，
> 最坏情形是全员重新登录。

**日志**：`docker compose logs -f gateway`；文件日志在 `/opt/ark-iam/logs/`（容器 stdout 已按 20MB×5 轮转）。

**证书续期**：泛域名只能 DNS-01。续期后覆盖 `/opt/ark-iam/certs/{fullchain,privkey}.pem`，再
`docker compose exec nginx nginx -s reload`。

**版本升级后的菜单**：内置菜单只在首次初始化写入一次，升级新增的菜单不会自动下发——
`make print-builtin-menus` 对比后到「菜单管理」页手工补录（见 run-and-deploy.md §2.6）。

---

## 12. 排障

| 现象 | 排查 |
|---|---|
| 502 Bad Gateway | `docker compose ps` 看 gateway 是否 healthy；`docker compose logs gateway` 多半是配置校验失败（非 dev 强制 `cookieSecure=true` / `allowInsecure=false` / 签名密钥 / `encryptionKey`）或数据层连不上（见 §8 日志表） |
| 前端白屏、控制台报 `/config.json` 404 | nginx 少了 `location = /config.json`；或请求打到了错误 Host |
| 登录后 401 | `oidc.audiences` 或 issuer 写错；Redis 是否与 issuer 同实例（单机只有一个 gateway，通常是配置写错） |
| 租户控制台登录失败，平台控制台正常 | `/config.json` 返回的 `clientId` 仍是 `platform_admin_web` —— 检查 `oidc.consoles.tenantAdminWeb` 的 host 与访问 Host 是否一致 |
| 回调报 redirect_uri 不匹配 | `oidc.consoles` 在**初始化前**没定好；去「OAuth 客户端」页改 `redirect_uris` |
| 控制台闲置一会儿就被踢回登录页 | 登录页响应头带了 `X-Frame-Options: SAMEORIGIN`，掐死了静默续期 iframe；用 CSP `frame-ancestors` |
| `/install/initialize` 返回 503 | 环境变量 `BOOTSTRAP_TOKEN` 与 `install.bootstrapToken` 都为空 |
| `/install/initialize` 返回 409 | 已初始化且永久自锁；要重来只能删库重建（run-and-deploy.md §2.3） |
| 所有业务接口 409 | 库还没初始化（错误码 `107004`），按 §8 完成引导 |
| `docker compose up` 后 gateway 立刻退出 | 多半是 `secrets/oidc-key.pem` 不存在，Docker 把它建成了**目录**；删掉目录重建文件 |
| 宿主机已有 PG，容器连不上 | PG 只监听 `127.0.0.1`；放行 docker 网段或改 `listen_addresses`（见 §3 模式 A） |
