package dtooauthas

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
)

// 平台台 API 资源 scope 定义管理 DTO（/v1/platform/api-resources/{resourceID}/scopes）。
// 平台台可管理任意 API 资源（含既有 api 资源与租户发布的 MCP 资源）的 scope 定义；
// scope 行的 tenant_id = 资源归属租户（owner_tenant_id），平台以显式跨租户作用域读写。

type APIScopeItem struct {
	ScopeID     string                       `json:"scopeID"`
	ResourceID  string                       `json:"resourceID"`
	Code        string                       `json:"code"`
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Status      model.APIResourceScopeStatus `json:"status"`
	CreatedAt   int64                        `json:"createdAt"`
	UpdatedAt   int64                        `json:"updatedAt"`
}

type APIScopeListReq struct {
	ResourceID string `json:"-" uri:"apiResourceID" binding:"required"`
	Operator   objidentity.Operator
}

type APIScopeListResp struct {
	List  []APIScopeItem `json:"list"`
	Total int64          `json:"total"`
}

type APIScopeCreateReq struct {
	ResourceID  string `json:"-" uri:"apiResourceID" binding:"required"`
	Code        string `json:"code" binding:"required"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Operator    objidentity.Operator
}

type APIScopeCreateResp struct {
	ScopeID string `json:"scopeID"`
}

type APIScopeUpdateReq struct {
	ResourceID  string                       `json:"-" uri:"apiResourceID" binding:"required"`
	ScopeID     string                       `json:"-" uri:"scopeID" binding:"required"`
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Status      model.APIResourceScopeStatus `json:"status"`
	Operator    objidentity.Operator
}

type APIScopeDeleteReq struct {
	ResourceID string `json:"-" uri:"apiResourceID" binding:"required"`
	ScopeID    string `json:"-" uri:"scopeID" binding:"required"`
	Operator   objidentity.Operator
}
