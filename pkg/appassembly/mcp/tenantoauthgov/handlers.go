package tenantoauthgov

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

// grantsListHandler 实现 oauth_grants.list → TenantOAuthGrantSvc.PageList。
func grantsListHandler(svc svctenant.TenantOAuthGrantSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeGrantsRead)
		if err != nil {
			return nil, err
		}
		var args struct {
			Page       int                    `json:"page"`
			PageSize   int                    `json:"pageSize"`
			ResourceID string                 `json:"resourceID"`
			Status     model.OAuthGrantStatus `json:"status"`
			Keyword    string                 `json:"keyword"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolGrantsList, err)
		}
		resp, err := svc.PageList(ctx, &dtotenant.TenantOAuthGrantListReq{
			Page:       args.Page,
			PageSize:   args.PageSize,
			ResourceID: args.ResourceID,
			Status:     args.Status,
			Keyword:    args.Keyword,
			Operator:   op,
		})
		if err != nil {
			glog.Errorf(ctx, "[tenantoauthgov.oauth_grants.list] TenantOAuthGrantSvc.PageList fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return resp, nil
	}
}

// grantsGetHandler 实现 oauth_grants.get → TenantOAuthGrantSvc.Detail。
func grantsGetHandler(svc svctenant.TenantOAuthGrantSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeGrantsRead)
		if err != nil {
			return nil, err
		}
		var args struct {
			GrantID string `json:"grantID"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolGrantsGet, err)
		}
		grantID := strings.TrimSpace(args.GrantID)
		if grantID == "" {
			return nil, code.GetError(code.OAuthGrantParamInvalidError).WithMsg("grantID 不能为空")
		}
		resp, err := svc.Detail(ctx, &dtotenant.TenantOAuthGrantDetailReq{GrantID: grantID, Operator: op})
		if err != nil {
			glog.Errorf(ctx, "[tenantoauthgov.oauth_grants.get] TenantOAuthGrantSvc.Detail fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return resp, nil
	}
}

// grantsRevokeHandler 实现 oauth_grants.revoke → TenantOAuthGrantSvc.Revoke。
func grantsRevokeHandler(svc svctenant.TenantOAuthGrantSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeGrantsRevoke)
		if err != nil {
			return nil, err
		}
		var args struct {
			GrantID string `json:"grantID"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolGrantsRevoke, err)
		}
		grantID := strings.TrimSpace(args.GrantID)
		if grantID == "" {
			return nil, code.GetError(code.OAuthGrantParamInvalidError).WithMsg("grantID 不能为空")
		}
		resp, err := svc.Revoke(ctx, &dtotenant.TenantOAuthGrantRevokeReq{GrantID: grantID, Operator: op})
		if err != nil {
			glog.Errorf(ctx, "[tenantoauthgov.oauth_grants.revoke] TenantOAuthGrantSvc.Revoke fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return resp, nil
	}
}

// grantsRevokeByResourceHandler 实现 oauth_grants.revoke_by_resource → TenantOAuthGrantSvc.RevokeByResource。
func grantsRevokeByResourceHandler(svc svctenant.TenantOAuthGrantSvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeGrantsRevoke)
		if err != nil {
			return nil, err
		}
		var args struct {
			ResourceID string `json:"resourceID"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolGrantsRevokeByResource, err)
		}
		resourceID := strings.TrimSpace(args.ResourceID)
		if resourceID == "" {
			return nil, code.GetError(code.OAuthGrantParamInvalidError).WithMsg("resourceID 不能为空")
		}
		resp, err := svc.RevokeByResource(ctx, &dtotenant.TenantOAuthGrantRevokeByResourceReq{ResourceID: resourceID, Operator: op})
		if err != nil {
			glog.Errorf(ctx, "[tenantoauthgov.oauth_grants.revoke_by_resource] TenantOAuthGrantSvc.RevokeByResource fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, err
		}
		return resp, nil
	}
}
