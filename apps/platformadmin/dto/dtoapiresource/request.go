package dtoapiresource

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
)

// 平台端 API 资源目录管理 DTO（/v1/platform/api-resources）。

type APIResourceListReq struct {
	Name   string                  `json:"name" form:"name"`     // 名称(模糊)
	Status model.APIResourceStatus `json:"status" form:"status"` // 状态过滤(enable/disable,空=不限)
}

type APIResourceCreateReq struct {
	Name     string                  `json:"name" binding:"required"`     // 资源展示名
	Audience string                  `json:"audience" binding:"required"` // OAuth audience/resource 值(大小写敏感,全局唯一,创建后不可改)
	AppID    string                  `json:"appID" binding:"required"`    // 绑定应用ID(必填;app-less 资源只能由内置种子写入)
	Status   model.APIResourceStatus `json:"status"`                      // 状态(空=enable)
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type APIResourceUpdateReq struct {
	APIResourceID string                  `json:"-" uri:"apiResourceID" binding:"required"` // API 资源ID
	Name          string                  `json:"name"`                                     // 新名称(空=不变)
	Status        model.APIResourceStatus `json:"status"`                                   // 新状态(空=不变;enable/disable)
	// Audience / AppID 仅用于「不可改」校验：传了且与现值不同 → 拒绝；不传=不变。
	Audience *string `json:"audience"`
	AppID    *string `json:"appID"`
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}
