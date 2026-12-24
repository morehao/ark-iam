package router

import (
	"github.com/gin-gonic/gin"
	authconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/controller/ctrinstall"
	"github.com/morehao/ark-iam/apps/auth/controller/ctroidc"
	authmiddleware "github.com/morehao/ark-iam/apps/auth/middleware"
	"github.com/morehao/ark-iam/contract"
	pkgmiddleware "github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// VerifierBuilder 由装配层注入的验签器构造器：吃 keySource + issuer，返回具体
// contract.Verifier（实现见 sdk/rp）。apps 只持有函数签名、不 import sdk，
// 具体 sdk/rp 实现由 pkg/appassembly（组合根）注入，从而消除 apps → sdk 依赖边。
type VerifierBuilder func(keySource contract.KeySource, issuer string) contract.Verifier

// Options 控制 auth 域挂载哪些部分。
type Options struct {
	// OnLogoutWorkerStarted hands worker shutdown to the process owner.
	OnLogoutWorkerStarted func(stop func())

	// CoreAuth 挂业务路由（me/logout/sessions/userinfo 等）+ /oidc 协议。默认 true。
	CoreAuth bool
	// Install 挂 /install 初始化引导。默认 true（空库自举必需）。
	Install bool
	// Connector 挂 connector 身份联合路由（企业级，可关）。默认 false（瘦版）。
	Connector bool
	// SelfService 挂多租户自助（joinTenant/me-tenants/registerPerson/createTenant，可关）。
	SelfService bool

	// DedicatedD / PinnedTenant 是本进程 D 专用实例标记的**有效值**（装配层已应用
	// IAM_DEDICATED_D / IAM_PINNED_TENANT env 覆盖）。仅非 D 专用实例（两者均为零值）
	// 才启用平台 issuer 快照 / RFC 8414 / 资源 profile 路由（T11 R10）；D 专用实例
	// 回退既有 OIDC discovery，不声明 CIMD，不挂资源同意入口。
	DedicatedD   bool
	PinnedTenant string
}

// Register 装配 auth 域全部路由，返回本进程 OP 的进程内 KeySource（contract.KeySource，
// 供 platform/tenant 域中间件验签注入）。
//
//	authRG          —— 业务路由组，通常为 /v1/auth（本函数在其下注册 /me、/logout 等）
//	protocolEngine  —— /oidc、/install 等协议端点直接挂在 engine 根
//	db              —— 数据访问器
//	buildVerifier   —— 由装配层注入的验签器构造器（用 sdk/rp 实现；apps 不 import sdk）
//
// 注意：调用前必须已通过 iam/auth/config.Set 注入配置；OP provider 由 NewOIDCCtr 自装配。
func Register(authRG *gin.RouterGroup, protocolEngine *gin.RouterGroup, db gormdao.DBGetter, opts Options, buildVerifier VerifierBuilder) contract.KeySource {
	if !opts.CoreAuth {
		registerRouter(authRG, protocolEngine, db, nil, opts)
		return nil
	}
	oidcCtr, stop := ctroidc.NewOIDCCtr(db)
	if opts.OnLogoutWorkerStarted != nil {
		opts.OnLogoutWorkerStarted(stop)
	}
	ks := oidcCtr.KeySource()
	// 业务路由组 /v1/auth/* 必须经过 OIDC 鉴权中间件（验签 + 身份注入 + iss/SSO 会话校验），
	// 否则 /me、/me/sessions 等取不到 Operator，会误报「用户不存在」。
	// 这里在注册业务路由前对该组挂中间件，使其在 gateway 聚合部署与 auth 独立部署下行为一致。
	var verifier contract.Verifier
	var verifierBuilder pkgmiddleware.VerifierBuilder
	if buildVerifier != nil && ks != nil {
		verifier = buildVerifier(ks, authIssuer())
		// 多 issuer：按请求 issuer 动态构造验签器（用该 issuer 的公钥验证其 token）。
		// buildVerifier 是 2 参（ks,issuer）；适配为中间件的 3 参 VerifierBuilder（忽略 audiences，
		// /v1/auth/* 有意不收紧 aud）。
		verifierBuilder = func(k contract.KeySource, issuer string, _ []string) contract.Verifier {
			return buildVerifier(k, issuer)
		}
	}
	authOpts := append([]pkgmiddleware.AuthOption{
		pkgmiddleware.WithOIDCKeySource(ks),
		pkgmiddleware.WithVerifier(verifier),
	}, authmiddleware.OIDCBusinessAuthOptions()...)
	if verifierBuilder != nil {
		authOpts = append(authOpts, pkgmiddleware.WithVerifierBuilder(verifierBuilder))
	}
	authRG.Use(pkgmiddleware.OIDCAuth(authOpts...))
	registerRouter(authRG, protocolEngine, db, oidcCtr, opts)
	return ks
}

func registerRouter(authRG *gin.RouterGroup, protocolEngine *gin.RouterGroup, db gormdao.DBGetter, oidcCtr *ctroidc.OIDCCtr, opts Options) {
	if opts.CoreAuth {
		authRouter(authRG, db)
		personRouter(authRG, db)
		// 个人中心「我的授权」：登录身份只可见/撤销本人 grant（对象级过滤在 service 层）。
		InitOAuthGrant(authRG, db)
		userSessionRouter(authRG, db)
		// 外部主体换取入口（服务端 m2m）：需进程内 OP provider 供 op 签发 token。
		externalExchangeRouter(authRG, db, oidcCtr.Provider())
		// 邮箱验证回调确认必须无鉴权（点邮件链接到达，无 access token），挂协议根。
		emailVerificationConfirmRouter(protocolEngine, db)
		if opts.Connector {
			connectorRouter(authRG, db)
		}
		// T13 资源 profile 接线（仅非 D 专用实例）：在装配根构造 oauthas.Adapter，
		// 把 adapter handlers 包装成 ProfileRoutes 交给单 issuer 门面；同意入口挂协议根组。
		// D 专用实例返回 (nil, 零值 routes)，不构造 adapter、不挂 consent（R10）。
		adapter, routes := buildResourceProfileWiring(oidcCtr, db, opts)
		InitOIDCWithOptions(protocolEngine, oidcCtr, IssuerOptions{
			ProfileRoutes: routes,
			DedicatedD:    opts.DedicatedD,
			PinnedTenant:  opts.PinnedTenant,
		})
		if adapter != nil {
			// 同意入口是独立路由（/oauth/resource/consent，严格 CORS），必须挂 engine 根组/
			// 协议挂载组：protocolEngine 在内嵌形态下带 /iam 前缀，与 adapter 由 issuer 派生的
			// ConsentURL 一致。
			InitOAuthConsent(protocolEngine, adapter)
		}
	}
	if opts.Install {
		installRouter(protocolEngine, ctrinstall.NewInstallCtr(db))
	}
}

// authIssuer 返回本 OP 的 issuer（供构造 access token 校验器收紧 iss；未配置时为空）。
func authIssuer() string {
	if authconfig.Conf != nil {
		return authconfig.Conf.OIDC.Issuer
	}
	return ""
}
