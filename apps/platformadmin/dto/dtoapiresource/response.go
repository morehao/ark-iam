package dtoapiresource

import "github.com/morehao/ark-iam/pkg/model"

type APIResourceListItem struct {
	APIResourceID string                  `json:"apiResourceID"` // API 资源ID
	Name          string                  `json:"name"`          // 资源展示名
	Audience      string                  `json:"audience"`      // OAuth audience/resource 值
	AppID         string                  `json:"appID"`         // 绑定应用ID(空=app-less 内置资源)
	AppName       string                  `json:"appName"`       // 绑定应用名
	Status        model.APIResourceStatus `json:"status"`        // 状态
	Builtin       bool                    `json:"builtin"`       // 是否内置 app-less 资源
	CreatedAt     int64                   `json:"createdAt"`     // 创建时间(unix秒)
	UpdatedAt     int64                   `json:"updatedAt"`     // 更新时间(unix秒)
}

type APIResourceListResp struct {
	List  []APIResourceListItem `json:"list"`  // 数据列表
	Total int64                 `json:"total"` // 数据总条数
}

type APIResourceCreateResp struct {
	APIResourceID string `json:"apiResourceID"` // API 资源ID
}
