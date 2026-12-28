import { defineConfig } from '@playwright/test';

// 隔离的双 Host 浏览器验证专用 config：**无** globalSetup/globalTeardown（栈由外部脚本起），
// 只跑 dualhost/ 下的用例。域名由 spec 内的 launchOptions --host-resolver-rules 映射到 loopback。
export default defineConfig({
  testDir: '.',
  testMatch: '*.spec.ts',
  timeout: 60000,
  expect: { timeout: 10000 },
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: 'list',
  use: {
    headless: true,
    browserName: 'chromium',
    // 与主 e2e 配置一致：本机 playwright chromium 版本对不上时用系统 Chrome（E2E_BROWSER_CHANNEL=chrome）。
    channel: (process.env.E2E_BROWSER_CHANNEL || undefined) as 'chrome' | 'msedge' | undefined,
    ignoreHTTPSErrors: true,
    viewport: { width: 1280, height: 720 },
  },
});
