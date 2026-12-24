/**
 * 同意页测试夹具（仅测试用；对应的生产 mock `consentMock.ts` 已随 T15 去 mock 删除）。
 * 字段与 `ResourceConsentContext` / T7 `consentContext` JSON 同形。
 */
import type { ResourceConsentContext } from '../types'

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
export const CONSENT_FIRST: ResourceConsentContext = {
  consentToken: 'consent-first',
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
export const CONSENT_EXPAND: ResourceConsentContext = {
  consentToken: 'consent-expand',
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
