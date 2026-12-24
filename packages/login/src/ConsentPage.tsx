/**
 * 资源委托授权同意页（独立入口 `/oauth/resource/consent`，V2 §登录与同意）。
 *
 * 覆盖状态：首次同意 / 新增权限再确认（已授权 + 新增）/ 同意成功 / 拒绝 / 加载错误 / 提交错误。
 * 约束：
 * - 页面只展示服务端授权事务快照，只提交 approve / deny 决定，**不能传 scope / client / tenant**；
 * - 文案不体现 MCP 关键字（顶栏「Ark IAM · 授权确认」），复用 `@ark-iam/ui` 的 brand / tokens；
 * - 不依赖路由 / Provider，可独立挂载（login-web 路由或服务端直出均可）；
 * - 同意入口与旧 `/oidc` 的宽 CORS 逻辑隔离由服务端保证（独立路由 + 严格 CORS），本页不做跨域调用；
 * - 页面 URL 为 `/login/consent`（T13 将 ConsentURL 指向它），上下文/决定走同源 JSON API
 *   `/oauth/resource/consent`（?consent_token=）。本页不读取/提交 scope / client / tenant。
 */
import { useCallback, useEffect, useState } from 'react'
import type { ReactNode } from 'react'
import { Alert, Avatar, Button, Card, Divider, Spin, Tag, Typography } from 'antd'
import {
  ApiOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  LockOutlined,
  SafetyCertificateOutlined,
  TeamOutlined,
} from '@ant-design/icons'
import { brand, tokens } from '@ark-iam/ui'
import { getResourceConsentContext, submitResourceConsent } from './consentApi'
import type {
  ResourceConsentContext,
  ResourceConsentDecision,
  ResourceConsentMode,
  ResourceConsentScopeItem,
  ResourceConsentSubmitReq,
  ResourceConsentSubmitResp,
} from './types'

const { Title, Paragraph } = Typography

export interface ConsentPageProps {
  /** 加载同意上下文；默认走 consentApi（同源 GET `?consent_token=`）。测试可注入。 */
  loadContext?: () => Promise<ResourceConsentContext>
  /** 提交同意 / 拒绝；默认走 consentApi（同源 POST `{consentToken, decision}`）。测试可注入。 */
  submitDecision?: (req: ResourceConsentSubmitReq) => Promise<ResourceConsentSubmitResp>
  /** 拿到 continueURL 后的跳转；默认整页 `window.location.assign`。测试可注入。 */
  onContinue?: (continueURL: string) => void
}

type DecisionState = 'idle' | 'approved' | 'denied'

/** 仅放行 http(s) 外链（同意页品牌字段来自资源 owner；防 javascript:/data: 链接注入）。 */
function safeHttpURL(value: string): string | null {
  const raw = (value ?? '').trim()
  if (!raw) return null
  try {
    const u = new URL(raw)
    return u.protocol === 'http:' || u.protocol === 'https:' ? raw : null
  } catch {
    return null
  }
}

function InfoRow({ icon, label, children }: { icon: ReactNode; label: string; children: ReactNode }) {
  return (
    <div style={{ display: 'flex', gap: 12, alignItems: 'flex-start', padding: '8px 0' }}>
      <span style={{ color: tokens.textTertiary, fontSize: 16, marginTop: 1 }}>{icon}</span>
      <div style={{ minWidth: 0, flex: 1 }}>
        <div style={{ fontSize: 12, color: tokens.textTertiary, lineHeight: 1.4 }}>{label}</div>
        <div style={{ fontSize: 14, color: tokens.text, lineHeight: 1.5, wordBreak: 'break-all' }}>{children}</div>
      </div>
    </div>
  )
}

function ScopeRow({ scope, mode }: { scope: ResourceConsentScopeItem; mode: ResourceConsentMode }) {
  const dimmed = !scope.requested
  return (
    <div
      style={{
        display: 'flex',
        alignItems: 'flex-start',
        gap: 12,
        padding: '10px 0',
        borderBottom: `1px solid ${tokens.border}`,
        opacity: dimmed ? 0.55 : 1,
      }}
    >
      <CheckCircleOutlined
        style={{ color: scope.requested ? tokens.success : tokens.textTertiary, fontSize: 16, marginTop: 2 }}
      />
      <div style={{ flex: 1, minWidth: 0 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          <span style={{ fontWeight: 600, fontSize: 14, color: tokens.text }}>{scope.name}</span>
          <code style={{ fontSize: 12, color: tokens.textSecondary }}>{scope.code}</code>
          {mode === 'expand' && scope.requested && scope.alreadyGranted ? (
            <Tag style={{ marginInlineEnd: 0 }}>已授权</Tag>
          ) : null}
          {mode === 'expand' && scope.requested && !scope.alreadyGranted ? (
            <Tag color="warning" style={{ marginInlineEnd: 0 }}>
              新增
            </Tag>
          ) : null}
          {!scope.requested ? <Tag style={{ marginInlineEnd: 0 }}>未请求</Tag> : null}
        </div>
        <div style={{ fontSize: 13, color: tokens.textSecondary, marginTop: 2 }}>{scope.description}</div>
      </div>
    </div>
  )
}

/** 同意页外框：渐变浅底 + 居中单卡 + 顶栏「Ark IAM · 授权确认」+ 底部隔离声明。 */
function Shell({ children }: { children: ReactNode }) {
  return (
    <div
      style={{
        minHeight: '100vh',
        background: brand.gradientSoft,
        display: 'flex',
        alignItems: 'flex-start',
        justifyContent: 'center',
        padding: '48px 20px 80px',
      }}
    >
      <div style={{ width: '100%', maxWidth: 560 }}>
        <div style={{ textAlign: 'center', marginBottom: 20 }}>
          <div
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              gap: 8,
              color: tokens.textSecondary,
              fontSize: 13,
            }}
          >
            <SafetyCertificateOutlined style={{ color: tokens.primary, fontSize: 18 }} />
            Ark IAM · 授权确认
          </div>
        </div>
        {children}
        <div style={{ textAlign: 'center', marginTop: 16, fontSize: 12, color: tokens.textTertiary, lineHeight: 1.7 }}>
          由 ark-iam 授权服务器提供 · 同意按租户与资源隔离，跨租户需重新同意
        </div>
      </div>
    </div>
  )
}

export function ConsentPage({
  loadContext = getResourceConsentContext,
  submitDecision = submitResourceConsent,
  onContinue,
}: ConsentPageProps) {
  const [ctx, setCtx] = useState<ResourceConsentContext | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [decision, setDecision] = useState<DecisionState>('idle')
  const [submitting, setSubmitting] = useState<ResourceConsentDecision | null>(null)
  const [submitError, setSubmitError] = useState('')

  const load = useCallback(async () => {
    setLoading(true)
    setLoadError('')
    setSubmitError('')
    setDecision('idle')
    setCtx(null)
    try {
      setCtx(await loadContext())
    } catch (err) {
      setLoadError(err instanceof Error && err.message ? err.message : '无法加载授权请求，请重新从客户端发起授权。')
    } finally {
      setLoading(false)
    }
  }, [loadContext])

  // 首次挂载加载一次；后续错误态点「重试」再手动触发。
  useEffect(() => {
    void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const handleSubmit = async (next: ResourceConsentDecision) => {
    if (!ctx || submitting) return
    setSubmitting(next)
    setSubmitError('')
    try {
      const resp = await submitDecision({ consentToken: ctx.consentToken, decision: next })
      setDecision(next === 'approve' ? 'approved' : 'denied')
      const target = (resp?.continueURL ?? '').trim()
      if (target) {
        if (onContinue) onContinue(target)
        else window.location.assign(target)
      }
    } catch (err) {
      setSubmitError(err instanceof Error && err.message ? err.message : '提交失败，请重试。')
    } finally {
      setSubmitting(null)
    }
  }

  if (loading) {
    return (
      <Shell>
        <Card style={{ borderRadius: 12 }} styles={{ body: { padding: 48, textAlign: 'center' } }}>
          <Spin size="large" />
          <div style={{ marginTop: 16, color: tokens.textSecondary, fontSize: 13 }}>正在加载授权请求…</div>
        </Card>
      </Shell>
    )
  }

  if (loadError || !ctx) {
    return (
      <Shell>
        <Card style={{ borderRadius: 12 }} styles={{ body: { padding: 28 } }}>
          <Alert
            type="error"
            showIcon
            message="无法继续本次授权"
            description={loadError || '授权请求不存在或已过期，请返回客户端重新发起授权。'}
          />
          <div style={{ marginTop: 16, display: 'flex', gap: 12, alignItems: 'center', flexWrap: 'wrap' }}>
            <Button type="primary" onClick={() => void load()}>
              重试
            </Button>
            <span style={{ color: tokens.textTertiary, fontSize: 12 }}>
              若多次失败，请返回发起授权的客户端重新发起；不要重复刷新已失效的授权请求。
            </span>
          </div>
        </Card>
      </Shell>
    )
  }

  if (decision !== 'idle') {
    const approved = decision === 'approved'
    return (
      <Shell>
        <Card style={{ borderRadius: 12 }} styles={{ body: { padding: 28 } }}>
          <div style={{ textAlign: 'center', padding: '24px 0' }}>
            {approved ? (
              <CheckCircleOutlined style={{ fontSize: 44, color: tokens.success }} />
            ) : (
              <CloseCircleOutlined style={{ fontSize: 44, color: tokens.textTertiary }} />
            )}
            <Title level={4} style={{ marginTop: 16 }}>
              {approved ? '已同意授权' : '已拒绝本次授权'}
            </Title>
            <Paragraph style={{ color: tokens.textSecondary }}>
              {approved
                ? `正在把授权结果交回 ${ctx.clientName}，请稍候…`
                : `不会向 ${ctx.clientName} 签发任何授权码，也不会写入同意记录。`}
            </Paragraph>
            <Button onClick={() => setDecision('idle')}>返回同意页</Button>
          </div>
        </Card>
      </Shell>
    )
  }

  const requestedScopes = ctx.scopes.filter((s) => s.requested)
  const logoURL = safeHttpURL(ctx.resourceLogoURL)
  const termsURL = safeHttpURL(ctx.resourceTermsURL)
  const privacyURL = safeHttpURL(ctx.resourcePrivacyURL)

  return (
    <Shell>
      <Card style={{ borderRadius: 12 }} styles={{ body: { padding: 28 } }}>
        <Title level={3} style={{ margin: '0 0 6px', fontSize: 22 }}>
          {ctx.mode === 'expand' ? '授权范围有变化，请重新确认' : '是否允许该客户端访问你的数据？'}
        </Title>
        <Paragraph style={{ margin: 0, color: tokens.textSecondary, fontSize: 14 }}>
          <strong style={{ color: tokens.text }}>{ctx.clientName}</strong> 正在请求使用你的{' '}
          <strong style={{ color: tokens.text }}>{ctx.tenantName}</strong> 账号身份，访问{' '}
          <strong style={{ color: tokens.text }}>{ctx.resourceName}</strong>。
        </Paragraph>

        <Divider style={{ margin: '16px 0 8px' }} />

        <InfoRow icon={<ApiOutlined />} label="客户端来源">
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <span style={{ fontWeight: 600 }}>{ctx.clientName}</span>
            {ctx.clientKind === 'cimd' ? (
              <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                CIMD 自声明
              </Tag>
            ) : (
              <Tag color="purple" style={{ marginInlineEnd: 0 }}>
                预注册客户端
              </Tag>
            )}
          </div>
          <div
            style={{
              fontSize: 12,
              color: tokens.textSecondary,
              fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
            }}
          >
            {ctx.clientSource}
          </div>
        </InfoRow>

        <InfoRow icon={<TeamOutlined />} label="使用的租户">
          <span style={{ fontWeight: 600 }}>{ctx.tenantName}</span>
          <span style={{ color: tokens.textTertiary, fontSize: 12, marginLeft: 8 }}>
            （{ctx.personName} · {ctx.personAccount}）
          </span>
        </InfoRow>

        <InfoRow icon={<LockOutlined />} label="将获得的资源">
          <div style={{ display: 'flex', gap: 10, alignItems: 'flex-start' }}>
            <Avatar
              shape="square"
              size={40}
              src={logoURL || undefined}
              icon={<ApiOutlined />}
              style={{ background: tokens.primarySoft, color: tokens.primary, flexShrink: 0 }}
            />
            <div style={{ minWidth: 0 }}>
              <div style={{ fontWeight: 600 }}>{ctx.resourceName}</div>
              {ctx.resourceDescription ? (
                <div style={{ fontSize: 13, color: tokens.textSecondary, marginTop: 2 }}>{ctx.resourceDescription}</div>
              ) : null}
              <code style={{ fontSize: 12, color: tokens.textSecondary, wordBreak: 'break-all' }}>{ctx.resourceURI}</code>
              <div style={{ fontSize: 12, color: tokens.textTertiary }}>归属：{ctx.resourceOwner}</div>
              {(termsURL || privacyURL) && (
                <div style={{ fontSize: 12, color: tokens.textTertiary, marginTop: 2 }}>
                  {termsURL ? (
                    <a href={termsURL} target="_blank" rel="noreferrer" style={{ color: tokens.primary }}>
                      资源方使用条款
                    </a>
                  ) : null}
                  {termsURL && privacyURL ? ' · ' : null}
                  {privacyURL ? (
                    <a href={privacyURL} target="_blank" rel="noreferrer" style={{ color: tokens.primary }}>
                      隐私政策
                    </a>
                  ) : null}
                </div>
              )}
            </div>
          </div>
        </InfoRow>

        <Divider style={{ margin: '8px 0 4px' }} />

        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'baseline', gap: 12 }}>
          <span style={{ fontWeight: 600, fontSize: 14 }}>请求的权限</span>
          <span style={{ fontSize: 12, color: tokens.textTertiary }}>
            仅授予本次请求的范围（{requestedScopes.length} 项）；未请求项不生效
          </span>
        </div>

        <div style={{ marginTop: 4 }}>
          {ctx.scopes.map((scope) => (
            <ScopeRow key={scope.code} scope={scope} mode={ctx.mode} />
          ))}
        </div>

        {requestedScopes.length === 0 ? (
          <Alert
            type="warning"
            showIcon
            style={{ marginTop: 12 }}
            message="本次授权请求未包含任何权限"
            description="客户端没有请求任何可授予的权限范围；同意不会使该客户端获得资源访问能力。"
          />
        ) : null}

        {ctx.mode === 'expand' ? (
          <Alert
            type="info"
            showIcon
            style={{ marginTop: 12, padding: '6px 12px' }}
            message="本次请求包含新增权限，同意后将以新的同意范围覆盖原授权；拒绝则原授权保持不变。"
          />
        ) : null}

        {submitError ? (
          <Alert
            type="error"
            showIcon
            style={{ marginTop: 12 }}
            message="提交失败，请重试"
            description={submitError}
          />
        ) : null}

        <div style={{ display: 'flex', gap: 12, marginTop: 24 }}>
          <Button
            block
            size="large"
            loading={submitting === 'deny'}
            disabled={submitting !== null}
            onClick={() => void handleSubmit('deny')}
          >
            拒绝
          </Button>
          <Button
            type="primary"
            block
            size="large"
            loading={submitting === 'approve'}
            disabled={submitting !== null}
            onClick={() => void handleSubmit('approve')}
          >
            同意并继续
          </Button>
        </div>

        <div
          style={{ marginTop: 14, fontSize: 12, color: tokens.textTertiary, textAlign: 'center', lineHeight: 1.7 }}
        >
          同意后，该客户端仅能使用上述资源与权限；可随时在「个人中心 → 我的授权」查看或撤销。
        </div>
      </Card>
    </Shell>
  )
}
