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
	// ResourceKind 资源种类（api/mcp；缺省 api）
	ResourceKind model.APIResourceKind `json:"resourceKind"`
	// VerificationStatus 域名控制权验证状态（pending/verified/failed）
	VerificationStatus model.APIResourceVerificationStatus `json:"verificationStatus"`
	// ScopeCount 该资源已定义的未删除 scope 数（含停用；列表回显用）
	ScopeCount int   `json:"scopeCount"`
	CreatedAt  int64 `json:"createdAt"` // 创建时间(unix秒)
	UpdatedAt  int64 `json:"updatedAt"` // 更新时间(unix秒)
}

type APIResourceListResp struct {
	List  []APIResourceListItem `json:"list"`  // 数据列表
	Total int64                 `json:"total"` // 数据总条数
}

type APIResourceCreateResp struct {
	APIResourceID string `json:"apiResourceID"` // API 资源ID
}
