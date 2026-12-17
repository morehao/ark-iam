package svcapplicationclient

import (
	"context"
	"strings"

	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/golib/glog"
)

// 三个「自定义页面地址」字段的写路径校验（规则同款，错误码按字段各有一套）。
//
// 规则（唯一事实源 = pkg/urlsafe.ValidatePageURL）：
//   - 空串合法 = 清空配置（回落该页面的默认行为），并落库为空；
//   - TrimSpace 后 ≤2048；必须是 HTTPS 绝对 URL（dev / loopback http 例外沿用）；
//   - 无 userinfo / query / fragment（含空分隔符 ? #）；
//   - origin 必须等于该 client 本次写入后某条 redirect_uris 的 origin
//     （不含 allowed_origins，也不得用 post_logout_redirect_uris 当授权依据）。
//
// 三个字段互相独立，禁止任何隐式 fallback（不得 logout → login_page_url）。

// pageURLField 描述一个自定义页面地址字段（当前值 + 该字段的非法/内置不可改错误码）。
type pageURLField struct {
	name          string // 字段名（日志用）
	value         string // 请求里的原值（未 Trim）
	invalidCode   int    // 非法值错误码
	immutableCode int    // 内置客户端拒写错误码
}

// pageURLFields 汇总一次写入（Create/Update）里要校验的三个自定义页面地址字段。
func pageURLFields(loginPageURL, noAppAccessPageURL, loggedOutPageURL string) []pageURLField {
	return []pageURLField{
		{
			name:          "loginPageURL",
			value:         loginPageURL,
			invalidCode:   code.ApplicationClientLoginPageURLInvalidError,
			immutableCode: code.ApplicationClientBuiltInLoginPageURLImmutableError,
		},
		{
			name:          "noAppAccessPageURL",
			value:         noAppAccessPageURL,
			invalidCode:   code.ApplicationClientNoAppAccessPageURLInvalidError,
			immutableCode: code.ApplicationClientBuiltInNoAppAccessPageURLImmutableError,
		},
		{
			name:          "loggedOutPageURL",
			value:         loggedOutPageURL,
			invalidCode:   code.ApplicationClientLoggedOutPageURLInvalidError,
			immutableCode: code.ApplicationClientBuiltInLoggedOutPageURLImmutableError,
		},
	}
}

// validatePageURLFields 在 Create 路径校验三个页面地址字段：非空必须合法（origin 同源
// 依据 = 本次请求的 redirect_uris）。返回首个不合法字段的错误码；全部合法返回 0。
//
// 空值合法 = 清空/不配置自定义页。
func validatePageURLFields(ctx context.Context, fields []pageURLField, redirectURIs []string) int {
	for _, f := range fields {
		value := strings.TrimSpace(f.value)
		if value == "" {
			continue
		}
		if !validatePageURL(value, redirectURIs) {
			glog.Errorf(ctx, "[svcapplicationclient.validatePageURLFields] 非法的自定义页面地址, field:%s, value:%s", f.name, value)
			return f.invalidCode
		}
	}
	return 0
}

// validatePageURLFieldsForUpdate 在 Update 路径校验三个页面地址字段：
//   - 非空时：内置客户端拒写（immutableCode），合法性与「本次更新后的 redirect_uris」同源；
//   - 空串 = 清空配置（合法）。
//
// 改 redirect_uris 时同一次更新会把**三个非空页面字段都重新校验**（不只 loginPageURL），
// 否则改掉已登记的 redirect origin 后，上一处已配的页面地址会失去信任却仍留在库里。
//
// 返回首个失败字段的错误码；全部合法返回 0。
func validatePageURLFieldsForUpdate(ctx context.Context, fields []pageURLField, redirectURIs []string, builtin bool) int {
	for _, f := range fields {
		value := strings.TrimSpace(f.value)
		if value == "" {
			continue
		}
		if builtin {
			glog.Errorf(ctx, "[svcapplicationclient.validatePageURLFieldsForUpdate] 拒绝修改内置客户端自定义页面地址, field:%s, value:%s",
				f.name, value)
			return f.immutableCode
		}
		if !validatePageURL(value, redirectURIs) {
			glog.Errorf(ctx, "[svcapplicationclient.validatePageURLFieldsForUpdate] 非法的自定义页面地址, field:%s, value:%s", f.name, value)
			return f.invalidCode
		}
	}
	return 0
}
