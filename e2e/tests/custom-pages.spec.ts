import { test, expect, type APIResponse, type BrowserContext } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';
import http from 'node:http';

/**
 * 两条「共享页自定义」e2e（2026-12-17 两页自定义）：
 *
 *  1. 登出落地页（application_client.logged_out_page_url）
 *     平台 API 建 client 并配 loggedOutPageURL = http://localhost:4099/logout
 *     → 走真实授权码流程拿 id_token（SSO cookie 静默续登）
 *     → 真实 /oidc/end_session（带 id_token_hint，**不**带 post_logout_redirect_uri）
 *     → 断言 302 到自定义落地页（Location 恰为原文，不透传 state）。
 *
 *  2. 无应用准入 403 页（application_client.no_app_access_page_url）
 *     需要门禁打开：gateway 配 oidc.enforceAppAccess=true **且** 环境变量
 *     IAM_E2E_ENFORCE_APP_ACCESS=1（与 app-access.spec.ts 同款环境变量 gating）。
 *     门禁关闭时整组 skip（不是失败，也不是假绿灯）。
 *     配 noAppAccessPageURL = http://localhost:4099/no-access → 带 SSO cookie 走
 *     /oidc/authorize → /oidc/sso-login → ErrSilentLoginNoAppAccess 分支
 *     → 302 到 noAppAccessPageURL?error=no_app_access（唯一 query 参数）。
 *
 * 环境前提（与 custom-login-page.spec.ts 相同）：
 *  - gateway(:8100) / 三个前端由 e2e global-setup 起；
 *  - gateway 的 `oidc.corsAllowOrigins` 含 `http://localhost:4099`（apps/gateway/config/config.yaml）；
 *  - 自定义页由测试在 4099 端口真起一个本地 HTTP 服务提供（不走 Playwright route）。
 *
 * 本文件只写 e2e，不改业务代码。403 那条在 enforceAppAccess 未开时条件 skip。
 */

const ISSUER = 'http://localhost:8100/oidc';
const CUSTOM_ORIGIN = 'http://localhost:4099';
const ADMIN_CLIENT_ID = 'platform_admin_web';
const ADMIN_REDIRECT_URI = 'http://localhost:4001/auth/callback';
const LOGGED_OUT_PAGE = `${CUSTOM_ORIGIN}/logout`;
const NO_ACCESS_PAGE = `${CUSTOM_ORIGIN}/no-access`;

/** 应用准入门禁（oidc.enforceAppAccess）是否已打开：只有显式声明才跑 403 那条。 */
const ENFORCED = process.env.IAM_E2E_ENFORCE_APP_ACCESS === '1';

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
 * 与 custom-login-page.spec.ts 相同：走真网关 + 真 OIDC 协议。
 *
 * 注意：调用后 context 里会留下 `iam_sso_session` Cookie（context.request 与浏览器共享 cookie jar），
 * 后续可用它走 /oidc/authorize 的 SSO 静默续登（/oidc/sso-login）。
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

/**
 * 拿一个 tenant_admin_web（租户控制台 client）的 access_token。
 * tenantadmin 的 OIDC 中间件按内置 client 收紧 aud（平台控制台 token 会被 401 拒绝），
 * 所以「用租户 API 给管理员授准入」这一条必须用 tenant_admin_web 的 token。
 *
 * 前置：调用前 context 里已有 SSO Cookie（刚走过管理员登录）→ 可直接静默续登。
 * 走和 acquirePlatformAdminToken 完全相同的授权码流程，只是换 client 与回调地址。
 */
async function acquireTenantAdminToken(context: BrowserContext): Promise<string> {
  const tenantClientID = 'tenant_admin_web';
  const tenantRedirectURI = 'http://localhost:4002/auth/callback';
  const { verifier, challenge } = pkce();
  const state = `tadmin-${b64url(randomBytes(8))}`;

  const page = await context.newPage();
  await page.goto(
    authorizeURL({ clientId: tenantClientID, redirectUri: tenantRedirectURI, challenge, state })
  );
  await page.waitForURL(
    (u) =>
      u.toString().startsWith(tenantRedirectURI) && u.searchParams.has('code')
  );
  const cb = new URL(page.url());
  expect(cb.searchParams.get('state')).toBe(state);
  const code = cb.searchParams.get('code') as string;

  const tokenResp = await context.request.post(`${ISSUER}/oauth/token`, {
    form: {
      grant_type: 'authorization_code',
      code,
      redirect_uri: tenantRedirectURI,
      client_id: tenantClientID,
      code_verifier: verifier,
    },
  });
  expect(tokenResp.status()).toBe(200);
  const tokens = (await tokenResp.json()) as { access_token?: string };
  expect(tokens.access_token, 'tenant_admin_web access_token 应存在').toBeTruthy();
  await page.close();
  return tokens.access_token as string;
}

/**
 * 应用准入门禁开启（enforceAppAccess=true）时，新造的应用默认没有任何租户订阅/成员准入，
 * 因此静默登录会走 ErrSilentLoginNoAppAccess（这正是 403 用例要的）。
 * 但「登出落地页」用例仍要能走完一次正常授权码流程拿 id_token —— 所以门禁开启时
 * 要先给管理员本人补上「租户订阅 + 成员准入」两步（都走真 API，不直接改库）：
 *   1. POST /v1/platform/tenant-applications {tenantID, appID, status: enable}（平台管理员 token）
 *   2. PUT  /v1/tenant/users/{userID}/applications {appIDs: [...原有已准入, appID]}（租户管理员 token）
 */
async function grantAdminAppAccess(opts: {
  request: import('@playwright/test').APIRequestContext;
  adminToken: string;
  tenantAdminToken: string;
  tenantID: string;
  appID: string;
}): Promise<void> {
  const platformAuth = { Authorization: `Bearer ${opts.adminToken}` };
  // gateway 聚合部署下 Host 绑定是常开的：对 localhost:8100 的请求，鉴权中间件按该 Host 的
  // console_binding.audience（= platform_admin_web）验 aud，tenant_admin_web 的 token 会被判
  // "bad audience"。租户 API 的请求必须带根租户控制台的 Host（localhost:4002 → audience
  // = tenant_admin_web）才能通过；这里直接覆写 Host 头，等价于经过租户控制台那条链路。
  const tenantAuth = {
    Authorization: `Bearer ${opts.tenantAdminToken}`,
    Host: 'localhost:4002',
  };

  await envelope(
    await opts.request.post('http://localhost:8100/v1/platform/tenant-applications', {
      headers: platformAuth,
      data: { tenantID: opts.tenantID, appID: opts.appID, status: 'enable' },
    })
  );

  const userID = String(jwtClaims(opts.tenantAdminToken).user_id || '');
  expect(userID, 'tenant_admin_web 令牌应带 user_id 声明').toBeTruthy();

  const current = await envelope<{ list: Array<{ appID: string; granted: boolean }> }>(
    await opts.request.get(`http://localhost:8100/v1/tenant/users/${userID}/applications`, {
      headers: tenantAuth,
    })
  );
  // 全量替换语义：必须带上原有已准入的（否则会把管理员自己的控制台准入撤掉，命中防自锁 100787）
  const appIDs = (current.data?.list || []).filter((it) => it.granted).map((it) => it.appID);
  appIDs.push(opts.appID);

  await envelope(
    await opts.request.put(`http://localhost:8100/v1/tenant/users/${userID}/applications`, {
      headers: tenantAuth,
      data: { appIDs },
    })
  );
}

/** 起一个本地 HTTP 自定义页服务（:4099）；返回关闭函数。 */
async function startCustomPageServer(routes: Record<string, string>): Promise<() => Promise<void>> {
  const server = http.createServer((req, res) => {
    const u = new URL(req.url || '/', CUSTOM_ORIGIN);
    const html = routes[u.pathname];
    if (html !== undefined) {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(html);
      return;
    }
    res.writeHead(404);
    res.end('not found');
  });
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(4099, resolve);
  });
  return () => new Promise<void>((resolve) => server.close(() => resolve()));
}

/** 建一个「应用 + 客户端」（带自定义页 URL）。返回 client code 与 id。 */
async function createClientWithPage(opts: {
  request: import('@playwright/test').APIRequestContext;
  adminToken: string;
  tenantID: string;
  pageField: 'loggedOutPageURL' | 'noAppAccessPageURL';
  pageURL: string;
  codePrefix: string;
}): Promise<{ clientCode: string; clientID: string; appID: string }> {
  const auth = { Authorization: `Bearer ${opts.adminToken}` };
  const suffix = randomLetters(8);
  const appCode = `${opts.codePrefix}_app_${suffix}`;
  const clientCode = `${opts.codePrefix}_${suffix}`;

  const appCreate = await opts.request.post('http://localhost:8100/v1/platform/applications', {
    headers: auth,
    data: {
      code: appCode,
      name: `${opts.codePrefix} E2E 应用`,
      logoUrl: `${CUSTOM_ORIGIN}/logo.png`,
      homepageUrl: CUSTOM_ORIGIN,
      ownerTenantID: opts.tenantID,
      roleTemplate: [],
    },
  });
  const appBody = await envelope<{ appID: string }>(appCreate);
  const appID = appBody.data!.appID;

  const clientCreate = await opts.request.post(
    'http://localhost:8100/v1/platform/application-clients',
    {
      headers: auth,
      data: {
        appID,
        code: clientCode,
        name: `${opts.codePrefix} E2E 客户端 ${suffix}`,
        redirectURIs: [`${CUSTOM_ORIGIN}/callback`],
        postLogoutRedirectURIs: [`${CUSTOM_ORIGIN}/logged-out`],
        grantTypes: ['authorization_code'],
        responseTypes: ['code'],
        tokenEndpointAuthMethod: 'none',
        requirePKCE: 'enable',
        defaultScopes: ['openid', 'profile'],
        accessTokenTTL: 900,
        refreshTokenTTL: 2592000,
        [opts.pageField]: opts.pageURL,
      },
    }
  );
  const clientBody = await envelope<{ applicationClientID: string }>(clientCreate);
  const clientID = clientBody.data!.applicationClientID;
  expect(clientID).toBeTruthy();

  // 详情回显：确认新列真的写进了库（并验证写路径接受该 URL）
  const detail = await opts.request.get(
    `http://localhost:8100/v1/platform/application-clients/${clientID}`,
    { headers: auth }
  );
  const detailBody = await envelope<Record<string, unknown>>(detail);
  expect(detailBody.data?.[opts.pageField], `详情应回显 ${opts.pageField}`).toBe(opts.pageURL);

  return { clientCode, clientID, appID };
}

/** 从 admin token 的 claims 拿 tenant_id；没有则用 /v1/auth/me/tenants 兜底。 */
async function resolveTenantID(
  request: import('@playwright/test').APIRequestContext,
  adminToken: string
): Promise<string> {
  let tenantID = String(jwtClaims(adminToken).tenant_id || '');
  if (!tenantID) {
    const tr = await request.get('http://localhost:8100/v1/auth/me/tenants', {
      headers: { Authorization: `Bearer ${adminToken}` },
    });
    const body = (await tr.json()) as Envelope<{ list?: Array<{ tenantID?: string }> }>;
    tenantID = body.data?.list?.[0]?.tenantID || '';
  }
  return tenantID;
}

/**
 * 用已有 SSO Cookie 的 context，对指定 client 走一次授权码流程（静默续登 / sso-login），
 * 返回 code、state 与 PKCE verifier。供两处复用：登出用例拿 id_token；403 未开时不用。
 */
async function silentAuthorizeWithSSO(
  context: BrowserContext,
  clientCode: string
): Promise<{ code: string; state: string; verifier: string }> {
  const page = await context.newPage();
  const { verifier, challenge } = pkce();
  const state = `sso-${b64url(randomBytes(8))}`;
  await page.goto(
    authorizeURL({ clientId: clientCode, redirectUri: `${CUSTOM_ORIGIN}/callback`, challenge, state })
  );
  await page.waitForURL(
    (u) => u.toString().startsWith(`${CUSTOM_ORIGIN}/callback`) && u.searchParams.has('code')
  );
  const cb = new URL(page.url());
  expect(cb.searchParams.get('state')).toBe(state);
  const code = cb.searchParams.get('code') as string;
  expect(code).toBeTruthy();
  await page.close();
  return { code, state, verifier };
}

test.describe('登出落地页（loggedOutPageURL）', () => {
  test('带 id_token_hint 的 /oidc/end_session（无显式 post_logout_redirect_uri）→ 302 到自定义落地页', async ({
    browser,
    request,
  }) => {
    const closeServer = await startCustomPageServer({
      '/logout': '<!doctype html><html><body><h1 id="logged-out">自定义登出落地页</h1></body></html>',
      '/callback': '<!doctype html><html><body>custom callback</body></html>',
    });

    try {
      const adminCtx = await browser.newContext();
      const adminToken = await acquirePlatformAdminToken(adminCtx);
      const tenantID = await resolveTenantID(request, adminToken);
      expect(tenantID, '需要管理员所在租户作为新建应用的 ownerTenantID').toBeTruthy();

      const { clientCode, appID } = await createClientWithPage({
        request,
        adminToken,
        tenantID,
        pageField: 'loggedOutPageURL',
        pageURL: LOGGED_OUT_PAGE,
        codePrefix: 'custom_logout',
      });

      // 准入门禁开着时，新应用默认无任何准入 → 静默续登会走 403 分支；
      // 本条要的是正常授权码流拿 id_token，所以先给管理员本人补上订阅 + 准入。
      if (ENFORCED) {
        const tenantAdminToken = await acquireTenantAdminToken(adminCtx);
        await grantAdminAppAccess({ request, adminToken, tenantAdminToken, tenantID, appID });
      }

      // 同一个 context 里已有 SSO Cookie → authorize → /oidc/sso-login 静默续登 → callback(code)
      const { code, verifier } = await silentAuthorizeWithSSO(adminCtx, clientCode);

      // code + PKCE 换 token（要 id_token 作为 id_token_hint）
      const tokenResp = await adminCtx.request.post(`${ISSUER}/oauth/token`, {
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
      const idToken = tokens.id_token;
      expect(idToken, '授权码流应签发 id_token').toBeTruthy();
      // 可信 client 绑定靠 azp：确认 id_token 里的 azp 就是本次 client
      expect(jwtClaims(idToken as string).azp).toBe(clientCode);

      // —— 关键断言：/oidc/end_session（带 id_token_hint，不显式给 post_logout_redirect_uri）——
      // 用独立的 request context（无 cookie），验证「可信 client 来自验签后的 id_token_hint」本身；
      // state 也被带上，用于验证「自定义默认落地不透传 state」。
      const state = `logout-${b64url(randomBytes(8))}`;
      const endSessionURL = `${ISSUER}/end_session?${new URLSearchParams({
        id_token_hint: idToken as string,
        state,
      }).toString()}`;
      const endResp = await request.get(endSessionURL, { maxRedirects: 0 });
      expect(endResp.status(), '自定义落地页生效时 end_session 应 302').toBe(302);

      const location = endResp.headers()['location'];
      expect(location, '302 Location 应恰为自定义落地页原文（不带 state / 其他 query）').toBe(
        LOGGED_OUT_PAGE
      );
      // 明确：不带 state（OP 会把 state 合并进默认 RedirectURI；自定义默认落地不应透传）
      expect(location).not.toContain('state=');

      await adminCtx.close();
    } finally {
      await closeServer();
    }
  });
});

test.describe('无应用准入 403 页（noAppAccessPageURL）', () => {
  test.skip(
    !ENFORCED,
    '需要门禁打开：gateway 配 oidc.enforceAppAccess=true + IAM_E2E_ENFORCE_APP_ACCESS=1'
  );

  test('静默登录无应用准入 → 302 到 noAppAccessPageURL?error=no_app_access（唯一参数）', async ({
    browser,
    request,
  }) => {
    const closeServer = await startCustomPageServer({
      '/no-access': '<!doctype html><html><body><h1 id="no-access">自定义无权限页</h1></body></html>',
      '/callback': '<!doctype html><html><body>custom callback</body></html>',
    });

    try {
      const adminCtx = await browser.newContext();
      const adminToken = await acquirePlatformAdminToken(adminCtx);
      const tenantID = await resolveTenantID(request, adminToken);
      expect(tenantID, '需要管理员所在租户作为新建应用的 ownerTenantID').toBeTruthy();

      // 新建应用没有任何租户订阅/准入 → enforceAppAccess 下静默登录必然命中 ErrSilentLoginNoAppAccess
      const { clientCode } = await createClientWithPage({
        request,
        adminToken,
        tenantID,
        pageField: 'noAppAccessPageURL',
        pageURL: NO_ACCESS_PAGE,
        codePrefix: 'custom_noaccess',
      });

      const page = await adminCtx.newPage();
      const { challenge } = pkce();
      const state = `noaccess-${b64url(randomBytes(8))}`;
      await page.goto(
        authorizeURL({
          clientId: clientCode,
          redirectUri: `${CUSTOM_ORIGIN}/callback`,
          challenge,
          state,
        })
      );

      // authorize → /oidc/sso-login（带 SSO cookie）→ 无应用准入 → 302 自定义无权限页
      await page.waitForURL((u) => u.toString().startsWith(NO_ACCESS_PAGE));
      const landed = new URL(page.url());
      expect(landed.origin + landed.pathname).toBe(NO_ACCESS_PAGE);
      expect(landed.searchParams.get('error')).toBe('no_app_access');
      // 唯一 query 参数：不带 authRequestID / client_id / state / tenantID / personID / redirect_uri
      expect([...landed.searchParams.keys()]).toEqual(['error']);

      await adminCtx.close();
    } finally {
      await closeServer();
    }
  });
});
