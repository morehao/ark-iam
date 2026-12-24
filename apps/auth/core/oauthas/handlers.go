package oauthas

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	o "authelia.com/provider/oauth2"
	h "authelia.com/provider/oauth2/handler/oauth2"
	"github.com/gin-gonic/gin"

	authmiddleware "github.com/morehao/ark-iam/apps/auth/middleware"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

// locationRecorder 捕获 Authelia 响应写入器产生的 302 Location（同意 POST 返回
// {continueURL} 而不直接重定向；不手写 iss/state/error 参数拼接）。
type locationRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newLocationRecorder() *locationRecorder {
	return &locationRecorder{header: http.Header{}}
}

func (r *locationRecorder) Header() http.Header { return r.header }
func (r *locationRecorder) WriteHeader(status int) {
	r.status = status
}
func (r *locationRecorder) Write(p []byte) (int, error) { return r.body.Write(p) }
func (r *locationRecorder) Location() string            { return r.header.Get("Location") }

func writeJSON(c *gin.Context, status int, body any) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.JSON(status, body)
}

func writeConsentError(c *gin.Context, status int, code, description string) {
	writeJSON(c, status, gin.H{"error": code, "error_description": description})
}

func writeDisabled(c *gin.Context) {
	writeJSON(c, http.StatusNotFound, gin.H{
		"error":             "invalid_request",
		"error_description": "resource authorization profile is disabled",
	})
}

func singleFormValue(v url.Values, key string) (string, bool) {
	vals, ok := v[key]
	if !ok || len(vals) != 1 {
		return "", false
	}
	val := vals[0]
	if val == "" || val != strings.TrimSpace(val) {
		return "", false
	}
	return val, true
}

// preflightAuthorize 在进入协议引擎前按原始参数层校验：
//   - response_type 恰为 code；
//   - resource 恰好一个非空值（缺 / 空 / 重复 / 多值都拒绝）；
//   - scope 非空、不得含 openid（openid+resource 本期明确不支持）；
//   - 强制 PKCE S256（code_challenge 非空且 code_challenge_method=S256）。
func preflightAuthorize(q url.Values) error {
	if rt, ok := singleFormValue(q, "response_type"); !ok || rt != "code" {
		return o.ErrInvalidRequest.WithHint("response_type must be exactly 'code'")
	}
	if _, ok := singleFormValue(q, "resource"); !ok {
		return o.ErrInvalidTarget.WithHint("exactly one non-empty 'resource' parameter is required")
	}
	if vals, ok := q["resource"]; ok && len(vals) == 1 && len(vals[0]) > 255 {
		return o.ErrInvalidTarget.WithHint("resource is too long")
	}
	scopeVals, ok := q["scope"]
	if !ok || len(scopeVals) != 1 {
		return o.ErrInvalidRequest.WithHint("exactly one 'scope' parameter is required")
	}
	scopes := normalizeScopeInput(scopeVals[0])
	if len(scopes) == 0 {
		return o.ErrInvalidRequest.WithHint("scope must not be empty")
	}
	for _, sc := range scopes {
		if sc == "openid" {
			return o.ErrInvalidRequest.WithHint("openid with resource is not supported in the resource_delegated profile")
		}
	}
	if challenge, ok := singleFormValue(q, "code_challenge"); !ok || challenge == "" {
		return o.ErrInvalidRequest.WithHint("PKCE S256 code_challenge is required")
	}
	if method, ok := singleFormValue(q, "code_challenge_method"); !ok || method != "S256" {
		return o.ErrInvalidRequest.WithHint("PKCE code_challenge_method must be S256")
	}
	if _, ok := q["request"]; ok {
		return o.ErrInvalidRequest.WithHint("request object is not supported")
	}
	if _, ok := q["request_uri"]; ok {
		return o.ErrInvalidRequest.WithHint("request_uri is not supported")
	}
	if raw, ok := singleFormValue(q, "redirect_uri"); !ok || raw == "" {
		return o.ErrInvalidRequest.WithHint("redirect_uri is required")
	}
	return nil
}

// buildErrorAuthorizeRequest 用原始 query 与（已解析的）客户端构造最小 AuthorizeRequest，
// 仅用于让 Authelia 的 WriteAuthorizeError 决定 302 redirect（带 error/state/iss）或 JSON。
func (a *Adapter) buildErrorAuthorizeRequest(q url.Values, client *resourceClient) *o.AuthorizeRequest {
	ar := o.NewAuthorizeRequest()
	ar.Client = client
	ar.Form = cloneValues(q)
	ar.State = q.Get("state")
	ar.ResponseTypes = o.Arguments{"code"}
	if raw := q.Get("redirect_uri"); raw != "" {
		if u, err := url.Parse(raw); err == nil {
			ar.RedirectURI = u
		}
	}
	ar.RequestedScope = normalizeScopeInput(q.Get("scope"))
	if vals := q["resource"]; len(vals) > 0 {
		ar.RequestedResource = append(o.Arguments(nil), vals...)
	}
	return ar
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vals := range v {
		out[k] = append([]string(nil), vals...)
	}
	return out
}

// writeAuthorizePreflightError 在原始参数/客户端预检失败时安全地写错误：
// 仅当客户端可解析且 redirect_uri 通过严格匹配时才 302（Authelia 负责 state/iss）；
// 否则直接 JSON 错误（不向未登记地址重定向）。
func (a *Adapter) writeAuthorizePreflightError(c *gin.Context, q url.Values, fallbackClient *resourceClient, err error) {
	ctx := authmiddleware.RequestContext(c)
	var ar *o.AuthorizeRequest
	client := fallbackClient
	if client == nil {
		if cid := q.Get("client_id"); cid != "" {
			if cl, cErr := a.clientForHydration(ctx, cid); cErr == nil {
				client = cl
			}
		}
	}
	if client != nil {
		if _, ok := matchRedirectURI(client, q.Get("redirect_uri")); ok {
			ar = a.buildErrorAuthorizeRequest(q, client)
		}
	}
	if ar == nil {
		ar = o.NewAuthorizeRequest()
		ar.State = q.Get("state")
	}
	a.provider.WriteAuthorizeError(ctx, c.Writer, ar, err)
}

func oauthErrorForAdmission(err error) error {
	switch {
	case errors.Is(err, ErrResourceUnavailable):
		return o.ErrInvalidTarget.WithHint("resource is unavailable")
	case errors.Is(err, ErrScopeNotAllowed):
		return o.ErrInvalidScope.WithHint("requested scope is not allowed for this resource")
	case errors.Is(err, ErrAdmissionDenied):
		return o.ErrAccessDenied.WithHint("access is no longer allowed")
	default:
		return o.ErrServerError
	}
}

// Authorize 是资源 profile 的 GET /oidc/authorize 处理器（由 T13 门面按 profile 路由）。
//
// 流程：原始参数层校验 → 严格 redirect 匹配 → NewAuthorizeRequest（客户端 / scope /
// resource 目录校验）→ 复用 SSO 会话 → 实时准入 → 建授权事务（Redis）→ 302 到独立
// 同意入口 GET /oauth/resource/consent?consent_token=...。错误按 RFC 9207 302 回已登记
// redirect_uri（带 error/state/iss）；未登记 redirect / 未知客户端直接 JSON 错误。
func (a *Adapter) Authorize(c *gin.Context) {
	if !a.Enabled() {
		writeDisabled(c)
		return
	}
	ctx := authmiddleware.RequestContext(c)
	if c.Request.Method != http.MethodGet {
		a.writeAuthorizePreflightError(c, c.Request.URL.Query(), nil, o.ErrInvalidRequest.WithHint("authorize endpoint accepts GET only"))
		return
	}
	q := c.Request.URL.Query()

	client, clientErr := a.resolveClient(ctx, q.Get("client_id"))
	if clientErr != nil {
		var fallback *resourceClient
		if client != nil {
			fallback = client
		}
		a.writeAuthorizePreflightError(c, q, fallback, clientErr)
		return
	}
	if _, ok := matchRedirectURI(client, q.Get("redirect_uri")); !ok {
		a.writeAuthorizePreflightError(c, q, client, o.ErrInvalidRequest.WithHint("redirect_uri is not registered or not allowed for the resource profile"))
		return
	}
	if err := preflightAuthorize(q); err != nil {
		a.writeAuthorizePreflightError(c, q, client, err)
		return
	}

	ar, err := a.provider.NewAuthorizeRequest(ctx, c.Request)
	if err != nil {
		a.provider.WriteAuthorizeError(ctx, c.Writer, ar, err)
		return
	}

	audience, _ := singleFormValue(q, "resource")
	resource, rErr := a.loadResourceByAudience(ctx, audience)
	if rErr != nil {
		a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrServerError)
		return
	}
	if resource == nil || resource.Status != model.APIResourceStatusEnable ||
		resource.ResourceKind != model.APIResourceKindMCP ||
		resource.VerificationStatus != model.APIResourceVerificationStatusVerified ||
		resource.AppID == "" || resource.OwnerTenantID == "" {
		a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrInvalidTarget.WithHint("resource is not a verified, enabled MCP resource"))
		return
	}

	sess, sErr := a.sessionResolver.Resolve(ctx, c.Request)
	if sErr != nil {
		switch {
		case errors.Is(sErr, ErrNoLoginSession):
			if a.loginURL != "" {
				redirectTo := a.loginURL + "?return_to=" + url.QueryEscape(c.Request.URL.RequestURI())
				c.Header("Cache-Control", "no-store")
				c.Header("Location", redirectTo)
				c.Status(http.StatusFound)
				return
			}
			a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrLoginRequired)
		case errors.Is(sErr, ErrTenantSelectionRequired):
			a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrLoginRequired.WithHint("tenant selection required"))
		case errors.Is(sErr, ErrNoTenantMembership):
			a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrAccessDenied)
		default:
			a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrServerError)
		}
		return
	}

	scopes := append([]string(nil), ar.GetRequestedScopes()...)
	if _, aErr := a.validateAdmission(ctx, admissionInput{
		TenantID:       sess.TenantID,
		PersonID:       sess.PersonID,
		TenantMemberID: sess.TenantMemberID,
		ResourceID:     resource.ID,
		Scopes:         scopes,
	}); aErr != nil {
		a.provider.WriteAuthorizeError(ctx, c.Writer, ar, oauthErrorForAdmission(aErr))
		return
	}

	if promptHasNone(q.Get("prompt")) {
		a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrConsentRequired)
		return
	}

	// 服务端授权事务：scope 只能来自此处（客户端请求 + 实时准入过滤），之后页面不可扩大。
	for _, sc := range scopes {
		ar.GrantScope(sc)
	}
	ar.GrantResource(audience)

	now := a.now().UTC()
	requestID := ar.GetID()
	reqAt := ar.GetRequestedAt().UTC()
	tx := &authRequestTx{
		RequestID:        requestID,
		ClientID:         client.GetID(),
		ClientKind:       client.clientKind,
		ResourceID:       resource.ID,
		ResourceAudience: audience,
		PersonID:         sess.PersonID,
		TenantID:         sess.TenantID,
		TenantMemberID:   sess.TenantMemberID,
		SessionID:        sess.SessionID,
		AuthTime:         sess.AuthTime,
		AMR:              append([]string(nil), sess.AMR...),
		Scopes:           append([]string(nil), scopes...),
		RedirectURI:      q.Get("redirect_uri"),
		State:            ar.GetState(),
		Form:             formToPayload(q),
		RequestedAt:      &reqAt,
		ExpiresAt:        now.Add(a.authTTL),
	}
	if err := a.saveAuthRequestTx(ctx, tx); err != nil {
		a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrServerError)
		return
	}
	consentToken, err := a.issueConsentToken(ctx, &consentRecord{
		AuthRequestID:  requestID,
		SessionID:      sess.SessionID,
		PersonID:       sess.PersonID,
		TenantID:       sess.TenantID,
		ScopesSnapshot: append([]string(nil), scopes...),
		ExpiresAt:      now.Add(a.consentTTL),
	})
	if err != nil {
		_ = a.deleteAuthRequestTx(ctx, requestID)
		a.provider.WriteAuthorizeError(ctx, c.Writer, ar, o.ErrServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Header("Location", a.consentURL+"?consent_token="+url.QueryEscape(consentToken))
	c.Status(http.StatusFound)
}

func promptHasNone(raw string) bool {
	for _, p := range strings.Fields(raw) {
		if p == "none" {
			return true
		}
	}
	return false
}

// verifyConsentSessionAndTx 校验 consentToken 绑定的会话与授权事务一致。
func verifyConsentSessionAndTx(rec *consentRecord, tx *authRequestTx, sess *LoginSession, now time.Time) bool {
	if rec == nil || tx == nil || sess == nil {
		return false
	}
	if !rec.ExpiresAt.IsZero() && !rec.ExpiresAt.After(now) {
		return false
	}
	if rec.SessionID != sess.SessionID || rec.PersonID != sess.PersonID || rec.TenantID != sess.TenantID {
		return false
	}
	if tx.SessionID != rec.SessionID || tx.PersonID != rec.PersonID || tx.TenantID != rec.TenantID {
		return false
	}
	if !scopesEqual(tx.Scopes, rec.ScopesSnapshot) {
		return false
	}
	return true
}

// ConsentGet 是 GET /oauth/resource/consent 的 JSON 处理器：不消费 consentToken，
// 返回 ResourceConsentContext（客户端 / 租户 / 资源 / scope 只来自服务端授权事务）。
func (a *Adapter) ConsentGet(c *gin.Context) {
	if !a.Enabled() {
		writeDisabled(c)
		return
	}
	ctx := authmiddleware.RequestContext(c)
	token := c.Query("consent_token")
	if token == "" {
		token = c.Query("consentToken")
	}
	if token == "" {
		writeConsentError(c, http.StatusForbidden, "invalid_request", "consent_token is required")
		return
	}
	sess, err := a.sessionResolver.Resolve(ctx, c.Request)
	if err != nil {
		writeConsentError(c, http.StatusForbidden, "login_required", "a valid login session is required")
		return
	}
	rec, err := a.peekConsentToken(ctx, token)
	if err != nil || rec == nil {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "consent token is invalid or expired")
		return
	}
	if rec.SessionID != sess.SessionID || rec.PersonID != sess.PersonID || rec.TenantID != sess.TenantID {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "consent token does not match the current session")
		return
	}
	tx, err := a.loadAuthRequestTx(ctx, rec.AuthRequestID)
	if err != nil || tx == nil {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "authorization request expired or already handled")
		return
	}
	if !verifyConsentSessionAndTx(rec, tx, sess, a.now().UTC()) {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "consent token binding mismatch")
		return
	}
	// 重新做实时准入：页面展示前若权限已被收回，直接拒绝（不展示可批准的空壳）。
	if _, aErr := a.validateAdmission(ctx, admissionInput{
		TenantID:       tx.TenantID,
		PersonID:       tx.PersonID,
		TenantMemberID: tx.TenantMemberID,
		ResourceID:     tx.ResourceID,
		Scopes:         tx.Scopes,
	}); aErr != nil {
		writeConsentError(c, http.StatusForbidden, "access_denied", "authorization is no longer allowed")
		return
	}
	out, err := a.buildConsentContext(ctx, tx, sess, token)
	if err != nil {
		if errors.Is(err, ErrResourceUnavailable) {
			writeConsentError(c, http.StatusForbidden, "access_denied", "resource is no longer available")
			return
		}
		writeConsentError(c, http.StatusInternalServerError, "server_error", "failed to load consent context")
		return
	}
	writeJSON(c, http.StatusOK, out)
}

// consentSubmitReq 是 POST /oauth/resource/consent 的请求体：页面只能提交同意/拒绝决定，
// 不能传 scope / client / tenant（即使传了也被忽略，不参与授权）。
type consentSubmitReq struct {
	ConsentToken string `json:"consentToken"`
	Decision     string `json:"decision"`
}

// ConsentPost 是 POST /oauth/resource/consent 的 JSON 处理器：
//   - 严格 Origin / Sec-Fetch-Site（中间件 + handler 双重校验）；
//   - 一次性 consentToken 先 GETDEL 原子消费，再校验 session / authRequestID / scope 快照；
//   - approve：事务内写 grant（唯一键、version+1、scopes 并集）→ 发授权码 → 返回
//     {continueURL}（带 code/state/iss）；deny：不写 grant，返回带 error=access_denied
//     的 {continueURL}。
func (a *Adapter) ConsentPost(c *gin.Context) {
	if !a.Enabled() {
		writeDisabled(c)
		return
	}
	ctx := authmiddleware.RequestContext(c)
	// Origin 是主判定（同源或显式白名单）；仅当 Origin 缺失时才用 Sec-Fetch-Site 兜底：
	// 无 Origin 且跨站 → 拒。显式白名单 Origin 即使 Sec-Fetch-Site=cross-site 也允许
	// （管理员显式配置的受信来源）。SameSite 只作纵深，不作唯一依据。
	origin := c.GetHeader("Origin")
	if !a.ConsentOriginAllowed(origin, c.Request) ||
		(origin == "" && !consentFetchSiteOK(c.GetHeader("Sec-Fetch-Site"))) {
		writeConsentError(c, http.StatusForbidden, "invalid_request", "cross-site consent submission is not allowed")
		return
	}
	var req consentSubmitReq
	ct := c.GetHeader("Content-Type")
	if mediaType, _, mErr := mime.ParseMediaType(ct); mErr == nil && mediaType == "application/x-www-form-urlencoded" {
		if err := c.Request.ParseForm(); err != nil {
			writeConsentError(c, http.StatusBadRequest, "invalid_request", "invalid form body")
			return
		}
		req.ConsentToken = c.Request.PostForm.Get("consentToken")
		req.Decision = c.Request.PostForm.Get("decision")
	} else {
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, 16*1024))
		if err != nil || len(bytes.TrimSpace(body)) == 0 {
			writeConsentError(c, http.StatusBadRequest, "invalid_request", "empty or invalid JSON body")
			return
		}
		if err := json.Unmarshal(body, &req); err != nil {
			writeConsentError(c, http.StatusBadRequest, "invalid_request", "invalid JSON body")
			return
		}
	}
	if strings.TrimSpace(req.ConsentToken) == "" {
		writeConsentError(c, http.StatusForbidden, "invalid_request", "consentToken is required")
		return
	}
	if req.Decision != "approve" && req.Decision != "deny" {
		writeConsentError(c, http.StatusBadRequest, "invalid_request", "decision must be approve or deny")
		return
	}
	sess, err := a.sessionResolver.Resolve(ctx, c.Request)
	if err != nil {
		writeConsentError(c, http.StatusForbidden, "login_required", "a valid login session is required")
		return
	}

	// 原子消费：不存在 / 已用 / 过期都在此失败（重放拒绝）。
	rec, err := a.consumeConsentToken(ctx, req.ConsentToken)
	if err != nil || rec == nil {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "consent token is invalid, expired, or already used")
		return
	}
	if rec.SessionID != sess.SessionID || rec.PersonID != sess.PersonID || rec.TenantID != sess.TenantID {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "consent token does not match the current session")
		return
	}
	tx, err := a.loadAuthRequestTx(ctx, rec.AuthRequestID)
	if err != nil || tx == nil {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "authorization request expired or already handled")
		return
	}
	if !verifyConsentSessionAndTx(rec, tx, sess, a.now().UTC()) {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "consent token binding mismatch")
		return
	}

	client, err := a.clientForHydration(ctx, tx.ClientID)
	if err != nil {
		writeConsentError(c, http.StatusForbidden, "invalid_consent_token", "client is no longer resolvable")
		return
	}

	// deny：不写 grant；清掉授权事务，返回带 OAuth 错误（access_denied/state/iss）的继续 URL。
	if req.Decision == "deny" {
		a.writeConsentAudit(ctx, nil, model.AuditActionConsentDeny, tx, "", 0, map[string]any{
			"resourceID": tx.ResourceID,
			"clientKind": tx.ClientKind,
			"decision":   "deny",
		})
		_ = a.deleteAuthRequestTx(ctx, tx.RequestID)
		ar, aErr := a.buildAuthorizeRequest(tx, client)
		if aErr != nil {
			writeConsentError(c, http.StatusInternalServerError, "server_error", "failed to build continue URL")
			return
		}
		recorder := newLocationRecorder()
		a.provider.WriteAuthorizeError(ctx, recorder, ar, o.ErrAccessDenied)
		loc := recorder.Location()
		if loc == "" {
			writeConsentError(c, http.StatusInternalServerError, "server_error", "failed to build continue URL")
			return
		}
		writeJSON(c, http.StatusOK, gin.H{"continueURL": loc})
		return
	}

	// approve：再次实时准入（页面停留期间成员/订阅/scope 可能变化）。
	if _, aErr := a.validateAdmission(ctx, admissionInput{
		TenantID:       tx.TenantID,
		PersonID:       tx.PersonID,
		TenantMemberID: tx.TenantMemberID,
		ResourceID:     tx.ResourceID,
		Scopes:         tx.Scopes,
	}); aErr != nil {
		_ = a.deleteAuthRequestTx(ctx, tx.RequestID)
		writeConsentError(c, http.StatusForbidden, "access_denied", "authorization is no longer allowed")
		return
	}

	version, err := a.approveConsent(ctx, tx)
	if err != nil {
		switch {
		case errors.Is(err, ErrScopeNotAllowed):
			writeConsentError(c, http.StatusForbidden, "invalid_scope", "requested scope is no longer allowed")
		case errors.Is(err, ErrResourceUnavailable), errors.Is(err, ErrAdmissionDenied):
			writeConsentError(c, http.StatusForbidden, "access_denied", "authorization is no longer allowed")
		default:
			writeConsentError(c, http.StatusInternalServerError, "server_error", "failed to record consent")
		}
		return
	}

	ar, err := a.buildAuthorizeRequest(tx, client)
	if err != nil {
		writeConsentError(c, http.StatusInternalServerError, "server_error", "failed to build authorization request")
		return
	}
	session := authorizeSessionFromTx(tx)
	respCtx := withGrantVersion(ctx, version)
	resp, err := a.provider.NewAuthorizeResponse(respCtx, ar, session)
	if err != nil {
		a.provider.WriteAuthorizeError(ctx, c.Writer, ar, err)
		return
	}
	recorder := newLocationRecorder()
	a.provider.WriteAuthorizeResponse(respCtx, recorder, ar, resp)
	loc := recorder.Location()
	if loc == "" {
		writeConsentError(c, http.StatusInternalServerError, "server_error", "failed to build authorization response")
		return
	}
	_ = a.deleteAuthRequestTx(ctx, tx.RequestID)
	writeJSON(c, http.StatusOK, gin.H{"continueURL": loc})
}

// ConsentOriginAllowed 判断 Origin 是否同源或在显式白名单内（同意入口专用，独立于
// /oidc 的宽 CORS）。空 Origin（非浏览器 / 同源导航）返回 true；"null" 拒绝。
func (a *Adapter) ConsentOriginAllowed(origin string, r *http.Request) bool {
	if origin == "" {
		return true
	}
	if origin == "null" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Path != "" {
		return false
	}
	og := strings.ToLower(u.Scheme + "://" + u.Host)
	if r != nil {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if xfp := r.Header.Get("X-Forwarded-Proto"); xfp != "" {
			scheme = strings.ToLower(strings.TrimSpace(strings.Split(xfp, ",")[0]))
		}
		if r.Host != "" && og == scheme+"://"+strings.ToLower(r.Host) {
			return true
		}
	}
	if a == nil {
		return false
	}
	for _, allowed := range a.allowedOrigins {
		if allowed == og {
			return true
		}
	}
	return false
}

func consentFetchSiteOK(site string) bool {
	if site == "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "same-origin", "none":
		return true
	default:
		return false
	}
}

// Token 是资源 profile 的 POST /oidc/oauth/token 处理器（由 T13 门面按 profile 路由）。
//
// 只处理 authorization_code / refresh_token；凭证 profile 必须已经在路由层按
// LookupCredentialProfile 定位（本 handler 不做 fallback，失败即 invalid_grant /
// invalid_target）。换码 / 刷新前实时核对 grant 状态、version 快照、成员 / 订阅 /
// 应用 / 资源 / scope 准入；写入由 store 事务完成（行锁 + 快照复核在事务内重做）。
func (a *Adapter) Token(c *gin.Context) {
	if !a.Enabled() {
		writeDisabled(c)
		return
	}
	ctx := authmiddleware.RequestContext(c)
	if err := c.Request.ParseForm(); err != nil {
		a.provider.WriteAccessError(ctx, c.Writer, nil, o.ErrInvalidRequest.WithHint("invalid form body"))
		return
	}
	form := c.Request.PostForm
	grantType := form.Get("grant_type")
	if grantType != "authorization_code" && grantType != "refresh_token" {
		a.provider.WriteAccessError(ctx, c.Writer, nil, o.ErrUnsupportedGrantType)
		return
	}
	rawResource, ok := singleFormValue(form, "resource")
	if !ok {
		a.provider.WriteAccessError(ctx, c.Writer, nil, o.ErrInvalidTarget.WithHint("exactly one non-empty resource is required"))
		return
	}
	// 原始 scope 参数：若提供，不得扩大已授予范围（在此先做一次原始校验，之后 Authelia 再校验）。
	var rawScopes []string
	if vals, exist := form["scope"]; exist {
		if len(vals) != 1 {
			a.provider.WriteAccessError(ctx, c.Writer, nil, o.ErrInvalidRequest.WithHint("scope parameter must not be repeated"))
			return
		}
		rawScopes = normalizeScopeInput(vals[0])
	}

	req, err := a.provider.NewAccessRequest(ctx, c.Request, &h.JWTSession{})
	if err != nil {
		a.provider.WriteAccessError(ctx, c.Writer, req, err)
		return
	}
	if req == nil {
		a.provider.WriteAccessError(ctx, c.Writer, nil, o.ErrServerError)
		return
	}

	// 绑定核验：grant 状态 / version 快照 / 资源精确匹配 / 成员 / 订阅 / 应用 / scope。
	if vErr := a.validateTokenGrant(ctx, req, grantType, form, rawResource, rawScopes); vErr != nil {
		a.provider.WriteAccessError(ctx, c.Writer, req, vErr)
		return
	}

	out, err := a.provider.NewAccessResponse(ctx, req)
	if err != nil {
		a.provider.WriteAccessError(ctx, c.Writer, req, err)
		return
	}
	a.provider.WriteAccessResponse(ctx, c.Writer, req, out)
}

// validateTokenGrant 在 NewAccessRequest 之后、NewAccessResponse 之前做绑定与实时准入；
// 注意：授权码消费 / 刷新轮换事务内，store 还会加行锁重做同一组核对。
func (a *Adapter) validateTokenGrant(ctx context.Context, req o.AccessRequester, grantType string, form url.Values,
	rawResource string, rawScopes []string) error {
	cctx := dbclient.CrossTenantContext(ctx)
	opts := a.store.daoOpts()

	// 1) 定位原始协议态行，读取签发时 grant.version 快照。
	var snapshot int
	switch grantType {
	case "authorization_code":
		code := form.Get("code")
		if code == "" {
			return o.ErrInvalidRequest.WithHint("code is required")
		}
		sig := a.hmacStrategy.AuthorizeCodeSignature(ctx, code)
		row, err := dao.NewOAuthAuthCodeDao(opts...).GetByCodeHash(cctx, sha256Hex(sig))
		if err != nil {
			return o.ErrServerError
		}
		if row == nil {
			return o.ErrInvalidGrant
		}
		snapshot = getPayloadGrantVersion(&row.Payload)
	case "refresh_token":
		rt := form.Get("refresh_token")
		if rt == "" {
			return o.ErrInvalidRequest.WithHint("refresh_token is required")
		}
		sig := a.hmacStrategy.RefreshTokenSignature(ctx, rt)
		row, err := dao.NewOAuthRefreshTokenDao(opts...).GetByTokenHash(cctx, sha256Hex(sig))
		if err != nil {
			return o.ErrServerError
		}
		if row == nil {
			return o.ErrInvalidGrant
		}
		snapshot = getPayloadGrantVersion(&row.Payload)
	default:
		return o.ErrUnsupportedGrantType
	}

	// 2) 按 request_id 定位 grant 并核对 status=active / version 快照。
	grant, err := a.store.grantByRequestID(ctx, req.GetID())
	if err != nil {
		return o.ErrServerError
	}
	if grant == nil || grant.Status != model.OAuthGrantStatusActive || snapshot <= 0 || grant.Version != snapshot {
		return o.ErrInvalidGrant
	}

	// 3) 资源精确匹配（raw resource → 资源目录 → 必须等于 grant 绑定的资源）。
	resource, err := a.loadResourceByAudience(ctx, rawResource)
	if err != nil {
		return o.ErrServerError
	}
	if resource == nil || resource.ID != grant.ResourceID {
		return o.ErrInvalidTarget
	}

	// 4) 会话 / 客户端 / 授权绑定一致。
	sess := sessionToPayload(req.GetSession())
	clientID := ""
	if req.GetClient() != nil {
		clientID = req.GetClient().GetID()
	}
	if sess.TenantID != grant.TenantID || sess.PersonID != grant.PersonID ||
		sess.TenantMemberID != grant.TenantMemberID || clientID != grant.ClientID {
		return o.ErrInvalidGrant
	}

	// 5) scope 不得超出授权（原始请求的 scope 参数 + Authelia 计算的 granted scopes）。
	grantScopeSet := make(map[string]struct{}, len(grant.Scopes))
	for _, s := range grant.Scopes {
		grantScopeSet[s] = struct{}{}
	}
	for _, s := range rawScopes {
		if _, ok := grantScopeSet[s]; !ok {
			return o.ErrInvalidScope.WithHint("requested scope exceeds the original grant")
		}
	}
	scopes := append([]string(nil), req.GetGrantedScopes()...)
	if len(scopes) == 0 {
		scopes = append([]string(nil), req.GetRequestedScopes()...)
	}
	for _, s := range scopes {
		if _, ok := grantScopeSet[s]; !ok {
			return o.ErrInvalidScope.WithHint("granted scope exceeds the original grant")
		}
	}

	// 6) 实时准入：成员 / 租户 / 订阅 / 应用 / 资源 / 启用 scope。
	if _, aErr := a.validateAdmission(ctx, admissionInput{
		TenantID:       grant.TenantID,
		PersonID:       grant.PersonID,
		TenantMemberID: grant.TenantMemberID,
		ResourceID:     grant.ResourceID,
		Scopes:         scopes,
	}); aErr != nil {
		if errors.Is(aErr, ErrResourceUnavailable) {
			return o.ErrInvalidTarget
		}
		if errors.Is(aErr, ErrScopeNotAllowed) {
			return o.ErrInvalidGrant
		}
		if errors.Is(aErr, ErrAdmissionDenied) {
			return o.ErrInvalidGrant
		}
		return o.ErrServerError
	}
	return nil
}

// Revoke 是资源 profile 的 POST /oidc/revoke 处理器（RFC 7009；client 认证 + 只能撤自己的 token，
// 不泄露 token 存在性）。撤销写本刷新族 / access token 存根；grant 级撤销由管理面同事务写。
func (a *Adapter) Revoke(c *gin.Context) {
	if !a.Enabled() {
		writeDisabled(c)
		return
	}
	ctx := authmiddleware.RequestContext(c)
	err := a.provider.NewRevocationRequest(ctx, c.Request)
	a.provider.WriteRevocationResponse(ctx, c.Writer, err)
}

// Introspect 是资源 profile 的 POST /oidc/oauth/introspect 处理器（RFC 7662；按 profile 路由
// 后只面向资源 profile 令牌；需要客户端认证，public client 不可调用）。
func (a *Adapter) Introspect(c *gin.Context) {
	if !a.Enabled() {
		writeDisabled(c)
		return
	}
	ctx := authmiddleware.RequestContext(c)
	resp, err := a.provider.NewIntrospectionRequest(ctx, c.Request, &h.JWTSession{})
	if err != nil {
		a.provider.WriteIntrospectionError(ctx, c.Writer, c.Request, err)
		return
	}
	a.provider.WriteIntrospectionResponse(ctx, c.Writer, resp)
}
