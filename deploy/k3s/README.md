# ark-iam · k3s 部署清单

把 ark-iam 的 `gateway` / `gateway-d` / PostgreSQL / Redis 从 Docker Compose 迁到 k3s 后的清单。
适用：单节点 k3s、local-path、单副本（无 HA）。2026-12-18 首次在 tencent_218 落地。

## namespace 分工

| namespace | 层 | 对象 |
|---|---|---|
| `ark-iam` | 业务层 | Deployment/Service `gateway`、`gateway-d`；Secret `ark-iam-config`、`ark-iam-env`；ConfigMap `ark-iam-site` |
| `middleware` | 数据层 | StatefulSet/Service `ark-iam-postgres`、`ark-iam-redis`；PVC `ark-iam-postgres-data`、`ark-iam-redis-data`；Secret `ark-iam-data-env` |

数据库和其它应用共享 `middleware` namespace 时，Service 名必须带应用前缀（这里用 `ark-iam-postgres` / `ark-iam-redis`）。
namespace 对象是集群级共享配置（见 devops-kit 的 `cluster/namespaces.yaml`），不放进本应用的 kustomization，
避免删除本应用时误删共享的 `middleware`。
业务配置通过 FQDN 访问：

- PostgreSQL：`ark-iam-postgres.middleware.svc.cluster.local:5432`
- Redis：`ark-iam-redis.middleware.svc.cluster.local:6379`

`gateway`、`gateway-d` 仍用 `ark-iam-gateway:3930840`，两库仍是独立实例。
两个数据库 Service 都是 headless（clusterIP: None），单副本下直接解析到 Pod IP。

## 目录

```
base/
  app/
    gateway.yaml          ark-iam gateway Deployment + Service
    gateway-d.yaml        ark-iam D 网关 Deployment + Service
  data/
    postgres.yaml         PostgreSQL 18-alpine + PVC 5Gi + headless Service
    redis.yaml            Redis 7-alpine（AOF + noeviction）+ PVC 1Gi + headless Service
  kustomization.yaml
```

## 前置对象（不进 Git）

下面对象包含站点值或密钥，部署前在目标集群创建；仓库只保留引用。

| namespace | 对象 | 必需键 |
|---|---|---|
| `ark-iam` | Secret `ark-iam-config` | `config.yaml`、`config-d.yaml`、`oidc-key.pem` |
| `ark-iam` | Secret `ark-iam-env` | `GOLIB_AES_KEY` |
| `ark-iam` | ConfigMap `ark-iam-site` | `IAM_PUBLIC_HOST`、`IAM_BACKUP_PUBLIC_HOST`（必须与浏览器访问的 Host 一致） |
| `middleware` | Secret `ark-iam-data-env` | `POSTGRES_PASSWORD`、`REDIS_PASSWORD` |

**K8s 用的 config.yaml / config-d.yaml 和旧 Docker Compose 用的原始文件要分开**：
旧 `/opt/ark-iam/config/*.yaml` 里的 `postgres:5432` / `redis:6379` 是给旧 Docker 网段回滚用的；
进 `ark-iam/ark-iam-config` 的两份配置已改成 `middleware` namespace 的 FQDN（见上节）。

创建方式（服务器上，路径按实际部署目录；示例值用占位符）：

```bash
# 前置：集群已有 namespace ark-iam、middleware（集群初始化创建）

kubectl -n ark-iam create secret generic ark-iam-config \
  --from-file=config.yaml=<k8s 用 config.yaml> \
  --from-file=config-d.yaml=<k8s 用 config-d.yaml> \
  --from-file=oidc-key.pem=/opt/ark-iam/secrets/oidc-key.pem

# 密钥从既有部署取值、通过文件导入，避免写进命令行历史 / 仓库。
# kubectl -n ark-iam create secret generic ark-iam-env --from-env-file=<仅 GOLIB_AES_KEY 的文件>
# kubectl -n middleware create secret generic ark-iam-data-env --from-env-file=<仅 POSTGRES_PASSWORD / REDIS_PASSWORD 的文件>

kubectl -n ark-iam create configmap ark-iam-site \
  --from-literal=IAM_PUBLIC_HOST=<IAM_PUBLIC_HOST> \
  --from-literal=IAM_BACKUP_PUBLIC_HOST=<IAM_BACKUP_PUBLIC_HOST>
```

`BOOTSTRAP_TOKEN` 当前为空，且初始化已完成，不再下发给 Pod。

## 部署

先确认节点上已有 `ark-iam-gateway:3930840`、`postgres:18-alpine`、`redis:7-alpine` 三个镜像
（迁入时从原 Docker 镜像 `docker save` → k3s containerd import；长期应推 registry 后改 image tag）：

```bash
kubectl apply -k deploy/k3s/base
kubectl -n ark-iam get deploy,pod,svc
kubectl -n middleware get statefulset,pod,svc,pvc
```

## 数据迁移记录

首次迁入时旧数据仍在原 Docker volume 中（不改旧 volume）：

1. 停旧 `gateway`、`gateway-d`（停止写入）。
2. `pg_dump -U iam -d iam -Fc` → `pg_restore` 到新 `postgres-0`（分 namespace 后为 `middleware/ark-iam-postgres-0`）。
3. 停旧 `redis` 后原样复制 `/data`（含 `appendonlydir` 与 `dump.rdb`）到新 PVC，再起新 `redis`（分 namespace 后为 `middleware/ark-iam-redis-0`）。
4. 新 gateway 就绪后，把 `legacy-web` nginx 的 upstream 从旧 `legacy` Service 改到
   `iam-gateway.ark-iam.svc.cluster.local:80` / `iam-gateway-d.ark-iam.svc.cluster.local:80`。
5. 删掉旧 `legacy` 的手工 `Service` + `EndpointSlice`，停旧容器并 `docker update --restart=no`。

随后按「数据库与业务分 namespace」调整：数据库 StatefulSet/Service/PVC 重建到 `middleware`，
业务仍在 `ark-iam`；因换 Service 名，业务配置里的 DSN / Redis 地址改成 `middleware` 的 FQDN。
`ark-iam` namespace 内旧的数据层资源在 `middleware` 数据核对通过后删除；旧备份仍保留。

## 2026-12-23 一次性数据修复：refresh_token.issuer 回填

旧版在 refresh 轮换时丢了 `issuer`，修复前库里 `iam_refresh_token.issuer` 全为空；代码改为严格按
`(issuer, token)` 定位后，升级前先执行一次（`middleware/ark-iam-postgres-0` 内 psql）：

```sql
BEGIN;
-- 登录签发的行：issuer 取所属 client 的 issuer（application_client.issuer，创建后不可变）
UPDATE iam_refresh_token rt SET issuer = ac.issuer
  FROM iam_application_client ac
 WHERE rt.issuer = '' AND rt.application_client_id = ac.id;
-- 剩余空 issuer 行（旧轮换 bug 丢了 application_client_id，本已无法刷新）直接吊销
UPDATE iam_refresh_token SET revoked_at = now()
 WHERE issuer = '' AND revoked_at IS NULL;
COMMIT;
```

回填后库中不应再有未吊销的 `issuer = ''` 行，再部署带严格 issuer 定位的 gateway 版本。

## 约束与已知留痕

- **单节点 / 单副本**：没有高可用。local-path 的 PVC 与节点绑定，**删 PVC 会丢数据**。按 2026-12-18 约定不做定时备份，只保留迁移时的手工备份。
- namespace 分开了不等于默认有网络隔离：K8s 默认允许跨 namespace 访问；要收紧需另加 NetworkPolicy。
- `gateway` / `gateway-d` 的日志暂时仍挂 hostPath `/opt/ark-iam/logs`（沿用原 Compose 挂载）；后续让应用日志输出 stdout 后改 `emptyDir` + 日志采集。
- 健康探针沿用原容器逻辑：`/oidc/healthz` 需要 Host 头，Host 来自 ConfigMap `ark-iam-site`，没有写进清单。
- 清单只用 `kubectl apply -k` 管理；不要用 Headlamp 直接改 YAML（会把期望状态写漂移）。
- 迁完后旧 Compose 文件与旧 volume 保留作回滚，但旧容器保持 stopped + restart=no；不要误跑 `docker compose up -d`。

## 回滚（迁移窗口内）

1. 还原 `legacy-web-nginx` ConfigMap 里两条 upstream 回 `*.legacy.svc.cluster.local:80`，重启 `legacy-web`。
2. `kubectl delete -k deploy/k3s/base`（含本应用的 PVC；不含共享 namespace；确认已完成备份，或只在未切流阶段使用）。
3. 启回旧 Docker Compose stack（gateway / gateway-d / redis / postgres），其数据卷未动。

## 2026-12-29 PostgreSQL 16 → 18 升级（dump/restore + 新 PVC）

PG 大版本不兼容数据目录，不能只改 image。采用「`pg_dump -Fc` → 新建 PG18 实例 → `pg_restore`」，
**新 PVC**（`ark-iam-postgres-data-18`）承载 18 的数据，旧 PVC `ark-iam-postgres-data` 原样保留作回滚。
PG 18 镜像默认 `PGDATA=/var/lib/postgresql/18/docker`、`VOLUME=/var/lib/postgresql`；
清单里显式 `PGDATA=/var/lib/postgresql/data/pgdata` + `mountPath: /var/lib/postgresql/data`，18 镜像仍认。

1. 备份：`pg_dump -U iam -d iam -Fc` + `sts`/`pvc` yaml + 全表行数基线 → `/var/backups/pg18-upgrade-<ts>/`。
2. 停写：`kubectl -n ark-iam scale deploy gateway gateway-d --replicas=0`。
3. 删旧 STS（保 PVC）：`kubectl -n middleware delete sts ark-iam-postgres`（PVC retention=Retain）。
4. 本清单 image 改 `postgres:18-alpine`、PVC 改 `ark-iam-postgres-data-18` → `kubectl apply -k`。
5. `pg_restore -U iam -d iam --no-owner` 灌入 `iam.dump`；比对表数 40 / 索引 150 / 行数基线。
6. `kubectl -n ark-iam scale deploy gateway gateway-d --replicas=1`，探针与业务回归。
7. 回滚：`kubectl apply` 回旧 STS（16 + 旧 PVC）即可；dump 与旧 PVC 都在。
