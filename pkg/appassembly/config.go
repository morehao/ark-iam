package appassembly

import (
	"os"
	"strings"

	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	pkconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/middleware"
	"github.com/morehao/ark-iam/pkg/oidckit"
)

// VerifierBuilder 是 access token 验签器构造器（真源 pkg/middleware.VerifierBuilder）。
//
// sdk/rp 的具体实现由调用方（apps/*/app.go 组合根）注入，pkg/appassembly 本身不 import
// sdk，从而维持「pkg 不依赖 sdk」的单向依赖（验签经 contract.Verifier 接口注入）。
type VerifierBuilder = middleware.VerifierBuilder

// ResourceVerifierBuilder 构造 MCP resource 的验签器（/mcp/v1 路由组专用的 contract.Verifier）。
//
// 与 VerifierBuilder 的语义刻意不同：MCP resource 入口默认只接受 token_profile=resource_delegated
// 的令牌（唯一 aud == resource），由组合根用 sdk/rp.NewResourceVerifier(ks, issuer, resource,
// rp.WithResourceRequiredScopes(requiredScopes...), rp.WithAcceptedTokenProfiles(acceptedProfiles...))
// 实现（缺 scope → contract.ErrMissingScope）；acceptedProfiles 为空时不传该 option，保持默认。
// pkg/appassembly 不 import sdk，故以函数类型注入。
//
// 入参 resource 是候选 audience URI（iam_api_resource.audience），requiredScopes 是本次
// tools/call 对应工具要求的 resource scope，acceptedProfiles 是 Resource.AcceptedTokenProfiles
// （逐资源显式声明的 token profile 集合；空 ⇒ 只 resource_delegated）。
// 类型别名指向 mcp.ResourceVerifierBuilder（单一真源）。
type ResourceVerifierBuilder = mcp.ResourceVerifierBuilder

// KeysFromURLFunc / KeysFromSetFunc 是远程 KeySource 构造器（真源 pkg/oidckit）。
// 由调用方注入 sdk/rp 的实现，避免 pkg/appassembly import sdk。
type KeysFromURLFunc = oidckit.KeysFromURLFunc

// KeysFromSetFunc 见 KeysFromURLFunc。
type KeysFromSetFunc = oidckit.KeysFromSetFunc

// Process 限定当前进程负责挂载的路由组。
type Process string

const (
	ProcessAll      Process = ""
	ProcessAuth     Process = "auth"
	ProcessPlatform Process = "platformadmin"
	ProcessTenant   Process = "tenantadmin"
)

// Config 是嵌入方提供的配置（比 pkgconfig.Config 精简，缺省安全）。
type Config struct {
	Process Process

	// Domains 选择挂载的业务域；空 = 全量（形态 1 / gateway 用）。
	Domains []Domain

	// Env 运行环境：dev / prod。
	Env string

	// PinnedTenant 是 D 专用实例绑定的租户 id（v3 §5.4 B7）。
	// 非空 = D 专用实例：只接受该租户的 primary/登录 alias/旧 issuer 只读 Host/受限探测，其余 404；
	// 空 = 公共 gateway/中央：只接受 platform/central Host，D 类型 Host 显式 404。
	// D 专用实例**缺 pin 拒绝启动**（由组合根在 New/校验处强制）。
	PinnedTenant string

	// HostBindingKillSwitch 是 D 流量 kill-switch（v3 §5.4 B7）：只对受影响的 D 专用实例摘 D 流量返 503，
	// 不关闭 resolver、不回退公共 gateway、不跳过 Host/pin/路径/issuer 检查。
	HostBindingKillSwitch bool

	// DedicatedD 标记本进程是「D 专用实例」（承载某个租户的自定义登录域）。为 true 时
	// PinnedTenant 必填——**缺 pin 拒绝启动**（v3 §5.4 B7）。
	DedicatedD bool

	// DB 数据库连接（必填）。
	DB DBConfig

	// Redis 缓存连接（可空）。
	Redis *RedisConfig

	// SameDatabase 表示 IAM 表与三方业务表同库（内嵌形态）。为 true 时 RunMigrations 会先做
	// 撞名检测（防止 IAM 表与三方同名业务表冲突）。独立部署（全新库）可保持 false。
	SameDatabase bool

	// AllowExistingTables 是撞名检测的白名单（可选）：列出的表名即使已存在且结构不符 IAM
	// 特征，也允许 RunMigrations 继续（默认零值即严格 fail-fast）。
	AllowExistingTables []string

	// Raw 是完整 pkgconfig.Config（可选）。auth 域的 OP（签名密钥/issuer/cookie/控制台
	// 地址等）依赖完整配置，无法用上面的精简字段表达；提供 Raw 时 auth 域使用它，
	// 未提供时 New 会基于精简字段合成一份最小 Config（仅含 dev 可用的安全缺省）。
	Raw *pkconfig.Config

	// —— 独立部署（非 auth 进程）远程验签 ——

	// JWKSURL 是远程 auth 的 JWKS 地址；空则由 Issuer 推导（标准 discovery）。
	// 独立部署的 platform/tenant 进程应配置它（或 Issuer）以远程拉 JWKS 验签。
	JWKSURL string
	// Issuer 是远程 OP issuer；JWKSURL 为空时据此推导 JWKS 端点。
	Issuer string
	// KeySource 可直接注入 KeySource（同进程 gateway 用，或测试）；非空时优先于远程解析。
	KeySource KeySource

	// —— 验签实现注入（由组合根注入 sdk/rp 的构造器；pkg/appassembly 不 import sdk）——

	// VerifierBuilder 构造 access token 验签器（contract.Verifier）。nil 时依赖验签的路由
	// 将 fail-closed（中间件对任何 token 返回 401），绝不裸放行。
	VerifierBuilder VerifierBuilder
	// ResourceVerifierBuilder 构造 MCP resource 验签器（/mcp/v1 路由组用）。nil 时 MountMCP
	// fail-closed（返回错误、不挂裸路由）。与上面的 VerifierBuilder 语义独立，不要混用。
	ResourceVerifierBuilder ResourceVerifierBuilder
	// KeysFromURL 由远程 JWKS URL 构造 KeySource（独立部署的 platform/tenant 进程远程验签用）。
	KeysFromURL KeysFromURLFunc
	// KeysFromSet 由本地公钥快照构造 KeySource（同进程/本地密钥场景）。
	KeysFromSet KeysFromSetFunc
}

// DBConfig 是 IAM 的数据源配置。
type DBConfig struct {
	// DSN 数据库连接串，例如：
	//   postgres://user:pass@host:5432/iam?sslmode=disable&TimeZone=Asia/Shanghai
	//   sqlite://:memory:（测试）
	DSN string

	// Service 连接的服务名（用于日志/追踪标识），缺省 "iam"。
	Service string
}

// RedisConfig 是 IAM 的 Redis 连接配置。
type RedisConfig struct {
	Service  string
	Addr     string
	Password string
	// DB 逻辑库序号；0 为默认。
	DB int
}

// FromPkgConfig 从完整 pkgconfig.Config 派生门面 Config（进程入口便捷构造用）：
//   - Raw 直接引用 conf（auth 域深度依赖完整配置）；
//   - DB.DSN 取 conf.DBConfigs 中 service=="iam"/空 的第一条（否则取第一条）；
//   - Redis 取 conf.RedisConfig（addr 空则不启用）；
//   - Env 取 conf.Server.Env。
//
// domains 为选定的域集合（空=全量）；jwksURL/issuer 用于独立部署的远程验签（同进程可都空）。
//
// 参数 conf 用 any 接收以保持调用方签名稳定（照常传 config.Conf / *pkgconfig.Config 即可）；
// 这里断言回 *pkgconfig.Config，nil/其它类型按 nil 处理。
func FromPkgConfig(confAny any, domains []Domain, jwksURL, issuer string) Config {
	conf, _ := confAny.(*pkconfig.Config)
	cfg := Config{
		Raw:     conf,
		Domains: domains,
		JWKSURL: jwksURL,
		Issuer:  issuer,
	}
	if conf == nil {
		return cfg
	}
	cfg.Env = conf.Server.Env
	cfg.HostBindingKillSwitch = conf.OIDC.HostBindingKillSwitch
	if v := os.Getenv("OIDC_HOST_BINDING_KILL_SWITCH"); v != "" {
		cfg.HostBindingKillSwitch = strings.EqualFold(v, "true") || v == "1"
	}
	// D 专用实例 pin：env IAM_PINNED_TENANT 优先，其次 conf.OIDC.PinnedTenant。
	if pin := os.Getenv("IAM_PINNED_TENANT"); pin != "" {
		cfg.PinnedTenant = pin
	} else {
		cfg.PinnedTenant = conf.OIDC.PinnedTenant
	}
	cfg.DedicatedD = conf.OIDC.DedicatedD
	if v := os.Getenv("IAM_DEDICATED_D"); v != "" {
		cfg.DedicatedD = strings.EqualFold(v, "true") || v == "1"
	}
	// DB：优先 service==iam，否则第一条。
	for _, dbc := range conf.DBConfigs {
		if dbc.Service == "iam" || dbc.Service == "" {
			cfg.DB = DBConfig{DSN: dbc.DSN, Service: "iam"}
			break
		}
	}
	if cfg.DB.DSN == "" && len(conf.DBConfigs) > 0 {
		cfg.DB = DBConfig{DSN: conf.DBConfigs[0].DSN, Service: "iam"}
	}
	// Redis：addr 非空才启用。
	if conf.RedisConfig.Addr != "" {
		cfg.Redis = &RedisConfig{
			Service:  "iam",
			Addr:     conf.RedisConfig.Addr,
			Password: conf.RedisConfig.Password,
			DB:       conf.RedisConfig.DB,
		}
	}
	return cfg
}
