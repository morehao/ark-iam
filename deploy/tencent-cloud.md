# 腾讯云 CVM 部署与上线（操作手册）

> 本文是**可直接照做的操作序列**：控制台点什么、服务器敲什么、按什么顺序。
> 配置项语义、数据层两种模式（已有实例 / compose 自带容器）、完整排障表见 [README.md](README.md)；
> 项目侧机制见 [run-and-deploy.md](../docs/design/run-and-deploy.md) 与
> [configuration-reference.md](../docs/design/configuration-reference.md)。
>
> **执行位置**：`🖥 本地` = 你的开发机；`☁ 服务器` = SSH 登进 CVM 之后。

## 0. 先定部署形态（动手前的唯一决策）

一台机器部署 ark-iam，先回答两个问题：**80/443 归谁**、**证书怎么来**。两条主线，选一条走到底。

| | **主线 A（推荐：本仓库实际形态）** | 主线 B（专用服务器） |
|---|---|---|
| 适用 | 80/443 已被宿主机 nginx 占用（同机还有别的站点），或想复用现有 nginx | 全新专用服务器，80/443 空闲 |
| nginx 位置 | **宿主机 nginx**（`/etc/nginx`） | **compose 自带 nginx 容器** |
| 站点配置 | `nginx/iam-host.conf` + `nginx/proxy.inc` | `nginx/iam.conf`（容器内 `/srv/*`） |
| 证书 | **HTTP-01 多域名，一张证书覆盖 5 个名字** | 泛域名证书（DNS-01 或付费 DV） |
| compose 组合 | `docker-compose.yml`（+ `bundled.yml`，若自带数据层） | `docker-compose.yml` + `nginx.yml`（+ `bundled.yml`） |

**默认按主线 A 走**：它不需要 DNSPod Token、不需要付费证书、证书名字当前固定、一次配好自动续期。数据库/Redis 再单独选（§3：用已有实例 / compose 自带容器），与上面两个问题正交。

> 想用泛域名证书覆盖任意新增子域，或 80/443 完全空闲想全托管给 compose，就看 **[附录 A](#附录-a专用服务器形态compose-自带-nginx--泛域名证书)**，那是主线 B 的完整步骤。

### 0.1 是否需要「租户自定义域名 / 多 issuer」（第三个决策，与上面正交）

若只是自己用的平台（平台台 + 内置租户台，域名固定），保持默认 `oidc.enableHostBinding: false`（**单 issuer**：一条 issuer、一张证书，本手册后面默认如此），**跳过 §11 即可**。

若要支持「不同租户绑各自的域名、各自一套 issuer」（多 issuer / SaaS 形态），需要在上面基础上追加：
- **证书按域独立**：每个自定义域**单独签一张证书**（客户域是外部资源，独立签发/续期，故障不连累主站；不要并进主站多 SAN 证书，否则每加一个租户都要重签主站证书、且受单证书 100 名上限与速率限制约束）。见 §1.4.1。
- 每一自定义域加一个 nginx `server` 块（反代 gateway、Host 透传）+ 一条 A 记录指向本机。见 §5.4.1。
- `enableHostBinding: true` + D 租户建租/激活/启用 binding 的操作闭环。见 §11。


---

## 1. 腾讯云控制台（约 10 分钟）

### 1.1 购买 CVM

| 项 | 选择 |
|---|---|
| 地域 | 离用户最近的（与备案省份无关） |
| 镜像 | Ubuntu Server 22.04 LTS 64 位 |
| 规格 | **2 核 4G 起**（构建走本地交叉编译，4G 只跑运行足够；2C2G 仅运行也偏紧） |
| 系统盘 | 高性能云硬盘 50G 起 |
| 公网 | 分配公网 IPv4，按流量计费（新站更省） |
| 登录方式 | **密钥对**（新建时 `.pem` 只给下载一次，存好） |
| 其他 | 勾选免费开通云监控 |

记下**公网 IP**，下文记为 `<IP>`。

### 1.2 配安全组

实例 → 更多 → 安全组 → 编辑规则。**入站只留三条**，其余删除：

| 协议端口 | 来源 | 说明 |
|---|---|---|
| `TCP:22` | `<你的出口 IP>/32`（`curl ifconfig.me`） | 出口 IP 不固定就 `0.0.0.0/0` |
| `TCP:80` | `0.0.0.0/0` | 只做 301 跳 https（HTTP-01 续期也走 80） |
| `TCP:443` | `0.0.0.0/0` | 业务入口 |

出站保持默认 `ALL`（拉镜像需要）。**不要**开 5432 / 6379 / 8100。

### 1.3 添加域名解析

DNSPod / 云解析 DNS → 域名 → 添加记录，四条 A 记录（全部指向 `<IP>`，TTL 600）：

| 主机记录 | 说明 |
|---|---|
| `iam` | 登录页 + OIDC issuer（SSO 会话 Cookie 落在这个域） |
| `iam-platform` | 平台管理台（`platform_admin_web`） |
| `iam-tenant` | 租户管理台（`tenant_admin_web`） |
| `@` | 裸域，只做 301 → `iam` |

> 三个业务 Host 必须是**裸域下一层**（`iam.` / `iam-platform.` / `iam-tenant.`）。
> **不要**用 `console.iam.nohowlab.top` 这类二级子域：泛域名证书只覆盖一层，二级子域得另签
> `*.iam.nohowlab.top`；且两个控制台**必须落在各自独立 Host**（原因见下条）。

> **为什么两个控制台必须独立 Host**：`/config.json` 按请求来源（`Referer`/`Origin`）的
> `scheme://host` 决定下发哪个 OIDC `client_id`（`pkg/appassembly/config_endpoint.go` 的
> `resolveConsoleClientID`）。两个控制台挤在同一 Host 的不同路径下时，两者都会拿到
> `platform_admin_web`，租户控制台登录必败。

> 站内其它域名要共存时，先确认 80/443 是否已被占用——这决定走主线 A 还是 B。

### 1.4 签发证书（主线 A：HTTP-01 多域名）

> 主线 A 用 **HTTP-01 一次签 5 个名字**（裸域 + www + 三个业务子域），不需要 DNSPod Token、不花钱。
> 执行时机：**装完 Docker 之后**（§2 完成后即可做，`--install-cert` 的 reload 依赖 nginx）。
> 若你走主线 B（泛域名证书），证书获取见 [附录 A](#附录-a专用服务器形态compose-自带-nginx--泛域名证书)。

前置：`iam-host.conf` 的 80 端口块里那条
`location /.well-known/acme-challenge/ { root /var/www/acme; }` **必须存在且一直保留**——
acme.sh 每 60 天左右续期都要靠它。先确认目录存在：

```bash
# ☁ 服务器
sudo mkdir -p /var/www/acme && sudo chown -R www-data:www-data /var/www/acme
sudo mkdir -p /opt/ark-iam/certs
```

签发并安装（**用 root 执行**：续期 cron 会以安装它的用户运行，非 root 跑 `docker compose` /
`systemctl reload nginx` 常因权限失败而静默）：

```bash
# ☁ 服务器，root
sudo -i
curl https://get.acme.sh | sh -s email=<你的真实邮箱>

# acme.sh v3 起默认 CA 是 ZeroSSL（需 EAB 注册），显式切回 Let's Encrypt
~/.acme.sh/acme.sh --set-default-ca --server letsencrypt

~/.acme.sh/acme.sh --issue -w /var/www/acme \
  -d nohowlab.top -d www.nohowlab.top \
  -d iam.nohowlab.top -d iam-platform.nohowlab.top -d iam-tenant.nohowlab.top

~/.acme.sh/acme.sh --install-cert -d nohowlab.top \
  --key-file       /opt/ark-iam/certs/privkey.pem \
  --fullchain-file /opt/ark-iam/certs/fullchain.pem \
  --reloadcmd      "systemctl reload nginx"
```

要点：

1. `email=` 只用于注册 CA 账户，不影响签发，但续期失败告警会发到它——填真实邮箱；
2. **必须显式 `--set-default-ca --server letsencrypt`**，否则新版 acme.sh 走 ZeroSSL，要先做 EAB 注册；
3. `--install-cert` 会把路径与 reload 命令记进续期配置，acme.sh 自带 cron（约每 60 天）续期后
   自动覆盖两个文件并 reload nginx——续期与 reload 一起自动化，这是本方案的核心价值；
4. HTTP-01 的证书名字在签发那刻**固定**：以后新增子域要重新 issue（多一个 `-d`）。

签完自检：

```bash
# ☁ 服务器
ls -l /opt/ark-iam/certs/
openssl x509 -in /opt/ark-iam/certs/fullchain.pem -noout -dates -ext subjectAltName
```

**期望**：SAN 含全部 5 个名字（`nohowlab.top`、`www.nohowlab.top`、三个 `iam-*` 子域），
且 `grep -c "BEGIN CERTIFICATE" /opt/ark-iam/certs/fullchain.pem` ≥ 2（含中间证书）。
`effective date` 应是刚才的时刻。

### 1.4.1 租户自定义域：每域一张独立证书（仅在启用多 issuer 时需要，见 §0.1）

**不要**把租户自定义域并进 §1.4 的主站多 SAN 证书——客户域是外部资源，独立签发/续期，故障不连累主站，
且主站证书有单证书 100 名上限与 Let's Encrypt 速率限制。每个自定义域单独签一张：

```bash
# ☁ 服务器，root。前提：该域 A 记录已指向本机，且 80 端口 acme 路径可达（见下 §5.4.1 的 80 server 块）
D=iam-backup.nohowlab.top   # 换成实际自定义域，恒为「裸域名、无端口」

# acme.sh 走 HTTP-01 webroot，务必先确认该域的 80 端口 server 块已 include acme-challenge location
~/.acme.sh/acme.sh --issue -d "$D" -w /var/www/acme --keylength ec-256

# 安装到独立文件名（不要覆盖主站的 privkey.pem/fullchain.pem）
~/.acme.sh/acme.sh --install-cert -d "$D" --ecc \
  --key-file       /opt/ark-iam/certs/"$D".key \
  --fullchain-file /opt/ark-iam/certs/"$D".fullchain.pem \
  --reloadcmd      "nginx -s reload"
```

要点：
1. **先加 80 端口 server 块**（`§5.4.1` 模板里那段 acme-challenge）再签，否则 HTTP-01 验证取不到文件；
2. DNS 刚加完可能有几十秒传播延迟，首次 `--issue` 偶发 `NXDOMAIN`——稍等重跑即可（记录本身没问题）；
3. 每加一个新租户域就重复一次上面两步（issue + install 到 `<域>.key/.fullchain.pem`）。

---

## 2. 服务器初始化（约 10 分钟）

### 2.1 登录

```bash
# 🖥 本地
chmod 600 ~/Downloads/<密钥>.pem
ssh -i ~/Downloads/<密钥>.pem ubuntu@<IP>
```

### 2.2 时区与时钟（必做）

OIDC 校验 token 的 `exp` / `nbf` 只有 30 秒容差，时钟漂移的典型表现是「登录成功后立刻 401」。

```bash
# ☁ 服务器
sudo timedatectl set-timezone Asia/Shanghai
timedatectl | grep -E "Time zone|synchronized"
# 必须 System clock synchronized: yes；否则 sudo systemctl restart systemd-timesyncd
```

### 2.3 装 Docker 与 compose 插件

```bash
# ☁ 服务器
curl -fsSL https://get.docker.com | sudo sh
sudo systemctl --now enable docker
docker compose version      # 需要 v2.x；只有 docker-compose 说明缺 v2 插件
```

### 2.4 配置镜像加速（腾讯云 CVM 必做）

```bash
# ☁ 服务器
sudo mkdir -p /etc/docker
sudo tee /etc/docker/daemon.json >/dev/null <<'JSON'
{
  "registry-mirrors": ["https://mirror.ccs.tencentyun.com"],
  "log-driver": "json-file",
  "log-opts": { "max-size": "20m", "max-file": "5" }
}
JSON
sudo systemctl restart docker
docker info | grep -A2 "Registry Mirrors"       # 应出现 mirror.ccs.tencentyun.com
```

> `mirror.ccs.tencentyun.com` 是腾讯云**内网**加速入口，只在 CVM 内可达；本地机器配了无效。

### 2.5 建目录

```bash
# ☁ 服务器
sudo mkdir -p /opt/ark-iam/{src,config,secrets,web/login,web/console,web/tenant,certs,logs,backup}
sudo chown -R "$USER":"$USER" /opt/ark-iam
```

---

## 3. 数据层：用已有实例，还是让 compose 自带

两种模式对 gateway 是**同一份二进制、同一份 `config.yaml`**，只有连接信息不同，用 `.env` 的
`COMPOSE_FILE` 一行切换。

### 3.1 模式 A：使用已有的 PostgreSQL / Redis（默认）

compose 只起 `gateway`（主线 A 下连 nginx 也不在 compose 里）。前置条件：

1. **PostgreSQL ≥ 13**，独立库（建议库名 `iam`）+ 可建表账号。表结构不用手工建——启动时
   `AutoMigrate` 自动建（只增不删）：
   ```sql
   CREATE DATABASE iam;
   CREATE USER iam WITH PASSWORD '...';
   GRANT ALL PRIVILEGES ON DATABASE iam TO iam;
   \c iam
   GRANT ALL ON SCHEMA public TO iam;   -- PG 15+ 起 public schema 默认不再给普通用户建表权
   ```
2. **网络可达**：远端实例直接写主机/IP；跑在本机宿主机上的实例，`config.yaml` 里主机写
   `host.docker.internal`（compose 已加 `host-gateway`）。若实例只监听 `127.0.0.1`，还要放行
   docker 网段（`172.16.0.0/12`）或改监听地址——这是最常见的坑。
3. **Redis ≥ 5**，支持「无认证 / 密码认证」。共用同一实例没问题（本项目键名带 `iam:` 前缀）。
   建议开持久化（AOF/RDB）：SSO 会话与授权码都在里面，丢了代价是全员重新登录。
4. `config.yaml` 填法见 §5。

> **已知限制**：Redis 只读取 `addr` / `password` / `db`（`pkg/appassembly` 的 `RedisConfig`），
> **不支持 ACL 用户名与 TLS（`rediss://`）**。实例强制 ACL 或只开 TLS 时需先扩展该结构体。

### 3.2 模式 B：让 compose 顺带起 PG + Redis

```bash
# deploy/.env 里取消注释这一行，并设置两个口令
COMPOSE_FILE=docker-compose.yml:docker-compose.bundled.yml
POSTGRES_PASSWORD=<openssl rand -hex 24>
REDIS_PASSWORD=<openssl rand -hex 24>
```

叠加文件把 `postgres` / `redis` 加进同一内部网络（**不映射宿主端口**），并让 gateway 等它们
`healthy` 再启动。此时 `config.yaml` 主机名写 `postgres:5432` 与 `redis:6379`。
（主线 A 下 `COMPOSE_FILE` 不加 `nginx.yml`；主线 B 见附录 A。）

> 切换模式前先备份（`pg_dump`）。`docker compose down` 不删卷，删数据要显式 `down -v`（不可逆）。

---

## 4. 生成密钥与口令（☁ 服务器）

```bash
cd /opt/ark-iam/secrets
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out oidc-key.pem
chmod 600 oidc-key.pem
echo "AES  : $(openssl rand -base64 24)"      # → .env GOLIB_AES_KEY（32 字符）
echo "ENC  : $(openssl rand -hex 32)"         # → config.yaml oidc.encryptionKey
echo "JWT  : $(openssl rand -hex 32)"         # → config.yaml jwt.signKey
echo "BOOT : $(openssl rand -hex 32)"         # → .env BOOTSTRAP_TOKEN（临时，初始化后清空）
echo "DBPW : $(openssl rand -hex 24)"         # → .env POSTGRES_PASSWORD + DSN 口令（仅模式 B）
echo "REDPW: $(openssl rand -hex 24)"         # → .env REDIS_PASSWORD + redis_config.password
```

**这 6 个值直接决定能不能起来，先记到本地密码管理器。** `oidc-key.pem` 是 OP 签名私钥，
首次初始化之后再换会让所有已签发 token 的 `kid` 失效，务必第一次就定好并纳入备份。

> 各值写到哪个文件，见文末 [速查表](#速查哪个值写在哪里)。

---

## 5. 写配置（☁ 服务器）

### 5.1 `.env`

```bash
cd /opt/ark-iam/deploy
cp .env.example .env
vim .env
```

内容（`<...>` 换成 §4 的输出）：

```bash
GOLIB_AES_KEY=<AES>
BOOTSTRAP_TOKEN=<BOOT>

# 数据层：自带容器（模式 B）。用已有实例（模式 A）则删掉本行与两个口令
COMPOSE_FILE=docker-compose.yml:docker-compose.bundled.yml
POSTGRES_PASSWORD=<DBPW>
REDIS_PASSWORD=<REDPW>

SRC_DIR=/opt/ark-iam/src
IMAGE_TAG=2026-12-01
```

### 5.2 `config.yaml`

```bash
cp /opt/ark-iam/src/deploy/config/config.yaml.example /opt/ark-iam/config/config.yaml
chmod 600 /opt/ark-iam/config/config.yaml
vim /opt/ark-iam/config/config.yaml
```

只改这 4 处，其余保持模板原样（`grep CHANGE_ME` 确认改净）：

```yaml
db_configs:
  - dsn: "postgres://iam:<DBPW>@postgres:5432/iam?sslmode=disable&TimeZone=Asia/Shanghai"
    service: iam

redis_config:
  addr: "redis:6379"
  password: "<REDPW>"

oidc:
  encryptionKey: "<ENC>"

jwt:
  signKey: "<JWT>"
```

- 模式 A（已有实例）时主机名改实际地址（宿主机实例写 `host.docker.internal`）；
- 顺手删掉模板里注释掉的备用 `- dsn:` 行，避免下次改错；
- `oidc.issuer` / `oidc.consoles.*` 已按三个正式域名填好，确认无误即可——**它们是"只写一次"的**
  （初始化时写进内置 OIDC 客户端回调白名单，之后改配置不回写；要改只能去控制台「OAuth 客户端」页手工改
  `redirect_uris`）。**先定域名、再初始化。**
- `oidc.enableHostBinding`：单 issuer（默认自用形态）保持 `false`；要启用「租户自定义域名 / 多 issuer」改为 `true`，
  但**必须按 §11 的顺序**（先 `false` 完成 `/install/initialize`，再 `true` 重启），否则空库时所有 Host（含 `/install/*`）都 404。

> `.env` 的 `POSTGRES_PASSWORD` 与 DSN 里的口令**必须是同一个值**；不一致的报错是
> `password authentication failed`，容易误判成网络问题。

### 5.3 放行运维出口 IP 到初始化接口

```bash
# 🖥 本地
curl ifconfig.me
```

把该 IP 填进 nginx 配置的 `/install/initialize` 段（`iam-host.conf` 的 `allow` 行）：

```nginx
allow 127.0.0.1;
allow ::1;
allow <你的出口 IP>;   # ← 换成上一条命令的输出
deny all;
```

`/install/initialize` 等价于「创建平台管理员」的权限，默认只放行本机与该 IP。

### 5.4 安装宿主机 nginx 站点（主线 A）

```bash
# 🖥 本地：上传站点配置与反代片段
scp deploy/nginx/iam-host.conf root@<IP>:/etc/nginx/sites-available/iam.conf
scp deploy/nginx/proxy.inc     root@<IP>:/etc/nginx/snippets/iam-proxy.inc

# ☁ 服务器：启用并校验
sudo ln -sf /etc/nginx/sites-available/iam.conf /etc/nginx/sites-enabled/iam.conf
sudo nginx -t && sudo systemctl reload nginx
```

> 主线 B（compose 自带 nginx）跳过本节，改用 `nginx/iam.conf` + `docker-compose.nginx.yml`，
> 见 [附录 A](#附录-a专用服务器形态compose-自带-nginx--泛域名证书)。
>
> 若宿主机 nginx 是 **1.24（< 1.25.1）**，不支持 `http2 on;` 指令，只能写 `listen 443 ssl http2;`
> （`iam-host.conf` 已按此写好，勿改回 `http2 on;`，否则 nginx 启动失败）。
> `nginx -t` 可能打印 `protocol options redefined for 0.0.0.0:443` 警告，来自共存旧站点，不影响本项目。

### 5.4.1 为租户自定义域追加 nginx server（仅在启用多 issuer 时需要）

每接一个租户自定义域，向 `/etc/nginx/sites-available/iam.conf` 追加两个 `server` 块（80 做 acme + 跳转，443 反代）。
**关键是 `proxy.inc` 里 `Host $host` 原样透传**，`enableHostBinding` 才能按 Host 路由。以 `iam-backup.nohowlab.top` 为例：

```nginx
# HTTP：acme 验证 + 跳 HTTPS（证书续期依赖这条 location，必须常留）
server {
    listen 80;
    server_name iam-backup.nohowlab.top;
    location /.well-known/acme-challenge/ { root /var/www/acme; default_type text/plain; }
    location / { return 301 https://$host$request_uri; }
}
# HTTPS：静态前端 + 反代 gateway（独立证书，见 §1.4.1）
server {
    listen 443 ssl http2;
    server_name iam-backup.nohowlab.top;
    ssl_certificate     /opt/ark-iam/certs/iam-backup.nohowlab.top.fullchain.pem;
    ssl_certificate_key /opt/ark-iam/certs/iam-backup.nohowlab.top.key;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_session_cache   shared:IAM_TLS:10m;
    ssl_session_timeout 1d;

    root  /opt/ark-iam/web/tenant;   # D 控制台前端（暂复用 tenant 静态产物）
    index index.html;
    client_max_body_size 16m;
    add_header X-Content-Type-Options nosniff always;
    add_header Content-Security-Policy "frame-ancestors 'self'" always;

    location /v1/          { include /etc/nginx/snippets/iam-proxy.inc; proxy_pass http://127.0.0.1:8100; }
    location /oidc/        { include /etc/nginx/snippets/iam-proxy.inc; proxy_pass http://127.0.0.1:8100; }
    location = /config.json { include /etc/nginx/snippets/iam-proxy.inc; proxy_pass http://127.0.0.1:8100; }
    location /assets/      { expires 7d; add_header Cache-Control "public, immutable"; try_files $uri =404; }
    location = /index.html { add_header Cache-Control "no-store"; }
    location /             { try_files $uri $uri/ /index.html; }
}
```

改完 `sudo nginx -t && sudo systemctl reload nginx`。也可把该域的 80 `server_name` 直接并进现有 acme 汇总块
（它已有 acme-challenge location），少一个块；关键是**每个域都要有自己的 443 server + 独立证书**。

---

## 6. 构建与上传（🖥 本地 → ☁ 服务器）

### 6.1 构建三个前端

```bash
# 🖥 本地（仓库根）
nvm use && pnpm install
pnpm build:login && pnpm build:web && pnpm build:tenant
```

### 6.2 上传前端产物（**结尾必须带斜杠**）

```bash
# 🖥 本地
H=<IP>
rsync -az --delete apps/login-web/dist/          ubuntu@$H:/opt/ark-iam/web/login/
rsync -az --delete apps/platform-admin-web/dist/ ubuntu@$H:/opt/ark-iam/web/console/
rsync -az --delete apps/tenant-admin-web/dist/   ubuntu@$H:/opt/ark-iam/web/tenant/
```

> **尾随斜杠不能漏**。漏掉的后果不是"少一个文件"，而是 nginx root 下多套一层 `dist/`，
> 表现为 `/login` → 404、`/` → 403（`directory index ... is forbidden`）。`nginx -t` 查不出来，
> 只有 `error.log` 里的 `open() ".../index.html" failed` 能定位。

### 6.3 上传源码与部署文件

```bash
# 🖥 本地（仓库根）
H=<IP>
rsync -az --delete \
  --exclude node_modules --exclude .git --exclude .dsh --exclude .tmp \
  --exclude output --exclude 'apps/*/dist' --exclude 'packages/*/dist' \
  ./ ubuntu@$H:/opt/ark-iam/src/
rsync -az --delete deploy/ ubuntu@$H:/opt/ark-iam/deploy/
```

### 6.4 构建镜像（**本地交叉编译 + docker load，服务器不编译**）

> ⚠️ **不要在 4G/4GiB 内存的机器上跑 `docker compose build`**。7 个 Go 模块全量编译会把宿主内存
> 打满、swap 抖动，连 sshd 一起拖死，只能从控制台强制重启。正确做法是本地交叉编译、服务器只
> `docker load`（约 30 秒）。仓库含 `go.work`，全部 Dockerfile 与模块均为 **Go 1.27**。

```bash
# 🖥 本地（仓库根，Mac arm64 上交叉编译 amd64）
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" \
  -o /tmp/arkiam-gateway ./apps/gateway/cmd

# 最小运行镜像（不 COPY 仓库里的 dev config / dev 私钥）
mkdir -p /tmp/gwimg && cp /tmp/arkiam-gateway /tmp/gwimg/gateway
cat > /tmp/gwimg/Dockerfile <<'EOF'
FROM alpine:3.22
RUN apk add --no-cache tzdata ca-certificates
COPY gateway /app/gateway
WORKDIR /app
EXPOSE 8100
ENTRYPOINT ["/app/gateway"]
EOF

# buildx 会往 ~/.docker/buildx 写活动文件；被沙箱/权限挡住时用 DOCKER_CONFIG 指到可写目录
cd /tmp/gwimg && DOCKER_CONFIG=<可写目录> docker build --platform linux/amd64 \
  -t ark-iam-gateway:2026-12-01 .

docker save ark-iam-gateway:2026-12-01 | gzip -1 | ssh ubuntu@$H 'gunzip | docker load'
```

服务器侧 `docker compose up -d gateway` 会直接用这个镜像（compose 里虽有 `build:` 段，但镜像已存在则不重建）。

> 只有在内存 ≥ 8 GiB 的机器上，才建议直接在服务器 `SRC_DIR=/opt/ark-iam/src docker compose build gateway`。

---

## 7. 首次启动 + 初始化（☁ 服务器）

### 7.1 起服务

```bash
cd /opt/ark-iam/deploy
docker compose up -d
docker compose ps                                   # gateway(+postgres/redis，若模式 B) 应 healthy
curl -s http://127.0.0.1:8100/install/status        # {"initialized":false,...}
```

主线 A 下 `docker compose config --services` 期望只有 `gateway`（+ `postgres`/`redis` 若模式 B），
**不含 nginx**——`up -d` 不会抢 80/443。

此时业务接口一律 409（`107004`）属**预期**：库还没初始化，`BootstrapGuard` 在拦。

起不来先看日志：

```bash
docker compose logs --tail=50 gateway
```

| 日志关键字 | 处理 |
|---|---|
| `cookieSecure must be true` / `encryptionKey must be configured` | §5.2 没填全（`server.env: prod` 的 fail-closed 校验） |
| `password authentication failed` | `.env` 与 DSN 口令不一致，或 DSN 未 URL 编码 |
| `connection refused` / `no such host` | `config.yaml` 主机名写错：自带容器是 `postgres` / `redis`，不是 `localhost` |
| `open /app/secrets/oidc-key.pem: is a directory` | §4 的文件没生成，Docker 把挂载点建成了目录：删掉目录重建文件 |

### 7.2 浏览器完成初始化

打开 **https://iam.nohowlab.top/install**：

1. 租户名 —— 默认「平台运营中心」，可直接下一步；
2. 管理员 —— 用户名、口令（8–128 位，含大小写与数字）、姓名、邮箱或手机号（至少一个）；
3. 内置数据确认 —— 粘贴 `BOOTSTRAP_TOKEN`，提交。

看到「内置数据已写入」即完成，**端点从此永久自锁**（再次调用返回 409）。

### 7.3 立刻收口（必做）

```bash
# ☁ 服务器
cd /opt/ark-iam/deploy
sed -i 's/^BOOTSTRAP_TOKEN=.*/BOOTSTRAP_TOKEN=/' .env
docker compose up -d gateway                        # 重建容器，环境里不再有令牌

# nginx：删掉自己的 allow 行，只留本机放行（或整段 location 删掉）
vim /etc/nginx/sites-available/iam.conf
sudo nginx -t && sudo systemctl reload nginx        # 主线 B 用：docker compose exec nginx nginx -s reload
```

这一步不做，等于把「创建平台管理员」的权限长期挂在公网。

---

## 8. 验收（约 10 分钟）

### 8.1 命令行

```bash
# 🖥 本地
H=iam.nohowlab.top
curl -s https://$H/install/status                                      # initialized:true
curl -s https://$H/oidc/.well-known/openid-configuration | head -c 300
curl -s https://$H/oidc/keys | head -c 120

curl -s -H "Referer: https://iam-platform.nohowlab.top/login" https://iam-platform.nohowlab.top/config.json | grep -o '"clientId":"[^"]*"'
curl -s -H "Referer: https://iam-tenant.nohowlab.top/login"  https://iam-tenant.nohowlab.top/config.json  | grep -o '"clientId":"[^"]*"'
```

期望：前两条都是 `platform_admin_web`，第三条是 `tenant_admin_web`。若租户控制台也返回
`platform_admin_web`，说明 `oidc.consoles.tenantAdminWeb` 与访问 Host 不匹配（两个控制台客户端
必须落在各自独立 Host 上，见 §1.3）。

### 8.2 浏览器

- [ ] `https://iam.nohowlab.top/login` 正常显示登录页，无证书告警
- [ ] `https://iam-platform.nohowlab.top` 跳登录 → 初始管理员能进，侧栏菜单出现
- [ ] `https://iam-tenant.nohowlab.top` 同一账号能进
- [ ] 平台控制台登出后，刷新租户控制台立即回到登录页（共享 Redis 的会话活性校验生效）
- [ ] 控制台静置超过 token 有效期仍能用（iframe 静默续期没被 CSP 挡住）

> **入口是控制台，不是 `/login`**：`/login` 只是 OP 登录 UI，必须由 OIDC 授权请求带 `authRequestID`
> 进来才能正常渲染。手动打开 `/login` 会看到「缺少认证请求 ID / 认证请求无效」两条红框，属**预期**
> （不是部署问题）。正常链路：
> ```
> https://iam-platform.nohowlab.top
>   → /oidc/authorize?client_id=platform_admin_web&...
>   → 302 /oidc/sso-login?authRequestID=ar-xxx
>   → 302 /login?authRequestID=ar-xxx        ← 只有这个 URL 能正常渲染表单
>   → 登录成功 → /auth/callback
> ```
> `authRequestID` 是一次性的，刷新同一个 `/login?authRequestID=...` 也可能报「请求无效」。

### 8.3 多 issuer 专项（仅 §0.1 选了多 issuer 时）
若启用了租户自定义域名 / 多 issuer，本节验收**叠加**在上面基础上，逐项跑 **§11.4**（两域 `/config.json`
各自 issuer/client、D 域 discovery、D 域拒平台路径 404、未知 Host 404、真实浏览器 D 域登录全程停在 D 域）。
单 issuer 部署跳过本节。

---

## 9. 上线后在腾讯云侧做的事

### 9.1 自动快照

CVM → 快照 → 自动快照策略：每天 1 次、保留 7 天，绑定实例。自带容器模式下 PG 数据就在系统盘，
这是唯一的整体兜底。

### 9.2 云监控告警

CPU > 80%、磁盘使用率 > 85%、公网出带宽打满，各配一条。

### 9.3 公安联网备案

ICP 备案通过只是第一步：网站**上线后 30 日内**到「全国互联网安全管理服务平台」登记，腾讯云备案
控制台有入口。漏了会被通知整改。

### 9.4 备份 cron（含 DB + 配置 + 密钥 + 证书）

```bash
# ☁ 服务器
mkdir -p /opt/ark-iam/backup
crontab -e
```

模式 B（自带容器）：

```
20 3 * * * cd /opt/ark-iam/deploy && docker compose exec -T postgres pg_dump -U iam -d iam -Fc > /opt/ark-iam/backup/iam-$(date +\%F).dump && tar czf /opt/ark-iam/backup/secrets-$(date +\%F).tgz -C /opt/ark-iam config secrets certs && find /opt/ark-iam/backup -type f -mtime +14 -delete
```

模式 A（已有实例）：用一次性 `pg_dump` 容器连过去（主机按实际情况）：

```
20 3 * * * docker run --rm --add-host host.docker.internal:host-gateway -e PGPASSWORD='<口令>' postgres:16-alpine pg_dump -h host.docker.internal -U iam -d iam -Fc > /opt/ark-iam/backup/iam-$(date +\%F).dump && tar czf /opt/ark-iam/backup/secrets-$(date +\%F).tgz -C /opt/ark-iam config secrets certs && find /opt/ark-iam/backup -type f -mtime +14 -delete
```

> 备份要能**恢复**才算数：每月挑一份 `pg_restore` 到临时库验证一次。

---

## 10. 日常运维：升级与回滚

```bash
# 🖥 本地：改完代码 → 重新 build 前端 + rsync 产物/源码 + 交叉编译新镜像（§6）
#        镜像 tag 用日期，便于回滚

# ☁ 服务器：切 tag 重建（不再 build）
cd /opt/ark-iam/deploy
sed -i 's/^IMAGE_TAG=.*/IMAGE_TAG=2026-12-15/' .env
docker compose up -d gateway

# 回滚：旧镜像仍在本地
IMAGE_TAG=2026-12-01 docker compose up -d gateway
```

- **升级前端**：重新 build → rsync 到 `/opt/ark-iam/web/*`，nginx 直接读磁盘，**不需要 reload**。
- **版本升级后的内置菜单**：内置菜单只在首次初始化写入一次，升级新增的菜单**不会自动下发**——
  `make print-builtin-menus` 对比 base 版差集后，到「菜单管理」页手工补录（见 run-and-deploy.md §2.6）。

### 常用运维快查

```bash
cd /opt/ark-iam/deploy

docker compose ps                                   # 容器状态（gateway 应 healthy）
docker compose logs -f --tail=100 gateway           # 应用日志
curl -s http://127.0.0.1:8100/oidc/healthz          # 进程存活
curl -s https://iam.nohowlab.top/install/status     # 初始化状态

docker compose restart gateway                      # 只重启应用
docker compose up -d gateway                        # 配置/镜像变更后重建

sudo nginx -t && sudo systemctl reload nginx        # 改了 iam-host.conf 后（主线 A）
ls -l /opt/ark-iam/certs/                           # 证书时间戳（acme.sh 续期后应更新）
```

---

## 速查：哪个值写在哪里

| 生成物 | 写到 |
|---|---|
| `AES` | `.env` → `GOLIB_AES_KEY` |
| `BOOT` | `.env` → `BOOTSTRAP_TOKEN`（初始化后清空） |
| `DBPW` | `.env` → `POSTGRES_PASSWORD`；`config.yaml` → DSN 里的口令（仅模式 B 两者都要） |
| `REDPW` | `.env` → `REDIS_PASSWORD`；`config.yaml` → `redis_config.password`（仅模式 B 两者都要） |
| `ENC` | `config.yaml` → `oidc.encryptionKey` |
| `JWT` | `config.yaml` → `jwt.signKey` |
| `oidc-key.pem` | 服务器 `/opt/ark-iam/secrets/`（compose 挂到容器 `/app/secrets/`） |
| 证书 | 服务器 `/opt/ark-iam/certs/{fullchain.pem,privkey.pem}` |

---

## 11. 租户自定义域名 / 多 issuer 启用（仅 §0.1 选了多 issuer 时）

目标：不同租户绑各自域名、各自一套 OIDC issuer。**默认单 issuer 部署不需要这一节。**
完整语义见 [configuration-reference.md §8.5](../docs/design/configuration-reference.md)。

### 11.1 前置（缺一不可）
1. 平台已用 `enableHostBinding: false` 完成 `/install/initialize`（§7）——它会播种**平台 issuer 的三个**
   console binding（三者共享平台 issuer，均为 `kind=platform`）：issuer 域（`url(oidc.issuer).Host`，如
   `iam.nohowlab.top`）→ `platform_admin_web`、平台台前端域（`oidc.consoles.platformAdminWeb` 回调域，
   如 `iam-platform.nohowlab.top`）→ `platform_admin_web`、租户台前端域（`oidc.consoles.tenantAdminWeb`
   回调域，如 `iam-tenant.nohowlab.top`）→ `tenant_admin_web`；以及两个内置 client。
   > **为什么平台前端域也要 binding**：`enableHostBinding=true` 后网关只认 binding 里的 Host，其余一律
   > 404（含 `/config.json` 与 `/v1/*` 业务 API）。`iam-platform` / `iam-tenant` 是平台 issuer 的合法
   > **入口 Host**（前端仍同源从自身域取 config、`/v1` 经 nginx 反代到网关），故必须各自有 platform binding。
   > **存量库**（已初始化不会重跑种子）需手工补这两条（见 §11.5）。
2. 目标租户自定义域的 **A 记录 → 本机公网 IP** 已生效（`dig <域> +short` 返回本机 IP）。
3. 该域已按 §1.4.1 单独签发证书、按 §5.4.1 加好 nginx 443 server（Host 透传）。

### 11.2 建 D 租户到启用 binding 的操作闭环（平台管理员 token）
建租户时给 `primaryDomain` 即会自动建 draft 域名 + draft tenant binding；随后按域名的状态机推进：

```bash
# 1) 建 dedicated 租户 + primary 域名（返回 tenantID / adminUserID / adminInitialPassword）
curl -sX POST https://iam.nohowlab.top/v1/platform/tenants \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"某租户","type":"customer","isolationMode":"dedicated",
       "primaryDomain":"tenant-a.nohowlab.top",
       "admin":{"name":"管理员","username":"tadmin","primaryEmail":"tadmin@example.com"}}'

# 2) 域名状态机：verify -> tls-ready -> activate（activate 同事务建 tenant_console client 并回填 binding）
DID=<域名ID>
for step in verify tls-ready activate; do
  curl -sX POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{}' \
    https://iam.nohowlab.top/v1/platform/domains/$DID/$step
done

# 3) 启用 tenant binding（校验 tenant active、binding.issuer==tenant.issuer、client_id 非空）
BID=<bindingID>   # GET /v1/platform/console-bindings 里 host=该域、kind=tenant 的行
curl -sX POST -H "Authorization: Bearer $TOKEN" https://iam.nohowlab.top/v1/platform/console-bindings/$BID/enable
```

> 域名一旦绑定，`activate` 会派生 issuer `https://<域>/oidc` 建 `tenant_console` client（PKCE/public）并回填 binding。
> 换域名不要直接改库：正确做法是 offboard 旧租户（级联 disable + 软删旧域/binding/client）后按新域重建。

### 11.3 打开开关
确认上面 binding 已 enable、`enableHostBinding: false` 完成过初始化后，把 `oidc.enableHostBinding` 改 `true`，重启：

```bash
# ☁ 服务器
sed -i 's/^  enableHostBinding: false/  enableHostBinding: true/' /opt/ark-iam/config/config.yaml
cd /opt/ark-iam/deploy && docker compose up -d gateway     # 用已带 Host 的 healthcheck 重建
```

### 11.4 验收（多 issuer 专项，叠加 §8）
```bash
# 两域 /config.json 各自返回不同 issuer/client
curl -s https://iam.nohowlab.top/config.json          | grep -o '"clientId":"[^"]*"\|"issuer":"[^"]*"'  # platform_admin_web / 平台 issuer
curl -s https://tenant-a.nohowlab.top/config.json     | grep -o '"clientId":"[^"]*"\|"issuer":"[^"]*"'  # tenant_console / 该域 issuer
# D 域 discovery issuer = 该域；keys 有内容
curl -s https://tenant-a.nohowlab.top/oidc/.well-known/openid-configuration | grep -o '"issuer":"[^"]*"'
# D 域拒绝平台专属路径（404）；未知 Host 404
for p in /v1/platform/tenants /v1/rp/directory/x /install/status; do
  curl -s -o /dev/null -w "$p -> %{http_code}\n" https://tenant-a.nohowlab.top$p; done
```
浏览器：打开 `https://tenant-a.nohowlab.top` → 跳该域自己的 `/oidc/sso-login` 登录（**登录页在 `tenant-a.nohowlab.top/login`**）→ 回调落该域 `/auth/callback` →
拿到 `iss=该域 issuer`、`aud=tenant_console` 的 access_token。**整条登录必须始终停在该域，不能弹回中央域**
（否则 `client not found`，见 configuration-reference.md §8.5「登录跳转的 issuer」）。

> 回滚：只改 `enableHostBinding: false` + 重启即回单 issuer；binding/证书/nginx 保留，下次要开可直接复用。

### 11.5 存量库手工补平台前端域 binding（已初始化未重跑种子时）
种子只在首次初始化跑一次。存量库开启 `enableHostBinding` 前，确认平台前端域已有 platform binding；
缺则按数据补（`tenant_id` 取平台租户、`issuer` 取平台 issuer）：

```sql
-- 用平台控制台接口核对/补更稳妥；下面是直接补数据的等价 SQL（(host,kind) 唯一）
INSERT INTO iam_console_binding (id,created_at,updated_at,host,tenant_id,issuer,client_id,audience,redirect_uri,kind,status)
SELECT gen_random_uuid(), now(), now(), v.host, t.id, v.issuer, v.client, v.client, v.redirect, 'platform', 'enable'
FROM (VALUES
  ('iam-platform.nohowlab.top','https://iam.nohowlab.top/oidc','platform_admin_web','https://iam-platform.nohowlab.top/auth/callback'),
  ('iam-tenant.nohowlab.top','https://iam.nohowlab.top/oidc','tenant_admin_web','https://iam-tenant.nohowlab.top/auth/callback')
) AS v(host,issuer,client,redirect)
JOIN iam_tenant t ON t.code='t_platform' AND t.deleted_at IS NULL
WHERE NOT EXISTS (SELECT 1 FROM iam_console_binding b
  WHERE b.host=v.host AND b.kind='platform' AND b.deleted_at IS NULL);
```

校验：`curl -H "Host: iam-platform.nohowlab.top" http://127.0.0.1:8100/v1/auth/userinfo` 应返回
401（需鉴权）而非 404（未知 Host）。`iam-tenant` 同理。

### 11.6 D 域登录页部署（让自定义域用户在**自己的域**登录，issuer 全程不变）
多 issuer 下每个 D 域必须有**自己的登录页**（登录 UI 的 base 来自该域 `/config.json` 的 issuer，
凭证提交到该域 `/oidc/login`）。否则 D 域 sso-login 会把用户弹到中央域登录页，登录在中央域完成、
回调 issuer=中央 → 反查 D 的 client 报 `client not found`。落地三件事：

1. **登录页（login-web）按子路径构建**：D 域的登录页挂在 `/login` 子路径（与租户台 SPA 同域）。
   以 `--base=/login/` 单独构建一份，产物放独立目录（勿覆盖中央域的 login-web）：
   ```bash
   # 🖥 本地（仓库根）
   cd apps/login-web && ./node_modules/.bin/vite build --base=/login/ && cd -
   rsync -az --delete apps/login-web/dist/ ubuntu@$H:/opt/ark-iam/web/login-d/
   ```
   > 中央域（iam.nohowlab.top）仍用默认 `--base=/` 的 login-web（`pnpm build:login`）放 `web/login`。
   > 两份产物不同 base，必须分开目录。

2. **D 域 nginx 追加 `/login` 静态托管 + `/install/status` 显式 404**（在 D 域 443 server 块内）：
   ```nginx
   # 登录页：login-web 以 base=/login/ 构建，托管在 web/login-d
   location = /login { return 302 /login/$is_args$args; }   # 保留 authRequestID（$is_args$args 不可省）
   location /login/assets/ { alias /opt/ark-iam/web/login-d/assets/; expires 7d;
                             add_header Cache-Control "public, immutable"; try_files $uri =404; }
   location /login/ { alias /opt/ark-iam/web/login-d/; try_files $uri $uri/ /login/index.html; }
   # D 域不暴露初始化端点：显式 404（否则 SPA 兜底返回 HTML 200，login-web 的 InstallGuard 误判未初始化跳 /install）
   location = /install/status { return 404; }
   ```
   改完 `nginx -t && systemctl reload nginx`。

3. **`tenant_console` 的 redirect_uris 要含前端实际回调路径 `/auth/callback`、post_logout_redirect_uris 要含 `/{域}/login`**：
   新版 `activate` 已同时写入 `/auth/callback` + `/admin/callback` 与登出回跳 `/login`；**存量 D 租户**（早期
   activate 只写了 `/admin/callback`、登出白名单为空）需核对补齐，否则登录报 `redirect_uri is missing`、
   登出报 `post_logout_redirect_uri invalid`：
   ```sql
   UPDATE iam_application_client
   SET redirect_uris='["https://<该域>/auth/callback","https://<该域>/admin/callback"]'::json,
       post_logout_redirect_uris='["https://<该域>/login"]'::json,
       updated_at=now()
   WHERE code='tenant_console' AND issuer='https://<该域>/oidc' AND deleted_at IS NULL;
   ```

> 本节多项依赖后端「按请求 issuer 验签」修复（`appassembly`/`apps/auth` 注入 VerifierBuilder）：
> 否则 D token（iss=D）打该域 `/v1/*` 会 401 `bad issuer`，登录后即被踢回登录页。见最近一次
> `fix(appassembly)` / `fix(auth)` 提交。

---

## 附录 A：专用服务器形态（compose 自带 nginx + 泛域名证书）

对应 §0 的**主线 B**。仅当 80/443 完全空闲、且想用一张泛域名证书覆盖任意新增子域时使用。
主线 A 的所有步骤照旧，只需替换下面几处。

### A.1 证书：泛域名（DNS-01 或付费 DV）

**方式一：Let's Encrypt 泛域名 + 自动续期（不花钱，需 DNSPod Token）**

前置：DNSPod Token（**不是**腾讯云 API 密钥）。DNSPod 控制台（`console.dnspod.cn`）→ 密钥管理
→ 创建密钥 → 复制 `ID` 与 `Token`，权限只需「域名解析」。用 **root** 执行：

```bash
# ☁ 服务器，root
sudo -i
curl https://get.acme.sh | sh -s email=<你的邮箱>
export DP_Id="<DNSPod Token ID>"
export DP_Key="<DNSPod Token>"

# v3 起默认 ZeroSSL（需 EAB），显式切回 Let's Encrypt
~/.acme.sh/acme.sh --set-default-ca --server letsencrypt

~/.acme.sh/acme.sh --issue --dns dns_dp -d nohowlab.top -d '*.nohowlab.top'

~/.acme.sh/acme.sh --install-cert -d nohowlab.top \
  --key-file       /opt/ark-iam/certs/privkey.pem \
  --fullchain-file /opt/ark-iam/certs/fullchain.pem \
  --reloadcmd      "docker compose -f /opt/ark-iam/deploy/docker-compose.yml exec -T nginx nginx -s reload || true"
```

坑点：

1. `--reloadcmd` 末尾 `|| true` **必须**——证书要在 nginx 容器起来之前签好落盘，此时 reload 会失败，
   加 `|| true` 让文件照常写入、不报错；nginx 首次启动直接读这两个文件，不需要额外 reload；
2. `--reloadcmd` 里的 compose 路径必须与服务器实际路径一致（本文约定 `/opt/ark-iam/deploy`）；
3. 必须显式 `--set-default-ca --server letsencrypt`，否则卡在 ZeroSSL EAB 注册；
4. 用 root 跑（续期 cron 权限）。

**方式二：腾讯云付费泛域名 DV 证书**

SSL 证书控制台 → 申请证书 → 付费证书 → 域名类型选「泛域名」→ `*.nohowlab.top`。签发后按
「Nginx 格式」下载，从本地 `scp` 上传：

```bash
# 🖥 本地
scp <域名>_bundle.crt ubuntu@<IP>:/opt/ark-iam/certs/fullchain.pem
scp <域名>.key       ubuntu@<IP>:/opt/ark-iam/certs/privkey.pem
ssh ubuntu@<IP> 'chmod 600 /opt/ark-iam/certs/privkey.pem'
```

要点：

- **必须用 bundle 文件**（含中间证书）。只装单张 `.crt`，Chrome/curl 可能正常，但安卓 App、旧版
  Java 客户端会报「证书链不完整」；用 `grep -c "BEGIN CERTIFICATE"` 确认 ≥ 2；
- 链里 3 张正常（站点证书 + 中间 CA + 交叉签名根），不要删交叉签名根；
- 核对 SAN：`openssl x509 -in fullchain.pem -noout -ext subjectAltName`，必须同时含
  `DNS:*.nohowlab.top` 与 `DNS:nohowlab.top`（泛域名**不含**裸域，裸域 301 要用它）；
- 腾讯云**免费证书是单域名、90 天**（SAN 只有 `nohowlab.top` + `www`），三个子域一个都不覆盖——
  拿到证书先核对 SAN，没有 `DNS:*.nohowlab.top` 就换上面两种方式之一再往下走；
- **续期**：付费证书到期需手工重签并覆盖两个文件；Let's Encrypt 方式由 acme.sh cron 自动完成。

### A.2 compose 组合与站点配置

```bash
# deploy/.env：加载 nginx 叠加文件（+ 若自带数据层再加 bundled）
COMPOSE_FILE=docker-compose.yml:docker-compose.nginx.yml:docker-compose.bundled.yml
# 若用已有 PG/Redis：
# COMPOSE_FILE=docker-compose.yml:docker-compose.nginx.yml
```

站点配置用仓库的 `nginx/iam.conf`（容器内路径 `/srv/*`、include `/etc/nginx/proxy.inc`），
由 `docker-compose.nginx.yml` 挂载，**不需要** §5.4 的宿主机安装步骤。其余 §1.2/§1.3/§2–§9 照旧。

> 主线 B 的收口（§7.3）用 `docker compose exec nginx nginx -t && docker compose exec nginx nginx -s reload`；
> 改的是 `nginx/iam.conf` 里的 `allow` 行 + `docker compose up -d` 重建 nginx。

### A.3 两种证书方案取舍

| | HTTP-01 多域名（主线 A） | 泛域名（主线 B） |
|---|---|---|
| 需要 DNSPod Token | 否 | 是（DNS-01） |
| 覆盖新增子域 | 需重签（名字固定） | 自动覆盖 |
| 适用 | 域名集合固定（当前 5 个） | 子域会持续新增 |

---

## 排障索引

完整排障表见 [README.md §12](README.md)。这里列部署环节最常撞的几条：

| 现象 | 排查 |
|---|---|
| `up -d` 后 gateway 立刻退出 | `secrets/oidc-key.pem` 不存在，Docker 建成了目录；删目录重建文件（§4） |
| 502 Bad Gateway | gateway 是否 healthy；`docker compose logs gateway` 看是否配置 fail-closed 校验失败或数据层连不上 |
| 前端 `/login` → 404、`/` → 403 | rsync 漏了尾随斜杠，静态目录多套一层 `dist/`（§6.2） |
| `/login` 打开报「缺认证请求 ID」 | 预期行为，入口应从控制台进（§8.2） |
| 租户控制台登录失败、平台正常 | `/config.json` 返回的 `clientId` 仍是 `platform_admin_web`；检查 `oidc.consoles.tenantAdminWeb` 与访问 Host |
| 登录后立刻 401 | 服务器时钟漂移（§2.2），或 `oidc.issuer`/`audiences` 写错 |
| 控制台闲置一会儿就被踢回登录 | 登录页带 `X-Frame-Options: SAMEORIGIN` 掐死静默续期 iframe；用 CSP `frame-ancestors` |
| `/install/initialize` 返回 409 | 已初始化且永久自锁；要重来只能删库重建（run-and-deploy.md §2.3） |
| `docker system df` 报镜像很大，`/var/lib/docker` 却很小 | Docker 29 用 containerd 存镜像，实际在 `/var/lib/containerd`，排查磁盘别只看 `/var/lib/docker` |
| `nginx -t` 报 `http2 on` 不支持 | 宿主机 nginx 1.24 只能写 `listen 443 ssl http2;`（§5.4） |
