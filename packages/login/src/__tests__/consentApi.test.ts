import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  __resetRuntimeConfigForTests,
  RESOURCE_CONSENT_PATH,
  setAppBase,
} from '../config'
import {
  ConsentApiError,
  getResourceConsentContext,
  readConsentToken,
  RESOURCE_CONSENT_ENDPOINT,
  submitResourceConsent,
} from '../consentApi'
import { CONSENT_FIRST } from './consentFixtures'

/** 轻量 Response 替身（jsdom/Node 组合下避免依赖 undici Response 的实现差异）。 */
function jsonResponse(body: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body,
  } as unknown as Response
}

let fetchMock: ReturnType<typeof vi.fn>

beforeEach(() => {
  __resetRuntimeConfigForTests()
  window.history.replaceState({}, '', '/login/consent')
  fetchMock = vi.fn()
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  vi.unstubAllGlobals()
  __resetRuntimeConfigForTests()
  window.history.replaceState({}, '', '/')
})

describe('readConsentToken', () => {
  it('读取页面 query 的 consent_token（T7 冻结参数名）；无值返回空串', () => {
    expect(readConsentToken('?consent_token=abc')).toBe('abc')
    expect(readConsentToken('?consent_token=a%2Bb&x=1')).toBe('a+b')
    expect(readConsentToken('')).toBe('')
    expect(readConsentToken('?other=1')).toBe('')
  })
})

describe('getResourceConsentContext（同源 GET ?consent_token=）', () => {
  it('成功：读取页面 consent_token，同源 GET `/oauth/resource/consent?consent_token=...` 并返回 JSON context', async () => {
    window.history.replaceState({}, '', '/login/consent?consent_token=tok%2B1')
    fetchMock.mockResolvedValueOnce(jsonResponse(CONSENT_FIRST))

    const ctx = await getResourceConsentContext()
    expect(ctx).toEqual(CONSENT_FIRST)
    expect(RESOURCE_CONSENT_ENDPOINT).toBe(RESOURCE_CONSENT_PATH)

    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/oauth/resource/consent?consent_token=tok%2B1')
    expect(init).toMatchObject({
      method: 'GET',
      credentials: 'same-origin',
      cache: 'no-store',
      headers: { Accept: 'application/json' },
    })
  })

  it('挂载前缀自适应：/iam 下请求 `/iam/oauth/resource/consent?...`', async () => {
    setAppBase('/iam')
    window.history.replaceState({}, '', '/iam/login/consent?consent_token=t')
    fetchMock.mockResolvedValueOnce(jsonResponse(CONSENT_FIRST))

    await getResourceConsentContext()
    expect((fetchMock.mock.calls[0] as [string])[0]).toBe('/iam/oauth/resource/consent?consent_token=t')
  })

  it('缺少 consent_token：不发起请求，直接给出可读错误', async () => {
    await expect(getResourceConsentContext()).rejects.toThrow(/consent_token/)
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('403 invalid_consent_token：映射为「已失效/已处理」友好提示，保留状态与 OAuth error code', async () => {
    window.history.replaceState({}, '', '/login/consent?consent_token=expired')
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ error: 'invalid_consent_token', error_description: 'consent token is invalid or expired' }, 403),
    )

    const err = await getResourceConsentContext().catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ConsentApiError)
    expect(err).toMatchObject({ status: 403, code: 'invalid_consent_token' })
    expect((err as Error).message).toContain('本次授权请求已失效或已被处理')
  })

  it('403 login_required：提示重新登录', async () => {
    window.history.replaceState({}, '', '/login/consent?consent_token=t')
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ error: 'login_required', error_description: 'a valid login session is required' }, 403),
    )
    const err = await getResourceConsentContext().catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ConsentApiError)
    expect((err as Error).message).toContain('登录状态已失效')
  })

  it('403 access_denied：提示授权条件已变化', async () => {
    window.history.replaceState({}, '', '/login/consent?consent_token=t')
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ error: 'access_denied', error_description: 'authorization is no longer allowed' }, 403),
    )
    const err = await getResourceConsentContext().catch((e: unknown) => e)
    expect((err as Error).message).toContain('当前授权条件已发生变化')
  })

  it('404（资源 profile 未启用）与 500：给出可读提示', async () => {
    window.history.replaceState({}, '', '/login/consent?consent_token=t')
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ error: 'invalid_request', error_description: 'resource authorization profile is disabled' }, 404),
    )
    await expect(getResourceConsentContext()).rejects.toThrow('资源授权功能未开启或当前环境不可用。')

    fetchMock.mockResolvedValueOnce(jsonResponse({ error: 'server_error', error_description: 'failed' }, 500))
    await expect(getResourceConsentContext()).rejects.toThrow('授权服务暂时不可用，请稍后重试。')
  })

  it('网络异常 / 非 JSON 响应：给出可读错误（不抛出原始异常文案）', async () => {
    window.history.replaceState({}, '', '/login/consent?consent_token=t')
    fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await expect(getResourceConsentContext()).rejects.toThrow(/网络异常/)

    fetchMock.mockResolvedValueOnce({
      ok: true,
      status: 200,
      json: async () => {
        throw new SyntaxError('Unexpected token <')
      },
    } as unknown as Response)
    await expect(getResourceConsentContext()).rejects.toThrow(/无法解析/)
  })
})

describe('submitResourceConsent（同源 POST {consentToken, decision}）', () => {
  it('approve：body 只含 consentToken + decision；返回 continueURL', async () => {
    fetchMock.mockResolvedValueOnce(jsonResponse({ continueURL: 'https://client.example.com/cb?code=1&iss=x' }))

    const resp = await submitResourceConsent({ consentToken: 'tok-1', decision: 'approve' })
    expect(resp).toEqual({ continueURL: 'https://client.example.com/cb?code=1&iss=x' })

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/oauth/resource/consent')
    expect(init).toMatchObject({
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    })
    const body = JSON.parse(String(init.body)) as Record<string, unknown>
    expect(body).toEqual({ consentToken: 'tok-1', decision: 'approve' })
    expect(Object.keys(body).sort()).toEqual(['consentToken', 'decision'])
    // 页面不能提交 scope / client / tenant（服务端只信授权事务）
    expect(body).not.toHaveProperty('scopes')
    expect(body).not.toHaveProperty('clientID')
    expect(body).not.toHaveProperty('tenantID')
    expect(body).not.toHaveProperty('resource')
  })

  it('deny 同样返回带 error=access_denied 的 continueURL', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ continueURL: 'https://client.example.com/cb?error=access_denied&state=s&iss=x' }),
    )
    const resp = await submitResourceConsent({ consentToken: 'tok-2', decision: 'deny' })
    expect(resp.continueURL).toContain('error=access_denied')
    const body = JSON.parse(String((fetchMock.mock.calls[0] as [string, RequestInit])[1].body))
    expect(body).toEqual({ consentToken: 'tok-2', decision: 'deny' })
  })

  it('403 invalid_consent_token（重放/过期）：映射为友好提示并保留 code', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse(
        { error: 'invalid_consent_token', error_description: 'consent token is invalid, expired, or already used' },
        403,
      ),
    )
    const err = await submitResourceConsent({ consentToken: 'used', decision: 'approve' }).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ConsentApiError)
    expect(err).toMatchObject({ status: 403, code: 'invalid_consent_token' })
    expect((err as Error).message).toContain('本次授权请求已失效或已被处理')
  })

  it('缺少 token / 非法 decision：不发请求直接失败', async () => {
    await expect(submitResourceConsent({ consentToken: '  ', decision: 'approve' })).rejects.toThrow(/已失效/)
    await expect(
      submitResourceConsent({ consentToken: 'tok', decision: 'maybe' as unknown as 'deny' }),
    ).rejects.toThrow(/无效的授权决定/)
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('响应缺少 continueURL：按协议异常失败（不静默）', async () => {
    fetchMock.mockResolvedValueOnce(jsonResponse({}))
    await expect(submitResourceConsent({ consentToken: 'tok', decision: 'approve' })).rejects.toThrow(/未返回继续地址/)
  })

  it('网络异常：给出可读提示', async () => {
    fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await expect(submitResourceConsent({ consentToken: 'tok', decision: 'approve' })).rejects.toThrow(/网络异常/)
  })
})
