package router

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/apps/auth/core/oauthissuer"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// ProfileRouteHandler 是资源 profile 在单 issuer 门面上的请求接入点（T13 接线用）。
//
// 调用约定（先路由、再验证，不得 fallback 到旧引擎）：
//   - 返回 true：请求已由资源 profile 处理并写出响应（含错误/拒绝响应）；
//   - 返回 false：本次请求不是资源 profile 请求，继续交给既有 OIDC handler。
//
// 资源 profile 开关由实现方在 handler 入口判断：开关关闭时，带 resource 的请求必须返回
// true 并写出拒绝响应（例如 invalid_request/invalid_target），不能返回 false 回落旧 OIDC。
// 单 issuer 门面只会在「平台 issuer 请求」上调用本 hook；自定义域 Host 永不进入资源 profile。
type ProfileRouteHandler func(ctx *gin.Context) bool

// ProfileRoutes 是 T13 把资源 profile handler 挂到既有 OIDC 端点的接入点。
// 字段为 nil 时该端点完全走既有 OIDC handler（当前行为）。
type ProfileRoutes struct {
	// Authorize 接管 /oidc/authorize：单一 resource 且无 openid 的资源 profile 请求。
	Authorize ProfileRouteHandler
	// Token 接管 /oidc/oauth/token：resource profile 的 code/refresh 换取（client_credentials
	// 仍固定走既有服务账号处理器，不经过本 hook）。
	Token ProfileRouteHandler
	// Revoke 接管 /oidc/revoke：资源 profile 令牌撤销。
	Revoke ProfileRouteHandler
	// Introspect 接管 /oidc/oauth/introspect：资源 profile 令牌内省。
	Introspect ProfileRouteHandler
}

// IssuerOptions 是单 issuer 门面的可选接入项。零值 = 既有 OIDC /oidc 端点行为不变。
type IssuerOptions struct {
	ProfileRoutes ProfileRoutes
	// DedicatedD / PinnedTenant 是本进程 D 专用实例标记的有效值（装配层已应用 env 覆盖）。
	// 仅「非 D 专用实例」（两者均为零值）才构建/使用平台快照、RFC 8414 与资源 profile 路由；
	// D 专用实例回退既有 provider discovery（不声明 CIMD），不注册 RFC 8414、不调用 ProfileRoutes。
	// 见 T11 R10：D 专用实例静态 issuer 就是 D issuer，不能因 issuer 字符串相等而误判为平台。
	DedicatedD   bool
	PinnedTenant string
}

// platformFacadeEligible 报告本进程是否公共 gateway / 平台 issuer 实例（非 D 专用实例）。
// 判定必须使用含 env 覆盖（IAM_DEDICATED_D / IAM_PINNED_TENANT）的有效值；只看
// appconfig.Conf.OIDC.DedicatedD 会漏掉 env 覆盖。
func platformFacadeEligible(dedicatedD bool, pinnedTenant string) bool {
	return !dedicatedD && strings.TrimSpace(pinnedTenant) == ""
}

// newPlatformMetadataSnapshot 从既有 provider 的发现描述冻结平台 issuer 统一元数据快照。
// provider 未装配（测试中的空 controller）时返回 (nil, nil)，由调用方回退旧 handler。
func newPlatformMetadataSnapshot(provider *svcoidc.OIDCProvider) (*oauthissuer.Snapshot, error) {
	if provider == nil || provider.Provider == nil || provider.Storage == nil {
		return nil, nil
	}
	ctx := op.ContextWithIssuer(context.Background(), provider.Issuer())
	base := op.CreateDiscoveryConfig(ctx, provider.Provider, provider.Storage)
	return oauthissuer.NewSnapshot(provider.Issuer(), *base)
}

// platformRequestIssuer 返回一次请求经 provider IssuerFromRequest 解析出的 issuer：
// 请求上下文 oidcctx（hostresolve 写入的 Host issuer）优先，未命中回落静态平台 issuer。
func platformRequestIssuer(provider *svcoidc.OIDCProvider, r *http.Request) string {
	if provider == nil {
		return ""
	}
	if provider.Provider != nil {
		return provider.Provider.IssuerFromRequest(r)
	}
	return provider.Issuer()
}

// isPlatformIssuerRequest 判断本次请求是否属于平台 issuer（而自定义域 Host 的 issuer 不同）。
func isPlatformIssuerRequest(provider *svcoidc.OIDCProvider, platformIssuer string, r *http.Request) bool {
	if platformIssuer == "" {
		return false
	}
	return strings.TrimRight(platformRequestIssuer(provider, r), "/") == strings.TrimRight(platformIssuer, "/")
}

// platformDiscoveryHandler 在平台 issuer 上返回统一元数据快照（与 RFC 8414 逐字节一致），
// 自定义域 issuer（或快照不可用时）回落既有 provider discovery handler。
func platformDiscoveryHandler(provider *svcoidc.OIDCProvider, snapshot *oauthissuer.Snapshot, fallback gin.HandlerFunc) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if snapshot == nil || !isPlatformIssuerRequest(provider, snapshot.Issuer(), ctx.Request) {
			fallback(ctx)
			return
		}
		writeMetadataSnapshot(ctx, snapshot)
	}
}

// platformRFC8414Handler 仅在平台 issuer 上返回统一元数据快照；自定义域 request issuer 一律 404。
func platformRFC8414Handler(provider *svcoidc.OIDCProvider, snapshot *oauthissuer.Snapshot) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if snapshot == nil || !isPlatformIssuerRequest(provider, snapshot.Issuer(), ctx.Request) {
			ctx.Status(http.StatusNotFound)
			return
		}
		writeMetadataSnapshot(ctx, snapshot)
	}
}

func writeMetadataSnapshot(ctx *gin.Context, snapshot *oauthissuer.Snapshot) {
	ctx.Data(http.StatusOK, "application/json; charset=utf-8", snapshot.JSON())
}

// dispatchProfileOrOIDC 包装旧 OIDC handler：平台 issuer 请求先交给 T13 资源 profile 接入点，
// 其返回 true 表示已处理（含拒绝响应），否则回落旧 OIDC handler。
// 自定义域 Host 永不进入资源 profile（V12）。
func dispatchProfileOrOIDC(provider *svcoidc.OIDCProvider, platformIssuer string, route ProfileRouteHandler, fallback gin.HandlerFunc) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if route != nil && isPlatformIssuerRequest(provider, platformIssuer, ctx.Request) && route(ctx) {
			return
		}
		fallback(ctx)
	}
}

// profileRouteMiddleware 把 ProfileRouteHandler 作为 gin 中间件放在路由链前部：
// 平台 issuer 请求命中且 handler 返回 true 时 Abort 掉后续旧 OIDC 中间件/handler（先路由、再验证）；
// 否则 ctx.Next() 原样走旧 OIDC 中间件链（如 prompt=none 静默校验）。
func profileRouteMiddleware(provider *svcoidc.OIDCProvider, platformIssuer string, route ProfileRouteHandler) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if route != nil && isPlatformIssuerRequest(provider, platformIssuer, ctx.Request) && route(ctx) {
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}

// registerAbsoluteGET 把 GET 路由注册到与 issuer.path 对齐的绝对路径（而不是简单挂在
// 路由组挂载前缀下）。RFC 8414 §3 的 well-known 位于域名根：/.well-known/oauth-authorization-server
// + issuer.path；内嵌挂载（engine.Group("/iam")，issuer=.../iam/oidc）时目标路径仍是
// /.well-known/oauth-authorization-server/iam/oidc。Gin 的组路由用 path.Join 归一化 ".."，
// 故这里生成相对于 basePath、回到根的注册路径。
func registerAbsoluteGET(group *gin.RouterGroup, absolutePath string, handler gin.HandlerFunc) {
	group.GET(relativeGroupPath(group.BasePath(), absolutePath), handler)
}

// relativeGroupPath 计算从 gin 路由组 basePath 到 absolutePath 的相对注册路径。
// 例：base "/" -> absolutePath；base "/iam" -> "../" + absolutePath[1:]。
func relativeGroupPath(basePath, absolutePath string) string {
	base := strings.Trim(basePath, "/")
	if base == "" {
		return absolutePath
	}
	ascents := strings.Count(base, "/") + 1
	return strings.Repeat("../", ascents) + strings.TrimPrefix(absolutePath, "/")
}
