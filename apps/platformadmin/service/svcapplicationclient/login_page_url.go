package svcapplicationclient

import (
	"strings"

	appconfig "github.com/morehao/ark-iam/apps/platformadmin/config"
	"github.com/morehao/ark-iam/pkg/urlsafe"
)

// validatePageURL 是 application_client 三个自定义页面地址（login_page_url /
// no_app_access_page_url / logged_out_page_url）写路径校验的薄包装：
// URL 结构 / 同源 / 协议 / loopback 的规则全部在 pkg/urlsafe（唯一事实源），
// 这里只负责把「当前部署是否为 dev 环境」的配置传进去（pkg 层不读 app config）。
//
// redirectURIs 传「本次写入后」的最终列表（Update 用请求里的全量替换值）。
func validatePageURL(raw string, redirectURIs []string) bool {
	return urlsafe.ValidatePageURL(strings.TrimSpace(raw), redirectURIs, loginPageURLAllowHTTP())
}

// loginPageURLAllowHTTP 报告当前是否为允许 http 页面地址的环境（dev）。
// 与 pkg/config 对 oidc.consoles.* 的 allowHTTP 判定同口径：Server.Env 为 dev 或为空。
// 这是「dev 环境 http 放行」的旧口径，迁移到 pkg/urlsafe 后由调用方以此注入 allowHTTP，
// 保持既有行为不变。
func loginPageURLAllowHTTP() bool {
	if appconfig.Conf == nil {
		return false
	}
	return appconfig.Conf.Server.Env == "dev" || appconfig.Conf.Server.Env == ""
}
