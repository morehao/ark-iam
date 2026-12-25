package svctenant

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"gorm.io/gorm"
)

// TenantAPIResourceSubscriptionSvc 租户台「资源目录 / 订阅」（/v1/tenant/api-resource-subscriptions）。
//
// 数据模型：
//   - 「可订阅目录」= 其他租户/平台发布、resource_kind=mcp ∧ verification_status=verified ∧ status=enable 的资源（查询视图，不是表）；
//   - 订阅 = iam_tenant_api_resource 一行（本租户自有资源不走订阅表，按 owner 判定）；
//   - 取消订阅 = status=disable，并在同事务撤销本租户该资源下全部 active grant（revoked_by=tenant）；
//     重新订阅不复活旧授权。
type TenantAPIResourceSubscriptionSvc interface {
	Directory(ctx context.Context, req *dtotenant.TenantAPIResourceDirectoryReq) (*dtotenant.TenantAPIResourceDirectoryResp, error)
	Subscribe(ctx context.Context, req *dtotenant.TenantAPIResourceSubscribeReq) error
	Unsubscribe(ctx context.Context, req *dtotenant.TenantAPIResourceUnsubscribeReq) error
}

type tenantAPIResourceSubscriptionSvc struct {
	db gormdao.DBGetter
}

var _ TenantAPIResourceSubscriptionSvc = (*tenantAPIResourceSubscriptionSvc)(nil)

func NewTenantAPIResourceSubscriptionSvc(db gormdao.DBGetter) TenantAPIResourceSubscriptionSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &tenantAPIResourceSubscriptionSvc{db: db}
}

func (svc *tenantAPIResourceSubscriptionSvc) resourceDao() *dao.APIResourceDao {
	return dao.NewAPIResourceDao(dao.WithDBGetter(svc.db))
}

func (svc *tenantAPIResourceSubscriptionSvc) subscriptionDao() *dao.TenantAPIResourceDao {
	return dao.NewTenantAPIResourceDao(dao.WithDBGetter(svc.db))
}

// Directory 可订阅资源目录（含本租户订阅状态 / subscriberCount / 启用 scope）。
func (svc *tenantAPIResourceSubscriptionSvc) Directory(ctx context.Context, req *dtotenant.TenantAPIResourceDirectoryReq) (*dtotenant.TenantAPIResourceDirectoryResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthSubscriptionGetPageListError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	if tenantID == "" {
		return nil, code.GetError(code.OAuthSubscriptionGetPageListError)
	}
	crossCtx := dbclient.CrossTenantContext(ctx)

	// 可订阅视图：mcp + verified + enable，且不是本租户自有资源。
	resources, err := svc.resourceDao().GetListByCond(ctx, &dao.APIResourceCond{
		ResourceKind:       model.APIResourceKindMCP,
		Status:             model.APIResourceStatusEnable,
		VerificationStatus: model.APIResourceVerificationStatusVerified,
	})
	if err != nil {
		glog.Errorf(ctx, "[svctenantSubscription.Directory] list resources fail, err:%v", err)
		return nil, code.GetError(code.OAuthSubscriptionGetPageListError)
	}
	visible := make([]model.APIResourceEntity, 0, len(resources))
	resIDs := make([]string, 0, len(resources))
	ownerIDs := make([]string, 0, len(resources))
	seenOwner := map[string]bool{}
	for _, res := range resources {
		if res.OwnerTenantID == tenantID {
			continue // 自有资源在「自有资源」管理，不走订阅目录
		}
		visible = append(visible, res)
		resIDs = append(resIDs, res.ID)
		if res.OwnerTenantID != "" && !seenOwner[res.OwnerTenantID] {
			seenOwner[res.OwnerTenantID] = true
			ownerIDs = append(ownerIDs, res.OwnerTenantID)
		}
	}

	// 本租户订阅（租户作用域，插件自动 WHERE tenant_id）。
	mySubs, err := svc.subscriptionDao().GetListByCond(ctx, &dao.TenantAPIResourceCond{TenantID: tenantID})
	if err != nil {
		glog.Errorf(ctx, "[svctenantSubscription.Directory] list subscriptions fail, err:%v", err)
		return nil, code.GetError(code.OAuthSubscriptionGetPageListError)
	}
	subByRes := make(map[string]model.TenantAPIResourceEntity, len(mySubs))
	for _, s := range mySubs {
		subByRes[s.ResourceID] = s
	}

	// 全平台启用订阅数（cross-tenant 显式跨租户）+ 各资源启用 scope（全局按 resource_id 取）。
	subCount := map[string]int64{}
	if len(resIDs) > 0 {
		allSubs, err := svc.subscriptionDao().GetListByCond(crossCtx, &dao.TenantAPIResourceCond{
			Status: model.TenantAPIResourceStatusEnable, ResourceIDs: resIDs,
		})
		if err != nil {
			glog.Errorf(ctx, "[svctenantSubscription.Directory] count subscriptions fail, err:%v", err)
			return nil, code.GetError(code.OAuthSubscriptionGetPageListError)
		}
		for _, s := range allSubs {
			subCount[s.ResourceID]++
		}
	}
	scopeByRes := map[string][]dtotenant.McpScopeItem{}
	if len(resIDs) > 0 {
		scopes, err := dao.NewAPIResourceScopeDao(dao.WithDBGetter(svc.db)).GetListByCond(crossCtx, &dao.APIResourceScopeCond{
			ResourceIDs: resIDs, Status: model.APIResourceScopeStatusEnable,
		})
		if err != nil {
			glog.Errorf(ctx, "[svctenantSubscription.Directory] list scopes fail, err:%v", err)
			return nil, code.GetError(code.OAuthSubscriptionGetPageListError)
		}
		for _, sc := range scopes {
			scopeByRes[sc.ResourceID] = append(scopeByRes[sc.ResourceID], mcpScopeItemOf(sc))
		}
		for id := range scopeByRes {
			sortScopes(scopeByRes[id])
		}
	}

	tenants := map[string]model.TenantEntity{}
	if len(ownerIDs) > 0 {
		rows, err := dao.NewTenantDao(dao.WithDBGetter(svc.db)).GetListByCond(crossCtx, &dao.TenantCond{
			BaseCond: &gormdao.BaseCond{IsDelete: true}, IDs: ownerIDs,
		})
		if err != nil {
			glog.Errorf(ctx, "[svctenantSubscription.Directory] load tenants fail, err:%v", err)
			return nil, code.GetError(code.OAuthSubscriptionGetPageListError)
		}
		for _, row := range rows {
			tenants[row.ID] = row
		}
	}

	keyword := strings.ToLower(strings.TrimSpace(req.Keyword))
	items := make([]dtotenant.TenantAPIResourceDirectoryItem, 0, len(visible))
	for _, res := range visible {
		providerName := "平台"
		platformOwned := res.OwnerTenantID == ""
		if tn, ok := tenants[res.OwnerTenantID]; ok {
			providerName = tn.Name
			platformOwned = tn.Type == model.TenantTypePlatform
		} else if res.OwnerTenantID != "" {
			providerName = res.OwnerTenantID
		}
		if keyword != "" {
			haystack := strings.ToLower(res.Name + " " + res.Audience + " " + providerName)
			if !strings.Contains(haystack, keyword) {
				continue
			}
		}
		sub, hasSub := subByRes[res.ID]
		subStatus := model.TenantAPIResourceStatusDisable
		if hasSub {
			subStatus = sub.Status
		}
		scopes := scopeByRes[res.ID]
		if scopes == nil {
			scopes = []dtotenant.McpScopeItem{}
		}
		items = append(items, dtotenant.TenantAPIResourceDirectoryItem{
			ResourceID:         res.ID,
			Name:               res.Name,
			Audience:           res.Audience,
			Description:        res.Description,
			ProviderName:       providerName,
			OwnerTenantID:      res.OwnerTenantID,
			PlatformOwned:      platformOwned,
			Scopes:             scopes,
			Subscribed:         hasSub && sub.Status == model.TenantAPIResourceStatusEnable,
			SubscriptionStatus: subStatus,
			SubscriberCount:    subCount[res.ID],
			CreatedAt:          tenantUnixOrZero(res.CreatedAt),
			UpdatedAt:          tenantUnixOrZero(res.UpdatedAt),
		})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	total := int64(len(items))
	if page, pageSize := normalizeTenantOAuthPage(req.Page, req.PageSize); page > 0 && pageSize > 0 {
		start := (page - 1) * pageSize
		if start >= len(items) {
			items = []dtotenant.TenantAPIResourceDirectoryItem{}
		} else {
			end := start + pageSize
			if end > len(items) {
				end = len(items)
			}
			items = items[start:end]
		}
	}
	return &dtotenant.TenantAPIResourceDirectoryResp{List: items, Total: total}, nil
}

// Subscribe 订阅一个可订阅 MCP 资源（不授予任何具体 scope；幂等）。
func (svc *tenantAPIResourceSubscriptionSvc) Subscribe(ctx context.Context, req *dtotenant.TenantAPIResourceSubscribeReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthSubscriptionSubscribeError); err != nil {
		return err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	resourceID := strings.TrimSpace(req.ResourceID)
	if tenantID == "" || resourceID == "" {
		return code.GetError(code.OAuthSubscriptionParamInvalidError)
	}
	res, err := svc.resourceDao().GetByID(ctx, resourceID)
	if err != nil {
		glog.Errorf(ctx, "[svctenantSubscription.Subscribe] load resource fail, err:%v, resourceID:%s", err, resourceID)
		return code.GetError(code.OAuthSubscriptionSubscribeError)
	}
	if res == nil || res.ResourceKind != model.APIResourceKindMCP ||
		res.Status != model.APIResourceStatusEnable ||
		res.VerificationStatus != model.APIResourceVerificationStatusVerified ||
		res.OwnerTenantID == tenantID {
		return code.GetError(code.OAuthSubscriptionResourceUnavailableError)
	}

	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		txOpts := []dao.DaoOption{dao.WithDBGetter(func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) })}
		subDao := dao.NewTenantAPIResourceDao(txOpts...)
		existing, err := subDao.GetByCond(ctx, &dao.TenantAPIResourceCond{TenantID: tenantID, ResourceID: resourceID})
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.Status == model.TenantAPIResourceStatusEnable {
				return nil // 幂等：已订阅
			}
			if err := dao.UpdateFields(ctx, subDao.Dao, existing.ID, &model.TenantAPIResourceEntity{
				Status: model.TenantAPIResourceStatusEnable, SubscribedBy: req.Operator.UserID, UpdatedBy: req.Operator.UserID,
			}, "status", "subscribed_by", "updated_by"); err != nil {
				return err
			}
			writeOAuthAudit(ctx, func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }, oauthAuditEvent{
				Action: model.AuditActionOAuthSubscriptionCreate, TargetType: model.AuditTargetTypeTenantAPIResource,
				TargetID: existing.ID, TenantID: tenantID, Operator: req.Operator,
				Detail: map[string]any{"subscriptionID": existing.ID, "resourceID": resourceID, "status": model.TenantAPIResourceStatusEnable, "reactivated": true},
			})
			return nil
		}
		entity := &model.TenantAPIResourceEntity{
			TenantID: tenantID, ResourceID: resourceID,
			Status:       model.TenantAPIResourceStatusEnable,
			SubscribedBy: req.Operator.UserID,
			CreatedBy:    req.Operator.UserID, UpdatedBy: req.Operator.UserID,
		}
		if err := subDao.Insert(ctx, entity); err != nil {
			return err
		}
		writeOAuthAudit(ctx, func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }, oauthAuditEvent{
			Action: model.AuditActionOAuthSubscriptionCreate, TargetType: model.AuditTargetTypeTenantAPIResource,
			TargetID: entity.ID, TenantID: tenantID, Operator: req.Operator,
			Detail: map[string]any{"subscriptionID": entity.ID, "resourceID": resourceID, "status": model.TenantAPIResourceStatusEnable},
		})
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svctenantSubscription.Subscribe] transaction fail, err:%v, resourceID:%s", txErr, resourceID)
		return code.GetError(code.OAuthSubscriptionSubscribeError)
	}
	return nil
}

// Unsubscribe 取消订阅：status=disable，并同事务撤销本租户该资源下全部 active grant（revokedBy=tenant）。
// 幂等；重新订阅不复活旧授权。
func (svc *tenantAPIResourceSubscriptionSvc) Unsubscribe(ctx context.Context, req *dtotenant.TenantAPIResourceUnsubscribeReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.OAuthSubscriptionUnsubscribeError); err != nil {
		return err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	resourceID := strings.TrimSpace(req.ResourceID)
	if tenantID == "" || resourceID == "" {
		return code.GetError(code.OAuthSubscriptionParamInvalidError)
	}
	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		txGetter := func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }
		txOpts := []dao.DaoOption{dao.WithDBGetter(txGetter)}
		subDao := dao.NewTenantAPIResourceDao(txOpts...)
		existing, err := subDao.GetByCond(ctx, &dao.TenantAPIResourceCond{TenantID: tenantID, ResourceID: resourceID})
		if err != nil {
			return err
		}
		targetID := resourceID
		if existing != nil {
			targetID = existing.ID
			if existing.Status != model.TenantAPIResourceStatusDisable {
				if err := dao.UpdateFields(ctx, subDao.Dao, existing.ID, &model.TenantAPIResourceEntity{
					Status: model.TenantAPIResourceStatusDisable, UpdatedBy: req.Operator.UserID,
				}, "status", "updated_by"); err != nil {
					return err
				}
			}
		}
		// 取消订阅 → 同事务撤销本租户该资源下全部 active grant（revoked_by=tenant）。
		if _, err := revokeTenantGrantsTx(ctx, tx, svc.db, tenantRevokeFilter{TenantID: tenantID, ResourceID: resourceID},
			model.OAuthGrantRevokedByTenant, req.Operator, map[string]any{"source": "subscription_cancel"}, tenantRevokeOptions{}); err != nil {
			return err
		}
		writeOAuthAudit(ctx, txGetter, oauthAuditEvent{
			Action: model.AuditActionOAuthSubscriptionDelete, TargetType: model.AuditTargetTypeTenantAPIResource,
			TargetID: targetID, TenantID: tenantID, Operator: req.Operator,
			Detail: map[string]any{"resourceID": resourceID, "status": model.TenantAPIResourceStatusDisable},
		})
		return nil
	})
	if txErr != nil {
		glog.Errorf(ctx, "[svctenantSubscription.Unsubscribe] transaction fail, err:%v, resourceID:%s", txErr, resourceID)
		if errors.Is(txErr, code.GetError(code.OAuthGrantRevokeError)) {
			return txErr
		}
		return code.GetError(code.OAuthSubscriptionUnsubscribeError)
	}
	return nil
}
