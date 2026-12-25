package mcpverify

// 尚未在 T4 落成可执行断言的验收占位（失败优先骨架的「显式 skip」清单）。
//
// 这些项需要真实夹具/真实客户端/多副本/并发环境，T4 阶段无法也不应伪造为通过：
// 每个函数都会明确 t.Skip 并写出依赖与 Owner；`go test -v` 中它们显示为 SKIP，不计入通过证据。
// T16 在夹具就绪后把对应函数替换为真实断言（或指向已落地的 Go 测试/浏览器用例）并更新验收矩阵。
//
// 环境依赖标注：
//   [待核实-真实MCP客户端]  需要目标真实 MCP 客户端（或官方 Go SDK 客户端）走完整流程；
//   [待核实-loopback实机]    需要桌面/CLI 原生客户端在真实 loopback 回调上实测；
//   [待核实-多副本]          需要多实例部署（共享 DB/Redis）下验证；
//   [待核实-压测]            需要预发压测环境（50/100 rps）。

import "testing"

func skipPending(t *testing.T, id, deps, owner, detail string) {
	t.Helper()
	t.Skipf("[T4 占位 · 未验证] %s 尚未落成可执行断言；依赖=%s；Owner=%s；%s", id, deps, owner, detail)
}

func TestA1_CrossResourceCodeAndRefreshRejected(t *testing.T) {
	skipPending(t, "V1 A1 / V2 V3", "资源 A/B + allow_resource_authorization 客户端 + 同意夹具（T12/T16）", "B (adapter) + F",
		"A 的 code/refresh 带 resource=B、重复/多目标 resource 全部应 invalid_target；T4 仅实现了 openid+resource / 重复空 resource 的授权拒绝（TestV4_*）。")
}

func TestA2_TwoTenantsSamePersonSameResourceIsolated(t *testing.T) {
	skipPending(t, "V1 A2 / V2 V8", "同一 person 在两个租户的成员身份 + 同资源订阅 + 同意夹具；PostgreSQL", "B + C",
		"两份 grant 各自 tenant_id；撤销租户 A 的 grant 后 A 刷新失败、B 仍可刷新；A 的同意码不能换 B 的租户 token。")
}

func TestA3_TenantResourceScopeDisableTakesEffectAndVersionBumps(t *testing.T) {
	skipPending(t, "V1 A3", "租户台管理 API + 可授予 scope 的资源/订阅夹具；多副本 [待核实-多副本]", "C + B + E",
		"停用资源/scope 后旧 grant 不能恢复已停用权限（version 递增、刷新时实时准入拒绝）；「所有实例生效」需多副本部署证据。")
}

func TestA4_MemberRemovalAndPolicyFailureDenyExchangeAndRefresh(t *testing.T) {
	skipPending(t, "V1 A4", "成员离职联动 + 策略查询失败注入（T14 / B 的 Go 单测）", "B + C",
		"成员下线或策略查询失败时换码、刷新均不签发新令牌（fail-closed）。")
}

func TestA5_UserGrantListAndRevokeImmediate(t *testing.T) {
	skipPending(t, "V1 A5", "个人中心 OAuth 授权 API + 浏览器/会话夹具（T8/T15/T16）", "C + E + F",
		"按租户+资源列出授权；撤销后旧 refresh 立即 invalid_grant；再次连接必须重新同意（无有效 consent 不出 code）。")
}

func TestA6_RealMCPClientInterop(t *testing.T) {
	skipPending(t, "V1 A6 / V2 V5", "真实 MCP 客户端（或官方 Go SDK 客户端）[待核实-真实MCP客户端]", "B + A + F",
		"官方 Go SDK + 一个目标实际客户端走通 发现 / CIMD / S256 / 同意 / 调用 / 刷新，并核对 RFC 8414/9207/8707。")
}

func TestA8_RevocationRotationConcurrency(t *testing.T) {
	skipPending(t, "V1 A8 / V2 V8", "PostgreSQL 行锁并发测试夹具（T14/T16）；[待核实-压测] 另计", "B + C",
		"撤销与 refresh 轮换并发不留可继续刷新的新授权；离线 token 最晚 exp（≤900s）失效。")
}

func TestV5_DiscoveryInteropBothPathsWithRealClient(t *testing.T) {
	skipPending(t, "V2 V5", "真实 MCP 客户端 [待核实-真实MCP客户端]；自动化部分已有 metadata/rfc9207 骨架", "A + F",
		"客户端分别经 RFC 8414 与 OIDC Discovery 都能走完 discovery→S256 PKCE→同意→换码→调用→刷新。")
}

func TestV6_CIMDSharedLayerAndPolicyBinding(t *testing.T) {
	skipPending(t, "V2 V6 / V11(CIMD)", "公网 HTTPS CIMD 文档 + 信任域 + 旧 OIDC 策略绑定夹具（T8/T12/T16）", "B + C + F",
		"URL client_id 两个 profile 共用解析；旧 OIDC 默认拒绝（无启用绑定策略）；有绑定才按绑定 scope/grant/TTL 使用；未 opt-in 旧客户端不能发起资源 profile。")
}

func TestV7_LoopbackNativeClient(t *testing.T) {
	skipPending(t, "V2 V7", "原生/CLI 客户端 loopback 实机 [待核实-loopback实机]；B lane 单测覆盖比较器规则", "B",
		"仅 resource profile loopback 公共客户端 S256 PKCE：127.0.0.1/[::1] 动态端口可过；公网 HTTP、非 loopback host、错 path、旧 OIDC 改端口被拒。")
}

func TestV10_RollbackSwitchOff(t *testing.T) {
	skipPending(t, "V2 V10", "第二套关闭 resource profile 开关的部署（T13/T16），与平台元数据基线", "lead + F",
		"关闭开关后停止资源 profile 路由/签发，旧 OIDC 仍通过；issuer 级真实能力声明不撤回；已发资源 token 到期失效、数据保留。")
}

func TestV12_CustomHostResourceRequestDoesNotEnterResourceProfile(t *testing.T) {
	skipPending(t, "V2 V12（第 2 条）", "自定义域 Host + resource profile 资源/客户端/同意夹具（T16；双 Host 部署见 e2e/dualhost/run.sh）", "A + F",
		"自定义域 Host 即使带 resource 也不进入平台资源 profile、不签 MCP 资源 token；T4 已覆盖元数据/JWKS/consent 路由层隔离（TestV12_CustomHostIsolation）。")
}

func TestV13_ConsentTokenSessionReplayAndScopeTamper(t *testing.T) {
	skipPending(t, "V2 V13（第 4 条）", "真实会话 + 一次性 consentToken + 浏览器夹具（T12/T15/T16）", "B + F",
		"consentToken 一次性消费、绑定会话/authRequestID/scope/过期；重放、会话不匹配、跨站 POST、页面私传 scope 扩大授权全部拒绝；T4 已覆盖路由存在/CORS 不回显/无 token 跨站 POST 被拒。")
}
