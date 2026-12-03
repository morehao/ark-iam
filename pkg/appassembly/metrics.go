package appassembly

import "sync/atomic"

// HostResolveMetrics 是 Host 解析的进程内计数器（v3 §8.1 可观测性）。
//
// 口径：命中 binding / 命中 domain / 404 / 503 / alias 302。供运维经上游采集（Prometheus 采集端读取
// 这些原子计数）或日志导出；本结构零依赖、并发安全，不引入新指标库。
type HostResolveMetrics struct {
	BindingHit atomic.Int64 // 命中 console_binding
	DomainHit  atomic.Int64 // 命中 iam_domain（active primary）
	Alias302   atomic.Int64 // alias 302
	NotFound   atomic.Int64 // 404（未知/越界/拓扑拒绝/状态不符）
	Unavail    atomic.Int64 // 503（DB 不可达/epoch 取不到/kill-switch）
	CacheHit   atomic.Int64 // 路由缓存命中
	// 旧 issuer 只读验签态（v3 §5.9 S11）。
	OldIssuerRO    atomic.Int64 // 旧 issuer discovery/JWKS 只读放行
	ProtocolGone   atomic.Int64 // 旧 issuer 协议端点 410
	ExpiredOldIssuer atomic.Int64 // 旧 issuer 窗口已过 410
}

// HostResolveMetricsSnapshot 是计数器快照（导出/测试用）。
type HostResolveMetricsSnapshot struct {
	BindingHit, DomainHit, Alias302, NotFound, Unavail, CacheHit int64
	OldIssuerRO, ProtocolGone, ExpiredOldIssuer                  int64
}

// Metrics 返回本 App 的 Host 解析计数器（nil-safe）。
func (a *App) Metrics() *HostResolveMetrics {
	if a.metrics == nil {
		a.metrics = &HostResolveMetrics{}
	}
	return a.metrics
}

// Snapshot 导出当前计数。
func (m *HostResolveMetrics) Snapshot() HostResolveMetricsSnapshot {
	if m == nil {
		return HostResolveMetricsSnapshot{}
	}
	return HostResolveMetricsSnapshot{
		BindingHit: m.BindingHit.Load(), DomainHit: m.DomainHit.Load(), Alias302: m.Alias302.Load(),
		NotFound: m.NotFound.Load(), Unavail: m.Unavail.Load(), CacheHit: m.CacheHit.Load(),
		OldIssuerRO: m.OldIssuerRO.Load(), ProtocolGone: m.ProtocolGone.Load(), ExpiredOldIssuer: m.ExpiredOldIssuer.Load(),
	}
}
