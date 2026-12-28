import { test, expect, type Page } from '@playwright/test';

/**
 * 真·双 Host 浏览器级验证（隔离 Docker 栈，独立 config，不依赖主 e2e 全套）。**v3 拓扑**：
 *   - 公共 gateway（无 pin）承载 platform/central Host；
 *   - D 专用实例（DedicatedD=true, pinnedTenant=TID）承载该租户自定义登录域；
 *   - 公共 gateway 收到 D Host → 404（v3 反转「公共接 D」这条）。
 *
 * 前置：外部已起两个隔离 gateway 实例：
 *   - 公共实例监听 PUBLIC_PORT（config：dedicatedD=false）；
 *   - D 专用实例监听 D_PORT（config：dedicatedD=true, pinnedTenant=<D 租户 id>）；
 * 且已 seed：
 *   - platform binding: host=platform.test  kind=platform
 *   - tenant   binding: host=login.acme.test kind=tenant（属 D 租户）
 * 浏览器通过 Chromium --host-resolver-rules 把 *.test 映射到 127.0.0.1（不碰 /etc/hosts、不需证书）。
 *
 * 环境变量：PUBLIC_PORT 默认 8200，D_PORT 默认 8201。
 */

const PUBLIC_PORT = process.env.PUBLIC_PORT || '8200';
const D_PORT = process.env.D_PORT || '8201';
const PLATFORM_HOST = `platform.test:${PUBLIC_PORT}`;
const D_HOST = `login.acme.test:${D_PORT}`;

// 浏览器把 *.test 全部映射到 loopback —— 纯浏览器进程级，不动系统 hosts。
// --proxy-server=direct:// + --proxy-bypass-list=*：本机有 http_proxy，强制浏览器直连，
// 否则 *.test 会走系统代理并返回 502。
test.use({
  launchOptions: {
    args: [
      '--host-resolver-rules=MAP *.test 127.0.0.1',
      '--proxy-server=direct://',
      '--proxy-bypass-list=*',
    ],
  },
});

async function gotoJSON(page: Page, url: string): Promise<{ status: number; body: any }> {
  const resp = await page.goto(url, { waitUntil: 'domcontentloaded' });
  const status = resp?.status() ?? 0;
  let body: any = null;
  try {
    body = await resp?.json();
  } catch {
    /* 非 JSON */
  }
  return { status, body };
}

/**
 * 导航并返回 HTTP 状态码。
 *
 * 不能用 `const r = await page.goto(url); r.status()`：新版 Playwright/Chromium 对
 * 「HTTP 4xx + 空 body」的响应会以 net::ERR_HTTP_RESPONSE_CODE_FAILURE 抛错（hostresolve 的
 * 404 正是空 body）。改为从响应事件拿状态码，goto 的异常吞掉（页面会停 chrome-error，无妨）。
 */
async function gotoStatus(page: Page, url: string): Promise<number> {
  const [resp] = await Promise.all([
    page.waitForResponse((r) => r.url() === url),
    page.goto(url, { waitUntil: 'domcontentloaded' }).catch(() => null),
  ]);
  // goto 抛错后页面停在 chrome-error://chromewebdata/：等它落定，否则下一次 goto 会被它打断
  // （"Navigation ... is interrupted by another navigation to chrome-error://chromewebdata/"）。
  await page.waitForTimeout(200);
  await page.goto('about:blank', { waitUntil: 'domcontentloaded' }).catch(() => {});
  return resp.status();
}

test.describe('真·双 Host（自定义域浏览器级，v3 拓扑）', () => {
  test('平台域走公共实例、D 域走专用实例，各自 issuer/clientId；公共拒 D；D 拒平台路径', async ({ page }) => {
    // 1) 平台域 /config.json（公共实例，真实浏览器导航）
    const p = await gotoJSON(page, `http://${PLATFORM_HOST}/config.json`);
    expect(p.status, `platform.test /config.json 应 200，实际 ${p.status}`).toBe(200);
    expect(p.body?.clientId, '平台域应返回 platform_admin_web').toBe('platform_admin_web');
    expect(String(p.body?.issuer), '平台域 issuer 应含 platform.test').toContain('platform.test');

    // 2) D 域 /config.json（D 专用实例，跨自定义域）
    const d = await gotoJSON(page, `http://${D_HOST}/config.json`);
    expect(d.status, `login.acme.test /config.json 应 200，实际 ${d.status}`).toBe(200);
    expect(d.body?.clientId, 'D 域应返回 tenant_console').toBe('tenant_console');
    expect(String(d.body?.issuer), 'D 域 issuer 应含 login.acme.test').toContain('login.acme.test');
    expect(d.body?.issuer).not.toBe(p.body?.issuer);

    // 3) 公共实例收到 D Host → 404（v3：公共不接 D）。D 域指向公共端口。
    expect(await gotoStatus(page, `http://login.acme.test:${PUBLIC_PORT}/config.json`), '公共实例收到 D Host 应 404').toBe(404);

    // 4) D 专用实例收到平台专属路径 → 404。
    expect(await gotoStatus(page, `http://${D_HOST}/v1/platform/tenants`), 'D Host 访问 /v1/platform/* 应 404').toBe(404);

    // 5) 未知 Host → 404。
    expect(await gotoStatus(page, `http://unknown-host.test:${PUBLIC_PORT}/config.json`), '未知 Host 应 404').toBe(404);

    // 6) OIDC discovery 按 Host 分发各自 issuer。
    const dp = await gotoJSON(page, `http://${PLATFORM_HOST}/oidc/.well-known/openid-configuration`);
    const dd = await gotoJSON(page, `http://${D_HOST}/oidc/.well-known/openid-configuration`);
    expect(String(dp.body?.issuer)).toContain('platform.test');
    expect(String(dd.body?.issuer)).toContain('login.acme.test');
    expect(dd.body?.issuer).not.toBe(dp.body?.issuer);
  });

  test('跨自定义域 cookie 隔离：D 域设置的 cookie 不出现在平台域', async ({ context, page }) => {
    await page.goto(`http://${D_HOST}/config.json`, { waitUntil: 'domcontentloaded' });
    await context.addCookies([{ name: 'd_marker', value: '1', domain: 'login.acme.test', path: '/' }]);

    const dCookies = await context.cookies(`http://${D_HOST}/`);
    expect(dCookies.some((c) => c.name === 'd_marker'), 'D 域应能看到自己的 cookie').toBeTruthy();

    await page.goto(`http://${PLATFORM_HOST}/config.json`, { waitUntil: 'domcontentloaded' });
    const pCookies = await context.cookies(`http://${PLATFORM_HOST}/`);
    expect(pCookies.some((c) => c.name === 'd_marker'), '平台域不得看到 D 域 cookie').toBeFalsy();
  });
});
