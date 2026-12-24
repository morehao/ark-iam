// Package svcoauthas 是平台台 MCP 授权治理管理服务（/v1/platform/oauth-*、api-resources/{id}/scopes）。
//
// 平台视角是显式跨租户（dbclient.CrossTenantContext）；不靠"ctx 恰好没有作用域"。
// 平台接口由 appassembly 在 /v1/platform 组统一挂 OIDC 业务鉴权 + 应用准入中间件
// （platform_admin_web aud），因此 service 层不再重复做人员角色校验（与既有平台服务一致）。
package svcoauthas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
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

// Quota 平台级授权配额（CIMD 抓取约束 + 每租户资源上限 / 每资源 scope 上限）。
type Quota struct {
	CIMDFetchRatePerMinute  int
	CIMDMaxDocumentBytes    int
	CIMDFetchTimeoutSeconds int
	MaxResourcesPerTenant   int
	MaxScopesPerResource    int
}

func (q Quota) withDefaults() Quota {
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

// LoadQuota 读取 gsetting oauth.quota（缺省/读取失败回退安全默认值）。
func LoadQuota(ctx context.Context, db gormdao.DBGetter) Quota {
	getter := db
	if getter == nil {
		getter = dbclient.IamDB
	}
	q := Quota{}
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
			q = Quota{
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

type auditEvent struct {
	Action     model.AuditAction
	TargetType model.AuditTargetType
	TargetID   string
	TenantID   string
	ClientID   string
	Detail     map[string]any
	Operator   objidentity.Operator
}

// writeAudit 写平台授权审计（best-effort；显式跨租户作用域；client_id > 64 只落 hash）。
func writeAudit(ctx context.Context, db gormdao.DBGetter, e auditEvent) {
	if ctx == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			glog.Errorf(ctx, "[svcoauthasPlatform.writeAudit] panic recovered, action:%s, panic:%v", e.Action, r)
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
		glog.Errorf(ctx, "[svcoauthasPlatform.writeAudit] insert fail, action:%s, err:%v", e.Action, err)
	}
}

// ==================== 平台兜底撤销 ====================

// PlatformGrantSvc 平台兜底撤销（跨租户按条件批量撤销；至少一个条件）。
type PlatformGrantSvc interface {
	Revoke(ctx context.Context, req *dtooauthas.OAuthGrantRevokeReq) (*dtooauthas.OAuthGrantRevokeResp, error)
}

type platformGrantSvc struct {
	db gormdao.DBGetter
}

func NewPlatformGrantSvc(db gormdao.DBGetter) PlatformGrantSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &platformGrantSvc{db: db}
}

// Revoke 跨租户按 tenantID / personID / clientID / resourceID 条件撤销 active grant
// （revokedBy=platform）。同一事务内逐 grant：行锁 → status=revoked、version+1 →
// 刷新族 active=disable → access 存根删除 → 审计（TenantID=该 grant 的租户）。
func (svc *platformGrantSvc) Revoke(ctx context.Context, req *dtooauthas.OAuthGrantRevokeReq) (*dtooauthas.OAuthGrantRevokeResp, error) {
	tenantID := strings.TrimSpace(req.TenantID)
	personID := strings.TrimSpace(req.PersonID)
	clientID := strings.TrimSpace(req.ClientID)
	resourceID := strings.TrimSpace(req.ResourceID)
	if tenantID == "" && personID == "" && clientID == "" && resourceID == "" {
		return nil, code.GetError(code.OAuthGrantRevokeConditionRequiredError)
	}
	crossCtx := dbclient.CrossTenantContext(ctx)

	var result dtooauthas.OAuthGrantRevokeResp
	raw := svc.db(ctx)
	if raw == nil {
		return nil, gorm.ErrInvalidDB
	}
	txErr := raw.Transaction(func(tx *gorm.DB) error {
		q := tx.WithContext(crossCtx).Model(&model.OAuthGrantEntity{}).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("deleted_at IS NULL AND status = ?", model.OAuthGrantStatusActive)
		if tenantID != "" {
			q = q.Where("tenant_id = ?", tenantID)
		}
		if personID != "" {
			q = q.Where("person_id = ?", personID)
		}
		if clientID != "" {
			q = q.Where("client_id = ?", clientID)
		}
		if resourceID != "" {
			q = q.Where("resource_id = ?", resourceID)
		}
		var grants model.OAuthGrantEntityList
		if err := q.Order("id ASC").Find(&grants).Error; err != nil {
			return err
		}
		txGetter := func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }
		txOpts := []dao.DaoOption{dao.WithDBGetter(txGetter)}
		grantDao := dao.NewOAuthGrantDao(txOpts...)
		refreshDao := dao.NewOAuthRefreshTokenDao(txOpts...)
		now := time.Now()
		for i := range grants {
			g := &grants[i]
			newVersion := g.Version + 1
			if err := dao.UpdateFields(crossCtx, grantDao.Dao, g.ID, &model.OAuthGrantEntity{
				Status: model.OAuthGrantStatusRevoked, Version: newVersion,
				RevokedAt: &now, RevokedBy: model.OAuthGrantRevokedByPlatform, UpdatedBy: req.Operator.UserID,
			}, "status", "version", "revoked_at", "revoked_by", "updated_by"); err != nil {
				return err
			}
			disabled, err := refreshDao.DisableByGrantID(crossCtx, g.ID)
			if err != nil {
				return err
			}
			var requestIDs []string
			if err := tx.WithContext(crossCtx).Model(&model.OAuthGrantRequestEntity{}).
				Where("grant_id = ?", g.ID).Pluck("request_id", &requestIDs).Error; err != nil {
				return err
			}
			accessQ := tx.WithContext(crossCtx).Model(&model.OAuthAccessTokenEntity{})
			if len(requestIDs) > 0 {
				accessQ = accessQ.Where("grant_id = ? OR request_id IN ?", g.ID, requestIDs)
			} else {
				accessQ = accessQ.Where("grant_id = ?", g.ID)
			}
			if del := accessQ.Delete(&model.OAuthAccessTokenEntity{}); del.Error != nil {
				return del.Error
			}
			result.RevokedGrants++
			result.RevokedRefreshTokens += disabled
			writeAudit(ctx, txGetter, auditEvent{
				Action: model.AuditActionOAuthGrantRevoke, TargetType: model.AuditTargetTypeOAuthGrant,
				TargetID: g.ID, TenantID: g.TenantID, ClientID: g.ClientID,
				Detail: map[string]any{
					"grantID": g.ID, "tenantID": g.TenantID, "personID": g.PersonID,
					"tenantMemberID": g.TenantMemberID, "clientID": g.ClientID,
					"resourceID": g.ResourceID, "scopes": []string(g.Scopes),
					"consentVersion": newVersion, "revokedBy": model.OAuthGrantRevokedByPlatform,
					"source": "platform_fallback", "actorRole": "platform_admin",
					"conditions": map[string]any{"tenantID": tenantID, "personID": personID, "clientID": clientID, "resourceID": resourceID},
				},
				Operator: req.Operator,
			})
		}
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.Revoke] transaction fail, err:%v, req:%+v", txErr, req)
		return nil, code.GetError(code.OAuthGrantRevokeError)
	}
	return &result, nil
}

// ==================== scope 收缩（跨租户） ====================

// shrinkScopeFromGrantsTx 停用/删除 scope 时跨租户把 code 从所有 active grant 移除并 version+1。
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

// ==================== 校验/工具 ====================

var trustDomainPattern = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// normalizeTrustDomain 归一化并校验信任域：小写域名或 *.example.com 通配域。
func normalizeTrustDomain(raw string) (string, bool) {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" || len(d) > 256 || !trustDomainPattern.MatchString(d) {
		return "", false
	}
	return d, true
}

func validTrustDomainPurpose(p model.OAuthTrustDomainPurpose) bool {
	return p == model.OAuthTrustDomainPurposeCIMD || p == model.OAuthTrustDomainPurposeResource
}

func validTrustDomainStatus(s model.OAuthTrustDomainStatus) bool {
	return s == model.OAuthTrustDomainStatusEnable || s == model.OAuthTrustDomainStatusDisable
}

func validCIMDPolicyStatus(s model.OAuthCIMDPolicyStatus) bool {
	return s == model.OAuthCIMDPolicyStatusEnable || s == model.OAuthCIMDPolicyStatusDisable
}

// validateCIMDClientID CIMD client_id 必须是 HTTPS URL（≤512、有 host、无 userinfo / fragment）。
func validateCIMDClientID(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" || len(v) > 512 {
		return "", false
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", false
	}
	return v, true
}

func validScopeCode(code string) bool {
	if code == "" || len(code) > 64 {
		return false
	}
	for _, r := range code {
		if unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func trimText(raw string) string { return strings.TrimSpace(raw) }
func runeLen(s string) int       { return len([]rune(s)) }

// normalizePage 平台列表分页：page/pageSize 都缺省 → 全部返回；否则默认 1/20、上限 100。
func normalizePage(page, pageSize int) (int, int) {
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

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// loadAnyResource 平台按主键取任意 API 资源（全局表，显式跨租户 ctx）。
func loadAnyResource(ctx context.Context, db gormdao.DBGetter, resourceID string) (*model.APIResourceEntity, error) {
	resourceID = strings.TrimSpace(resourceID)
	if resourceID == "" {
		return nil, errScopeResourceNotFound
	}
	res, err := dao.NewAPIResourceDao(dao.WithDBGetter(db)).GetByID(ctx, resourceID)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, errScopeResourceNotFound
	}
	return res, nil
}

var (
	errScopeResourceNotFound = errors.New("svcoauthasPlatform: resource not found")
	errScopeNotFound         = errors.New("svcoauthasPlatform: scope not found")
)
