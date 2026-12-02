# 腾讯云 CVM 从零到上线（操作手册）

> 本文是**操作序列**：控制台点什么、服务器敲什么、按什么顺序。
> 配置项语义、两种数据层模式（已有实例 / compose 自带容器）、完整排障表见 [README.md](README.md)；
> 项目侧机制见 [run-and-deploy.md](../docs/design/run-and-deploy.md)。
>
> 主路径假设：**CVM + Ubuntu 22.04 + 2C4G + compose 自带 PostgreSQL/Redis + 泛域名证书**。
> 轻量应用服务器（Lighthouse）与腾讯云数据库（TencentDB）的差异见文末支线。
> 全程约 60–90 分钟，首次构建镜像占大头。

**执行位置标记**：`🖥 本地` = 你的开发机；`☁ 服务器` = SSH 登进 CVM 之后。

---

## 阶段 1　腾讯云控制台（约 10 分钟）

### 1. 购买 CVM

| 项 | 选择 |
|---|---|
| 地域 | 离用户最近的（与备案省份无关） |
| 镜像 | Ubuntu Server 22.04 LTS 64 位 |
| 规格 | **2 核 4G**（2C2G 跑 `docker build` 会 OOM） |
| 系统盘 | 高性能云硬盘 50G |
| 公网 | 分配公网 IPv4，按流量计费（新站更省） |
| 登录方式 | **密钥对**（新建时 `.pem` 只给下载一次，存好） |
| 其他 | 勾选免费开通云监控 |

记下**公网 IP**，下文记为 `<IP>`。

### 2. 配安全组

实例 → 更多 → 安全组 → 编辑规则。入站只留三条，其余删除：

| 协议端口 | 来源 | 说明 |
|---|---|---|
| `TCP:22` | `<你的出口 IP>/32`（`curl ifconfig.me`） | 出口 IP 不固定就 `0.0.0.0/0` |
| `TCP:80` | `0.0.0.0/0` | 只用做 301 跳 https |
| `TCP:443` | `0.0.0.0/0` | 业务入口 |

出站保持默认 `ALL`（`docker build` 要拉镜像）。**不要**开 5432 / 6379 / 8100。

### 3. 添加域名解析

DNSPod / 云解析 DNS → 域名 → 添加记录，三条 A 记录：

| 主机记录 | 类型 | 记录值 | TTL | 说明 |
|---|---|---|---|---|
| `iam` | A | `<IP>` | 600 | 登录页 + OIDC issuer |
| `iam-platform` | A | `<IP>` | 600 | 平台管理台 |
| `iam-tenant` | A | `<IP>` | 600 | 租户管理台 |
| `@` | A | `<IP>` | 600 | 只做 301 → `iam` |

> 三个业务 Host 都是一层子域，共用一张 `*.nohowlab.top`。**不要**用
> `console.iam.nohowlab.top` 这类二级子域——泛域名证书不覆盖二层，得另签 `*.iam.nohowlab.top`。

### 4. 下载证书（选对格式）

> **分叉说明**：本节的 A 方案是「腾讯云签发泛域名证书」，适合愿意付费换省事的人。
> **本机实际用的是附 A2 的多域名证书（Let's Encrypt + HTTP-01）**——一张证书覆盖 5 个名字、
> 不用 DNSPod Token、自动续期。两条路最终都落到 `/opt/ark-iam/certs/{fullchain.pem,privkey.pem}`，
> 下游步骤（nginx 配置、验证、收口）完全一致，**只需选一条**。

SSL 证书详情 → 证书下载，只选**一项**：

| 选项 | 结论 |
|---|---|
| **Nginx（适用大部分场景）（pem / crt / key）** | ✅ 选这个，就是给 nginx 用的 |
| Apache（crt 文件、key 文件） | 可用，但腾讯云会把站点证书与中间证书拆成两个文件（`_public.crt` + `_chain.crt`），要自己 `cat` 合并 |
| Tomcat（pfx / JKS） | Java 用，nginx 读不了 |
| IIS（pfx） | Windows 用 |
| 腾讯云宝塔面板 | 宝塔专用，本项目不用 |
| 根证书下载（crt） | ❌ 不要。根证书在客户端信任库，单独装没有意义 |

解压后包里是这样（文件名随域名走）：

```
nohowlab.top.csr            ← 申请时的 CSR，部署用不到，可删
nohowlab.top_bundle.crt     ← 证书链（站点证书 + 中间 CA）→ ssl_certificate
nohowlab.top_bundle.pem     ← 与 _bundle.crt 逐字节一致（PEM 就是 base64 的 crt）
nohowlab.top.key            ← 私钥 → ssl_certificate_key
```

对应本项目的两个文件名：

```nginx
ssl_certificate     /etc/nginx/certs/fullchain.pem;   # ← _bundle.crt（或 .pem）
ssl_certificate_key /etc/nginx/certs/privkey.pem;     # ← .key
```

两个要点：

- 必须用 **bundle** 那个。只装不带中间证书的单张 `.crt`，Chrome / curl 可能正常，但安卓 App、
  旧版 Java 客户端会报「证书链不完整」；
- 链里出现 **3 张是正常的**（站点证书 + 中间 CA + 交叉签名根），交叉签名根是给不信任新根的老客户端
  用的，不要删。

### 5. 核对证书覆盖范围（这一步是卡点，先过再往下走）

```bash
# 🖥 本地
openssl x509 -in nohowlab.top_bundle.crt -noout -subject -dates -ext subjectAltName
grep -c "BEGIN CERTIFICATE" nohowlab.top_bundle.crt      # 期望 ≥ 2（含中间证书）
```

**期望**：SAN 里有 `DNS:*.nohowlab.top` 与 `DNS:nohowlab.top` 两条。前者覆盖
`iam.` / `iam-platform.` / `iam-tenant.` 三个一层子域；后者是裸域 301 用的——泛域名**不含**裸域。

**如果 SAN 只有 `DNS:nohowlab.top, DNS:www.nohowlab.top`**：这是腾讯云**免费单域名 DV 证书**
（90 天、不支持泛域名），三个业务 Host 一个都用不了，`https://iam.nohowlab.top` 会直接证书不匹配。
两条出路：

> 手上已经有这种免费证书、又不打算为证书付费的话，**直接走 B**，本阶段只需去 DNSPod 建好 Token；
> B 的命令要在阶段 2 装完 Docker、能登录服务器之后执行。

**A. 买一张泛域名 DV（最省事）**

```
SSL 证书控制台 → 申请证书 → 付费证书 → 域名类型选「泛域名」→ *.nohowlab.top
```

几分钟签发，之后按上面第 4 步下载即可。注意有效期到期的续期仍需手工重签并覆盖两个文件。

**B. Let's Encrypt 泛域名 + 自动续期（不花钱，一次配好长期不用管）**

> 执行时机：**阶段 2 装好 Docker 之后**（下面要用 `docker compose` 做 reload）。
> 证书必须在上线前就落到 `/opt/ark-iam/certs/`，否则阶段 5 的 nginx 起不来。

前置：DNSPod Token（**不是**腾讯云 API 密钥）。DNSPod 控制台（`console.dnspod.cn`）→ 密钥管理 →
创建密钥 → 复制 `ID` 与 `Token`，权限只需「域名解析」。

```bash
# ☁ 服务器，用 root 执行（续期 cron 也落在 root 上，否则 reloadcmd 会因 docker 权限失败）
sudo -i
curl https://get.acme.sh | sh -s email=<你的邮箱>
export DP_Id="<DNSPod Token ID>"
export DP_Key="<DNSPod Token>"

# acme.sh v3 起默认 CA 已经是 ZeroSSL，需要 EAB 注册；显式切回 Let's Encrypt
~/.acme.sh/acme.sh --set-default-ca --server letsencrypt

~/.acme.sh/acme.sh --issue --dns dns_dp -d nohowlab.top -d '*.nohowlab.top'

~/.acme.sh/acme.sh --install-cert -d nohowlab.top \
  --key-file       /opt/ark-iam/certs/privkey.pem \
  --fullchain-file /opt/ark-iam/certs/fullchain.pem \
  --reloadcmd      "docker compose -f /opt/ark-iam/deploy/docker-compose.yml exec -T nginx nginx -s reload || true"
```

四个容易卡住的点：

1. `email=` 只用于注册 CA 账户，收不到验证邮件也不影响签发，但续期失败告警会发到它——填真实邮箱；
2. 必须显式 `--set-default-ca --server letsencrypt`，否则新版 acme.sh 走 ZeroSSL，要先在 ZeroSSL
   做 EAB 注册，容易在这里卡半天；
3. 用 **root** 跑。acme.sh 的续期 cron 会以安装它的那个用户运行，非 root 用户执行 `docker compose`
   往往因没进 `docker` 组而报 permission denied，续期就静默失败；
4. `--reloadcmd` 里的 compose 路径必须与服务器上的实际路径一致（本文约定 `/opt/ark-iam/deploy`）；
   末尾 `|| true` 是必须的——**证书要在阶段 2 就签好并落盘**（此时 nginx 容器还没起，reload 会失败），
   加 `|| true` 让文件照常写入、不让整条命令报错。阶段 5 首次启动 nginx 会直接读取这两个文件，
   不需要额外 reload；`reloadcmd` 的价值在后续每一次自动续期。

`--install-cert` 会把路径与 reload 命令记进续期配置，acme.sh 自带的 cron（每 60 天）续期后自动覆盖
两个文件并 reload nginx。免费证书 90 天到期本身不可怕，可怕的是手工续期忘掉——B 方案的价值就是把
续期和 reload 一起自动化。

签完自检：

```bash
# ☁ 服务器
ls -l /opt/ark-iam/certs/
openssl x509 -in /opt/ark-iam/certs/fullchain.pem -noout -dates -ext subjectAltName
# SAN 必须含 DNS:*.nohowlab.top 与 DNS:nohowlab.top；effective date 应是刚才的时刻
```

> 还有一种凑法：三张免费单域名证书各挂一个 Host（nginx 用 SNI 分别配置）。不推荐——每 90 天要
> 续三张，漏一张就是某个控制台证书过期。

---

## 阶段 2　服务器初始化（约 10 分钟）

### 6. 登录

```bash
# 🖥 本地
chmod 600 ~/Downloads/<密钥>.pem
ssh -i ~/Downloads/<密钥>.pem ubuntu@<IP>
```

### 7. 时区与时钟

OIDC 校验 token 的 `exp` / `nbf` 只有 30 秒容差，时钟漂移的典型表现是「登录成功后立刻 401」。

```bash
# ☁ 服务器
sudo timedatectl set-timezone Asia/Shanghai
timedatectl | grep -E "Time zone|synchronized"
# 必须 System clock synchronized: yes；否则 sudo systemctl restart systemd-timesyncd
```

### 8. 装 Docker 与 compose 插件

```bash
# ☁ 服务器
curl -fsSL https://get.docker.com | sudo sh
sudo systemctl enable --now docker
docker compose version      # 需要 v2.x；只有 docker-compose 说明缺 v2 插件
```

### 9. 配置镜像加速（必做）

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

> `mirror.ccs.tencentyun.com` 是腾讯云**内网**加速入口，只在 CVM 内可达；本地 Mac 配了无效。

### 10. 建目录

```bash
# ☁ 服务器
sudo mkdir -p /opt/ark-iam/{src,config,secrets,web/login,web/console,web/tenant,certs,logs,backup}
sudo chown -R "$USER":"$USER" /opt/ark-iam
```

---

## 阶段 3　上传与构建（约 20 分钟）

### 11. 构建三个前端

```bash
# 🖥 本地（仓库根）
nvm use && pnpm install
pnpm build:login && pnpm build:web && pnpm build:tenant
```

### 12. 上传前端产物

```bash
# 🖥 本地
H=<IP>
rsync -az --delete apps/login-web/dist/          ubuntu@$H:/opt/ark-iam/web/login/
rsync -az --delete apps/platform-admin-web/dist/ ubuntu@$H:/opt/ark-iam/web/console/
rsync -az --delete apps/tenant-admin-web/dist/   ubuntu@$H:/opt/ark-iam/web/tenant/
```

### 13. 上传源码与部署文件

```bash
# 🖥 本地（仓库根）
H=<IP>
rsync -az --delete \
  --exclude node_modules --exclude .git --exclude .dsh --exclude .tmp \
  --exclude output --exclude 'apps/*/dist' --exclude 'packages/*/dist' \
  ./ ubuntu@$H:/opt/ark-iam/src/
rsync -az deploy/ ubuntu@$H:/opt/ark-iam/deploy/
```

### 14. 上传证书（仅 A 方案需要）

走 **B 方案（acme.sh）** 的话这步**跳过**——证书已经由 §5 的 `--install-cert` 直接写到
`/opt/ark-iam/certs/` 了。走 A 方案（腾讯云签发的泛域名证书）才需要从本地传：

```bash
# 🖥 本地
scp <域名>_bundle.crt ubuntu@$H:/opt/ark-iam/certs/fullchain.pem
scp <域名>_bundle.key ubuntu@$H:/opt/ark-iam/certs/privkey.pem
ssh ubuntu@$H 'chmod 600 /opt/ark-iam/certs/privkey.pem'
```

### 15. 生成密钥与口令

```bash
# ☁ 服务器
cd /opt/ark-iam/secrets
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out oidc-key.pem
chmod 600 oidc-key.pem
echo "AES  : $(openssl rand -base64 24)"      # → .env GOLIB_AES_KEY
echo "ENC  : $(openssl rand -hex 32)"         # → config.yaml oidc.encryptionKey
echo "JWT  : $(openssl rand -hex 32)"         # → config.yaml jwt.signKey
echo "BOOT : $(openssl rand -hex 32)"         # → .env BOOTSTRAP_TOKEN（临时）
echo "DBPW : $(openssl rand -hex 24)"         # → .env POSTGRES_PASSWORD + DSN 口令
echo "REDPW: $(openssl rand -hex 24)"         # → .env REDIS_PASSWORD + redis_config.password
```

**这 6 个值直接决定能不能起来，先记到本地密码管理器。** `oidc-key.pem` 是 OP 签名私钥，
初始化之后再换会让所有已签发 token 的 `kid` 失效，第一次就定好并纳入备份。

### 16. 构建镜像

```bash
# ☁ 服务器
cd /opt/ark-iam/deploy
SRC_DIR=/opt/ark-iam/src docker compose build gateway
```

首次会拉 `golang:1.26-alpine`，5–10 分钟。若机器只有 2G 内存（编译 OOM），改成本地交叉构建后传镜像：

```bash
# 🖥 本地
docker buildx build --platform linux/amd64 -t ark-iam-gateway:local \
  -f apps/gateway/scripts/Dockerfile --load .
docker save ark-iam-gateway:local | gzip | ssh ubuntu@$H 'gunzip | docker load'
```

---

## 阶段 4　写配置（约 10 分钟）

### 17. 写 `.env`

```bash
# ☁ 服务器
cd /opt/ark-iam/deploy
cp .env.example .env
vim .env
```

内容（`<...>` 换成阶段 15 的输出）：

```bash
GOLIB_AES_KEY=<AES>
BOOTSTRAP_TOKEN=<BOOT>

# 数据层：自带容器
COMPOSE_FILE=docker-compose.yml:docker-compose.bundled.yml
POSTGRES_PASSWORD=<DBPW>
REDIS_PASSWORD=<REDPW>

SRC_DIR=/opt/ark-iam/src
IMAGE_TAG=2026-12-01
```

### 18. 写 `config.yaml`

```bash
# ☁ 服务器
cp /opt/ark-iam/src/deploy/config/config.yaml.example /opt/ark-iam/config/config.yaml
chmod 600 /opt/ark-iam/config/config.yaml
vim /opt/ark-iam/config/config.yaml
```

只改这 4 处，其余保持模板原样：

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

顺手删掉模板里注释掉的备用 `- dsn:` 行，避免下次改错。

> `.env` 的 `POSTGRES_PASSWORD` 与 DSN 里的口令**必须是同一个值**；
> 不一致的报错是 `password authentication failed`，容易误判成网络问题。

### 19. 放行运维出口 IP 到初始化接口

```bash
# 🖥 本地
curl ifconfig.me
```

```nginx
# ☁ 服务器：/opt/ark-iam/deploy/nginx/iam.conf
allow 203.0.113.10;   # ← 换成上一条命令的输出
```

`/install/initialize` 等价于「创建平台管理员」的权限，默认只放行本机与这里填的 IP。

---

## 阶段 5　启动与初始化（约 15 分钟）

### 20. 起服务

```bash
# ☁ 服务器
cd /opt/ark-iam/deploy
docker compose up -d
docker compose ps                                   # 4 个服务；gateway/postgres/redis 应 healthy
curl -s http://127.0.0.1:8100/install/status        # {"initialized":false,...}
```

此时业务接口一律 409（`107004`）属**预期**：库还没初始化，`BootstrapGuard` 在拦。

起不来先看日志：

```bash
docker compose logs --tail=50 gateway
```

| 日志关键字 | 处理 |
|---|---|
| `cookieSecure must be true` / `encryptionKey must be configured` | 阶段 18 没填全（`server.env: prod` 的 fail-closed 校验） |
| `password authentication failed` | `.env` 与 DSN 口令不一致 |
| `connection refused` / `no such host` | `config.yaml` 主机名写错：自带容器是 `postgres` / `redis`，不是 `localhost` |
| `open /app/secrets/oidc-key.pem: is a directory` | 阶段 15 的文件没生成，Docker 把挂载点建成了目录：`rm -rf` 后重建文件 |

### 21. 浏览器完成初始化

打开 **https://iam.nohowlab.top/install**：

1. 租户名 —— 默认「平台运营中心」，可直接下一步；
2. 管理员 —— 用户名、口令（8–128 位，含大小写与数字）、姓名、邮箱或手机号（至少一个）；
3. 内置数据确认 —— 粘贴 `BOOTSTRAP_TOKEN`，提交。

看到「内置数据已写入」即完成，**端点从此永久自锁**（再次调用返回 409）。

### 22. 立刻收口

```bash
# ☁ 服务器
cd /opt/ark-iam/deploy
sed -i 's/^BOOTSTRAP_TOKEN=.*/BOOTSTRAP_TOKEN=/' .env
docker compose up -d gateway                       # 重建容器，环境里不再有令牌

# nginx：删掉自己的 allow 行，只留本机放行
vim nginx/iam.conf
docker compose exec nginx nginx -t && docker compose exec nginx nginx -s reload
```

这一步不做，等于把「创建平台管理员」的权限长期挂在公网。

---

## 阶段 6　验收（约 10 分钟）

### 23. 命令行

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
必须落在各自独立 Host 上，见 README §0）。

### 24. 浏览器

- [ ] `https://iam.nohowlab.top/login` 正常显示登录页，无证书告警
- [ ] `https://iam-platform.nohowlab.top` 跳登录 → 初始管理员能进，侧栏菜单出现
- [ ] `https://iam-tenant.nohowlab.top` 同一账号能进
- [ ] 平台控制台登出后，刷新租户控制台立即回到登录页（共享 Redis 的会话活性校验生效）
- [ ] 控制台静置超过 token 有效期仍能用（iframe 静默续期没被 CSP 挡住）

---

## 阶段 7　上线后在腾讯云侧做的事

### 25. 自动快照

CVM → 快照 → 自动快照策略：每天 1 次、保留 7 天，绑定实例。
自带容器模式下 PG 数据就在系统盘，这是唯一的整体兜底。

### 26. 云监控告警

CPU > 80%、磁盘使用率 > 85%、公网出带宽打满，各配一条。

### 27. 公安联网备案

ICP 备案通过只是第一步：网站**上线后 30 日内**到「全国互联网安全管理服务平台」登记，
腾讯云备案控制台有入口。漏了会被通知整改。

### 28. 备份 cron

```bash
# ☁ 服务器
crontab -e
```

```
20 3 * * * cd /opt/ark-iam/deploy && docker compose exec -T postgres pg_dump -U iam -d iam -Fc > /opt/ark-iam/backup/iam-$(date +\%F).dump && tar czf /opt/ark-iam/backup/secrets-$(date +\%F).tgz -C /opt/ark-iam config secrets certs && find /opt/ark-iam/backup -type f -mtime +14 -delete
```

备份要能**恢复**才算数：每月挑一份 `pg_restore` 到临时库验证一次。

---

## 支线 A　轻量应用服务器（Lighthouse）

只有两处不同，其余步骤与上文一致：

1. 防火墙在**实例详情 → 防火墙**页签（没有"安全组"这个入口），同样加 `22 / 80 / 443` 三条；
2. 若选的是 Docker 应用镜像，可能已自带 Docker，阶段 8 可跳过；带宽是套餐包月，打满会限速而非额外计费。

---

## 支线 B　改用腾讯云数据库（PostgreSQL / Redis）

替换阶段 17–18，其余不变：

1. **云数据库 PostgreSQL**：同地域同 VPC，版本 ≥ 13；建库 `iam` + 账号；
   PG 15+ 还要 `GRANT ALL ON SCHEMA public TO iam;`（否则建表被拒）；
2. **云数据库 Redis**：选**标准版**并设密码。**不要启用 ACL 用户名**——当前配置只读
   `addr` / `password` / `db`，读不到 username；
3. 两个实例都**不开公网访问**，安全组放行 CVM 内网 IP；
4. `.env` 删掉 `COMPOSE_FILE` 与两个数据层口令；
5. `config.yaml` 换成内网地址：

```yaml
db_configs:
  - dsn: "postgres://iam:<口令>@10.0.0.12:5432/iam?sslmode=disable&TimeZone=Asia/Shanghai"
    service: iam

redis_config:
  addr: "10.0.0.13:6379"
  password: "<Redis 密码>"
```

6. 备份改为连实例导出：

```bash
# ☁ 服务器
docker run --rm -e PGPASSWORD='<口令>' postgres:16-alpine \
  pg_dump -h 10.0.0.12 -U iam -d iam -Fc > /opt/ark-iam/backup/iam-$(date +%F).dump
```

云托管自带备份，但升级前仍建议手工导一份。

---

## 速查：哪个值写在哪里

| 生成物 | 写到 |
|---|---|
| `AES` | `.env` → `GOLIB_AES_KEY` |
| `BOOT` | `.env` → `BOOTSTRAP_TOKEN`（初始化后清空） |
| `DBPW` | `.env` → `POSTGRES_PASSWORD`；`config.yaml` → DSN 里的口令 |
| `REDPW` | `.env` → `REDIS_PASSWORD`；`config.yaml` → `redis_config.password` |
| `ENC` | `config.yaml` → `oidc.encryptionKey` |
| `JWT` | `config.yaml` → `jwt.signKey` |
| `oidc-key.pem` | 服务器 `/opt/ark-iam/secrets/`（compose 挂到容器 `/app/secrets/`） |
| 证书 | 服务器 `/opt/ark-iam/certs/{fullchain.pem,privkey.pem}` |

## 升级与回滚（上线后日常）

```bash
# 🖥 本地：改完代码重新 build 前端 + rsync 源码
# ☁ 服务器
cd /opt/ark-iam/deploy
sed -i 's/^IMAGE_TAG=.*/IMAGE_TAG=2026-12-15/' .env     # 新版本号，便于回滚
docker compose build gateway && docker compose up -d gateway

# 回滚
IMAGE_TAG=2026-12-01 docker compose up -d gateway
```

---

## 附：本机实际形态（2026-12-02 部署记录）

这台 CVM 上 80/443 **已被宿主机 nginx 占用**（还有 logto、colour-demo 两个站点在跑），
所以没有走本文主线的「compose 自带 nginx」，改成下面这套。换机器部署时先确认 80/443 是否空闲，
再决定用哪种形态。

### A1. 反代落在宿主机 nginx

| 仓库文件 | 服务器位置 | 说明 |
|---|---|---|
| `nginx/iam-host.conf` | `/etc/nginx/sites-available/iam.conf`（软链到 `sites-enabled/`） | 三个业务 Host + 裸域 301；root 直接指 `/opt/ark-iam/web/*` |
| `nginx/proxy.inc` | `/etc/nginx/snippets/iam-proxy.inc` | 反代公用头（Host / X-Forwarded-*） |

安装：

```bash
# 🖥 本地
scp deploy/nginx/iam-host.conf root@<IP>:/etc/nginx/sites-available/iam.conf
scp deploy/nginx/proxy.inc     root@<IP>:/etc/nginx/snippets/iam-proxy.inc

# ☁ 服务器
ln -sf /etc/nginx/sites-available/iam.conf /etc/nginx/sites-enabled/iam.conf
nginx -t && systemctl reload nginx
```

两个本机特有的坑：

- **nginx 1.24 不支持 `http2 on;`**（1.25.1+ 才有），只能写 `listen 443 ssl http2;`——写错会直接
  启动失败；
- `nginx -t` 会打印一条 `protocol options redefined for 0.0.0.0:443 in sites-enabled/logto`
  警告，来自共存的旧站点，不影响本项目的 HTTP/2；要么忽略，要么给 logto 的 listen 也补上 `http2`。

### A2. 证书用 HTTP-01 多域名，不是 DNS-01 泛域名

没走 §5-B 的 `--dns dns_dp`（那需要 DNSPod Token），改用 **HTTP-01 一次签 5 个名字**，
同样不花钱、不需要 API Token：

```bash
# ☁ 服务器（root）
curl https://get.acme.sh | sh -s email=<你的邮箱>
~/.acme.sh/acme.sh --set-default-ca --server letsencrypt
~/.acme.sh/acme.sh --issue -w /var/www/acme \
  -d nohowlab.top -d www.nohowlab.top \
  -d iam.nohowlab.top -d iam-platform.nohowlab.top -d iam-tenant.nohowlab.top
~/.acme.sh/acme.sh --install-cert -d nohowlab.top \
  --key-file /opt/ark-iam/certs/privkey.pem \
  --fullchain-file /opt/ark-iam/certs/fullchain.pem \
  --reloadcmd "systemctl reload nginx"
```

前置：`iam-host.conf` 的 80 端口块里那条 `location /.well-known/acme-challenge/ { root /var/www/acme; }`
**必须一直保留**，acme.sh 每 60 天左右续期都靠它。

两者的取舍：HTTP-01 的证书名字固定在签发那一刻（新增子域要重签）；泛域名证书能覆盖任意新增子域，
但要 DNSPod Token 且走 DNS-01。当前 5 个名字固定，前者更简单。

### A3. 起服务：nginx 已拆成独立叠加文件，`up -d` 不会抢 80/443

nginx 服务从 base 文件移到了 `docker-compose.nginx.yml`（只有 80/443 空闲的专用服务器才加载），
因此宿主 nginx 形态下 `docker compose up -d` 是安全的：

```bash
cd /opt/ark-iam/deploy
docker compose config --services      # 期望：gateway / postgres / redis（不含 nginx）
docker compose up -d
docker compose ps
```

`.env` 里对应的组合（本机现状）：

```bash
COMPOSE_FILE=docker-compose.yml:docker-compose.bundled.yml
```

## 附 B：本次部署实录与踩坑（2026-12-02）

### B1. 构建改成「本地交叉编译 + docker load」，服务器不参与编译

**事故**：在 4 GiB 的 CVM 上直接 `docker compose build gateway`（7 个 Go 模块全量编译），
内存被 swap 打满，整机 I/O 阻塞——不只是我们的服务，宿主 nginx、原有的两个站、甚至 sshd 全部失去响应，
只能从腾讯云控制台强制重启。**现象特征**：`ping` 通、TCP 能握手（内核队列应答），但所有应用层超时。

之后改成在本地构建、服务器只 `docker load`，全程 23 秒编译 + 几十 MB 传输：

```bash
# 🖥 本地（仓库根，Mac arm64 上交叉编译 amd64）
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /tmp/arkiam-gateway ./apps/gateway/cmd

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

# 注意：buildx 会往 ~/.docker/buildx 写活动文件，若被沙箱/权限挡住，改用 DOCKER_CONFIG 指到可写目录
cd /tmp/gwimg && DOCKER_CONFIG=<可写目录> docker build --platform linux/amd64 -t ark-iam-gateway:<IMAGE_TAG> .

docker save ark-iam-gateway:<IMAGE_TAG> | gzip -1 | ssh root@<IP> 'gunzip | docker load'
```

服务器侧 `docker compose up -d gateway` 会直接用这个镜像（compose 里有 `build:` 段，但只要镜像存在就不会重建）。

> 附带修掉的真 bug：仓库 4 个 Dockerfile 原本是 `golang:1.26-alpine`，而 `go.work` 与 8 个模块都要求
> `go 1.27.0`，**任何 `docker build` 都会在 `go work sync` 阶段失败**（`go.work requires go >= 1.27.0`）。
> 已统一改为 `golang:1.27-alpine`。

### B2. 前端产物上传必须带尾随斜杠

```bash
rsync -az --delete apps/login-web/dist/  <host>:/opt/ark-iam/web/login/   # ✅ 内容是根
rsync -az --delete apps/login-web/dist   <host>:/opt/ark-iam/web/login/   # ❌ 变成 web/login/dist/
```

漏掉斜杠的后果不是"少一个文件"，而是 nginx 的 root 下多套一层 `dist/`，表现为
`/login` → 404（找不到 index.html）、`/` → 403（`directory index ... is forbidden`）。
看 `nginx -t` 和 `nginx -T` 都正常，只有 `error.log` 里的 `open() ".../index.html" failed` 能定位。

### B3. 初始化完成后的入口是「控制台」，不是 `/login`

`/login` 只是 OP 登录 UI，必须由 OIDC 授权请求带着 `authRequestID` 进来：

```
https://iam-platform.nohowlab.top
  → /oidc/authorize?client_id=platform_admin_web&...
  → 302 /oidc/sso-login?authRequestID=ar-xxx
  → 302 /login?authRequestID=ar-xxx        ← 只有这个 URL 能正常渲染表单
  → 登录成功 → /auth/callback
```

手动打开 `/login` 会看到「缺少认证请求 ID / 认证请求无效」两条红框，属**预期**（不是部署问题）。
`authRequestID` 是一次性的，刷新同一个 `/login?authRequestID=...` 也可能报"请求无效"。

初始化完成后的收口状态（应如此）：

```bash
curl -s https://iam.nohowlab.top/install/status
# {"initialized":true,"tokenRequired":false,"schemaReady":true,...}

curl -s -X POST https://iam.nohowlab.top/install/initialize   # 公网
# nginx: 403（allow 127.0.0.1 / deny all）；本机: {"code":107002}（令牌已清）
```

### B4. 磁盘去哪了：Docker 29 用 containerd 存镜像

`docker system df` 报镜像 9 GB，但 `/var/lib/docker` 只有 42 MB——**镜像在 `/var/lib/containerd`**
（Docker 29 默认 containerd 镜像存储，`docker info` 的 driver 显示 `overlayfs`）。排查磁盘别只看 `/var/lib/docker`。

这台机器 40 GB 盘的实际构成（清理前 32 G 占用）：

| 位置 | 大小 | 性质 |
|---|---|---|
| `/root/.npm` | 6.9 G | npm 缓存，可再生 |
| `/var/lib/containerd` | 9.5 G | 镜像 + buildkit 构建缓存 |
| `/usr` | 4.6 G | 系统 |
| `/root/.cache`（uv/playwright）、`.local`、`.rustup`、`.vscode-server` | 1.8 G + 1.7 G + 1.4 G + 819 M | 各语言工具链与远端 IDE |
| `/var/log/journal` | 4.0 G | systemd 日志 |

一次性清理（约 13 G，全部可再生）：

```bash
docker builder prune -af          # 构建缓存
npm cache clean --force           # npm 缓存
journalctl --vacuum-size=100M     # 系统日志
apt-get clean
```

### B5. 运维快查

```bash
cd /opt/ark-iam/deploy

docker compose ps                                   # 三个容器状态（gateway 应 healthy）
docker compose logs -f --tail=100 gateway           # 应用日志
curl -s http://127.0.0.1:8100/oidc/healthz          # 进程存活
curl -s https://iam.nohowlab.top/install/status     # 初始化状态

docker compose restart gateway                      # 只重启应用
docker compose up -d gateway                        # 配置/镜像变更后重建

nginx -t && systemctl reload nginx                  # 改了 /etc/nginx/sites-available/iam.conf 后
ls -l /opt/ark-iam/certs/                           # 证书文件时间戳（acme.sh 续期后应更新）

# 升级：本地构建新镜像 → IMAGE_TAG 改版本 → 服务器 load → up -d
# 回滚：IMAGE_TAG=<旧版本> docker compose up -d gateway
```
