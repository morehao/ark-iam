package tenantdomain

import (
	"strings"

	"golang.org/x/net/idna"
)

// NormalizeHost 是 host 归一的唯一入口（G3）：小写、去端口、去末尾点、去空白、punycode。
//
// Host 解析（pkg/appassembly.resolveHost）、写库归一（svcdomain.normalizeHost）、issuer 派生
// （DeriveIssuer）与邮箱域发现（pkg/core/persondomain）都必须经由此单入口，避免「看起来一样的
// host 命中不了」（下划线/大写/尾点/IDN 变体四处各写一套导致不一致）。
//
// 归一规则（按顺序）：
//  1. TrimSpace；
//  2. 去端口（首个 ':' 之后全丢，IPv6 字面量不在自定义域名场景内）；
//  3. 去单个末尾点（FQDN 尾点）；
//  4. ToLower；
//  5. 若含非 ASCII，按 IDNA Lookup Profile 转 punycode（xn--）；转换失败返回原（已小写）值，
//     不 panic——校验/拒绝归调用方。
//
// 返回空串表示输入为空（调用方据此报 format 错误）。
func NormalizeHost(h string) string {
	h = strings.TrimSpace(h)
	if i := strings.IndexByte(h, ':'); i >= 0 {
		h = h[:i]
	}
	h = strings.TrimSuffix(h, ".")
	h = strings.ToLower(h)
	if h == "" {
		return ""
	}
	if isASCII(h) {
		return h
	}
	if ascii, err := idna.Lookup.ToASCII(h); err == nil {
		return strings.ToLower(ascii)
	}
	return h
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
