package dtotenant

import "github.com/morehao/ark-iam/pkg/object/objidentity"

// 服务账号 scope 授权管理 DTO（/v1/tenant/machine-users/{machineUserID}/scopes）。

type MachineUserScopeListReq struct {
	MachineUserID string `json:"-" uri:"machineUserID" binding:"required"` // 服务账号ID
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

// MachineUserScopeItem 授权页回显的一项：资源 + 当前已授 scope 集合（未授权则 scopes=[]）。
type MachineUserScopeItem struct {
	ResourceID string   `json:"resourceID"` // API 资源ID
	Name       string   `json:"name"`       // 资源展示名
	Audience   string   `json:"audience"`   // OAuth audience
	AppID      string   `json:"appID"`      // 绑定应用ID（空=app-less）
	AppName    string   `json:"appName"`    // 绑定应用名（空=app-less）
	Scopes     []string `json:"scopes"`     // 该资源上已授 scope 列表（按字典序）
}

// MachineUserScopeListResp 是 GET .../scopes 的响应（直接 JSON 数组，见 design 接口设计）。
type MachineUserScopeListResp []MachineUserScopeItem

type MachineUserScopeGrant struct {
	ResourceID string   `json:"resourceID"` // API 资源ID
	Scopes     []string `json:"scopes"`     // 该资源上的 scope 集合（空=不授该资源）
}

type MachineUserScopeUpdateReq struct {
	MachineUserID string                  `json:"-" uri:"machineUserID" binding:"required"` // 服务账号ID
	Grants        []MachineUserScopeGrant `json:"grants"`                                   // 全量替换的整份授权
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}
