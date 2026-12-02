package appassembly

import (
	"sync"

	"github.com/morehao/ark-iam/pkg/model"
)

// routeDecision 是被缓存的「Host 路由决策」。**只缓存决策 + 产出决策时的权威 epoch**，
// 不缓存 epoch 本身（v3 §5.2 B7）：每次命中都要与主库当前 domain_epoch 比对，相等才可用。
type routeDecision struct {
	TenantID  string
	Issuer    string
	Audience  string
	ClientID  string
	BindingID string
	Kind      model.ConsoleBindingKind
	// RedirectTo 非空表示 alias 302 决策。
	RedirectTo string
	// Epoch 是产出本决策时主库 iam_tenant.domain_epoch 的值（比对用；不当作权威）。
	Epoch int64
}

// RouteCache 是 Host 路由决策缓存的抽象（domain_route:{host}）。实现可内存（测试）或 Redis（生产）。
//
// 语义（v3 §5.2）：
//   - 只缓存决策，不缓存 epoch；命中后必须再取主库 epoch 比对（由 resolveHost 完成）；
//   - 失效由写动作提交后 Del 触发；失效通知失败不改生效点（读侧按主库 epoch 拒旧决策）。
type RouteCache interface {
	Get(host string) (routeDecision, bool)
	Set(host string, d routeDecision)
	Delete(host string)
}

// MemoryRouteCache 是进程内内存实现（测试用；生产用 Redis 实现）。
type MemoryRouteCache struct {
	mu sync.RWMutex
	m  map[string]routeDecision
}

// NewMemoryRouteCache 构造内存路由缓存。
func NewMemoryRouteCache() *MemoryRouteCache {
	return &MemoryRouteCache{m: map[string]routeDecision{}}
}

func (c *MemoryRouteCache) Get(host string) (routeDecision, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	d, ok := c.m[host]
	return d, ok
}

func (c *MemoryRouteCache) Set(host string, d routeDecision) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[host] = d
}

func (c *MemoryRouteCache) Delete(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, host)
}
