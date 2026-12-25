package oidcop

import (
	"context"
	"encoding/base64"
	"strings"

	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/glog"
)

// cimdRefreshTokenMarker 是旧 OIDC 下 CIMD URL 客户端签发的 refresh token 自描述后缀。
//
// 为什么需要：iam_refresh_token.application_client_id 是 varchar(36) 的绑定
// application_client 主键，无法保存 URL client_id（最长 512）；而刷新请求按
// client_id=URL 认证，zitadel 严格校验「认证客户端 ID == refresh token 记录的客户端 ID」。
// 不改表结构的前提下，把 URL client_id 以 base64url 后缀编码进不透明 refresh token 值本身
// （token 入库仍是整串的 SHA-256 摘要）：客户端篡改后缀会导致摘要不匹配 → 拒绝；服务端在
// 刷新 / 撤销时从中还原 URL，并再次核对 policy 绑定，失败即拒（fail-closed）。
// 已注册客户端 / 旧 refresh token 不带该后缀，行为不变。
const cimdRefreshTokenMarker = "~cimd~"

// cimdBinding 是一次旧 OIDC CIMD 策略解析的结果（policy + 绑定 client + CIMD 文档 + 交集策略）。
type cimdBinding struct {
	// Policy 是命中的 iam_oauth_cimd_policy 行（enabled）。
	Policy *model.OAuthCIMDPolicyEntity
	// Bound 是策略绑定的既有 application_client 行（原始策略来源）。
	Bound *model.ApplicationClientEntity
	// Document 是共享 oauthclient 解析并校验过的 CIMD 文档。
	Document *oauthclient.Document
	// Effective 是按绑定策略 ∩ CIMD 元数据收敛后的有效客户端实体：
	//   - Code = URL client_id（对外身份仍是 URL）；ID / AppID / TenantID / TTL /
	//     BackChannelLogoutURI 等取绑定行；RedirectURIs / GrantTypes / ResponseTypes /
	//     DefaultScopes 为交集；TokenEndpointAuthMethod=none、RequirePKCE=enable。
	Effective *model.ApplicationClientEntity
	// EffectiveScopes 是最终允许的 scope 集合（按稳定顺序）。
	EffectiveScopes []string
}

// cimdStandardScopes 是旧 OIDC 客户端默认允许的标准 scope（与 OIDCClient.IsScopeAllowed
// 的既有语义一致：除 DefaultScopes 外，openid/profile/email/phone 始终可选）。
// CIMD 下仍须再与 CIMD 文档声明的 scope 取交集。
var cimdStandardScopes = []string{
	model.ScopeOpenID, model.ScopeProfile, model.ScopeEmail, model.ScopePhone,
}

func cimdUnauthorized(desc string) error {
	return oidc.ErrUnauthorizedClient().WithDescription("%s", desc)
}

// resolveCIMDBinding 解析 URL client_id 的旧 OIDC CIMD 策略绑定。
//
// 规则（V2 §CIMD 共享解析 / §客户端）：
//   - 只在**平台 issuer** 生效（自定义域 issuer 不发布 CIMD 能力）；issuer 取请求 issuer，
//     空时回退静态平台 issuer；与静态平台 issuer 不一致 → 拒绝；
//   - iam_oauth_cimd_policy：未软删（DAO 自动过滤）、status=enable；无行 / 停用 → 拒绝；
//   - 绑定的 application_client：status=enable、issuer=平台 issuer、tenant/app 归属合规
//     （TenantID/AppID 非空，绑定应用存在且 OwnerTenantID == 绑定 client 的 TenantID）；
//   - CIMD 文档：由共享 oauthclient.Resolver 解析（公网 HTTPS、信任域 purpose=cimd、
//     缓存、SSRF 防护、失败即拒）；
//   - 交集：redirect_uris、grant_types、response_types、allowed scopes（绑定的 DefaultScopes
//     ∪ 标准 scope，再与文档 scope 取交集）不得超出任一方；空交集 / 缺 code 能力 → 拒绝；
//   - token_endpoint_auth_method 固定 none、强制 PKCE S256（由 client 与 CreateAuthRequest 落实）。
func (s *PersistentStore) resolveCIMDBinding(ctx context.Context, clientID string) (*cimdBinding, error) {
	if !oauthclient.IsCIMDClientID(clientID) {
		return nil, nil
	}
	if s.cimdResolver == nil {
		return nil, cimdUnauthorized("CIMD resolver is not configured")
	}
	issuer := requestIssuer(ctx)
	if issuer == "" {
		issuer = s.issuer
	}
	if issuer == "" || (s.issuer != "" && issuer != s.issuer) {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] CIMD only allowed on platform issuer, clientID:%s, requestIssuer:%s, platformIssuer:%s", clientID, issuer, s.issuer)
		return nil, cimdUnauthorized("CIMD is only available on the platform issuer")
	}

	policyDao := dao.NewOAuthCIMDPolicyDao(s.extraDaoOpts()...)
	policy, err := policyDao.GetByClientID(dbclient.CrossTenantContext(ctx), clientID)
	if err != nil {
		glog.Errorf(ctx, "[oidcop.resolveCIMDBinding] load cimd policy fail, clientID:%s, err:%v", clientID, err)
		return nil, err
	}
	if policy == nil || policy.Status != model.OAuthCIMDPolicyStatusEnable {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] no enabled CIMD policy, reject, clientID:%s", clientID)
		return nil, cimdUnauthorized("no enabled CIMD policy binding for this client_id")
	}

	bound, err := s.applicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), policy.ApplicationClientID)
	if err != nil {
		glog.Errorf(ctx, "[oidcop.resolveCIMDBinding] load bound application_client fail, clientID:%s, policyID:%s, boundClientID:%s, err:%v", clientID, policy.ID, policy.ApplicationClientID, err)
		return nil, err
	}
	if bound == nil || bound.ID == "" {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] bound application_client not found, clientID:%s, policyID:%s, boundClientID:%s", clientID, policy.ID, policy.ApplicationClientID)
		return nil, cimdUnauthorized("CIMD policy bound application_client not found")
	}
	if bound.Status != model.ApplicationClientStatusEnable {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] bound application_client disabled, clientID:%s, policyID:%s, boundClientID:%s", clientID, policy.ID, bound.ID)
		return nil, cimdUnauthorized("CIMD policy bound application_client is disabled")
	}
	if bound.Issuer != issuer {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] bound client issuer mismatch, clientID:%s, boundClientID:%s, boundIssuer:%s, want:%s", clientID, bound.ID, bound.Issuer, issuer)
		return nil, cimdUnauthorized("CIMD policy bound application_client does not belong to the platform issuer")
	}
	if bound.TenantID == "" || bound.AppID == "" {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] bound client missing tenant/app, clientID:%s, boundClientID:%s", clientID, bound.ID)
		return nil, cimdUnauthorized("CIMD policy bound application_client has no tenant/app ownership")
	}
	app, err := dao.NewApplicationDao(s.extraDaoOpts()...).GetByID(dbclient.CrossTenantContext(ctx), bound.AppID)
	if err != nil {
		glog.Errorf(ctx, "[oidcop.resolveCIMDBinding] load bound application fail, clientID:%s, appID:%s, err:%v", clientID, bound.AppID, err)
		return nil, err
	}
	if app == nil || app.ID == "" || app.OwnerTenantID == "" || app.OwnerTenantID != bound.TenantID {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] bound client/app tenant ownership invalid, clientID:%s, boundClientID:%s, tenantID:%s, appID:%s", clientID, bound.ID, bound.TenantID, bound.AppID)
		return nil, cimdUnauthorized("CIMD policy bound application_client has invalid tenant/app ownership")
	}

	doc, err := s.cimdResolver.Resolve(ctx, clientID)
	if err != nil {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] CIMD document resolve failed, clientID:%s, policyID:%s, boundClientID:%s, err:%v", clientID, policy.ID, bound.ID, err)
		return nil, cimdUnauthorized("client metadata document could not be resolved")
	}
	eff, effScopes, interErr := intersectCIMDPolicy(bound, doc)
	if interErr != nil {
		glog.Warnf(ctx, "[oidcop.resolveCIMDBinding] CIMD policy intersection failed, clientID:%s, policyID:%s, boundClientID:%s, err:%v", clientID, policy.ID, bound.ID, interErr)
		return nil, cimdUnauthorized(interErr.Error())
	}
	glog.Infof(ctx, "[oidcop.resolveCIMD] resolved old OIDC CIMD client, clientID:%s, policyID:%s, boundClientID:%s, boundCode:%s, tenantID:%s, appID:%s",
		clientID, policy.ID, bound.ID, bound.Code, eff.TenantID, eff.AppID)
	return &cimdBinding{
		Policy:          policy,
		Bound:           bound,
		Document:        doc,
		Effective:       eff,
		EffectiveScopes: effScopes,
	}, nil
}

// intersectCIMDPolicy 计算「绑定 application_client 策略 ∩ CIMD 元数据声明」的有效客户端实体。
// 返回的错误是业务拒绝原因（调用方包成 unauthorized_client）。
func intersectCIMDPolicy(bound *model.ApplicationClientEntity, doc *oauthclient.Document) (*model.ApplicationClientEntity, []string, error) {
	if bound == nil || doc == nil {
		return nil, nil, errText("missing binding or document")
	}
	meta := doc.Metadata

	// redirect_uris：绑定列表顺序中、同时被 CIMD 文档声明的项（精确字符串交集）。
	docRedirects := make(map[string]struct{}, len(meta.RedirectURIs))
	for _, r := range meta.RedirectURIs {
		docRedirects[r] = struct{}{}
	}
	redirects := make(model.RedirectURIList, 0, len(bound.RedirectURIs))
	for _, r := range bound.RedirectURIs {
		if _, ok := docRedirects[r]; ok {
			redirects = append(redirects, r)
		}
	}
	if len(redirects) == 0 {
		return nil, nil, errText("no redirect_uri in common between CIMD document and bound client")
	}

	// grant_types：绑定 ∩ 文档；仅保留旧 OIDC 支持的 authorization_code / refresh_token。
	docGrants := make(map[model.GrantType]struct{}, len(meta.GrantTypes))
	for _, g := range meta.GrantTypes {
		docGrants[g] = struct{}{}
	}
	grants := make(model.GrantTypeList, 0, 2)
	hasAuthCode := false
	for _, g := range bound.GrantTypes {
		if g != model.GrantTypeAuthorizationCode && g != model.GrantTypeRefreshToken {
			continue
		}
		if _, ok := docGrants[g]; !ok {
			continue
		}
		if g == model.GrantTypeAuthorizationCode {
			hasAuthCode = true
		}
		grants = append(grants, g)
	}
	if !hasAuthCode {
		return nil, nil, errText("grant_types intersection does not allow authorization_code")
	}

	// response_types：绑定 ∩ 文档；CIMD 文档只允许 code（oauthclient 已校验）。
	docResponses := make(map[model.ResponseType]struct{}, len(meta.ResponseTypes))
	for _, r := range meta.ResponseTypes {
		docResponses[r] = struct{}{}
	}
	responses := make(model.ResponseTypeList, 0, len(bound.ResponseTypes))
	hasCode := false
	for _, r := range bound.ResponseTypes {
		if _, ok := docResponses[r]; !ok {
			continue
		}
		if r == model.ResponseTypeCode {
			hasCode = true
		}
		responses = append(responses, r)
	}
	if !hasCode {
		return nil, nil, errText("response_types intersection does not allow code")
	}

	// allowed scopes：绑定 DefaultScopes ∪ 标准 scope，再与 CIMD 文档 scope 取交集。
	docScopes := make(map[string]struct{})
	for _, s := range strings.Fields(meta.Scope) {
		docScopes[s] = struct{}{}
	}
	seen := make(map[string]struct{})
	scopes := make([]string, 0, len(bound.DefaultScopes)+len(cimdStandardScopes))
	addIfDeclared := func(s string) {
		if s == "" {
			return
		}
		if _, ok := docScopes[s]; !ok {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		scopes = append(scopes, s)
	}
	for _, s := range bound.DefaultScopes {
		addIfDeclared(s)
	}
	for _, s := range cimdStandardScopes {
		addIfDeclared(s)
	}
	if len(scopes) == 0 {
		return nil, nil, errText("scope intersection is empty")
	}

	// 有效实体：复制绑定行，再覆盖成交集后的协议策略；主体身份字段（ID/AppID/TenantID/TTL/
	// BackChannelLogoutURI/PostLogoutRedirectURIs 等）保持绑定策略。
	eff := *bound
	eff.Code = doc.ClientID
	if name := strings.TrimSpace(meta.ClientName); name != "" {
		eff.Name = name
	}
	eff.RedirectURIs = redirects
	eff.GrantTypes = grants
	eff.ResponseTypes = responses
	eff.DefaultScopes = model.DefaultScopeList(scopes)
	eff.TokenEndpointAuthMethod = model.TokenEndpointAuthMethodNone
	eff.RequirePKCE = model.ClientPKCEPolicyEnable
	eff.Status = model.ApplicationClientStatusEnable
	return &eff, scopes, nil
}

// errText 是内部业务拒绝原因的轻量错误类型。
type errText string

func (e errText) Error() string { return string(e) }

// newCIMDOIDCClient 由 CIMD 绑定构造旧 OIDC 的 op.Client：
// 对外 client_id / ID Token aud / access token 默认 aud 均为 URL；AuthMethod=none；
// PKCE 强制 S256；各策略字段来自交集后的有效实体。
func (s *PersistentStore) newCIMDOIDCClient(ctx context.Context, b *cimdBinding) *OIDCClient {
	loginIssuer := requestIssuer(ctx)
	if loginIssuer == "" {
		loginIssuer = s.issuer
	}
	scopeSet := make(map[string]struct{}, len(b.EffectiveScopes))
	for _, sc := range b.EffectiveScopes {
		scopeSet[sc] = struct{}{}
	}
	return &OIDCClient{
		clientEntity:      b.Effective,
		issuer:            loginIssuer,
		cimd:              true,
		cimdPolicyID:      b.Policy.ID,
		cimdBoundClientID: b.Bound.ID,
		cimdScopes:        scopeSet,
	}
}

// getClientByClientIDCIMD 在注册表未命中 URL client_id 时解析策略绑定；失败返回 error。
func (s *PersistentStore) getClientByClientIDCIMD(ctx context.Context, clientID string) (op.Client, error) {
	b, err := s.resolveCIMDBinding(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, cimdUnauthorized("client not found")
	}
	return s.newCIMDOIDCClient(ctx, b), nil
}

// effectiveClientFor 返回 client_id 的有效客户端策略实体：
//   - 预注册 client：按 (issuer, code) 取行（不强制 status；与既有 TTL / 应用解析口径一致）；
//   - CIMD URL：解析 policy 绑定并返回交集后的有效实体（失败即错，不回落）；
//   - 其他：返回 (nil, nil)。
func (s *PersistentStore) effectiveClientFor(ctx context.Context, clientID string) (*model.ApplicationClientEntity, error) {
	if clientID == "" {
		return nil, nil
	}
	entity, err := s.applicationClientDao().GetByCond(dbclient.CrossTenantContext(ctx), &dao.ApplicationClientCond{
		Code: clientID, Issuer: requestIssuer(ctx),
	})
	if err != nil {
		return nil, err
	}
	if entity != nil && entity.ID != "" {
		return entity, nil
	}
	if oauthclient.IsCIMDClientID(clientID) {
		b, bErr := s.resolveCIMDBinding(ctx, clientID)
		if bErr != nil {
			return nil, bErr
		}
		if b == nil {
			return nil, nil
		}
		return b.Effective, nil
	}
	return nil, nil
}

// storedClientMatches 判断 refresh token / 撤销请求里的客户端身份是否与请求 clientID 匹配：
// 预注册按 application_client.code 比较；CIMD URL 按 enabled policy 绑定解析后比较绑定 client 主键。
// 失败或解析错误都按不匹配处理（fail-closed）。
func (s *PersistentStore) storedClientMatches(ctx context.Context, storedAppClientID, requestClientID string) (bool, error) {
	if storedAppClientID == "" || requestClientID == "" {
		return false, nil
	}
	if oauthclient.IsCIMDClientID(requestClientID) {
		b, err := s.resolveCIMDBinding(ctx, requestClientID)
		if err != nil {
			// policy 停用 / 绑定失效 / 文档非法：不匹配（不泄露内部原因）
			return false, nil
		}
		if b == nil {
			return false, nil
		}
		return b.Bound.ID == storedAppClientID, nil
	}
	entity, err := s.applicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), storedAppClientID)
	if err != nil {
		return false, err
	}
	if entity == nil || entity.Code == "" {
		return false, nil
	}
	return entity.Code == requestClientID, nil
}

// resolveEffectiveClientIDForStoredRefresh 由存储的 refresh token 行推导其客户端身份：
//   - 预注册客户端：绑定 application_client 的 code；
//   - CIMD URL 客户端：从 refresh token 值的自描述后缀还原 URL，并核对 enabled policy
//     绑定 ID == storedToken.ApplicationClientID（不符 / 无 policy / 被篡改 → 拒绝）。
func (s *PersistentStore) resolveEffectiveClientIDForStoredRefresh(ctx context.Context, rawToken string, stored *model.RefreshTokenEntity) (string, error) {
	hasMarker := false
	embedded := ""
	if strings.Contains(rawToken, cimdRefreshTokenMarker) {
		base, cid, ok := splitCIMDRefreshTokenValue(rawToken)
		if !ok || base == "" {
			return "", op.ErrInvalidRefreshToken
		}
		hasMarker = true
		embedded = cid
	}
	if hasMarker {
		b, err := s.resolveCIMDBinding(ctx, embedded)
		if err != nil || b == nil {
			return "", op.ErrInvalidRefreshToken
		}
		if b.Bound.ID != stored.ApplicationClientID {
			glog.Warnf(ctx, "[oidcop.resolveEffectiveClientIDForStoredRefresh] refresh token client binding mismatch, clientID:%s, boundClientID:%s, storedClientID:%s", embedded, b.Bound.ID, stored.ApplicationClientID)
			return "", op.ErrInvalidRefreshToken
		}
		return embedded, nil
	}
	if stored.ApplicationClientID != "" {
		clientEntity, err := s.applicationClientDao().GetByID(dbclient.CrossTenantContext(ctx), stored.ApplicationClientID)
		if err == nil && clientEntity != nil {
			return clientEntity.Code, nil
		}
	}
	return "", nil
}

// encodeCIMDRefreshTokenValue 把 URL client_id 自描述地编码进 refresh token 值（仅 CIMD URL）。
func encodeCIMDRefreshTokenValue(value, clientID string) string {
	if !oauthclient.IsCIMDClientID(clientID) {
		return value
	}
	return value + cimdRefreshTokenMarker + base64.RawURLEncoding.EncodeToString([]byte(clientID))
}

// inspectCIMDRefreshTokenValue 报告 refresh token 值是否带 CIMD 自描述后缀及解析出的 URL。
// present=true 且 valid=false 表示带标记但格式非法（篡改），调用方必须拒绝。
func inspectCIMDRefreshTokenValue(raw string) (present bool, clientID string, valid bool) {
	if !strings.Contains(raw, cimdRefreshTokenMarker) {
		return false, "", true
	}
	_, cid, ok := splitCIMDRefreshTokenValue(raw)
	if !ok {
		return true, "", false
	}
	return true, cid, true
}

// splitCIMDRefreshTokenValue 拆分 refresh token 值与自描述 URL client_id；ok=false 表示格式非法。
func splitCIMDRefreshTokenValue(raw string) (value, clientID string, ok bool) {
	idx := strings.LastIndex(raw, cimdRefreshTokenMarker)
	if idx < 0 {
		return raw, "", true
	}
	value = raw[:idx]
	encoded := raw[idx+len(cimdRefreshTokenMarker):]
	if value == "" || encoded == "" {
		return "", "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(decoded) == 0 {
		return "", "", false
	}
	cid := string(decoded)
	if !oauthclient.IsCIMDClientID(cid) {
		return "", "", false
	}
	return value, cid, true
}
