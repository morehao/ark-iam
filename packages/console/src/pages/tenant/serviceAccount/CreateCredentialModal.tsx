import { useEffect, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Segmented, Select, Space, message } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { fmtTime, tokens } from '@ark-iam/ui'
import type {
  ServiceAccountKeyAlgorithm,
  ServiceAccountPublicKeyJWK,
  TenantMachineUserItem,
  TenantServiceAccountCredentialCreateResp,
} from '@ark-iam/types'
import { createMachineUserCredential, getMachineUserPageList } from '@ark-iam/api'

/** 新建凭据弹窗的归属服务账号选项（未锁定服务账号时用于下拉选择）。 */
export interface CredentialAccountOption {
  machineUserID: string
  name: string
  primaryDepartmentName?: string
}

export interface CreateCredentialModalProps {
  open: boolean
  /** 锁定归属服务账号（在服务账号详情内新建时传入）；不传则在表单中选择 */
  serviceAccountID?: string | null
  serviceAccountName?: string
  serviceAccountDeptName?: string
  /** 可选服务账号选项；不传时组件按需拉取 */
  accountOptions?: CredentialAccountOption[]
  onCancel: () => void
  onCreated: (result: TenantServiceAccountCredentialCreateResp) => void
}

interface CreateCredentialFormValues {
  serviceAccountID: string
  type: 'client_secret' | 'public_key'
  name: string
  publicKeyJWK?: string
  keyAlgorithm?: ServiceAccountKeyAlgorithm
  expiryDays: number
}

const EXPIRY_DAY_OPTIONS = [
  { label: '30 天后到期', value: 30 },
  { label: '90 天后到期（默认）', value: 90 },
  { label: '180 天后到期', value: 180 },
  { label: '365 天后到期（最长）', value: 365 },
]

const KEY_ALGORITHM_OPTIONS = [
  { label: 'RS256（RSA）', value: 'RS256' },
  { label: 'ES256（EC P-256）', value: 'ES256' },
]

function toAccountOptions(list: TenantMachineUserItem[]): CredentialAccountOption[] {
  return list.map((m) => ({ machineUserID: m.machineUserID, name: m.name, primaryDepartmentName: m.primaryDepartmentName }))
}

/**
 * 新建凭据弹窗：类型选择 client_secret / public_key（private_key_jwt）、
 * public_key 的公开 JWK + 签名算法、有效期 30/90/180/365 天（默认 90、最长 365）。
 */
export function CreateCredentialModal({
  open,
  serviceAccountID,
  serviceAccountName,
  serviceAccountDeptName,
  accountOptions,
  onCancel,
  onCreated,
}: CreateCredentialModalProps) {
  const [form] = Form.useForm<CreateCredentialFormValues>()
  const [loading, setLoading] = useState(false)
  const [accounts, setAccounts] = useState<CredentialAccountOption[]>(accountOptions ?? [])
  const type = Form.useWatch('type', form) ?? 'client_secret'
  const isPublicKey = type === 'public_key'
  const isLocked = !!serviceAccountID

  useEffect(() => {
    if (accountOptions) setAccounts(accountOptions)
  }, [accountOptions])

  // 未锁定归属服务账号时（凭据总览的「新建凭据」）：拉取可选服务账号。
  useEffect(() => {
    if (!open || isLocked || accountOptions?.length) return
    let alive = true
    getMachineUserPageList({ page: 1, pageSize: 100 })
      .then((resp) => {
        if (alive) setAccounts(toAccountOptions(resp?.list || []))
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [open, isLocked, accountOptions])

  useEffect(() => {
    if (open) {
      form.resetFields()
      form.setFieldsValue({
        type: 'client_secret',
        expiryDays: 90,
        keyAlgorithm: 'RS256',
        serviceAccountID: serviceAccountID ?? undefined,
      })
    }
  }, [open, serviceAccountID, form])

  const submit = async () => {
    let values: CreateCredentialFormValues
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    let publicKeyJWK: ServiceAccountPublicKeyJWK | undefined
    if (values.type === 'public_key') {
      try {
        const parsed: unknown = JSON.parse(values.publicKeyJWK ?? '')
        if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
          throw new Error('not a JSON object')
        }
        publicKeyJWK = parsed as ServiceAccountPublicKeyJWK
      } catch {
        message.error('公开 JWK 必须是合法的 JSON 对象')
        return
      }
    }
    const targetID = serviceAccountID || values.serviceAccountID
    if (!targetID) return
    setLoading(true)
    try {
      const resp = await createMachineUserCredential(targetID, {
        name: values.name,
        type: values.type,
        expiresAt: Math.floor(Date.now() / 1000) + Number(values.expiryDays) * 24 * 60 * 60,
        ...(values.type === 'public_key'
          ? { publicKeyJWK, keyAlgorithm: values.keyAlgorithm }
          : {}),
      })
      onCreated(resp)
    } catch {
      /* 校验或请求失败，拦截器已提示 */
    } finally {
      setLoading(false)
    }
  }

  return (
    <Modal
      title="新建凭据"
      open={open}
      onCancel={onCancel}
      width={620}
      onOk={() => void submit()}
      okText="创建凭据"
      cancelText="取消"
      confirmLoading={loading}
      destroyOnClose
    >
      <Form form={form} layout="vertical" style={{ marginTop: 4 }}>
        {isLocked ? (
          <Form.Item label="归属服务账号">
            <div
              style={{
                border: `1px solid ${tokens.border}`,
                borderRadius: tokens.radiusMd,
                padding: '6px 11px',
                color: tokens.text,
                background: tokens.softFill,
              }}
            >
              {serviceAccountName || serviceAccountID}
              {serviceAccountDeptName ? <span style={{ color: tokens.textTertiary }}> · {serviceAccountDeptName}</span> : null}
            </div>
          </Form.Item>
        ) : (
          <Form.Item name="serviceAccountID" label="归属服务账号" rules={[{ required: true, message: '请选择归属服务账号' }]}>
            <Select
              showSearch
              optionFilterProp="label"
              placeholder="选择该凭据归属的服务账号"
              options={accounts.map((a) => ({
                label: a.primaryDepartmentName ? `${a.name} · ${a.primaryDepartmentName}` : a.name,
                value: a.machineUserID,
              }))}
            />
          </Form.Item>
        )}
        <Form.Item name="type" label="凭据类型">
          <Segmented
            block
            options={[
              { label: '客户端密钥', value: 'client_secret' },
              { label: '公钥断言（private_key_jwt）', value: 'public_key' },
            ]}
          />
        </Form.Item>
        <div style={{ marginTop: -8, marginBottom: 16, color: tokens.textSecondary, fontSize: 12 }}>
          {isPublicKey
            ? '只上传公钥 JWK；服务端不会保存私钥，调用方使用私钥签发短时断言换取访问令牌。'
            : 'client_id + client_secret，接入 OAuth client_credentials 最直接。'}
        </div>
        <Form.Item name="name" label="名称" rules={[{ required: true, message: '请输入凭据名称' }]}>
          <Input placeholder={isPublicKey ? '如：ci-runner-public' : '如：ci-prod-deploy'} maxLength={64} />
        </Form.Item>
        {isPublicKey ? (
          <>
            <Form.Item
              name="publicKeyJWK"
              label="公开 JWK"
              rules={[{ required: true, message: '请粘贴公开 JWK' }]}
              extra="只接受公开 JWK（kty=RSA 或 EC P-256）；出现 d/p/q 等私钥字段会被拒绝。"
            >
              <Input.TextArea
                rows={3}
                placeholder='{"kty":"RSA","n":"…","e":"AQAB","alg":"RS256"}'
                style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 12 }}
              />
            </Form.Item>
            <Form.Item name="keyAlgorithm" label="签名算法" rules={[{ required: true, message: '请选择签名算法' }]}>
              <Select options={KEY_ALGORITHM_OPTIONS} style={{ width: 220 }} />
            </Form.Item>
          </>
        ) : null}
        <Form.Item
          name="expiryDays"
          label="有效期"
          rules={[{ required: true, message: '请选择有效期' }]}
          extra="默认 90 天，最长 365 天。到期后不能再换取新 token。"
        >
          <Select style={{ width: 220 }} options={EXPIRY_DAY_OPTIONS} />
        </Form.Item>
      </Form>
      <Alert
        type="info"
        showIcon
        message={isPublicKey ? '保存后即完成公钥登记' : 'client_secret 只会显示一次'}
        description={
          isPublicKey
            ? '响应不返回私钥；凭据 ID 会作为 private_key_jwt 断言中 kid 的取值。'
            : '创建后请立即把凭据写入密钥库。IAM 只保存摘要，关闭展示弹窗后无法再查看明文。'
        }
      />
    </Modal>
  )
}

/** 凭据创建成功弹窗：client_secret 一次性展示（关闭后不再显示）。 */
export function CreatedCredentialModal({
  result,
  onClose,
}: {
  result: TenantServiceAccountCredentialCreateResp | null
  onClose: () => void
}) {
  if (!result) return null
  const secret = result.secret
  const isPublicKey = result.type === 'public_key'
  const copy = async (value: string, label: string) => {
    try {
      await navigator.clipboard.writeText(value)
      message.success(`已复制 ${label}`)
    } catch {
      message.error('复制失败，请手动选择文本复制')
    }
  }
  return (
    <Modal
      title="凭据创建成功"
      open={!!result}
      onCancel={onClose}
      width={600}
      footer={
        <Button type="primary" onClick={onClose}>
          我已保存
        </Button>
      }
      destroyOnClose
    >
      <Alert
        type="warning"
        showIcon
        message={secret ? '请立即保存，关闭后不再显示' : '公钥已登记'}
        description={
          secret
            ? '该 client_secret 只在本弹窗出现一次。IAM 仅保存摘要，无法找回。'
            : '私钥请由调用方自行保存；服务端只存公钥。使用 private_key_jwt 时 kid 取凭据 ID。'
        }
      />
      <Space direction="vertical" size={12} style={{ width: '100%', marginTop: 16 }}>
        <div>
          <div style={{ color: tokens.textSecondary, fontSize: 12, marginBottom: 4 }}>client_id</div>
          <div
            style={{
              border: `1px solid ${tokens.border}`,
              borderRadius: tokens.radiusMd,
              padding: '8px 12px',
              background: tokens.codeBg,
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              gap: 12,
            }}
          >
            <code style={{ fontSize: 12, wordBreak: 'break-all' }}>{result.clientID}</code>
            <Button size="small" icon={<CopyOutlined />} onClick={() => void copy(result.clientID, 'client_id')}>
              复制
            </Button>
          </div>
        </div>
        {secret ? (
          <div>
            <div style={{ color: tokens.textSecondary, fontSize: 12, marginBottom: 4 }}>client_secret</div>
            <div
              style={{
                border: `1px solid ${tokens.warningBorder}`,
                borderRadius: tokens.radiusMd,
                padding: '8px 12px',
                background: tokens.warningBg,
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'flex-start',
                gap: 12,
              }}
            >
              <code style={{ fontSize: 12, wordBreak: 'break-all', lineHeight: 1.6 }}>{secret}</code>
              <Button size="small" icon={<CopyOutlined />} onClick={() => void copy(secret, 'client_secret')}>
                复制
              </Button>
            </div>
          </div>
        ) : (
          <div>
            <div style={{ color: tokens.textSecondary, fontSize: 12, marginBottom: 4 }}>
              凭据 ID（private_key_jwt 的 kid）
            </div>
            <div
              style={{
                border: `1px solid ${tokens.border}`,
                borderRadius: tokens.radiusMd,
                padding: '8px 12px',
                background: tokens.codeBg,
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 12,
              }}
            >
              <code style={{ fontSize: 12, wordBreak: 'break-all' }}>{result.credentialID}</code>
              <Button size="small" icon={<CopyOutlined />} onClick={() => void copy(result.credentialID, '凭据 ID')}>
                复制
              </Button>
            </div>
          </div>
        )}
        <div style={{ color: tokens.textSecondary, fontSize: 12 }}>
          {result.name} · {isPublicKey ? '公钥断言' : '客户端密钥'}
          {result.keyAlgorithm ? ` · ${result.keyAlgorithm}` : ''} · 到期时间：{fmtTime(result.expiresAt)}
        </div>
      </Space>
    </Modal>
  )
}
