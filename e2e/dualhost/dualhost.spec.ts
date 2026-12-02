import { test, expect, type Page } from '@playwright/test';

/**
 * 真·双 Host 浏览器级验证（隔离 Docker 栈，独立 config，不依赖主 e2e 全套）。
 *
 * 前置：外部已起的隔离 gateway（enableHostBinding=true）监听 PORT，且已 seed
 *   - platform binding: host=platform.test  kind=platform
 *   - tenant   binding: host=login.acme.test kind=tenant
 * 浏览器通过 Chromium --host-resolver-rules 把两个域名映射到 127.0.0.1（不碰宿主 /etc/hosts、不需要 sudo/证书）。
 *
 * 关键：本套所有断言都用 **真实浏览器导航 page.goto**（而非 page.request），因为
 * --host-resolver-rules 只作用于 Chromium 网络栈，APIRequestContext 走 Node DNS 不认该规则。
 *
 * 环境变量：DUALHOST_PORT 默认 8200。
 */

const PORT = process.env.DUALHOST_PORT || '8200';
const PLATFORM_HOST = `platform.test:${PORT}`;
const D_HOST = `login.acme.test:${PORT}`;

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

// gotoJSON 用真实浏览器导航到 JSON 端点并解析；返回 {status, body}。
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

test.describe('真·双 Host（自定义域浏览器级）', () => {
  test('两自定义域浏览器侧解析出各自 issuer/clientId，且 D Host 拒绝平台路径', async ({ page }) => {
    // 1) 平台域 /config.json（真实浏览器导航，域名经 resolver 规则解析到 loopback）
    const p = await gotoJSON(page, `http://${PLATFORM_HOST}/config.json`);
    expect(p.status, `platform.test /config.json 应 200，实际 ${p.status}`).toBe(200);
    expect(p.body?.clientId, '平台域应返回 platform_admin_web').toBe('platform_admin_web');
    expect(String(p.body?.issuer), '平台域 issuer 应含 platform.test').toContain('platform.test');

    // 2) D 域 /config.json（同浏览器、跨自定义域）
    const d = await gotoJSON(page, `http://${D_HOST}/config.json`);
    expect(d.status, `login.acme.test /config.json 应 200，实际 ${d.status}`).toBe(200);
    expect(d.body?.clientId, 'D 域应返回 tenant_console').toBe('tenant_console');
    expect(String(d.body?.issuer), 'D 域 issuer 应含 login.acme.test').toContain('login.acme.test');

    // 一主机一 issuer：两者必须不同。
    expect(d.body?.issuer).not.toBe(p.body?.issuer);

    // 3) D Host 访问平台专属路径 → 404（浏览器侧同样拒绝）。
    const dPlatform = await page.goto(`http://${D_HOST}/v1/platform/tenants`, { waitUntil: 'domcontentloaded' });
    expect(dPlatform?.status(), 'D Host 访问 /v1/platform/* 应 404').toBe(404);

    // 4) 未知 Host → 404（用未 seed binding 的 *.test 域，确保能被 resolver 解析到 loopback）。
    const unknown = await page.goto(`http://unknown-host.test:${PORT}/config.json`, { waitUntil: 'domcontentloaded' });
    expect(unknown?.status(), '未知 Host 应 404').toBe(404);

    // 5) OIDC discovery 按 Host 分发各自的 issuer。
    const dp = await gotoJSON(page, `http://${PLATFORM_HOST}/oidc/.well-known/openid-configuration`);
    const dd = await gotoJSON(page, `http://${D_HOST}/oidc/.well-known/openid-configuration`);
    expect(String(dp.body?.issuer)).toContain('platform.test');
    expect(String(dd.body?.issuer)).toContain('login.acme.test');
    expect(dd.body?.issuer).not.toBe(dp.body?.issuer);
  });

  test('跨自定义域 cookie 隔离：D 域设置的 cookie 不出现在平台域', async ({ context, page }) => {
    // 同一 browser context 下、不同 Host 的 cookie 按域隔离（浏览器真实行为）。
    await page.goto(`http://${D_HOST}/config.json`, { waitUntil: 'domcontentloaded' });
    await context.addCookies([{ name: 'd_marker', value: '1', domain: 'login.acme.test', path: '/' }]);

    // D 域 cookie 存在。
    const dCookies = await context.cookies(`http://${D_HOST}/`);
    expect(dCookies.some((c) => c.name === 'd_marker'), 'D 域应能看到自己的 cookie').toBeTruthy();

    // 平台域看不到 D 域 cookie（域隔离）。
    await page.goto(`http://${PLATFORM_HOST}/config.json`, { waitUntil: 'domcontentloaded' });
    const pCookies = await context.cookies(`http://${PLATFORM_HOST}/`);
    expect(pCookies.some((c) => c.name === 'd_marker'), '平台域不得看到 D 域 cookie').toBeFalsy();
  });
});
