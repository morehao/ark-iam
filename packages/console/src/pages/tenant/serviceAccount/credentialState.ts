import type { TenantServiceAccountCredentialItem } from '@ark-iam/types'

/** 30 天到期预警窗口（与原型一致：剩余 ≤30 天视为「30 天内到期」）。 */
export const CREDENTIAL_EXPIRING_WINDOW_SECONDS = 30 * 24 * 60 * 60

/** 凭据派生状态：已吊销 > 已过期 > 30 天内到期 > 生效（与 design §凭据生命周期 的优先级一致）。 */
export type CredentialState = 'active' | 'expiring' | 'expired' | 'revoked'

type CredentialTimeFields = Pick<TenantServiceAccountCredentialItem, 'expiresAt' | 'revokedAt'>

export function credentialState(c: CredentialTimeFields, nowSeconds = Math.floor(Date.now() / 1000)): CredentialState {
  if (c.revokedAt) return 'revoked'
  if (c.expiresAt <= nowSeconds) return 'expired'
  if (c.expiresAt - nowSeconds <= CREDENTIAL_EXPIRING_WINDOW_SECONDS) return 'expiring'
  return 'active'
}

/** 仍可用于换取新 token 的凭据（未撤销、未过期）。 */
export function isCredentialUsable(c: CredentialTimeFields, nowSeconds = Math.floor(Date.now() / 1000)): boolean {
  const state = credentialState(c, nowSeconds)
  return state === 'active' || state === 'expiring'
}

/** 30 天内到期的凭据数（只看未撤销、未过期的）。 */
export function countExpiringCredentials(list: CredentialTimeFields[]): number {
  const now = Math.floor(Date.now() / 1000)
  return list.filter((c) => credentialState(c, now) === 'expiring').length
}

/** 凭据的展示标识：client_secret 用前缀 / public_key 用公钥指纹。 */
export function credentialIdentifier(c: TenantServiceAccountCredentialItem): string {
  if (c.type === 'public_key') {
    return c.publicKeyFingerprint ? `SHA256:${c.publicKeyFingerprint}` : ''
  }
  return c.secretPrefix || ''
}

/** 到期剩余时间（用于列表名称下方的小字）。 */
export function formatCredentialRemain(c: CredentialTimeFields, nowSeconds = Math.floor(Date.now() / 1000)): string {
  if (c.revokedAt) return '已吊销'
  const seconds = c.expiresAt - nowSeconds
  if (seconds <= 0) return '已过期'
  if (seconds < 24 * 60 * 60) return '不足 1 天'
  return `${Math.floor(seconds / (24 * 60 * 60))} 天后`
}
