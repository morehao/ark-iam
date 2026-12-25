package oauthas

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	o "authelia.com/provider/oauth2"
	h "authelia.com/provider/oauth2/handler/oauth2"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

const (
	authRequestRedisPrefix  = "oauthas:authreq:"
	consentTokenRedisPrefix = "oauthas:consent:"
)

// authRequestTx 是待同意授权事务在 Redis 中的持久化快照（一次性 consentToken 之外的服务端事实）。
type authRequestTx struct {
	RequestID        string                            `json:"requestId"`
	ClientID         string                            `json:"clientId"`
	ClientKind       model.OAuthClientKind             `json:"clientKind"`
	ResourceID       string                            `json:"resourceId"`
	ResourceAudience string                            `json:"resourceAudience"`
	PersonID         string                            `json:"personId"`
	TenantID         string                            `json:"tenantId"`
	TenantMemberID   string                            `json:"tenantMemberId"`
	SessionID        string                            `json:"sessionId"`
	AuthTime         *time.Time                        `json:"authTime,omitempty"`
	AMR              []string                          `json:"amr,omitempty"`
	Scopes           []string                          `json:"scopes"`
	RedirectURI      string                            `json:"redirectUri"`
	State            string                            `json:"state"`
	Form             model.OAuthRequesterFormParamList `json:"form"`
	RequestedAt      *time.Time                        `json:"requestedAt,omitempty"`
	ExpiresAt        time.Time                         `json:"expiresAt"`
}

// consentRecord 是一次性 consentToken 在 Redis 中的绑定内容：session / authRequest /
// scope 快照 / 过期时间。GET 只读校验，POST 用 GETDEL 原子消费。
type consentRecord struct {
	AuthRequestID  string    `json:"authRequestId"`
	SessionID      string    `json:"sessionId"`
	PersonID       string    `json:"personId"`
	TenantID       string    `json:"tenantId"`
	ScopesSnapshot []string  `json:"scopesSnapshot"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

func (a *Adapter) saveAuthRequestTx(ctx context.Context, tx *authRequestTx) error {
	if a.redis == nil {
		return errors.New("oauthas: redis unavailable")
	}
	raw, err := json.Marshal(tx)
	if err != nil {
		return err
	}
	return a.redis.Set(ctx, authRequestRedisPrefix+tx.RequestID, raw, a.authTTL).Err()
}

func (a *Adapter) loadAuthRequestTx(ctx context.Context, requestID string) (*authRequestTx, error) {
	if a.redis == nil || requestID == "" {
		return nil, nil
	}
	raw, err := a.redis.Get(ctx, authRequestRedisPrefix+requestID).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	var tx authRequestTx
	if err := json.Unmarshal(raw, &tx); err != nil {
		return nil, err
	}
	return &tx, nil
}

func (a *Adapter) deleteAuthRequestTx(ctx context.Context, requestID string) error {
	if a.redis == nil || requestID == "" {
		return nil
	}
	return a.redis.Del(ctx, authRequestRedisPrefix+requestID).Err()
}

// issueConsentToken 生成高熵一次性 consentToken 并写入 Redis（GET 可读，POST GETDEL）。
func (a *Adapter) issueConsentToken(ctx context.Context, rec *consentRecord) (string, error) {
	token, err := randomToken(32)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	if err := a.redis.Set(ctx, consentTokenRedisPrefix+token, raw, a.consentTTL).Err(); err != nil {
		return "", err
	}
	return token, nil
}

// peekConsentToken 读取但不消费 consentToken（GET 页面用）。
func (a *Adapter) peekConsentToken(ctx context.Context, token string) (*consentRecord, error) {
	if a.redis == nil || token == "" {
		return nil, nil
	}
	raw, err := a.redis.Get(ctx, consentTokenRedisPrefix+token).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	var rec consentRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if !rec.ExpiresAt.IsZero() && !rec.ExpiresAt.After(a.now().UTC()) {
		return nil, nil
	}
	return &rec, nil
}

// consumeConsentToken 原子消费一次性 consentToken（GETDEL）：不存在 / 已消费均返回 nil。
func (a *Adapter) consumeConsentToken(ctx context.Context, token string) (*consentRecord, error) {
	if a.redis == nil || token == "" {
		return nil, nil
	}
	raw, err := a.redis.GetDel(ctx, consentTokenRedisPrefix+token).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	var rec consentRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if !rec.ExpiresAt.IsZero() && !rec.ExpiresAt.After(a.now().UTC()) {
		return nil, nil
	}
	return &rec, nil
}

// consentScopeItem 对应前端 ResourceConsentScopeItem。
type consentScopeItem struct {
	Code           string `json:"code"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	Requested      bool   `json:"requested"`
	AlreadyGranted bool   `json:"alreadyGranted"`
}

// consentContext 对应前端 ResourceConsentContext（GET /oauth/resource/consent）。
type consentContext struct {
	ConsentToken        string                `json:"consentToken"`
	ClientID            string                `json:"clientID"`
	ClientKind          model.OAuthClientKind `json:"clientKind"`
	ClientName          string                `json:"clientName"`
	ClientSource        string                `json:"clientSource"`
	TenantID            string                `json:"tenantID"`
	TenantName          string                `json:"tenantName"`
	PersonID            string                `json:"personID"`
	PersonName          string                `json:"personName"`
	PersonAccount       string                `json:"personAccount"`
	ResourceID          string                `json:"resourceID"`
	ResourceName        string                `json:"resourceName"`
	ResourceURI         string                `json:"resourceURI"`
	ResourceOwner       string                `json:"resourceOwner"`
	ResourceDescription string                `json:"resourceDescription"`
	ResourceLogoURL     string                `json:"resourceLogoURL"`
	ResourceTermsURL    string                `json:"resourceTermsURL"`
	ResourcePrivacyURL  string                `json:"resourcePrivacyURL"`
	Scopes              []consentScopeItem    `json:"scopes"`
	Mode                string                `json:"mode"`
}

// buildConsentContext 组装同意页只读上下文（客户端 / 租户 / 资源 / scope 均取服务端事实）。
func (a *Adapter) buildConsentContext(ctx context.Context, tx *authRequestTx, sess *LoginSession, consentToken string) (*consentContext, error) {
	client, err := a.clientForHydration(ctx, tx.ClientID)
	if err != nil {
		return nil, err
	}
	resource, err := a.loadResourceByID(ctx, tx.ResourceID)
	if err != nil {
		return nil, err
	}
	if resource == nil {
		return nil, ErrResourceUnavailable
	}

	tenantName := ""
	if tenant, tErr := dao.NewTenantDao(a.store.daoOpts()...).GetByID(dbclient.CrossTenantContext(ctx), tx.TenantID); tErr == nil && tenant != nil {
		tenantName = tenant.Name
	}
	personName := ""
	personAccount := ""
	if person, pErr := dao.NewPersonDao(a.store.daoOpts()...).GetByID(dbclient.CrossTenantContext(ctx), tx.PersonID); pErr == nil && person != nil {
		personName = person.Name
		if person.Username != nil {
			personAccount = *person.Username
		}
		if personAccount == "" && person.PrimaryEmail != nil {
			personAccount = *person.PrimaryEmail
		}
	}
	resourceOwner := ""
	if owner, oErr := dao.NewTenantDao(a.store.daoOpts()...).GetByID(dbclient.CrossTenantContext(ctx), resource.OwnerTenantID); oErr == nil && owner != nil {
		resourceOwner = owner.Name
	}

	existing, err := a.findGrantByUnique(ctx, tx, true)
	if err != nil {
		return nil, err
	}
	requestedSet := make(map[string]struct{}, len(tx.Scopes))
	for _, s := range tx.Scopes {
		requestedSet[s] = struct{}{}
	}
	grantedSet := map[string]struct{}{}
	if existing != nil && existing.Status == model.OAuthGrantStatusActive {
		for _, s := range existing.Scopes {
			grantedSet[s] = struct{}{}
		}
	}

	scopeList, err := dao.NewAPIResourceScopeDao(a.store.daoOpts()...).
		ListByResourceID(dbclient.ExplicitTenantContext(ctx, resource.OwnerTenantID), resource.ID)
	if err != nil {
		return nil, err
	}
	items := make([]consentScopeItem, 0, len(scopeList))
	sort.SliceStable(scopeList, func(i, j int) bool { return scopeList[i].Code < scopeList[j].Code })
	for i := range scopeList {
		sc := &scopeList[i]
		if sc.Status != model.APIResourceScopeStatusEnable {
			continue
		}
		_, requested := requestedSet[sc.Code]
		_, already := grantedSet[sc.Code]
		items = append(items, consentScopeItem{
			Code:           sc.Code,
			Name:           sc.Name,
			Description:    sc.Description,
			Requested:      requested,
			AlreadyGranted: already,
		})
	}

	mode := "first"
	if existing != nil && existing.Status == model.OAuthGrantStatusActive {
		mode = "expand"
	}

	personName = truncateForDisplay(personName, 128)
	personAccount = truncateForDisplay(personAccount, 128)

	return &consentContext{
		ConsentToken:        consentToken,
		ClientID:            tx.ClientID,
		ClientKind:          tx.ClientKind,
		ClientName:          truncateForDisplay(client.displayName, 256),
		ClientSource:        truncateForDisplay(client.source, 256),
		TenantID:            tx.TenantID,
		TenantName:          tenantName,
		PersonID:            tx.PersonID,
		PersonName:          personName,
		PersonAccount:       personAccount,
		ResourceID:          resource.ID,
		ResourceName:        resource.Name,
		ResourceURI:         resource.Audience,
		ResourceOwner:       resourceOwner,
		ResourceDescription: resource.Description,
		ResourceLogoURL:     resource.LogoURL,
		ResourceTermsURL:    resource.TermsURL,
		ResourcePrivacyURL:  resource.PrivacyURL,
		Scopes:              items,
		Mode:                mode,
	}, nil
}

// findGrantByUnique 按授权唯一键定位 grant（未删除行）。activeOnly 为真时仅返回 active 行。
func (a *Adapter) findGrantByUnique(ctx context.Context, tx *authRequestTx, activeOnly bool) (*model.OAuthGrantEntity, error) {
	g, err := dao.NewOAuthGrantDao(a.store.daoOpts()...).
		GetByUnique(dbclient.ExplicitTenantContext(ctx, tx.TenantID), a.issuer, tx.TenantID, tx.PersonID, tx.ClientKind, tx.ClientID, tx.ResourceID)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, nil
	}
	if activeOnly && g.Status != model.OAuthGrantStatusActive {
		return g, nil
	}
	return g, nil
}

// approveConsent 在事务内写同意：唯一键插入或同 row 更新（scopes 并集、version+1、
// status=active、清空 revoked 字段、last_granted_at=now），并写入 grant_request 关联。
// 返回批准后的 grant.version（用于授权码的快照）。
func (a *Adapter) approveConsent(ctx context.Context, tx *authRequestTx) (int, error) {
	resource, err := a.loadResourceByID(ctx, tx.ResourceID)
	if err != nil {
		return 0, err
	}
	if resource == nil {
		return 0, ErrResourceUnavailable
	}
	enabled, err := a.enabledScopes(ctx, resource)
	if err != nil {
		return 0, err
	}
	allowed := scopeAllowedSet(enabled)

	txctx, err := a.store.BeginTX(ctx)
	if err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = a.store.Rollback(txctx)
		}
	}()

	tctx := dbclient.ExplicitTenantContext(txctx, tx.TenantID)
	now := a.now().UTC()

	// 行锁：与撤销 / 并发的重新同意互斥。
	db := a.store.db(tctx)
	q := db.Model(&model.OAuthGrantEntity{}).
		Where("issuer = ? AND tenant_id = ? AND person_id = ? AND client_kind = ? AND client_id = ? AND resource_id = ?",
			a.issuer, tx.TenantID, tx.PersonID, tx.ClientKind, tx.ClientID, tx.ResourceID)
	if db.Dialector != nil && db.Dialector.Name() != "sqlite" {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var existing model.OAuthGrantEntity
	err = q.Take(&existing).Error
	found := true
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			found = false
		} else {
			return 0, err
		}
	}

	// scopes 并集 ∩ 当前启用资源 scope（已停用的 scope 不再授予）+ offline_access。
	union := make([]string, 0, len(tx.Scopes)+len(existing.Scopes))
	seen := map[string]struct{}{}
	addScope := func(s string) {
		if s == "" {
			return
		}
		if _, ok := allowed[s]; !ok {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		union = append(union, s)
	}
	if found {
		for _, s := range existing.Scopes {
			addScope(s)
		}
	}
	for _, s := range tx.Scopes {
		addScope(s)
	}
	sort.Strings(union)
	// 请求的每个 scope 必须最终包含（否则语义上同意无法覆盖请求）。
	for _, s := range tx.Scopes {
		if _, ok := seen[s]; !ok {
			return 0, ErrScopeNotAllowed
		}
	}

	var grantID string
	var version int
	grantDao := dao.NewOAuthGrantDao(a.store.daoOpts()...)

	if !found {
		version = 1
		entity := &model.OAuthGrantEntity{
			Issuer:         a.issuer,
			ClientID:       tx.ClientID,
			ClientKind:     tx.ClientKind,
			PersonID:       tx.PersonID,
			TenantID:       tx.TenantID,
			TenantMemberID: tx.TenantMemberID,
			ResourceID:     tx.ResourceID,
			Scopes:         model.ScopeList(union),
			Status:         model.OAuthGrantStatusActive,
			Version:        version,
			GrantedAt:      now,
			LastGrantedAt:  now,
			CreatedBy:      tx.PersonID,
			UpdatedBy:      tx.PersonID,
		}
		if err := grantDao.Insert(tctx, entity); err != nil {
			return 0, err
		}
		grantID = entity.ID
	} else {
		version = existing.Version + 1
		existing.Scopes = model.ScopeList(union)
		existing.Status = model.OAuthGrantStatusActive
		existing.Version = version
		existing.TenantMemberID = tx.TenantMemberID
		existing.LastGrantedAt = now
		existing.RevokedAt = nil
		existing.RevokedBy = ""
		existing.UpdatedBy = tx.PersonID
		existing.UpdatedAt = now
		if err := dao.UpdateFields(tctx, grantDao.Dao, existing.ID, &existing,
			"scopes", "status", "version", "tenant_member_id", "last_granted_at",
			"revoked_at", "revoked_by", "updated_by", "updated_at"); err != nil {
			return 0, err
		}
		grantID = existing.ID
	}

	grant := &model.OAuthGrantEntity{ID: grantID, TenantID: tx.TenantID, ClientID: tx.ClientID, ResourceID: tx.ResourceID}
	if err := ensureGrantRequestDB(tctx, db, grant, tx.RequestID); err != nil {
		return 0, err
	}
	// 同意审计（与 grant 写入同一事务；失败 best-effort，不阻断同意）。
	a.writeConsentAudit(tctx, db, model.AuditActionConsentApprove, tx, grantID, version, map[string]any{
		"grantID":        grantID,
		"resourceID":     tx.ResourceID,
		"clientKind":     tx.ClientKind,
		"scopes":         union,
		"consentVersion": version,
		"mode":           consentModeLabel(found),
	})

	if err := a.store.Commit(txctx); err != nil {
		return 0, err
	}
	committed = true
	return version, nil
}

// ensureGrantRequestDB 幂等写入 grant_request（request_id 全局唯一），使用给定 DB/事务。
func ensureGrantRequestDB(ctx context.Context, db *gorm.DB, grant *model.OAuthGrantEntity, requestID string) error {
	if grant == nil || grant.ID == "" || requestID == "" {
		return errors.New("oauthas: cannot link grant request without grant/request id")
	}
	cctx := dbclient.CrossTenantContext(ctx)
	var row model.OAuthGrantRequestEntity
	err := db.WithContext(cctx).Where("request_id = ?", requestID).Take(&row).Error
	if err == nil {
		if row.GrantID != grant.ID {
			return errors.New("oauthas: request_id already linked to another grant")
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	entity := &model.OAuthGrantRequestEntity{
		GrantID:   grant.ID,
		RequestID: requestID,
		TenantID:  grant.TenantID,
	}
	return db.WithContext(dbclient.ExplicitTenantContext(ctx, grant.TenantID)).
		Clauses(clause.OnConflict{DoNothing: true}).Create(entity).Error
}

func (a *Adapter) buildAuthorizeRequest(tx *authRequestTx, client *resourceClient) (*o.AuthorizeRequest, error) {
	ar := o.NewAuthorizeRequest()
	ar.SetID(tx.RequestID)
	if tx.RequestedAt != nil {
		ar.SetRequestedAt(tx.RequestedAt.UTC())
	}
	ar.Client = client
	u, err := url.Parse(tx.RedirectURI)
	if err != nil {
		return nil, err
	}
	ar.RedirectURI = u
	ar.State = tx.State
	ar.ResponseTypes = o.Arguments{"code"}
	ar.RequestedScope = append(o.Arguments(nil), tx.Scopes...)
	ar.GrantedScope = append(o.Arguments(nil), tx.Scopes...)
	ar.RequestedResource = o.Arguments{tx.ResourceAudience}
	ar.GrantedResource = o.Arguments{tx.ResourceAudience}
	ar.Form = payloadToForm(tx.Form)
	ar.Session = authorizeSessionFromTx(tx)
	return ar, nil
}

func authorizeSessionFromTx(tx *authRequestTx) *h.JWTSession {
	p := &model.OAuthRequesterPayload{
		Session: model.OAuthRequesterSessionPayload{
			Subject:        contract.BuildPersonSubject(tx.PersonID),
			PersonID:       tx.PersonID,
			TenantID:       tx.TenantID,
			TenantMemberID: tx.TenantMemberID,
			AuthTime:       tx.AuthTime,
			AMR:            model.AuthMethodList(tx.AMR),
		},
	}
	return hydrateSession(p, time.Time{}, "")
}

func truncateForDisplay(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

// scopesEqual 判断两个 scope 切片是否集合相等（order-insensitive）。
func scopesEqual(a, b []string) bool {
	as := append([]string(nil), a...)
	bs := append([]string(nil), b...)
	sort.Strings(as)
	sort.Strings(bs)
	if len(as) != len(bs) {
		return false
	}
	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}

var _ = strings.TrimSpace
