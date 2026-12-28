package model

// 登录方式模型：登录方式 = 登录标识类型（LoginIdentifierType）× 凭证方式（LoginCredentialType）。
//
// 同一标识类型可对应多种凭证方式（例如 email + password 与 email + otp 是两种独立登录方式），
// 因此配置与门禁的集合元素是**组合方式** LoginMethod（<identifier>_<credential>），而不是仅标识类型。
//
// 本期只落地密码登录的三种组合：username_password / email_password / phone_password；
// 验证码登录（email_otp / phone_otp）落地时新增对应枚举常量、开关列（默认 disable）与登录端点，
// 不能复用现有密码方式开关，避免「允许邮箱密码」隐式放行「邮箱验证码」。

// LoginIdentifierType 登录标识类型（登录页第一个输入项按格式分流的类型）。
type LoginIdentifierType string

// 登录标识类型取值（禁止硬编码）。
const (
	LoginIdentifierUsername LoginIdentifierType = "username" // 用户名
	LoginIdentifierEmail    LoginIdentifierType = "email"    // 邮箱
	LoginIdentifierPhone    LoginIdentifierType = "phone"    // 手机号
)

// LoginCredentialType 登录凭证方式（用户如何证明身份）。凭证方式与标识类型正交。
type LoginCredentialType string

// 登录凭证方式取值（禁止硬编码）。
const (
	LoginCredentialPassword LoginCredentialType = "password" // 密码
	// 预留：验证码登录落地时增加 LoginCredentialOTP LoginCredentialType = "otp"，
	// 对应组合方式 email_otp / phone_otp（本包 IsValidLoginMethod 暂不接纳未实现方式）。
)

// LoginMethod 完整登录方式：<identifier>_<credential>（如 email_password、email_otp）。
type LoginMethod string

// 登录方式取值（禁止硬编码）。当前仅实现密码组合。
const (
	LoginMethodUsernamePassword LoginMethod = "username_password" // 用户名 + 密码
	LoginMethodEmailPassword    LoginMethod = "email_password"    // 邮箱 + 密码
	LoginMethodPhonePassword    LoginMethod = "phone_password"    // 手机号 + 密码
	// 预留（尚未实现，当前非法）：LoginMethodEmailOTP = "email_otp"、LoginMethodPhoneOTP = "phone_otp"。
)

// LoginMethodList 登录方式集合（按 username_password → email_password → phone_password 固定顺序；
// 规范化后无重复）。仅用于计算与 DTO 传输，不作为 DB JSON 列载具：开关态分别落在
// iam_application / iam_tenant 的密码方式 enable/disable 枚举列上。
type LoginMethodList []LoginMethod

var allLoginMethods = [...]LoginMethod{
	LoginMethodUsernamePassword,
	LoginMethodEmailPassword,
	LoginMethodPhonePassword,
}

// AllLoginMethods 返回当前已支持的全部登录方式（固定顺序，每次返回新切片，防调用方改到共享值）。
func AllLoginMethods() LoginMethodList {
	return LoginMethodList{
		LoginMethodUsernamePassword,
		LoginMethodEmailPassword,
		LoginMethodPhonePassword,
	}
}

// LoginMethodFor 把「标识类型 + 凭证方式」组合为完整登录方式。
// 当前仅支持密码组合；未实现的组合（如验证码）返回 ok=false（fail-closed，拒绝配置/登录）。
func LoginMethodFor(identifierType LoginIdentifierType, credentialType LoginCredentialType) (LoginMethod, bool) {
	if credentialType != LoginCredentialPassword {
		return "", false
	}
	switch identifierType {
	case LoginIdentifierUsername:
		return LoginMethodUsernamePassword, true
	case LoginIdentifierEmail:
		return LoginMethodEmailPassword, true
	case LoginIdentifierPhone:
		return LoginMethodPhonePassword, true
	default:
		return "", false
	}
}

// IsValidLoginMethod 判断是否为当前支持的登录方式（白名单；未实现的验证码组合暂不合法）。
func IsValidLoginMethod(method LoginMethod) bool {
	switch method {
	case LoginMethodUsernamePassword, LoginMethodEmailPassword, LoginMethodPhonePassword:
		return true
	default:
		return false
	}
}

// NormalizeLoginMethods 校验并规范化一组登录方式：
// 非法值返回 ok=false；合法值去重并按 username_password → email_password → phone_password 固定顺序输出。
// 空集合合法（表示该层未允许任何登录方式）；nil 与空集合的「未提供/显式置空」语义由调用方区分。
func NormalizeLoginMethods(in LoginMethodList) (LoginMethodList, bool) {
	seen := make(map[LoginMethod]struct{}, len(in))
	for _, method := range in {
		if !IsValidLoginMethod(method) {
			return nil, false
		}
		seen[method] = struct{}{}
	}
	out := make(LoginMethodList, 0, len(allLoginMethods))
	for _, method := range allLoginMethods {
		if _, ok := seen[method]; ok {
			out = append(out, method)
		}
	}
	return out, true
}

// Contains 判断集合是否包含指定登录方式。
func (l LoginMethodList) Contains(method LoginMethod) bool {
	for _, m := range l {
		if m == method {
			return true
		}
	}
	return false
}

// Intersect 返回两个集合的交集（固定顺序、去重）。
func (l LoginMethodList) Intersect(other LoginMethodList) LoginMethodList {
	out := make(LoginMethodList, 0, len(allLoginMethods))
	for _, method := range allLoginMethods {
		if l.Contains(method) && other.Contains(method) {
			out = append(out, method)
		}
	}
	return out
}

// loginMethodFlags 把三个密码登录方式开关归一为登录方式集合。
// 开关列为 varchar(16) enable/disable，默认 enable；零值（历史行/测试夹具）按启用处理（保持既有
// 三种标识皆可登录的行为）；仅 enable/空值视为启用，disable 或无法识别的非法存储值按关闭（fail-closed）。
func loginMethodFlags(usernamePassword, emailPassword, phonePassword bool) LoginMethodList {
	out := make(LoginMethodList, 0, len(allLoginMethods))
	if usernamePassword {
		out = append(out, LoginMethodUsernamePassword)
	}
	if emailPassword {
		out = append(out, LoginMethodEmailPassword)
	}
	if phonePassword {
		out = append(out, LoginMethodPhonePassword)
	}
	return out
}
