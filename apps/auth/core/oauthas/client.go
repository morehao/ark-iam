package oauthas

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	o "authelia.com/provider/oauth2"

	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// resourceClient 是 Authelia oauth2.Client 的资源 profile 适配实现。
//
// 客户端身份来自既有 iam_application_client（预注册）或 CIMD 文档（URL client_id）；
// 允许的 scope / resource 集合来自资源目录（iam_api_resource / iam_api_resource_scope），
// 不由客户端自声明。PKCE S256 对所有客户端强制。
type resourceClient struct {
	*o.DefaultClient
	clientKind      model.OAuthClientKind
	applicationType string
	accessTTL       time.Duration
	refreshTTL      time.Duration
	displayName     string
	source          string
	// cimd 标记该客户端由 CIMD 文档解析而来。
	cimd bool
}

var (
	_ o.Client                         = (*resourceClient)(nil)
	_ o.ApplicationTypeClient          = (*resourceClient)(nil)
	_ o.ProofKeyCodeExchangeClient     = (*resourceClient)(nil)
	_ o.CustomTokenLifespansClient     = (*resourceClient)(nil)
	_ o.ClientIDMetadataDocumentClient = (*resourceClient)(nil)
)

// IsClientIDMetadataDocumentClient 报告该客户端是否来自 CIMD 文档。
func (c *resourceClient) IsClientIDMetadataDocumentClient() bool { return c.cimd }

// GetApplicationType 报告 OIDC application_type。公共客户端按 native 处理，使 RFC 8252
// loopback 动态端口规则仅对资源 profile 生效（旧 OIDC 不使用本适配器、仍是精确匹配）。
func (c *resourceClient) GetApplicationType() string { return c.applicationType }

// GetEnforcePKCE 对所有资源 profile 客户端强制 PKCE。
func (c *resourceClient) GetEnforcePKCE() bool { return true }

// GetEnforcePKCEChallengeMethod 强制 S256。
func (c *resourceClient) GetEnforcePKCEChallengeMethod() bool { return true }

// GetPKCEChallengeMethod 返回强制方法 S256。
func (c *resourceClient) GetPKCEChallengeMethod() string { return "S256" }

// GetEffectiveLifespan 使用客户端配置的 TTL（access 已钳制 ≤ 配置上限 / 900s）。
func (c *resourceClient) GetEffectiveLifespan(gt o.GrantType, tt o.TokenType, fallback time.Duration) time.Duration {
	switch tt {
	case o.AccessToken:
		if c.accessTTL > 0 {
			return c.accessTTL
		}
	case o.RefreshToken:
		if c.refreshTTL > 0 {
			return c.refreshTTL
		}
	}
	return fallback
}

// hashedClientSecret 用库中已哈希的 client secret 做恒定时间比较（不存原文）。
type hashedClientSecret struct {
	adapter             *Adapter
	applicationClientID string
}

var _ o.ClientSecret = (*hashedClientSecret)(nil)

func (s *hashedClientSecret) Compare(ctx context.Context, secret []byte) error {
	hash := credential.HashSecret(string(secret))
	list, err := dao.NewApplicationClientSecretDao(s.adapter.store.daoOpts()...).
		GetListByCond(dbclient.CrossTenantContext(ctx), &dao.ApplicationClientSecretCond{
			ApplicationClientID: s.applicationClientID,
		})
	if err != nil {
		return fmt.Errorf("oauthas: load client secrets: %w", err)
	}
	now := s.adapter.now()
	for _, sec := range list {
		if sec.RevokedAt != nil {
			continue
		}
		if sec.ExpiredAt != nil && !sec.ExpiredAt.After(now) {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(sec.ValueHash), []byte(hash)) == 1 {
			return nil
		}
	}
	return errors.New("oauthas: client secret mismatch")
}

func (s *hashedClientSecret) IsPlainText() bool { return false }

func (s *hashedClientSecret) GetPlainTextValue() ([]byte, error) {
	return nil, errors.New("oauthas: client secret is hashed")
}

func (s *hashedClientSecret) Valid() bool { return true }

// resolveClient 解析并校验资源 profile 客户端。
//
// 对预注册客户端：
//   - 必须存在（issuer 精确等于平台 issuer）；
//   - status=enable 且 allow_resource_authorization=enable（否则 unauthorized_client）；
//   - token_endpoint_auth_method ∈ {none, client_secret_basic, client_secret_post}；
//   - grant_types 含 authorization_code，response_types 含 code。
//
// 对 CIMD URL client_id：走共享 oauthclient 解析（信任域 / 缓存 / SSRF / 失败即拒）。
func (a *Adapter) resolveClient(ctx context.Context, clientID string) (*resourceClient, error) {
	if clientID == "" {
		return nil, o.ErrInvalidClient.WithHint("client_id is required")
	}
	if oauthclient.IsCIMDClientID(clientID) {
		doc, err := a.cimd.Resolve(ctx, clientID)
		if err != nil {
			return nil, o.ErrInvalidClient.WithHint("client metadata document could not be resolved").WithWrap(err)
		}
		return a.buildCIMDClient(ctx, doc)
	}
	entity, err := a.loadRegisteredClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if entity == nil {
		return nil, o.ErrInvalidClient.WithHint("unknown client_id")
	}
	return a.buildRegisteredClient(ctx, entity, true)
}

func (a *Adapter) loadRegisteredClient(ctx context.Context, clientID string) (*model.ApplicationClientEntity, error) {
	entity, err := dao.NewApplicationClientDao(a.store.daoOpts()...).
		GetByCond(dbclient.CrossTenantContext(ctx), &dao.ApplicationClientCond{
			Code:   clientID,
			Issuer: a.issuer,
		})
	if err != nil {
		return nil, fmt.Errorf("oauthas: load application_client: %w", err)
	}
	return entity, nil
}

func (a *Adapter) buildRegisteredClient(ctx context.Context, entity *model.ApplicationClientEntity, enforcePolicy bool) (*resourceClient, error) {
	if enforcePolicy {
		if entity.Status != model.ApplicationClientStatusEnable {
			return nil, o.ErrUnauthorizedClient.WithHint("client is disabled")
		}
		if entity.AllowResourceAuthorization != model.ClientResourceAuthorizationPolicyEnable {
			return nil, o.ErrUnauthorizedClient.WithHint("client is not enabled for resource authorization")
		}
	}
	switch entity.TokenEndpointAuthMethod {
	case model.TokenEndpointAuthMethodNone, model.TokenEndpointAuthMethodBasic, model.TokenEndpointAuthMethodPost:
	default:
		return nil, o.ErrInvalidClient.WithHint("unsupported token_endpoint_auth_method for resource profile")
	}
	if len(entity.RedirectURIs) == 0 {
		return nil, o.ErrInvalidClient.WithHint("client has no registered redirect_uri")
	}
	grantTypes := make([]string, 0, len(entity.GrantTypes))
	for _, gt := range entity.GrantTypes {
		switch gt {
		case model.GrantTypeAuthorizationCode, model.GrantTypeRefreshToken:
			grantTypes = append(grantTypes, string(gt))
		}
	}
	if len(grantTypes) == 0 {
		return nil, o.ErrUnauthorizedClient.WithHint("client is not allowed to use authorization_code")
	}
	hasAuthCode := false
	for _, gt := range grantTypes {
		if gt == string(model.GrantTypeAuthorizationCode) {
			hasAuthCode = true
		}
	}
	if !hasAuthCode {
		return nil, o.ErrUnauthorizedClient.WithHint("client is not allowed to use authorization_code")
	}
	hasCode := false
	for _, rt := range entity.ResponseTypes {
		if rt == model.ResponseTypeCode {
			hasCode = true
		}
	}
	if !hasCode {
		return nil, o.ErrUnauthorizedClient.WithHint("client is not allowed to use response_type=code")
	}

	scopes, resources, err := a.catalog(ctx)
	if err != nil {
		return nil, fmt.Errorf("oauthas: load resource catalog: %w", err)
	}

	public := entity.TokenEndpointAuthMethod == model.TokenEndpointAuthMethodNone
	accessTTL := a.accessTTL
	if entity.AccessTokenTTL > 0 && entity.AccessTokenTTL < int64(accessTTL/time.Second) {
		accessTTL = time.Duration(entity.AccessTokenTTL) * time.Second
	}
	refreshTTL := a.refreshTTL
	if entity.RefreshTokenTTL > 0 && entity.RefreshTokenTTL < int64(refreshTTL/time.Second) {
		refreshTTL = time.Duration(entity.RefreshTokenTTL) * time.Second
	}

	dc := &o.DefaultClient{
		ID:            entity.Code,
		RedirectURIs:  append([]string(nil), entity.RedirectURIs.Strings()...),
		GrantTypes:    grantTypes,
		ResponseTypes: []string{"code"},
		Scopes:        scopes,
		Audience:      nil,
		Resource:      resources,
		Public:        public,
	}
	if !public {
		dc.ClientSecret = &hashedClientSecret{adapter: a, applicationClientID: entity.ID}
	}
	appType := "web"
	if public {
		appType = "native"
	}
	name := strings.TrimSpace(entity.Name)
	if name == "" {
		name = entity.Code
	}
	return &resourceClient{
		DefaultClient:   dc,
		clientKind:      model.OAuthClientKindRegistered,
		applicationType: appType,
		accessTTL:       accessTTL,
		refreshTTL:      refreshTTL,
		displayName:     name,
		source:          string(entity.Source),
	}, nil
}

func (a *Adapter) buildCIMDClient(ctx context.Context, doc *oauthclient.Document) (*resourceClient, error) {
	scopes, resources, err := a.catalog(ctx)
	if err != nil {
		return nil, fmt.Errorf("oauthas: load resource catalog: %w", err)
	}
	meta := doc.Metadata
	grantTypes := make([]string, 0, len(meta.GrantTypes))
	for _, gt := range meta.GrantTypes {
		grantTypes = append(grantTypes, string(gt))
	}
	hasAuthCode := false
	for _, gt := range grantTypes {
		if gt == string(model.GrantTypeAuthorizationCode) {
			hasAuthCode = true
		}
	}
	if !hasAuthCode {
		return nil, o.ErrUnauthorizedClient.WithHint("client metadata does not allow authorization_code")
	}
	// 资源 profile 恒为公共客户端 + PKCE；CIMD 文档已被 oauthclient 校验
	// token_endpoint_auth_method=none 且 redirect_uris 合法。
	appType := "native"
	if meta.ApplicationType == "web" {
		// 即使声明 web，CIMD 仍是公共客户端；只要存在 loopback redirect 就允许动态端口
		// （具体是否允许端口变化由 matchRedirectURI 的严格 loopback 规则决定）。
		appType = "web"
		for _, r := range meta.RedirectURIs {
			if isStrictLoopbackRedirect(r) {
				appType = "native"
				break
			}
		}
	}
	dc := &o.DefaultClient{
		ID:            doc.ClientID,
		RedirectURIs:  append([]string(nil), meta.RedirectURIs.Strings()...),
		GrantTypes:    grantTypes,
		ResponseTypes: []string{"code"},
		Scopes:        scopes,
		Audience:      nil,
		Resource:      resources,
		Public:        true,
	}
	return &resourceClient{
		DefaultClient:   dc,
		clientKind:      model.OAuthClientKindCIMD,
		applicationType: appType,
		accessTTL:       a.accessTTL,
		refreshTTL:      a.refreshTTL,
		displayName:     meta.ClientName,
		source:          doc.SourceHost,
		cimd:            true,
	}, nil
}

// clientForHydration 从已存储的协议状态（code / refresh / access 行）重建客户端对象。
// 仅用于回放/撤销/内省时恢复 requester：不做 opt-in / status 策略判断（令牌已签发，
// 撤销与内省必须仍能定位客户端身份）。策略判断由 token 端点重新认证时完成。
func (a *Adapter) clientForHydration(ctx context.Context, clientID string) (*resourceClient, error) {
	if oauthclient.IsCIMDClientID(clientID) {
		doc, err := a.cimd.Resolve(ctx, clientID)
		if err != nil {
			return nil, err
		}
		return a.buildCIMDClient(ctx, doc)
	}
	entity, err := a.loadRegisteredClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if entity == nil {
		return nil, o.ErrInvalidClient.WithHint("unknown client_id")
	}
	return a.buildRegisteredClient(ctx, entity, false)
}

// catalog 返回当前资源目录允许的 scope 并集与 resource(audience) 并集。
// 资源范围：status=enable、resource_kind=mcp、verification_status=verified、app_id 非空。
// 这是「资源由目录授权」的实现：客户端（含 CIMD）不能自声明权限。
func (a *Adapter) catalog(ctx context.Context) (scopes []string, resources []string, err error) {
	resList, err := dao.NewAPIResourceDao(a.store.daoOpts()...).
		GetListByCond(dbclient.CrossTenantContext(ctx), &dao.APIResourceCond{
			Status:             model.APIResourceStatusEnable,
			ResourceKind:       model.APIResourceKindMCP,
			VerificationStatus: model.APIResourceVerificationStatusVerified,
		})
	if err != nil {
		return nil, nil, err
	}
	scopeSet := map[string]struct{}{}
	resSet := map[string]struct{}{}
	for i := range resList {
		res := &resList[i]
		if res.AppID == "" || res.Audience == "" || res.OwnerTenantID == "" {
			continue
		}
		resSet[res.Audience] = struct{}{}
		scopeList, sErr := dao.NewAPIResourceScopeDao(a.store.daoOpts()...).
			ListByResourceID(dbclient.ExplicitTenantContext(ctx, res.OwnerTenantID), res.ID)
		if sErr != nil {
			return nil, nil, sErr
		}
		for _, sc := range scopeList {
			if sc.Status == model.APIResourceScopeStatusEnable && sc.Code != "" {
				scopeSet[sc.Code] = struct{}{}
			}
		}
	}
	// offline_access 是标准 scope，用于签发 refresh token；它不是资源 scope，不能由目录定义。
	scopeSet["offline_access"] = struct{}{}
	scopes = make([]string, 0, len(scopeSet))
	for s := range scopeSet {
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	resources = make([]string, 0, len(resSet))
	for r := range resSet {
		resources = append(resources, r)
	}
	sort.Strings(resources)
	return scopes, resources, nil
}

// isStrictLoopbackRedirect 报告 redirect URI 是否为严格 loopback：http + IP literal
// 127.0.0.1 或 [::1]；localhost、其它 127/8 地址、公网 http 均不算。
func isStrictLoopbackRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	if u.User != nil || u.Fragment != "" {
		return false
	}
	return oauthclient.IsLoopbackHostLiteral(u.Hostname())
}

// matchRedirectURI 是资源 profile 的 redirect_uri 匹配策略：
//   - 精确字符串匹配始终允许（https 或严格 loopback http）；
//   - 仅当客户端是公共客户端、且登记与请求都是严格 loopback IP literal http 时，
//     允许端口变化（scheme/host/path 必须逐字节匹配，path 不做前缀放宽）；
//   - localhost、其它回环地址、公网 http、通配符、错 path 一律拒绝。
//
// 旧 OIDC 的精确比较器不受影响（本函数只在 oauthas 内使用）。
func matchRedirectURI(client *resourceClient, raw string) (*url.URL, bool) {
	if client == nil || raw == "" || len(raw) > 2048 {
		return nil, false
	}
	reqURL, err := url.Parse(raw)
	if err != nil || reqURL.Hostname() == "" || reqURL.User != nil || reqURL.Fragment != "" {
		return nil, false
	}
	if strings.Contains(raw, "*") {
		return nil, false
	}
	registered := client.GetRedirectURIs()
	for _, reg := range registered {
		if raw == reg {
			// 精确匹配后仍需满足安全 scheme 约束。
			if !redirectURISchemeAllowed(raw) {
				continue
			}
			if u, pErr := url.Parse(reg); pErr == nil {
				return u, true
			}
		}
	}
	if !client.IsPublic() {
		return nil, false
	}
	for _, reg := range registered {
		regURL, pErr := url.Parse(reg)
		if pErr != nil || regURL == nil {
			continue
		}
		if !isStrictLoopbackRedirect(raw) || !isStrictLoopbackRedirect(reg) {
			continue
		}
		if strings.EqualFold(reqURL.Scheme, regURL.Scheme) &&
			strings.EqualFold(reqURL.Hostname(), regURL.Hostname()) &&
			reqURL.EscapedPath() == regURL.EscapedPath() &&
			reqURL.RawQuery == regURL.RawQuery {
			return reqURL, true
		}
	}
	return nil, false
}

// redirectURISchemeAllowed 限制 redirect_uri 只能是 https，或严格 loopback http。
func redirectURISchemeAllowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		return oauthclient.IsLoopbackHostLiteral(u.Hostname())
	default:
		return false
	}
}
