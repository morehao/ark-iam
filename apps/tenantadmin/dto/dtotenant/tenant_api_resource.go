package dtotenant

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
)

// 租户端「可授权 API 资源目录」DTO（GET /v1/tenant/api-resources）。

type TenantAPIResourceListReq struct {
	Name   string                  `json:"name" form:"name"`     // 名称(模糊)
	Status model.APIResourceStatus `json:"status" form:"status"` // 状态过滤(空=不限)
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type TenantAPIResourceItem struct {
	ResourceID         string                              `json:"resourceID"`         // API 资源ID
	Name               string                              `json:"name"`               // 资源展示名
	Audience           string                              `json:"audience"`           // OAuth audience
	AppID              string                              `json:"appID"`              // 绑定应用ID（空=app-less 内置资源）
	AppName            string                              `json:"appName"`            // 绑定应用名
	Status             model.APIResourceStatus             `json:"status"`             // 状态
	Builtin            bool                                `json:"builtin"`            // 是否内置 app-less 资源
	ResourceKind       model.APIResourceKind               `json:"resourceKind"`       // 资源种类（api/mcp）
	VerificationStatus model.APIResourceVerificationStatus `json:"verificationStatus"` // 域名控制权验证状态（pending/verified/failed）
}

type TenantAPIResourceListResp struct {
	List  []TenantAPIResourceItem `json:"list"`  // 数据列表
	Total int64                   `json:"total"` // 数据总条数
}
