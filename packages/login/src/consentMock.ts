/**
 * 同意页 T5 mock 数据（仅演示布局与交互；T15 接入 `/oauth/resource/consent` 真实数据后删除）。
 *
 * 覆盖 V2 要求的三种形态：首次同意 / 新增权限再确认 / 错误态（由 consentApi 按 `?demo=` 切换）。
 * 文案与字段对齐 `@ark-iam/types/src/mcpAuth.ts` 的 `ResourceConsentContext`。
 */
import type { ResourceConsentContext } from './types'

const baseClient = {
  clientID: 'https://claude.ai/oauth/mcp-client.json',
  clientKind: 'cimd' as const,
  clientName: 'Claude Desktop',
  clientSource: 'claude.ai',
}

const baseSubject = {
  tenantID: 't_chenxing',
  tenantName: '晨星科技',
  personID: 'p_linxia',
  personName: '林夏',
  personAccount: 'linxia@chenxing.example.com',
}

const baseResource = {
  resourceID: 'res_orders_mcp',
  resourceName: '订单服务 MCP',
  resourceURI: 'https://orders.example.com/mcp',
  resourceOwner: '订单中心 · 晨星科技',
  resourceDescription: '订单中心对外开放的 MCP 工具集，供第三方客户端读写订单。',
  resourceLogoURL: '',
  resourceTermsURL: 'https://orders.example.com/terms',
  resourcePrivacyURL: 'https://orders.example.com/privacy',
}

/** 首次同意：仅请求 orders:read；orders:write / orders:export 置灰展示为「未请求」。 */
export const MOCK_CONSENT_FIRST: ResourceConsentContext = {
  consentToken: 'demo-consent-first',
  ...baseClient,
  ...baseSubject,
  ...baseResource,
  scopes: [
    { code: 'orders:read', name: '读取订单', description: '查看订单列表与明细（只读）', requested: true, alreadyGranted: false },
    { code: 'orders:write', name: '修改订单', description: '创建、修改、取消订单', requested: false, alreadyGranted: false },
    { code: 'orders:export', name: '导出订单', description: '导出订单对账文件（已停用）', requested: false, alreadyGranted: false },
  ],
  mode: 'first',
}

/** 新增权限再确认：已授权 orders:read（已授权），新增 orders:write 与 offline_access。 */
export const MOCK_CONSENT_EXPAND: ResourceConsentContext = {
  consentToken: 'demo-consent-expand',
  ...baseClient,
  ...baseSubject,
  ...baseResource,
  scopes: [
    { code: 'orders:read', name: '读取订单', description: '查看订单列表与明细（只读）', requested: true, alreadyGranted: true },
    { code: 'orders:write', name: '修改订单', description: '创建、修改、取消订单', requested: true, alreadyGranted: false },
    { code: 'orders:export', name: '导出订单', description: '导出订单对账文件（已停用）', requested: false, alreadyGranted: false },
    {
      code: 'offline_access',
      name: '长期访问（离线刷新）',
      description: '客户端可在你不在线时用刷新令牌继续访问该资源',
      requested: true,
      alreadyGranted: false,
    },
  ],
  mode: 'expand',
}
