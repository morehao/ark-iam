package svcoauthas

import (
	"context"
	"sort"
	"strings"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtooauthas"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
)

// CIMDPolicySvc CIMD → 旧 OIDC 显式准入映射管理（/v1/platform/oauth-cimd-policies）。
//
// iam_oauth_cimd_policy 是全局表（无 tenant_id，skip list）；client_id（CIMD URL）部分唯一，
// 默认无行即拒绝旧 OIDC。绑定表只记录映射，不复制 application_client 的配置字段
// （tenant/app、grant/response、scope、TTL、状态策略仍只在 application_client 保存）。
// 该表不适用于资源 profile（resource_delegated）的判断。
type CIMDPolicySvc interface {
	PageList(ctx context.Context, req *dtooauthas.CIMDPolicyListReq) (*dtooauthas.CIMDPolicyListResp, error)
	Detail(ctx context.Context, req *dtooauthas.CIMDPolicyDetailReq) (*dtooauthas.CIMDPolicyItem, error)
	Create(ctx context.Context, req *dtooauthas.CIMDPolicyCreateReq) (*dtooauthas.CIMDPolicyCreateResp, error)
	Update(ctx context.Context, req *dtooauthas.CIMDPolicyUpdateReq) error
	UpdateStatus(ctx context.Context, req *dtooauthas.CIMDPolicyStatusUpdateReq) error
	Delete(ctx context.Context, req *dtooauthas.CIMDPolicyDeleteReq) error
}

type cimdPolicySvc struct {
	db gormdao.DBGetter
}

var _ CIMDPolicySvc = (*cimdPolicySvc)(nil)

func NewCIMDPolicySvc(db gormdao.DBGetter) CIMDPolicySvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &cimdPolicySvc{db: db}
}

func (svc *cimdPolicySvc) dao() *dao.OAuthCIMDPolicyDao {
	return dao.NewOAuthCIMDPolicyDao(dao.WithDBGetter(svc.db))
}

func (svc *cimdPolicySvc) clientName(ctx context.Context, appClientID string) string {
	crossCtx := dbclient.CrossTenantContext(ctx)
	client, err := dao.NewApplicationClientDao(dao.WithDBGetter(svc.db)).GetByID(crossCtx, appClientID)
	if err != nil || client == nil {
		return ""
	}
	return client.Name
}

func (svc *cimdPolicySvc) itemOf(ctx context.Context, e model.OAuthCIMDPolicyEntity) dtooauthas.CIMDPolicyItem {
	return dtooauthas.CIMDPolicyItem{
		PolicyID:              e.ID,
		ClientID:              e.ClientID,
		ApplicationClientID:   e.ApplicationClientID,
		ApplicationClientName: svc.clientName(ctx, e.ApplicationClientID),
		Status:                e.Status,
		CreatedBy:             e.CreatedBy,
		CreatedAt:             unixOrZero(e.CreatedAt),
		UpdatedAt:             unixOrZero(e.UpdatedAt),
	}
}

// PageList 策略绑定列表（keyword 匹配 client_id / application_client_id / 绑定客户端名）。
func (svc *cimdPolicySvc) PageList(ctx context.Context, req *dtooauthas.CIMDPolicyListReq) (*dtooauthas.CIMDPolicyListResp, error) {
	rows, err := svc.dao().GetListByCond(ctx, &dao.OAuthCIMDPolicyCond{
		BaseCond: &gormdao.BaseCond{OrderField: "created_at DESC, id DESC"},
	})
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.PageList] dao fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthCIMDPolicyGetPageListError)
	}
	items := make([]dtooauthas.CIMDPolicyItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, svc.itemOf(ctx, row))
	}
	if kw := strings.ToLower(strings.TrimSpace(req.Keyword)); kw != "" {
		filtered := items[:0]
		for _, it := range items {
			haystack := strings.ToLower(it.ClientID + " " + it.ApplicationClientID + " " + it.ApplicationClientName)
			if strings.Contains(haystack, kw) {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].CreatedAt != items[j].CreatedAt {
			return items[i].CreatedAt > items[j].CreatedAt
		}
		return items[i].PolicyID > items[j].PolicyID
	})
	total := int64(len(items))
	if page, pageSize := normalizePage(req.Page, req.PageSize); page > 0 && pageSize > 0 {
		start := (page - 1) * pageSize
		if start >= len(items) {
			items = []dtooauthas.CIMDPolicyItem{}
		} else {
			end := start + pageSize
			if end > len(items) {
				end = len(items)
			}
			items = items[start:end]
		}
	}
	return &dtooauthas.CIMDPolicyListResp{List: items, Total: total}, nil
}

// Detail 策略绑定详情。
func (svc *cimdPolicySvc) Detail(ctx context.Context, req *dtooauthas.CIMDPolicyDetailReq) (*dtooauthas.CIMDPolicyItem, error) {
	entity, err := svc.dao().GetByID(ctx, req.PolicyID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.Detail] dao fail, err:%v, id:%s", err, req.PolicyID)
		return nil, code.GetError(code.OAuthCIMDPolicyGetDetailError)
	}
	if entity == nil {
		return nil, code.GetError(code.OAuthCIMDPolicyNotExistError)
	}
	item := svc.itemOf(ctx, *entity)
	return &item, nil
}

// validateCIMDPolicyRefs 校验 client_id 形状与 application_client 引用存在（跨租户按主键反查）。
func (svc *cimdPolicySvc) validateCIMDPolicyRefs(ctx context.Context, clientID, appClientID string) (string, string, bool) {
	validatedClientID, ok := validateCIMDClientID(clientID)
	if !ok {
		return "", "", false
	}
	appClientID = strings.TrimSpace(appClientID)
	if appClientID == "" {
		return "", "", false
	}
	appClient, err := dao.NewApplicationClientDao(dao.WithDBGetter(svc.db)).GetByID(dbclient.CrossTenantContext(ctx), appClientID)
	if err != nil || appClient == nil {
		return "", "", false
	}
	return validatedClientID, appClientID, true
}

// Create 新增策略绑定（client_id 部分唯一；application_client 必须存在）。
func (svc *cimdPolicySvc) Create(ctx context.Context, req *dtooauthas.CIMDPolicyCreateReq) (*dtooauthas.CIMDPolicyCreateResp, error) {
	clientID, appClientID, ok := svc.validateCIMDPolicyRefs(ctx, req.ClientID, req.ApplicationClientID)
	if !ok {
		return nil, code.GetError(code.OAuthCIMDPolicyParamInvalidError)
	}
	existing, err := svc.dao().GetByClientID(ctx, clientID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.Create] lookup fail, err:%v", err)
		return nil, code.GetError(code.OAuthCIMDPolicyCreateError)
	}
	if existing != nil {
		return nil, code.GetError(code.OAuthCIMDPolicyConflictError)
	}
	entity := &model.OAuthCIMDPolicyEntity{
		ClientID: clientID, ApplicationClientID: appClientID,
		Status:    model.OAuthCIMDPolicyStatusEnable,
		CreatedBy: req.Operator.UserID, UpdatedBy: req.Operator.UserID,
	}
	if err := svc.dao().Insert(ctx, entity); err != nil {
		if other, _ := svc.dao().GetByClientID(ctx, clientID); other != nil {
			return nil, code.GetError(code.OAuthCIMDPolicyConflictError)
		}
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.Create] insert fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthCIMDPolicyCreateError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthCIMDPolicyCreate, TargetType: model.AuditTargetTypeOAuthCIMDPolicy,
		TargetID: entity.ID, ClientID: entity.ClientID, Operator: req.Operator,
		Detail: map[string]any{"policyID": entity.ID, "clientID": entity.ClientID, "applicationClientID": entity.ApplicationClientID, "status": entity.Status, "actorRole": "platform_admin"},
	})
	return &dtooauthas.CIMDPolicyCreateResp{PolicyID: entity.ID}, nil
}

// Update 编辑绑定（client_id / application_client_id；空值表示不变）。
func (svc *cimdPolicySvc) Update(ctx context.Context, req *dtooauthas.CIMDPolicyUpdateReq) error {
	entity, err := svc.dao().GetByID(ctx, req.PolicyID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.Update] load fail, err:%v, id:%s", err, req.PolicyID)
		return code.GetError(code.OAuthCIMDPolicyUpdateError)
	}
	if entity == nil {
		return code.GetError(code.OAuthCIMDPolicyNotExistError)
	}
	clientID := strings.TrimSpace(req.ClientID)
	if clientID == "" {
		clientID = entity.ClientID
	}
	appClientID := strings.TrimSpace(req.ApplicationClientID)
	if appClientID == "" {
		appClientID = entity.ApplicationClientID
	}
	validatedClientID, validatedAppClientID, ok := svc.validateCIMDPolicyRefs(ctx, clientID, appClientID)
	if !ok {
		return code.GetError(code.OAuthCIMDPolicyParamInvalidError)
	}
	if validatedClientID != entity.ClientID {
		other, err := svc.dao().GetByClientID(ctx, validatedClientID)
		if err != nil {
			glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.Update] conflict lookup fail, err:%v", err)
			return code.GetError(code.OAuthCIMDPolicyUpdateError)
		}
		if other != nil && other.ID != entity.ID {
			return code.GetError(code.OAuthCIMDPolicyConflictError)
		}
	}
	if err := dao.UpdateFields(ctx, svc.dao().Dao, entity.ID, &model.OAuthCIMDPolicyEntity{
		ClientID: validatedClientID, ApplicationClientID: validatedAppClientID, UpdatedBy: req.Operator.UserID,
	}, "client_id", "application_client_id", "updated_by"); err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.Update] UpdateFields fail, err:%v", err)
		return code.GetError(code.OAuthCIMDPolicyUpdateError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthCIMDPolicyUpdate, TargetType: model.AuditTargetTypeOAuthCIMDPolicy,
		TargetID: entity.ID, ClientID: validatedClientID, Operator: req.Operator,
		Detail: map[string]any{"policyID": entity.ID, "clientID": validatedClientID, "applicationClientID": validatedAppClientID, "actorRole": "platform_admin"},
	})
	return nil
}

// UpdateStatus 启停策略绑定（enable/disable；停用即旧 OIDC 拒绝该 URL client）。
func (svc *cimdPolicySvc) UpdateStatus(ctx context.Context, req *dtooauthas.CIMDPolicyStatusUpdateReq) error {
	if !validCIMDPolicyStatus(req.Status) {
		return code.GetError(code.OAuthCIMDPolicyParamInvalidError)
	}
	entity, err := svc.dao().GetByID(ctx, req.PolicyID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.UpdateStatus] load fail, err:%v", err)
		return code.GetError(code.OAuthCIMDPolicyStatusUpdateError)
	}
	if entity == nil {
		return code.GetError(code.OAuthCIMDPolicyNotExistError)
	}
	if entity.Status == req.Status {
		return nil
	}
	if err := dao.UpdateFields(ctx, svc.dao().Dao, entity.ID, &model.OAuthCIMDPolicyEntity{
		Status: req.Status, UpdatedBy: req.Operator.UserID,
	}, "status", "updated_by"); err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.UpdateStatus] UpdateFields fail, err:%v", err)
		return code.GetError(code.OAuthCIMDPolicyStatusUpdateError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthCIMDPolicyUpdate, TargetType: model.AuditTargetTypeOAuthCIMDPolicy,
		TargetID: entity.ID, ClientID: entity.ClientID, Operator: req.Operator,
		Detail: map[string]any{"policyID": entity.ID, "clientID": entity.ClientID, "status": req.Status, "actorRole": "platform_admin"},
	})
	return nil
}

// Delete 软删策略绑定（软删后同 client_id 可重建；默认无行即拒绝）。
func (svc *cimdPolicySvc) Delete(ctx context.Context, req *dtooauthas.CIMDPolicyDeleteReq) error {
	entity, err := svc.dao().GetByID(ctx, req.PolicyID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.Delete] load fail, err:%v", err)
		return code.GetError(code.OAuthCIMDPolicyDeleteError)
	}
	if entity == nil {
		return code.GetError(code.OAuthCIMDPolicyNotExistError)
	}
	if err := svc.dao().Delete(ctx, entity.ID, req.Operator.UserID); err != nil {
		glog.Errorf(ctx, "[svcoauthasPlatform.CIMDPolicy.Delete] delete fail, err:%v", err)
		return code.GetError(code.OAuthCIMDPolicyDeleteError)
	}
	writeAudit(ctx, svc.db, auditEvent{
		Action: model.AuditActionOAuthCIMDPolicyDelete, TargetType: model.AuditTargetTypeOAuthCIMDPolicy,
		TargetID: entity.ID, ClientID: entity.ClientID, Operator: req.Operator,
		Detail: map[string]any{"policyID": entity.ID, "clientID": entity.ClientID, "applicationClientID": entity.ApplicationClientID, "actorRole": "platform_admin"},
	})
	return nil
}
