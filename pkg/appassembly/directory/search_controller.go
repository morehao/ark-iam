package directory

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/glog"
)

// 目录在线搜索（POST /v1/rp/directory/*/search）的控制器层。

func operatorFromGin(ctx *gin.Context) SearchOperator {
	ident := identity.OIDCIdentityFromContext(ctx)
	if ident == nil {
		return SearchOperator{}
	}
	return SearchOperator{UserID: ident.UserID, ClientID: ident.ClientID, Scopes: ident.Scopes}
}

// readSearchBody 读取请求体（位于 router 的请求体上限之外再兜一层）。
// 返回 ok=false 时已写出错误响应。
func readSearchBody(ctx *gin.Context) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(ctx.Request.Body, directory.MaxSearchRequestBytes+1))
	if err != nil {
		writeSearchError(ctx, searchBadRequest(directory.SearchErrorInvalidFilter, "cannot read request body"))
		return nil, false
	}
	if len(body) > directory.MaxSearchRequestBytes {
		writeSearchError(ctx, searchBadRequest(directory.SearchErrorQueryTooComplex, "request body too large"))
		return nil, false
	}
	return body, true
}

// writeServiceError 把服务层错误（SearchError）或未知系统错误映射为统一信封。
func writeServiceError(ctx *gin.Context, resource string, err error) {
	var se *SearchError
	if errors.As(err, &se) {
		writeSearchError(ctx, se)
		return
	}
	// 不记录原始条件/联系方式；只记请求 ID、资源与错误本身。
	glog.Errorf(ctx, "[ctrdirectory.Search%s] fail, requestID:%s, err:%v", resource, gincontext.GetRequestID(ctx), err)
	writeSearchError(ctx, &SearchError{Status: http.StatusServiceUnavailable, Msg: "目录服务暂不可用"})
}

// SearchMembers 处理 POST /v1/rp/directory/members/search。
func (ctr *directoryCtr) SearchMembers(ctx *gin.Context) {
	raw, ok := readSearchBody(ctx)
	if !ok {
		return
	}
	req, err := directory.ParseMemberSearchReq(raw)
	if err != nil {
		writeSearchError(ctx, searchBadRequestFromContract(err))
		return
	}
	resp, err := ctr.directorySvc.SearchMembers(ctx.Request.Context(), operatorFromGin(ctx), req)
	if err != nil {
		writeServiceError(ctx, "Members", err)
		return
	}
	gincontext.Success(ctx, resp)
}

// SearchDepartments 处理 POST /v1/rp/directory/departments/search。
func (ctr *directoryCtr) SearchDepartments(ctx *gin.Context) {
	raw, ok := readSearchBody(ctx)
	if !ok {
		return
	}
	req, err := directory.ParseDepartmentSearchReq(raw)
	if err != nil {
		writeSearchError(ctx, searchBadRequestFromContract(err))
		return
	}
	resp, err := ctr.directorySvc.SearchDepartments(ctx.Request.Context(), operatorFromGin(ctx), req)
	if err != nil {
		writeServiceError(ctx, "Departments", err)
		return
	}
	gincontext.Success(ctx, resp)
}

// SearchRoles 处理 POST /v1/rp/directory/roles/search。
func (ctr *directoryCtr) SearchRoles(ctx *gin.Context) {
	raw, ok := readSearchBody(ctx)
	if !ok {
		return
	}
	req, err := directory.ParseRoleSearchReq(raw)
	if err != nil {
		writeSearchError(ctx, searchBadRequestFromContract(err))
		return
	}
	resp, err := ctr.directorySvc.SearchRoles(ctx.Request.Context(), operatorFromGin(ctx), req)
	if err != nil {
		writeServiceError(ctx, "Roles", err)
		return
	}
	gincontext.Success(ctx, resp)
}

// SearchDepartmentMemberships 处理 POST /v1/rp/directory/department-memberships/search。
func (ctr *directoryCtr) SearchDepartmentMemberships(ctx *gin.Context) {
	raw, ok := readSearchBody(ctx)
	if !ok {
		return
	}
	req, err := directory.ParseDepartmentMembershipSearchReq(raw)
	if err != nil {
		writeSearchError(ctx, searchBadRequestFromContract(err))
		return
	}
	resp, err := ctr.directorySvc.SearchDepartmentMemberships(ctx.Request.Context(), operatorFromGin(ctx), req)
	if err != nil {
		writeServiceError(ctx, "DepartmentMemberships", err)
		return
	}
	gincontext.Success(ctx, resp)
}

// SearchRoleAssignments 处理 POST /v1/rp/directory/role-assignments/search。
func (ctr *directoryCtr) SearchRoleAssignments(ctx *gin.Context) {
	raw, ok := readSearchBody(ctx)
	if !ok {
		return
	}
	req, err := directory.ParseRoleAssignmentSearchReq(raw)
	if err != nil {
		writeSearchError(ctx, searchBadRequestFromContract(err))
		return
	}
	resp, err := ctr.directorySvc.SearchRoleAssignments(ctx.Request.Context(), operatorFromGin(ctx), req)
	if err != nil {
		writeServiceError(ctx, "RoleAssignments", err)
		return
	}
	gincontext.Success(ctx, resp)
}

// searchBadRequestFromContract 把 contract 严格解码器的 *directory.SearchError 转成服务级错误。
func searchBadRequestFromContract(err error) *SearchError {
	var se *directory.SearchError
	if errors.As(err, &se) {
		return searchBadRequest(se.Code, se.Msg)
	}
	return searchBadRequest(directory.SearchErrorInvalidFilter, err.Error())
}
