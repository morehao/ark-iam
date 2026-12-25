import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { resolve } from 'node:path'

// 仓内 app 走源码：把 @ark-iam/login 直接指向包 src，开发期无需先 build 包（与
// platform-admin-web 经 vite.alias.ts 走 src 的双轨约定一致）。发布/外部消费走 dist。
// @ark-iam/install（从 login 拆出的 /install 协议包）同样指向源码。
const loginSrc = resolve(__dirname, '../../packages/login/src/index.ts')
const installSrc = resolve(__dirname, '../../packages/install/src/index.ts')

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: [
      { find: /^@ark-iam\/login$/, replacement: loginSrc },
      { find: /^@ark-iam\/install$/, replacement: installSrc },
    ],
  },
  server: {
    port: 4000,
    proxy: {
      '/v1': {
        target: 'http://localhost:8100',
        changeOrigin: true,
      },
      '/oidc': {
        target: 'http://localhost:8100',
        changeOrigin: true,
      },
      // T15：同意页（页面路由 /login/consent）同源 fetch `/oauth/resource/consent`
      // （GET ?consent_token= → JSON context；POST {consentToken,decision} → {continueURL}）。
      // 生产 nginx 同样需要把 `/oauth/` 代理到 gateway（写在 T15/T16 回报中交 ops 同步）。
      '/oauth': {
        target: 'http://localhost:8100',
        changeOrigin: true,
      },
      // 初始化向导的两个接口（GET /install/status、POST /install/initialize）由 auth 应用提供，
      // 与 /v1、/oidc 一样经 gateway(:8100) 代理。
      //
      // **必须逐条列出，不能用 `/install` 前缀**：`/install` 同时是**本应用的页面路由**
      // （`<Route path="/install">`）。前缀代理会把浏览器对 http://localhost:4000/install 的
      // 导航也转发给后端，后端只注册了 /install/status 与 /install/initialize，
      // 于是安装页永远打不开、直接看到网关的 404（真实踩过：e2e 页面用例拿到 "404 page not found"）。
      // 生产反代的规则同理——页面路由归前端，只有这两个接口路径归后端。
      '/install/status': {
        target: 'http://localhost:8100',
        changeOrigin: true,
      },
      '/install/initialize': {
        target: 'http://localhost:8100',
        changeOrigin: true,
      },
    },
  },
})
