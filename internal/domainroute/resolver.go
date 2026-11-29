package domainroute

import (
	"context"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"time"
)

const lookupTimeout = 5 * time.Second
const lookupConcurrency = 16

func hostRoute(ip net.IP) (string, bool) {
	if v4 := ip.To4(); v4 != nil {
		return v4.String() + "/32", true
	}
	if v6 := ip.To16(); v6 != nil {
		return v6.String() + "/128", true
	}
	return "", false
}

func Resolve(domains []string) []string {
	return ResolveContext(context.Background(), domains)
}

func ResolveContext(ctx context.Context, domains []string) []string {
	return resolveContext(ctx, domains, net.DefaultResolver.LookupIPAddr)
}

func resolveContext(ctx context.Context, domains []string, lookup func(context.Context, string) ([]net.IPAddr, error)) []string {
	type lookupJob struct {
		index  int
		domain string
	}
	results := make([][]net.IPAddr, len(domains))
	// 解析失败按次汇总，不再每个域名一行：名单里有约 150 个域名，断网期间重连
	// 一次就能刷出上千行（实测单次 1024 行），而真正有用的信息只是“没解析出来”。
	var failureMu sync.Mutex
	failures := make([]string, 0, 3)
	failed, attempted := 0, 0
	recordFailure := func(domain string, err error) {
		failureMu.Lock()
		defer failureMu.Unlock()
		failed++
		if len(failures) < 3 {
			failures = append(failures, fmt.Sprintf("%s (%v)", domain, err))
		}
	}
	jobs := make(chan lookupJob)
	var workers sync.WaitGroup
	for range min(lookupConcurrency, len(domains)) {
		workers.Go(func() {
			for job := range jobs {
				if ctx.Err() != nil {
					return
				}
				failureMu.Lock()
				attempted++
				failureMu.Unlock()
				lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
				addrs, err := lookup(lookupCtx, job.domain)
				cancel()
				if err != nil {
					if ctx.Err() == nil {
						recordFailure(job.domain, err)
					}
					continue
				}
				results[job.index] = addrs
			}
		})
	}
enqueue:
	for index, domain := range domains {
		domain = strings.TrimSpace(domain)
		if domain == "" || strings.HasPrefix(domain, "#") {
			continue
		}
		select {
		case <-ctx.Done():
			break enqueue
		case jobs <- lookupJob{index: index, domain: domain}:
		}
	}
	close(jobs)
	workers.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if failed > 0 {
		log.Printf("Domain exception lookup failed for %d/%d domain(s): %s", failed, attempted, strings.Join(failures, "; "))
	}
	// Preserve input order even when DNS responses arrive out of order.
	seen := make(map[string]struct{})
	var routes []string
	for _, addrs := range results {
		for _, addr := range addrs {
			cidr, ok := hostRoute(addr.IP)
			if !ok {
				continue
			}
			if _, exists := seen[cidr]; exists {
				continue
			}
			seen[cidr] = struct{}{}
			routes = append(routes, cidr)
		}
	}
	return routes
}
