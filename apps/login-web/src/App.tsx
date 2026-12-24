import { Navigate, Route, Routes } from 'react-router-dom'
import {
  ConsentPage,
  LoginPage,
  RESOURCE_CONSENT_PAGE_PATH,
  RESOURCE_CONSENT_PATH,
} from '@ark-iam/login'
import InstallPage from './pages/InstallPage'
import { InstallGuard } from './install/InstallGuard'

// login-web 承载 OP 的登录 UI、资源授权同意页与首次部署的初始化向导：
//   /install  三步向导（仅第 ③ 步发写请求），未初始化时登录入口也跳到这里；
//   /login    凭证表单（+ 多租户选择 + 按应用开关的注册 person / 创建租户），由 InstallGuard 包住；
//   /login/consent  资源委托授权同意页（T15/T13 冻结的页面 URL：ConsentURL = frontendLoginURL + '/consent'；
//            页面从 query 读 consent_token，同源 fetch `/oauth/resource/consent` JSON API；只提交同意/拒绝决定）。
//   /oauth/resource/consent  页面别名（兼容旧链接/静态直出部署；API 同路径由代理/后端返回 JSON）。
//            同意页不包 InstallGuard，避免额外状态探测；严格 CORS / CSRF 由服务端保证。
// 认证/注册均在 OIDC authorize 流程内完成，见 /oidc/registerPerson、/oidc/createTenant。
function App() {
  return (
    <Routes>
      <Route path="/install" element={<InstallPage />} />
      <Route
        path="/login"
        element={
          <InstallGuard>
            <LoginPage />
          </InstallGuard>
        }
      />
      <Route path={RESOURCE_CONSENT_PAGE_PATH} element={<ConsentPage />} />
      <Route path={RESOURCE_CONSENT_PATH} element={<ConsentPage />} />
      <Route path="*" element={<Navigate to="/login" replace />} />
    </Routes>
  )
}

export default App
