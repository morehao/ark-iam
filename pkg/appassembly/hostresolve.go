package appassembly

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/pkg/core/tenantdomain"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/golib/glog"
	"gorm.io/gorm"
)

// resolveResult 是一次 Host 解析的产物，放入请求上下文供 Gin/controller/OP 共享（DG-MW-1：一请求一解析）。
type resolveResult struct {
	Host      string
	TenantID  string
	Issuer    string
	Audience  string
	ClientID  string
	BindingID string
	Kind      model.ConsoleBindingKind
	// RedirectTo 非空表示 alias：应 302 到该 URL（path+query 已在中间件拼好）。
	RedirectTo string
	// ReadOnlyOldIssuer 表示该 Host 是「被切换退下的旧 issuer」的只读验签态（v3 §5.9 S11）：
	// 只放行 discovery/JWKS 的 GET/HEAD（返回 Issuer=精确旧 issuer）；协议端点→410。
	ReadOnlyOldIssuer bool
	// OldIssuerWindowExpired 表示旧 issuer 只读窗口已过（now>=Tend）：连 discovery/JWKS 也 410。
	OldIssuerWindowExpired bool
}

const (
	resolveKey = "appassembly_resolve"
	// defaultHostCacheTTL host 路由缓存 TTL（P0 占位：暂不启用缓存，直查 DB；见 §6.1）。
	defaultHostCacheTTL = 60
)

// normalizeHost 归一化 Host：委托 tenantdomain.NormalizeHost 单入口（G3）。
func normalizeHost(h string) string {
	return tenantdomain.NormalizeHost(h)
}

// hostWithPort 归一化「保留端口」的 Host（去空白、去尾点、小写；**不去端口**）。
//
// 为什么需要它：dev 部署的 console binding 同一 hostname 上按端口区分多个控制台
// （localhost:8100 = 平台 issuer、localhost:4001 = 平台控制台、localhost:4002 = 租户控制台，
// seed 写的就是 url(oidc.issuer).Host / redirect_uri 的 Host，都带端口）；
// 而 NormalizeHost 会把端口全去掉 → 三条绑定全塌成 "localhost" → 查不到（或只能命中一条）。
// 所以 resolveHost 的 binding 匹配先按本函数结果精确匹配，未命中再回退到 normalizeHost 的去端口值
// （生产域名无端口，两者一致；旧写法/手改的去端口行也能命中）。
func hostWithPort(h string) string {
	h = strings.TrimSpace(h)
	h = strings.TrimSuffix(h, ".")
	return strings.ToLower(h)
}

// resolveHost 两段式解析 Host（DG-ALIAS-1 / §6）：
//  1. 查 iam_console_binding（CrossTenant）命中 kind=platform/tenant/central 且 enable；
//  2. 未命中查 iam_domain：active alias → 302 target；active primary 无 binding → 拒绝；其他 → 404。
//
// G2 修复：alias 分支仅对「浏览器入口的 GET/HEAD」返 302，且严格校验 target
// （同租户 + 未软删 + status==active + 是 primary + 有可用 binding）；协议路径不跨 Host 跳转；
// 纯 email/discovery 永不进 alias 分支；target 查询存储错误返 503（不归 404）。
//
// 返回 (result, handled)：handled=true 表示中间件已写响应（302/404/503/405），调用方应 return。
func (a *App) resolveHost(ctx context.Context, host, rawPathAndQuery string) (*resolveResult, bool, int) {
	db := a.dbGetter(ctx)
	if db == nil {
		return nil, false, http.StatusInternalServerError
	}
	hostNorm := normalizeHost(host)
	host = hostWithPort(host)
	if host == "" {
		host = hostNorm
	}
	cfg := a.cfg

	// 路由缓存快路径（v3 §5.2 B7）：命中缓存后**直读主库权威 domain_epoch** 比对，
	// 相等才可用；取不到 epoch → 503（不用缓存旧 epoch、不反推）。缓存仅存决策、不存权威 epoch。
	if a.routeCache != nil {
		if cached, hit := a.routeCache.Get(host); hit {
			epoch, eerr := a.masterEpoch(ctx, cached.TenantID)
			if eerr != nil {
				glog.Errorf(ctx, "[appassembly.resolveHost] cache-hit epoch read fail, host:%s, err:%v", host, eerr)
				return nil, true, http.StatusServiceUnavailable
			}
			if epoch == cached.Epoch {
				a.Metrics().CacheHit.Add(1)
				if cached.RedirectTo != "" {
					return &resolveResult{Host: host, RedirectTo: cached.RedirectTo}, true, http.StatusFound
				}
				return &resolveResult{
					Host: host, TenantID: cached.TenantID, Issuer: cached.Issuer, Audience: cached.Audience,
					ClientID: cached.ClientID, BindingID: cached.BindingID, Kind: cached.Kind,
				}, false, 0
			}
			// 代次不符 = 旧决策，删掉走 DB 重新解析。
			a.routeCache.Delete(host)
		}
	}

	// 1) binding 命中（跨租户读）：先按「保留端口」的 Host 精确匹配（dev 多端口控制台），
	//    未命中再回退到去端口的归一化 host（生产域名无端口时两者一致；旧手改行也能命中）。
	bindings, err := dao.NewConsoleBindingDao(dao.WithDBGetter(a.dbGetter)).GetByHost(ctx, host)
	if err == nil && len(bindings) == 0 && hostNorm != host {
		bindings, err = dao.NewConsoleBindingDao(dao.WithDBGetter(a.dbGetter)).GetByHost(ctx, hostNorm)
	}
	if err != nil {
		glog.Errorf(ctx, "[appassembly.resolveHost] binding query fail, host:%s, err:%v", host, err)
		return nil, true, http.StatusInternalServerError
	}
	for i := range bindings {
		b := bindings[i]
		if b.Status != model.ConsoleBindingStatusEnable {
			continue // draft/disable 不对外
		}
		// 拓扑隔离（v3 §5.4 B7）：
		//  - 公共 gateway/中央（pin 空）：拒绝 D 类型 Host（kind=tenant）→ 404；
		//  - D 专用实例（pin 非空）：只接受本租户 D Host（kind=tenant 且 tenant==pin），
		//    拒绝 platform/central 与其它租户 → 404。
		if cfg.PinnedTenant == "" {
			if b.Kind == model.ConsoleBindingKindTenant {
				glog.Warnf(ctx, "[appassembly.resolveHost] public gateway rejects D host, host:%s", host)
				return nil, true, http.StatusNotFound
			}
		} else {
			if b.Kind != model.ConsoleBindingKindTenant || b.TenantID != cfg.PinnedTenant {
				glog.Warnf(ctx, "[appassembly.resolveHost] D instance rejects non-pinned host, host:%s, kind:%s, tenant:%s, pin:%s", host, b.Kind, b.TenantID, cfg.PinnedTenant)
				return nil, true, http.StatusNotFound
			}
			// kill-switch：只摘 D 流量（返 503），不跳 resolver、不回退公共 gateway。
			if cfg.HostBindingKillSwitch {
				glog.Warnf(ctx, "[appassembly.resolveHost] D kill-switch engaged, host:%s", host)
				return nil, true, http.StatusServiceUnavailable
			}
		}
		// 命中且拓扑允许：写缓存决策（带产出时主库 epoch），返回。
		if a.routeCache != nil {
			if epoch, e := a.masterEpoch(ctx, b.TenantID); e == nil {
				a.routeCache.Set(host, routeDecision{
					TenantID: b.TenantID, Issuer: b.Issuer, Audience: b.Audience,
					ClientID: b.ClientID, BindingID: b.ID, Kind: b.Kind, Epoch: epoch,
				})
			}
		}
		return &resolveResult{
			Host: host, TenantID: b.TenantID, Issuer: b.Issuer, Audience: b.Audience,
			ClientID: b.ClientID, BindingID: b.ID, Kind: b.Kind,
		}, false, 0
	}

	// 2) 未命中 binding：查 iam_domain（CrossTenant），两段式。
	dom, derr := dao.NewDomainDao(dao.WithDBGetter(a.dbGetter)).
		GetByDomainCrossTenant(ctx, host)
	if derr != nil {
		if errors.Is(derr, dao.ErrDomainHostAmbiguous) {
			// 数据不一致（同一 host 命中多行）→ fail-closed，绝不随便挑一行导向错误租户。
			glog.Errorf(ctx, "[appassembly.resolveHost] ambiguous domain rows, host:%s", host)
			return nil, true, http.StatusInternalServerError
		}
		glog.Errorf(ctx, "[appassembly.resolveHost] domain query fail, host:%s, err:%v", host, derr)
		return nil, true, http.StatusInternalServerError
	}
	if dom != nil {
		// 拓扑隔离：公共 gateway 不承载任何 D 域（domain 行均属 D 租户）→ 404；
		// D 专用实例只接受本租户域 → 其它租户 404。
		if cfg.PinnedTenant == "" {
			glog.Warnf(ctx, "[appassembly.resolveHost] public gateway rejects D domain host, host:%s", host)
			return nil, true, http.StatusNotFound
		}
		if dom.TenantID != cfg.PinnedTenant {
			glog.Warnf(ctx, "[appassembly.resolveHost] D instance rejects other-tenant domain, host:%s, tenant:%s, pin:%s", host, dom.TenantID, cfg.PinnedTenant)
			return nil, true, http.StatusNotFound
		}
		switch {
		case dom.DomainRole == model.DomainRoleAlias && dom.Status == model.DomainStatusActive:
			// active alias → 校验 target 后 302 到 target primary host（仅浏览器入口 GET/HEAD）。
			if !isBrowserEntryPath(extractPath(rawPathAndQuery)) {
				// 协议/API 路径不跨 Host 跳转（否则会搬运 authRequestID/cookie 到别域）。
				return nil, true, http.StatusNotFound
			}
			if cfg.HostBindingKillSwitch {
				// kill-switch：摘 D 流量（alias 也属 D 流量）。
				return nil, true, http.StatusServiceUnavailable
			}
			code, target := a.resolveAliasTarget(ctx, dom)
			if code != 0 {
				return nil, true, code
			}
			return &resolveResult{Host: host, RedirectTo: "https://" + target + rawPathAndQuery}, true, http.StatusFound
		case dom.DomainRole == model.DomainRolePrimary && dom.Status == model.DomainStatusActive:
			// active primary 但无 enable binding → 配置缺失，拒绝（不回退中央）。
			return nil, true, http.StatusNotFound
		default:
			// v3 §5.9 S11：旧 primary 被切换退下（disabled/retired）→ 旧 issuer 只读验签态。
			// 活跃窗口内只放行 discovery/JWKS（GET/HEAD 返回精确旧 issuer）；协议端点→410；
			// 窗口已过（now>=tend）→ 只读端点也 410（不能再拿到 discovery/JWKS）。从未退下→404。
			retired, handled, rcode := a.resolveRetiredOldIssuer(ctx, host)
			if handled {
				return nil, true, rcode // 从未退下(404) / 存储错误(500)
			}
			return retired, false, 0 // 命中退下记录：交中间件按 path/方法施加只读/410
		}
	}

	// 完全未知 Host → 404（不回退中央）。
	return nil, true, http.StatusNotFound
}

// resolveRetiredOldIssuer 判定 host 是否为「被切换退下的旧 issuer」的只读验签态（v3 §5.9 S11）。
//
// 返回 (res, handled)：handled=true 表示非旧 issuer（调用方应 404）；handled=false 且 res!=nil 表示
// 命中退下记录，返回只读结果（Issuer=精确旧 issuer；OldIssuerWindowExpired 标记窗口是否已过），
// 由中间件按 path/方法施加「discovery/JWKS 放行、协议端点 410、窗口过后全 410」。存储错误 fail-closed 500。
func (a *App) resolveRetiredOldIssuer(ctx context.Context, host string) (*resolveResult, bool, int) {
	daoR := dao.NewDomainIssuerRetirementDao(dao.WithDBGetter(a.dbGetter))
	ever, err := daoR.GetByHostEverRetired(ctx, host)
	if err != nil {
		glog.Errorf(ctx, "[appassembly.resolveRetiredOldIssuer] retirement query fail, host:%s, err:%v", host, err)
		// fail-closed：存储错误返 500，不当作未知 Host 404。
		return nil, true, http.StatusInternalServerError
	}
	if ever == nil {
		return nil, true, http.StatusNotFound // 从未退下 → 非旧 issuer，调用方 404
	}
	now := time.Now()
	active := !now.Before(ever.T0) && now.Before(ever.Tend)
	return &resolveResult{
		Host:                   host,
		Issuer:                 ever.OldIssuer,
		TenantID:               ever.TenantID,
		ReadOnlyOldIssuer:      true,
		OldIssuerWindowExpired: !active,
	}, false, 0
}

// isDiscoveryOrJWKSPath 判定是否 discovery/JWKS 只读端点（旧 issuer 窗口内可 GET/HEAD 放行）。
func isDiscoveryOrJWKSPath(p string) bool {
	switch {
	case strings.HasPrefix(p, "/.well-known/"):
		return true
	case p == "/oidc/keys" || strings.HasPrefix(p, "/oidc/keys/"):
		return true
	case p == "/oidc/.well-known" || strings.HasPrefix(p, "/oidc/.well-known/"):
		return true
	}
	return false
}

// resolveAliasTarget 校验 alias 的 target 并返回其归一化 host。
// G2：target 必须 同租户 + 未软删 + status==active + 是 primary + 有可用(enable) binding。
// 返回 code!=0 表示应直接以此状态码响应（404 目标不可用 / 503 存储错误）；code==0 时 target 有效。
func (a *App) resolveAliasTarget(ctx context.Context, alias *model.DomainEntity) (int, string) {
	if alias.TargetDomainID == "" {
		glog.Errorf(ctx, "[appassembly.resolveAliasTarget] alias missing target, host:%s", alias.Domain)
		return http.StatusNotFound, ""
	}
	target, e := dao.NewDomainDao(dao.WithDBGetter(a.dbGetter)).GetByID(
		dbclient.CrossTenantContext(ctx), alias.TargetDomainID)
	if e != nil {
		// 存储错误返 503，不归 404（DB 抖不能变「域不存在」）。
		glog.Errorf(ctx, "[appassembly.resolveAliasTarget] target query fail, alias:%s, target:%s, err:%v", alias.Domain, alias.TargetDomainID, e)
		return http.StatusServiceUnavailable, ""
	}
	// 目标不可用属业务边界（可预期），统一 404，不记 error 级日志。
	if !isUsableAliasTarget(alias, target) {
		glog.Warnf(ctx, "[appassembly.resolveAliasTarget] target not usable, alias:%s, target:%s", alias.Domain, alias.TargetDomainID)
		return http.StatusNotFound, ""
	}
	// target primary 必须仍有可用(enable) binding，否则跳过去也是 404。
	bindings, be := dao.NewConsoleBindingDao(dao.WithDBGetter(a.dbGetter)).GetByHost(ctx, target.Domain)
	if be != nil {
		glog.Errorf(ctx, "[appassembly.resolveAliasTarget] target binding query fail, target:%s, err:%v", target.Domain, be)
		return http.StatusServiceUnavailable, ""
	}
	if !hasEnabledBinding(bindings) {
		glog.Warnf(ctx, "[appassembly.resolveAliasTarget] target has no enabled binding, target:%s", target.Domain)
		return http.StatusNotFound, ""
	}
	return 0, target.Domain
}

// isUsableAliasTarget 判定 target 是否可作为 alias 跳转目标（G2）。
func isUsableAliasTarget(alias, target *model.DomainEntity) bool {
	if target == nil {
		return false
	}
	if target.TenantID != alias.TenantID {
		return false // 跨租户
	}
	if target.DomainRole != model.DomainRolePrimary {
		return false // 必须是 primary
	}
	if target.Status != model.DomainStatusActive {
		return false // 必须 active（含 disabled/retired 等一律拒）
	}
	// GetByID 已按 deleted_at IS NULL 过滤；双保险再判一次。
	if target.DeletedAt.Valid {
		return false
	}
	return true
}

// hasEnabledBinding 判定 binding 列表中是否有 enable 的记录。
func hasEnabledBinding(bindings model.ConsoleBindingEntityList) bool {
	for i := range bindings {
		if bindings[i].Status == model.ConsoleBindingStatusEnable {
			return true
		}
	}
	return false
}

// isBrowserEntryPath 判定是否浏览器入口路径（GET/HEAD 允许 alias 302）。
// 仅「非协议」路径允许 302；/oidc/* 等协议路径不跨 Host 跳转。
func isBrowserEntryPath(p string) bool {
	if p == "" {
		return true
	}
	for _, pre := range protocolPathPrefixes {
		if strings.HasPrefix(p, pre) {
			return false
		}
	}
	return true
}

// protocolPathPrefixes 是不允许 alias 302 的协议路径前缀（不跨 Host 搬运协议态）。
var protocolPathPrefixes = []string{
	"/oidc/",
	"/v1/auth/oidc",
	"/.well-known/",
	"/oauth/",
	"/oidc",
	// /mcp/ 是 MCP 协议面（/mcp/v1/*）的独立前缀：不可 alias 302（不跨 Host 搬运协议态）。
	// 注意 dHostAllowedPrefixes 里**没有** /mcp/，D Host 访问按 fail-closed 得 404。
	"/mcp/",
}

// extractPath 从 RequestURI 取 path（去掉 query）。
func extractPath(uri string) string {
	if i := strings.IndexByte(uri, '?'); i >= 0 {
		return uri[:i]
	}
	return uri
}

// HostResolveMiddleware 返回入口 Host 解析中间件：解析一次、写 pkg/oidcctx、按 Host 类型做白名单/alias 302/404。
//
// 仅当配置了 Raw 且开启绑定路由时由组合根挂载（见 MountHostResolver）。解析失败/未知一律 fail-closed。
// D Host（kind=tenant）访问 /v1/platform/*、/v1/rp/*、/install/*、平台 back-channel → 404。
func (a *App) HostResolveMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		host := c.Request.Host
		path := c.Request.URL.Path
		rawPQ := c.Request.URL.RequestURI()

		// 首启自举放行（v3 §5.4 B7 / run-and-deploy §5.1）：空库未初始化时尚无任何
		// binding/domain 行，任何 Host（含 127.0.0.1 安装入口）都会落到「未知 Host → 404」，
		// 从而无法完成安装。这里仅在「库确实未初始化（无平台租户行）」且路径为**精确安装入口**
		// （GET /install/status、POST /install/initialize）时放行，交由 BootstrapGuard/install 控制器处理；
		// 不因空库放行任意 Host、不放行其它路径、不放行 /install/* 通配（fail-closed）。
		if isBootstrapInstallPath(c.Request.Method, path) {
			initialized, ierr := a.dbHasPlatformTenant(c.Request.Context())
			if ierr == nil && !initialized {
				c.Next()
				return
			}
			// 已初始化或探测失败：继续走正常 Host 解析（fail-closed）。
		}

		res, handled, code := a.resolveHost(c.Request.Context(), host, rawPQ)
		if handled {
			if code == http.StatusFound && res != nil && res.RedirectTo != "" {
				// alias：仅 GET/HEAD 允许 302；其他方法 405。
				if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
					a.Metrics().Alias302.Add(1)
					c.Redirect(http.StatusFound, res.RedirectTo)
					c.Abort()
					return
				}
				a.Metrics().NotFound.Add(1)
				c.Status(http.StatusMethodNotAllowed)
				c.Abort()
				return
			}
			a.countStatus(code)
			c.Status(code)
			c.Abort()
			return
		}

		// v3 §5.9 S11：旧 issuer 只读验签态。窗口内仅 discovery/JWKS 的 GET/HEAD 放行（返回精确旧 issuer），
		// 协议端点(authorize/token/userinfo/logout 等)一律 410；窗口已过(now>=Tend)连只读端点也 410。
		if res.ReadOnlyOldIssuer {
			if res.OldIssuerWindowExpired {
				a.Metrics().ExpiredOldIssuer.Add(1)
				c.Status(http.StatusGone)
				c.Abort()
				return
			}
			isRO := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead
			if !isRO || !isDiscoveryOrJWKSPath(path) {
				a.Metrics().ProtocolGone.Add(1)
				c.Status(http.StatusGone)
				c.Abort()
				return
			}
			// discovery/JWKS 放行：写旧 issuer 到 oidcctx，供 OP discovery/keys 返回精确旧 issuer。
			ctx := oidcctx.WithIssuer(c.Request.Context(), res.Issuer)
			c.Request = c.Request.WithContext(ctx)
			c.Set(resolveKey, res)
			a.Metrics().OldIssuerRO.Add(1)
			c.Next()
			return
		}

		// 路径隔离（G2 / ProcessAll Host 白名单）：D 租户 Host 只放行显式允许清单，默认拒绝；
		// 平台/中央 Host 只拒绝平台专属(platform-only)路径。这样 /config.json、back-channel
		// 等在 D Host 上明确允许，而任何新增/未知路径对 D Host 默认 404（避免「新路径默认对 D 开放」）。
		if res.Kind == model.ConsoleBindingKindTenant {
			if !isDHostAllowedPath(path) {
				a.Metrics().NotFound.Add(1)
				c.Status(http.StatusNotFound)
				c.Abort()
				return
			}
		} else if isPlatformOnlyPath(path) && res.Kind != model.ConsoleBindingKindPlatform && res.Kind != model.ConsoleBindingKindCentral {
			a.Metrics().NotFound.Add(1)
			c.Status(http.StatusNotFound)
			c.Abort()
			return
		}

		// 写入 oidcctx（唯一真源）+ gin keys 供下游读取。
		ctx := oidcctx.WithIssuer(c.Request.Context(), res.Issuer)
		c.Request = c.Request.WithContext(ctx)
		c.Set(resolveKey, res)
		c.Next()
	}
}

// isPlatformOnlyPath 判定仅平台 Host 可访问的路径前缀。
func isPlatformOnlyPath(p string) bool {
	for _, pre := range []string{"/v1/platform/", "/v1/rp/", "/install/"} {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// dHostAllowedPrefixes 是 D 租户 Host「显式允许、默认拒绝」的路径前缀清单（G2 / 定拓扑）。
// 覆盖：登录业务(/v1/auth)、OIDC 协议栈与 back-channel(/oidc)、租户自服务控制台(/v1/tenant)。
// 任何不在清单内的路径（含 /v1/platform、/v1/rp、/install、平台 back-channel、未来新增未知路径）
// 对 D Host 一律 404。精确放行见 dHostAllowedExact。
var dHostAllowedPrefixes = []string{
	"/v1/auth/",
	"/oidc/",
	"/v1/tenant/",
}
var dHostAllowedExact = map[string]bool{
	"/config.json": true,
	"/healthz":     true,
	"/readyz":      true,
}

// isDHostAllowedPath 判定 D 租户 Host 是否允许访问该路径（显式允许清单 + 默认拒绝）。
func isDHostAllowedPath(p string) bool {
	if dHostAllowedExact[p] {
		return true
	}
	for _, pre := range dHostAllowedPrefixes {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// resolveFromContext 取出本次请求的解析结果。
func resolveFromContext(c *gin.Context) (*resolveResult, bool) {
	v, ok := c.Get(resolveKey)
	if !ok {
		return nil, false
	}
	r, ok := v.(*resolveResult)
	return r, ok
}

var _ = url.Parse
var _ = gorm.ErrRecordNotFound

// MountHostResolver 在根 engine 上挂载 Host 解析中间件（须先于业务路由 Mount）。
// 启用后：每请求解析一次 Host→binding/domain，写 pkg/oidcctx；D Host 拒绝平台路径；
// /config.json、平台/租户组鉴权中间件据其取 issuer/audience。未启用时行为与旧版一致（静态配置）。
func (a *App) MountHostResolver(engine *gin.Engine) {
	engine.Use(a.HostResolveMiddleware())
}

// isBootstrapInstallPath 判断请求是否为「首启安装精确入口」：
// GET /install/status 或 POST /install/initialize（与 BootstrapGuard 放行清单一致，逐条精确匹配，
// 不放行 /install/* 通配，避免未来新增 install 子路由被默认放行）。
func isBootstrapInstallPath(method, path string) bool {
	switch path {
	case "/install/status":
		return method == http.MethodGet
	case "/install/initialize":
		return method == http.MethodPost
	}
	return false
}

// dbHasPlatformTenant 报告平台租户行是否已存在（= 系统已初始化）。供首启放行判定；
// 跨租户读，查不到/出错返回 (false, err)，由调用方 fail-closed 处理。
func (a *App) dbHasPlatformTenant(ctx context.Context) (bool, error) {
	db := a.dbGetter(ctx)
	if db == nil {
		return false, errNoDB
	}
	var cnt int64
	err := db.WithContext(dbclient.CrossTenantContext(ctx)).
		Model(&model.TenantEntity{}).
		Where("code = ? AND deleted_at IS NULL", model.SeedPlatformTenantCode).
		Count(&cnt).Error
	if err != nil {
		return false, err
	}
	return cnt > 0, nil
}

// SetRouteCache 注入 Host 路由缓存（可选）。nil 表示不缓存、每请求直查 DB。
func (a *App) SetRouteCache(c RouteCache) { a.routeCache = c }

// masterEpoch 直读主库权威 iam_tenant.domain_epoch（跨租户；不读缓存、不反推）。
// 供路由缓存命中后的代次比对（v3 §5.2）。取不到返回错误（调用方据此 503）。
func (a *App) masterEpoch(ctx context.Context, tenantID string) (int64, error) {
	db := a.dbGetter(ctx)
	if db == nil {
		return 0, errNoDB
	}
	var epoch int64
	err := db.WithContext(dbclient.CrossTenantContext(ctx)).
		Model(&model.TenantEntity{}).
		Select("domain_epoch").
		Where("id = ? AND deleted_at IS NULL", tenantID).
		Scan(&epoch).Error
	if err != nil {
		return 0, err
	}
	return epoch, nil
}

var errNoDB = errors.New("appassembly: db getter returned nil")

// countStatus 按 resolveHost 返回的状态码累加对应可观测计数（v3 §8.1）。
func (a *App) countStatus(code int) {
	m := a.Metrics()
	switch code {
	case http.StatusServiceUnavailable:
		m.Unavail.Add(1)
	case http.StatusNotFound:
		m.NotFound.Add(1)
	case http.StatusFound:
		m.Alias302.Add(1)
	}
}
