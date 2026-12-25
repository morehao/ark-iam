// Package app 是 gateway 进程的装配入口（模板风格 Routers），由 cmd 调用、不产库。
//
// gateway 是纯聚合入口（不产库、绝不被 import），全量装配 auth/platformadmin/tenantadmin +
// 只读目录域。单独成包与其它 app 一致，避免与 cmd 混放。
package app

import (
	"context"
	"crypto/rsa"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	gwconfig "github.com/morehao/ark-iam/apps/gateway/config"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/appassembly"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp/tenantdirectory"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp/tenantmcpadmin"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp/tenantoauthgov"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/hostroutecache"
	"github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/ark-iam/pkg/seed"
	"github.com/morehao/ark-iam/sdk/rp"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
)

// AppName 是 gateway 进程名（日志/健康检查/文档前缀）。
const AppName = "gateway"

// Routers 装配 gateway 全部路由（模板风格装配入口，cmd 只负责起进程）。
//
// 全量装配（Domains=nil → 全量域），行为与重构前等价：同一套路由布局、同一套鉴权中间件
// （OIDCAuth + RequireAppAccess）、同一套 back-channel logout；并额外挂只读目录 API。
// 同进程含 auth 域，产出进程内 KeySource（issuer 空），本地验签零网络。
func Routers(engine *gin.Engine) (io.Closer, error) {
	engine.Use(gin.Recovery())
	engine.Use(middleware.WithRequestFields())

	guardPrefixes := middleware.BootstrapGuardAllowPrefixes
	if gwconfig.Conf.Server.Env == "dev" {
		// dev 的 swagger/redoc 由 gindocs 挂在 /<appName>/...，放行以免"想查文档却被告知先初始化"。
		guardPrefixes = append(append([]string{}, guardPrefixes...), "/auth", "/platformadmin", "/tenantadmin")
	}
	engine.Use(middleware.BootstrapGuard(func(ctx context.Context) (bool, error) {
		return seed.IsInitialized(ctx, dbclient.IamDB(ctx))
	}, guardPrefixes...))

	cfg := appassembly.FromPkgConfig(gwconfig.Conf, nil /* 全量 */, "", "")
	cfg.VerifierBuilder = verifierBuilder
	cfg.ResourceVerifierBuilder = resourceVerifierBuilder
	cfg.KeysFromURL = keysFromURL
	cfg.KeysFromSet = keysFromSet

	application, err := appassembly.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("[%s] appassembly.New fail: %w", AppName, err)
	}
	if gwconfig.Conf.DB.AutoMigrate {
		if err := application.RunMigrations(context.Background()); err != nil {
			_ = application.Close()
			return nil, fmt.Errorf("[%s] RunMigrations fail: %w", AppName, err)
		}
	}
	// 多 issuer（v3）：Host 解析**常开**（无部署开关）。每个请求先解析一次 Host 并写 pkg/oidcctx，
	// 供 /config.json、鉴权、/oidc/* 协议栈按请求 issuer 生效；公共 gateway 显式拒绝 D Host，
	// D 域只能进对应 tenant-pin 专用实例（拓扑见 pkg/appassembly/hostresolve.go）。
	// 必须在业务路由 Mount 之前注册。
	application.MountHostResolver(engine)
	// 路由缓存（v3 §5.2）：进程内决策缓存 + 主库权威 epoch 比对；写动作提交后经 hostroutecache
	// 钩子失效。生产可换 Redis 实现（同一 RouteCache 接口）。
	{
		rc := appassembly.NewMemoryRouteCache()
		application.SetRouteCache(rc)
		hostroutecache.SetInvalidator(rc.Delete)
	}
	// 观测（v3 §8.1）：定期把 Host 解析计数器以结构化日志导出（复用 glog，不新造指标栈）。
	// 采集端按字段聚合成时序；告警规则见 docs/design（host_resolve 404 突增 / 旧 issuer 410 / 缓存命中率）。
	stopMetrics := startHostResolveMetricsLogger(application)
	if err := application.Mount(engine.Group("")); err != nil {
		stopMetrics()
		_ = application.Close()
		return nil, fmt.Errorf("[%s] Mount fail: %w", AppName, err)
	}
	if err := application.MountConfig(engine, ""); err != nil {
		stopMetrics()
		_ = application.Close()
		return nil, fmt.Errorf("[%s] MountConfig fail: %w", AppName, err)
	}
	// 只读目录 API（原 rpapi）已并入 appassembly 的 DomainDirectory；全量挂载已含该域。
	// 此处显式挂目录路由，复用 Mount 解析出的进程内 KeySource。
	if err := application.MountDirectory(engine); err != nil {
		stopMetrics()
		_ = application.Close()
		return nil, fmt.Errorf("[%s] MountDirectory fail: %w", AppName, err)
	}
	// /mcp/v1 薄 MCP server（E1 tenant-directory + E2 tenant-oauth-governance / tenant-mcp-resource-admin）：
	// 独立路由组，不挂 /v1 业务组、不挂 OIDCAuth / RequireAppAccess、不进 OIDC/OAuth discovery；
	// 只经 sdk/rp.ResourceVerifier 验签（per-tool required scope 来自各 Tool.Scopes）。
	if err := application.MountMCP(engine, mcpResources(application.DBGetter())...); err != nil {
		stopMetrics()
		_ = application.Close()
		return nil, fmt.Errorf("[%s] MountMCP fail: %w", AppName, err)
	}
	return &metricsCloser{stop: stopMetrics, inner: application}, nil
}

// mcpResources 返回 /mcp/v1 挂载的全部 MCP resource（设计「MCP 对外清单（最终）」3 个 resource /
// 15 个工具）：E1 tenant-directory + E2 tenant-oauth-governance、tenant-mcp-resource-admin。
// db 传 gateway 的 application.DBGetter()（E2 工具直调既有 svctenant service 时需要）。
func mcpResources(db gormdao.DBGetter) []mcp.Resource {
	// 内置 /mcp/v1 三个资源显式接受两种资源 profile：
	//   - resource_delegated：用户经同意流程委托；
	//   - resource_client_credentials：管理员已授资源 scope 的服务账号。
	// 逐资源 opt-in（不是全局默认放开）；服务层的管理员能力等 L2 判断原样生效。
	accepted := func() []contract.TokenProfile {
		return []contract.TokenProfile{
			contract.TokenProfileResourceDelegated,
			contract.TokenProfileResourceClientCredentials,
		}
	}
	return []mcp.Resource{
		{Name: tenantdirectory.ResourceName, Tools: tenantdirectory.Tools(), AcceptedTokenProfiles: accepted()},
		{Name: tenantoauthgov.ResourceName, Tools: tenantoauthgov.Tools(db), AcceptedTokenProfiles: accepted()},
		{Name: tenantmcpadmin.ResourceName, Tools: tenantmcpadmin.Tools(db), AcceptedTokenProfiles: accepted()},
	}
}

// startHostResolveMetricsLogger 启动一个后台goroutine，每 60s 打印一次 Host 解析计数器快照。
// 返回停止函数（幂等）。
func startHostResolveMetricsLogger(app *appassembly.App) func() {
	stop := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s := app.Metrics().Snapshot()
				glog.Infof(context.Background(),
					"[host_resolve] binding_hit=%d domain_hit=%d alias302=%d not_found=%d unavailable=%d cache_hit=%d old_issuer_ro=%d protocol_gone=%d expired_old_issuer=%d",
					s.BindingHit, s.DomainHit, s.Alias302, s.NotFound, s.Unavail, s.CacheHit, s.OldIssuerRO, s.ProtocolGone, s.ExpiredOldIssuer)
			}
		}
	}()
	return func() { once.Do(func() { close(stop) }) }
}

// metricsCloser 停止指标日志 goroutine 并关闭底层 App。
type metricsCloser struct {
	stop  func()
	inner io.Closer
}

func (c *metricsCloser) Close() error {
	c.stop()
	return c.inner.Close()
}

// verifierBuilder 用 sdk/rp 构造 contract.Verifier（装配层注入，pkg 不 import sdk）。
//
// 有 audiences 的调用（console 组按 app 收紧 aud、directory 域用 conf.OIDC.Audiences）
// 显式接受「legacy + resource_client_credentials」：服务账号 client_credentials token
// 换为 token_profile=resource_client_credentials 后，OIDCAuth 中间件仍需能验签（M11）。
// 通用 Verifier 默认只 legacy、不自动接受新 profile，故必须显式写出完整集合。
//
// 无 audiences 的调用（auth 自身 /v1/auth/* 业务组：appassembly.authVerifierBuilder
// 以 audiences=nil 调本函数）不能带上资源 profile——sdk/rp 的 expectedTokenProfiles
// 要求资源 profile 必须配 WithAudiences（否则每次 Verify 都 ErrVerifierConfig → 全 401）；
// 该组机器 token 由 machine token boundary 拦。门控与 apps/auth 的 verifierBuilder 一致。
func verifierBuilder(ks contract.KeySource, issuer string, audiences []string) contract.Verifier {
	var opts []rp.VerifierOption
	if issuer != "" {
		opts = append(opts, rp.WithIssuer(issuer))
	}
	if len(audiences) > 0 {
		opts = append(opts, rp.WithAudiences(audiences...))
		opts = append(opts, rp.WithTokenProfiles(
			contract.TokenProfileLegacy, contract.TokenProfileResourceClientCredentials))
	}
	return rp.NewVerifier(ks, opts...)
}

// resourceVerifierBuilder 用 sdk/rp 构造 MCP resource 专用验签器（装配层注入，pkg 不 import sdk）。
//
// 默认只接受 token_profile=resource_delegated 的令牌（唯一 aud == resource、typ=at+jwt、必填 claim）；
// acceptedProfiles 由 Resource.AcceptedTokenProfiles 逐资源显式声明，传 rp.WithAcceptedTokenProfiles
// （空则不传该 option，保持默认 delegated）。requiredScopes 经 WithResourceRequiredScopes 绑进
// verifier：缺任一 → contract.ErrMissingScope（MCP runtime 映射为 403 insufficient_scope，不是 401）。
func resourceVerifierBuilder(ks contract.KeySource, issuer, resource string, requiredScopes []string, acceptedProfiles []contract.TokenProfile) (contract.Verifier, error) {
	opts := make([]rp.ResourceVerifierOption, 0, 2)
	if len(requiredScopes) > 0 {
		opts = append(opts, rp.WithResourceRequiredScopes(requiredScopes...))
	}
	if len(acceptedProfiles) > 0 {
		opts = append(opts, rp.WithAcceptedTokenProfiles(acceptedProfiles...))
	}
	return rp.NewResourceVerifier(ks, issuer, resource, opts...)
}

// keysFromURL 用 sdk/rp 从远程 JWKS URL 构造 KeySource。
func keysFromURL(ctx context.Context, url string) (contract.KeySource, error) {
	return rp.NewKeys(ctx, url)
}

// keysFromSet 用 sdk/rp 从本地公钥快照构造 KeySource。
func keysFromSet(keys map[string]*rsa.PublicKey) contract.KeySource {
	return rp.NewKeysFromSet(keys)
}
