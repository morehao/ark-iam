// Package hostroutecache 提供「Host 路由缓存失效」的进程级钩子（v3 §5.2）。
//
// 写动作（域名状态机、binding 启停）在**事务提交后**调用 Invalidate(host) 让路由缓存失效；
// 生效点由主库权威 domain_epoch 保证（读侧按 epoch 拒旧决策），因此通知失败不改生效点、
// 不阻断写提交。钩子由组合根（gateway）在装配路由缓存时注入；未注入时为 no-op。
//
// 之所以单列一个包：svcdomain 与 svcconsolebinding 是两个不同 app 包，需要一个中立位置
// 共享同一个进程级失效钩子，且不能反向依赖 appassembly（避免包环）。
package hostroutecache

// invalidator 是进程级失效钩子（可空）。并发安全：仅在装配期设置一次。
var invalidator func(host string)

// SetInvalidator 注入失效实现（组合根调用一次）。
func SetInvalidator(fn func(host string)) { invalidator = fn }

// Invalidate 失效单个 host 的路由缓存（钩子未注入时 no-op）。
func Invalidate(host string) {
	if invalidator != nil && host != "" {
		invalidator(host)
	}
}
