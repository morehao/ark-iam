import { test, expect, type Page } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';

/**
 * D Host 登录方式边界（dualhost 隔离栈）—— 需 `bash e2e/dualhost/run.sh` 起的两实例拓扑：
 *   - 公共 gateway（dedicatedD=false，PUBLIC_PORT）承载 platform.test（平台 issuer）；
 *   - D 专用实例（dedicatedD=true, pinnedTenant）承载 login.acme.test（D 租户 issuer）。
 * run.sh 的 seed 已备好：
 *   - D 租户级登录方式 = ['email_password']（username/phone 关）；
 *   - tenant_admin 应用级登录方式 = username + email（phone 关）；
 *   - D 控制台 client tenant_console（issuer=D）存在，可走 /oidc/authorize。
 *
 * 覆盖：D Host 的 /oidc/login-config 生效（应用级 ∩ D 租户级）；未开放方式（被 D 租户级关掉的
 * username）在密码校验前 110019；跨 issuer 提交平台票据 → OIDCSessionNotFound(100799)。
 */

const PUBLIC_PORT = process.env.PUBLIC_PORT || '8200';
const D_PORT = process.env.D_PORT || '8201';
const PLATFORM_HOST = `platform.test:${PUBLIC_PORT}`;
const D_HOST = `login.acme.test:${D_PORT}`;
const D_REDIRECT = `http://${D_HOST}/auth/callback`;
const D_CLIENT = 'tenant_console';

test.use({
  launchOptions: {
    args: [
      '--host-resolver-rules=MAP *.test 127.0.0.1',
      '--proxy-server=direct://',
      '--proxy-bypass-list=*',
    ],
  },
});

const b64url = (b: Buffer) => b.toString('base64url');
function pkce(): { verifier: string; challenge: string } {
  const verifier = b64url(randomBytes(32));
  const challenge = b64url(createHash('sha256').update(verifier).digest());
  return { verifier, challenge };
}

/** 在「当前页面同源」里 POST JSON（page 已导航到该 host 后）。 */
async function postSameOrigin(page: Page, path: string, body: unknown): Promise<{ code: number; msg: string; data?: any }> {
  return page.evaluate(
    async ({ path, body }) => {
      const r = await fetch(path, {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      return (await r.json()) as { code: number; msg: string; data?: any };
    },
    { path, body },
  );
}

/** 走一次 authorize（无 SSO 会话），返回登录页 URL 上的 authRequestID。 */
async function authorizeForAuthRequestID(page: Page, opts: {
  authorizerOrigin: string;
  clientId: string;
  redirectUri: string;
  state: string;
}): Promise<string> {
  const { challenge } = pkce();
  const u = new URL(`${opts.authorizerOrigin}/oidc/authorize`);
  u.search = new URLSearchParams({
    client_id: opts.clientId,
    redirect_uri: opts.redirectUri,
    response_type: 'code',
    scope: 'openid profile',
    state: opts.state,
    code_challenge: challenge,
    code_challenge_method: 'S256',
  }).toString();
  // 从本次 authorize 的 3xx Location 抓 authRequestID（authorize → sso-login ?authRequestID=…）。
  // 不能只读 page.url()：goto 若在 302 链末端连接被拒，page.url() 可能还是上一次的 URL（带旧 id）。
  let captured = '';
  const onResp = (resp: import('@playwright/test').Response) => {
    const st = resp.status();
    if (st >= 300 && st < 400) {
      const loc = resp.headers()['location'] || '';
      const m = loc.match(/[?&]authRequestID=([^&#]+)/);
      if (m) captured = decodeURIComponent(m[1]);
    }
  };
  page.on('response', onResp);
  await page.goto(u.toString(), { waitUntil: 'domcontentloaded' }).catch(() => {
    // 302 落到登录页 URL 后可能连接被拒（dualhost 没起 login-web，或 D 域的 /login 404）。
  });
  page.off('response', onResp);

  let id = captured;
  if (!id) {
    // 兜底：从当前 URL 找（仅当本次 goto 前已重置到无 authRequestID 的页面才可靠）。
    id = new URL(page.url()).searchParams.get('authRequestID') || '';
  }
  expect(id, 'authorize 应 302 到带 authRequestID 的登录页 URL').toBeTruthy();
  return id;
}

test.describe('D Host 登录方式边界（dualhost 拓扑）', () => {
  test('D Host login-config = 应用级 ∩ D 租户级；未开放方式 110019；跨 issuer 票据 100799', async ({ page }) => {
    // ---- 1) D Host：authorize(tenant_console) → 拿 authRequestID ----
    const dAuthRequestID = await authorizeForAuthRequestID(page, {
      authorizerOrigin: `http://${D_HOST}`,
      clientId: D_CLIENT,
      redirectUri: D_REDIRECT,
      state: `dh-${b64url(randomBytes(6))}`,
    });
    // 页面还在 D Host origin（登录页 URL 404，但同源可用）

    // D Host login-config：应用级(username,email) ∩ D 租户级(email) = ['email_password']
    const cfg = await postSameOrigin(page, '/oidc/login-config', { authRequestID: dAuthRequestID });
    expect(cfg.code, `D Host login-config 应成功，msg=${cfg.msg}`).toBe(0);
    expect(cfg.data?.loginMethods, 'D Host 生效登录方式应为两层交集').toEqual(['email_password']);

    // D 租户级把 username_password 关了 → 密码校验前 110019
    const denied = await postSameOrigin(page, '/oidc/login', {
      authRequestID: dAuthRequestID,
      identifier: 'admin',
      password: 'Admin123',
    });
    expect(denied.code, '未开放的 username 登录应返回 110019').toBe(110019);

    // 允许的 email_password 过门禁（不再 110019；后续凭据错误与否与本断言无关）
    const allowed = await postSameOrigin(page, '/oidc/login', {
      authRequestID: dAuthRequestID,
      identifier: 'nobody@example.com',
      password: 'x',
    });
    expect(allowed.code, '允许的 email 方式应过登录方式门禁').not.toBe(110019);

    // ---- 2) 跨 issuer：平台 issuer 的 authRequestID 提交到 D Host → OIDCSessionNotFound ----
    const platformAuthRequestID = await authorizeForAuthRequestID(page, {
      authorizerOrigin: `http://${PLATFORM_HOST}`,
      clientId: 'platform_admin_web',
      redirectUri: 'http://localhost:4101/auth/callback',
      state: `ph-${b64url(randomBytes(6))}`,
    });
    // 回到 D Host origin（同源 fetch）；上一步的 page 停在 chrome-error 页，另开一页更稳。
    const dp = await page.context().newPage();
    await dp.goto(`http://${D_HOST}/config.json`, { waitUntil: 'domcontentloaded' });

    const crossLogin = await postSameOrigin(dp, '/oidc/login', {
      authRequestID: platformAuthRequestID,
      identifier: 'admin',
      password: 'Admin123',
    });
    expect(crossLogin.code, '跨 issuer 提交票据应返回 OIDCSessionNotFound(100799)').toBe(100799);

    const crossCfg = await postSameOrigin(dp, '/oidc/login-config', { authRequestID: platformAuthRequestID });
    expect(crossCfg.code, '跨 issuer 的 login-config 也应被拒 100799').toBe(100799);
    await dp.close();
  });
});
