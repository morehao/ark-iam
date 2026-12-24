import { Alert, Descriptions, Drawer, Space } from 'antd'
import { tokens } from '@ark-iam/ui'

/**
 * 服务账号「资源权限」Tab 的「接入方式」只读抽屉（UI 设计 §4 / P3）。
 *
 * 三步：取得 client 凭据 → 用 client_credentials 换 access token → 带 Bearer 调资源。
 * 只说明接入方式与关键 claims，不暴露可操作的状态；写操作仍在「凭据」Tab / 资源权限 Tab。
 */
export default function AccessGuideDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Drawer title="服务账号接入 MCP 资源" width={680} open={open} onClose={onClose} destroyOnClose>
      <Space direction="vertical" size={14} style={{ width: '100%' }}>
        <div style={{ fontSize: 14, lineHeight: 1.7 }}>
          服务账号用 <b>OAuth 2.0 Client Credentials</b> 访问已获授 scope 的 MCP 资源。不需要用户同意；权限由管理员在「资源权限」中授予。
        </div>
        <Alert
          type="info"
          showIcon
          message="1 · 取得 client 凭据"
          description="「凭据」Tab 新建凭据：client_id = sa_<id>。推荐 private_key_jwt（登记公钥）；client_secret 按客户端登记允许。凭据可到期、轮换、撤销。"
        />
        <div
          style={{
            background: tokens.codeBg,
            border: `1px solid ${tokens.border}`,
            borderRadius: tokens.radiusLg,
            padding: 14,
          }}
        >
          <div style={{ fontSize: 12, color: tokens.textSecondary, marginBottom: 6 }}>2 · 用凭据换 access token</div>
          <pre style={{ margin: 0, fontSize: 12, lineHeight: 1.7, overflow: 'auto' }}>
            {`POST https://iam.example.com/oidc/oauth/token
Content-Type: application/x-www-form-urlencoded

grant_type=client_credentials
&client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer
&client_assertion=<private_key_jwt>
&resource=https%3A%2F%2Fmcp.orders.example.com%2Fmcp
&scope=orders%3Aread`}
          </pre>
        </div>
        <div
          style={{
            background: tokens.codeBg,
            border: `1px solid ${tokens.border}`,
            borderRadius: tokens.radiusLg,
            padding: 14,
          }}
        >
          <div style={{ fontSize: 12, color: tokens.textSecondary, marginBottom: 6 }}>3 · 带着 access token 调 MCP 资源</div>
          <pre style={{ margin: 0, fontSize: 12, lineHeight: 1.7 }}>
            {`POST /mcp HTTP/1.1
Authorization: Bearer <access_token>
Content-Type: application/json`}
          </pre>
        </div>
        <Descriptions size="small" column={2} bordered>
          <Descriptions.Item label="token_profile">resource_client_credentials</Descriptions.Item>
          <Descriptions.Item label="aud">唯一 = 资源规范 URI</Descriptions.Item>
          <Descriptions.Item label="sub">sa:&lt;服务账号 ID&gt;</Descriptions.Item>
          <Descriptions.Item label="有效期">exp-iat ≤ 900 秒</Descriptions.Item>
          <Descriptions.Item label="refresh_token">无（凭据可重新认证换新）</Descriptions.Item>
          <Descriptions.Item label="typ">at+jwt</Descriptions.Item>
        </Descriptions>
        <div style={{ color: tokens.textSecondary, fontSize: 12 }}>
          停用服务账号、撤销凭据或收回 scope 后，新令牌请求立即被拒；已签发令牌最长 15 分钟后失效。
        </div>
      </Space>
    </Drawer>
  )
}
