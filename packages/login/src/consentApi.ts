/**
 * 资源委托授权同意页 API —— **T5 草案（mock 实现，未接真实 HTTP）**。
 *
 * 真实交互（V2 §登录与同意）：
 * - 用户在 `/oauth/resource/consent` 的 GET 页面看到服务端授权事务快照；
 * - 同意/拒绝通过**同一路径** POST，`consentToken` 一次性消费并绑定会话/授权请求/scope/过期；
 * - 页面只能提交决定，不能扩大 scope；入口不写入 OIDC/OAuth 发现元数据，独立路由 + 严格 CORS。
 *
 * T15 接线时：把本文件两个函数的函数体替换为与后端 B lane 冻结的 GET/POST 实现
 * （同源 `credentials: 'same-origin'`，CSRF / Origin 校验由服务端与同源 cookie 承担；
 * 不在页面拼任何 scope / client / tenant 参数）。当前用 `?demo=first|expand|error|submit-error`
 * 切换 mock 形态以便演示（仅 T5）。
 */
import { RESOURCE_CONSENT_PATH } from './config'
import { MOCK_CONSENT_EXPAND, MOCK_CONSENT_FIRST } from './consentMock'
import type {
  ResourceConsentContext,
  ResourceConsentSubmitReq,
  ResourceConsentSubmitResp,
} from './types'

/** 同意入口（GET 页面 + POST 决定同路径；唯一路径事实源）。 */
export const RESOURCE_CONSENT_ENDPOINT = RESOURCE_CONSENT_PATH

function readDemoParam(): string {
  if (typeof window === 'undefined') return ''
  return new URLSearchParams(window.location.search).get('demo') ?? ''
}

/**
 * 加载当前授权事务的只读上下文。
 * T15 → `GET appPath(RESOURCE_CONSENT_ENDPOINT)`（真实响应形态待与 B lane 冻结：
 * 服务端返回 SPA shell，上下文可由内联 `__CONSENT_CONTEXT__` 或同源 JSON GET 提供）。
 */
export async function getResourceConsentContext(): Promise<ResourceConsentContext> {
  const demo = readDemoParam()
  if (demo === 'error') {
    throw new Error('授权请求已失效或已被处理，请返回客户端重新发起授权。')
  }
  if (demo === 'expand') return { ...MOCK_CONSENT_EXPAND, scopes: MOCK_CONSENT_EXPAND.scopes.map((s) => ({ ...s })) }
  return { ...MOCK_CONSENT_FIRST, scopes: MOCK_CONSENT_FIRST.scopes.map((s) => ({ ...s })) }
}

/**
 * 提交同意 / 拒绝决定（同路径 POST，`consentToken` 一次性）。
 * T15 → `POST appPath(RESOURCE_CONSENT_ENDPOINT)`，body = `{ consentToken, decision }`（同源、CSRF/Origin 由服务端校验）；
 * 服务端返回 `{ continueURL }` 后整页跳转（成功带 code+iss，拒绝带 OAuth error）。
 */
export async function submitResourceConsent(req: ResourceConsentSubmitReq): Promise<ResourceConsentSubmitResp> {
  if (req.decision !== 'approve' && req.decision !== 'deny') {
    throw new Error('无效的授权决定')
  }
  if (readDemoParam() === 'submit-error') {
    throw new Error('提交失败，请重试。')
  }
  // mock：不跳转，留给页面展示「已同意 / 已拒绝」结果态；真实接口返回 continueURL。
  return { continueURL: '' }
}
