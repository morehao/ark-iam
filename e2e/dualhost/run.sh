#!/usr/bin/env bash
# 真·双 Host 浏览器级验证编排（隔离 Docker 栈 + 两个宿主 gateway 实例 + Playwright）。**v3 拓扑**：
#   - 公共 gateway（dedicatedD=false）承载 platform/central Host，监听 PUBLIC_PORT；
#   - D 专用实例（dedicatedD=true, pinnedTenant=TID）承载自定义登录域，监听 D_PORT；
#   - 公共实例收到 D Host → 404（v3 反转「公共接 D」）。
#
# 设计：不碰宿主 /etc/hosts、无需 sudo/证书。DB/Redis 用一次性容器（隔离端口），
# 浏览器用 Chromium --host-resolver-rules 把 *.test 域映射到 loopback。
#
# 用法（仓库根目录）：bash e2e/dualhost/run.sh
# 前置：本机有 docker、go、pnpm、playwright（e2e/node_modules）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
WORK="$ROOT/.dsh/tmp/e2e-dualhost"
PG_PORT=15432; REDIS_PORT=16379
PUBLIC_PORT=8200; D_PORT=8201
PLATFORM_HOST="platform.test"; D_HOST="login.acme.test"
PG=ark-iam-e2e-pg; REDIS=ark-iam-e2e-redis
GW_BIN=/tmp/gw-dualhost
BOOTSTRAP_TOKEN=dev-bootstrap-token
mkdir -p "$WORK"

cleanup() {
  echo "== 清理 =="
  [ -n "${GW_PUBLIC_PID:-}" ] && kill "$GW_PUBLIC_PID" 2>/dev/null || true
  [ -n "${GW_D_PID:-}" ] && kill "$GW_D_PID" 2>/dev/null || true
  docker rm -f "$PG" "$REDIS" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "== 1) 起隔离 DB/Redis 容器 =="
docker rm -f "$PG" "$REDIS" >/dev/null 2>&1 || true
docker run -d --name "$PG" -e POSTGRES_USER=postgres -e POSTGRES_PASSWORD=123456 -e POSTGRES_DB=iam -p ${PG_PORT}:5432 postgres:16-alpine >/dev/null
docker run -d --name "$REDIS" -p ${REDIS_PORT}:6379 redis:7-alpine >/dev/null
for i in $(seq 1 30); do docker exec "$PG" pg_isready -U postgres >/dev/null 2>&1 && break; sleep 1; done
echo "   pg/redis ready"

echo "== 2) 生成公共 gateway config（临时，不入库）=="
# 从仓库 config.yaml 复制并改：端口/DB/redis/issuer/consoles/签名key绝对路径；dedicatedD=false。
CFG_PUB="$WORK/config-public.yaml"
cp "$ROOT/apps/gateway/config/config.yaml" "$CFG_PUB"
ABSKEY="$ROOT/apps/gateway/config/oidc-dev-key.pem"
sed -i.bak \
  -e "s/^  port: 8100/  port: ${PUBLIC_PORT}/" \
  -e "s#127.0.0.1:5432/iam#127.0.0.1:${PG_PORT}/iam#" \
  -e "s/^  addr: 127.0.0.1:6379/  addr: 127.0.0.1:${REDIS_PORT}/" \
  -e "s#http://localhost:8100/oidc#http://${PLATFORM_HOST}:${PUBLIC_PORT}/oidc#" \
  -e "s#http://localhost:4000/login#http://localhost:4100/login#" \
  -e "s#localhost:4001#localhost:4101#g" -e "s#localhost:4002#localhost:4102#g" \
  -e "s#signingPrivateKeyPath: \"config/oidc-dev-key.pem\"#signingPrivateKeyPath: \"${ABSKEY}\"#" \
  -e "s/^  dedicatedD: .*/  dedicatedD: false/" -e "s/^  pinnedTenant: .*/  pinnedTenant: \"\"/" \
  "$CFG_PUB"
rm -f "$CFG_PUB.bak"

echo "== 3) 构建 gateway =="
( cd "$ROOT/apps/gateway/cmd" && GOCACHE="$ROOT/.dsh/tmp/gocache" go build -o "$GW_BIN" . )

echo "== 4) 起公共 gateway，完成 HTTP 引导（Host 解析常开，空库靠精确 install 入口自举）=="
APP_CONFIG_PATH="$CFG_PUB" BOOTSTRAP_TOKEN="$BOOTSTRAP_TOKEN" "$GW_BIN" >"$WORK/gw-public.log" 2>&1 &
GW_PUBLIC_PID=$!
for i in $(seq 1 40); do curl -sf -o /dev/null "http://127.0.0.1:${PUBLIC_PORT}/install/status" && break; sleep 0.5; done
curl -s -X POST "http://127.0.0.1:${PUBLIC_PORT}/install/initialize" -H "X-Bootstrap-Token: $BOOTSTRAP_TOKEN" -H "Content-Type: application/json" \
  -d '{"tenantName":"平台运营中心","adminUsername":"admin","adminPassword":"Admin@12345","adminEmail":"admin@example.com","adminName":"系统管理员"}' >/dev/null
echo "   install 引导完成"

echo "== 5) seed 一个 D 租户 + active primary(login.acme.test) + enable tenant binding =="
TID=$(python3 -c "import uuid;print(uuid.uuid4())"); DID=$(python3 -c "import uuid;print(uuid.uuid4())"); BID=$(python3 -c "import uuid;print(uuid.uuid4())")
CID=$(python3 -c "import uuid;print(uuid.uuid4())")
DISS="http://${D_HOST}:${D_PORT}/oidc"
docker exec -i "$PG" psql -U postgres -d iam >/dev/null <<SQL
UPDATE iam_console_binding SET host='${PLATFORM_HOST}' WHERE kind='platform' AND host='${PLATFORM_HOST}:${PUBLIC_PORT}';
INSERT INTO iam_tenant (id, created_at, updated_at, code, name, status, isolation_mode, issuer, type, domain_epoch,
  allow_username_password_login, allow_email_password_login, allow_phone_password_login)
  VALUES ('$TID', now(), now(), 't_d_e2e', 'D E2E 租户', 'active', 'dedicated', '$DISS', 'customer', 1,
  'disable', 'enable', 'disable');
INSERT INTO iam_domain (id, created_at, updated_at, tenant_id, domain, domain_role, domain_usage, target_domain_id, status, verification_method)
  VALUES ('$DID', now(), now(), '$TID', '${D_HOST}', 'primary', 'login', '', 'active', 'manual');
INSERT INTO iam_console_binding (id, created_at, updated_at, host, tenant_id, issuer, client_id, audience, redirect_uri, kind, status)
  VALUES ('$BID', now(), now(), '${D_HOST}', '$TID', '$DISS', 'tenant_console', 'tenant_console', 'http://${D_HOST}:${D_PORT}/admin/callback', 'tenant', 'enable');
-- D 控制台 client（tenant_console，issuer=D）：activate 的 SQL 等价物（dualhost 不跑 activate 流程）。
INSERT INTO iam_application_client (id, created_at, updated_at, tenant_id, app_id, code, issuer, name,
  redirect_uris, post_logout_redirect_uris, grant_types, response_types, token_endpoint_auth_method,
  require_pkce, default_scopes, access_token_ttl, refresh_token_ttl, source, status)
SELECT '$CID', now(), now(), '$TID', id, 'tenant_console', '$DISS', '租户管理控制台',
  '["http://${D_HOST}:${D_PORT}/auth/callback"]'::json,
  '["http://${D_HOST}:${D_PORT}/login"]'::json,
  '["authorization_code"]'::json, '["code"]'::json, 'none',
  'enable', '["openid","profile","email"]'::json, 900, 2592000, 'builtin', 'enable'
FROM iam_application WHERE seed_key='tenant_admin' LIMIT 1;
-- 应用级登录方式（tenant_admin 应用）：关 phone → 与 D 租户级(email) 交集 = ['email_password']
UPDATE iam_application SET allow_phone_password_login='disable' WHERE seed_key='tenant_admin';
SQL
echo "   seed 完成 TID=$TID"

echo "== 6) 生成 D 专用实例 config（dedicatedD=true, pinnedTenant=TID, 端口=D_PORT）=="
CFG_D="$WORK/config-d.yaml"
cp "$CFG_PUB" "$CFG_D"
sed -i.bak \
  -e "s/^  port: .*/  port: ${D_PORT}/" \
  -e "s#http://${PLATFORM_HOST}:${PUBLIC_PORT}/oidc#http://${D_HOST}:${D_PORT}/oidc#" \
  -e "s/^  dedicatedD: .*/  dedicatedD: true/" \
  -e "s/^  pinnedTenant: .*/  pinnedTenant: \"${TID}\"/" \
  -e 's#^  frontendLoginURL: .*#  frontendLoginURL: ""#' \
  "$CFG_D"
rm -f "$CFG_D.bak"

echo "== 7) 起 D 专用实例 =="
APP_CONFIG_PATH="$CFG_D" BOOTSTRAP_TOKEN="$BOOTSTRAP_TOKEN" "$GW_BIN" >"$WORK/gw-d.log" 2>&1 &
GW_D_PID=$!
for i in $(seq 1 40); do curl -s -o /dev/null "http://127.0.0.1:${D_PORT}/config.json" -H "Host: ${D_HOST}" && break; sleep 0.5; done

echo "== 8) 跑 Playwright 双 Host（浏览器用 resolver 规则映射域名，直连绕代理） =="
( cd "$ROOT/e2e" && env -u http_proxy -u https_proxy -u all_proxy \
    PUBLIC_PORT="$PUBLIC_PORT" D_PORT="$D_PORT" npx playwright test -c dualhost/playwright.config.ts --reporter=list )
echo "== 全部通过 =="
