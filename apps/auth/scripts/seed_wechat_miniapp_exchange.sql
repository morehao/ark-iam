-- SPDX-License-Identifier: AGPL-3.0-only
--
-- wechat_miniapp 外部主体换取（POST /v1/auth/external/exchange）种子数据。
--
-- 用法：在 ark-iam 库（iam）首次初始化（POST /install/initialize 建好租户）之后，
-- 按本机实际值替换占位符后执行一次：
--   <TENANT_ID>   —— openid 落地的固定租户（单租户，见设计 §10 D6）
--   <OP_ISSUER>   —— 本 OP issuer，须与 RP(om) 的 iam.issuer 一致（如 http://localhost:8081/oidc）
--   <CLIENT_ID>   —— exchange 签发用的 OIDC 客户端编码（application_client.code，
--                   须满足 ClientCodePattern ^[a-z][a-z_]*$，如 om_server）
--   <AUDIENCE>    —— RP(om) 验签期望的 audience（如 om.api）；配置进 apps/auth oidc.externalExchange.audiences
--
-- 幂等：以 (issuer, code) 与 connector.provider 认行，重复执行前先按需删除或用 ON CONFLICT。

BEGIN;

-- 1) 机器主体（om_server 服务账号）：external/exchange 的 API Key 归属主体，
--    必须是目标租户下的 machine 用户（服务端据此判定「被授予 external:exchange」）。
INSERT INTO iam_user (id, tenant_id, person_id, user_type, source, name, description, status, owner_type, created_by, updated_by, deleted_by)
VALUES (gen_random_uuid()::text, '<TENANT_ID>', '', 'machine', 'manual', 'om_server',
        'om 调用 external/exchange 的服务账号', 'active', 'normal', '', '', '')
ON CONFLICT (id) DO NOTHING;

-- 2) exchange 签发用的 OIDC 客户端（application_client）：仅用于取 AccessTokenTTL 与 client_id，
--    issuer 必须等于本 OP issuer（GetClientByClientID 按 (issuer, code) 定位）。
--    注意：app_id 刻意留空 —— 该 client 是系统签发用的「非业务应用」客户端，exchange 签发时
--    以 SystemIssued 标记豁免应用准入门禁（见 oidcop.appAccessTokenGate），因此即便开启
--    oidc.enforceAppAccess 也不影响本入口（不会因「client 未绑定应用」拒绝签发）。
INSERT INTO iam_application_client (id, tenant_id, app_id, code, issuer, name, redirect_uris, post_logout_redirect_uris,
    back_channel_logout_uri, grant_types, response_types, token_endpoint_auth_method, allowed_origins, default_scopes,
    require_pkce, require_auth_time, access_token_ttl, status, source, created_by, updated_by, deleted_by)
VALUES (gen_random_uuid()::text, '<TENANT_ID>', '', '<CLIENT_ID>', '<OP_ISSUER>', 'om server',
    '[]', '[]', '', '["client_credentials"]', '[]', 'client_secret_basic', '[]', '["openid"]',
    'disable', 'disable', 7200, 'enable', 'first_party', '', '', '')
ON CONFLICT DO NOTHING;

-- 3) wechat_miniapp connector：protocol=external，provider 复用为 issuer 标识，
--    default_tenant_id 固定租户，allow_auto_create_user=enable（自动开户会建 person+租户成员行）。
INSERT INTO iam_connector (id, default_tenant_id, name, display_name, protocol, provider, status,
    allow_auto_create_user, sync_profile, enable_token_storage, config, claim_mapping, domain_policy,
    created_by, updated_by, deleted_by)
VALUES (gen_random_uuid()::text, '<TENANT_ID>', 'wechat_miniapp', '微信小程序', 'external', 'wechat_miniapp', 'enable',
    'enable', 'disable', 'disable', '{}'::json, '{}'::json, '{}'::json, '', '', '')
ON CONFLICT DO NOTHING;

COMMIT;
