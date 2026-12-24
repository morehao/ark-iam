import { useState } from 'react'
import { Alert, Button, Form, Input, message } from 'antd'
import { RollbackOutlined } from '@ant-design/icons'
import type { PlatformOAuthGrantRevokeReq, OAuthGrantRevokeResp } from '@ark-iam/types'
import { revokePlatformOAuthGrants } from '@ark-iam/api'
import { PageContainer } from '@ark-iam/ui'

interface RevokeFormValues {
  tenantID?: string
  personID?: string
  clientID?: string
  resourceID?: string
}

/**
 * 平台台 → 授权治理 → 兜底撤销（/mcp/revoke）。
 *
 * 平台管理员的跨租户兜底撤销入口：按 租户 / 用户 / client_id / 资源 条件批量撤销授权与关联刷新族。
 * 至少填写一个条件，避免全量误撤。成功后返回命中计数并写入审计（服务端）。
 */
export default function PlatformOAuthRevokePage() {
  const [form] = Form.useForm<RevokeFormValues>()
  const [submitting, setSubmitting] = useState(false)
  const [result, setResult] = useState<OAuthGrantRevokeResp | null>(null)
  const [submitError, setSubmitError] = useState('')
  const [validationError, setValidationError] = useState('')

  const handleFinish = async (values: RevokeFormValues) => {
    const payload: PlatformOAuthGrantRevokeReq = {}
    const tenantID = (values.tenantID ?? '').trim()
    const personID = (values.personID ?? '').trim()
    const clientID = (values.clientID ?? '').trim()
    const resourceID = (values.resourceID ?? '').trim()
    if (tenantID) payload.tenantID = tenantID
    if (personID) payload.personID = personID
    if (clientID) payload.clientID = clientID
    if (resourceID) payload.resourceID = resourceID

    if (Object.keys(payload).length === 0) {
      setValidationError('至少填写一个撤销条件（租户 / 用户 / client_id / 资源），避免全量误撤')
      return
    }

    setValidationError('')
    setSubmitting(true)
    setSubmitError('')
    setResult(null)
    try {
      const resp = await revokePlatformOAuthGrants(payload)
      setResult(resp)
      message.success(`已提交兜底撤销：命中 ${resp?.revokedGrants ?? 0} 条授权`)
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : '兜底撤销失败，请重试')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <PageContainer
      title="兜底撤销"
      description="平台管理员的跨租户兜底撤销入口：按条件批量撤销授权与关联刷新族。至少填写一个条件，避免全量误撤。"
    >
      <Alert
        type="error"
        showIcon
        style={{ marginBottom: 16 }}
        message="高风险操作：写入审计，不可撤销"
        description="同一事务内把匹配的授权置为停用并撤销关联刷新族。已签发的访问令牌（离线 JWT）最迟在 exp 失效；操作者、条件、命中数与 requestID 将写入审计。"
      />

      <div style={{ maxWidth: 640 }}>
        <Form<RevokeFormValues> form={form} layout="vertical" onFinish={(values) => void handleFinish(values)}>
          <Form.Item name="tenantID" label="租户 ID" tooltip="留空表示不限租户（跨租户兜底）">
            <Input placeholder="如 t_chenxing（留空不限）" />
          </Form.Item>
          <Form.Item name="personID" label="用户 personID" tooltip="自然人 ID；留空不限">
            <Input placeholder="如 p_linxia（留空不限）" />
          </Form.Item>
          <Form.Item name="clientID" label="客户端 client_id" tooltip="预注册 client_id（application_client.code）或 CIMD URL；留空不限">
            <Input placeholder="如 ide_assistant 或 CIMD URL（留空不限）" />
          </Form.Item>
          <Form.Item name="resourceID" label="资源 ID" tooltip="iam_api_resource.id；留空不限">
            <Input placeholder="如 res_orders_mcp（留空不限）" />
          </Form.Item>
          <Button type="primary" danger htmlType="submit" icon={<RollbackOutlined />} loading={submitting}>
            执行兜底撤销
          </Button>
        </Form>

        {validationError ? (
          <Alert
            type="warning"
            showIcon
            style={{ marginTop: 16 }}
            message="请至少填写一个条件"
            description={validationError}
          />
        ) : null}

        {submitError ? (
          <Alert type="error" showIcon style={{ marginTop: 16 }} message="兜底撤销失败" description={submitError} />
        ) : null}

        {result ? (
          <Alert
            type="success"
            showIcon
            style={{ marginTop: 16 }}
            message="已提交兜底撤销"
            description={
              <div>
                命中并撤销 <strong>{result.revokedGrants}</strong> 条授权、<strong>{result.revokedRefreshTokens}</strong>{' '}
                个刷新令牌；已写入审计（操作者、条件、命中数、requestID）。
              </div>
            }
          />
        ) : null}
      </div>
    </PageContainer>
  )
}
