-- SPDX-License-Identifier: AGPL-3.0-only
--
-- wechat_miniapp 外部主体换取（POST /v1/auth/external/exchange）种子数据（服务账号 P0 版）。
--
-- 服务账号 P0 之后该入口只接受带 external:exchange scope 的机器令牌（不再接受 API Key）。
-- 调用方需要：
--   1) 一个 machine 服务账号（iam_user.user_type=machine）——机器令牌的 sub/user_id 归属主体；
--   2) 该服务账号在**内置 app-less API 资源** iam_exchange 上被授予 external:exchange scope
--      （iam_service_account_scope，逐 SA 显式授予；凭据自带不算授权）；
--   3) 该服务账号的一把 client_secret 凭据（iam_service_account_credential，库内只存 sha256 摘要）：
--      用 client_id=sa_<iam_user.id> + client_secret 到 /oidc/oauth/token 换机器 token
--      （resource=iam_exchange、scope=external:exchange），再带 Bearer 调 exchange 入口。
--
-- 用法：在全新库完成 POST /install/initialize 之后执行一次（Bootstrap 已写入 iam_exchange
-- 资源；已初始化旧库先跑 `make ensure-api-resources` 补齐）。把占位符替换为实际值：
--   <TENANT_ID>     —— openid 落地的固定租户（单租户）
--   <OP_ISSUER>     —— 本 OP issuer，须与 RP 的 iam.issuer 一致
--   <CLIENT_ID>     —— exchange 签发用的 OIDC 客户端编码（application_client.code，
--                      须满足 ClientCodePattern ^[a-z][a-z_]*$，如 om_server；
--                      须与 config oidc.externalExchange.clientID 一致）
--   <CLIENT_SECRET> —— 该服务账号 client_secret 的明文（只在创建时可知；勿落库/日志）
--
-- 推荐路径：在「租户管理 → 服务账号」创建 om_server 服务账号，详情「凭据」新建
-- client_secret 凭据、「API 权限」给 iam_exchange 授 external:exchange；并用
-- `make print-builtin-menus` 的清单确认 `service-account` 菜单存在。
-- 下面的 SQL 是同等效果的最小可执行样例（幂等，可重跑）。

BEGIN;

-- 1) 服务账号主体（om_server）：机器令牌归属主体（user_type=machine）。
DO $$
DECLARE
    v_sa_id varchar(36);
BEGIN
    SELECT id INTO v_sa_id FROM iam_user
     WHERE tenant_id = '<TENANT_ID>' AND user_type = 'machine' AND name = 'om_server' AND deleted_at IS NULL
     LIMIT 1;
    IF v_sa_id IS NULL THEN
        INSERT INTO iam_user (id, tenant_id, person_id, user_type, source, name, description, status, owner_type, created_by, updated_by, deleted_by)
        VALUES (gen_random_uuid()::text, '<TENANT_ID>', '', 'machine', 'manual', 'om_server',
                'om 调用 external/exchange 的服务账号', 'active', 'normal', '', '', '');
    END IF;
END $$;

-- 2) 授予 iam_exchange 的 external:exchange scope（逐 SA 显式授权；iam_exchange 是内置 app-less 资源）。
INSERT INTO iam_service_account_scope (id, tenant_id, service_account_id, resource_id, scope, created_by, updated_by)
SELECT gen_random_uuid()::text, '<TENANT_ID>', u.id, r.id, 'external:exchange', '', ''
  FROM iam_user u
  JOIN iam_api_resource r ON r.audience = 'iam_exchange' AND r.status = 'enable' AND r.deleted_at IS NULL
 WHERE u.tenant_id = '<TENANT_ID>' AND u.user_type = 'machine' AND u.name = 'om_server' AND u.deleted_at IS NULL
ON CONFLICT (tenant_id, service_account_id, resource_id, scope) DO NOTHING;

-- 3) 该服务账号的一把 client_secret 凭据（库内只存 sha256 摘要；<CLIENT_SECRET> 替换为随机明文）。
INSERT INTO iam_service_account_credential
    (id, tenant_id, service_account_id, name, credential_type, secret_hash, secret_prefix, public_key_jwk,
     key_algorithm, expires_at, created_at, updated_at, created_by, updated_by, deleted_by)
SELECT gen_random_uuid()::text, '<TENANT_ID>', u.id, 'om_server client_secret', 'client_secret',
       encode(sha256(convert_to('<CLIENT_SECRET>', 'UTF8')), 'hex'), left('<CLIENT_SECRET>', 8),
       '{}'::json, '', now() + interval '90 days', now(), now(), '', '', ''
  FROM iam_user u
 WHERE u.tenant_id = '<TENANT_ID>' AND u.user_type = 'machine' AND u.name = 'om_server' AND u.deleted_at IS NULL
   AND NOT EXISTS (
       SELECT 1 FROM iam_service_account_credential c
        WHERE c.service_account_id = u.id AND c.name = 'om_server client_secret' AND c.deleted_at IS NULL
   )
 LIMIT 1;

-- 4) exchange 签发用的 OIDC 客户端：仅用于取 AccessTokenTTL 与 client_id（issuer 必须等于本 OP issuer）。
--    服务账号 P0 已删除 application_client 的 client_credentials grant —— 这里 grant_types 置空；
--    它不再用于换 token（机器 token 走 /oidc/oauth/token 的 ServiceAccountTokenHandler）。
INSERT INTO iam_application_client (id, tenant_id, app_id, code, issuer, name, redirect_uris, post_logout_redirect_uris,
    back_channel_logout_uri, grant_types, response_types, token_endpoint_auth_method, allowed_origins, default_scopes,
    require_pkce, require_auth_time, access_token_ttl, status, source, created_by, updated_by, deleted_by)
VALUES (gen_random_uuid()::text, '<TENANT_ID>', '', '<CLIENT_ID>', '<OP_ISSUER>', 'om server',
    '[]', '[]', '', '[]', '[]', 'client_secret_basic', '[]', '["openid"]',
    'disable', 'disable', 7200, 'enable', 'first_party', '', '', '')
ON CONFLICT DO NOTHING;

-- 5) wechat_miniapp connector（protocol=external）：provider 复用为 issuer 标识，
--    default_tenant_id 固定租户，allow_auto_create_user=enable（自动开户会建 person+租户成员行）。
INSERT INTO iam_connector (id, default_tenant_id, name, display_name, protocol, provider, status,
    allow_auto_create_user, sync_profile, enable_token_storage, config, claim_mapping, domain_policy,
    created_by, updated_by, deleted_by)
SELECT gen_random_uuid()::text, '<TENANT_ID>', 'wechat_miniapp', '微信小程序', 'external', 'wechat_miniapp', 'enable',
    'enable', 'disable', 'disable', '{}'::json, '{}'::json, '{}'::json, '', '', ''
WHERE NOT EXISTS (
    SELECT 1 FROM iam_connector c
     WHERE c.default_tenant_id = '<TENANT_ID>' AND c.protocol = 'external' AND c.provider = 'wechat_miniapp' AND c.deleted_at IS NULL
);

COMMIT;
