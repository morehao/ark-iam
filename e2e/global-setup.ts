import { spawn, execSync, type ChildProcess } from 'child_process';
import { createHash, randomBytes } from 'node:crypto';
import { request } from '@playwright/test';
import { CONFIG } from './config';
import * as http from 'http';
import * as net from 'net';
import * as path from 'path';

const ROOT = path.resolve(__dirname, '..');
// 去壳后后端（go.work + apps/*）与前端（pnpm workspace + apps/*-web）都以仓库根为根目录。
const BACKEND_ROOT = ROOT;
const FRONTEND_ROOT = ROOT;

interface ServiceDef {
  name: string;
  port: number;
  cmd: string;
  args: string[];
  cwd: string;
  env?: Record<string, string>;
  /** 健康检查路径，用于验证已运行的服务是否可用 */
  healthPath: string;
}

const SERVICES: ServiceDef[] = [
  {
    name: 'IAM Backend',
    port: 8100,
    // 优先使用预编译二进制（.tmp/gateway-bin），避免 go run 首次编译
    // 缓慢导致健康检查超时；无二进制时回退 go run。
    cmd: 'go',
    args: ['run', './apps/gateway/cmd'],
    cwd: BACKEND_ROOT,
    env: {
      APP_CONFIG_PATH: path.join(ROOT, 'apps', 'gateway', 'config', 'config.yaml'),
      // 初始化引导的一次性令牌。启动期播种已删除，因此**每次全新库跑 e2e 都必须有人**
      // 调用 POST /install/initialize——本文件末尾的 ensureInitialized 就是那个调用方。
      // 未配置该变量时 /install/initialize 整体不可用（fail-closed），e2e 会直接失败并给出提示。
      BOOTSTRAP_TOKEN: CONFIG.bootstrapToken,
    },
    healthPath: '/oidc/healthz',
  },
  {
    name: 'login-web',
    port: 4000,
    cmd: 'pnpm',
    args: ['--filter', '@ark-iam/login-web', 'dev'],
    cwd: FRONTEND_ROOT,
    healthPath: '/',
  },
  {
    name: 'platform-admin-web',
    port: 4001,
    cmd: 'pnpm',
    args: ['--filter', '@ark-iam/platform-admin-web', 'dev'],
    cwd: FRONTEND_ROOT,
    healthPath: '/',
  },
  {
    name: 'tenant-admin-web',
    port: 4002,
    cmd: 'pnpm',
    args: ['--filter', '@ark-iam/tenant-admin-web', 'dev'],
    cwd: FRONTEND_ROOT,
    healthPath: '/',
  },
];

// 若预编译 gateway 二进制存在，则替换后端服务定义，避免 go run 编译慢导致超时。
const GATEWAY_BIN = path.join(BACKEND_ROOT, '.tmp', 'gateway-bin');
const fs = require('fs') as typeof import('fs');
if (fs.existsSync(GATEWAY_BIN)) {
  SERVICES[0] = {
    ...SERVICES[0],
    cmd: GATEWAY_BIN,
    args: [],
  };
}

// 探测主机列表：macOS 上 `localhost` 默认解析到 `::1`，而 vite dev server 绑的就是它。
// checkPort 与 healthCheck **必须用同一份列表**——否则会出现
// "TCP 连得上（探到 ::1）但健康检查失败（只探 127.0.0.1）"，
// 于是把一个完全健康的已启动服务判成"占用但异常"并 SIGKILL 掉。
const PROBE_HOSTS = ['127.0.0.1', '::1'];

async function checkPort(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const hosts = PROBE_HOSTS;
    let tried = 0;
    for (const host of hosts) {
      const socket = new net.Socket();
      socket.setTimeout(1500);
      socket.once('connect', () => { socket.destroy(); resolve(true); });
      socket.once('error', () => { socket.destroy(); });
      socket.once('timeout', () => { socket.destroy(); });
      socket.once('close', () => { tried++; if (tried === hosts.length) resolve(false); });
      socket.connect(port, host);
    }
  });
}

/**
 * 对已占用端口的服务做健康检查，确保它能正常响应。
 * 返回 true 表示服务健康可用，false 表示需要重启。
 *
 * 逐个尝试 PROBE_HOSTS（IPv4 与 IPv6 环回）：只探 127.0.0.1 会把绑在 ::1 上的
 * 服务（macOS 上 vite dev server 就是）误判为不健康。
 */
function healthCheckOnce(host: string, port: number, healthPath: string, timeoutMs: number): Promise<boolean> {
  return new Promise((resolve) => {
    // IPv6 字面量在 URL 里必须加方括号
    const authority = host.includes(':') ? `[${host}]` : host;
    const req = http.get(`http://${authority}:${port}${healthPath}`, { timeout: timeoutMs }, (res) => {
      // 2xx/3xx 认为健康
      const status = res.statusCode ?? 0;
      res.resume();
      resolve(status >= 200 && status < 400);
    });
    req.on('error', () => resolve(false));
    req.on('timeout', () => { req.destroy(); resolve(false); });
  });
}

async function healthCheck(port: number, healthPath: string, timeoutMs: number = 5000): Promise<boolean> {
  for (const host of PROBE_HOSTS) {
    if (await healthCheckOnce(host, port, healthPath, timeoutMs)) return true;
  }
  return false;
}

/**
 * 强行杀掉指定端口上的所有进程，确保端口干净可用。
 */
function killPort(port: number, label: string): void {
  try {
    const pids = execSync(`lsof -ti:${port}`, { encoding: 'utf-8' })
      .trim()
      .split('\n')
      .filter(Boolean);
    for (const pid of pids) {
      try {
        process.kill(parseInt(pid), 'SIGKILL');
        console.log(`  ⏹ killed stale ${label} (PID ${pid}) on port ${port}`);
      } catch {}
    }
  } catch {}
}

async function waitForPort(port: number, label: string, timeoutMs: number): Promise<boolean> {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    if (await checkPort(port)) return true;
    await new Promise((r) => setTimeout(r, 1000));
  }
  return false;
}

const children: ChildProcess[] = [];

async function globalSetup() {
  console.log('\n[globalSetup] checking and starting services...\n');

  const needStart: ServiceDef[] = [];

  for (const svc of SERVICES) {
    const running = await checkPort(svc.port);
    if (running) {
      const healthy = await healthCheck(svc.port, svc.healthPath);
      if (healthy) {
        console.log(`  ✅ ${svc.name} (port ${svc.port}) already running & healthy`);
      } else {
        console.log(`  ⚠️ ${svc.name} (port ${svc.port}) occupied but unhealthy, restarting...`);
        killPort(svc.port, svc.name);
        needStart.push(svc);
      }
    } else {
      console.log(`  ⏳ ${svc.name} (port ${svc.port}) starting...`);
      needStart.push(svc);
    }
  }

  // 注意：这里**不能**因为"服务都已在跑"就提前 return。
  // 服务健康与"系统已初始化"是两件事——启动期播种已删除，初始化只会由下面的
  // ensureInitialized() 触发。早期版本在 needStart 为空时直接 return，于是
  // "先手动起好服务（或复用开发者的 dev server）再跑 e2e"这条最自然的路径上，
  // 全新库永远不会被初始化，所有用例都撞 409/107004 失败。

  await Promise.all(
    needStart.map(
      (svc) =>
        new Promise<void>((resolve, reject) => {
          const opts: any = {
            cwd: svc.cwd,
            stdio: ['ignore', 'pipe', 'pipe'],
            detached: true,
          };
          if (svc.env) {
            opts.env = { ...process.env, ...svc.env };
          }
          const child = spawn(svc.cmd, svc.args, opts);
          children.push(child);

          child.stdout?.on('data', () => {});
          child.stderr?.on('data', () => {});

          child.on('error', (err) => {
            console.error(`[${svc.name}] spawn error: ${err.message}`);
            reject(err);
          });

          waitForPort(svc.port, svc.name, 180000).then((ok) => {
            if (ok) {
              console.log(`  ✅ ${svc.name} ready`);
              resolve();
            } else {
              console.error(`  ❌ ${svc.name} timed out`);
              reject(new Error(`${svc.name} startup timeout`));
            }
          });
        })
    )
  );

  console.log('  All services ready\n');

  // 无论服务是本次启动的、还是复用到的，都必须确保系统已初始化。
  await ensureInitialized();
  await verifyInitialized();

  // e2e 夹具：把「登录安全」的 IP 登录限流调大（不改产品默认，走产品自己的运行期设置 API）。
  await tuneLoginRateLimitForE2E();

  console.log('[globalSetup] complete\n');

  process.env.E2E_SERVICE_CHILDREN = JSON.stringify(children.map((c) => c.pid));
  // 只登记本次真正启动的端口；复用到的（already running & healthy）不在其中，
  // teardown 据此避免误杀开发者自己的服务。
  process.env.E2E_STARTED_PORTS = JSON.stringify(needStart.map((s) => s.port));
}

/** 极简 JSON 请求（供 install 引导/状态探测用；tuneLoginRateLimitForE2E 另用 playwright 的 request —— 它要跟 302 与 cookie jar）。 */
function jsonRequest(
  method: string,
  url: string,
  body?: unknown,
  headers: Record<string, string> = {}
): Promise<{ status: number; body: any }> {
  return new Promise((resolve, reject) => {
    const payload = body === undefined ? undefined : JSON.stringify(body);
    const req = http.request(
      url,
      {
        method,
        timeout: 30000,
        headers: {
          ...(payload ? { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(payload) } : {}),
          ...headers,
        },
      },
      (res) => {
        let data = '';
        res.on('data', (c) => (data += c));
        res.on('end', () => {
          let parsed: any = null;
          try {
            parsed = data ? JSON.parse(data) : null;
          } catch {
            parsed = data;
          }
          resolve({ status: res.statusCode ?? 0, body: parsed });
        });
      }
    );
    req.on('error', reject);
    req.on('timeout', () => { req.destroy(new Error('request timeout')); });
    if (payload) req.write(payload);
    req.end();
  });
}

/**
 * 确保系统已完成首次初始化。
 *
 * 为什么必须由 e2e 自己做这件事：启动期播种已删除（这是本设计的核心），
 * 后端起来只是一个**空库**——没有平台租户、没有管理员，登录页对谁都登不进去。
 * 若这里不引导，后续所有用例都会以"登录失败"告终，而根因与本用例要验证的东西毫无关系。
 *
 * 走的是与初始化页面**完全相同**的接口（D8：不引入第二条播种路径）。
 * 库已初始化时直接跳过：自锁是产品语义，e2e 不做"重置后再初始化"（那需要直接改库）。
 */
async function ensureInitialized(): Promise<void> {
  const base = CONFIG.installBaseURL;
  const status = await jsonRequest('GET', `${base}/install/status`);
  if (status.status !== 200) {
    throw new Error(
      `[globalSetup] GET /install/status 返回 ${status.status}；后端可能未就绪或未建表（检查 db.auto_migrate）`
    );
  }
  const data = status.body?.data ?? {};
  if (data.tokenRequired === false) {
    throw new Error(
      '[globalSetup] 后端未配置 BOOTSTRAP_TOKEN，/install/initialize 不可用（fail-closed）。' +
        ' e2e 在 SERVICES 的 IAM Backend env 中注入该变量；若后端已在运行，请先停掉再跑 e2e。'
    );
  }
  if (data.initialized === true) {
    console.log('  ✅ 系统已初始化，跳过首次引导');
    return;
  }
  if (data.schemaReady === false) {
    throw new Error('[globalSetup] 表结构未就绪（schemaReady=false）：确认 db.auto_migrate 为 true');
  }

  const res = await jsonRequest(
    'POST',
    `${base}/install/initialize`,
    {
      tenantName: 'E2E 平台运营中心',
      adminUsername: CONFIG.identifier,
      adminPassword: CONFIG.password,
      adminEmail: 'admin@example.com',
      adminName: '系统管理员',
    },
    { 'X-Bootstrap-Token': CONFIG.bootstrapToken }
  );
  if (res.status !== 200) {
    throw new Error(
      `[globalSetup] 首次引导失败（HTTP ${res.status}, code=${res.body?.code}）：${res.body?.msg ?? ''}`
    );
  }
  const created = res.body?.data?.report?.changes?.length ?? 0;
  console.log(`  ✅ 首次引导完成（创建 ${created} 条内置数据，管理员 ${CONFIG.identifier}）`);
}

/**
 * 引导后自检：状态必须翻转为 initialized。
 *
 * 这条断言把"引导其实没生效"与"后续用例登录失败"区分开——
 * 否则一个失败的初始化会表现成十几个互不相关的登录用例失败。
 */
async function verifyInitialized(): Promise<void> {
  const started = Date.now();
  while (Date.now() - started < 10000) {
    const st = await jsonRequest('GET', `${CONFIG.installBaseURL}/install/status`);
    if (st.body?.data?.initialized === true) return;
    await new Promise((r) => setTimeout(r, 500));
  }
  throw new Error('[globalSetup] 引导后 /install/status 仍报未初始化');
}

/**
 * e2e 夹具：把「登录安全」的 IP 登录限流调大（**不改产品默认值**）。
 *
 * 产品默认 ratePerMinute=30 / burst=10（逐 IP，pkg/loginsetting）。e2e 全量 46 个用例顺次
 * 登录、同一 IP 127.0.0.1 → 会偶发撞限流（「登录请求过于频繁」）。这里走产品本来就支持的
 * 运行期配置（平台设置 API `security.login` 分组）在测试前临时调大，跑完不恢复（e2e 库复用）。
 */
async function tuneLoginRateLimitForE2E(): Promise<void> {
  const api = await request.newContext({ timeout: 30000 });
  try {
    // 1) 走 OIDC 授权码流拿平台管理员 token（内置 platform_admin_web + PKCE）。
    const verifier = randomBytes(32).toString('base64url');
    const challenge = createHash('sha256').update(verifier).digest('base64url');
    const redirectUri = 'http://localhost:4001/auth/callback';
    const authorizeUrl =
      `${CONFIG.issuer}/authorize?` +
      new URLSearchParams({
        client_id: 'platform_admin_web',
        redirect_uri: redirectUri,
        response_type: 'code',
        scope: 'openid profile',
        state: 'e2e-setup',
        code_challenge: challenge,
        code_challenge_method: 'S256',
      }).toString();
    const authResp = await api.get(authorizeUrl); // 自动跟 302 落 login-web 登录页 URL
    const authRequestID = new URL(authResp.url()).searchParams.get('authRequestID') || '';
    if (!authRequestID) throw new Error(`未能从 authorize 重定向拿到 authRequestID: ${authResp.url()}`);

    const loginResp = await api.post(`${CONFIG.issuer}/login`, {
      data: { authRequestID, identifier: CONFIG.identifier, password: CONFIG.password },
    });
    const loginBody: any = await loginResp.json();
    if (loginBody?.code !== 0 || !loginBody?.data?.continueURL) {
      throw new Error(`管理员登录失败（code=${loginBody?.code} msg=${loginBody?.msg}）`);
    }
    const cb = await api.get(loginBody.data.continueURL); // 跟到 redirect_uri?...&code=...
    const code = new URL(cb.url()).searchParams.get('code') || '';
    if (!code) throw new Error(`登录回调未带 code: ${cb.url()}`);

    const tokenResp = await api.post(`${CONFIG.issuer}/oauth/token`, {
      form: {
        grant_type: 'authorization_code',
        code,
        redirect_uri: redirectUri,
        client_id: 'platform_admin_web',
        code_verifier: verifier,
      },
    });
    const tokens: any = await tokenResp.json();
    const accessToken = tokens?.access_token || '';
    if (!accessToken) throw new Error(`换 token 失败: ${JSON.stringify(tokens).slice(0, 200)}`);

    // 2) 读 security.login 分组 → 把 ratePerMinute / burst 调大。
    const headers = { Authorization: `Bearer ${accessToken}` };
    const listResp = await api.get(`${CONFIG.installBaseURL}/v1/platform/settings?group=security.login&page=1&pageSize=100`, { headers });
    const listBody: any = await listResp.json();
    const items: Array<{ id: string; key: string; value: string }> = listBody?.data?.list || [];
    if (items.length === 0) throw new Error(`未读到 security.login 设置项: ${JSON.stringify(listBody).slice(0, 200)}`);
    const nextValues: Record<string, string> = { ratePerMinute: '600', burst: '200' };
    for (const it of items) {
      const next = nextValues[it.key];
      if (!next) continue;
      const putResp = await api.put(`${CONFIG.installBaseURL}/v1/platform/settings/${it.id}`, { headers, data: { value: next } });
      const putBody: any = await putResp.json();
      if (putBody?.code !== 0) throw new Error(`更新设置 ${it.key} 失败: ${JSON.stringify(putBody)}`);
    }
    console.log('  ✅ e2e 登录限流已调大（security.login.ratePerMinute=600 / burst=200）');
  } finally {
    await api.dispose();
  }
}

export default globalSetup;
