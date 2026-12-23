import { test, expect, type APIRequestContext, type APIResponse, type BrowserContext } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';
import http from 'node:http';

/**
 * 接入方自定义登录页（application_client.login_page_url）e2e。
 *
 * 走**真实网关 + 真实 OIDC 协议 + 真实浏览器**，不依赖控制台 SPA：
 *  1. 用直接拼出来的 /oidc/authorize（platform_admin_web，public + PKCE）走授权码流程拿管理员 token；
 *  2. 用平台 API 建一个应用 + 客户端，配 loginPageURL = http://localhost:4099/login；
 *  3. 新 browser context（无 SSO cookie）：authorize → 302 到自定义页 → 自定义页调
 *     /oidc/login-config 与 /oidc/login → continueURL → /oidc/authorize/callback → 拿到 code；
 *  4. code + PKCE verifier 换 token，验证整条链路真的闭合；
 *  5. 同一 context 再 authorize（有 SSO cookie）→ 静默续登，**不**再弹自定义登录页。
 *
 * 环境前提：
 *  - gateway(:8100) / 三个前端 dev server 由 e2e global-setup 起（同既有 e2e）；
 *  - gateway 的 `oidc.corsAllowOrigins` 含 `http://localhost:4099`（apps/gateway/config/config.yaml）；
 *  - localhost 的 admin 口令为 e2e 约定的 Admin123（全新库由 global-setup 初始化）。
 *
 * 说明：自定义页由测试在 4099 端口真起一个本地 HTTP 服务提供（不走 Playwright route）；
 * 页面里的 fetch 是真发到 gateway 的（CORS + Cookie 都是真的）。
 */

const ISSUER = 'http://localhost:8100/oidc';
const CUSTOM_ORIGIN = 'http://localhost:4099';
const ADMIN_CLIENT_ID = 'platform_admin_web';
const ADMIN_REDIRECT_URI = 'http://localhost:4001/auth/callback';
const CUSTOM_APP = '自定义登录页 E2E 应用';
const CUSTOM_LOGO = 'http://localhost:4099/logo.png';
const CUSTOM_HOMEPAGE = 'http://localhost:4099';

interface Envelope<T> {
  code: number;
  msg: string;
  data?: T;
}

const b64url = (b: Buffer) => b.toString('base64url');

function randomLetters(n: number): string {
  const a = 'abcdefghijklmnopqrstuvwxyz';
  const buf = randomBytes(n);
  let out = '';
  for (let i = 0; i < n; i += 1) out += a[buf[i] % a.length];
  return out;
}

function pkce(): { verifier: string; challenge: string } {
  const verifier = b64url(randomBytes(32));
  const challenge = b64url(createHash('sha256').update(verifier).digest());
  return { verifier, challenge };
}

function authorizeURL(opts: {
  clientId: string;
  redirectUri: string;
  challenge: string;
  state: string;
  prompt?: string;
}): string {
  const u = new URL(`${ISSUER}/authorize`);
  const q = new URLSearchParams({
    client_id: opts.clientId,
    redirect_uri: opts.redirectUri,
    response_type: 'code',
    scope: 'openid profile',
    state: opts.state,
    code_challenge: opts.challenge,
    code_challenge_method: 'S256',
  });
  if (opts.prompt) q.set('prompt', opts.prompt);
  u.search = q.toString();
  return u.toString();
}

/** 自定义登录页：真调 /oidc/login-config 与 /oidc/login（跨源 fetch，带凭证）。 */
const CUSTOM_LOGIN_PAGE_HTML = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>自定义登录页</title></head>
<body>
  <h1 id="app-name"></h1>
  <img id="logo" alt="" />
  <form id="f">
    <input id="identifier" placeholder="自定义页-用户名" />
    <input id="password" type="password" placeholder="自定义页-密码" />
    <button id="submit" type="submit">登录</button>
  </form>
  <pre id="err"></pre>
  <script>
    const authRequestID = new URLSearchParams(location.search).get('authRequestID');
    window.__customLogin = { authRequestID, loginConfig: null, loginResp: null };
    async function post(path, body) {
      const r = await fetch('http://localhost:8100/oidc' + path, {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      return r.json();
    }
    (async () => {
      try {
        const cfg = await post('/login-config', { authRequestID });
        window.__customLogin.loginConfig = cfg;
        const d = cfg.data || {};
        document.getElementById('app-name').textContent = d.appName || '';
        if (d.appLogoURL) document.getElementById('logo').src = d.appLogoURL;
        window.__customLogin.brand = { name: d.appName, logo: d.appLogoURL, homepage: d.appHomepageURL };
        document.getElementById('f').addEventListener('submit', async (ev) => {
          ev.preventDefault();
          const res = await post('/login', {
            authRequestID,
            identifier: document.getElementById('identifier').value,
            password: document.getElementById('password').value,
          });
          window.__customLogin.loginResp = res;
          try { sessionStorage.setItem('__customLoginResp', JSON.stringify(res)); } catch {}
          if (res.code === 0 && res.data && res.data.continueURL) {
            location.href = res.data.continueURL;
          } else {
            document.getElementById('err').textContent = JSON.stringify(res);
          }
        });
      } catch (e) {
        window.__customLogin.error = String((e && e.stack) || e);
        document.getElementById('err').textContent = window.__customLogin.error;
      }
    })();
  </script>
</body></html>`;

async function envelope<T>(resp: APIResponse, expectCode = 0): Promise<Envelope<T>> {
  expect(resp.status(), '业务错误与成功都应是 HTTP 200（本仓统一封装）').toBe(200);
  const body = (await resp.json()) as Envelope<T>;
  expect(body.code, `业务码不符，msg=${body.msg}`).toBe(expectCode);
  return body;
}

function jwtClaims(token: string): Record<string, unknown> {
  return JSON.parse(Buffer.from(token.split('.')[1], 'base64url').toString('utf8')) as Record<
    string,
    unknown
  >;
}

/**
 * 用 platform_admin_web（内置平台控制台 client）走授权码流程，换回管理员 access_token。
 *
 * ⚠️ 实测：当前 Playwright 的 route 拦截接不住「302 之后的目标导航」（直接 goto 能中，重定向落点不中）。
 * 因此这里**不拦截**统一登录页，而是：page.goto(authorize) 落到统一登录页
 * `localhost:4000/login?authRequestID=…`（中央 issuer 走 frontendLoginURL，login-web 独立部署）
 * → 用 `context.request`（与浏览器 context 共享 cookie jar）POST /oidc/login → 拿 continueURL
 * → page.goto 继续 → 回调 URL 上有 code。
 */
async function acquirePlatformAdminToken(context: BrowserContext): Promise<string> {
  const { verifier, challenge } = pkce();
  const state = `admin-${b64url(randomBytes(8))}`;

  const page = await context.newPage();
  await page.goto(
    authorizeURL({ clientId: ADMIN_CLIENT_ID, redirectUri: ADMIN_REDIRECT_URI, challenge, state })
  );
  await page.waitForURL(/http:\/\/localhost:4000\/login\?.*authRequestID=/);
  const authRequestID = new URL(page.url()).searchParams.get('authRequestID') as string;
  expect(authRequestID).toBeTruthy();

  const loginResp = await context.request.post(`${ISSUER}/login`, {
    data: { authRequestID, identifier: 'admin', password: 'Admin123' },
  });
  expect(loginResp.status()).toBe(200);
  const lj = (await loginResp.json()) as Envelope<{ continueURL?: string }>;
  expect(lj.code, `管理员登录应成功，msg=${lj.msg}`).toBe(0);
  expect(lj.data?.continueURL, '登录响应应带 continueURL').toBeTruthy();

  await page.goto(lj.data!.continueURL as string);
  await page.waitForURL(
    (u) => u.toString().startsWith(ADMIN_REDIRECT_URI) && u.searchParams.has('code')
  );
  const cb = new URL(page.url());
  expect(cb.searchParams.get('state')).toBe(state);
  const code = cb.searchParams.get('code') as string;

  const tokenResp = await context.request.post(`${ISSUER}/oauth/token`, {
    form: {
      grant_type: 'authorization_code',
      code,
      redirect_uri: ADMIN_REDIRECT_URI,
      client_id: ADMIN_CLIENT_ID,
      code_verifier: verifier,
    },
  });
  expect(tokenResp.status()).toBe(200);
  const tokens = (await tokenResp.json()) as { access_token?: string };
  expect(tokens.access_token, '管理员 access_token 应存在').toBeTruthy();

  await page.close();
  return tokens.access_token as string;
}

test('自定义登录页：authorize → 302 到 loginPageURL → login-config 品牌 → login → 换 token（+ 静默续登）', async ({
  browser,
  request,
}) => {
  let tenantID = '';
  let adminToken = '';

  {
    const adminCtx = await browser.newContext();
    adminToken = await acquirePlatformAdminToken(adminCtx);
    await adminCtx.close();
    const claims = jwtClaims(adminToken);
    tenantID = String(claims.tenant_id || '');
    // 没有 tenant_id claim 时，用 /v1/auth/me/tenants 兜底（返回当前用户可进入的租户）
    if (!tenantID) {
      const tr = await request.get('http://localhost:8100/v1/auth/me/tenants', {
        headers: { Authorization: `Bearer ${adminToken}` },
      });
      const body = (await tr.json()) as Envelope<{ list?: Array<{ tenantID?: string }> }>;
      tenantID = body.data?.list?.[0]?.tenantID || '';
    }
  }
  expect(tenantID, '需要管理员所在租户作为新建应用的 ownerTenantID').toBeTruthy();

  const auth = { Authorization: `Bearer ${adminToken}` };
  const suffix = randomLetters(8);
  const appCode = `custom_login_app_${suffix}`;
  const clientCode = `custom_login_${suffix}`;

  // —— 1) 建应用 + 客户端（带 loginPageURL） ——
  const appCreate = await request.post('http://localhost:8100/v1/platform/applications', {
    headers: auth,
    data: {
      code: appCode,
      name: CUSTOM_APP,
      logoUrl: CUSTOM_LOGO,
      homepageUrl: CUSTOM_HOMEPAGE,
      ownerTenantID: tenantID,
      roleTemplate: [],
    },
  });
  const appBody = await envelope<{ appID: string }>(appCreate);
  const appID = appBody.data!.appID;

  const clientCreate = await request.post('http://localhost:8100/v1/platform/application-clients', {
    headers: auth,
    data: {
      appID,
      code: clientCode,
      name: `自定义登录页 E2E 客户端 ${suffix}`,
      redirectURIs: [`${CUSTOM_ORIGIN}/callback`],
      postLogoutRedirectURIs: [`${CUSTOM_ORIGIN}/logged-out`],
      grantTypes: ['authorization_code'],
      responseTypes: ['code'],
      tokenEndpointAuthMethod: 'none',
      requirePKCE: 'enable',
      defaultScopes: ['openid', 'profile'],
      accessTokenTTL: 900,
      refreshTokenTTL: 2592000,
      loginPageURL: `${CUSTOM_ORIGIN}/login`,
    },
  });
  const clientBody = await envelope<{ applicationClientID: string }>(clientCreate);
  expect(clientBody.data!.applicationClientID).toBeTruthy();

  // —— 2) 新 context（无 SSO cookie）走自定义登录页链路 ——
  // 自定义登录页在 http://localhost:4099 上**真起**一个本地 HTTP 服务（不用 route：见上面注释，
  // Playwright route 接不住 302 落点）。
  let customPageHits = 0;
  const customServer = http.createServer((req, res) => {
    const u = new URL(req.url || '/', CUSTOM_ORIGIN);
    if (u.pathname === '/login') {
      customPageHits += 1;
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(CUSTOM_LOGIN_PAGE_HTML);
      return;
    }
    if (u.pathname === '/callback') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end('<html><body><h1 id="callback">custom callback</h1></body></html>');
      return;
    }
    if (u.pathname === '/logo.png') {
      res.writeHead(204);
      res.end();
      return;
    }
    res.writeHead(404);
    res.end('not found');
  });
  await new Promise<void>((resolve, reject) => {
    customServer.once('error', reject);
    customServer.listen(4099, resolve);
  });

  const ctx = await browser.newContext();
  const page = await ctx.newPage();
  page.on('console', (m) => console.log('[page console]', m.type(), m.text()));
  page.on('pageerror', (e) => console.log('[pageerror]', e.message));
  page.on('requestfailed', (r) => console.log('[requestfailed]', r.url(), r.failure()?.errorText));
  const { verifier, challenge } = pkce();
  const state = `custom-${b64url(randomBytes(8))}`;
  await page.goto(
    authorizeURL({ clientId: clientCode, redirectUri: `${CUSTOM_ORIGIN}/callback`, challenge, state })
  );

  // authorize → sso-login → 302 到自定义登录页（带 authRequestID）
  await page.waitForURL((u) => u.toString().startsWith(`${CUSTOM_ORIGIN}/login`) && u.searchParams.has('authRequestID'));
  expect(customPageHits).toBe(1);
  const authRequestID = new URL(page.url()).searchParams.get('authRequestID');
  expect(authRequestID, '自定义登录页 URL 应带 authRequestID').toBeTruthy();

  // 自定义页加载后自动调 /oidc/login-config（跨源，带 cookie）
  await page.waitForFunction(() => (window as any).__customLogin?.loginConfig != null);
  const loginConfig = await page.evaluate(() => (window as any).__customLogin.loginConfig);
  expect(loginConfig.code, `login-config 应成功，msg=${loginConfig.msg}`).toBe(0);
  expect(loginConfig.data.appName).toBe(CUSTOM_APP);
  expect(loginConfig.data.appLogoURL).toBe(CUSTOM_LOGO);
  expect(loginConfig.data.appHomepageURL).toBe(CUSTOM_HOMEPAGE);

  // 自定义页的表单 → POST /oidc/login → continueURL
  await page.getByPlaceholder('自定义页-用户名').fill('admin');
  await page.getByPlaceholder('自定义页-密码').fill('Admin123');
  await page.getByRole('button', { name: '登录' }).click();

  await page.waitForURL((u) => u.toString().startsWith(`${CUSTOM_ORIGIN}/callback`) && u.searchParams.has('code'));
  const cb = new URL(page.url());
  expect(cb.searchParams.get('state')).toBe(state);
  const code = cb.searchParams.get('code') as string;
  expect(code).toBeTruthy();

  // 导航到 callback 是新文档：loginResp 从 sessionStorage 读（同源跨导航保留）。
  const loginRespRaw = await page.evaluate(() => sessionStorage.getItem('__customLoginResp'));
  const loginResp = JSON.parse(loginRespRaw || 'null') as { code: number; msg: string };
  expect(loginResp?.code, `自定义页提交 /oidc/login 应成功，msg=${loginResp?.msg}`).toBe(0);

  // —— 3) code + PKCE 换 token，验证链路闭合 ——
  const tokenResp = await request.post(`${ISSUER}/oauth/token`, {
    form: {
      grant_type: 'authorization_code',
      code,
      redirect_uri: `${CUSTOM_ORIGIN}/callback`,
      client_id: clientCode,
      code_verifier: verifier,
    },
  });
  expect(tokenResp.status(), 'token 端点应返回 200').toBe(200);
  const tokens = (await tokenResp.json()) as { access_token?: string; id_token?: string };
  expect(tokens.access_token, '自定义登录页链路应能换到 access_token').toBeTruthy();
  if (tokens.id_token) {
    const claims = jwtClaims(tokens.id_token);
    expect(claims.iss).toBe(ISSUER);
    expect(String(claims.aud)).toContain(clientCode);
  }

  // —— 4) 同一 context 再 authorize：有 SSO cookie → 静默续登，不再弹自定义页 ——
  const before = customPageHits;
  const state2 = `silent-${b64url(randomBytes(8))}`;
  const { challenge: challenge2 } = pkce();
  await page.goto(
    authorizeURL({ clientId: clientCode, redirectUri: `${CUSTOM_ORIGIN}/callback`, challenge: challenge2, state: state2 })
  );
  await page.waitForURL((u) => u.toString().startsWith(`${CUSTOM_ORIGIN}/callback`) && u.searchParams.has('code'));
  expect(new URL(page.url()).searchParams.get('state')).toBe(state2);
  expect(customPageHits, '有 SSO cookie 时不应再弹自定义登录页（静默续登）').toBe(before);

  await ctx.close();
  await new Promise<void>((resolve) => customServer.close(() => resolve()));
});
