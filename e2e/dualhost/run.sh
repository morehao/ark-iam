#!/usr/bin/env bash
# 真·双 Host 浏览器级验证编排（隔离 Docker 栈 + 宿主 gateway + Playwright）。
#
# 设计：不碰宿主 /etc/hosts、无需 sudo/证书。DB/Redis 用一次性容器（隔离端口），
# gateway 用宿主二进制起第二套（enableHostBinding=true），浏览器用 Chromium
# --host-resolver-rules 把两个 *.test 域映射到 loopback。
#
# 用法（仓库根目录）：bash e2e/dualhost/run.sh
# 前置：本机有 docker、go、pnpm、playwright（e2e/node_modules）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
WORK="$ROOT/.dsh/tmp/e2e-dualhost"
PG_PORT=15432; REDIS_PORT=16379; GW_PORT=8200
PLATFORM_HOST="platform.test"; D_HOST="login.acme.test"
PG=ark-iam-e2e-pg; REDIS=ark-iam-e2e-redis
GW_BIN=/tmp/gw-dualhost
BOOTSTRAP_TOKEN=dev-bootstrap-token
mkdir -p "$WORK"

cleanup() {
  echo "== 清理 =="
  [ -n "${GW_PID:-}" ] && kill "$GW_PID" 2>/dev/null || true
  docker rm -f "$PG" "$REDIS" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "== 1) 起隔离 DB/Redis 容器 =="
docker rm -f "$PG" "$REDIS" >/dev/null 2>&1 || true
docker run -d --name "$PG" -e POSTGRES_USER=postgres -e POSTGRES_PASSWORD=123456 -e POSTGRES_DB=iam -p ${PG_PORT}:5432 postgres:16-alpine >/dev/null
docker run -d --name "$REDIS" -p ${REDIS_PORT}:6379 redis:7-alpine >/dev/null
for i in $(seq 1 30); do docker exec "$PG" pg_isready -U postgres >/dev/null 2>&1 && break; sleep 1; done
echo "   pg/redis ready"

echo "== 2) 生成隔离 gateway config（临时，不入库） =="
# 从仓库 config.yaml 复制并改：端口/DB/redis/issuer/consoles/enableHostBinding/签名key绝对路径
CFG="$WORK/config.yaml"; CFG_BOOT="$WORK/config-bootstrap.yaml"
cp "$ROOT/apps/gateway/config/config.yaml" "$CFG"
ABSKEY="$ROOT/apps/gateway/config/oidc-dev-key.pem"
sed -i.bak \
  -e "s/^  port: 8100/  port: ${GW_PORT}/" \
  -e "s#127.0.0.1:5432/iam#127.0.0.1:${PG_PORT}/iam#" \
  -e "s/^  addr: 127.0.0.1:6379/  addr: 127.0.0.1:${REDIS_PORT}/" \
  -e "s#http://localhost:8100/oidc#http://${PLATFORM_HOST}:${GW_PORT}/oidc#" \
  -e "s#http://localhost:4000/login#http://localhost:4100/login#" \
  -e "s#localhost:4001#localhost:4101#g" -e "s#localhost:4002#localhost:4102#g" \
  -e "s#signingPrivateKeyPath: \"config/oidc-dev-key.pem\"#signingPrivateKeyPath: \"${ABSKEY}\"#" \
  -e "s/^  enableHostBinding: false/  enableHostBinding: true/" \
  "$CFG"
rm -f "$CFG.bak"
# 引导期副本：binding=off（空库时 binding=on 会把 /install 也 404 掉，无法 HTTP 自举）。
sed 's/^  enableHostBinding: true/  enableHostBinding: false/' "$CFG" > "$CFG_BOOT"

echo "== 3) 构建 gateway =="
( cd "$ROOT/apps/gateway/cmd" && GOCACHE="$ROOT/.dsh/tmp/gocache" go build -o "$GW_BIN" . )

echo "== 4) 先以 binding=off 起 gateway 完成 HTTP 引导 =="
APP_CONFIG_PATH="$CFG_BOOT" BOOTSTRAP_TOKEN="$BOOTSTRAP_TOKEN" "$GW_BIN" >"$WORK/gw-boot.log" 2>&1 &
GW_PID=$!
for i in $(seq 1 40); do curl -sf -o /dev/null "http://127.0.0.1:${GW_PORT}/install/status" && break; sleep 0.5; done
curl -s -X POST "http://127.0.0.1:${GW_PORT}/install/initialize" -H "X-Bootstrap-Token: $BOOTSTRAP_TOKEN" -H "Content-Type: application/json" \
  -d '{"tenantName":"平台运营中心","adminUsername":"admin","adminPassword":"Admin@12345","adminEmail":"admin@example.com","adminName":"系统管理员"}' >/dev/null
echo "   install 引导完成"

echo "== 5) seed 一个 D 租户 + active primary(login.acme.test) + enable tenant binding =="
# 说明：D 主链路（建 D→verify→tls→activate→enable binding）的**逻辑正确性**已由单测
# (svcdomain/svctenant) 与浏览器级单 Host 冒烟(domain-dedicated.spec.ts)覆盖；此处仅需
# 「路由所需的行」存在，故直接 SQL seed 两 kind 的 binding，避免再跑一遍 OIDC 授权。
TID=$(python3 -c "import uuid;print(uuid.uuid4())"); DID=$(python3 -c "import uuid;print(uuid.uuid4())"); BID=$(python3 -c "import uuid;print(uuid.uuid4())")
DISS="http://${D_HOST}:${GW_PORT}/oidc"
# platform binding 的 host 由 install 按 issuer 播种（带端口），路由 normalizeHost 会去端口，故改为去端口 host。
docker exec -i "$PG" psql -U postgres -d iam >/dev/null <<SQL
UPDATE iam_console_binding SET host='${PLATFORM_HOST}' WHERE kind='platform';
INSERT INTO iam_tenant (id, created_at, updated_at, code, name, status, isolation_mode, issuer, type, domain_epoch)
  VALUES ('$TID', now(), now(), 't_d_e2e', 'D E2E 租户', 'active', 'dedicated', '$DISS', 'customer', 1);
INSERT INTO iam_domain (id, created_at, updated_at, tenant_id, domain, domain_role, domain_usage, target_domain_id, status, verification_method)
  VALUES ('$DID', now(), now(), '$TID', '${D_HOST}', 'primary', 'login', '', 'active', 'manual');
INSERT INTO iam_console_binding (id, created_at, updated_at, host, tenant_id, issuer, client_id, audience, redirect_uri, kind, status)
  VALUES ('$BID', now(), now(), '${D_HOST}', '$TID', '$DISS', 'tenant_console', 'tenant_console', 'http://${D_HOST}:${GW_PORT}/admin/callback', 'tenant', 'enable');
SQL
echo "   seed 完成 TID=$TID"

echo "== 6) 重启 gateway（binding=on） =="
kill "$GW_PID" 2>/dev/null || true; wait "$GW_PID" 2>/dev/null || true; sleep 1
APP_CONFIG_PATH="$CFG" BOOTSTRAP_TOKEN="$BOOTSTRAP_TOKEN" "$GW_BIN" >"$WORK/gw.log" 2>&1 &
GW_PID=$!
for i in $(seq 1 40); do curl -s -o /dev/null -w "" "http://127.0.0.1:${GW_PORT}/config.json" -H "Host: ${PLATFORM_HOST}" && break; sleep 0.5; done

echo "== 7) 跑 Playwright 双 Host（浏览器用 resolver 规则映射域名，直连绕代理） =="
( cd "$ROOT/e2e" && env -u http_proxy -u https_proxy -u all_proxy \
    DUALHOST_PORT="$GW_PORT" npx playwright test -c dualhost/playwright.config.ts --reporter=list )
echo "== 全部通过 =="
