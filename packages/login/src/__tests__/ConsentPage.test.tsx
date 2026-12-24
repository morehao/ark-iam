import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ConsentPage } from '../ConsentPage'
import { ConsentApiError } from '../consentApi'
import { CONSENT_EXPAND, CONSENT_FIRST } from './consentFixtures'
import type { ResourceConsentSubmitResp } from '../types'

afterEach(() => {
  cleanup()
})

const okSubmit = (): Promise<ResourceConsentSubmitResp> => Promise.resolve({ continueURL: '' })

describe('ConsentPage · 首次同意', () => {
  it('展示客户端来源 / 租户 / 资源 / 权限；未请求 scope 置灰并标「未请求」', async () => {
    render(<ConsentPage loadContext={() => Promise.resolve(CONSENT_FIRST)} submitDecision={okSubmit} />)

    expect(await screen.findByText('是否允许该客户端访问你的数据？')).toBeTruthy()
    expect(screen.getAllByText('Claude Desktop').length).toBeGreaterThan(0)
    expect(screen.getByText('CIMD 自声明')).toBeTruthy()
    expect(screen.getByText('claude.ai')).toBeTruthy()
    expect(screen.getAllByText('晨星科技').length).toBeGreaterThan(0)
    expect(screen.getAllByText('订单服务 MCP').length).toBeGreaterThan(0)
    expect(screen.getByText('https://orders.example.com/mcp')).toBeTruthy()
    expect(screen.getByText(/归属：订单中心 · 晨星科技/)).toBeTruthy()
    // 请求的 scope 与未请求的 scope 都列出来；未请求项有「未请求」标记
    expect(screen.getByText('读取订单')).toBeTruthy()
    expect(screen.getByText('修改订单')).toBeTruthy()
    expect(screen.getAllByText('未请求').length).toBeGreaterThan(0)
    // 同意页不体现旧 issuer / 页面标题不带 MCP 前缀（资源展示名自带 MCP 字样不在此约束内）
    expect(screen.queryByText(/oauth-as/)).toBeNull()
    expect(screen.queryByText(/MCP 授权/)).toBeNull()
  })

  it('请求的 scope 数为 1（首次只请求 orders:read）', async () => {
    render(<ConsentPage loadContext={() => Promise.resolve(CONSENT_FIRST)} submitDecision={okSubmit} />)
    expect(await screen.findByText(/仅授予本次请求的范围（1 项）/)).toBeTruthy()
  })
})

describe('ConsentPage · 新增权限再确认', () => {
  it('expand 形态标出「已授权」「新增」，展示 offline_access 并给出重新确认提示', async () => {
    render(<ConsentPage loadContext={() => Promise.resolve(CONSENT_EXPAND)} submitDecision={okSubmit} />)

    expect(await screen.findByText('授权范围有变化，请重新确认')).toBeTruthy()
    expect(screen.getByText('已授权')).toBeTruthy()
    expect(screen.getAllByText('新增').length).toBeGreaterThanOrEqual(2)
    expect(screen.getByText('offline_access')).toBeTruthy()
    expect(screen.getByText(/本次请求包含新增权限/)).toBeTruthy()
    expect(screen.getByText(/仅授予本次请求的范围（3 项）/)).toBeTruthy()
  })
})

describe('ConsentPage · 同意 / 拒绝', () => {
  it('同意：只提交 consentToken + approve 决定，成功后进入「已同意授权」', async () => {
    const submitDecision = vi.fn(okSubmit)
    render(<ConsentPage loadContext={() => Promise.resolve(CONSENT_FIRST)} submitDecision={submitDecision} />)

    fireEvent.click(await screen.findByRole('button', { name: '同意并继续' }))
    await waitFor(() => expect(screen.getByText('已同意授权')).toBeTruthy())
    expect(submitDecision).toHaveBeenCalledTimes(1)
    expect(submitDecision).toHaveBeenCalledWith({ consentToken: 'consent-first', decision: 'approve' })
  })

  it('拒绝：提交 deny 决定，展示「已拒绝本次授权」，不签发任何授权码', async () => {
    const submitDecision = vi.fn(okSubmit)
    render(<ConsentPage loadContext={() => Promise.resolve(CONSENT_FIRST)} submitDecision={submitDecision} />)

    fireEvent.click(await screen.findByRole('button', { name: /拒\s*绝/ }))
    await waitFor(() => expect(screen.getByText('已拒绝本次授权')).toBeTruthy())
    expect(submitDecision).toHaveBeenCalledWith({ consentToken: 'consent-first', decision: 'deny' })
    expect(screen.getByText(/不会向 Claude Desktop 签发任何授权码/)).toBeTruthy()
  })

  it('拿到 continueURL 时调用 onContinue（真实流程为整页跳转）', async () => {
    const onContinue = vi.fn()
    render(
      <ConsentPage
        loadContext={() => Promise.resolve(CONSENT_FIRST)}
        submitDecision={() => Promise.resolve({ continueURL: 'https://client.example.com/cb?code=abc&iss=x' })}
        onContinue={onContinue}
      />,
    )

    fireEvent.click(await screen.findByRole('button', { name: '同意并继续' }))
    await waitFor(() => expect(onContinue).toHaveBeenCalledWith('https://client.example.com/cb?code=abc&iss=x'))
  })
})

describe('ConsentPage · 错误状态', () => {
  it('加载失败（403 失效）：展示友好错误与重试入口，绝不空白/无限 loading', async () => {
    const loadContext = vi.fn(() =>
      Promise.reject(new ConsentApiError('本次授权请求已失效或已被处理，请返回客户端重新发起授权。', 403, 'invalid_consent_token')),
    )
    render(<ConsentPage loadContext={loadContext} submitDecision={okSubmit} />)

    expect(await screen.findByText('无法继续本次授权')).toBeTruthy()
    expect(screen.getByText(/本次授权请求已失效或已被处理/)).toBeTruthy()
    expect(screen.getByRole('button', { name: /重\s*试/ })).toBeTruthy()
    expect(loadContext).toHaveBeenCalledTimes(1)
  })

  it('加载失败后点「重试」可恢复上下文', async () => {
    let attempts = 0
    render(
      <ConsentPage
        loadContext={() => {
          attempts += 1
          if (attempts === 1) return Promise.reject(new Error('网络不可用'))
          return Promise.resolve(CONSENT_FIRST)
        }}
        submitDecision={okSubmit}
      />,
    )

    expect(await screen.findByText('无法继续本次授权')).toBeTruthy()
    expect(screen.getByText('网络不可用')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /重\s*试/ }))
    expect(await screen.findByText('是否允许该客户端访问你的数据？')).toBeTruthy()
    // 重试成功后错误提示应被清空
    expect(screen.queryByText('网络不可用')).toBeNull()
  })

  it('提交失败（如 403 已失效）：保留在同意页、展示错误提示并恢复按钮可点', async () => {
    const submitDecision = vi.fn(() =>
      Promise.reject(new ConsentApiError('本次授权请求已失效或已被处理，请返回客户端重新发起授权。', 403, 'invalid_consent_token')),
    )
    render(<ConsentPage loadContext={() => Promise.resolve(CONSENT_FIRST)} submitDecision={submitDecision} />)

    fireEvent.click(await screen.findByRole('button', { name: '同意并继续' }))
    expect(await screen.findByText('提交失败，请重试')).toBeTruthy()
    expect(screen.getByText(/本次授权请求已失效或已被处理/)).toBeTruthy()
    // 仍停留在同意页（可再次提交），未误报成功
    expect(screen.queryByText('已同意授权')).toBeNull()
    await waitFor(() => expect(screen.getByRole('button', { name: /同意并继续/ })).toBeTruthy())
  })

  it('提交网络异常：给出可读错误而不误报成功', async () => {
    render(
      <ConsentPage
        loadContext={() => Promise.resolve(CONSENT_FIRST)}
        submitDecision={() => Promise.reject(new Error('网络异常，提交授权决定失败，请检查网络后重试。'))}
      />,
    )

    fireEvent.click(await screen.findByRole('button', { name: '同意并继续' }))
    expect(await screen.findByText('提交失败，请重试')).toBeTruthy()
    expect(screen.getByText(/网络异常/)).toBeTruthy()
  })
})

describe('ConsentPage · 安全约束', () => {
  it('非 http(s) 的资源品牌链接不被渲染为可点击链接', async () => {
    render(
      <ConsentPage
        loadContext={() =>
          Promise.resolve({
            ...CONSENT_EXPAND,
            resourceTermsURL: 'javascript:alert(1)',
            resourcePrivacyURL: 'data:text/html,<script>alert(1)</script>',
          })
        }
        submitDecision={okSubmit}
      />,
    )

    expect(await screen.findByText('将获得的资源')).toBeTruthy()
    expect(screen.queryByRole('link', { name: '资源方使用条款' })).toBeNull()
    expect(screen.queryByRole('link', { name: '隐私政策' })).toBeNull()
  })
})
