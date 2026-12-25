package svctenant

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
	"gorm.io/gorm"
)

// McpResourceSvc 租户台「自有 MCP 资源」（/v1/tenant/mcp-resources）。
//
// iam_api_resource 是全局表（无 tenant_id）→ 所有按 ID 的写操作都必须额外断言
// owner_tenant_id == 当前租户（对象级鉴权；不匹配按 NotExist 处理，不泄露存在性）。
// 只有 resource_kind=mcp 的资源走本管理面；既有 api 资源（rpapi / iam_exchange）不变。
type McpResourceSvc interface {
	PageList(ctx context.Context, req *dtotenant.McpResourceListReq) (*dtotenant.McpResourceListResp, error)
	Detail(ctx context.Context, req *dtotenant.McpResourceDetailReq) (*dtotenant.McpResourceItem, error)
	Create(ctx context.Context, req *dtotenant.McpResourceCreateReq) (*dtotenant.McpResourceCreateResp, error)
	Update(ctx context.Context, req *dtotenant.McpResourceUpdateReq) error
	UpdateStatus(ctx context.Context, req *dtotenant.McpResourceStatusUpdateReq) error
	Delete(ctx context.Context, req *dtotenant.McpResourceDeleteReq) error
}

type mcpResourceSvc struct {
	db gormdao.DBGetter
}

var _ McpResourceSvc = (*mcpResourceSvc)(nil)

func NewMcpResourceSvc(db gormdao.DBGetter) McpResourceSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &mcpResourceSvc{db: db}
}

func (svc *mcpResourceSvc) resourceDao() *dao.APIResourceDao {
	return dao.NewAPIResourceDao(dao.WithDBGetter(svc.db))
}

func (svc *mcpResourceSvc) scopeDao() *dao.APIResourceScopeDao {
	return dao.NewAPIResourceScopeDao(dao.WithDBGetter(svc.db))
}

// PageList 本租户自有 MCP 资源（含 scope / 应用名 / 订阅数）。
func (svc *mcpResourceSvc) PageList(ctx context.Context, req *dtotenant.McpResourceListReq) (*dtotenant.McpResourceListResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthResourceGetPageListError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	if tenantID == "" {
		return nil, code.GetError(code.OAuthResourceGetPageListError)
	}
	page, pageSize := normalizeTenantOAuthPage(req.Page, req.PageSize)
	cond := &dao.APIResourceCond{
		BaseCond:      &gormdao.BaseCond{Page: page, PageSize: pageSize, OrderField: "created_at DESC, id DESC"},
		OwnerTenantID: tenantID,
		ResourceKind:  model.APIResourceKindMCP,
	}
	if kw := strings.TrimSpace(req.Keyword); kw != "" {
		k := "%" + kw + "%"
		cond.OrConditions = []gormdao.OrCond{
			{CondGroups: []gormdao.OrCondGroup{{Query: "name LIKE ?", Args: []any{k}}}},
			{CondGroups: []gormdao.OrCondGroup{{Query: "audience LIKE ?", Args: []any{k}}}},
		}
	}
	list, total, err := svc.resourceDao().GetPageListByCond(ctx, cond)
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.PageList] dao GetPageListByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthResourceGetPageListError)
	}
	items, err := svc.buildItems(ctx, tenantID, list)
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.PageList] build items fail, err:%v", err)
		return nil, code.GetError(code.OAuthResourceGetPageListError)
	}
	return &dtotenant.McpResourceListResp{List: items, Total: total}, nil
}

// Detail 自有 MCP 资源详情（跨租户/不存在 → NotExist）。
func (svc *mcpResourceSvc) Detail(ctx context.Context, req *dtotenant.McpResourceDetailReq) (*dtotenant.McpResourceItem, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthResourceGetDetailError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := authorizeOwnedMcpResource(ctx, svc.db, tenantID, req.ResourceID, code.OAuthResourceGetDetailError)
	if err != nil {
		return nil, err
	}
	items, err := svc.buildItems(ctx, tenantID, model.APIResourceEntityList{*res})
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.Detail] build items fail, err:%v", err)
		return nil, code.GetError(code.OAuthResourceGetDetailError)
	}
	return &items[0], nil
}

// Create 登记租户自有 MCP 资源。
//
// 初始态：status=disable、verification_status=pending（与前端约定一致：登记后待验证 + 停用）。
// 若 audience 的 host 命中本租户已验证/生效的域名（iam_domain.status ∈ verified/tls_ready/active），
// 则直接置 verification_status=verified（域名控制权已证明），但仍在租户显式启用后才可被授权。
func (svc *mcpResourceSvc) Create(ctx context.Context, req *dtotenant.McpResourceCreateReq) (*dtotenant.McpResourceCreateResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthResourceCreateError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	if tenantID == "" {
		return nil, code.GetError(code.OAuthResourceCreateError)
	}
	name := trimText(req.Name)
	if name == "" || runeLen(name) > 128 {
		return nil, code.GetError(code.OAuthResourceParamInvalidError)
	}
	aud, ok := validateMcpAudience(req.Audience)
	if !ok {
		return nil, code.GetError(code.OAuthResourceParamInvalidError)
	}
	host := audienceHost(aud)
	if host == "" {
		return nil, code.GetError(code.OAuthResourceParamInvalidError)
	}
	desc := trimText(req.Description)
	if runeLen(desc) > 512 {
		return nil, code.GetError(code.OAuthResourceParamInvalidError)
	}
	logo, ok := validateBrandURL(req.LogoURL, host)
	if !ok {
		return nil, code.GetError(code.OAuthResourceParamInvalidError)
	}
	terms, ok := validateBrandURL(req.TermsURL, host)
	if !ok {
		return nil, code.GetError(code.OAuthResourceParamInvalidError)
	}
	privacy, ok := validateBrandURL(req.PrivacyURL, host)
	if !ok {
		return nil, code.GetError(code.OAuthResourceParamInvalidError)
	}
	appID := strings.TrimSpace(req.AppID)
	if appID == "" {
		return nil, code.GetError(code.OAuthResourceAppInvalidError)
	}
	app, err := dao.NewApplicationDao(dao.WithDBGetter(svc.db)).GetByID(ctx, appID)
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.Create] load app fail, err:%v, appID:%s", err, appID)
		return nil, code.GetError(code.OAuthResourceCreateError)
	}
	if app == nil || app.Status != model.AppStatusEnable || app.OwnerType != model.AppOwnerTypeTenant || app.OwnerTenantID != tenantID {
		return nil, code.GetError(code.OAuthResourceAppInvalidError)
	}

	// audience 全局唯一（含软删行；iam_uk_api_resource_audience 全表唯一）。
	existing, err := svc.resourceDao().GetListByCond(ctx, &dao.APIResourceCond{
		BaseCond: &gormdao.BaseCond{IsDelete: true}, Audience: aud,
	})
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.Create] audience exists check fail, err:%v, audience:%s", err, aud)
		return nil, code.GetError(code.OAuthResourceCreateError)
	}
	if len(existing) > 0 {
		return nil, code.GetError(code.OAuthResourceAudienceConflictError)
	}

	quota := loadOAuthQuota(ctx, svc.db)
	count, err := svc.resourceDao().CountByCond(ctx, &dao.APIResourceCond{
		OwnerTenantID: tenantID, ResourceKind: model.APIResourceKindMCP,
	})
	if err != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.Create] count resources fail, err:%v", err)
		return nil, code.GetError(code.OAuthResourceCreateError)
	}
	if count >= int64(quota.MaxResourcesPerTenant) {
		return nil, code.GetError(code.OAuthResourceQuotaExceededError)
	}

	verifyStatus := model.APIResourceVerificationStatusPending
	verifiedBy := "等待域名控制权验证"
	var verifiedAt *time.Time
	if svc.tenantHostVerified(ctx, host) {
		now := time.Now()
		verifyStatus = model.APIResourceVerificationStatusVerified
		verifiedAt = &now
		verifiedBy = "域名控制权验证通过: " + host
	}

	entity := &model.APIResourceEntity{
		AppID:              appID,
		Audience:           aud,
		Name:               name,
		Status:             model.APIResourceStatusDisable,
		ResourceKind:       model.APIResourceKindMCP,
		OwnerTenantID:      tenantID,
		Description:        desc,
		LogoURL:            logo,
		TermsURL:           terms,
		PrivacyURL:         privacy,
		VerificationStatus: verifyStatus,
		VerifiedAt:         verifiedAt,
		VerifiedBy:         verifiedBy,
		CreatedBy:          req.Operator.UserID,
		UpdatedBy:          req.Operator.UserID,
	}
	if err := svc.resourceDao().Insert(ctx, entity); err != nil {
		if ok, _ := svc.audienceTaken(ctx, aud); ok {
			return nil, code.GetError(code.OAuthResourceAudienceConflictError)
		}
		glog.Errorf(ctx, "[svctenantMcpResource.Create] dao Insert fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthResourceCreateError)
	}
	writeOAuthAudit(ctx, svc.db, oauthAuditEvent{
		Action: model.AuditActionOAuthResourceCreate, TargetType: model.AuditTargetTypeAPIResource,
		TargetID: entity.ID, TenantID: tenantID, Operator: req.Operator,
		Detail: map[string]any{"resourceID": entity.ID, "name": entity.Name, "audience": entity.Audience, "appID": entity.AppID, "verificationStatus": entity.VerificationStatus},
	})
	return &dtotenant.McpResourceCreateResp{ResourceID: entity.ID}, nil
}

// Update 编辑名称 / 同意页品牌字段（audience、appID 不可改：DTO 不接收该字段）。
func (svc *mcpResourceSvc) Update(ctx context.Context, req *dtotenant.McpResourceUpdateReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthResourceUpdateError); err != nil {
		return err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := authorizeOwnedMcpResource(ctx, svc.db, tenantID, req.ResourceID, code.OAuthResourceUpdateError)
	if err != nil {
		return err
	}
	name := trimText(req.Name)
	if name == "" || runeLen(name) > 128 {
		return code.GetError(code.OAuthResourceParamInvalidError)
	}
	host := audienceHost(res.Audience)
	desc := trimText(req.Description)
	if runeLen(desc) > 512 {
		return code.GetError(code.OAuthResourceParamInvalidError)
	}
	logo, ok := validateBrandURL(req.LogoURL, host)
	if !ok {
		return code.GetError(code.OAuthResourceParamInvalidError)
	}
	terms, ok := validateBrandURL(req.TermsURL, host)
	if !ok {
		return code.GetError(code.OAuthResourceParamInvalidError)
	}
	privacy, ok := validateBrandURL(req.PrivacyURL, host)
	if !ok {
		return code.GetError(code.OAuthResourceParamInvalidError)
	}
	if err := dao.UpdateFields(ctx, svc.resourceDao().Dao, res.ID, &model.APIResourceEntity{
		Name: name, Description: desc, LogoURL: logo, TermsURL: terms, PrivacyURL: privacy, UpdatedBy: req.Operator.UserID,
	}, "name", "description", "logo_url", "terms_url", "privacy_url", "updated_by"); err != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.Update] UpdateFields fail, err:%v, resourceID:%s", err, res.ID)
		return code.GetError(code.OAuthResourceUpdateError)
	}
	writeOAuthAudit(ctx, svc.db, oauthAuditEvent{
		Action: model.AuditActionOAuthResourceUpdate, TargetType: model.AuditTargetTypeAPIResource,
		TargetID: res.ID, TenantID: tenantID, Operator: req.Operator,
		Detail: map[string]any{"resourceID": res.ID, "name": name, "audience": res.Audience},
	})
	return nil
}

// UpdateStatus 启停资源。停用：同事务撤销该资源（跨租户）全部 active grant（revoked_by=resource）
// 并失效 refresh 族 / access 存根；重新启用不复活旧已撤销授权（下次授权需重新同意）。
func (svc *mcpResourceSvc) UpdateStatus(ctx context.Context, req *dtotenant.McpResourceStatusUpdateReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthResourceStatusUpdateError); err != nil {
		return err
	}
	if req.Status != model.APIResourceStatusEnable && req.Status != model.APIResourceStatusDisable {
		return code.GetError(code.OAuthResourceParamInvalidError)
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := authorizeOwnedMcpResource(ctx, svc.db, tenantID, req.ResourceID, code.OAuthResourceStatusUpdateError)
	if err != nil {
		return err
	}
	if res.Status == req.Status {
		return nil
	}
	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		txGetter := func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }
		txOpts := []dao.DaoOption{dao.WithDBGetter(txGetter)}
		resourceDao := dao.NewAPIResourceDao(txOpts...)
		if err := dao.UpdateFields(ctx, resourceDao.Dao, res.ID, &model.APIResourceEntity{
			Status: req.Status, UpdatedBy: req.Operator.UserID,
		}, "status", "updated_by"); err != nil {
			return err
		}
		if req.Status == model.APIResourceStatusDisable {
			// 资源停用 → 所有租户对该资源的 active grant 撤销（跨租户显式声明）；refresh 族 disable + access 失效。
			if _, err := revokeTenantGrantsTx(ctx, tx, svc.db, tenantRevokeFilter{ResourceID: res.ID},
				model.OAuthGrantRevokedByResource, req.Operator, map[string]any{"source": "resource_disabled"}, tenantRevokeOptions{crossTenant: true}); err != nil {
				return err
			}
		}
		writeOAuthAudit(ctx, txGetter, oauthAuditEvent{
			Action: model.AuditActionOAuthResourceUpdate, TargetType: model.AuditTargetTypeAPIResource,
			TargetID: res.ID, TenantID: tenantID, Operator: req.Operator,
			Detail: map[string]any{"resourceID": res.ID, "status": req.Status, "previousStatus": res.Status},
		})
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.UpdateStatus] transaction fail, err:%v, resourceID:%s", txErr, res.ID)
		return code.GetError(code.OAuthResourceStatusUpdateError)
	}
	return nil
}

// Delete 软删资源：同事务撤销该资源（跨租户）全部 active grant、软删关联 scope。
func (svc *mcpResourceSvc) Delete(ctx context.Context, req *dtotenant.McpResourceDeleteReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthResourceDeleteError); err != nil {
		return err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	res, err := authorizeOwnedMcpResource(ctx, svc.db, tenantID, req.ResourceID, code.OAuthResourceDeleteError)
	if err != nil {
		return err
	}
	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		txGetter := func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }
		txOpts := []dao.DaoOption{dao.WithDBGetter(txGetter)}
		resourceDao := dao.NewAPIResourceDao(txOpts...)
		scopeDao := dao.NewAPIResourceScopeDao(txOpts...)

		// 先撤销授权（跨租户）再删资源/删 scope（同事务）。
		if _, err := revokeTenantGrantsTx(ctx, tx, svc.db, tenantRevokeFilter{ResourceID: res.ID},
			model.OAuthGrantRevokedByResource, req.Operator, map[string]any{"source": "resource_deleted"}, tenantRevokeOptions{crossTenant: true}); err != nil {
			return err
		}
		scopes, err := scopeDao.GetListByCond(ctx, &dao.APIResourceScopeCond{ResourceID: res.ID})
		if err != nil {
			return err
		}
		for _, sc := range scopes {
			if err := scopeDao.Delete(ctx, sc.ID, req.Operator.UserID); err != nil {
				return err
			}
		}
		if err := resourceDao.Delete(ctx, res.ID, req.Operator.UserID); err != nil {
			return err
		}
		writeOAuthAudit(ctx, txGetter, oauthAuditEvent{
			Action: model.AuditActionOAuthResourceDelete, TargetType: model.AuditTargetTypeAPIResource,
			TargetID: res.ID, TenantID: tenantID, Operator: req.Operator,
			Detail: map[string]any{"resourceID": res.ID, "name": res.Name, "audience": res.Audience, "deletedScopes": len(scopes)},
		})
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svctenantMcpResource.Delete] transaction fail, err:%v, resourceID:%s", txErr, res.ID)
		return code.GetError(code.OAuthResourceDeleteError)
	}
	return nil
}

func (svc *mcpResourceSvc) audienceTaken(ctx context.Context, aud string) (bool, error) {
	rows, err := svc.resourceDao().GetListByCond(ctx, &dao.APIResourceCond{
		BaseCond: &gormdao.BaseCond{IsDelete: true}, Audience: aud,
	})
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

// tenantHostVerified 判断 host 是否命中本租户已验证/生效的域名（iam_domain 租户作用域）。
// 读失败按未验证处理（不阻断资源登记；可在后续运营验证补状态）。
func (svc *mcpResourceSvc) tenantHostVerified(ctx context.Context, host string) bool {
	if host == "" {
		return false
	}
	// DomainCond.Domain 是 LIKE 模糊匹配（%host%）→ 必须再按 host **精确相等**过滤，
	// 否则已验证明细子域（如 a.x.example.com）会让更短的父 host（x.example.com）被误判为已验证
	// （把自己的已验证域名当作证明去登记不属于自己的 host）。大小写不敏感；只接受精确命中
	// 本租户 verified/tls_ready/active 的域名；子域/父域都不自动通过（fail-closed）。
	rows, err := dao.NewDomainDao(dao.WithDBGetter(svc.db)).GetListByCond(ctx, &dao.DomainCond{Domain: host})
	if err != nil {
		glog.Warnf(ctx, "[svctenantMcpResource.tenantHostVerified] load domains fail, treat unverified, err:%v, host:%s", err, host)
		return false
	}
	want := strings.ToLower(strings.TrimSpace(host))
	for _, d := range rows {
		if strings.ToLower(strings.TrimSpace(d.Domain)) != want {
			continue
		}
		switch d.Status {
		case model.DomainStatusVerified, model.DomainStatusTLSReady, model.DomainStatusActive:
			return true
		}
	}
	return false
}

// buildItems 批量回填应用名 / scope / 订阅数。
func (svc *mcpResourceSvc) buildItems(ctx context.Context, tenantID string, list model.APIResourceEntityList) ([]dtotenant.McpResourceItem, error) {
	out := make([]dtotenant.McpResourceItem, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	crossCtx := dbclient.CrossTenantContext(ctx)
	ids := make([]string, 0, len(list))
	appIDs := make([]string, 0, len(list))
	seenApp := map[string]bool{}
	for _, r := range list {
		ids = append(ids, r.ID)
		if r.AppID != "" && !seenApp[r.AppID] {
			seenApp[r.AppID] = true
			appIDs = append(appIDs, r.AppID)
		}
	}
	apps := map[string]string{}
	if len(appIDs) > 0 {
		rows, err := dao.NewApplicationDao(dao.WithDBGetter(svc.db)).GetListByCond(ctx, &dao.ApplicationCond{IDs: appIDs})
		if err != nil {
			return nil, err
		}
		for _, a := range rows {
			apps[a.ID] = a.Name
		}
	}
	scopeByRes := map[string][]dtotenant.McpScopeItem{}
	scopeRows, err := svc.scopeDao().GetListByCond(ctx, &dao.APIResourceScopeCond{ResourceIDs: ids})
	if err != nil {
		return nil, err
	}
	for _, sc := range scopeRows {
		scopeByRes[sc.ResourceID] = append(scopeByRes[sc.ResourceID], mcpScopeItemOf(sc))
	}
	for id := range scopeByRes {
		sortScopes(scopeByRes[id])
	}
	subCount := map[string]int64{}
	allSubs, err := dao.NewTenantAPIResourceDao(dao.WithDBGetter(svc.db)).GetListByCond(crossCtx, &dao.TenantAPIResourceCond{
		Status: model.TenantAPIResourceStatusEnable, ResourceIDs: ids,
	})
	if err != nil {
		return nil, err
	}
	for _, s := range allSubs {
		subCount[s.ResourceID]++
	}
	for _, r := range list {
		scopes := scopeByRes[r.ID]
		if scopes == nil {
			scopes = []dtotenant.McpScopeItem{}
		}
		sort.SliceStable(scopes, func(i, j int) bool { return scopes[i].Code < scopes[j].Code })
		verifiedAt := tenantUnixPtr(r.VerifiedAt)
		out = append(out, dtotenant.McpResourceItem{
			ResourceID:         r.ID,
			Name:               r.Name,
			Audience:           r.Audience,
			AppID:              r.AppID,
			AppName:            apps[r.AppID],
			OwnerTenantID:      r.OwnerTenantID,
			ResourceKind:       r.ResourceKind,
			Status:             r.Status,
			VerificationStatus: r.VerificationStatus,
			VerifiedAt:         verifiedAt,
			VerifiedBy:         r.VerifiedBy,
			Description:        r.Description,
			LogoURL:            r.LogoURL,
			TermsURL:           r.TermsURL,
			PrivacyURL:         r.PrivacyURL,
			Scopes:             scopes,
			SubscriberCount:    subCount[r.ID],
			CreatedAt:          tenantUnixOrZero(r.CreatedAt),
			UpdatedAt:          tenantUnixOrZero(r.UpdatedAt),
		})
	}
	return out, nil
}
