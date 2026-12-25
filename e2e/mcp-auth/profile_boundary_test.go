package mcpverify

// V1/V2 两套令牌 profile 的边界黑盒骨架（V3、V4、V9 的 HTTP/claims 侧）。
//
// 单 issuer 后两类令牌共用同一个 issuer、同一组端点、同一个 JWKS，因此「只看签名和 aud
// 都对」不能证明它是哪类令牌。必须在 claims 层验证：
//   - 新资源 token：typ=at+jwt（RFC 9068）、aud 严格等于唯一资源、token_profile=resource_delegated、
//     非空 tenant_id / user_id（租户成员）、scope、TTL ≤ 900s；
//   - 服务账号 token：token_profile=resource_client_credentials（T7 起统一；不再签发无
//     token_profile 的旧 legacy 形状），与 resource_delegated 同 issuer / 同 aud 时仍须靠
//     profile 区分——资源按显式 AcceptedTokenProfiles 决定是否接受。
//
// 边界：
//   - 本文件只断言「拿到的令牌 claims 形状」与「令牌端点/授权端点的拒绝行为」；
//   - sdk/rp 验签器的正反拒绝（默认 legacy 拒新 token、MCP 缺省只收 resource_delegated，
//     显式 accepted 才收 resource_client_credentials；同 issuer/同 aud/同密钥背靠 profile 区分）
//     属 D lane 的 Go 单测（sdk/rp/verifier_profile_test.go，T2/T9），
//     黑盒模块不 import sdk/rp；
//   - 需要真实资源/同意/刷新夹具的项（跨 profile code/refresh 兑换、A→B、refresh 重签）在
//     pending_test.go 里列出依赖，T16 解除 skip 并在带夹具的部署上跑。

import (
	"net/url"
	"testing"
	"time"
)

// TestV4_OpenIDWithResourceRejected 覆盖 V4 路由规则：
// 「单一 resource 且带 openid → 拒绝 invalid_request（本期不承诺一次授权返回两类令牌）」。
//
// 必须用「不带 prompt 的普通授权请求」：如果实现没有这条规则，正常请求会跳登录页；
// 用了 prompt=none 的话 provider 自己也会给 invalid_request，无法区分是否实现了规则。
// 因此断言「直接 302 回 redirect_uri 且 error=invalid_request + iss」；若跳到登录页 → 红。
//
// 需要夹具（没有则 skip，不算通过证据）：
//
//	MCP_VERIFY_RESOURCE_CLIENT_ID  已启用 allow_resource_authorization 的预注册客户端
//	MCP_VERIFY_RESOURCE_REDIRECT_URI 该客户端登记的 redirect_uri
//	MCP_VERIFY_RESOURCE           已登记 MCP 资源的规范 URI
func TestV4_OpenIDWithResourceRejected(t *testing.T) {
	h := newHarness(t)
	resource := mustEnv(t, envResource, "需要已登记 MCP 资源规范 URI（T8 资源目录 + T16 夹具）")
	clientID := mustEnv(t, envResourceClientID, "需要已启用 allow_resource_authorization 的预注册客户端（T8/T12 夹具）")
	redirectURI := mustEnv(t, envResourceRedirect, "需要该资源 profile 客户端登记的 redirect_uri（T12/T16 夹具）")

	state := randomToken(t, 12)
	q := map[string][]string{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {"openid"},
		"resource":              {resource},
		"state":                 {state},
		"code_challenge":        {pkceS256(t, randomToken(t, 32))},
		"code_challenge_method": {"S256"},
	}
	res := h.get(h.protocol("/authorize") + "?" + encodeQuery(q))
	if res.status >= 300 && res.status < 400 {
		loc := requireRedirect(t, res, "openid+resource 授权请求")
		if !redirectTargetMatches(loc, redirectURI) {
			t.Fatalf("openid+resource 应直接拒绝并回调 redirect_uri，实际 Location=%q（疑似仍走登录页/旧流程）", loc.String())
		}
		got := loc.Query()
		if got.Get("error") != "invalid_request" {
			t.Errorf("openid+resource 错误码 = %q，期望 invalid_request（V2 profile 规则）", got.Get("error"))
		}
		if got.Get("state") != state {
			t.Errorf("openid+resource 错误响应 state = %q，期望 %q", got.Get("state"), state)
		}
		if got.Get("iss") != h.issuer {
			t.Errorf("openid+resource 错误响应 iss = %q，期望平台 issuer %q", got.Get("iss"), h.issuer)
		}
		return
	}
	t.Fatalf("openid+resource 授权请求应被立即拒绝（302 error=invalid_request 到 redirect_uri），实际 %d：%s（可能跳去登录页 = 未实现该规则）",
		res.status, res.summary())
}

// TestV4_MultipleOrEmptyResourceRejected 覆盖 V3/V4 的 resource 唯一性：
// 重复 / 多值 / 空值 resource 在授权前被拒（invalid_target 或 invalid_request），不得进入登录页。
// 需要与 TestV4_OpenIDWithResourceRejected 相同的资源 profile 夹具。
func TestV4_MultipleOrEmptyResourceRejected(t *testing.T) {
	h := newHarness(t)
	resource := mustEnv(t, envResource, "需要已登记 MCP 资源规范 URI（T8 资源目录 + T16 夹具）")
	clientID := mustEnv(t, envResourceClientID, "需要已启用 allow_resource_authorization 的预注册客户端（T8/T12 夹具）")
	redirectURI := mustEnv(t, envResourceRedirect, "需要该资源 profile 客户端登记的 redirect_uri（T12/T16 夹具）")
	scope := envOr(envResourceScope, "mcp:read")

	cases := []struct {
		name     string
		resource []string
	}{
		{name: "重复 resource 值", resource: []string{resource, resource}},
		{name: "两个不同 resource（A、B）", resource: []string{resource, resource + "/second"}},
		{name: "空字符串 resource", resource: []string{""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := randomToken(t, 12)
			q := map[string][]string{
				"client_id":             {clientID},
				"redirect_uri":          {redirectURI},
				"response_type":         {"code"},
				"scope":                 {scope},
				"resource":              tc.resource,
				"state":                 {state},
				"code_challenge":        {pkceS256(t, randomToken(t, 32))},
				"code_challenge_method": {"S256"},
			}
			res := h.get(h.protocol("/authorize") + "?" + encodeQuery(q))
			loc := requireRedirect(t, res, tc.name+" 授权请求")
			if !redirectTargetMatches(loc, redirectURI) {
				t.Fatalf("%s 应直接拒绝并回调 redirect_uri，实际 Location=%q（疑似进入登录页）", tc.name, loc.String())
			}
			got := loc.Query()
			errCode := got.Get("error")
			if errCode != "invalid_target" && errCode != "invalid_request" {
				t.Errorf("%s 错误码 = %q，期望 invalid_target（V3）或 invalid_request（V2 profile 规则）", tc.name, errCode)
			}
			if got.Get("state") != state {
				t.Errorf("%s 错误响应 state = %q，期望 %q", tc.name, got.Get("state"), state)
			}
			if got.Get("iss") != h.issuer {
				t.Errorf("%s 错误响应 iss = %q，期望平台 issuer %q", tc.name, got.Get("iss"), h.issuer)
			}
		})
	}
}

// TestV3_ResourceAccessTokenClaims 覆盖 V3 令牌层：
// 资源 access token 的 aud 有且仅有一个值（用户声称的资源 URI），typ=at+jwt，
// token_profile=resource_delegated，含 tenant_id / user_id（租户成员）/ scope，TTL ≤ 900s。
//
// 令牌由 T16 的完整同意流产生后通过环境变量传入（T4 不实现同意闭环）：
//
//	MCP_VERIFY_RESOURCE_ACCESS_TOKEN + MCP_VERIFY_RESOURCE
//
// 未设置 → skip（不算通过证据）。签名验签与 sdk/rp 策略由 D lane 单测覆盖。
func TestV3_ResourceAccessTokenClaims(t *testing.T) {
	h := newHarness(t)
	token := mustEnv(t, envResourceToken, "需要由 T16 完整资源授权流程（同意→换码）产出的资源 profile access token")
	resource := mustEnv(t, envResource, "需要该 access token 应唯一指向的资源规范 URI")

	parts := decodeJWT(t, token)

	if typ := claimString(t, parts.header, "typ"); typ != "at+jwt" {
		t.Errorf("资源 access token header typ = %q，期望 at+jwt（RFC 9068；V2 令牌区分）", typ)
	}
	if tp := claimString(t, parts.claims, "token_profile"); tp != "resource_delegated" {
		t.Errorf("资源 access token token_profile = %q，期望 resource_delegated（V2/V9）", tp)
	}
	aud := claimAudience(t, parts.claims)
	if len(aud) != 1 {
		t.Errorf("资源 access token aud = %v，必须恰有一个资源 URI（V3：唯一 aud）", aud)
	} else if aud[0] != resource {
		t.Errorf("资源 access token aud[0] = %q，期望资源规范 URI %q（精确匹配，不是前缀）", aud[0], resource)
	}
	if got := claimString(t, parts.claims, "iss"); got != h.issuer {
		t.Errorf("资源 access token iss = %q，期望平台 issuer %q（与旧 OIDC 同一个 issuer）", got, h.issuer)
	}
	if got := claimString(t, parts.claims, "tenant_id"); got == "" {
		t.Errorf("资源 access token 缺少非空 tenant_id（租户成员绑定，V9）")
	}
	if got := claimString(t, parts.claims, "user_id"); got == "" {
		t.Errorf("资源 access token 缺少非空 user_id（租户成员 id，V1 claims / V9）")
	}
	if got := claimString(t, parts.claims, "scope"); got == "" {
		t.Errorf("资源 access token 缺少 scope（V9：MCP 资源须校验 scope）")
	}
	if got := claimString(t, parts.claims, "sub"); got == "" {
		t.Errorf("资源 access token 缺少 sub")
	}

	iat := claimNumber(t, parts.claims, "iat")
	exp := claimNumber(t, parts.claims, "exp")
	now := float64(time.Now().Unix())
	if exp <= now {
		t.Errorf("资源 access token 已过期：exp=%v now=%v", exp, now)
	}
	if ttl := exp - iat; ttl <= 0 || ttl > 900 {
		t.Errorf("资源 access token TTL = exp-iat = %v 秒，期望 0 < TTL ≤ 900（V1：access token TTL ≤ 900s）", ttl)
	}
}

// TestV4_TokenProfileBoundaryClaims 覆盖 V4/V9 claims 层隔离：
//   - 服务账号 token 自 T7 起统一 token_profile=resource_client_credentials（无 token_usage；
//     与 resource_delegated 同 issuer 时靠 profile 区分，资源可逐资源显式接受）；
//   - 新资源 token 必带 token_profile=resource_delegated + typ=at+jwt，旧 sdk/rp 默认 legacy 必须拒绝它。
//
// 需要：
//
//	MCP_VERIFY_LEGACY_SERVICE_ACCOUNT_TOKEN —— 旧 client_credentials 服务账号 access token
//	MCP_VERIFY_RESOURCE_ACCESS_TOKEN        —— 新资源 profile access token
//
// 任一缺失 → 对应 subtest skip；两侧都在时不会互相替代。
// 验签器拒绝行为本身由 D lane 的 sdk/rp 单测断言（见 matrix V4/V9）；本黑盒只验证令牌 claims 边界。
func TestV4_TokenProfileBoundaryClaims(t *testing.T) {
	h := newHarness(t)
	if envTrim(envLegacySAToken) == "" && envTrim(envResourceToken) == "" {
		t.Skipf("需要 %s（旧服务账号 token）或 %s（新资源 token）至少其一；两者都没有时整组 skip，不算通过证据", envLegacySAToken, envResourceToken)
	}

	t.Run("服务账号 token 为 resource_client_credentials（非 legacy）", func(t *testing.T) {
		token := mustEnv(t, envLegacySAToken, "需要 client_credentials 流程签发的服务账号 access token（T18 夹具）")
		parts := decodeJWT(t, token)
		if got := claimString(t, parts.claims, "token_profile"); got != "resource_client_credentials" {
			t.Errorf("服务账号 token token_profile = %q，期望 resource_client_credentials（T7 起统一新 profile）", got)
		}
		if _, has := parts.claims["token_usage"]; has {
			t.Errorf("服务账号 token 不得再写 token_usage（T7/T8 起判据退场；实际 %v）", parts.claims["token_usage"])
		}
		if got := claimString(t, parts.header, "typ"); got != "at+jwt" {
			t.Errorf("服务账号 token header typ = %q，期望 at+jwt", got)
		}
		if got := claimString(t, parts.claims, "iss"); got != h.issuer {
			t.Errorf("旧服务账号 token iss = %q，期望平台 issuer %q", got, h.issuer)
		}
	})

	t.Run("新资源 token 带 resource_delegated（旧 legacy 验证器应拒）", func(t *testing.T) {
		token := mustEnv(t, envResourceToken, "需要 T16 完整资源授权流产出的资源 profile access token")
		parts := decodeJWT(t, token)
		if got := claimString(t, parts.claims, "token_profile"); got != "resource_delegated" {
			t.Errorf("资源 token token_profile = %q，期望 resource_delegated", got)
		}
		if got := claimString(t, parts.header, "typ"); got != "at+jwt" {
			t.Errorf("资源 token header typ = %q，期望 at+jwt", got)
		}
		if got := claimString(t, parts.claims, "iss"); got != h.issuer {
			t.Errorf("资源 token iss = %q，期望平台 issuer %q（与旧服务账号同 issuer，所以只能靠 profile 区分）", got, h.issuer)
		}
	})
}

// encodeQuery 支持同名多值参数（resource=a&resource=b）；url.Values.Encode 会按键排序并保留多值。
func encodeQuery(q map[string][]string) string {
	return url.Values(q).Encode()
}
