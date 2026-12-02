package middleware

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	pkgmiddleware "github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/glog"
)

// OIDCBusinessAuthOptions 组装业务路由（/v1/auth/*）鉴权中间件选项：
// H3 iss 校验、skip 路径、SSO 会话活性校验（机器凭证直放行 / 无 Redis fail-open）。
func OIDCBusinessAuthOptions() []pkgmiddleware.AuthOption {
	opts := []pkgmiddleware.AuthOption{}
	if config.Conf != nil && config.Conf.OIDC.Issuer != "" {
		// H3：auth 作为 OP 自身，其 /v1/auth/* 接口接受任一合法 client 签发的 token，
		// 因此只校验 iss（必须是本 OP），aud 由各业务应用（RP）自行收紧。
		opts = append(opts, pkgmiddleware.WithOIDCIssuer(config.Conf.OIDC.Issuer))
	}
	// 多 issuer：按请求 issuer（Host binding 写入 oidcctx）覆盖静态 issuer；aud 不收紧（空）。
	// 配合 router 注入的 WithVerifierBuilder，D 域（issuer=D）的 /v1/auth/*（userinfo、me/tenants 等）
	// 才能用 D issuer 的公钥验 D token；缺此则回退静态平台 issuer 验签器 → bad issuer → 401。
	opts = append(opts, pkgmiddleware.WithRequestIssuerAudience(func(c *gin.Context) (string, []string, bool) {
		if iss, ok := oidcctx.IssuerFromContext(c.Request.Context()); ok && iss != "" {
			return iss, nil, true
		}
		return "", nil, false
	}))
	ssoStore := sso.NewSSOSessionStore()
	opts = append(opts,
		pkgmiddleware.WithAuthSkipPaths(
			// 注意：必须与 router/auth.go 中 connectorRouter 注册的路由完全一致（复数 connectors）。
			// 第三方 IdP 回调（GET，无 Authorization 头）若被鉴权中间件拦截将直接 401，
			// 导致连接器登录不可用（曾有单复数拼写不一致的回归）。
			// 自助注册的 /v1/auth/register 已下线（收口到 /oidc/registerPerson + /oidc/createTenant），
			// 其 skip path 一并移除，避免留下指向不存在端点的死配置。
			"/v1/auth/connectors/callback",
		),
		pkgmiddleware.WithOIDCSSOValidation(func(ctx context.Context, personID, sessionID string, isMachineToken bool) bool {
			// 机器凭证（client_credentials/API Key）不依赖浏览器 SSO 会话活性，直接放行
			if isMachineToken {
				return true
			}
			// 无 Redis 时无法校验会话，采取放行（fail-open），避免破坏无 Redis 的环境
			if dbclient.RedisCli == nil {
				return true
			}
			// D 租户（issuer 非配置的中央 issuer）fail-closed：无 sid 不回退 person（DG-SESSION-1）。
			reqIss, _ := oidcctx.IssuerFromContext(ctx)
			requireSID := false
			if reqIss != "" && (config.Conf == nil || reqIss != config.Conf.OIDC.Issuer) {
				requireSID = true
			}
			active, err := sso.ValidateTokenSession(ctx, ssoStore, personID, sessionID, requireSID, reqIss)
			if err != nil {
				glog.Warnf(ctx, "[middleware.OIDCBusinessAuthOptions] validate token session fail, personID:%s, err:%v", personID, err)
				return false
			}
			return active
		}),
	)
	return opts
}
