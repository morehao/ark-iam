package dtooidc

import "github.com/morehao/ark-iam/pkg/object/objauth"

type OIDCLoginResp struct {
	ContinueURL             string `json:"continueURL"`
	SessionID               string `json:"sessionID,omitempty"`
	TenantID                string `json:"tenantID,omitempty"`
	PersonID                string `json:"personID,omitempty"`
	RequiresTenantSelection bool   `json:"requiresTenantSelection,omitempty"`
	// RequiresPasswordChange 该自然人当前持临时密码（person.password_status=must_change），
	// 必须先用 POST /oidc/login/changePassword 设置新密码后才能继续登录流程。
	RequiresPasswordChange  bool                   `json:"requiresPasswordChange,omitempty"`
	Tenants                 []objauth.TenantOption `json:"tenants,omitempty"`
	// RecommendedTenantID 是 S10 邮箱域发现在「已合法成员集合内」给出的**推荐**租户（仅用于界面高亮，
	// 不缩小候选集合、不授权；无可信邮箱验证记录/无匹配时为空）。见 v3 §5.8。
	RecommendedTenantID     string `json:"recommendedTenantID,omitempty"`
	AllowPersonCreateTenant bool   `json:"allowPersonCreateTenant"`
}
