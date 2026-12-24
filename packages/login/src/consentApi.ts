/**
 * 资源委托授权同意页 API（T7 冻结契约，真实同源 fetch）。
 *
 * - 页面 URL：`RESOURCE_CONSENT_PAGE_PATH`（`/login/consent`，login-web SPA）；
 * - GET `RESOURCE_CONSENT_PATH?consent_token=<token>` → 原生 JSON `ResourceConsentContext`
 *   （**不是**业务 `{code,msg,data}` 信封；失败为 HTTP 4xx/5xx + `{error, error_description}`）；
 * - POST `RESOURCE_CONSENT_PATH`，JSON body **只有** `{consentToken, decision}` → `{continueURL}`；
 *   页面不传 scope / client / tenant（服务端只信授权事务，且会忽略额外字段）；
 * - 全程 `credentials: 'same-origin'`：登录会话 cookie + 同源 Origin 由浏览器自动携带；
 * - 403（consentToken 失效/已用/不属于当前会话、未登录、授权条件已变化）映射为友好提示，
 *   由 ConsentPage 的错误态/提交错误态展示。
 */
import { appPath, RESOURCE_CONSENT_PATH, RESOURCE_CONSENT_TOKEN_QUERY } from './config'
import type {
  ResourceConsentContext,
  ResourceConsentSubmitReq,
  ResourceConsentSubmitResp,
} from './types'

/** 同意入口 API（GET context / POST decision 同路径；唯一路径事实源为 config 的 RESOURCE_CONSENT_PATH）。 */
export const RESOURCE_CONSENT_ENDPOINT = RESOURCE_CONSENT_PATH

interface ConsentErrorBody {
  error?: unknown
  error_description?: unknown
}

/** 带 HTTP 状态与 OAuth error code 的同意接口错误（message 是可直接展示的中文文案）。 */
export class ConsentApiError extends Error {
  readonly status: number
  readonly code: string

  constructor(message: string, status: number, code = '') {
    super(message)
    this.name = 'ConsentApiError'
    this.status = status
    this.code = code
  }
}

/** 读取页面 query 的 `consent_token`（T7 冻结参数名；兼容历史 `consentToken` 仅作兜底）。 */
export function readConsentToken(search?: string): string {
  if (typeof window === 'undefined' && search === undefined) return ''
  const raw = search ?? window.location.search
  const params = new URLSearchParams(raw)
  return (params.get(RESOURCE_CONSENT_TOKEN_QUERY) ?? params.get('consentToken') ?? '').trim()
}

/** 把 HTTP 错误映射为可展示的中文（403 失效/未登录/条件变化分别给出重试指引）。 */
function friendlyConsentError(status: number, code: string, description: string): string {
  // 资源 profile 未启用时后端 GET 返回 404 `invalid_request`（descriptions = profile is disabled）；
  // 先按状态码归一到明确文案，避免被下方 invalid_request 通用分支吞掉。
  if (status === 404) return '资源授权功能未开启或当前环境不可用。'
  switch (code) {
    case 'invalid_consent_token':
      return '本次授权请求已失效或已被处理，请返回客户端重新发起授权。'
    case 'login_required':
      return '登录状态已失效，请重新登录后再试；也可以返回客户端重新发起授权。'
    case 'access_denied':
      return '当前授权条件已发生变化，无法继续本次授权，请返回客户端重新发起。'
    case 'invalid_request':
      if (/consent_token/i.test(description) || /cross-site|origin/i.test(description) || /empty|invalid/i.test(description)) {
        return '授权请求参数无效或来源不受信任，请返回客户端重新发起授权。'
      }
      return description ? `授权请求无效：${description}` : '授权请求参数无效，请返回客户端重新发起授权。'
    case 'invalid_scope':
      return '所请求的权限已不再可用，请返回客户端重新发起授权。'
    case 'server_error':
      return '授权服务暂时不可用，请稍后重试。'
    default:
      break
  }
  if (status === 403) return '没有权限继续本次授权，请返回客户端重新发起授权或重新登录。'
  if (status >= 500) return '授权服务暂时不可用，请稍后重试。'
  if (description) return description
  return `授权服务返回错误（HTTP ${status}），请稍后重试。`
}

async function readErrorBody(res: Response): Promise<ConsentErrorBody> {
  try {
    const body = (await res.json()) as ConsentErrorBody | null
    return body ?? {}
  } catch {
    return {}
  }
}

async function toConsentError(res: Response, prefix = ''): Promise<ConsentApiError> {
  const body = await readErrorBody(res)
  const code = typeof body.error === 'string' ? body.error : ''
  const description = typeof body.error_description === 'string' ? body.error_description : ''
  const message = friendlyConsentError(res.status, code, description)
  return new ConsentApiError(prefix ? `${prefix}${message}` : message, res.status, code)
}

/**
 * GET 当前授权事务上下文（不消费 consentToken；页面刷新可重读）。
 * 读取页面 query 的 `consent_token`，同源 GET `{appBase}/oauth/resource/consent?consent_token=...`。
 */
export async function getResourceConsentContext(): Promise<ResourceConsentContext> {
  const token = readConsentToken()
  if (!token) {
    throw new ConsentApiError('缺少授权请求参数（consent_token），请返回客户端重新发起授权。', 400, 'invalid_request')
  }
  const url = `${appPath(RESOURCE_CONSENT_ENDPOINT)}?${RESOURCE_CONSENT_TOKEN_QUERY}=${encodeURIComponent(token)}`
  let res: Response
  try {
    res = await fetch(url, {
      method: 'GET',
      credentials: 'same-origin',
      cache: 'no-store',
      headers: { Accept: 'application/json' },
    })
  } catch {
    throw new ConsentApiError('网络异常，无法加载授权请求，请检查网络后重试。', 0, 'network_error')
  }
  if (!res.ok) {
    throw await toConsentError(res)
  }
  try {
    return (await res.json()) as ResourceConsentContext
  } catch {
    throw new ConsentApiError('授权服务返回了无法解析的数据，请稍后重试。', res.status, 'invalid_response')
  }
}

/**
 * 提交同意 / 拒绝决定（同路径 POST，一次性 consentToken）。
 * body 仅 `{consentToken, decision}`；成功返回 `{continueURL}`，由 ConsentPage 整页跳转。
 */
export async function submitResourceConsent(req: ResourceConsentSubmitReq): Promise<ResourceConsentSubmitResp> {
  if (req.decision !== 'approve' && req.decision !== 'deny') {
    throw new ConsentApiError('无效的授权决定，请刷新页面后重试。', 400, 'invalid_request')
  }
  const token = (req.consentToken ?? '').trim()
  if (!token) {
    throw new ConsentApiError('本次授权请求已失效或已被处理，请返回客户端重新发起授权。', 400, 'invalid_request')
  }
  let res: Response
  try {
    res = await fetch(appPath(RESOURCE_CONSENT_ENDPOINT), {
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify({ consentToken: token, decision: req.decision }),
    })
  } catch {
    throw new ConsentApiError('网络异常，提交授权决定失败，请检查网络后重试。', 0, 'network_error')
  }
  if (!res.ok) {
    throw await toConsentError(res)
  }
  let body: { continueURL?: unknown } | null = null
  try {
    body = (await res.json()) as { continueURL?: unknown } | null
  } catch {
    throw new ConsentApiError('授权服务返回了无法解析的数据，请稍后重试。', res.status, 'invalid_response')
  }
  const continueURL = typeof body?.continueURL === 'string' ? body.continueURL.trim() : ''
  if (!continueURL) {
    throw new ConsentApiError('授权服务未返回继续地址，请稍后重试。', res.status, 'invalid_response')
  }
  return { continueURL }
}
