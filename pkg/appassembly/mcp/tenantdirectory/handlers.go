package tenantdirectory

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/morehao/ark-iam/contract"
	contractdir "github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/appassembly/directory"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/morehao/golib/glog"
)

// ErrInsufficientScope 表示令牌缺少本工具要求的 resource scope。
//
// 运行时已按 Tool.Scopes 经 ResourceVerifier 的 WithResourceRequiredScopes 语义在进入
// Handler 之前判定（缺 → 403 insufficient_scope，不会进 Handler）；这里再判一次是
// 包内直调（单测）的兜底，绝不让缺 scope 的 Identity 触达 DirectorySvc。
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

// membersGetHandler 实现 directory.members.get → DirectorySvc.Member。
func membersGetHandler(svc directory.DirectorySvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeMembersRead)
		if err != nil {
			return nil, err
		}
		var args struct {
			UserID string `json:"userID"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolMembersGet, err)
		}
		userID := strings.TrimSpace(args.UserID)
		if userID == "" {
			return nil, code.GetError(code.RpDirectoryBadRequestError).WithMsg("userID 不能为空")
		}
		member, err := svc.Member(ctx, userID)
		if err != nil {
			glog.Errorf(ctx, "[tenantdirectory.members.get] DirectorySvc.Member fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, code.GetError(code.RpDirectoryMembersError)
		}
		if member == nil {
			// 跨租户与不存在不可区分（防枚举），与旧 HTTP 目录 API 口径一致。
			return nil, code.GetError(code.RpDirectoryNotFoundError)
		}
		return member, nil
	}
}

// membersBatchHandler 实现 directory.members.batch → DirectorySvc.Members。
func membersBatchHandler(svc directory.DirectorySvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeMembersRead)
		if err != nil {
			return nil, err
		}
		var args struct {
			IDs []string `json:"ids"`
		}
		if err := call.DecodeArguments(&args); err != nil {
			return nil, fmt.Errorf("%s: invalid arguments: %w", ToolMembersBatch, err)
		}
		ids := normalizeIDs(args.IDs)
		if len(ids) > contractdir.MaxBatchMemberIDs {
			// 显式拒绝，不静默截断（否则调用方会以为「没返回就是不存在」）。
			return nil, code.GetError(code.RpDirectoryBadRequestError).
				WithMsg(fmt.Sprintf("ids 最多 %d 个", contractdir.MaxBatchMemberIDs))
		}
		resp, err := svc.Members(ctx, ids)
		if err != nil {
			glog.Errorf(ctx, "[tenantdirectory.members.batch] DirectorySvc.Members fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, code.GetError(code.RpDirectoryMembersError)
		}
		return resp, nil
	}
}

// departmentsTreeHandler 实现 directory.departments.tree → DirectorySvc.DepartmentTree。
func departmentsTreeHandler(svc directory.DirectorySvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeDepartmentsRead)
		if err != nil {
			return nil, err
		}
		tree, err := svc.DepartmentTree(ctx)
		if err != nil {
			glog.Errorf(ctx, "[tenantdirectory.departments.tree] DirectorySvc.DepartmentTree fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, code.GetError(code.RpDirectoryDepartmentError)
		}
		if tree == nil {
			tree = []*contractdir.Department{}
		}
		return tree, nil
	}
}

// rolesListHandler 实现 directory.roles.list → DirectorySvc.Roles。
func rolesListHandler(svc directory.DirectorySvc) mcp.Handler {
	return func(ctx context.Context, call *mcp.Call) (any, error) {
		ctx, op, err := prepare(ctx, call, ScopeRolesRead)
		if err != nil {
			return nil, err
		}
		resp, err := svc.Roles(ctx)
		if err != nil {
			glog.Errorf(ctx, "[tenantdirectory.roles.list] DirectorySvc.Roles fail, err:%v, operatorUserID:%s", err, op.UserID)
			return nil, code.GetError(code.RpDirectoryRolesError)
		}
		return resp, nil
	}
}

// normalizeIDs 去空白、去空项、去重、保序（与旧 /v1/rp/directory/members?ids= 的 parseIDs 同口径）。
func normalizeIDs(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
