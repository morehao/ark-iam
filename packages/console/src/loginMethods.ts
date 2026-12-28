import type { LoginMethod } from '@ark-iam/types'

/**
 * 登录方式（「标识类型 × 凭证方式」组合键，当前仅密码组合）的展示与提交辅助：
 * 应用与专属（D）租户两处表单共用。
 *
 * 顺序固定为 username_password → email_password → phone_password（与后端 model.AllLoginMethods 同口径），
 * 展示与提交都按该顺序归一，避免 Checkbox.Group 按用户点击顺序回传导致 payload 顺序漂移。
 * 后续验证码组合（email_otp / phone_otp）为独立方式，当前后台不接受，前端不展示/不提交。
 */
export const LOGIN_METHOD_OPTIONS: { value: LoginMethod; label: string }[] = [
  { value: 'username_password', label: '用户名 + 密码' },
  { value: 'email_password', label: '邮箱 + 密码' },
  { value: 'phone_password', label: '手机号 + 密码' },
]

/** 当前全部密码组合登录方式（固定顺序）；兼容旧后端缺失字段时按全部允许回显。 */
export const DEFAULT_LOGIN_METHODS: LoginMethod[] = LOGIN_METHOD_OPTIONS.map((o) => o.value)

/** 把任意勾选结果归一为固定顺序、去重后的登录方式集合（未知取值丢弃）。 */
export function normalizeLoginMethods(methods: readonly LoginMethod[] | undefined): LoginMethod[] {
  const selected = new Set(methods ?? [])
  return LOGIN_METHOD_OPTIONS.map((o) => o.value).filter((method) => selected.has(method))
}

/** 登录方式集合 → 中文标签（以 ' / ' 连接）；空集合展示「未开放任何登录方式」。 */
export function formatLoginMethods(methods: readonly LoginMethod[] | undefined): string {
  const normalized = normalizeLoginMethods(methods)
  if (normalized.length === 0) return '未开放任何登录方式'
  const labels = new Map(LOGIN_METHOD_OPTIONS.map((o) => [o.value, o.label]))
  return normalized.map((method) => labels.get(method) ?? method).join(' / ')
}
