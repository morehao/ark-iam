package dtooidc

import (
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objauth"
)

// RegisterPersonReq 注册 person 请求。OIDC 认证请求内完成 person 注册，
// 应用是否允许由 authRequestID 反查的 client→app 的 AllowPersonCreateTenant 决定。
// Username/PrimaryEmail/PrimaryPhone 至少填写一个。
type RegisterPersonReq struct {
	AuthRequestID string `json:"authRequestID" binding:"required"`    // OIDC 授权票据ID（携带应用上下文）
	Username      string `json:"username" binding:"max=128"`          // 用户名（全局唯一标识，可选）
	PrimaryEmail  string `json:"primaryEmail" binding:"max=128"`      // 主要邮箱（全局唯一标识，可选）
	PrimaryPhone  string `json:"primaryPhone" binding:"max=32"`       // 主要手机号（全局唯一标识，可选）
	Password      string `json:"password" binding:"required,max=128"` // 密码
	Name          string `json:"name" binding:"max=128"`              // 姓名
}

// RegisterPersonResp 注册 person 响应。
type RegisterPersonResp struct {
	PersonID                string                 `json:"personID"`                        // person ID
	RequiresPasswordLogin   bool                   `json:"requiresPasswordLogin,omitempty"` // person 已存在需走密码登录
	RequiresTenantSelection bool                   `json:"requiresTenantSelection"`         // 是否需选租户（已注册且有租户）
	Tenants                 []objauth.TenantOption `json:"tenants,omitempty"`               // 该 person 已有租户列表
	AllowPersonCreateTenant bool                   `json:"allowPersonCreateTenant"`         // 应用允许 + 零租户 → 展示创建租户
}

// CreateTenantReq 创建租户请求（注册 person 后，为零租户 person 开通租户）。
type CreateTenantReq struct {
	AuthRequestID string `json:"authRequestID" binding:"required"`
	TenantName    string `json:"tenantName" binding:"required,max=128"`
	TenantCode    string `json:"tenantCode" binding:"max=64"`
}

// CreateTenantResp 创建租户响应。
type CreateTenantResp struct {
	TenantID string `json:"tenantID"`
	PersonID string `json:"personID"`
}

// OIDCLoginConfigReq 登录页前置策略查询请求。登录页在渲染前调用，
// 由 authRequestID 反查 client→app 的策略，决定是否展示自助注册等入口。
type OIDCLoginConfigReq struct {
	AuthRequestID string `json:"authRequestID" binding:"required"` // OIDC 授权票据ID（携带应用上下文）
}

// OIDCLoginConfigResp 登录页策略配置响应。为面向扩展的通用配置对象，
// 后续可继续追加策略位字段。
type OIDCLoginConfigResp struct {
	AllowPersonCreateTenant bool `json:"allowPersonCreateTenant"` // 应用是否允许自助注册/创建租户
	// LoginMethods 生效的登录方式（组合方式，固定顺序 username_password → email_password → phone_password；
	// 当前仅密码登录，后续验证码方式将以 email_otp / phone_otp 加入）：
	// 应用级允许集合 ∩ D 租户级允许集合（中央/共享 issuer 无租户层）。空数组表示当前不允许任何登录方式。
	LoginMethods model.LoginMethodList `json:"loginMethods"`
	// AppName / AppLogoURL / AppHomepageURL 供接入方自定义登录页渲染品牌（来自 client 所属 application）。
	AppName        string `json:"appName"`
	AppLogoURL     string `json:"appLogoURL"`
	AppHomepageURL string `json:"appHomepageURL"`
}
