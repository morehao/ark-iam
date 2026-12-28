package model

import (
	"fmt"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameTenant = "iam_tenant"

type TenantType string

const (
	TenantTypeCustomer TenantType = "customer"
	TenantTypePlatform TenantType = "platform"
)

// TenantStatus 租户生命周期状态（字符串枚举）。非 active 的租户不允许其成员登录，也不允许签发/轮换令牌。
//   - provisioning：D 建租中（尚未有 active primary），不可签发；
//   - active：可服务、可签发；active D 恰一个 active primary；
//   - suspended：offboard 后；primary disabled，issuer 已清空，不可签发。
//
// 依据 docs/design/system-design.md §4.3（租户域）与 §5.9。
type TenantStatus string

const (
	TenantStatusProvisioning TenantStatus = "provisioning" // D 建租中，不可签发
	TenantStatusActive       TenantStatus = "active"       // 正常，可签发
	TenantStatusSuspended    TenantStatus = "suspended"    // 已挂起（offboard 后）
)

// IsActive 租户是否处于可服务状态。仅 active 放行，其余取值（含空值）一律按不可用处理，
// 避免将来新增状态时被默认放行。
func (t *TenantEntity) IsActive() bool {
	return t != nil && t.Status == TenantStatusActive
}

// NormalizeTenantStatus 白名单校验租户状态（"update 场景保留原值"口径）。
// 仅接受已定义的枚举常量，非法值（含空值）回退为 active。
//
// 注意：这是历史语义，供 update/未显式指定时的默认填充使用。区分 create 场景的
// 「空=未指定」（普通 create→active、dedicated create→provisioning）请用 ParseTenantStatus。
func NormalizeTenantStatus(status TenantStatus) TenantStatus {
	switch status {
	case TenantStatusProvisioning, TenantStatusActive, TenantStatusSuspended:
		return status
	default:
		return TenantStatusActive
	}
}

// ParseTenantStatus 解析外部传入的租户状态，返回 (值, 是否为空, error)。
//   - 空字符串 → ("", true, nil)：调用方按场景决定默认值
//     （普通 create→active、dedicated create→provisioning、update→保留原值）；
//   - 非空且合法 → (值, false, nil)；
//   - 非空非法 → ("", false, 错误)：映射 101212，**不得回退 active**。
//
// 依据 docs/design/system-design.md §5.9「通用 PUT / DELETE 的守卫」。
func ParseTenantStatus(raw string) (TenantStatus, bool, error) {
	if raw == "" {
		return "", true, nil
	}
	switch TenantStatus(raw) {
	case TenantStatusProvisioning, TenantStatusActive, TenantStatusSuspended:
		return TenantStatus(raw), false, nil
	default:
		return "", false, fmt.Errorf("invalid tenant status: %q", raw)
	}
}

// TenantIsolationMode 租户隔离模式（shared/dedicated）。dedicated 由 D onboarding 写入，shared 为默认值；create-only。
type TenantIsolationMode string

const (
	TenantIsolationDedicated TenantIsolationMode = "dedicated" // 专属：自定义域 + 独立 issuer
	TenantIsolationShared    TenantIsolationMode = "shared"    // 共享：中央 issuer
)

// TenantEntity 租户。
//
// code 的唯一性口径与其余软删除表一致：**部分唯一索引**（WHERE deleted_at IS NULL），
// 使「软删一个租户 → 用同一 code 再建」不会被历史行撞键。
// GORM AutoMigrate 不支持部分索引，事实源是 automigrate.go 的 partialUniqueIndexes（幂等 DDL）。
// 注意：本列原来的普通 `uniqueIndex` tag 已删除——AutoMigrate 只增不删，
// 存量库上的旧唯一索引需要**删库重建**才会消失（见 AGENTS.md「Schema 变更约定」）。
type TenantEntity struct {
	gormdao.BaseEntity
	Code      string       `gorm:"column:code;type:varchar(64);not null;default:'';comment:租户编码"`
	CreatedBy string       `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id"`
	DbUser    string       `gorm:"column:db_user;type:varchar(64);not null;default:'';comment:数据库用户"`
	DeletedBy string       `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id"`
	Status    TenantStatus `gorm:"column:status;type:varchar(32);not null;default:'active';comment:租户状态: provisioning-建租中, active-正常, suspended-已挂起"`
	// IsolationMode 隔离模式：dedicated（专属，自定义域 + 独立 issuer）/ shared（共享，中央 issuer）。
	// dedicated 由 D onboarding 写入且 create-only：通用控制台不允许 PUT 改（见 docs/design/system-design.md §5.9）。
	IsolationMode TenantIsolationMode `gorm:"column:isolation_mode;type:varchar(16);not null;default:'shared';comment:隔离模式: dedicated-专属, shared-共享"`
	// Issuer D 租户的派生缓存 issuer（https://<primary-host><basePath>/oidc）；事实源是 iam_domain 的
	// active primary 行，本列是同事务派生缓存，S/平台为空（用平台 issuer）。
	// 唯一性由 partial unique 索引 iam_idx_tenant_issuer_dedicated_unique 兜底。
	Issuer string `gorm:"column:issuer;type:varchar(256);not null;default:'';comment:派生缓存issuer(事实源为active primary域)"`
	// AllowUsernamePasswordLogin / AllowEmailPasswordLogin / AllowPhonePasswordLogin
	// D 租户级密码登录方式开关（标识类型 × password）。仅 dedicated（D）租户生效：请求 issuer 命中该租户
	// issuer 时与申请应用级策略取交集；配置随租户保留，不随 primary 域名切换/别名变化。默认全部 enable；
	// 空值/历史行按启用，显式 disable 或无法识别的非法存储值按关闭（fail-closed）。
	// 后续验证码方式（email_otp / phone_otp）另加独立开关列（默认 disable）。
	AllowUsernamePasswordLogin TenantUsernamePasswordLoginPolicy `gorm:"column:allow_username_password_login;type:varchar(16);not null;default:'enable';comment:D租户是否允许用户名+密码登录(enable/disable)" json:"allowUsernamePasswordLogin"`
	AllowEmailPasswordLogin    TenantEmailPasswordLoginPolicy    `gorm:"column:allow_email_password_login;type:varchar(16);not null;default:'enable';comment:D租户是否允许邮箱+密码登录(enable/disable)" json:"allowEmailPasswordLogin"`
	AllowPhonePasswordLogin    TenantPhonePasswordLoginPolicy    `gorm:"column:allow_phone_password_login;type:varchar(16);not null;default:'enable';comment:D租户是否允许手机号+密码登录(enable/disable)" json:"allowPhonePasswordLogin"`
	// DomainEpoch 域名/issuer 变更版本号；host 缓存和签发门禁读它，域名写操作同事务 +1。
	DomainEpoch int64 `gorm:"column:domain_epoch;type:bigint;not null;default:0;comment:域名/issuer变更版本号"`
	// MaxIssuedExp 是签发路径持久化的「已签 JWT exp 高水位」（Unix 秒，0=未记录）。
	// 供 S11 切主域计算旧 issuer 只读验签窗口 Emax（Tend=Emax+30s）；见 v3 §5.9。
	MaxIssuedExp int64      `gorm:"column:max_issued_exp;type:bigint;not null;default:0;comment:已签JWT exp高水位(unix秒,切主域算旧只读窗口用)"`
	Name         string     `gorm:"column:name;type:varchar(128);not null;default:'';comment:租户名称"`
	Type         TenantType `gorm:"column:type;type:varchar(32);not null;default:'customer';comment:租户类型: customer-客户租户, platform-平台租户"`
	Tag          string     `gorm:"column:tag;type:varchar(64);not null;default:'';comment:标签"`
	UpdatedBy    string     `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id"`
}

func (TenantEntity) TableName() string {
	return TableNameTenant
}

// TenantUsernamePasswordLoginPolicy tenant.allow_username_password_login。
type TenantUsernamePasswordLoginPolicy string

// D 租户级「用户名 + 密码」登录开关取值（禁止硬编码）。
const (
	TenantUsernamePasswordLoginPolicyEnable  TenantUsernamePasswordLoginPolicy = "enable"
	TenantUsernamePasswordLoginPolicyDisable TenantUsernamePasswordLoginPolicy = "disable"
)

// TenantEmailPasswordLoginPolicy tenant.allow_email_password_login。
type TenantEmailPasswordLoginPolicy string

// D 租户级「邮箱 + 密码」登录开关取值（禁止硬编码）。
const (
	TenantEmailPasswordLoginPolicyEnable  TenantEmailPasswordLoginPolicy = "enable"
	TenantEmailPasswordLoginPolicyDisable TenantEmailPasswordLoginPolicy = "disable"
)

// TenantPhonePasswordLoginPolicy tenant.allow_phone_password_login。
type TenantPhonePasswordLoginPolicy string

// D 租户级「手机号 + 密码」登录开关取值（禁止硬编码）。
const (
	TenantPhonePasswordLoginPolicyEnable  TenantPhonePasswordLoginPolicy = "enable"
	TenantPhonePasswordLoginPolicyDisable TenantPhonePasswordLoginPolicy = "disable"
)

// AllowedLoginMethods 返回本租户允许的登录方式（固定顺序）。
// nil 视为不限制（全部允许）；零值/历史空值按启用处理，显式 disable 或非法存储值按关闭（fail-closed）。
func (e *TenantEntity) AllowedLoginMethods() LoginMethodList {
	if e == nil {
		return AllLoginMethods()
	}
	return loginMethodFlags(
		e.AllowUsernamePasswordLogin == "" || e.AllowUsernamePasswordLogin == TenantUsernamePasswordLoginPolicyEnable,
		e.AllowEmailPasswordLogin == "" || e.AllowEmailPasswordLogin == TenantEmailPasswordLoginPolicyEnable,
		e.AllowPhonePasswordLogin == "" || e.AllowPhonePasswordLogin == TenantPhonePasswordLoginPolicyEnable,
	)
}

// SetLoginMethods 把规范化后的登录方式集合写入三个密码方式开关列（三者均显式落 enable/disable）。
func (e *TenantEntity) SetLoginMethods(methods LoginMethodList) {
	e.AllowUsernamePasswordLogin = TenantUsernamePasswordLoginPolicyDisable
	if methods.Contains(LoginMethodUsernamePassword) {
		e.AllowUsernamePasswordLogin = TenantUsernamePasswordLoginPolicyEnable
	}
	e.AllowEmailPasswordLogin = TenantEmailPasswordLoginPolicyDisable
	if methods.Contains(LoginMethodEmailPassword) {
		e.AllowEmailPasswordLogin = TenantEmailPasswordLoginPolicyEnable
	}
	e.AllowPhonePasswordLogin = TenantPhonePasswordLoginPolicyDisable
	if methods.Contains(LoginMethodPhonePassword) {
		e.AllowPhonePasswordLogin = TenantPhonePasswordLoginPolicyEnable
	}
}

type TenantEntityList []TenantEntity

func (l TenantEntityList) ToMap() map[string]TenantEntity {
	m := make(map[string]TenantEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
