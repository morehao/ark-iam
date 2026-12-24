import { describe, expect, it } from 'vitest'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router-dom'
import { RESOURCE_CONSENT_PAGE_PATH, RESOURCE_CONSENT_PATH } from '@ark-iam/login'
import App from './App'

// login-web 不依赖 @testing-library/react（见 InstallPage.test.tsx 既有约定），
// 这里用 renderToStaticMarkup 验证路由接线：同意页页面路由命中 ConsentPage 的初始 loading 态，
// 而不是被 `*` 通配重定向到登录页。
function renderAt(path: string): string {
  return renderToStaticMarkup(
    createElement(MemoryRouter, { initialEntries: [path] }, createElement(App)),
  )
}

describe('login-web 路由 · 资源委托同意页', () => {
  it('/login/consent（T13 ConsentURL 指向的页面路由）直达同意页（不落登录页）', () => {
    expect(RESOURCE_CONSENT_PAGE_PATH).toBe('/login/consent')
    const html = renderAt(RESOURCE_CONSENT_PAGE_PATH)
    expect(html).toContain('Ark IAM · 授权确认')
    expect(html).toContain('正在加载授权请求')
    expect(html).not.toContain('统一身份认证')
  })

  it('/oauth/resource/consent 保留为前端兼容别名（同组件）', () => {
    const html = renderAt(RESOURCE_CONSENT_PATH)
    expect(html).toContain('Ark IAM · 授权确认')
    expect(html).toContain('正在加载授权请求')
  })
})
