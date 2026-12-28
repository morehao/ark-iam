import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { CONFIG } from '../config';
import { adminDirectLogin } from '../helpers/oidc-helpers';

/**
 * D 租户自定义域名 — 真实浏览器单 Host 冒烟（P0 / AC-1、L-3、L-5 的浏览器级证据）。
 *
 * 定位：不引入自定义域 DNS/证书，只复用既有 e2e 栈（gateway :8100 + login-web :4000 +
 * platform-admin-web :4001），用**真实浏览器登录拿 token → 同一 token 调真实后端域名 REST**
 * 的方式跑通 D 租户域名前置链路：新建 D（provisioning + primary draft）→ verify（→ verified）。
 *
 * ⚠️ 为什么不再走 tls_ready → activate → offboard：
 *   #146 给 verified → tls_ready 加了 B6「就绪实测回执」门禁：TLSReady 必须消费
 *   domainauto.Prober 产出的回执，而 Prober 的实现在边缘/部署侧（本仓没有实现：
 *   svcdomain.SetReadinessProber 无调用点、apps/domainctl 的 Runner.Prober 为 nil）。
 *   无探针时该端点**按设计 fail-closed 返回 101210**。
 *   所以这里断言的是门禁的 fail-closed 行为；tls_ready 之后（tenant active + issuer 派生）
 *   需要部署侧探针才能走，本 e2e 不覆盖（状态机本身由单测覆盖）。
 *
 * 为何用「浏览器拿 token 再调接口」而非点页面：管理页路由由后端菜单树派生，e2e 复用「已初始化」
 * 库，不含版本升级新增的内置菜单行（见 tenant-menu.spec.ts 的同类说明），/domains 页面路由在旧库上
 * 可能未注册；而浏览器登录走的是与生产完全一致的 OIDC 授权码流（真 cookie / 真 session），
 * 后端域名接口是这条链路的下游，二者合起来即「浏览器 + 真后端」的端到端证据，且不被旧库菜单缺失影响。
 */

// 从浏览器 sessionStorage 取 oidc 用户 access_token（oidc-client-ts 默认 key: oidc.user:<authority>:<client_id>）。
async function extractAccessToken(page: Page): Promise<string> {
  return page.evaluate(() => {
    for (let i = 0; i < sessionStorage.length; i++) {
      const k = sessionStorage.key(i);
      if (k && k.startsWith('oidc.user:')) {
        try {
          const v = JSON.parse(sessionStorage.getItem(k) || '{}');
          if (v.access_token) return v.access_token as string;
        } catch {
          /* ignore */
        }
      }
    }
    return '';
  });
}

function apiBase(): string {
  return `${CONFIG.installBaseURL}/v1`;
}

async function api(
  request: APIRequestContext,
  token: string,
  method: 'get' | 'post' | 'put' | 'delete',
  path: string,
  data?: object
) {
  return request[method](`${apiBase()}${path}`, {
    headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    data,
  });
}

// unwrap 兼容 gincontext 两种包裹（业务错误用 HTTP200 + body.code）。
async function bodyOf(resp: { json: () => Promise<any> }) {
  return resp.json();
}

test.describe('D 租户自定义域名（浏览器单 Host 冒烟）', () => {
  test('新建 D → verify → tls_ready 门禁 fail-closed（无就绪探针 101210）→ offboard 清理', async ({ page, request }) => {
    test.setTimeout(120000);

    // 真实浏览器登录平台管理台（:4001），拿真实 access token。
    await adminDirectLogin(page);
    const token = await extractAccessToken(page);
    expect(token, '应从 sessionStorage 取到平台管理员 access_token').toBeTruthy();

    // 唯一 host 避免与历史 e2e 运行残留冲突（e2e 库复用、不重置）。
    const stamp = Date.now();
    const primaryHost = `login-e2e-${stamp}.acme.test`;

    // 1) 新建 D 租户：provisioning + primary(draft) 同事务创建。
    const createResp = await api(request, token, 'post', '/platform/tenants', {
      type: 'customer',
      name: `E2E D 租户 ${stamp}`,
      isolationMode: 'dedicated',
      primaryDomain: primaryHost,
      admin: { name: 'D 管理员', primaryEmail: `d-admin-${stamp}@acme.test` },
    });
    const createBody = await bodyOf(createResp);
    expect(createResp.ok(), `新建 D 租户应 HTTP200，实际 ${createResp.status()}: ${JSON.stringify(createBody)}`).toBeTruthy();
    expect(createBody?.code ?? 0, `新建 D 租户业务码应为 0：${JSON.stringify(createBody)}`).toBe(0);
    const tenantID: string = createBody?.data?.tenantID ?? createBody?.tenantID;
    expect(tenantID, '新建 D 应返回 tenantID').toBeTruthy();

    // 2) 查该租户 primary 域名行（draft），拿到 domainID。
    const listResp = await api(request, token, 'get', `/platform/domains?tenantId=${tenantID}`);
    const listBody = await bodyOf(listResp);
    const items: Array<{ id: string; domain: string; domainRole: string; status: string }> =
      listBody?.data?.list ?? listBody?.list ?? [];
    const primary = items.find((d) => d.domain === primaryHost && d.domainRole === 'primary');
    expect(primary, `应在域名列表中找到 primary(${primaryHost})，实际 ${JSON.stringify(items)}`).toBeTruthy();
    expect(primary!.status, '新建 D 的 primary 初始应为 draft').toBe('draft');
    const domainID = primary!.id;

    // 3) verify：draft → verified。
    const verifyResp = await api(request, token, 'post', `/platform/domains/${domainID}/verify`, {});
    const verifyBody = await bodyOf(verifyResp);
    expect(verifyBody?.code ?? 0, `verify 应成功：${JSON.stringify(verifyBody)}`).toBe(0);
    const afterVerify = await bodyOf(await api(request, token, 'get', `/platform/domains/${domainID}`));
    expect((afterVerify?.data ?? afterVerify)?.status, 'verify 后域名应为 verified').toBe('verified');

    // 4) tls_ready：B6 门禁要求「就绪实测回执」（domainauto.Prober 由部署侧实现，本仓无）
    //    → 无探针时按设计 fail-closed 返回 101210（不是「调用失败」，是门禁的预期行为）。
    const tlsResp = await api(request, token, 'post', `/platform/domains/${domainID}/tls-ready`, {});
    const tlsBody = await bodyOf(tlsResp);
    expect(
      tlsBody?.code ?? 0,
      `无就绪探针时 tls-ready 应 fail-closed 101210（B6 门禁）：${JSON.stringify(tlsBody)}`
    ).toBe(101210);

    // 5) 清理：offboard（provisioning 允许）→ tenant suspended，已验证域名被 released。
    const offResp = await api(request, token, 'post', `/platform/tenants/${tenantID}/offboard`, {});
    const offBody = await bodyOf(offResp);
    expect(offBody?.code ?? 0, `offboard 应成功：${JSON.stringify(offBody)}`).toBe(0);
    const afterOff = await bodyOf(await api(request, token, 'get', `/platform/tenants/${tenantID}`));
    const tnOff = afterOff?.data ?? afterOff;
    expect(tnOff?.status, 'offboard 后 D 租户应为 suspended').toBe('suspended');
  });
});
