package domainauto

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// AuthoritativeResolver 是「直查权威 NS、不经递归缓存」的 TXT 解析器（v3 §5.1）。
//
// 做法（零新依赖，用 net.Resolver 自定义 Dial）：
//  1. 用系统解析器取该域名的权威 NS 记录（NS 委派本身必须向父区查，这一步不可避免用系统解析，
//     但它只定位权威 NS，不返回被测 TXT）；
//  2. 对每个权威 NS 解析其地址（A/AAAA）；
//  3. 构造一个 Dial 固定指向该权威 NS 的 net.Resolver（PreferGo），发 TXT 查询——
//     绕过本地递归缓存，直取权威答案；
//  4. 任一权威 NS 返回非空 TXT 即采用。
//
// 目的：归属校验只信权威区数据，避免缓存投毒/陈旧记录导致误判。
type AuthoritativeResolver struct {
	// Timeout 单次查询超时（默认 5s）。
	Timeout time.Duration
}

// LookupTXT 直查 recordName 的权威 TXT 记录。
func (r AuthoritativeResolver) LookupTXT(ctx context.Context, recordName string) ([]string, error) {
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 1) 取权威 NS（用系统解析器，仅供定位）：从域名本身逐级向上找第一个有 NS 委派的区。
	ns, err := lookupNSUpward(qctx, strings.TrimPrefix(recordName, VerifyChallengePrefix))
	if err != nil || len(ns) == 0 {
		return nil, fmt.Errorf("domainauto: lookup NS for %s: %w", recordName, err)
	}
	// 2) 逐个权威 NS 直查。
	for _, srv := range ns {
		addrs, aerr := net.DefaultResolver.LookupHost(qctx, srv.Host)
		if aerr != nil {
			continue
		}
		for _, addr := range addrs {
			res, ok := authoritativeFor(addr)
			if !ok {
				continue
			}
			vals, verr := res.LookupTXT(qctx, recordName)
			if verr == nil && len(vals) > 0 {
				return vals, nil
			}
		}
	}
	return nil, nil // 权威均无该 TXT（= 未命中，不是错误）
}

// authoritativeFor 构造一个 Dial 固定指向 addr:53 的 Go 解析器。
func authoritativeFor(addr string) (*net.Resolver, bool) {
	ip := net.ParseIP(addr)
	if ip == nil {
		return nil, false
	}
	server := net.JoinHostPort(addr, "53")
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			return d.DialContext(ctx, network, server)
		},
	}, true
}

// lookupNSUpward 从 host 逐级向上找第一个有 NS 委派的区（如 login.acme.com →
// 试 login.acme.com，再 acme.com …）。返回该区的权威 NS。
func lookupNSUpward(ctx context.Context, host string) ([]*net.NS, error) {
	host = strings.TrimSuffix(host, ".")
	parts := strings.Split(host, ".")
	var lastErr error
	for i := 0; i < len(parts)-1; i++ {
		zone := strings.Join(parts[i:], ".")
		ns, err := net.DefaultResolver.LookupNS(ctx, zone)
		if err == nil && len(ns) > 0 {
			return ns, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
