import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { CONFIG } from '../config';
import { adminDirectLogin } from '../helpers/oidc-helpers';

/**
 * D 租户自定义域名 — 真实浏览器单 Host 冒烟（P0 / AC-1、L-3、L-5 的浏览器级证据）。
 *
 * 定位：不引入自定义域 DNS/证书，只复用既有 e2e 栈（gateway :8100 + login-web :4000 +
 * platform-admin-web :4001），用**真实浏览器登录拿 token → 同一 token 调真实后端域名 REST**
 * 的方式跑通 D 租户域名主链路：新建 D（provisioning + primary draft）→ verify → tls_ready →
 * activate（tenant active + issuer 派生）→ offboard（tenant suspended + primary disabled）。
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
  test('新建 D → verify → tls_ready → activate → offboard 主链路', async ({ page, request }) => {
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

    // 4) tls-ready：verified → tls_ready。
    const tlsResp = await api(request, token, 'post', `/platform/domains/${domainID}/tls-ready`, {});
    const tlsBody = await bodyOf(tlsResp);
    expect(tlsBody?.code ?? 0, `tls-ready 应成功：${JSON.stringify(tlsBody)}`).toBe(0);

    // 5) activate：tls_ready → active，D 租户上线（tenant active + issuer 派生自 host）。
    const actResp = await api(request, token, 'post', `/platform/domains/${domainID}/activate`, {});
    const actBody = await bodyOf(actResp);
    expect(actBody?.code ?? 0, `activate 应成功：${JSON.stringify(actBody)}`).toBe(0);

    // 断言域名已 active + 租户 active + issuer 派生自该 host。
    const detailResp = await api(request, token, 'get', `/platform/tenants/${tenantID}`);
    const detailBody = await bodyOf(detailResp);
    const tn = detailBody?.data ?? detailBody;
    expect(tn?.status, 'D 租户 activate 后应为 active').toBe('active');
    expect(tn?.issuer, 'D 租户 issuer 应派生自 primary host').toBe(`https://${primaryHost}/oidc`);

    // 6) offboard：active → suspended，primary disabled（D 唯一停用入口）。
    const offResp = await api(request, token, 'post', `/platform/tenants/${tenantID}/offboard`, {});
    const offBody = await bodyOf(offResp);
    expect(offBody?.code ?? 0, `offboard 应成功：${JSON.stringify(offBody)}`).toBe(0);

    const afterOff = await bodyOf(await api(request, token, 'get', `/platform/tenants/${tenantID}`));
    const tnOff = afterOff?.data ?? afterOff;
    expect(tnOff?.status, 'offboard 后 D 租户应为 suspended').toBe('suspended');
    expect(tnOff?.issuer ?? '', 'offboard 后 issuer 应清空').toBe('');

    // primary 应 disabled。
    const domAfter = await bodyOf(await api(request, token, 'get', `/platform/domains/${domainID}`));
    const d2 = domAfter?.data ?? domAfter;
    expect(d2?.status, 'offboard 后 primary 应为 disabled').toBe('disabled');
  });
});
