package oidcop

import (
	"context"
	"crypto/rsa"
	"fmt"
	"sort"
	"strings"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/morehao/ark-iam/pkg/core/application"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objauth"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/glog"
)

// ctxKey 使用私有类型标记，避免与其它 context key 冲突（导出值、私有类型，
// 同 http.ServerContextKey 的惯用法：外部只能使用这两个 key，不能定义同类型新 key）。
type ctxKey string

// TenantHintKey 承载 authorize 请求的租户跳转 hint（经 req.Context() 传递到 op.Storage）。
const TenantHintKey ctxKey = "iam.tenantHint"

// ResourceHintKey 承载 token 端点的 RFC 8707 resource 参数（经 req.Context() 传递到 op.Storage）。
const ResourceHintKey ctxKey = "iam.resource"

// SSOSessionHintKey 承载 end_session 请求的 SSO 会话 ID（从 cookie 解析，经 req.Context() 传递）。
// 供 TerminateSessionFromRequest 在无 id_token_hint 时仍能确定撤销目标 person。
const SSOSessionHintKey ctxKey = "iam.ssoSession"

// ExplicitPostLogoutRedirectKey 承载 end_session 请求「是否显式提供了 post_logout_redirect_uri」
// 的请求元数据（query 或 POST form 任一处给出即 true，由 ctroidc.EndSession 在进 op.Provider
// 之前解析，经 req.Context() 传递）。
//
// 只用于**限制自定义登出落地页的替换**：只有「默认登出路径」（本次未显式提供回调）才允许被
// logged_out_page_url 替换。绝不能把它当成目标地址或身份来源——目标始终来自已验证的配置 /
// OP 校验过的 post_logout_redirect_uri。
const ExplicitPostLogoutRedirectKey ctxKey = "iam.explicitPostLogoutRedirect"

type AuthRequest struct {
	ID            string              `json:"id"`
	ClientID      string              `json:"client_id"`
	RedirectURI   string              `json:"redirect_uri"`
	State         string              `json:"state"`
	Scopes        []string            `json:"scopes"`
	ResponseType  oidc.ResponseType   `json:"response_type"`
	ResponseMode  oidc.ResponseMode   `json:"response_mode"`
	Nonce         string              `json:"nonce"`
	CodeChallenge *oidc.CodeChallenge `json:"code_challenge,omitempty"`
	Subject       string              `json:"subject"`
	AuthTime      time.Time           `json:"auth_time"`
	AMR           []string            `json:"amr"`
	ACR           string              `json:"acr"`
	Audience      []string            `json:"audience"`
	DoneFlag      bool                `json:"done_flag"`
	ExpiresAt     time.Time           `json:"expires_at"`
	TenantID      string              `json:"tenant_id"`
	SessionID     string              `json:"session_id"`
	// Issuer 授权请求固化所属 issuer（创建时的 Host 派生）；code 兑换时校验请求 issuer 一致，
	// 防 A issuer 的 code 在 B issuer 兑换（见 docs/design/system-design.md §2.4、§7.2）。
	Issuer string `json:"issuer,omitempty"`
	// H5：prompt / max_age 必须持久化，静默续登（CompleteLoginBySession）时校验：
	// prompt=login 强制重新认证；authTime+max_age 超期后禁止静默完成。
	Prompt []string `json:"prompt,omitempty"`
	MaxAge *uint    `json:"max_age,omitempty"`
	// SystemIssued 标记本授权请求是**系统级静默签发**（如 external/exchange 外部身份联邦），
	// 而非终端用户登录某个业务应用的授权码流。置真时豁免应用准入门禁（appAccessTokenGate）：
	// 该 token 服务的是外部 IdP 与服务端之间的身份桥接，不对应成员对某个 application 的准入
	// （不变式 I4 的语义是「成员是否被准入其登录的业务应用」，系统签发无此语义）。
	// 仅内存构造时设置，不持久化、不下发。
	SystemIssued bool `json:"-"`
}

func (a *AuthRequest) GetID() string                         { return a.ID }
func (a *AuthRequest) GetACR() string                        { return a.ACR }
func (a *AuthRequest) GetAMR() []string                      { return a.AMR }
func (a *AuthRequest) GetAudience() []string                 { return a.Audience }
func (a *AuthRequest) GetAuthTime() time.Time                { return a.AuthTime }
func (a *AuthRequest) GetClientID() string                   { return a.ClientID }
func (a *AuthRequest) GetCodeChallenge() *oidc.CodeChallenge { return a.CodeChallenge }
func (a *AuthRequest) GetNonce() string                      { return a.Nonce }
func (a *AuthRequest) GetRedirectURI() string                { return a.RedirectURI }
func (a *AuthRequest) GetResponseType() oidc.ResponseType    { return a.ResponseType }
func (a *AuthRequest) GetResponseMode() oidc.ResponseMode    { return a.ResponseMode }
func (a *AuthRequest) GetScopes() []string                   { return a.Scopes }
func (a *AuthRequest) GetState() string                      { return a.State }
func (a *AuthRequest) GetSubject() string                    { return a.Subject }
func (a *AuthRequest) Done() bool                            { return a.DoneFlag }
func (a *AuthRequest) GetTenantID() string                   { return a.TenantID }
func (a *AuthRequest) GetSessionID() string                  { return a.SessionID }

type OIDCStorage struct {
	protocolStore   ProtocolStateStore
	persistentStore *PersistentStore
	signingKey      *rsa.PrivateKey
	signingKeyID    string
	// publishedKeys 是经 /oidc/keys 发布的全部公钥（kid → 公钥），
	// 含当前 active 与轮换过渡期内的旧 key；校验方按 kid 取键，因此多 key 对其透明。
	publishedKeys map[string]*rsa.PublicKey
}

// NewOIDCStorage 构造 OP storage。
//
// signingKey/keyID 为**当前 active** 的签名密钥；publishedKeys 可选，为该 OP
// 需要对外发布的全部公钥（active + 过渡期旧 key）。省略时退化为只发布 active
// 公钥，即原有单 key 行为（零破坏迁移）。
func NewOIDCStorage(protocolStore ProtocolStateStore, persistentStore *PersistentStore, signingKey *rsa.PrivateKey, keyID string, publishedKeys ...map[string]*rsa.PublicKey) *OIDCStorage {
	storage := &OIDCStorage{
		protocolStore:   protocolStore,
		persistentStore: persistentStore,
		signingKey:      signingKey,
		signingKeyID:    keyID,
	}
	switch {
	case len(publishedKeys) > 0 && len(publishedKeys[0]) > 0:
		storage.publishedKeys = make(map[string]*rsa.PublicKey, len(publishedKeys[0]))
		for kid, key := range publishedKeys[0] {
			if kid == "" || key == nil {
				continue
			}
			storage.publishedKeys[kid] = key
		}
	case signingKey != nil:
		storage.publishedKeys = map[string]*rsa.PublicKey{keyID: &signingKey.PublicKey}
	}
	return storage
}

// PublishedKeys 返回本 OP 当前发布的全部公钥副本（供进程内 RP 直接构造 KeySource，
// 避免单体部署下走网络回环取 JWKS）。
func (s *OIDCStorage) PublishedKeys() map[string]*rsa.PublicKey {
	out := make(map[string]*rsa.PublicKey, len(s.publishedKeys))
	for kid, key := range s.publishedKeys {
		out[kid] = key
	}
	return out
}

var _ op.Storage = (*OIDCStorage)(nil)

func (s *OIDCStorage) Health(ctx context.Context) error {
	return s.protocolStore.Health(ctx)
}

func (s *OIDCStorage) GetClientByClientID(ctx context.Context, clientID string) (op.Client, error) {
	return s.persistentStore.GetClientByClientID(ctx, clientID)
}

func (s *OIDCStorage) AuthorizeClientIDSecret(ctx context.Context, clientID, clientSecret string) error {
	return s.persistentStore.AuthorizeClientIDSecret(ctx, clientID, clientSecret)
}

func (s *OIDCStorage) SetUserinfoFromScopes(ctx context.Context, userinfo *oidc.UserInfo, userID, clientID string, scopes []string) error {
	return s.persistentStore.SetUserinfoFromScopes(ctx, userinfo, userID, clientID, scopes)
}

func (s *OIDCStorage) SetUserinfoFromToken(ctx context.Context, userinfo *oidc.UserInfo, tokenID, subject, origin string) error {
	return s.persistentStore.SetUserinfoFromToken(ctx, userinfo, tokenID, subject, origin)
}

func (s *OIDCStorage) SetIntrospectionFromToken(ctx context.Context, introspection *oidc.IntrospectionResponse, tokenID, subject, clientID string) error {
	return s.persistentStore.SetIntrospectionFromToken(ctx, introspection, tokenID, subject, clientID)
}

var _ op.CanSetUserinfoFromRequest = (*OIDCStorage)(nil)

// SetUserinfoFromRequest 在 ID token 签发时注入会话级与授权级声明：
//   - sid：使 id_token_hint 可携带 sid，从而支持会话粒度的 RP-Initiated Logout（M4）。
//     授权码流取授权票据关联的会话；刷新流取 refresh token 存储的会话。
//   - groups：该租户内、且属于本次请求客户端所属应用的角色编码（跨系统授权契约，
//     见 PersistentStore.appendRoleGroupClaims）。放在这里而非 SetUserinfoFromScopes，
//     是因为只有本回调能同时拿到本次签发的租户与客户端。
func (s *OIDCStorage) SetUserinfoFromRequest(ctx context.Context, userinfo *oidc.UserInfo, request op.IDTokenRequest, scopes []string) error {
	var (
		sessionID string
		tenantID  string
	)
	switch req := request.(type) {
	case *AuthRequest:
		sessionID = req.SessionID
		tenantID = req.TenantID
	case *refreshTokenRequest:
		sessionID = req.GetSessionID()
		tenantID = req.GetTenantID()
	}
	if sessionID != "" {
		if userinfo.Claims == nil {
			userinfo.Claims = make(map[string]any, 1)
		}
		userinfo.Claims["sid"] = sessionID
	}
	return s.persistentStore.appendRoleGroupClaims(ctx, userinfo, tenantID, request.GetClientID(), request.GetSubject(), scopes)
}

func (s *OIDCStorage) GetPrivateClaimsFromScopes(ctx context.Context, userID, clientID string, scopes []string) (map[string]any, error) {
	return s.persistentStore.GetPrivateClaimsFromScopes(ctx, userID, clientID, scopes)
}

var _ op.CanGetPrivateClaimsFromRequest = (*OIDCStorage)(nil)

func (s *OIDCStorage) GetPrivateClaimsFromRequest(ctx context.Context, request op.TokenRequest, restrictedScopes []string) (map[string]any, error) {
	if saReq, ok := request.(*ServiceAccountTokenRequest); ok {
		return saReq.privateClaims(), nil
	}
	if ccReq, ok := request.(*clientCredentialsTokenRequest); ok {
		return objauth.TokenClaims{ClientID: ccReq.ClientID()}.OIDCPrivateClaims(), nil
	}
	// authorization_code：优先用认证流程确定的租户。
	// 挂起租户以 access_denied 拒绝签发；租户正常但成员未被准入该客户端所属应用同样拒绝。
	if authReq, ok := request.(*AuthRequest); ok {
		if claims, err := s.personPrivateClaims(ctx, personClaimsRequest{
			tenantID: authReq.GetTenantID(), subject: authReq.GetSubject(), sessionID: authReq.SessionID,
			clientID: authReq.GetClientID(), scopes: authReq.GetScopes(), skipAppAccess: authReq.SystemIssued,
		}, oidc.ErrAccessDenied()); claims != nil || err != nil {
			return claims, err
		}
	}
	// refresh token 轮换：保留存储的租户，避免重新落到 users[0]。
	// 落在挂起租户以 invalid_grant 拒绝，促使 RP 丢弃该 refresh token；准入被撤销同样拒绝，
	// 使「撤销准入」在下一个刷新周期内即时生效（不必等 token 自然过期）。
	if rr, ok := request.(*refreshTokenRequest); ok {
		if claims, err := s.personPrivateClaims(ctx, personClaimsRequest{
			tenantID: rr.GetTenantID(), subject: rr.GetSubject(), sessionID: rr.GetSessionID(),
			clientID: rr.GetClientID(), scopes: rr.GetScopes(),
		}, oidc.ErrInvalidGrant()); claims != nil || err != nil {
			return claims, err
		}
	}
	return s.GetPrivateClaimsFromScopes(ctx, request.GetSubject(), getClientIDFromRequest(request), restrictedScopes)
}

// personClaimsRequest personPrivateClaims 的入参：一次令牌签发请求中与准入/声明相关的最小信息。
// clientID 用于解析客户端所属应用（准入门禁的命名空间边界），刷新流与授权码流取值口径一致。
type personClaimsRequest struct {
	tenantID  string
	subject   string
	sessionID string
	clientID  string
	// scopes 是本次令牌签发的已授权 scope 集合，写入 access token 的标准 scope 声明。
	scopes []string
	// skipAppAccess 为系统级静默签发（external/exchange）时置真，豁免应用准入门禁。
	skipAppAccess bool
}

// personPrivateClaims 依据 (租户, 自然人, 客户端) 定位 `"user"` 行并产出人令牌私有声明。
//
// 返回 (nil, nil) 表示"该请求没有可用的租户/自然人上下文"，由调用方决定回退路径。
// 五项声明一次性给出，避免"同一个语义在三处各写一遍"：
//   - tenant_id：目标租户（协议流程解析得出，非调用方当前租户，故显式声明作用域）；
//   - user_id：**user.id**，下游审计操作者的唯一口径；
//   - person_id：自然人 ID，便于下游在无库访问时识别主体；
//   - sid：会话标识，供 RP 匹配会话粒度的 back-channel 登出（M4）；
//   - scope：本次授权的标准 OAuth scope 声明（空格分隔），供资源服务器本地授权判定。
//
// denyErr 是租户被挂起或应用准入被拒时的协议错误（授权码流 access_denied、刷新流 invalid_grant）。
func (s *OIDCStorage) personPrivateClaims(ctx context.Context, req personClaimsRequest, denyErr *oidc.Error) (map[string]any, error) {
	tenantID := req.tenantID
	if tenantID == "" {
		return nil, nil
	}
	personID, perr := ParseSubject(req.subject)
	if perr != nil {
		return nil, nil
	}
	users, uerr := s.persistentStore.userDao().GetListByCond(
		dbclient.ExplicitTenantContext(ctx, tenantID),
		&dao.UserCond{PersonID: personID, TenantID: tenantID},
	)
	if uerr != nil {
		// 查询失败不再静默降级：缺少 tenant_id/user_id 的 token 会破坏下游授权与审计，直接报错
		glog.Errorf(ctx, "[oidcop.personPrivateClaims] user dao GetListByCond fail, err:%v, tenantID:%s", uerr, tenantID)
		return nil, uerr
	}
	if len(users) == 0 {
		return nil, nil
	}
	if tErr := s.tenantTokenGate(ctx, tenantID, denyErr); tErr != nil {
		return nil, tErr
	}
	// 应用准入门禁（兜底）：租户正常但成员未被准入该客户端所属应用时拒绝签发。
	// 放在租户门禁之后：租户级问题优先报租户错误，便于区分"租户挂了"与"没权限"。
	if aErr := s.appAccessTokenGate(ctx, tenantID, users[0].ID, req.clientID, req.skipAppAccess, denyErr); aErr != nil {
		return nil, aErr
	}
	claims := objauth.TokenClaims{
		TenantID:      tenantID,
		UserID:        users[0].ID,
		PersonIDClaim: users[0].PersonID,
		SessionID:     req.sessionID,
		Scope:         strings.Join(req.scopes, " "),
	}.OIDCPrivateClaims()
	return claims, nil
}

// tenantTokenGate 令牌签发前的租户准入门禁：租户状态非 active 时拒绝签发/轮换令牌。
// suspendedErr 由调用方按授权类型给定（授权码流 access_denied、刷新流 invalid_grant）。
// 返回 nil 表示放行；系统错误如实上抛，与业务边界判定分离。
func (s *OIDCStorage) tenantTokenGate(ctx context.Context, tenantID string, suspendedErr *oidc.Error) error {
	if tenantID == "" {
		return nil
	}
	tenantEntity, err := s.persistentStore.tenantDao().GetByID(ctx, tenantID)
	if err != nil {
		glog.Errorf(ctx, "[oidcop.tenantTokenGate] tenant dao GetByID fail, err:%v, tenantID:%s", err, tenantID)
		return err
	}
	// 租户行不存在：数据不一致，如实记录并拒绝，不能报成"已挂起"（会误导排查方向）。
	if tenantEntity == nil {
		glog.Errorf(ctx, "[oidcop.tenantTokenGate] tenant not found, reject token, tenantID:%s", tenantID)
		return suspendedErr.WithDescription("tenant not found")
	}
	if !tenantEntity.IsActive() {
		glog.Warnf(ctx, "[oidcop.tenantTokenGate] reject token for inactive tenant, tenantID:%s", tenantID)
		return suspendedErr.WithDescription("tenant is suspended")
	}
	return nil
}

// ResolveClientAppID 解析 client_id 所属应用（预注册 client 与 CIMD 绑定 client 统一口径）。
// 供 auth 登录期应用准入读路径（svcoidc）复用：CIMD URL client 经 iam_oauth_cimd_policy
// 映射到绑定 application_client 的 app_id；无法解析 / 绑定失效返回 error 或空串（fail-closed）。
func (s *OIDCStorage) ResolveClientAppID(ctx context.Context, clientID string) (string, error) {
	if s == nil || s.persistentStore == nil {
		return "", fmt.Errorf("oidc storage: persistent store unavailable")
	}
	return s.persistentStore.resolveClientAppID(ctx, clientID)
}

// AppAccessEnforced 应用准入门禁是否开启。
// 供 auth 登录期读路径（svcoidc）复用**同一个开关来源**：否则会出现
// 「令牌签发看持久化存储的选项、登录期看全局配置」的双源漂移。
func (s *OIDCStorage) AppAccessEnforced() bool {
	return s.persistentStore.enforceAppAccess
}

// appAccessTokenGate 令牌签发前的应用准入门禁（不变式 I4：只作用于人令牌）。
//
// 判定式唯一实现在 pkg/core/application（订阅启用 ∧ 应用启用 ∧ 准入启用），本处只负责
// 解析客户端所属应用并 fail-closed 地拒绝：
//   - 开关关闭 → 直接放行，行为等价于门禁上线前（AC-13）；
//   - 系统级静默签发（skipAppAccess，external/exchange）→ 放行：该 token 不对应成员登录
//     某个业务应用，无「应用准入」语义（I4）；
//   - client_id 为空 / 客户端不存在 / 客户端未绑定应用 → 拒绝（应用作用域不明即不许签发，
//     与 appendRoleGroupClaims 的 fail-closed 同口径）；
//   - 判定查询出错 → 如实上抛（系统错误不伪装成"无权限"）。
//
// denyErr 由调用方按授权类型给定（授权码流 access_denied、刷新流 invalid_grant）。
func (s *OIDCStorage) appAccessTokenGate(ctx context.Context, tenantID, userID, clientID string, skipAppAccess bool, denyErr *oidc.Error) error {
	if !s.persistentStore.enforceAppAccess {
		return nil
	}
	if skipAppAccess {
		glog.Warnf(ctx, "[oidcop.appAccessTokenGate] skip app access gate for system-issued token, clientID:%s, tenantID:%s", clientID, tenantID)
		return nil
	}
	appID, err := s.persistentStore.resolveClientAppID(ctx, clientID)
	if err != nil {
		glog.Errorf(ctx, "[oidcop.appAccessTokenGate] resolve client app fail, clientID:%s, tenantID:%s, err:%v", clientID, tenantID, err)
		return err
	}
	if appID == "" {
		glog.Warnf(ctx, "[oidcop.appAccessTokenGate] client has no bound application, reject token, clientID:%s, tenantID:%s", clientID, tenantID)
		return denyErr.WithDescription("client is not bound to an application")
	}
	usable, err := application.CheckUsable(ctx, tenantID, userID, appID)
	if err != nil {
		glog.Errorf(ctx, "[oidcop.appAccessTokenGate] check app access fail, clientID:%s, tenantID:%s, userID:%s, appID:%s, err:%v", clientID, tenantID, userID, appID, err)
		return err
	}
	if !usable {
		glog.Warnf(ctx, "[oidcop.appAccessTokenGate] reject token for member without app access, clientID:%s, tenantID:%s, userID:%s, appID:%s", clientID, tenantID, userID, appID)
		return denyErr.WithDescription("member is not granted access to the application")
	}
	return nil
}

func getClientIDFromRequest(request op.TokenRequest) string {
	if c, ok := request.(interface{ GetClientID() string }); ok {
		return c.GetClientID()
	}
	return ""
}

// resolveAudienceFromRequest 依据 RFC 8707 决定 access token 的 aud：
// 优先取 token 请求的 resource 参数；无 resource 时默认取 client 标识
// （OAuth client id），不再把自定义 scope 当作 audience。
func resolveAudienceFromRequest(ctx context.Context, defaultAudience string) string {
	if v, ok := ctx.Value(ResourceHintKey).(string); ok && v != "" {
		return v
	}
	return defaultAudience
}

func (s *OIDCStorage) GetKeyByIDAndClientID(ctx context.Context, keyID, clientID string) (*jose.JSONWebKey, error) {
	return s.persistentStore.GetKeyByIDAndClientID(ctx, keyID, clientID)
}

func (s *OIDCStorage) ValidateJWTProfileScopes(ctx context.Context, userID string, scopes []string) ([]string, error) {
	return s.persistentStore.ValidateJWTProfileScopes(ctx, userID, scopes)
}

func (s *OIDCStorage) CreateAuthRequest(ctx context.Context, authReq *oidc.AuthRequest, userID string) (op.AuthRequest, error) {
	var tenantID string
	if v, ok := ctx.Value(TenantHintKey).(string); ok {
		tenantID = v
	}
	// M3：客户端配置 require_pkce=enable 时强制 PKCE（RFC 7636），缺失 code_challenge 直接拒绝。
	if err := s.enforceRequirePKCE(ctx, authReq); err != nil {
		return nil, err
	}
	// 旧 OIDC CIMD：zitadel 对 openid/profile/email/phone/address/offline_access 等标准
	// scope 无条件放行（不调用 client.IsScopeAllowed），因此 CIMD 的「scope 交集」必须在
	// 进入协议态前由本层显式拒绝；注册 client 的既有语义不变。
	if err := s.enforceCIMDScopes(ctx, authReq); err != nil {
		return nil, err
	}
	return s.protocolStore.CreateAuthRequest(ctx, authReq, userID, tenantID)
}

// enforceCIMDScopes 校验 CIMD URL 客户端请求的每个 scope 都在「绑定策略 ∩ CIMD 文档」
// 集合内；任一越界（包括文档未声明的标准 scope / offline_access）→ invalid_scope。
// 预注册客户端不在此改动既有 scope 语义（由 zitadel IsScopeAllowed + DefaultScopes 负责）。
func (s *OIDCStorage) enforceCIMDScopes(ctx context.Context, authReq *oidc.AuthRequest) error {
	if s.persistentStore == nil || authReq == nil {
		return nil
	}
	client, err := s.persistentStore.GetClientByClientID(ctx, authReq.ClientID)
	if err != nil {
		// 客户端解析失败由既有协议错误路径处理（无策略 CIMD 已被 GetClientByClientID 拒绝）。
		return nil
	}
	oc, ok := client.(*OIDCClient)
	if !ok || !oc.cimd {
		return nil
	}
	for _, sc := range authReq.Scopes {
		if !oc.IsScopeAllowed(sc) {
			return oidc.ErrInvalidScope().WithDescription("scope %q is not allowed by CIMD document and bound client policy", sc)
		}
	}
	return nil
}

// enforceRequirePKCE 对 require_pkce=enable 的客户端强制 PKCE。
// 客户端不存在或持久化存储不可用时不做额外判定（由协议流程后续统一报错）。
func (s *OIDCStorage) enforceRequirePKCE(ctx context.Context, authReq *oidc.AuthRequest) error {
	if s.persistentStore == nil {
		return nil
	}
	client, err := s.persistentStore.GetClientByClientID(ctx, authReq.ClientID)
	if err != nil {
		return nil
	}
	oc, ok := client.(*OIDCClient)
	if !ok {
		return nil
	}
	// 旧 OIDC 的 CIMD URL 客户端：强制 PKCE 且必须是 S256（V2 §CIMD 共享解析）。
	if oc.cimd {
		if authReq.CodeChallenge == "" {
			return oidc.ErrInvalidRequest().WithDescription("PKCE S256 required for CIMD clients: code_challenge missing")
		}
		if authReq.CodeChallengeMethod != oidc.CodeChallengeMethodS256 {
			return oidc.ErrInvalidRequest().WithDescription("PKCE code_challenge_method must be S256 for CIMD clients")
		}
		return nil
	}
	// 枚举列必须与常量比较：'disable' 是非空字符串，真值判断恒为 true 会误强制 PKCE。
	if oc.clientEntity.RequirePKCE != model.ClientPKCEPolicyEnable {
		return nil
	}
	if authReq.CodeChallenge == "" {
		return oidc.ErrInvalidRequest().WithDescription("PKCE required: code_challenge missing")
	}
	return nil
}

func (s *OIDCStorage) AuthRequestByID(ctx context.Context, id string) (op.AuthRequest, error) {
	return s.protocolStore.AuthRequestByID(ctx, id)
}

func (s *OIDCStorage) AuthRequestByCode(ctx context.Context, code string) (op.AuthRequest, error) {
	return s.protocolStore.AuthRequestByCode(ctx, code)
}

func (s *OIDCStorage) CompleteAuthRequest(ctx context.Context, id string, subject string, authTime time.Time, amr []string, acr string, tenantID string, done bool) error {
	return s.protocolStore.CompleteAuthRequest(ctx, id, subject, authTime, amr, acr, tenantID, done)
}

func (s *OIDCStorage) AssociateSession(ctx context.Context, id string, sessionID string) error {
	return s.protocolStore.AssociateSession(ctx, id, sessionID)
}

func (s *OIDCStorage) SaveAuthCode(ctx context.Context, id, code string) error {
	return s.protocolStore.SaveAuthCode(ctx, id, code)
}

func (s *OIDCStorage) DeleteAuthRequest(ctx context.Context, id string) error {
	return s.protocolStore.DeleteAuthRequest(ctx, id)
}

func (s *OIDCStorage) CreateAccessToken(ctx context.Context, request op.TokenRequest) (accessTokenID string, expiration time.Time, err error) {
	return s.persistentStore.CreateAccessToken(ctx, request)
}

func (s *OIDCStorage) CreateAccessAndRefreshTokens(ctx context.Context, request op.TokenRequest, currentRefreshToken string) (accessTokenID string, newRefreshToken string, expiration time.Time, err error) {
	return s.persistentStore.CreateAccessAndRefreshTokens(ctx, request, currentRefreshToken)
}

func (s *OIDCStorage) TokenRequestByRefreshToken(ctx context.Context, refreshToken string) (op.RefreshTokenRequest, error) {
	return s.persistentStore.TokenRequestByRefreshToken(ctx, refreshToken)
}

var _ op.ClientCredentialsStorage = (*OIDCStorage)(nil)

func (s *OIDCStorage) ClientCredentials(ctx context.Context, clientID, clientSecret string) (op.Client, error) {
	if err := s.AuthorizeClientIDSecret(ctx, clientID, clientSecret); err == nil {
		client, cErr := s.GetClientByClientID(ctx, clientID)
		if cErr == nil {
			if client.AuthMethod() == oidc.AuthMethodNone {
				return nil, oidc.ErrInvalidClient()
			}
			return client, nil
		}
	}
	return nil, oidc.ErrInvalidClient()
}

func (s *OIDCStorage) ClientCredentialsTokenRequest(ctx context.Context, clientID string, scopes []string) (op.TokenRequest, error) {
	req := &clientCredentialsTokenRequest{
		subject:  clientID,
		clientID: clientID,
		scopes:   scopes,
	}
	// RFC 8707：aud 取 resource 参数；无 resource 时回退到 client 标识。
	req.audience = []string{resolveAudienceFromRequest(ctx, clientID)}
	return req, nil
}

type clientCredentialsTokenRequest struct {
	subject  string
	audience []string
	scopes   []string
	clientID string
}

func (r *clientCredentialsTokenRequest) GetSubject() string    { return r.subject }
func (r *clientCredentialsTokenRequest) GetAudience() []string { return r.audience }
func (r *clientCredentialsTokenRequest) GetScopes() []string   { return r.scopes }

func (r *clientCredentialsTokenRequest) ClientID() string { return r.clientID }

func (s *OIDCStorage) TerminateSession(ctx context.Context, userID string, clientID string) error {
	return s.persistentStore.TerminateSession(ctx, userID, clientID)
}

// SigningPrivateKey 暴露 OP 的令牌签名私钥，供 back-channel logout worker 构造 logout_token。
func (s *OIDCStorage) SigningPrivateKey() *rsa.PrivateKey { return s.signingKey }

// TerminateSessionFromRequest 实现 op.CanTerminateSessionFromRequest（RP-Initiated Logout）。
//
// 撤销该 person 的 SSO 会话与全部 refresh token，并将待通知的 back-channel 登出任务入队。
// M3 阶段 ID token 尚不携带 sid，统一按 person 级执行；M4 注入 sid 后按 id_token_hint 精确到中心会话。
//
// 返回值是 OP 最终 302 的 RedirectURI：原有撤销 / 通知全部做完之后，若本次走的是「默认登出
// 路径」（未显式提供 post_logout_redirect_uri）且 client 可信（OP 验签过的 id_token_hint 的
// azp）且该 client 的 logged_out_page_url 有效 → 换成自定义落地页（不透传 state）；
// 其余一切情况 → 原 endSessionRequest.RedirectURI（详见 finalLogoutRedirectURI）。
func (s *OIDCStorage) TerminateSessionFromRequest(ctx context.Context, endSessionRequest *op.EndSessionRequest) (string, error) {
	userID := endSessionRequest.UserID
	// H15：无 id_token_hint 时（如 OP 自家登出页），回退用 SSO cookie 会话确定撤销目标，
	// 否则"登出"只清 cookie，refresh token 仍有效、RP 也收不到 back-channel 通知。
	if userID == "" {
		if v, ok := ctx.Value(SSOSessionHintKey).(string); ok && v != "" {
			if pid, vErr := sso.NewSSOSessionStore().ValidateSession(ctx, v); vErr == nil && pid != "" {
				userID = BuildSubject(pid)
			}
		}
	}
	personID, pErr := ParseSubject(userID)
	if pErr != nil {
		glog.Warnf(ctx, "[oidcop.TerminateSessionFromRequest] parse subject fail, userID:%s, err:%v", userID, pErr)
		return endSessionRequest.RedirectURI, nil
	}

	// 撤销 SSO 会话 + 吊销该 person 全部 refresh（D2=A 防续命兜底）
	sessionTerminated := true
	if tErr := s.persistentStore.TerminateSession(ctx, userID, endSessionRequest.ClientID); tErr != nil {
		glog.Warnf(ctx, "[oidcop.TerminateSessionFromRequest] terminate session fail, personID:%s, err:%v", personID, tErr)
		sessionTerminated = false
	}

	// 取待通知的登记：优先按 sid 精确（M4 后），否则按 person 全部
	slo := sso.NewSLOStore()
	var regs []sso.LogoutRegistration
	var err error
	if endSessionRequest.IDTokenHintClaims != nil && endSessionRequest.IDTokenHintClaims.SessionID != "" {
		regs, err = slo.ListBySessionID(ctx, endSessionRequest.IDTokenHintClaims.SessionID)
	} else {
		regs, err = slo.ListByPersonID(ctx, personID)
	}
	if err != nil {
		glog.Warnf(ctx, "[oidcop.TerminateSessionFromRequest] list registrations fail, personID:%s, err:%v", personID, err)
		regs = nil
	}

	for _, reg := range regs {
		// 优先用登记时回填的中心会话 ID，保证 logout_token 始终携带 sid，
		// 且通知成功后 Delete 幂等可执行；id_token_hint 携带的 sid 优先。
		jobSID := reg.SessionID
		if endSessionRequest.IDTokenHintClaims != nil && endSessionRequest.IDTokenHintClaims.SessionID != "" {
			jobSID = endSessionRequest.IDTokenHintClaims.SessionID
		}
		if err := sso.EnqueueLogout(ctx, sso.LogoutJob{
			SessionID:            jobSID,
			PersonID:             personID,
			OIDCSessionID:        reg.OIDCSessionID,
			ClientID:             reg.ClientID,
			UserID:               reg.UserID,
			BackChannelLogoutURI: reg.BackChannelLogoutURI,
		}); err != nil {
			glog.Warnf(ctx, "[oidcop.TerminateSessionFromRequest] enqueue logout fail, clientID:%s, err:%v", reg.ClientID, err)
		}
	}

	// 页面分流放在原有撤销 / 通知全部做完之后：页面解析失败 / 未配置 → 原 RedirectURI，
	// 绝不中断登出。主会话撤销失败（或上面 subject 无法解析）→ 同样沿用原默认回跳。
	if !sessionTerminated {
		return endSessionRequest.RedirectURI, nil
	}
	return finalLogoutRedirectURI(ctx, endSessionRequest), nil
}

var _ op.CanTerminateSessionFromRequest = (*OIDCStorage)(nil)

func (s *OIDCStorage) RevokeToken(ctx context.Context, tokenOrTokenID string, userID string, clientID string) *oidc.Error {
	return s.persistentStore.RevokeToken(ctx, tokenOrTokenID, userID, clientID)
}

func (s *OIDCStorage) GetRefreshTokenInfo(ctx context.Context, clientID string, tokenValue string) (userID string, tokenID string, err error) {
	return s.persistentStore.GetRefreshTokenInfo(ctx, clientID, tokenValue)
}

func BuildSubject(personID string) string {
	return fmt.Sprintf("person:%s", personID)
}

func ParseSubject(subject string) (string, error) {
	const prefix = "person:"
	if !strings.HasPrefix(subject, prefix) {
		return "", fmt.Errorf("invalid oidc subject: %s", subject)
	}
	rawID := strings.TrimPrefix(subject, prefix)
	if rawID == "" {
		return "", fmt.Errorf("invalid oidc subject: %s", subject)
	}
	return rawID, nil
}

// SigningKey 只返回 **active** 的签名密钥：新签发的 token 一律用最新 key，
// 这是"轮换后新 token 立即用新 key"的落点。
func (s *OIDCStorage) SigningKey(ctx context.Context) (op.SigningKey, error) {
	if s.signingKey == nil {
		return nil, fmt.Errorf("oidc signing key not configured")
	}
	return &oidcSigningKey{
		id:  s.signingKeyID,
		alg: jose.RS256,
		key: s.signingKey,
	}, nil
}

func (s *OIDCStorage) SignatureAlgorithms(ctx context.Context) ([]jose.SignatureAlgorithm, error) {
	return []jose.SignatureAlgorithm{jose.RS256}, nil
}

// KeySet 发布 **全部** 已配置公钥（active + 过渡期旧 key）。这是最小多 key
// 轮换的支撑点：只要旧 key 仍在 KeySet 里，尚未过期的存量大 token 就仍能通过
// /oidc/keys + kid 校验；摘除旧 key 即让对应 token 立即失效（紧急轮换）。
// 输出按 kid 排序，保证 /oidc/keys 响应稳定（便于缓存与快照对比）。
func (s *OIDCStorage) KeySet(ctx context.Context) ([]op.Key, error) {
	if len(s.publishedKeys) == 0 {
		return nil, nil
	}
	kids := make([]string, 0, len(s.publishedKeys))
	for kid := range s.publishedKeys {
		kids = append(kids, kid)
	}
	sort.Strings(kids)
	keys := make([]op.Key, 0, len(kids))
	for _, kid := range kids {
		keys = append(keys, &oidcKey{
			id:  kid,
			alg: jose.RS256,
			use: "sig",
			key: s.publishedKeys[kid],
		})
	}
	return keys, nil
}

type oidcSigningKey struct {
	id  string
	alg jose.SignatureAlgorithm
	key any
}

func (k *oidcSigningKey) SignatureAlgorithm() jose.SignatureAlgorithm { return k.alg }
func (k *oidcSigningKey) Key() any                                    { return k.key }
func (k *oidcSigningKey) ID() string                                  { return k.id }

type oidcKey struct {
	id  string
	alg jose.SignatureAlgorithm
	use string
	key any
}

func (k *oidcKey) ID() string                         { return k.id }
func (k *oidcKey) Algorithm() jose.SignatureAlgorithm { return k.alg }
func (k *oidcKey) Use() string                        { return k.use }
func (k *oidcKey) Key() any                           { return k.key }
