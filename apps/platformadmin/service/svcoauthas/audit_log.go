package svcoauthas

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
)

// OAuthAuditLogSvc 平台授权审计只读查询（/v1/platform/oauth-audit-logs）。
//
// 复用 iam_audit_log：只返回 MCP 用户委托授权相关动作（consent/deny/revoke/管理动作），
// 不跨到旧 OIDC/登录审计。平台视角显式跨租户；detail 仅含 id/名称/版本等安全字段，
// 不存原始 code / token / secret。
type OAuthAuditLogSvc interface {
	PageList(ctx context.Context, req *dtooauthas.OAuthAuditLogListReq) (*dtooauthas.OAuthAuditLogListResp, error)
}

type oauthAuditLogSvc struct {
	db gormdao.DBGetter
}

var _ OAuthAuditLogSvc = (*oauthAuditLogSvc)(nil)

func NewOAuthAuditLogSvc(db gormdao.DBGetter) OAuthAuditLogSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &oauthAuditLogSvc{db: db}
}

var (
	oauthAuditConsentActions = []model.AuditAction{model.AuditActionConsentApprove}
	oauthAuditDenyActions    = []model.AuditAction{model.AuditActionConsentDeny}
	oauthAuditRevokeActions  = []model.AuditAction{model.AuditActionOAuthGrantRevoke}
	oauthAuditAdminActions   = []model.AuditAction{
		model.AuditActionOAuthResourceCreate, model.AuditActionOAuthResourceUpdate, model.AuditActionOAuthResourceDelete,
		model.AuditActionOAuthScopeCreate, model.AuditActionOAuthScopeUpdate, model.AuditActionOAuthScopeDelete,
		model.AuditActionOAuthTrustDomainCreate, model.AuditActionOAuthTrustDomainUpdate, model.AuditActionOAuthTrustDomainDelete,
		model.AuditActionOAuthSubscriptionCreate, model.AuditActionOAuthSubscriptionUpdate, model.AuditActionOAuthSubscriptionDelete,
		model.AuditActionOAuthCIMDPolicyCreate, model.AuditActionOAuthCIMDPolicyUpdate, model.AuditActionOAuthCIMDPolicyDelete,
	}
)

func oauthAuditActionsFor(actionType dtooauthas.OAuthAuditActionType) ([]model.AuditAction, bool) {
	switch actionType {
	case "":
		out := make([]model.AuditAction, 0, 18)
		out = append(out, oauthAuditConsentActions...)
		out = append(out, oauthAuditDenyActions...)
		out = append(out, oauthAuditRevokeActions...)
		out = append(out, oauthAuditAdminActions...)
		return out, true
	case dtooauthas.OAuthAuditActionTypeConsent:
		return oauthAuditConsentActions, true
	case dtooauthas.OAuthAuditActionTypeDeny:
		return oauthAuditDenyActions, true
	case dtooauthas.OAuthAuditActionTypeRevoke:
		return oauthAuditRevokeActions, true
	case dtooauthas.OAuthAuditActionTypeAdmin:
		return oauthAuditAdminActions, true
	default:
		return nil, false
	}
}

// actionTypeOf 把落库 AuditAction 归并为前端四类（consent/deny/revoke/admin）。
func actionTypeOf(action model.AuditAction) dtooauthas.OAuthAuditActionType {
	switch action {
	case model.AuditActionConsentApprove:
		return dtooauthas.OAuthAuditActionTypeConsent
	case model.AuditActionConsentDeny:
		return dtooauthas.OAuthAuditActionTypeDeny
	case model.AuditActionOAuthGrantRevoke:
		return dtooauthas.OAuthAuditActionTypeRevoke
	default:
		return dtooauthas.OAuthAuditActionTypeAdmin
	}
}

// PageList 授权审计列表（默认近 7 天；可按 actionType / keyword / 时间窗过滤）。
func (svc *oauthAuditLogSvc) PageList(ctx context.Context, req *dtooauthas.OAuthAuditLogListReq) (*dtooauthas.OAuthAuditLogListResp, error) {
	actions, ok := oauthAuditActionsFor(req.ActionType)
	if !ok {
		return nil, code.GetError(code.OAuthAuditLogParamInvalidError)
	}
	raw := svc.db(ctx)
	if raw == nil {
		return nil, code.GetError(code.OAuthAuditLogGetPageListError)
	}
	crossCtx := dbclient.CrossTenantContext(ctx)
	q := raw.WithContext(crossCtx).Model(&model.AuditLogEntity{}).Where("action IN ?", actions)

	startTime := req.StartTime
	if startTime <= 0 {
		startTime = time.Now().Add(-7 * 24 * time.Hour).Unix()
	}
	q = q.Where("created_at >= ?", time.Unix(startTime, 0))
	if req.EndTime > 0 {
		q = q.Where("created_at <= ?", time.Unix(req.EndTime, 0))
	}
	if kw := strings.TrimSpace(req.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("(detail LIKE ? OR target_id LIKE ? OR client_id LIKE ? OR action LIKE ? OR actor_person_id LIKE ? OR actor_user_id LIKE ?)",
			like, like, like, like, like, like)
	}
	page, pageSize := normalizePage(req.Page, req.PageSize)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.AuditLog.PageList] count fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthAuditLogGetPageListError)
	}
	if page > 0 && pageSize > 0 {
		q = q.Offset((page - 1) * pageSize).Limit(pageSize)
	}
	var rows []model.AuditLogEntity
	if err := q.Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.AuditLog.PageList] find fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthAuditLogGetPageListError)
	}
	items, err := svc.buildItems(ctx, rows)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.AuditLog.PageList] enrich fail, err:%v", err)
		return nil, code.GetError(code.OAuthAuditLogGetPageListError)
	}
	return &dtooauthas.OAuthAuditLogListResp{List: items, Total: total}, nil
}

// buildItems 回填 actorName / tenantName / target / actorRole。
func (svc *oauthAuditLogSvc) buildItems(ctx context.Context, rows []model.AuditLogEntity) ([]dtooauthas.OAuthAuditLogItem, error) {
	out := make([]dtooauthas.OAuthAuditLogItem, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	crossCtx := dbclient.CrossTenantContext(ctx)
	opts := []dao.DaoOption{dao.WithDBGetter(svc.db)}

	// 批量回填人员 / 租户 / 资源 / 客户端名称。
	userIDs, personIDs, tenantIDs, resourceIDs := []string{}, []string{}, []string{}, []string{}
	seenU, seenP, seenT, seenR := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	details := make([]map[string]any, len(rows))
	for i, row := range rows {
		var d map[string]any
		if row.Detail != "" {
			_ = json.Unmarshal([]byte(row.Detail), &d)
		}
		details[i] = d
		add := func(v string, list *[]string, seen map[string]bool) {
			if v != "" && !seen[v] {
				seen[v] = true
				*list = append(*list, v)
			}
		}
		add(row.ActorUserID, &userIDs, seenU)
		add(row.ActorPersonID, &personIDs, seenP)
		add(row.TenantID, &tenantIDs, seenT)
		if d != nil {
			if s, ok := d["resourceID"].(string); ok {
				add(s, &resourceIDs, seenR)
			}
		}
	}

	users := map[string]model.UserEntity{}
	if len(userIDs) > 0 {
		rs, err := dao.NewUserDao(opts...).GetListByCond(crossCtx, &dao.UserCond{BaseCond: &gormdao.BaseCond{IsDelete: true}, IDs: userIDs})
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			users[r.ID] = r
		}
	}
	persons := map[string]model.PersonEntity{}
	if len(personIDs) > 0 {
		rs, err := dao.NewPersonDao(opts...).GetListByCond(crossCtx, &dao.PersonCond{BaseCond: &gormdao.BaseCond{IsDelete: true}, IDs: personIDs})
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			persons[r.ID] = r
		}
	}
	tenants := map[string]model.TenantEntity{}
	if len(tenantIDs) > 0 {
		rs, err := dao.NewTenantDao(opts...).GetListByCond(crossCtx, &dao.TenantCond{BaseCond: &gormdao.BaseCond{IsDelete: true}, IDs: tenantIDs})
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			tenants[r.ID] = r
		}
	}
	resources := map[string]model.APIResourceEntity{}
	if len(resourceIDs) > 0 {
		rs, err := dao.NewAPIResourceDao(opts...).GetListByCond(crossCtx, &dao.APIResourceCond{BaseCond: &gormdao.BaseCond{IsDelete: true}, ResourceIDs: resourceIDs})
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			resources[r.ID] = r
		}
	}

	clientLabel := func(clientID, issuer string) string {
		if clientID == "" {
			return ""
		}
		client, err := dao.NewApplicationClientDao(opts...).GetByCond(crossCtx, &dao.ApplicationClientCond{Code: clientID, Issuer: issuer})
		if err == nil && client != nil && client.Name != "" {
			return client.Name
		}
		if cimd, err := dao.NewOAuthCIMDClientDao(opts...).GetByCond(crossCtx, &dao.OAuthCIMDClientCond{ClientID: clientID}); err == nil && cimd != nil && cimd.Metadata.ClientName != "" {
			return cimd.Metadata.ClientName
		}
		return clientID
	}

	for i, row := range rows {
		d := details[i]
		item := dtooauthas.OAuthAuditLogItem{
			AuditLogID: row.ID,
			CreatedAt:  unixOrZero(row.CreatedAt),
			ActionType: actionTypeOf(row.Action),
			Detail:     row.Detail,
		}

		// actorName
		if u, ok := users[row.ActorUserID]; ok && u.Name != "" {
			item.ActorName = u.Name
		} else if p, ok := persons[row.ActorPersonID]; ok && p.Name != "" {
			item.ActorName = p.Name
		} else if row.ActorUserID != "" {
			item.ActorName = row.ActorUserID
		} else if row.ActorPersonID != "" {
			item.ActorName = row.ActorPersonID
		} else {
			item.ActorName = "系统"
		}

		// tenantName
		if row.TenantID == "" {
			item.TenantName = "平台"
		} else if tn, ok := tenants[row.TenantID]; ok && tn.Name != "" {
			item.TenantName = tn.Name
		} else {
			item.TenantName = row.TenantID
		}

		// actorRole
		item.ActorRole = actorRoleOf(row, d)

		// target 摘要
		item.Target = targetOf(row, d, resources, clientLabel)
		out = append(out, item)
	}
	return out, nil
}

func stringField(d map[string]any, key string) string {
	if d == nil {
		return ""
	}
	if v, ok := d[key].(string); ok {
		return v
	}
	return ""
}

func actorRoleOf(row model.AuditLogEntity, d map[string]any) dtooauthas.OAuthAuditActorRole {
	switch role := dtooauthas.OAuthAuditActorRole(stringField(d, "actorRole")); role {
	case dtooauthas.OAuthAuditActorRoleUser, dtooauthas.OAuthAuditActorRoleTenantAdmin,
		dtooauthas.OAuthAuditActorRolePlatformAdmin, dtooauthas.OAuthAuditActorRoleSystem:
		return role
	}
	switch row.Action {
	case model.AuditActionConsentApprove, model.AuditActionConsentDeny:
		return dtooauthas.OAuthAuditActorRoleUser
	case model.AuditActionOAuthGrantRevoke:
		switch stringField(d, "revokedBy") {
		case string(model.OAuthGrantRevokedByUser):
			return dtooauthas.OAuthAuditActorRoleUser
		case string(model.OAuthGrantRevokedByTenant):
			return dtooauthas.OAuthAuditActorRoleTenantAdmin
		case string(model.OAuthGrantRevokedByPlatform):
			return dtooauthas.OAuthAuditActorRolePlatformAdmin
		case string(model.OAuthGrantRevokedByResource), string(model.OAuthGrantRevokedByMemberRemoved):
			return dtooauthas.OAuthAuditActorRoleSystem
		default:
			if row.TenantID == "" {
				return dtooauthas.OAuthAuditActorRolePlatformAdmin
			}
			return dtooauthas.OAuthAuditActorRoleSystem
		}
	default:
		if row.TenantID == "" {
			return dtooauthas.OAuthAuditActorRolePlatformAdmin
		}
		return dtooauthas.OAuthAuditActorRoleTenantAdmin
	}
}

func targetOf(row model.AuditLogEntity, d map[string]any, resources map[string]model.APIResourceEntity, clientLabel func(string, string) string) string {
	resID := stringField(d, "resourceID")
	resName := ""
	if r, ok := resources[resID]; ok {
		resName = r.Name
	}
	if resName == "" {
		resName = resID
	}
	clientID := stringField(d, "clientID")
	domain := stringField(d, "domain")
	code := stringField(d, "code")
	name := stringField(d, "name")

	switch row.Action {
	case model.AuditActionConsentApprove, model.AuditActionConsentDeny, model.AuditActionOAuthGrantRevoke:
		cl := clientLabel(clientID, stringField(d, "issuer"))
		if cl != "" && resName != "" {
			return cl + " → " + resName
		}
		if resName != "" {
			return resName
		}
		if cl != "" {
			return cl
		}
	case model.AuditActionOAuthTrustDomainCreate, model.AuditActionOAuthTrustDomainUpdate, model.AuditActionOAuthTrustDomainDelete:
		if domain != "" {
			if p := stringField(d, "purpose"); p != "" {
				return domain + " (" + p + ")"
			}
			return domain
		}
	case model.AuditActionOAuthScopeCreate, model.AuditActionOAuthScopeUpdate, model.AuditActionOAuthScopeDelete:
		if resName != "" && code != "" {
			return resName + " / " + code
		}
		if code != "" {
			return code
		}
	case model.AuditActionOAuthCIMDPolicyCreate, model.AuditActionOAuthCIMDPolicyUpdate, model.AuditActionOAuthCIMDPolicyDelete:
		if clientID != "" {
			return clientID
		}
		return row.TargetID
	}
	if name != "" {
		return name
	}
	if resName != "" {
		return resName
	}
	if clientID != "" {
		return clientLabel(clientID, stringField(d, "issuer"))
	}
	if row.TargetID != "" {
		return row.TargetID
	}
	return string(row.Action)
}
