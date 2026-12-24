package tenantmcpadmin

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/service/svctenant"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/morehao/golib/glog"
)

// ErrInsufficientScope 表示令牌缺少本工具要求的 resource scope。
//
// 运行时已按 Tool.Scopes 经 ResourceVerifier 的 WithResourceRequiredScopes 语义在进入
// Handler 之前判定（缺 → 403 insufficient_scope，不会进 Handler）；这里再判一次是
// 包内直调（单测）的兜底，绝不让缺 scope 的 Identity 触达 svctenant service。
var ErrInsufficientScope = errors.New("insufficient_scope")

// operatorOf 把验签后的 Identity 映射成既有 service 口径的 Operator：
// UserID = 租户成员 iam_user.id，PersonID = 自然人 id。只取已验签的 claim。
func operatorOf(identity *contract.Identity) objidentity.Operator {
	if identity == nil {
		return objidentity.Operator{}
	}
	return objidentity.Operator{UserID: identity.UserID, PersonID: identity.PersonID}
}

// prepare 是每次调用的统一前置：从已验签 Identity 取 TenantID 声明租户作用域
// （dbclient.CurrentTenantContext；绝不读请求 arguments 里的 tenantID），并组好 Operator。
func prepare(ctx context.Context, call *mcp.Call, scope string) (context.Context, objidentity.Operator, error) {
	if call == nil || call.Identity == nil {
		return nil, objidentity.Operator{}, errors.New("mcp: missing verified identity")
	}
	if !call.Identity.HasScope(scope) {
		return nil, objidentity.Operator{}, fmt.Errorf("%w: %s", ErrInsufficientScope, scope)
	}
	if strings.TrimSpace(call.Identity.TenantID) == "" {
		return nil, objidentity.Operator{}, errors.New("mcp: verified identity has no tenant_id")
	}
	return dbclient.CurrentTenantContext(ctx, call.Identity.TenantID), operatorOf(call.Identity), nil
}

// resourcesListHandler 实现 mcp_resources.list → McpResourceSvc.PageList。
func resourcesListHandler(svc svctenant.McpResourceSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeResourcesRead)
		if err != nil {
			return nil, err
		}
		var args struct {
			Page     int    `json:"page"`
			PageSize int    `json:"pageSize"`
			Keyword  string `json:"keyword"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolResourcesList, err)
		}
		resp, err := svc.PageList(ctx, &dtotenant.McpResourceListReq{
			Page:     args.Page,
			PageSize: args.PageSize,
			Keyword:  args.Keyword,
			Operator: op,
		})
		if err != nil {
			glog.Errorf(ctx, "[tenantmcpadmin.mcp_resources.list] McpResourceSvc.PageList fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return resp, nil
	}
}

// resourcesGetHandler 实现 mcp_resources.get → McpResourceSvc.Detail。
func resourcesGetHandler(svc svctenant.McpResourceSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeResourcesRead)
		if err != nil {
			return nil, err
		}
		var args struct {
			ResourceID string `json:"resourceID"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolResourcesGet, err)
		}
		resourceID := strings.TrimSpace(args.ResourceID)
		if resourceID == "" {
			return nil, code.GetError(code.OAuthResourceParamInvalidError).WithMsg("resourceID 不能为空")
		}
		resp, err := svc.Detail(ctx, &dtotenant.McpResourceDetailReq{ResourceID: resourceID, Operator: op})
		if err != nil {
			glog.Errorf(ctx, "[tenantmcpadmin.mcp_resources.get] McpResourceSvc.Detail fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return resp, nil
	}
}

// resourcesListScopesHandler 实现 mcp_resources.list_scopes → McpScopeSvc.List。
func resourcesListScopesHandler(svc svctenant.McpScopeSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeResourcesRead)
		if err != nil {
			return nil, err
		}
		var args struct {
			ResourceID string `json:"resourceID"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolResourcesListScopes, err)
		}
		resourceID := strings.TrimSpace(args.ResourceID)
		if resourceID == "" {
			return nil, code.GetError(code.OAuthResourceParamInvalidError).WithMsg("resourceID 不能为空")
		}
		resp, err := svc.List(ctx, &dtotenant.McpScopeListReq{ResourceID: resourceID, Operator: op})
		if err != nil {
			glog.Errorf(ctx, "[tenantmcpadmin.mcp_resources.list_scopes] McpScopeSvc.List fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return resp, nil
	}
}

// resourcesSetStatusHandler 实现 mcp_resources.set_status → McpResourceSvc.UpdateStatus。
func resourcesSetStatusHandler(svc svctenant.McpResourceSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeResourcesManage)
		if err != nil {
			return nil, err
		}
		var args struct {
			ResourceID string                  `json:"resourceID"`
			Status     model.APIResourceStatus `json:"status"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolResourcesSetStatus, err)
		}
		resourceID := strings.TrimSpace(args.ResourceID)
		if resourceID == "" {
			return nil, code.GetError(code.OAuthResourceParamInvalidError).WithMsg("resourceID 不能为空")
		}
		if args.Status == "" {
			return nil, code.GetError(code.OAuthResourceParamInvalidError).WithMsg("status 不能为空")
		}
		if err := svc.UpdateStatus(ctx, &dtotenant.McpResourceStatusUpdateReq{
			ResourceID: resourceID,
			Status:     args.Status,
			Operator:   op,
		}); err != nil {
			glog.Errorf(ctx, "[tenantmcpadmin.mcp_resources.set_status] McpResourceSvc.UpdateStatus fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return nil, nil
	}
}

// resourcesCreateScopeHandler 实现 mcp_resources.create_scope → McpScopeSvc.Create。
func resourcesCreateScopeHandler(svc svctenant.McpScopeSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeResourcesManage)
		if err != nil {
			return nil, err
		}
		var args struct {
			ResourceID  string `json:"resourceID"`
			Code        string `json:"code"`
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolResourcesCreateScope, err)
		}
		resourceID := strings.TrimSpace(args.ResourceID)
		if resourceID == "" {
			return nil, code.GetError(code.OAuthResourceParamInvalidError).WithMsg("resourceID 不能为空")
		}
		if strings.TrimSpace(args.Code) == "" {
			return nil, code.GetError(code.OAuthScopeParamInvalidError).WithMsg("code 不能为空")
		}
		resp, err := svc.Create(ctx, &dtotenant.McpScopeCreateReq{
			ResourceID:  resourceID,
			Code:        args.Code,
			Name:        args.Name,
			Description: args.Description,
			Operator:    op,
		})
		if err != nil {
			glog.Errorf(ctx, "[tenantmcpadmin.mcp_resources.create_scope] McpScopeSvc.Create fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return resp, nil
	}
}

// resourcesUpdateScopeHandler 实现 mcp_resources.update_scope → McpScopeSvc.Update。
func resourcesUpdateScopeHandler(svc svctenant.McpScopeSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeResourcesManage)
		if err != nil {
			return nil, err
		}
		var args struct {
			ResourceID  string                       `json:"resourceID"`
			ScopeID     string                       `json:"scopeID"`
			Name        string                       `json:"name"`
			Description string                       `json:"description"`
			Status      model.APIResourceScopeStatus `json:"status"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolResourcesUpdateScope, err)
		}
		resourceID := strings.TrimSpace(args.ResourceID)
		scopeID := strings.TrimSpace(args.ScopeID)
		if resourceID == "" || scopeID == "" {
			return nil, code.GetError(code.OAuthScopeParamInvalidError).WithMsg("resourceID 和 scopeID 不能为空")
		}
		if err := svc.Update(ctx, &dtotenant.McpScopeUpdateReq{
			ResourceID:  resourceID,
			ScopeID:     scopeID,
			Name:        args.Name,
			Description: args.Description,
			Status:      args.Status,
			Operator:    op,
		}); err != nil {
			glog.Errorf(ctx, "[tenantmcpadmin.mcp_resources.update_scope] McpScopeSvc.Update fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return nil, nil
	}
}

// resourcesDeleteScopeHandler 实现 mcp_resources.delete_scope → McpScopeSvc.Delete。
func resourcesDeleteScopeHandler(svc svctenant.McpScopeSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeResourcesManage)
		if err != nil {
			return nil, err
		}
		var args struct {
			ResourceID string `json:"resourceID"`
			ScopeID    string `json:"scopeID"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolResourcesDeleteScope, err)
		}
		resourceID := strings.TrimSpace(args.ResourceID)
		scopeID := strings.TrimSpace(args.ScopeID)
		if resourceID == "" || scopeID == "" {
			return nil, code.GetError(code.OAuthScopeParamInvalidError).WithMsg("resourceID 和 scopeID 不能为空")
		}
		if err := svc.Delete(ctx, &dtotenant.McpScopeDeleteReq{
			ResourceID: resourceID,
			ScopeID:    scopeID,
			Operator:   op,
		}); err != nil {
			glog.Errorf(ctx, "[tenantmcpadmin.mcp_resources.delete_scope] McpScopeSvc.Delete fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return nil, nil
	}
}
