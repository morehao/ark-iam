import { describe, expect, it } from 'vitest'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router-dom'
import App from './App'

// login-web 不依赖 @testing-library/react（见 InstallPage.test.tsx 既有约定），
// 这里用 renderToStaticMarkup 验证路由接线：/oauth/resource/consent 命中 ConsentPage 的初始 loading 态，
// 而不是被 `*` 通配重定向到登录页。
describe('login-web 路由 · 资源委托同意页', () => {
  it('/oauth/resource/consent 直达同意页（不落登录页）', () => {
    const html = renderToStaticMarkup(
      createElement(MemoryRouter, { initialEntries: ['/oauth/resource/consent'] }, createElement(App)),
    )
    expect(html).toContain('Ark IAM · 授权确认')
    expect(html).toContain('正在加载授权请求')
    expect(html).not.toContain('统一身份认证')
  })
})
