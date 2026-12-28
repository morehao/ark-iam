import { test, expect, type APIRequestContext, type APIResponse } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';
import http from 'node:http';
import { CONFIG } from '../config';
import { adminDirectLogin } from '../helpers/oidc-helpers';

/**
 * 登录方式策略（应用级 + D 租户级）e2e —— 真实网关 + 真实 OIDC 协议 + 真实浏览器。
 *
 * 覆盖（本期「组合登录方式」= <identifier>_<credential>，当前仅密码组合
 * username_password / email_password / phone_password；email_otp / phone_otp 预留且非法）：
 *  1. 应用级配置读写：POST/GET/PUT `/v1/platform/applications`，`loginMethods` 创建、详情、
 *     列表回显、更新；非法值（含未实现的 email_otp / phone_otp）被拒 `100767`；显式 [] 全关。
 *  2. 租户级配置（D-only）：shared 租户写 `loginMethods` 被拒 `100213`；D 租户可写并回显。
 *  3. 登录入口门禁：真实 /oidc/authorize → /oidc/login-config 返回生效交集；未开放方式
 *     （仅 email_password 时提交 username）在**密码校验前**返回 `110019`，不完成授权；
 *     允许方式可登录拿 code 并换 token。
 *  4. 前端展示：登录页按生效登录方式推导「邮箱」label 与「请输入邮箱」placeholder；
 *     `loginMethods: []` → 警告 + 禁用登录；login-config 加载失败 → fail-closed 提示 + 禁用。
 *
 * 说明：
 *  - 断言口径：本仓统一响应封装下业务错误也是 **HTTP 200 + body.code != 0**，不能拿 resp.ok() 判。
 *  - 数据：e2e 库复用不重置 → 所有 code / 域名 / 邮箱都用随机 suffix，避免残留冲突。
 *  - 登录流程不依赖控制台 SPA：直接拼 /oidc/authorize（public client + PKCE），按 custom-login-page
 *    的同一套路走完「authorize → login-web → /oidc/login → continueURL → callback code → token」。
 *  - 跨 issuer / D Host 场景见 e2e/dualhost（需要 D 专用实例）；本文件主栈只有中央 issuer。
 */

const ISSUER = CONFIG.issuer; // http://localhost:8100/oidc
const API = `${CONFIG.installBaseURL}/v1/platform`;
// 本用例专用的 callback origin（避开 custom-login-page.spec.ts 的 4099）。
const CALLBACK_PORT = 4098;
const CALLBACK_ORIGIN = `http://localhost:${CALLBACK_PORT}`;
const CALLBACK_URI = `${CALLBACK_ORIGIN}/callback`;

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
}): string {
  const u = new URL(`${ISSUER}/authorize`);
  u.search = new URLSearchParams({
    client_id: opts.clientId,
    redirect_uri: opts.redirectUri,
    response_type: 'code',
    scope: 'openid profile',
    state: opts.state,
    code_challenge: opts.challenge,
    code_challenge_method: 'S256',
  }).toString();
  return u.toString();
}

function jwtClaims(token: string): Record<string, unknown> {
  return JSON.parse(Buffer.from(token.split('.')[1], 'base64url').toString('utf8')) as Record<
    string,
    unknown
  >;
}

async function envelope<T>(resp: APIResponse, expectCode = 0): Promise<Envelope<T>> {
  expect(resp.status(), '业务错误与成功都应是 HTTP 200（本仓统一封装）').toBe(200);
  const body = (await resp.json()) as Envelope<T>;
  expect(body.code, `业务码不符，msg=${body.msg}`).toBe(expectCode);
  return body;
}

async function codeOf(resp: APIResponse): Promise<number> {
  expect(resp.status(), '业务错误与成功都应是 HTTP 200（本仓统一封装）').toBe(200);
  return ((await resp.json()) as Envelope<unknown>).code;
}

/** 从 oidc-client-ts 的 sessionStorage 取 access_token（键形如 oidc.user:<authority>:<client_id>）。 */
async function accessTokenOf(page: import('@playwright/test').Page): Promise<string> {
  const token = await page.evaluate(() => {
    for (let i = 0; i < sessionStorage.length; i += 1) {
      const key = sessionStorage.key(i) || '';
      if (!key.startsWith('oidc.user:')) continue;
      try {
        const v = JSON.parse(sessionStorage.getItem(key) || '{}') as { access_token?: string };
        if (v.access_token) return v.access_token;
      } catch {
        /* ignore */
      }
    }
    return '';
  });
  expect(token, '未能从 sessionStorage 取到管理员 access_token').toBeTruthy();
  return token;
}

/** 真实浏览器登录平台管理台并取管理员 access_token + 其所属租户 id。 */
async function adminAuth(page: import('@playwright/test').Page): Promise<{ token: string; tenantID: string }> {
  await adminDirectLogin(page);
  const token = await accessTokenOf(page);
  let tenantID = String(jwtClaims(token).tenant_id || '');
  if (!tenantID) {
    // 兜底：/v1/auth/me/tenants 返回当前用户可进入的租户
    const resp = await page.request.get(`${CONFIG.installBaseURL}/v1/auth/me/tenants`, {
      headers: { Authorization: `Bearer ${token}` },
    });
    const body = (await resp.json()) as Envelope<{ list?: Array<{ tenantID?: string }> }>;
    tenantID = body.data?.list?.[0]?.tenantID || '';
  }
  expect(tenantID, '需要管理员所在租户作为新建应用的 ownerTenantID').toBeTruthy();
  return { token, tenantID };
}

interface Ctx {
  token: string;
  tenantID: string;
  auth: { Authorization: string };
}

async function withAdmin(page: import('@playwright/test').Page): Promise<Ctx> {
  const { token, tenantID } = await adminAuth(page);
  return { token, tenantID, auth: { Authorization: `Bearer ${token}` } };
}

/** 建一个带登录方式策略的应用 + 一个可用授权码流程的 public client（PKCE）。 */
async function createAppAndClient(
  request: APIRequestContext,
  ctx: Ctx,
  loginMethods: string[],
): Promise<{ appID: string; clientCode: string; suffix: string }> {
  const suffix = randomLetters(8);
  const appCode = `lm_app_${suffix}`;
  // client code 规则：仅小写字母与下划线（不允许数字）→ suffix 全用字母
  const clientCode = `lm_client_${suffix}`;

  const appResp = await request.post(`${API}/applications`, {
    headers: ctx.auth,
    data: {
      code: appCode,
      name: `登录方式 E2E 应用 ${suffix}`,
      ownerTenantID: ctx.tenantID,
      roleTemplate: [],
      loginMethods,
    },
  });
  const appBody = await envelope<{ appID: string }>(appResp);
  const appID = appBody.data!.appID;
  expect(appID, '创建应用应返回 appID').toBeTruthy();

  const clientResp = await request.post(`${API}/application-clients`, {
    headers: ctx.auth,
    data: {
      appID,
      code: clientCode,
      name: `登录方式 E2E 客户端 ${suffix}`,
      redirectURIs: [CALLBACK_URI],
      postLogoutRedirectURIs: [`${CALLBACK_ORIGIN}/logged-out`],
      grantTypes: ['authorization_code'],
      responseTypes: ['code'],
      tokenEndpointAuthMethod: 'none',
      requirePKCE: 'enable',
      defaultScopes: ['openid', 'profile'],
      accessTokenTTL: 900,
      refreshTokenTTL: 2592000,
    },
  });
  const clientBody = await envelope<{ applicationClientID: string }>(clientResp);
  expect(clientBody.data?.applicationClientID, '创建 OAuth 客户端应返回 applicationClientID').toBeTruthy();
  return { appID, clientCode, suffix };
}

/** 起一个本地 4098 callback 服务（真 HTTP，不是 route 拦截；见 custom-login-page 的同类注释）。 */
async function startCallbackServer(): Promise<{ server: http.Server; close: () => Promise<void> }> {
  const server = http.createServer((req, res) => {
    const u = new URL(req.url || '/', CALLBACK_ORIGIN);
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    res.end(`<html><body><h1 id="cb">login-method e2e callback</h1><div>${u.search}</div></body></html>`);
  });
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(CALLBACK_PORT, resolve);
  });
  return { server, close: () => new Promise<void>((resolve) => server.close(() => resolve())) };
}

// ---------------------------------------------------------------------------
// 1) 应用级配置读写
// ---------------------------------------------------------------------------

test.describe('登录方式策略 · 应用级配置读写', () => {
  test('创建/详情/列表回显 → 更新 → 非法值 100767 → 显式空集全关', async ({ page, request }) => {
    const ctx = await withAdmin(page);
    const { appID, suffix } = await createAppAndClient(request, ctx, ['email_password']);

    // 详情回显（固定顺序、单值）
    const detail1 = await envelope<{ appID: string; loginMethods: string[] }>(
      await request.get(`${API}/applications/${appID}`, { headers: ctx.auth }),
    );
    expect(detail1.data?.loginMethods).toEqual(['email_password']);

    // 列表回显
    const listResp = await request.get(`${API}/applications?page=1&pageSize=100`, { headers: ctx.auth });
    const listBody = await envelope<{ list: Array<{ appID: string; loginMethods: string[] }> }>(listResp);
    const row = (listBody.data?.list || []).find((x) => x.appID === appID);
    expect(row, '应用列表应包含刚创建的应用').toBeTruthy();
    expect(row!.loginMethods).toEqual(['email_password']);

    // 更新为另一个子集（顺序由服务端按固定顺序归一：username_password → email_password → phone_password）
    const base: Record<string, unknown> = {
      name: `登录方式 E2E 应用 ${suffix}`,
      description: '',
      logoUrl: '',
      homepageUrl: '',
      sort: 0,
      status: 'enable',
      allowPersonCreateTenant: 'disable',
      allowJoinByInvite: 'disable',
      roleTemplate: [],
    };
    const updResp = await request.put(`${API}/applications/${appID}`, {
      headers: ctx.auth,
      data: { ...base, loginMethods: ['phone_password', 'username_password'] },
    });
    await envelope(updResp, 0);
    const detail2 = await envelope<{ loginMethods: string[] }>(
      await request.get(`${API}/applications/${appID}`, { headers: ctx.auth }),
    );
    expect(detail2.data?.loginMethods, '更新后应按固定顺序回显').toEqual([
      'username_password',
      'phone_password',
    ]);

    // 非法值（含未实现的验证码组合）→ 100767，且不落库
    for (const bad of [['email_otp'], ['phone_otp'], ['username_login'], ['password'], ['nope']]) {
      const badUpdate = await request.put(`${API}/applications/${appID}`, {
        headers: ctx.auth,
        data: { ...base, loginMethods: bad },
      });
      expect(await codeOf(badUpdate), `非法登录方式 ${JSON.stringify(bad)} 更新应被拒 100767`).toBe(100767);
    }
    const afterBad = await envelope<{ loginMethods: string[] }>(
      await request.get(`${API}/applications/${appID}`, { headers: ctx.auth }),
    );
    expect(afterBad.data?.loginMethods, '被拒的非法更新不得改动已存登录方式').toEqual([
      'username_password',
      'phone_password',
    ]);

    // 创建时非法值 → 100767
    const badCreate = await request.post(`${API}/applications`, {
      headers: ctx.auth,
      data: {
        code: `lm_bad_${suffix}`,
        name: '登录方式 非法创建',
        ownerTenantID: ctx.tenantID,
        roleTemplate: [],
        loginMethods: ['email_otp'],
      },
    });
    expect(await codeOf(badCreate), '创建时非法登录方式应被拒 100767').toBe(100767);

    // 省略 loginMethods（null）→ 不修改
    const noChange = await request.put(`${API}/applications/${appID}`, {
      headers: ctx.auth,
      data: { ...base },
    });
    await envelope(noChange, 0);
    const afterNoChange = await envelope<{ loginMethods: string[] }>(
      await request.get(`${API}/applications/${appID}`, { headers: ctx.auth }),
    );
    expect(afterNoChange.data?.loginMethods, '省略 loginMethods 不应修改').toEqual([
      'username_password',
      'phone_password',
    ]);

    // 显式 [] → 全部关闭（不得回落默认全部允许）
    const clearResp = await request.put(`${API}/applications/${appID}`, {
      headers: ctx.auth,
      data: { ...base, loginMethods: [] },
    });
    await envelope(clearResp, 0);
    const afterClear = await envelope<{ loginMethods: string[] }>(
      await request.get(`${API}/applications/${appID}`, { headers: ctx.auth }),
    );
    expect(afterClear.data?.loginMethods, '显式 [] 应回声为 []').toEqual([]);
  });
});

// ---------------------------------------------------------------------------
// 2) 租户级配置（D-only）
// ---------------------------------------------------------------------------

test.describe('登录方式策略 · 租户级配置（仅 D 租户可写）', () => {
  test('shared 租户写 loginMethods 被拒 100213；D 租户可写并回显', async ({ page, request }) => {
    const ctx = await withAdmin(page);
    const stamp = Date.now().toString(36) + randomLetters(4);

    // shared：更新管理员所在（平台）租户的 loginMethods → 100213（在写库前被拒）
    const sharedUpdate = await request.put(`${API}/tenants/${ctx.tenantID}`, {
      headers: ctx.auth,
      data: { name: 'x', loginMethods: ['email_password'] },
    });
    expect(await codeOf(sharedUpdate), 'shared 租户写 loginMethods 应被拒 100213').toBe(100213);

    // shared：创建 shared 租户时带 loginMethods → 100213（拒绝，且不创建租户）
    const sharedCreate = await request.post(`${API}/tenants`, {
      headers: ctx.auth,
      data: {
        type: 'customer',
        name: `登录方式 shared 租户 ${stamp}`,
        admin: { name: 'shared 管理员', primaryEmail: `lm-shared-${stamp}@example.com` },
        loginMethods: ['email_password'],
      },
    });
    expect(await codeOf(sharedCreate), 'shared 租户创建带 loginMethods 应被拒 100213').toBe(100213);

    // D：创建时带 loginMethods → 可写并回显
    const primaryHost = `lm-d-${stamp}.acme.test`;
    const dCreate = await request.post(`${API}/tenants`, {
      headers: ctx.auth,
      data: {
        type: 'customer',
        name: `登录方式 D 租户 ${stamp}`,
        isolationMode: 'dedicated',
        primaryDomain: primaryHost,
        admin: { name: '登录方式 D 管理员', primaryEmail: `lm-d-admin-${stamp}@acme.test` },
        loginMethods: ['username_password'],
      },
    });
    const dCreateBody = await envelope<{ tenantID: string }>(dCreate);
    const tenantID = dCreateBody.data?.tenantID;
    expect(tenantID, '创建 D 租户应返回 tenantID').toBeTruthy();

    const dDetail = await envelope<{
      tenantID: string;
      status: string;
      isolationMode: string;
      loginMethods: string[];
    }>(await request.get(`${API}/tenants/${tenantID}`, { headers: ctx.auth }));
    expect(dDetail.data?.isolationMode).toBe('dedicated');
    expect(dDetail.data?.status, '新建 D 应为 provisioning').toBe('provisioning');
    expect(dDetail.data?.loginMethods, 'D 租户创建时的 loginMethods 应回显').toEqual(['username_password']);

    // D：PUT 改 loginMethods（D 的 PUT 必须回传原 status，否则 dedicated 守卫拒写）
    const dUpdate = await request.put(`${API}/tenants/${tenantID}`, {
      headers: ctx.auth,
      data: {
        name: `登录方式 D 租户 ${stamp}`,
        status: 'provisioning',
        isolationMode: 'dedicated',
        type: 'customer',
        tag: '',
        dbUser: '',
        loginMethods: ['email_password', 'phone_password'],
      },
    });
    await envelope(dUpdate, 0);
    const dDetail2 = await envelope<{ loginMethods: string[] }>(
      await request.get(`${API}/tenants/${tenantID}`, { headers: ctx.auth }),
    );
    expect(dDetail2.data?.loginMethods, 'D 租户 loginMethods 更新后应回显').toEqual([
      'email_password',
      'phone_password',
    ]);

    // D：非法 loginMethods → 100213
    const dBad = await request.put(`${API}/tenants/${tenantID}`, {
      headers: ctx.auth,
      data: { name: `登录方式 D 租户 ${stamp}`, status: 'provisioning', isolationMode: 'dedicated', loginMethods: ['email_otp'] },
    });
    expect(await codeOf(dBad), 'D 租户非法 loginMethods 应被拒 100213').toBe(100213);

    // 清理：offboard（D 唯一停用入口；避免残留 D 租户影响后续用例）
    const off = await request.post(`${API}/tenants/${tenantID}/offboard`, { headers: ctx.auth, data: {} });
    await envelope(off, 0);
  });
});

// ---------------------------------------------------------------------------
// 3) 登录入口门禁 + login-config（真实 /oidc/authorize 链路）
// ---------------------------------------------------------------------------

test.describe('登录方式策略 · 登录入口与 login-config', () => {
  let cb: { server: http.Server; close: () => Promise<void> };

  test.beforeAll(async () => {
    cb = await startCallbackServer();
  });

  test.afterAll(async () => {
    await cb.close();
  });

  test('仅 email_password：login-config 回显交集 → 用户名登录在密码校验前 110019 → 邮箱登录拿 code 换 token', async ({
    browser,
    page,
    request,
  }) => {
    const ctx = await withAdmin(page);
    const { clientCode } = await createAppAndClient(request, ctx, ['email_password']);

    // 新 context（无 SSO cookie）走真实 authorize → login-web
    const bctx = await browser.newContext();
    const lp = await bctx.newPage();
    const { verifier, challenge } = pkce();
    const state = `lm-${b64url(randomBytes(6))}`;
    await lp.goto(authorizeURL({ clientId: clientCode, redirectUri: CALLBACK_URI, challenge, state }));
    await lp.waitForURL((u) => u.toString().includes('localhost:4000/login') && u.searchParams.has('authRequestID'));
    const authRequestID = new URL(lp.url()).searchParams.get('authRequestID') as string;
    expect(authRequestID).toBeTruthy();

    // /oidc/login-config 返回生效交集（只有 email_password）
    const cfgResp = await bctx.request.post(`${ISSUER}/login-config`, { data: { authRequestID } });
    const cfg = await envelope<{ loginMethods: string[] }>(cfgResp);
    expect(cfg.data?.loginMethods, 'login-config 应返回应用级生效登录方式').toEqual(['email_password']);

    // 未开放方式（username）：密码校验前被拒 110019，且不完成授权（无 continueURL）
    const denied = await bctx.request.post(`${ISSUER}/login`, {
      data: { authRequestID, identifier: 'admin', password: 'Admin123' },
    });
    expect(denied.status()).toBe(200);
    const deniedBody = (await denied.json()) as Envelope<{ continueURL?: string }>;
    expect(deniedBody.code, '未开放的 username 登录应返回 110019').toBe(110019);
    expect(deniedBody.data?.continueURL, '被拒的登录不得产生 continueURL').toBeFalsy();

    // 授权票据仍 pending（未完成）：login-config 仍可查询
    const cfgAgain = await envelope<{ loginMethods: string[] }>(
      await bctx.request.post(`${ISSUER}/login-config`, { data: { authRequestID } }),
    );
    expect(cfgAgain.data?.loginMethods).toEqual(['email_password']);

    // 允许方式（email）→ 登录成功拿 continueURL → 回调 code → 换 token
    const okResp = await bctx.request.post(`${ISSUER}/login`, {
      data: { authRequestID, identifier: 'admin@example.com', password: 'Admin123' },
    });
    const okBody = await envelope<{ continueURL?: string }>(okResp);
    expect(okBody.data?.continueURL, '允许的邮箱登录应返回 continueURL').toBeTruthy();

    await lp.goto(okBody.data!.continueURL as string);
    await lp.waitForURL((u) => u.toString().startsWith(CALLBACK_URI) && u.searchParams.has('code'));
    const cbUrl = new URL(lp.url());
    expect(cbUrl.searchParams.get('state')).toBe(state);
    const code = cbUrl.searchParams.get('code') as string;
    expect(code, '回调应带授权码').toBeTruthy();

    const tokenResp = await request.post(`${ISSUER}/oauth/token`, {
      form: {
        grant_type: 'authorization_code',
        code,
        redirect_uri: CALLBACK_URI,
        client_id: clientCode,
        code_verifier: verifier,
      },
    });
    expect(tokenResp.status()).toBe(200);
    const tokens = (await tokenResp.json()) as { access_token?: string };
    expect(tokens.access_token, '允许方式登录应能换到 access_token').toBeTruthy();

    await bctx.close();
  });

  test('登录页动态 label / placeholder：仅 email_password → 「邮箱」/「请输入邮箱」', async ({
    browser,
    page,
    request,
  }) => {
    const ctx = await withAdmin(page);
    const { clientCode } = await createAppAndClient(request, ctx, ['email_password']);

    const bctx = await browser.newContext();
    const lp = await bctx.newPage();
    const { challenge } = pkce();
    await lp.goto(authorizeURL({ clientId: clientCode, redirectUri: CALLBACK_URI, challenge, state: 'lm-label' }));
    await lp.waitForURL((u) => u.toString().includes('localhost:4000/login'));

    // 登录页按 loginMethods 推导 label / placeholder（写死「用户名」的旧行为会给「请输入用户名」）
    await expect(lp.getByPlaceholder('请输入邮箱')).toBeVisible({ timeout: 15000 });
    await expect(lp.getByText('邮箱', { exact: true }).first()).toBeVisible();
    await expect(lp.getByPlaceholder('请输入用户名')).toHaveCount(0);

    await bctx.close();
  });

  test('loginMethods: [] → login-config 回空集，登录页警告 + 禁用登录，登录入口 110019', async ({
    browser,
    page,
    request,
  }) => {
    const ctx = await withAdmin(page);
    const { clientCode } = await createAppAndClient(request, ctx, []);

    const bctx = await browser.newContext();
    const lp = await bctx.newPage();
    const { challenge } = pkce();
    await lp.goto(authorizeURL({ clientId: clientCode, redirectUri: CALLBACK_URI, challenge, state: 'lm-empty' }));
    await lp.waitForURL((u) => u.toString().includes('localhost:4000/login'));
    const authRequestID = new URL(lp.url()).searchParams.get('authRequestID') as string;

    const cfg = await envelope<{ loginMethods: string[] }>(
      await bctx.request.post(`${ISSUER}/login-config`, { data: { authRequestID } }),
    );
    expect(cfg.data?.loginMethods, 'loginMethods: [] 的 login-config 应回空集').toEqual([]);

    // 登录页：警告 + 输入框/按钮禁用
    await expect(lp.getByText('当前未开放任何登录方式，请联系管理员')).toBeVisible({ timeout: 15000 });
    await expect(lp.getByPlaceholder('当前未开放登录方式')).toBeDisabled();
    await expect(lp.getByRole('button', { name: /登\s*录/ })).toBeDisabled();

    // 直接打 /oidc/login 也在密码校验前被拒 110019
    const denied = await bctx.request.post(`${ISSUER}/login`, {
      data: { authRequestID, identifier: 'admin', password: 'Admin123' },
    });
    expect(((await denied.json()) as Envelope<unknown>).code).toBe(110019);

    await bctx.close();
  });

  test('login-config 加载失败 → fail-closed：提示 + 禁用登录', async ({ browser, page, request }) => {
    const ctx = await withAdmin(page);
    const { clientCode } = await createAppAndClient(request, ctx, ['username_password']);

    const bctx = await browser.newContext();
    const lp = await bctx.newPage();
    // 拦截 login-config，回一个业务失败信封（模拟配置加载失败）
    await lp.route('**/oidc/login-config', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ code: 100799, msg: '模拟 login-config 失败', data: {} }),
      }),
    );
    const { challenge } = pkce();
    await lp.goto(authorizeURL({ clientId: clientCode, redirectUri: CALLBACK_URI, challenge, state: 'lm-fail' }));
    await lp.waitForURL((u) => u.toString().includes('localhost:4000/login'));

    await expect(lp.getByText('加载登录配置失败，请刷新页面重试')).toBeVisible({ timeout: 15000 });
    await expect(lp.getByPlaceholder('请输入用户名')).toBeDisabled();
    await expect(lp.getByRole('button', { name: /登\s*录/ })).toBeDisabled();

    await bctx.close();
  });
});
