package svctenant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/morehao/ark-iam/pkg/runtimesetting"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 租户台 MCP 授权管理面的公共实现（svctenant 包内共用）：
//   - 审计（含 client_id_hash；pkg/audit 未暴露 hash 字段，本文件直接落 iam_audit_log）；
//   - grant 展示字段回填（person / tenant / client / resource 名称与 URI）；
//   - 撤销（行锁 → 幂等 → version++ → refresh 族 disable → access 存根删除 → 审计）；
//   - 配额读取（gsetting oauth.quota，缺省回退安全默认值）。

// ==================== 配额 ====================

const oauthQuotaSettingGroup = "oauth.quota"

const (
	quotaKeyCIMDFetchRate  = "cimdFetchRatePerMinute"
	quotaKeyCIMDMaxBytes   = "cimdMaxDocumentBytes"
	quotaKeyCIMDTimeoutSec = "cimdFetchTimeoutSeconds"
	quotaKeyMaxResources   = "maxResourcesPerTenant"
	quotaKeyMaxScopes      = "maxScopesPerResource"
)

const (
	defaultCIMDFetchRatePerMinute = 50
	defaultCIMDMaxDocumentBytes   = 5120
	defaultCIMDFetchTimeoutSecond = 5
	defaultMaxResourcesPerTenant  = 200
	defaultMaxScopesPerResource   = 32
)

// oauthQuota 授权配额（租户台只用到资源/scope 上限；平台台返回全量）。
type oauthQuota struct {
	CIMDFetchRatePerMinute  int
	CIMDMaxDocumentBytes    int
	CIMDFetchTimeoutSeconds int
	MaxResourcesPerTenant   int
	MaxScopesPerResource    int
}

func (q oauthQuota) withDefaults() oauthQuota {
	if q.CIMDFetchRatePerMinute <= 0 {
		q.CIMDFetchRatePerMinute = defaultCIMDFetchRatePerMinute
	}
	if q.CIMDMaxDocumentBytes <= 0 {
		q.CIMDMaxDocumentBytes = defaultCIMDMaxDocumentBytes
	}
	if q.CIMDFetchTimeoutSeconds <= 0 {
		q.CIMDFetchTimeoutSeconds = defaultCIMDFetchTimeoutSecond
	}
	if q.MaxResourcesPerTenant <= 0 {
		q.MaxResourcesPerTenant = defaultMaxResourcesPerTenant
	}
	if q.MaxScopesPerResource <= 0 {
		q.MaxScopesPerResource = defaultMaxScopesPerResource
	}
	return q
}

// loadOAuthQuota 读取 gsetting oauth.quota；读取失败/缺省按默认值回退（不返回错误）。
func loadOAuthQuota(ctx context.Context, db gormdao.DBGetter) oauthQuota {
	q := oauthQuota{}
	getter := db
	if getter == nil {
		getter = dbclient.IamDB
	}
	raw := getter(context.Background())
	if raw != nil {
		if store, err := runtimesetting.ForDB(raw); err == nil && store != nil && store.Setting != nil {
			read := func(key string) int {
				v, err := store.Setting.GetInt64(ctx, oauthQuotaSettingGroup, key)
				if err != nil {
					return 0
				}
				return int(v)
			}
			q = oauthQuota{
				CIMDFetchRatePerMinute:  read(quotaKeyCIMDFetchRate),
				CIMDMaxDocumentBytes:    read(quotaKeyCIMDMaxBytes),
				CIMDFetchTimeoutSeconds: read(quotaKeyCIMDTimeoutSec),
				MaxResourcesPerTenant:   read(quotaKeyMaxResources),
				MaxScopesPerResource:    read(quotaKeyMaxScopes),
			}
		}
	}
	return q.withDefaults()
}

// ==================== 审计 ====================

type oauthAuditEvent struct {
	Action     model.AuditAction
	TargetType model.AuditTargetType
	TargetID   string
	TenantID   string
	ClientID   string
	Detail     map[string]any
	Operator   objidentity.Operator
}

// writeOAuthAudit 写一条授权管理审计（best-effort；显式跨租户作用域）。
func writeOAuthAudit(ctx context.Context, db gormdao.DBGetter, e oauthAuditEvent) {
	if ctx == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			glog.Errorf(ctx, "[svctenant.writeOAuthAudit] panic recovered, action:%s, panic:%v", e.Action, r)
		}
	}()
	if db == nil {
		db = dbclient.IamDB
	}
	detail := ""
	if len(e.Detail) > 0 {
		if raw, err := json.Marshal(e.Detail); err == nil {
			detail = string(raw)
		}
	}
	clientID := e.ClientID
	clientIDHash := ""
	if clientID != "" {
		sum := sha256.Sum256([]byte(clientID))
		clientIDHash = hex.EncodeToString(sum[:])
		if len(clientID) > 64 {
			clientID = ""
		}
	}
	entity := &model.AuditLogEntity{
		ActorPersonID: e.Operator.PersonID,
		ActorUserID:   e.Operator.UserID,
		TenantID:      e.TenantID,
		ClientID:      clientID,
		ClientIDHash:  clientIDHash,
		Action:        e.Action,
		TargetType:    e.TargetType,
		TargetID:      e.TargetID,
		Result:        model.AuditResultSuccess,
		IP:            e.Operator.ClientIP,
		UserAgent:     e.Operator.UserAgent,
		Detail:        detail,
		CreatedBy:     e.Operator.UserID,
	}
	if err := dao.NewAuditLogDao(dao.WithDBGetter(db)).Insert(dbclient.CrossTenantContext(ctx), entity); err != nil {
		glog.Errorf(ctx, "[svctenant.writeOAuthAudit] insert fail, action:%s, err:%v", e.Action, err)
	}
}

// ==================== grant 列表公共 ====================

// tenantOAuthGrantItem 与前端 OAuthGrantItem 同字段（见 dtotenant.TenantOAuthGrantItem）。

func validTenantGrantStatus(status model.OAuthGrantStatus) bool {
	switch status {
	case "", model.OAuthGrantStatusActive, model.OAuthGrantStatusRevoked:
		return true
	default:
		return false
	}
}

// normalizeTenantOAuthPage：page/pageSize 都缺省 → 返回全部（与前端 mock/调用一致）；
// 否则补默认 page=1 / pageSize=20 并压到单页上限 100。
func normalizeTenantOAuthPage(page, pageSize int) (int, int) {
	if page <= 0 && pageSize <= 0 {
		return 0, 0
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

// tenantGrantKeywordOr 关键字匹配：客户端 id/名称、人员姓名/账号、资源名/URI、租户名。
func tenantGrantKeywordOr(keyword string) []gormdao.OrCond {
	k := "%" + keyword + "%"
	one := func(query string, args ...any) gormdao.OrCond {
		return gormdao.OrCond{CondGroups: []gormdao.OrCondGroup{{Query: query, Args: args}}}
	}
	return []gormdao.OrCond{
		one("client_id LIKE ?", k),
		one("resource_id IN (SELECT id FROM iam_api_resource WHERE deleted_at IS NULL AND (name LIKE ? OR audience LIKE ?))", k, k),
		one("person_id IN (SELECT id FROM iam_person WHERE deleted_at IS NULL AND (name LIKE ? OR username LIKE ? OR primary_email LIKE ?))", k, k, k),
		one("tenant_id IN (SELECT id FROM iam_tenant WHERE deleted_at IS NULL AND name LIKE ?)", k),
		one("client_id IN (SELECT code FROM iam_application_client WHERE deleted_at IS NULL AND name LIKE ?)", k),
	}
}

// enrichTenantOAuthGrants 回填 grant 展示字段（跨租户显式作用域查全局表/客户端名）。
func enrichTenantOAuthGrants(ctx context.Context, db gormdao.DBGetter, list model.OAuthGrantEntityList) ([]dtotenant.TenantOAuthGrantItem, error) {
	out := make([]dtotenant.TenantOAuthGrantItem, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	crossCtx := dbclient.CrossTenantContext(ctx)
	opts := []dao.DaoOption{dao.WithDBGetter(db)}

	resIDs := make([]string, 0, len(list))
	personIDs := make([]string, 0, len(list))
	tenantIDs := make([]string, 0, len(list))
	seenRes, seenPerson, seenTenant := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, g := range list {
		if g.ResourceID != "" && !seenRes[g.ResourceID] {
			seenRes[g.ResourceID] = true
			resIDs = append(resIDs, g.ResourceID)
		}
		if g.PersonID != "" && !seenPerson[g.PersonID] {
			seenPerson[g.PersonID] = true
			personIDs = append(personIDs, g.PersonID)
		}
		if g.TenantID != "" && !seenTenant[g.TenantID] {
			seenTenant[g.TenantID] = true
			tenantIDs = append(tenantIDs, g.TenantID)
		}
	}

	resources := map[string]model.APIResourceEntity{}
	if len(resIDs) > 0 {
		rows, err := dao.NewAPIResourceDao(opts...).GetListByCond(crossCtx, &dao.APIResourceCond{
			BaseCond: &gormdao.BaseCond{IsDelete: true}, ResourceIDs: resIDs,
		})
		if err != nil {
			return nil, fmt.Errorf("load resources: %w", err)
		}
		for _, row := range rows {
			resources[row.ID] = row
		}
	}
	persons := map[string]model.PersonEntity{}
	if len(personIDs) > 0 {
		rows, err := dao.NewPersonDao(opts...).GetListByCond(crossCtx, &dao.PersonCond{
			BaseCond: &gormdao.BaseCond{IsDelete: true}, IDs: personIDs,
		})
		if err != nil {
			return nil, fmt.Errorf("load persons: %w", err)
		}
		for _, row := range rows {
			persons[row.ID] = row
		}
	}
	tenants := map[string]model.TenantEntity{}
	if len(tenantIDs) > 0 {
		rows, err := dao.NewTenantDao(opts...).GetListByCond(crossCtx, &dao.TenantCond{
			BaseCond: &gormdao.BaseCond{IsDelete: true}, IDs: tenantIDs,
		})
		if err != nil {
			return nil, fmt.Errorf("load tenants: %w", err)
		}
		for _, row := range rows {
			tenants[row.ID] = row
		}
	}

	clientName := func(g model.OAuthGrantEntity) string {
		switch g.ClientKind {
		case model.OAuthClientKindRegistered:
			client, err := dao.NewApplicationClientDao(opts...).GetByCond(crossCtx, &dao.ApplicationClientCond{
				Code: g.ClientID, Issuer: g.Issuer,
			})
			if err == nil && client != nil && client.Name != "" {
				return client.Name
			}
			return g.ClientID
		case model.OAuthClientKindCIMD:
			if cimd, err := dao.NewOAuthCIMDClientDao(opts...).GetByCond(crossCtx, &dao.OAuthCIMDClientCond{ClientID: g.ClientID}); err == nil && cimd != nil && cimd.Metadata.ClientName != "" {
				return cimd.Metadata.ClientName
			}
			return g.ClientID
		default:
			return g.ClientID
		}
	}
	hostOf := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		return u.Host
	}

	for _, g := range list {
		item := dtotenant.TenantOAuthGrantItem{
			GrantID:        g.ID,
			Issuer:         g.Issuer,
			ClientID:       g.ClientID,
			ClientKind:     g.ClientKind,
			ClientName:     clientName(g),
			ClientSource:   hostOf(g.ClientID),
			PersonID:       g.PersonID,
			TenantID:       g.TenantID,
			TenantMemberID: g.TenantMemberID,
			ResourceID:     g.ResourceID,
			Scopes:         append([]string{}, g.Scopes...),
			Status:         g.Status,
			Version:        g.Version,
			GrantedAt:      tenantUnixOrZero(g.GrantedAt),
			LastGrantedAt:  tenantUnixOrZero(g.LastGrantedAt),
			RevokedAt:      tenantUnixPtr(g.RevokedAt),
			RevokedBy:      g.RevokedBy,
			LastUsedAt:     tenantUnixPtr(g.LastUsedAt),
			CreatedAt:      tenantUnixOrZero(g.CreatedAt),
		}
		if p, ok := persons[g.PersonID]; ok {
			item.PersonName = p.Name
			switch {
			case p.Username != nil && *p.Username != "":
				item.PersonAccount = *p.Username
			case p.PrimaryEmail != nil && *p.PrimaryEmail != "":
				item.PersonAccount = *p.PrimaryEmail
			case p.PrimaryPhone != nil:
				item.PersonAccount = *p.PrimaryPhone
			}
		}
		if tn, ok := tenants[g.TenantID]; ok {
			item.TenantName = tn.Name
		}
		if r, ok := resources[g.ResourceID]; ok {
			item.ResourceName = r.Name
			item.ResourceURI = r.Audience
		}
		out = append(out, item)
	}
	return out, nil
}

func tenantUnixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func tenantUnixPtr(t *time.Time) *int64 {
	if t == nil || t.IsZero() {
		return nil
	}
	v := t.Unix()
	return &v
}

// ==================== 撤销公共实现 ====================

// tenantRevokeFilter 租户/资源维度撤销的匹配条件（至少一个非空）。
type tenantRevokeFilter struct {
	GrantID        string
	TenantID       string
	ResourceID     string
	TenantMemberID string
}

type tenantRevokeOptions struct {
	// crossTenant 显式跨租户（资源停用/删除、scope 停用收缩需要影响所有租户的 grant；平台兜底在 platformadmin 侧实现）。
	crossTenant bool
	// requireMatch 单条撤销时要求至少命中一行；未命中 → errTenantGrantNotFound。
	requireMatch bool
}

type tenantRevokeResult struct {
	RevokedGrants        int64
	RevokedRefreshTokens int64
	RevokedAccessTokens  int64
}

var errTenantGrantNotFound = errors.New("svctenant: grant not found")

// revokeTenantGrants 在独立事务里撤销；用于单条/按资源（租户内）撤销入口。
func revokeTenantGrants(ctx context.Context, db gormdao.DBGetter, filter tenantRevokeFilter, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any, opts tenantRevokeOptions) (tenantRevokeResult, error) {
	var result tenantRevokeResult
	getter := db
	if getter == nil {
		getter = dbclient.IamDB
	}
	raw := getter(ctx)
	if raw == nil {
		return result, gorm.ErrInvalidDB
	}
	err := raw.Transaction(func(tx *gorm.DB) error {
		r, err := revokeTenantGrantsTx(ctx, tx, db, filter, revokedBy, operator, detail, opts)
		result = r
		return err
	})
	return result, err
}

// revokeTenantGrantsTx 撤销的唯一实现（调用方事务内）：
//   - 行锁 SELECT ... FOR UPDATE 读取匹配的 grant（PG 生效；SQLite 忽略锁子句只验语义）；
//   - 已 revoked 的 grant 跳过（幂等、不重复 version+1、不重复计数）；
//   - 同事务：grant.status=revoked、revoked_by、revoked_at、version+1；
//   - 同事务：该 grant 全部 refresh 族 active=disable（按 grant_id 覆盖轮换出的全部 token）；
//   - 同事务：按该 grant 的 requestID 删除 access token 存根（grant_id 或 request_id 匹配）；
//   - 逐 grant 写 oauth_grant.revoke 审计（TenantID=该 grant 所属租户）。
func revokeTenantGrantsTx(ctx context.Context, tx *gorm.DB, auditDB gormdao.DBGetter, filter tenantRevokeFilter, revokedBy model.OAuthGrantRevokedBy, operator objidentity.Operator, detail map[string]any, opts tenantRevokeOptions) (tenantRevokeResult, error) {
	var result tenantRevokeResult
	scopeCtx := ctx
	if opts.crossTenant {
		scopeCtx = dbclient.CrossTenantContext(ctx)
	} else {
		if filter.TenantID == "" {
			return result, errors.New("svctenant: tenantID is required for tenant-scoped revoke")
		}
		scopeCtx = dbclient.ExplicitTenantContext(ctx, filter.TenantID)
	}

	q := tx.WithContext(scopeCtx).Model(&model.OAuthGrantEntity{}).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("deleted_at IS NULL")
	if filter.TenantID != "" {
		q = q.Where("tenant_id = ?", filter.TenantID)
	}
	if filter.GrantID != "" {
		q = q.Where("id = ?", filter.GrantID)
	}
	if filter.ResourceID != "" {
		q = q.Where("resource_id = ?", filter.ResourceID)
	}
	if filter.TenantMemberID != "" {
		q = q.Where("tenant_member_id = ?", filter.TenantMemberID)
	}
	var grants model.OAuthGrantEntityList
	if err := q.Order("id ASC").Find(&grants).Error; err != nil {
		return result, fmt.Errorf("lock grants for revoke: %w", err)
	}
	if len(grants) == 0 {
		if opts.requireMatch {
			return result, errTenantGrantNotFound
		}
		return result, nil
	}

	txOpts := []dao.DaoOption{dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) })}
	grantDao := dao.NewOAuthGrantDao(txOpts...)
	refreshDao := dao.NewOAuthRefreshTokenDao(txOpts...)
	now := time.Now()

	for i := range grants {
		g := &grants[i]
		if g.Status != model.OAuthGrantStatusActive {
			continue
		}
		newVersion := g.Version + 1
		upd := &model.OAuthGrantEntity{
			Status:    model.OAuthGrantStatusRevoked,
			Version:   newVersion,
			RevokedAt: &now,
			RevokedBy: revokedBy,
			UpdatedBy: operator.UserID,
		}
		if err := dao.UpdateFields(scopeCtx, grantDao.Dao, g.ID, upd,
			"status", "version", "revoked_at", "revoked_by", "updated_by"); err != nil {
			return result, fmt.Errorf("update grant to revoked: %w", err)
		}

		disabled, err := refreshDao.DisableByGrantID(scopeCtx, g.ID)
		if err != nil {
			return result, fmt.Errorf("disable refresh family: %w", err)
		}

		var requestIDs []string
		if err := tx.WithContext(scopeCtx).Model(&model.OAuthGrantRequestEntity{}).
			Where("grant_id = ?", g.ID).
			Pluck("request_id", &requestIDs).Error; err != nil {
			return result, fmt.Errorf("load grant requestIDs: %w", err)
		}
		accessQ := tx.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.OAuthAccessTokenEntity{})
		if len(requestIDs) > 0 {
			accessQ = accessQ.Where("grant_id = ? OR request_id IN ?", g.ID, requestIDs)
		} else {
			accessQ = accessQ.Where("grant_id = ?", g.ID)
		}
		delAccess := accessQ.Delete(&model.OAuthAccessTokenEntity{})
		if delAccess.Error != nil {
			return result, fmt.Errorf("delete access tokens: %w", delAccess.Error)
		}

		result.RevokedGrants++
		result.RevokedRefreshTokens += disabled
		result.RevokedAccessTokens += delAccess.RowsAffected

		auditDetail := make(map[string]any, len(detail)+10)
		for k, v := range detail {
			auditDetail[k] = v
		}
		auditDetail["grantID"] = g.ID
		auditDetail["tenantID"] = g.TenantID
		auditDetail["personID"] = g.PersonID
		auditDetail["tenantMemberID"] = g.TenantMemberID
		auditDetail["clientID"] = g.ClientID
		auditDetail["resourceID"] = g.ResourceID
		auditDetail["scopes"] = []string(g.Scopes)
		auditDetail["consentVersion"] = newVersion
		auditDetail["revokedBy"] = revokedBy
		// 审计必须走同一事务连接（SQLite 事务内另开连接会 table locked；PG 同事务保持一致）。
		_ = auditDB
		writeOAuthAudit(ctx, func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }, oauthAuditEvent{
			Action:     model.AuditActionOAuthGrantRevoke,
			TargetType: model.AuditTargetTypeOAuthGrant,
			TargetID:   g.ID,
			TenantID:   g.TenantID,
			ClientID:   g.ClientID,
			Detail:     auditDetail,
			Operator:   operator,
		})
	}
	return result, nil
}

// shrinkScopeFromGrantsTx 停用/删除 scope 时，跨租户把该 code 从所有 active grant 的
// scopes 中移除并 version+1（旧 grant 不能恢复已停用权限；下一次 refresh 拿不到该 scope）。
// 返回被收缩的 grant 数。
func shrinkScopeFromGrantsTx(ctx context.Context, tx *gorm.DB, resourceID, scopeCode, operatorUserID string) (int64, error) {
	crossCtx := dbclient.CrossTenantContext(ctx)
	var grants model.OAuthGrantEntityList
	if err := tx.WithContext(crossCtx).Model(&model.OAuthGrantEntity{}).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("deleted_at IS NULL AND resource_id = ? AND status = ?", resourceID, model.OAuthGrantStatusActive).
		Find(&grants).Error; err != nil {
		return 0, fmt.Errorf("lock grants to shrink scope: %w", err)
	}
	var affected int64
	txOpts := []dao.DaoOption{dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) })}
	grantDao := dao.NewOAuthGrantDao(txOpts...)
	for i := range grants {
		g := &grants[i]
		hit := false
		for _, sc := range g.Scopes {
			if sc == scopeCode {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		next := make(model.ScopeList, 0, len(g.Scopes))
		for _, sc := range g.Scopes {
			if sc != scopeCode {
				next = append(next, sc)
			}
		}
		if err := dao.UpdateFields(crossCtx, grantDao.Dao, g.ID, &model.OAuthGrantEntity{
			Scopes: next, Version: g.Version + 1, UpdatedBy: operatorUserID,
		}, "scopes", "version", "updated_by"); err != nil {
			return affected, fmt.Errorf("shrink grant scopes: %w", err)
		}
		affected++
	}
	return affected, nil
}

// ==================== 资源与校验公共 ====================

// normalizeTenantOAuthText 去首尾空白并返回 rune 数（长度按字符计，与既有服务一致）。
func trimText(raw string) string { return strings.TrimSpace(raw) }

func runeLen(s string) int { return len([]rune(s)) }

// validateMcpAudience 校验 MCP 资源规范 URI：https 绝对 URI、有 host、无 userinfo/fragment。
func validateMcpAudience(raw string) (string, bool) {
	aud := strings.TrimSpace(raw)
	if aud == "" || len(aud) > 255 {
		return "", false
	}
	u, err := url.Parse(aud)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", false
	}
	return aud, true
}

// validateBrandURL 校验同意页品牌字段 URL：空串允许；非空必须 https、与 audience 同 host、
// 无 userinfo、≤1024 字节（设计 §接口安全「品牌字段 URL 校验」）。
func validateBrandURL(raw, audienceHost string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", true
	}
	if len(v) > 1024 {
		return "", false
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", false
	}
	if !strings.EqualFold(u.Hostname(), audienceHost) {
		return "", false
	}
	return v, true
}

// audienceHost 返回 audience 的 host（用于品牌 URL 同 host 校验）。
func audienceHost(audience string) string {
	u, err := url.Parse(audience)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// authorizeOwnedMcpResource 校验资源存在、是 MCP 资源且归属当前租户（对象级鉴权）。
// 不匹配一律返回 NotExist（不泄露其他租户资源存在性）。opErr 用于系统错误兜底。
func authorizeOwnedMcpResource(ctx context.Context, db gormdao.DBGetter, tenantID, resourceID string, opErr int) (*model.APIResourceEntity, error) {
	if tenantID == "" || resourceID == "" {
		return nil, code.GetError(code.OAuthResourceNotExistError)
	}
	res, err := dao.NewAPIResourceDao(dao.WithDBGetter(db)).GetByID(ctx, resourceID)
	if err != nil {
		glog.Errorf(ctx, "[svctenant.authorizeOwnedMcpResource] dao GetByID fail, err:%v, resourceID:%s", err, resourceID)
		return nil, code.GetError(opErr)
	}
	if res == nil || res.OwnerTenantID != tenantID || res.ResourceKind != model.APIResourceKindMCP {
		return nil, code.GetError(code.OAuthResourceNotExistError)
	}
	return res, nil
}

// mcpScopeItemOf 把 scope 实体转成 DTO item。
func mcpScopeItemOf(e model.APIResourceScopeEntity) dtotenant.McpScopeItem {
	return dtotenant.McpScopeItem{
		ScopeID:     e.ID,
		ResourceID:  e.ResourceID,
		Code:        e.Code,
		Name:        e.Name,
		Description: e.Description,
		Status:      e.Status,
		CreatedAt:   tenantUnixOrZero(e.CreatedAt),
		UpdatedAt:   tenantUnixOrZero(e.UpdatedAt),
	}
}

func sortScopes(items []dtotenant.McpScopeItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Code != items[j].Code {
			return items[i].Code < items[j].Code
		}
		return items[i].ScopeID < items[j].ScopeID
	})
}
