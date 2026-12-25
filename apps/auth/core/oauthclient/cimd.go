// Package oauthclient 承载资源委托授权与既有 OIDC 共享的客户端识别能力。
//
// 当前范围：Client ID Metadata Document（CIMD，URL client_id）的解析、信任域校验、
// 公网 HTTPS + SSRF 防护抓取与 iam_oauth_cimd_client 缓存。旧 OIDC 的
// iam_oauth_cimd_policy 绑定策略不在这里放宽：本包只回答「这个 URL client_id 的
// 文档是什么、是否可解析」，是否允许旧 OIDC 使用由调用方按策略表另行判定。
package oauthclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"authelia.com/provider/oauth2"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// CIMD 解析相关的哨兵错误。调用方按错误类别映射到 OAuth 错误（fail-closed）：
// 未知 / 不可信 / 抓取失败 / 元数据非法都不得授予资源权限。
var (
	// ErrInvalidClientID 表示 client_id 不是合法的 CIMD URL。
	ErrInvalidClientID = errors.New("oauthclient: invalid CIMD client_id")
	// ErrUntrustedDomain 表示来源 host 不在启用的 CIMD 信任域内。
	ErrUntrustedDomain = errors.New("oauthclient: CIMD source host is not a trusted domain")
	// ErrFetchFailed 表示抓取 CIMD 文档失败（网络、非 200、超时、内容过大）。
	ErrFetchFailed = errors.New("oauthclient: fetch CIMD document failed")
	// ErrInvalidMetadata 表示 CIMD 文档不符合资源授权 profile 的最小 metadata 约束。
	ErrInvalidMetadata = errors.New("oauthclient: invalid CIMD metadata")
	// ErrCacheFailed 表示缓存 / 信任域存储不可用（数据库错误）。
	ErrCacheFailed = errors.New("oauthclient: CIMD cache unavailable")
)

const (
	// DefaultCacheTTL 是 CIMD 文档缓存默认有效期。
	DefaultCacheTTL = 5 * time.Minute
	// DefaultFetchTimeout 是一次 CIMD 抓取的默认总超时。
	DefaultFetchTimeout = 5 * time.Second
	// DefaultMaxBodyBytes 是 CIMD 响应体默认上限（5 KiB，解压后）。
	DefaultMaxBodyBytes = 5 * 1024
	// maxClientIDLength 是 client_id URL 最大长度（iam_oauth_cimd_client.client_id 为 varchar(512)）。
	maxClientIDLength = 512
	// maxClientNameLength 是不可信展示字段的字符上限。
	maxClientNameLength = 256
	// maxRedirectURIs 是 CIMD 文档可声明的 redirect_uri 数量上限。
	maxRedirectURIs = 20
)

// Config 配置 CIMD 解析器。
type Config struct {
	// DB 覆盖默认 iam 库（测试 / 装配注入）；nil 时使用 dbclient.IamDB(ctx)。
	DB *gorm.DB
	// DBGetter 以函数形式注入库（可嵌入 IAM 库的 App.dbGetter）；设置时优先于 DB。
	// 旧 OIDC 的 PersistentStore 经此复用同一数据访问器。
	DBGetter func(ctx context.Context) *gorm.DB
	// HTTPClient 覆盖默认 SSRF 防护 HTTP 客户端。生产环境必须保持默认
	// （公网 HTTPS、禁重定向、连接已校验地址）。测试可注入带测试 CA 且允许
	// 回环地址的客户端。
	HTTPClient *http.Client
	// CacheTTL 缓存有效期，默认 DefaultCacheTTL。
	CacheTTL time.Duration
	// FetchTimeout 单次抓取超时，默认 DefaultFetchTimeout。
	FetchTimeout time.Duration
	// MaxBodyBytes 响应体上限，默认 DefaultMaxBodyBytes。
	MaxBodyBytes int64
	// Now 时钟（测试注入），默认 time.Now。
	Now func() time.Time
}

// Document 是解析并校验后的 CIMD 客户端文档。
type Document struct {
	ClientID   string
	Metadata   model.CIMDClientMetadata
	SourceHost string
	ExpiresAt  time.Time
	// FromCache 标明本次返回是否命中缓存（仅测试 / 诊断用）。
	FromCache bool
}

// Resolver 解析 URL client_id 对应的 CIMD 文档（带信任域与 DB 缓存）。
type Resolver struct {
	db           *gorm.DB
	dbGetter     func(ctx context.Context) *gorm.DB
	httpClient   *http.Client
	cacheTTL     time.Duration
	fetchTimeout time.Duration
	maxBodyBytes int64
	now          func() time.Time
}

// NewResolver 构造 CIMD 解析器。HTTPClient 为 nil 时使用 authelia 的
// special-use 地址防护客户端（拒绝 loopback / 私有 / link-local / 保留地址、
// 禁 3xx 跟随、连接前校验 DNS 解析结果）。
func NewResolver(cfg Config) *Resolver {
	r := &Resolver{
		db:           cfg.DB,
		dbGetter:     cfg.DBGetter,
		httpClient:   cfg.HTTPClient,
		cacheTTL:     cfg.CacheTTL,
		fetchTimeout: cfg.FetchTimeout,
		maxBodyBytes: cfg.MaxBodyBytes,
		now:          cfg.Now,
	}
	if r.cacheTTL <= 0 {
		r.cacheTTL = DefaultCacheTTL
	}
	if r.fetchTimeout <= 0 {
		r.fetchTimeout = DefaultFetchTimeout
	}
	if r.maxBodyBytes <= 0 {
		r.maxBodyBytes = DefaultMaxBodyBytes
	}
	if r.now == nil {
		r.now = time.Now
	}
	if r.httpClient == nil {
		r.httpClient = oauth2.NewSpecialUseAddressGuardedHTTPClient().StandardClient()
	}
	return r
}

// IsCIMDClientID 判断 client_id 是否具有 HTTPS URL 形态。最终的合法性（无
// userinfo / 非根 path / 无 fragment 等）由 ValidateClientID 校验。
func IsCIMDClientID(id string) bool {
	return strings.HasPrefix(id, "https://")
}

// ValidateClientID 校验 CIMD client_id URL（RFC 7591 / CIMD draft §3）：
// https、无 userinfo、无 fragment、host 非空、path 非空且不为 "/"、无点段、
// 长度受限、不做隐式归一化（client_id 必须与实际请求 URL 完全一致）。
func ValidateClientID(id string) error {
	if id == "" || len(id) > maxClientIDLength {
		return fmt.Errorf("%w: empty or over-length client_id", ErrInvalidClientID)
	}
	if !strings.HasPrefix(id, "https://") {
		return fmt.Errorf("%w: must use https scheme", ErrInvalidClientID)
	}
	if strings.ContainsAny(id, "# ") || strings.ContainsAny(id, "\r\n\t") {
		return fmt.Errorf("%w: contains fragment or whitespace", ErrInvalidClientID)
	}
	u, err := url.Parse(id)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidClientID, err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("%w: must use https scheme", ErrInvalidClientID)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo is not allowed", ErrInvalidClientID)
	}
	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("%w: missing or malformed host", ErrInvalidClientID)
	}
	if u.Fragment != "" {
		return fmt.Errorf("%w: fragment is not allowed", ErrInvalidClientID)
	}
	if u.Path == "" || u.Path == "/" {
		return fmt.Errorf("%w: path must not be empty or '/'", ErrInvalidClientID)
	}
	if u.String() != id {
		return fmt.Errorf("%w: client_id is not normalized", ErrInvalidClientID)
	}
	for _, seg := range strings.Split(u.EscapedPath(), "/") {
		decoded, decErr := url.PathUnescape(seg)
		if decErr != nil {
			return fmt.Errorf("%w: invalid path segment", ErrInvalidClientID)
		}
		if decoded == "." || decoded == ".." {
			return fmt.Errorf("%w: dot path segment is not allowed", ErrInvalidClientID)
		}
	}
	return nil
}

// Resolve 解析 CIMD 客户端文档：先校验 client_id 与信任域，再读缓存，未命中（或已过期）
// 时抓取并校验文档，成功后写入 iam_oauth_cimd_client。任何失败都 fail-closed。
func (r *Resolver) Resolve(ctx context.Context, clientID string) (*Document, error) {
	if err := ValidateClientID(clientID); err != nil {
		return nil, err
	}
	parsed, _ := url.Parse(clientID)
	host := strings.ToLower(parsed.Hostname())

	trusted, err := r.isTrustedHost(ctx, host)
	if err != nil {
		return nil, err
	}
	if !trusted {
		return nil, fmt.Errorf("%w: host %q", ErrUntrustedDomain, host)
	}

	now := r.now().UTC()

	// 先读缓存；命中且未过期直接返回（不依赖网络）。
	entity, err := r.getCache(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if entity != nil && entity.ExpiresAt.After(now) && entity.Metadata.ClientID == clientID {
		doc := documentFromEntity(entity)
		doc.FromCache = true
		return doc, nil
	}

	metadata, err := r.fetchAndValidate(ctx, clientID, host)
	if err != nil {
		// 失败即拒：不回落过期缓存，不授予。
		return nil, err
	}

	expiresAt := r.now().UTC().Add(r.cacheTTL)
	lastSuccess := r.now().UTC()
	if err := r.saveCache(ctx, clientID, host, metadata, expiresAt, lastSuccess); err != nil {
		return nil, err
	}
	return &Document{
		ClientID:   clientID,
		Metadata:   metadata,
		SourceHost: host,
		ExpiresAt:  expiresAt,
	}, nil
}

// isTrustedHost 查询 iam_oauth_trust_domain(purpose=cimd, status=enable) 并做
// 精确 / 通配（*.example.com 仅匹配子域，不匹配 apex）匹配。
func (r *Resolver) isTrustedHost(ctx context.Context, host string) (bool, error) {
	if host == "" {
		return false, nil
	}
	domains, err := r.trustDomains(ctx)
	if err != nil {
		return false, err
	}
	for _, d := range domains {
		domain := strings.ToLower(strings.TrimSpace(d.Domain))
		if domain == "" || d.Purpose != model.OAuthTrustDomainPurposeCIMD ||
			d.Status != model.OAuthTrustDomainStatusEnable {
			continue
		}
		if hostMatchesTrustDomain(domain, host) {
			return true, nil
		}
	}
	return false, nil
}

// hostMatchesTrustDomain 实现精确 / 通配（*.example.com 仅匹配子域，不匹配 apex）匹配。
func hostMatchesTrustDomain(domain, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	if domain == "" || host == "" {
		return false
	}
	if domain == host {
		return true
	}
	if strings.HasPrefix(domain, "*.") {
		suffix := domain[1:] // ".example.com"
		return len(host) > len(suffix) && strings.HasSuffix(host, suffix) && !strings.HasPrefix(host, ".")
	}
	return false
}

func (r *Resolver) trustDomains(ctx context.Context) (model.OAuthTrustDomainEntityList, error) {
	opts := r.daoOpts()
	list, err := dao.NewOAuthTrustDomainDao(opts...).GetListByCond(dbclient.CrossTenantContext(ctx), &dao.OAuthTrustDomainCond{
		Purpose: model.OAuthTrustDomainPurposeCIMD,
		Status:  model.OAuthTrustDomainStatusEnable,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: load trust domains: %v", ErrCacheFailed, err)
	}
	return list, nil
}

func (r *Resolver) getCache(ctx context.Context, clientID string) (*model.OAuthCIMDClientEntity, error) {
	entity, err := dao.NewOAuthCIMDClientDao(r.daoOpts()...).GetByClientID(dbclient.CrossTenantContext(ctx), clientID)
	if err != nil {
		return nil, fmt.Errorf("%w: read cache: %v", ErrCacheFailed, err)
	}
	return entity, nil
}

func (r *Resolver) saveCache(ctx context.Context, clientID, host string, metadata model.CIMDClientMetadata, expiresAt, lastSuccess time.Time) error {
	cctx := dbclient.CrossTenantContext(ctx)
	d := dao.NewOAuthCIMDClientDao(r.daoOpts()...)
	existing, err := d.GetByClientID(cctx, clientID)
	if err != nil {
		return fmt.Errorf("%w: read cache before write: %v", ErrCacheFailed, err)
	}
	if existing == nil {
		entity := &model.OAuthCIMDClientEntity{
			ClientID:      clientID,
			Metadata:      metadata,
			SourceHost:    host,
			ExpiresAt:     expiresAt,
			LastSuccessAt: &lastSuccess,
		}
		if err := d.Insert(cctx, entity); err != nil {
			return fmt.Errorf("%w: insert cache: %v", ErrCacheFailed, err)
		}
		return nil
	}
	existing.Metadata = metadata
	existing.SourceHost = host
	existing.ExpiresAt = expiresAt
	existing.LastSuccessAt = &lastSuccess
	if err := dao.UpdateFields(cctx, d.Dao, existing.ID, existing,
		"metadata", "source_host", "expires_at", "last_success_at", "updated_at"); err != nil {
		return fmt.Errorf("%w: update cache: %v", ErrCacheFailed, err)
	}
	return nil
}

func (r *Resolver) daoOpts() []dao.DaoOption {
	if r.dbGetter != nil {
		return []dao.DaoOption{dao.WithDBGetter(r.dbGetter)}
	}
	if r.db == nil {
		return nil
	}
	return []dao.DaoOption{dao.WithDBGetter(func(ctx context.Context) *gorm.DB {
		return r.db.WithContext(ctx)
	})}
}

// fetchAndValidate 抓取并校验 CIMD 文档：只接受 200 + application/json，禁 3xx
// （默认 HTTP 客户端 CheckRedirect 已拒绝跟随）、限体 5 KiB、严格字段约束。
func (r *Resolver) fetchAndValidate(ctx context.Context, clientID, host string) (model.CIMDClientMetadata, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, r.fetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, clientID, nil)
	if err != nil {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: build request: %v", ErrInvalidClientID, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: %v", ErrFetchFailed, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: unexpected status %d", ErrFetchFailed, resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		mediaType, _, mErr := mime.ParseMediaType(ct)
		if mErr != nil || (mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json")) {
			return model.CIMDClientMetadata{}, fmt.Errorf("%w: unexpected content-type %q", ErrInvalidMetadata, ct)
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, r.maxBodyBytes+1))
	if err != nil {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: read body: %v", ErrFetchFailed, err)
	}
	if int64(len(body)) > r.maxBodyBytes {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: document exceeds %d bytes", ErrInvalidMetadata, r.maxBodyBytes)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: empty document", ErrInvalidMetadata)
	}

	var raw cimdDocument
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&raw); err != nil {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: decode: %v", ErrInvalidMetadata, err)
	}
	// 只允许单个 JSON 文档（拒绝尾随垃圾）。
	if dec.More() {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: trailing content", ErrInvalidMetadata)
	}
	return validateDocument(raw, clientID, host)
}

// cimdDocument 是外部文档的宽松解码载具（未知字段忽略，白名单字段显式接收）。
type cimdDocument struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	ClientURI               string   `json:"client_uri"`
	LogoURI                 string   `json:"logo_uri"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	Scope                   string   `json:"scope"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	ApplicationType         string   `json:"application_type"`
	Contacts                []string `json:"contacts"`
	TOSURI                  string   `json:"tos_uri"`
	PolicyURI               string   `json:"policy_uri"`
	SoftwareID              string   `json:"software_id"`
	SoftwareVersion         string   `json:"software_version"`
	JWKSURI                 string   `json:"jwks_uri"`
}

// validateDocument 按资源委托授权 profile 的 CIMD 约束校验文档：
//   - client_id 与请求 URL 字节精确一致；
//   - token_endpoint_auth_method 必须为 none（公共客户端 + PKCE，无 client secret）；
//   - redirect_uris 非空且每条均为 https（公网）或 IP literal loopback http；
//   - grant_types 只能是 authorization_code / refresh_token 且必须包含 authorization_code；
//   - response_types 只能含 code（且含 code）；
//   - application_type 只能是 web / native（缺省 web）；
//   - 其它待展示文本字段限长。
func validateDocument(raw cimdDocument, clientID, host string) (model.CIMDClientMetadata, error) {
	if raw.ClientID != clientID {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: client_id mismatch", ErrInvalidMetadata)
	}
	if raw.TokenEndpointAuthMethod != string(model.TokenEndpointAuthMethodNone) {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: token_endpoint_auth_method must be none", ErrInvalidMetadata)
	}
	if len(raw.RedirectURIs) == 0 || len(raw.RedirectURIs) > maxRedirectURIs {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: redirect_uris missing or too many", ErrInvalidMetadata)
	}
	seen := make(map[string]struct{}, len(raw.RedirectURIs))
	redirects := make(model.RedirectURIList, 0, len(raw.RedirectURIs))
	for _, r := range raw.RedirectURIs {
		if err := validateRedirectURI(r, host); err != nil {
			return model.CIMDClientMetadata{}, fmt.Errorf("%w: redirect_uri: %v", ErrInvalidMetadata, err)
		}
		if _, dup := seen[r]; dup {
			return model.CIMDClientMetadata{}, fmt.Errorf("%w: duplicate redirect_uri", ErrInvalidMetadata)
		}
		seen[r] = struct{}{}
		redirects = append(redirects, r)
	}

	grants := make(model.GrantTypeList, 0, 2)
	hasAuthCode := false
	for _, g := range raw.GrantTypes {
		switch model.GrantType(g) {
		case model.GrantTypeAuthorizationCode:
			hasAuthCode = true
		case model.GrantTypeRefreshToken:
		default:
			return model.CIMDClientMetadata{}, fmt.Errorf("%w: unsupported grant_type %q", ErrInvalidMetadata, g)
		}
		if !containsString(grants, g) {
			grants = append(grants, model.GrantType(g))
		}
	}
	if len(raw.GrantTypes) == 0 {
		grants = model.GrantTypeList{model.GrantTypeAuthorizationCode}
		hasAuthCode = true
	}
	if !hasAuthCode {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: grant_types must include authorization_code", ErrInvalidMetadata)
	}

	responses := make(model.ResponseTypeList, 0, 1)
	if len(raw.ResponseTypes) == 0 {
		responses = append(responses, model.ResponseTypeCode)
	} else {
		for _, rt := range raw.ResponseTypes {
			if rt != string(model.ResponseTypeCode) {
				return model.CIMDClientMetadata{}, fmt.Errorf("%w: unsupported response_type %q", ErrInvalidMetadata, rt)
			}
			if !containsResponseType(responses, rt) {
				responses = append(responses, model.ResponseType(rt))
			}
		}
	}

	appType := raw.ApplicationType
	if appType == "" {
		appType = "web"
	}
	if appType != "web" && appType != "native" {
		return model.CIMDClientMetadata{}, fmt.Errorf("%w: unsupported application_type %q", ErrInvalidMetadata, appType)
	}

	name := strings.TrimSpace(raw.ClientName)
	if name == "" {
		name = host
	}
	if utf8.RuneCountInString(name) > maxClientNameLength {
		name = string([]rune(name)[:maxClientNameLength])
	}

	meta := model.CIMDClientMetadata{
		ClientID:                clientID,
		ClientName:              name,
		ClientURI:               sanitizeOptionalURL(raw.ClientURI),
		LogoURI:                 sanitizeOptionalURL(raw.LogoURI),
		RedirectURIs:            redirects,
		GrantTypes:              grants,
		ResponseTypes:           responses,
		Scope:                   strings.Join(normalizeScopes(raw.Scope), " "),
		TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
		ApplicationType:         appType,
		Contacts:                sanitizeContacts(raw.Contacts),
		TOSURI:                  sanitizeOptionalURL(raw.TOSURI),
		PolicyURI:               sanitizeOptionalURL(raw.PolicyURI),
		SoftwareID:              truncateRunes(strings.TrimSpace(raw.SoftwareID), 128),
		SoftwareVersion:         truncateRunes(strings.TrimSpace(raw.SoftwareVersion), 64),
		JWKSURI:                 sanitizeOptionalURL(raw.JWKSURI),
	}
	return meta, nil
}

// validateRedirectURI 只接受 https 公网回调，或 IP literal loopback（127.0.0.1 / [::1]）
// 的 http 回调；不接受 userinfo、fragment、通配符、localhost 或其它回环地址。
func validateRedirectURI(raw, sourceHost string) error {
	if raw == "" || len(raw) > 2048 {
		return errors.New("empty or over-length")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return errors.New("malformed")
	}
	if u.User != nil || u.Fragment != "" {
		return errors.New("userinfo/fragment not allowed")
	}
	if strings.Contains(raw, "*") {
		return errors.New("wildcard not allowed")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		if u.Host == "" {
			return errors.New("missing host")
		}
		return nil
	case "http":
		if !isStrictLoopbackLiteral(u.Hostname()) {
			return errors.New("http redirect must be loopback IP literal")
		}
		return nil
	default:
		return errors.New("unsupported scheme")
	}
}

// isStrictLoopbackLiteral 只认 127.0.0.1 与 ::1（RFC 8252 §7.3 的 IP literal），
// 不把 localhost / 127.0.0.2 / 其它 127/8 地址当作 loopback。
func isStrictLoopbackLiteral(host string) bool {
	if host == "127.0.0.1" || host == "::1" {
		return true
	}
	return false
}

func sanitizeOptionalURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 1024 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	return raw
}

func normalizeScopes(raw string) []string {
	fields := strings.Fields(raw)
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if _, ok := seen[f]; ok {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

func sanitizeContacts(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, c := range in {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		out = append(out, truncateRunes(c, 256))
		if len(out) == 10 {
			break
		}
	}
	return out
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func containsString(list []model.GrantType, v string) bool {
	for _, x := range list {
		if string(x) == v {
			return true
		}
	}
	return false
}

func containsResponseType(list model.ResponseTypeList, v string) bool {
	for _, x := range list {
		if string(x) == v {
			return true
		}
	}
	return false
}

func documentFromEntity(e *model.OAuthCIMDClientEntity) *Document {
	return &Document{
		ClientID:   e.ClientID,
		Metadata:   e.Metadata,
		SourceHost: e.SourceHost,
		ExpiresAt:  e.ExpiresAt,
	}
}

// IsLoopbackHostLiteral 供上层（loopback redirect 规则 / 日志）复用的严格 IP literal 判定。
func IsLoopbackHostLiteral(host string) bool {
	return isStrictLoopbackLiteral(host)
}

// HostFromClientID 返回 CIMD client_id 的规范化 host（小写、去端口）；非 URL 返回空串。
func HostFromClientID(clientID string) string {
	u, err := url.Parse(clientID)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// NormalizeHost 是 net.SplitHostPort 失败时的保守回退，供调用方复用。
func NormalizeHost(host string) string {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		return strings.ToLower(strings.Trim(host, "[]"))
	}
	return strings.ToLower(h)
}
