import { Tag } from 'antd'
import type { ServiceAccountCredentialType } from '@ark-iam/types'
import { credentialState, type CredentialState } from './credentialState'
import type { TenantServiceAccountCredentialItem } from '@ark-iam/types'

const CREDENTIAL_STATE_TAG: Record<CredentialState, { color: string; label: string }> = {
  active: { color: 'success', label: '生效' },
  expiring: { color: 'warning', label: '30 天内到期' },
  expired: { color: 'default', label: '已过期' },
  revoked: { color: 'error', label: '已吊销' },
}

/** 凭据派生状态 Tag（已吊销 > 已过期 > 30 天内到期 > 生效）。 */
export function CredentialStateTag({ credential }: { credential: TenantServiceAccountCredentialItem }) {
  const tag = CREDENTIAL_STATE_TAG[credentialState(credential)]
  return <Tag color={tag.color}>{tag.label}</Tag>
}

/** 凭据类型 Tag：客户端密钥 / 公钥断言。 */
export function CredentialTypeTag({ type }: { type: ServiceAccountCredentialType }) {
  return (
    <Tag color={type === 'client_secret' ? 'blue' : 'purple'}>
      {type === 'client_secret' ? '客户端密钥' : '公钥断言'}
    </Tag>
  )
}
