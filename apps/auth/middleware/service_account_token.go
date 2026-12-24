package middleware

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/glog"
)

// OAuth 令牌端点错误响应契约（design §接口设计「OAuth 令牌端点响应契约」）：
// token 端点不套 pkg/code 的业务信封，body 只有 error / error_description 两个字段。
const (
	oauthErrInvalidClient = "invalid_client"
	oauthErrInvalidReq    = "invalid_request"
	oauthErrInvalidTarget = "invalid_target"
	oauthErrInvalidScope  = "invalid_scope"
	oauthErrAccessDenied  = "access_denied"
	oauthErrServerError   = "server_error"

	oauthDescInvalidClient = "client authentication failed"
	oauthDescInvalidReq    = "invalid token request"
	oauthDescInvalidTarget = "invalid target"
	oauthDescInvalidScope  = "invalid scope"
	oauthDescAccessDenied  = "access denied"
	oauthDescServerError   = "server error"
)

// 服务账号 client_credentials 的客户端认证与断言常量。
const (
	serviceAccountClientAssertionType  = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	serviceAccountAssertionJTIKeyPref  = "oidc:client_assertion:"
	serviceAccountAssertionMaxLifetime = 5 * time.Minute
	serviceAccountAssertionClockSkew   = 60 * time.Second
	serviceAccountAssertionMaxJTILen   = 128
	serviceAccountResourceMaxLen       = 255
	serviceAccountLastUsedThrottle     = time.Minute
)

// serviceAccountTokenResponse 是成功的 token 端点响应：只含 access_token/token_type/
// expires_in（+ 请求非空 scope 时才带 scope）；无 refresh_token。
type serviceAccountTokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
	Scope       string `json:"scope,omitempty"`
}

// serviceAccountTokenErrorResponse 是失败响应：只有 error / error_description 两个字段。
type serviceAccountTokenErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// ServiceAccountTokenHandler 是服务账号 client_credentials 的独立令牌端点处理器。
//
// 它全量接管 /oidc/oauth/token 上 grant_type=client_credentials 的请求（分发器在
// router/oidc.go），不走 zitadel 的标准 ClientCredentialsExchange（其既不解析
// client_assertion，也不自带 resource）。签发走 oidcop.IssueServiceAccountAccessToken
// （同一签名/JWKS/Redis 元数据路径，header typ=at+jwt，token_profile=resource_client_credentials）。
//
// 共享 resource 准入（oauthas.AdmitForServiceAccount）通过 admitServiceAccount 回调注入：
// oauthas 包 import 本包（RequestContext），本包不能 import oauthas → router 装配点注入。
type ServiceAccountTokenHandler struct {
	provider *svcoidc.OIDCProvider

	// admitServiceAccount 是共享 resource 准入的唯一入口（oauthas.AdmitForServiceAccount 的
	// 回调桥，router 装配点注入）。nil ⇒ fail-closed（不得跳过准入签发）。
	admitServiceAccount ServiceAccountAdmissionFunc

	lastUsedMu sync.Mutex
	lastUsedAt map[string]time.Time
}

// ServiceAccountAdmissionInput 是共享 resource 准入（oauthas.AdmitForServiceAccount）的
// 入参投影（同名字段一一对应；不入 middleware 依赖 oauthas）。
type ServiceAccountAdmissionInput struct {
	TenantID         string
	ServiceAccountID string
	ResourceID       string
	Scopes           []string
	CredentialID     string
	Now              time.Time
}

// ServiceAccountAdmissionOutcome 是共享 resource 准入的结果分类（把 oauthas 的哨兵错误
// 折算成本包可判定的枚举 —— 本包不能 import oauthas，故不允许对 oauthas.ErrXxx 做 errors.Is）。
type ServiceAccountAdmissionOutcome int

const (
	// ServiceAccountAdmitOK 准入通过。
	ServiceAccountAdmitOK ServiceAccountAdmissionOutcome = iota
	// ServiceAccountAdmitResourceUnavailable 资源不存在 / 未启用 / 未验证 / 非 mcp → invalid_target。
	ServiceAccountAdmitResourceUnavailable
	// ServiceAccountAdmitDenied 租户 / 成员 / 订阅 / 应用准入已失效 → access_denied。
	ServiceAccountAdmitDenied
	// ServiceAccountAdmitScopeNotAllowed 请求 scope 不在启用 scope 目录 / 未授 → invalid_scope。
	ServiceAccountAdmitScopeNotAllowed
)

// ServiceAccountAdmissionFunc 是共享 resource 准入（oauthas.AdmitForServiceAccount）的回调
// 类型，由 router 装配点注入。outcome 为 nil-error 情况下的准入分类。
type ServiceAccountAdmissionFunc func(ctx context.Context, in ServiceAccountAdmissionInput) (ServiceAccountAdmissionOutcome, error)

func NewServiceAccountTokenHandler(provider *svcoidc.OIDCProvider) *ServiceAccountTokenHandler {
	return &ServiceAccountTokenHandler{
		provider:   provider,
		lastUsedAt: make(map[string]time.Time),
	}
}

// SetServiceAccountAdmission 设置共享 resource 准入回调（router 装配点调用）。
func (h *ServiceAccountTokenHandler) SetServiceAccountAdmission(fn ServiceAccountAdmissionFunc) {
	h.admitServiceAccount = fn
}

// Handle 处理一次 grant_type=client_credentials 的 token 请求。
//
// 判定顺序严格按设计 §签发算法：客户端认证（client_secret 或 private_key_jwt）→
// resource → scope → app-bound 准入/groups → 签发。
func (h *ServiceAccountTokenHandler) Handle(ctx *gin.Context) {
	r := ctx.Request
	if err := r.ParseForm(); err != nil {
		h.abort(ctx, http.StatusBadRequest, oauthErrInvalidReq, oauthDescInvalidReq, "form_parse_error", "")
		return
	}
	if r.FormValue("grant_type") != string(oidc.GrantTypeClientCredentials) {
		h.abort(ctx, http.StatusBadRequest, oauthErrInvalidReq, oauthDescInvalidReq, "invalid_grant_type", "")
		return
	}
	if h.provider == nil || h.provider.Storage == nil || h.provider.Provider == nil {
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "provider_not_ready", "")
		return
	}

	auth, oerr := parseServiceAccountClientAuth(r)
	if oerr != nil {
		h.abortOAuthError(ctx, oerr)
		return
	}
	serviceAccountID, clientIDOK := model.ParseServiceAccountClientID(auth.clientID)
	if !clientIDOK {
		h.abort(ctx, http.StatusUnauthorized, oauthErrInvalidClient, oauthDescInvalidClient, "bad_client_id", auth.clientID)
		return
	}

	storage := h.provider.Storage
	baseCtx := r.Context()

	// 仅这一步用 CrossTenantContext 按主键读 iam_user：client 尚未确定租户。
	sa, err := storage.FindServiceAccountByID(baseCtx, serviceAccountID)
	if err != nil {
		glog.Errorf(baseCtx, "[middleware.ServiceAccountTokenHandler] find service account fail, clientID:%s, err:%v", auth.clientID, err)
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "service_account_lookup_error", auth.clientID)
		return
	}
	if sa == nil || sa.ID == "" || sa.UserType != model.UserTypeMachine || sa.TenantID == "" {
		h.abort(ctx, http.StatusUnauthorized, oauthErrInvalidClient, oauthDescInvalidClient, "service_account_not_found", auth.clientID)
		return
	}
	if sa.Status != model.UserStatusActive {
		h.abort(ctx, http.StatusUnauthorized, oauthErrInvalidClient, oauthDescInvalidClient, "account_suspended", auth.clientID)
		return
	}

	tenant, err := storage.FindTenantByID(baseCtx, sa.TenantID)
	if err != nil {
		glog.Errorf(baseCtx, "[middleware.ServiceAccountTokenHandler] find tenant fail, tenantID:%s, err:%v", sa.TenantID, err)
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "tenant_lookup_error", auth.clientID)
		return
	}
	if tenant == nil || tenant.ID == "" || !tenant.IsActive() {
		h.abort(ctx, http.StatusUnauthorized, oauthErrInvalidClient, oauthDescInvalidClient, "tenant_inactive", auth.clientID)
		return
	}

	// issuer 判据：expectedIssuer = dedicated ? tenant.Issuer : config.OIDC.Issuer；
	// 与本次请求 issuer 精确字符串比较，不等或为空一律 invalid_client。
	requestIssuer := h.requestIssuer(ctx)
	expectedIssuer := h.centralIssuer()
	if tenant.IsolationMode == model.TenantIsolationDedicated {
		expectedIssuer = tenant.Issuer
	}
	if requestIssuer == "" || expectedIssuer == "" || requestIssuer != expectedIssuer {
		h.abort(ctx, http.StatusUnauthorized, oauthErrInvalidClient, oauthDescInvalidClient, "issuer_mismatch", auth.clientID)
		return
	}

	// 确定 tenant 后立即切到 ExplicitTenantContext：此后的凭据、scope、角色、last_used_at
	// 写全部只用这个租户作用域 ctx，不再借 AllScope 读任何带 tenant_id 的表。
	tenantCtx := dbclient.ExplicitTenantContext(baseCtx, sa.TenantID)

	creds, err := storage.ListServiceAccountCredentials(tenantCtx, sa.TenantID, sa.ID)
	if err != nil {
		glog.Errorf(tenantCtx, "[middleware.ServiceAccountTokenHandler] list credentials fail, serviceAccountID:%s, err:%v", sa.ID, err)
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "credential_lookup_error", auth.clientID)
		return
	}

	now := time.Now()
	endpointURL := tokenEndpointAudience(expectedIssuer)
	var (
		credentialID string
		authReason   string
	)
	if auth.usesAssertion {
		credentialID, authReason = h.authenticatePrivateKeyJWT(tenantCtx, creds, auth, endpointURL, now)
	} else {
		credentialID, authReason = authenticateClientSecret(creds, auth.clientSecret, now)
	}
	if credentialID == "" {
		h.abort(ctx, http.StatusUnauthorized, oauthErrInvalidClient, oauthDescInvalidClient, authReason, auth.clientID)
		return
	}
	// 成功客户端认证 → 节流更新 last_used_at（同一凭据 1 分钟内至多写一次）。
	h.touchLastUsed(tenantCtx, storage, sa.TenantID, credentialID, now)

	// resource：按原始 PostForm["resource"] 值切片判断，必须恰好一个非空值。
	resourceValue, ok := parseServiceAccountResource(r)
	if !ok {
		h.abort(ctx, http.StatusBadRequest, oauthErrInvalidReq, oauthDescInvalidReq, "invalid_resource_param", auth.clientID)
		return
	}
	resource, err := storage.FindEnabledAPIResourceByAudience(tenantCtx, resourceValue)
	if err != nil {
		glog.Errorf(tenantCtx, "[middleware.ServiceAccountTokenHandler] find api resource fail, audience:%s, err:%v", resourceValue, err)
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "api_resource_lookup_error", auth.clientID)
		return
	}
	if resource == nil || resource.ID == "" || resource.Status != model.APIResourceStatusEnable {
		h.abort(ctx, http.StatusBadRequest, oauthErrInvalidTarget, oauthDescInvalidTarget, "unknown_target", auth.clientID)
		return
	}

	// 共享 resource 准入（oauthas.AdmitForServiceAccount，经 router 装配点注入的
	// admitServiceAccount 回调）——与用户委托的 oauthas.validateAdmission 同一份实现：
	//   - mcp 资源：严格矩阵（resource_kind=mcp + verification_status=verified + 订阅 +
	//     app 准入 application.CheckUsable + iam_api_resource_scope 启用目录 ≥1 resource scope，
	//     再叠加服务账号专属：SA active + 凭据有效 + iam_service_account_scope 子集）；
	//   - resource_kind=api：现行服务账号路径语义不变（启用 + iam_service_account_scope
	//     子集 + app 绑定时 CheckUsable），授权结果不变。
	requestedScopes := parseServiceAccountScopes(r)
	if h.admitServiceAccount == nil {
		glog.Errorf(tenantCtx, "[middleware.ServiceAccountTokenHandler] admission func not wired, clientID:%s", auth.clientID)
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "admission_unavailable", auth.clientID)
		return
	}
	outcome, aErr := h.admitServiceAccount(tenantCtx, ServiceAccountAdmissionInput{
		TenantID:         sa.TenantID,
		ServiceAccountID: sa.ID,
		ResourceID:       resource.ID,
		Scopes:           requestedScopes,
		CredentialID:     credentialID,
		Now:              now,
	})
	if aErr != nil {
		glog.Errorf(tenantCtx, "[middleware.ServiceAccountTokenHandler] shared resource admission fail, serviceAccountID:%s, resourceID:%s, err:%v", sa.ID, resource.ID, aErr)
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "admission_error", auth.clientID)
		return
	}
	switch outcome {
	case ServiceAccountAdmitOK:
		// 准入通过，继续。
	case ServiceAccountAdmitResourceUnavailable:
		h.abort(ctx, http.StatusBadRequest, oauthErrInvalidTarget, oauthDescInvalidTarget, "resource_not_admissible", auth.clientID)
		return
	case ServiceAccountAdmitScopeNotAllowed:
		h.abort(ctx, http.StatusBadRequest, oauthErrInvalidScope, oauthDescInvalidScope, "scope_not_granted", auth.clientID)
		return
	case ServiceAccountAdmitDenied:
		h.abort(ctx, http.StatusForbidden, oauthErrAccessDenied, oauthDescAccessDenied, "admission_denied", auth.clientID)
		return
	default:
		glog.Errorf(tenantCtx, "[middleware.ServiceAccountTokenHandler] unknown admission outcome:%d, clientID:%s", outcome, auth.clientID)
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "admission_error", auth.clientID)
		return
	}

	// app-bound 资源的角色 code 集合（groups claim）：共享准入已通过 app 准入
	// （application.CheckUsable），此处仅取该服务账号在 resource.app_id 下的角色 code。
	var groups []string
	if resource.AppID != "" {
		groups, err = storage.ListServiceAccountGroupCodes(tenantCtx, sa.TenantID, sa.ID, resource.AppID)
		if err != nil {
			glog.Errorf(tenantCtx, "[middleware.ServiceAccountTokenHandler] list group codes fail, serviceAccountID:%s, appID:%s, err:%v", sa.ID, resource.AppID, err)
			h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "group_lookup_error", auth.clientID)
			return
		}
	}

	saReq := &oidcop.ServiceAccountTokenRequest{
		TenantID: sa.TenantID,
		UserID:   sa.ID,
		ClientID: auth.clientID,
		Scopes:   requestedScopes,
		Audience: []string{resource.Audience},
		Groups:   groups,
	}
	issueCtx := op.ContextWithIssuer(tenantCtx, requestIssuer)
	accessToken, err := storage.IssueServiceAccountAccessToken(issueCtx, saReq)
	if err != nil {
		glog.Errorf(tenantCtx, "[middleware.ServiceAccountTokenHandler] create access token fail, clientID:%s, err:%v", auth.clientID, err)
		h.abort(ctx, http.StatusInternalServerError, oauthErrServerError, oauthDescServerError, "sign_error", auth.clientID)
		return
	}

	scopeForResponse := ""
	if len(requestedScopes) > 0 {
		scopeForResponse = strings.Join(requestedScopes, " ")
	}
	glog.Infof(tenantCtx, "[middleware.ServiceAccountTokenHandler] event=oauth_client_credentials outcome=success tenant_id=%s client_id=%s credential_id=%s resource=%s scope_count=%d request_id=%s",
		sa.TenantID, auth.clientID, credentialID, resource.Audience, len(requestedScopes), gincontext.GetRequestID(ctx))
	h.writeJSON(ctx, http.StatusOK, serviceAccountTokenResponse{
		AccessToken: accessToken,
		TokenType:   oidc.BearerToken,
		ExpiresIn:   int64(oidcop.ServiceAccountAccessTokenTTL / time.Second),
		Scope:       scopeForResponse,
	})
}

// requestIssuer 取本次请求的 issuer：优先 Host binding 写入 oidcctx 的请求 issuer，
// 未命中回退静态配置/进程 issuer（单 issuer 或中央域）。
func (h *ServiceAccountTokenHandler) requestIssuer(ctx *gin.Context) string {
	if iss, ok := oidcctx.IssuerFromContext(ctx.Request.Context()); ok && iss != "" {
		return iss
	}
	if appconfig.Conf != nil && appconfig.Conf.OIDC.Issuer != "" {
		return appconfig.Conf.OIDC.Issuer
	}
	if h.provider != nil {
		return h.provider.Issuer()
	}
	return ""
}

func (h *ServiceAccountTokenHandler) centralIssuer() string {
	if appconfig.Conf != nil && appconfig.Conf.OIDC.Issuer != "" {
		return appconfig.Conf.OIDC.Issuer
	}
	if h.provider != nil {
		return h.provider.Issuer()
	}
	return ""
}

func tokenEndpointAudience(issuer string) string {
	return strings.TrimRight(issuer, "/") + "/oauth/token"
}

// ---------------------------------------------------------------------------
// client 认证解析
// ---------------------------------------------------------------------------

type serviceAccountClientAuth struct {
	clientID      string
	clientSecret  string
	assertion     string
	usesAssertion bool
}

// oauthTokenAbort 是内部使用的错误描述（status + code + description + 日志 reason）。
type oauthTokenAbort struct {
	status   int
	code     string
	desc     string
	reason   string
	clientID string
}

func invalidRequestAbort(reason string) *oauthTokenAbort {
	return &oauthTokenAbort{status: http.StatusBadRequest, code: oauthErrInvalidReq, desc: oauthDescInvalidReq, reason: reason}
}

func invalidClientAbort(reason string) *oauthTokenAbort {
	return &oauthTokenAbort{status: http.StatusUnauthorized, code: oauthErrInvalidClient, desc: oauthDescInvalidClient, reason: reason}
}

// parseServiceAccountClientAuth 解析 client 认证参数（client_secret_basic / client_secret_post
// / private_key_jwt），并执行「client_secret 与 client_assertion 二选一」的互斥校验。
func parseServiceAccountClientAuth(r *http.Request) (serviceAccountClientAuth, *oauthTokenAbort) {
	bodyClientSecrets := r.PostForm["client_secret"]
	bodyAssertions := r.PostForm["client_assertion"]
	assertionType := r.PostForm.Get("client_assertion_type")
	hasAssertion := len(bodyAssertions) > 0 && strings.TrimSpace(bodyAssertions[0]) != ""
	basicID, basicSecret, hasBasic := r.BasicAuth()

	if hasBasic {
		var err error
		if basicID, err = url.QueryUnescape(basicID); err != nil {
			return serviceAccountClientAuth{}, invalidClientAbort("bad_basic_auth")
		}
		if basicSecret, err = url.QueryUnescape(basicSecret); err != nil {
			return serviceAccountClientAuth{}, invalidClientAbort("bad_basic_auth")
		}
	}

	// 同时给 client_secret 与 client_assertion → invalid_request（设计错误表）。
	if hasAssertion && (hasBasic || len(bodyClientSecrets) > 0) {
		return serviceAccountClientAuth{}, invalidRequestAbort("client_auth_mixing")
	}

	if hasAssertion {
		if len(bodyAssertions) != 1 || assertionType != serviceAccountClientAssertionType || len(r.PostForm["client_assertion_type"]) != 1 {
			return serviceAccountClientAuth{}, invalidRequestAbort("invalid_client_assertion_type")
		}
		clientID, ok := formSingleValue(r.PostForm["client_id"])
		if !ok || clientID == "" {
			return serviceAccountClientAuth{}, invalidRequestAbort("missing_client_id")
		}
		return serviceAccountClientAuth{clientID: clientID, assertion: bodyAssertions[0], usesAssertion: true}, nil
	}

	// client_secret 路径：不允许同时出现两种 client_secret 呈现方式（auth method 混用 → 401）。
	if hasBasic {
		if len(bodyClientSecrets) > 0 {
			return serviceAccountClientAuth{}, invalidClientAbort("client_auth_method_mixed")
		}
		if bodyID, hasBodyID := formSingleValue(r.PostForm["client_id"]); hasBodyID && bodyID != "" && bodyID != basicID {
			return serviceAccountClientAuth{}, invalidClientAbort("client_id_mismatch")
		}
		if basicID == "" || basicSecret == "" {
			return serviceAccountClientAuth{}, invalidClientAbort("bad_secret")
		}
		return serviceAccountClientAuth{clientID: basicID, clientSecret: basicSecret}, nil
	}

	if len(bodyClientSecrets) > 0 {
		clientID, ok := formSingleValue(r.PostForm["client_id"])
		if !ok || clientID == "" {
			return serviceAccountClientAuth{}, invalidRequestAbort("missing_client_id")
		}
		secret, ok := formSingleValue(bodyClientSecrets)
		if !ok || secret == "" {
			return serviceAccountClientAuth{}, invalidRequestAbort("missing_client_secret")
		}
		return serviceAccountClientAuth{clientID: clientID, clientSecret: secret}, nil
	}

	// 什么认证信息都没有：invalid_client（client authentication failed）。
	return serviceAccountClientAuth{}, invalidClientAbort("missing_client_auth")
}

func formSingleValue(values []string) (string, bool) {
	if len(values) != 1 {
		return "", false
	}
	return values[0], true
}

// authenticateClientSecret 在 client_secret 凭据中做常量时间摘要比较。
// 返回命中的 credentialID 与内部失败 reason（credential_revoked/credential_expired/bad_secret）。
func authenticateClientSecret(creds model.ServiceAccountCredentialEntityList, secret string, now time.Time) (string, string) {
	hash := credential.HashSecret(secret)
	reason := "bad_secret"
	for i := range creds {
		c := &creds[i]
		if c.CredentialType != model.ServiceAccountCredentialTypeClientSecret {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(c.SecretHash), []byte(hash)) != 1 {
			continue
		}
		if reason := credentialUnusableReason(c, now); reason != "" {
			return "", reason
		}
		return c.ID, ""
	}
	return "", reason
}

func credentialUnusableReason(c *model.ServiceAccountCredentialEntity, now time.Time) string {
	if c == nil {
		return "credential_not_found"
	}
	if !c.DeletedAt.Time.IsZero() {
		return "credential_deleted"
	}
	if c.RevokedAt != nil && !c.RevokedAt.IsZero() {
		return "credential_revoked"
	}
	if !c.ExpiresAt.After(now) {
		return "credential_expired"
	}
	return ""
}

// authenticatePrivateKeyJWT 校验 private_key_jwt 断言（kid=credential.id）。
// 全部校验通过并在 Redis 原子占位 jti 成功才返回 credentialID；签名失败不占位。
func (h *ServiceAccountTokenHandler) authenticatePrivateKeyJWT(
	ctx context.Context,
	creds model.ServiceAccountCredentialEntityList,
	auth serviceAccountClientAuth,
	endpointURL string,
	now time.Time,
) (string, string) {
	unverified, _, err := jwt.NewParser().ParseUnverified(auth.assertion, jwt.MapClaims{})
	if err != nil || unverified == nil {
		return "", "assertion_malformed"
	}
	for _, forbidden := range []string{"jwk", "jku", "x5u", "x5c"} {
		if _, exists := unverified.Header[forbidden]; exists {
			return "", "assertion_forbidden_header"
		}
	}
	kid, _ := unverified.Header["kid"].(string)
	if strings.TrimSpace(kid) == "" {
		return "", "assertion_missing_kid"
	}
	alg, _ := unverified.Header["alg"].(string)

	var cred *model.ServiceAccountCredentialEntity
	for i := range creds {
		if creds[i].ID == kid {
			cred = &creds[i]
			break
		}
	}
	if cred == nil {
		return "", "unknown_kid"
	}
	if cred.CredentialType != model.ServiceAccountCredentialTypePublicKey {
		return "", "credential_type_mismatch"
	}
	if reason := credentialUnusableReason(cred, now); reason != "" {
		return "", reason
	}
	if string(cred.KeyAlgorithm) == "" || alg != string(cred.KeyAlgorithm) {
		return "", "assertion_alg_mismatch"
	}
	pub, err := serviceAccountPublicKeyFromJWK(cred.PublicKeyJWK, cred.KeyAlgorithm)
	if err != nil {
		glog.Warnf(ctx, "[middleware.ServiceAccountTokenHandler] stored public key invalid, credentialID:%s, err:%v", cred.ID, err)
		return "", "stored_public_key_invalid"
	}

	claims := &jwt.RegisteredClaims{}
	parsed, err := jwt.NewParser(jwt.WithValidMethods([]string{alg}), jwt.WithoutClaimsValidation()).ParseWithClaims(
		auth.assertion, claims, func(*jwt.Token) (any, error) { return pub, nil })
	if err != nil || parsed == nil || !parsed.Valid {
		return "", "assertion_bad_signature"
	}

	if claims.Issuer != auth.clientID || claims.Subject != auth.clientID {
		return "", "assertion_subject_mismatch"
	}
	if !claimStringsContain(claims.Audience, endpointURL) {
		return "", "assertion_bad_audience"
	}
	if claims.ExpiresAt == nil {
		return "", "assertion_missing_exp"
	}
	exp := claims.ExpiresAt.Time
	if !exp.After(now.Add(-serviceAccountAssertionClockSkew)) || exp.After(now.Add(serviceAccountAssertionMaxLifetime)) {
		return "", "assertion_exp_invalid"
	}
	if claims.IssuedAt != nil && claims.IssuedAt.Time.After(now.Add(serviceAccountAssertionClockSkew)) {
		return "", "assertion_iat_in_future"
	}
	if claims.ID == "" || utf8.RuneCountInString(claims.ID) > serviceAccountAssertionMaxJTILen {
		return "", "assertion_jti_invalid"
	}

	// 签名与声明全部通过之后、签发 token 之前：单条原子 SET NX EX 占位 jti。
	if dbclient.RedisCli == nil {
		return "", "replay_guard_unavailable"
	}
	ttlSec := int64(math.Ceil(exp.Sub(now).Seconds()))
	if ttlSec < 1 {
		ttlSec = 1
	}
	key := fmt.Sprintf("%s%s:%s", serviceAccountAssertionJTIKeyPref, cred.ID, claims.ID)
	ok, err := dbclient.RedisCli.SetNX(ctx, key, "1", time.Duration(ttlSec)*time.Second).Result()
	if err != nil || !ok {
		return "", "replay"
	}
	return cred.ID, ""
}

func claimStringsContain(values jwt.ClaimStrings, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// serviceAccountPublicKeyFromJWK 把存储的公开 JWK 载具转为验签公钥。
// 认证时再次按存储的 key_algorithm 与 use/key_ops 复核，不相信请求头。
func serviceAccountPublicKeyFromJWK(jwk model.ServiceAccountPublicKeyJWK, alg model.ServiceAccountKeyAlgorithm) (any, error) {
	if jwk.Alg != "" && jwk.Alg != string(alg) {
		return nil, fmt.Errorf("jwk alg %q != key algorithm %q", jwk.Alg, alg)
	}
	if jwk.Use != "" && jwk.Use != "sig" {
		return nil, fmt.Errorf("jwk use %q is not sig", jwk.Use)
	}
	if len(jwk.KeyOps) > 0 {
		hasVerify := false
		for _, op := range jwk.KeyOps {
			switch op {
			case "sign", "decrypt", "wrapKey":
				return nil, fmt.Errorf("jwk key_ops contains forbidden op %q", op)
			case "verify":
				hasVerify = true
			}
		}
		if !hasVerify {
			return nil, fmt.Errorf("jwk key_ops missing verify")
		}
	}

	switch alg {
	case model.ServiceAccountKeyAlgorithmRS256:
		if jwk.Kty != "RSA" {
			return nil, fmt.Errorf("jwk kty %q != RSA", jwk.Kty)
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil || len(nBytes) == 0 {
			return nil, fmt.Errorf("jwk n invalid")
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil || len(eBytes) == 0 {
			return nil, fmt.Errorf("jwk e invalid")
		}
		e := new(big.Int).SetBytes(eBytes)
		if !e.IsInt64() || e.Int64() < 3 {
			return nil, fmt.Errorf("jwk e invalid")
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(e.Int64())}
		if pub.N.BitLen() < 2048 {
			return nil, fmt.Errorf("jwk RSA modulus < 2048 bits")
		}
		return pub, nil
	case model.ServiceAccountKeyAlgorithmES256:
		if jwk.Kty != "EC" || jwk.Crv != "P-256" {
			return nil, fmt.Errorf("jwk kty/crv invalid for ES256")
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(jwk.X)
		if err != nil || len(xBytes) == 0 {
			return nil, fmt.Errorf("jwk x invalid")
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(jwk.Y)
		if err != nil || len(yBytes) == 0 {
			return nil, fmt.Errorf("jwk y invalid")
		}
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(xBytes), Y: new(big.Int).SetBytes(yBytes)}
		if !pub.Curve.IsOnCurve(pub.X, pub.Y) {
			return nil, fmt.Errorf("jwk EC point not on curve")
		}
		return pub, nil
	default:
		return nil, fmt.Errorf("unsupported key algorithm %q", alg)
	}
}

// ---------------------------------------------------------------------------
// resource / scope 解析
// ---------------------------------------------------------------------------

// parseServiceAccountResource 按原始 PostForm["resource"] 值切片判断：必须恰好一个非空值
// （重复键含一空一非空、空串、多值都 invalid_request），去首尾空白后 ≤255 字符。
func parseServiceAccountResource(r *http.Request) (string, bool) {
	values, ok := r.PostForm["resource"]
	if !ok || len(values) != 1 {
		return "", false
	}
	resource := strings.TrimSpace(values[0])
	if resource == "" || utf8.RuneCountInString(resource) > serviceAccountResourceMaxLen {
		return "", false
	}
	return resource, true
}

// parseServiceAccountScopes 按空格切分 scope，去重后保持首次出现顺序。
func parseServiceAccountScopes(r *http.Request) []string {
	raw := strings.Join(r.PostForm["scope"], " ")
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	fields := strings.Fields(raw)
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, len(fields))
	for _, s := range fields {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// ---------------------------------------------------------------------------
// last_used_at 节流
// ---------------------------------------------------------------------------

func (h *ServiceAccountTokenHandler) touchLastUsed(ctx context.Context, storage *oidcop.OIDCStorage, tenantID, credentialID string, now time.Time) {
	key := tenantID + ":" + credentialID
	h.lastUsedMu.Lock()
	if h.lastUsedAt == nil {
		h.lastUsedAt = make(map[string]time.Time)
	}
	if prev, ok := h.lastUsedAt[key]; ok && now.Sub(prev) < serviceAccountLastUsedThrottle {
		h.lastUsedMu.Unlock()
		return
	}
	h.lastUsedAt[key] = now
	h.lastUsedMu.Unlock()
	if err := storage.TouchServiceAccountCredentialLastUsed(ctx, tenantID, credentialID, now); err != nil {
		glog.Warnf(ctx, "[middleware.ServiceAccountTokenHandler] touch last_used_at fail, credentialID:%s, err:%v", credentialID, err)
	}
}

// ---------------------------------------------------------------------------
// 响应输出
// ---------------------------------------------------------------------------

func (h *ServiceAccountTokenHandler) abort(ctx *gin.Context, status int, code, desc, reason, clientID string) {
	glog.Warnf(ctx.Request.Context(), "[middleware.ServiceAccountTokenHandler] event=oauth_client_credentials outcome=%s error_reason=%s client_id=%s request_id=%s",
		code, reason, clientID, gincontext.GetRequestID(ctx))
	h.writeOAuthError(ctx, status, code, desc)
}

func (h *ServiceAccountTokenHandler) abortOAuthError(ctx *gin.Context, e *oauthTokenAbort) {
	h.abort(ctx, e.status, e.code, e.desc, e.reason, e.clientID)
}

func (h *ServiceAccountTokenHandler) writeOAuthError(ctx *gin.Context, status int, code, desc string) {
	ctx.Header("Content-Type", "application/json; charset=UTF-8")
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	if status == http.StatusUnauthorized {
		ctx.Header("WWW-Authenticate", `Basic realm="token"`)
	}
	ctx.AbortWithStatusJSON(status, serviceAccountTokenErrorResponse{Error: code, ErrorDescription: desc})
}

func (h *ServiceAccountTokenHandler) writeJSON(ctx *gin.Context, status int, body any) {
	ctx.Header("Content-Type", "application/json; charset=UTF-8")
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	ctx.Status(status)
	if data, err := json.Marshal(body); err == nil {
		_, _ = ctx.Writer.Write(data)
	}
}
