package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/user/anyconnect-split/internal/config"
)

const (
	// siteLatencyAttempts 是每个服务器入口的握手次数，取最快的一次，减少偶发抖动。
	siteLatencyAttempts = 2
	// siteLatencyDialTimeout 是单次解析或握手的上限。
	siteLatencyDialTimeout = 3 * time.Second
	// siteLatencyBudget 是一轮测速的总上限。
	siteLatencyBudget = 20 * time.Second
	// siteLatencyConcurrency 限制同时握手的入口数。
	siteLatencyConcurrency = 8
	// siteLatencyStartupDelay 让启动测速避开首次连接和写路由。
	siteLatencyStartupDelay = 15 * time.Second
)

// siteLatency 是某个节点最近一次测速结果。
//
// 测的是本机到节点服务器的 TCP 握手时间，不断开当前 VPN；它反映线路入口的
// 远近和可达性，不等于访问某个网站的速度，界面上也这样说明。
type siteLatency struct {
	MS          int64     `json:"ms,omitempty"`
	MeasuredAt  time.Time `json:"measured_at"`
	Unreachable bool      `json:"unreachable,omitempty"`
}

// siteProbeResult 是一次测速对单个节点的结论。
type siteProbeResult struct {
	Latency time.Duration
	OK      bool
}

// siteLatencyStore 缓存每个节点的最近一次测速结果，并落盘以便重启后仍能显示。
type siteLatencyStore struct {
	path string

	mu    sync.Mutex
	items map[string]siteLatency
}

type siteLatencyFile struct {
	Version int                    `json:"version"`
	Sites   map[string]siteLatency `json:"sites"`
}

func newSiteLatencyStore(path string) *siteLatencyStore {
	store := &siteLatencyStore{path: path, items: make(map[string]siteLatency)}
	if data, err := os.ReadFile(path); err == nil {
		var file siteLatencyFile
		if json.Unmarshal(data, &file) == nil {
			for name, item := range file.Sites {
				if name != "" && !item.MeasuredAt.IsZero() && (item.Unreachable || item.MS > 0) {
					store.items[name] = item
				}
			}
		}
	}
	return store
}

// set 记录一次成功的测量。延迟为 0 或负数时忽略，避免把失败写成 0ms。
func (s *siteLatencyStore) set(name string, latencyMS int64, at time.Time) {
	if s == nil || name == "" || latencyMS <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[name] = siteLatency{MS: latencyMS, MeasuredAt: at}
}

// record 写入一轮测速结果，返回可达的节点数。没出现在结果里的节点（例如测速
// 被取消前没轮到）保留上一次的数据。
func (s *siteLatencyStore) record(results map[string]siteProbeResult, at time.Time) int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	reachable := 0
	for name, result := range results {
		if name == "" {
			continue
		}
		if result.OK {
			ms := result.Latency.Milliseconds()
			if ms <= 0 {
				ms = 1 // 局域网内的入口可能不到 1ms，仍然算测到了。
			}
			s.items[name] = siteLatency{MS: ms, MeasuredAt: at}
			reachable++
			continue
		}
		s.items[name] = siteLatency{MeasuredAt: at, Unreachable: true}
	}
	return reachable
}

func (s *siteLatencyStore) snapshot() map[string]siteLatency {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]siteLatency, len(s.items))
	for name, latency := range s.items {
		out[name] = latency
	}
	return out
}

// save 原子写入测速结果：先写临时文件，再改名。
func (s *siteLatencyStore) save() error {
	if s == nil || s.path == "" {
		return nil
	}
	file := siteLatencyFile{Version: 1, Sites: s.snapshot()}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// siteServerAddress 把节点的服务器地址转成 host:port，默认 443。
func siteServerAddress(server string) string {
	host, port := "", ""
	if u, err := url.Parse(server); err == nil && u.Hostname() != "" {
		host, port = u.Hostname(), u.Port()
	} else {
		host = serverHostname(server)
	}
	if host == "" {
		return ""
	}
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(host, port)
}

// measureSiteLatency 并行测量每个节点服务器入口的 TCP 握手延迟，不碰当前 VPN 会话。
// 同一个入口（多个节点名指向同一台服务器）只测一次，结果分给所有同名入口的节点。
func measureSiteLatency(ctx context.Context, sites []config.VPNSite, probe func(context.Context, string) (time.Duration, error), attempts int) map[string]siteProbeResult {
	if attempts < 1 {
		attempts = 1
	}
	namesByAddress := make(map[string][]string)
	var addresses []string
	for _, site := range sites {
		address := siteServerAddress(site.Server)
		if address == "" || site.Name == "" {
			continue
		}
		if _, ok := namesByAddress[address]; !ok {
			addresses = append(addresses, address)
		}
		namesByAddress[address] = append(namesByAddress[address], site.Name)
	}
	results := make(map[string]siteProbeResult, len(sites))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, siteLatencyConcurrency)
	for _, address := range addresses {
		wg.Add(1)
		go func(address string) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return // 没轮到就被取消：不记录，保留上一次的结果。
			}
			defer func() { <-slots }()
			var best time.Duration
			ok := false
			for i := 0; i < attempts && ctx.Err() == nil; i++ {
				if latency, err := probe(ctx, address); err == nil && (!ok || latency < best) {
					best, ok = latency, true
				}
			}
			if !ok && ctx.Err() != nil {
				return // 被整体超时打断，不能据此判定不可达。
			}
			mu.Lock()
			for _, name := range namesByAddress[address] {
				results[name] = siteProbeResult{Latency: best, OK: ok}
			}
			mu.Unlock()
		}(address)
	}
	wg.Wait()
	return results
}

var errNoIPv4Address = errors.New("no IPv4 address")

// tcpLatencyProbe 先解析入口地址（不计入延迟），再计时 TCP 握手。
// localIP 是物理上行网卡的地址：绑定它之后握手直接走本地网络，不经过 TUN 或
// VPN，测到的才是“本机到节点入口”的距离；绑定失败（例如地址刚变）时退回不绑定。
func tcpLatencyProbe(localIP net.IP, timeout time.Duration) func(context.Context, string) (time.Duration, error) {
	return func(ctx context.Context, address string) (time.Duration, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return 0, err
		}
		lookupCtx, cancel := context.WithTimeout(ctx, timeout)
		ips, err := net.DefaultResolver.LookupIP(lookupCtx, "ip4", host)
		cancel()
		if err != nil {
			return 0, err
		}
		if len(ips) == 0 {
			return 0, errNoIPv4Address
		}
		target := net.JoinHostPort(ips[0].String(), port)
		dial := func(bind net.IP) (time.Duration, error) {
			dialer := net.Dialer{Timeout: timeout}
			if bind != nil {
				dialer.LocalAddr = &net.TCPAddr{IP: bind}
			}
			start := time.Now()
			conn, err := dialer.DialContext(ctx, "tcp4", target)
			elapsed := time.Since(start)
			if err != nil {
				return 0, err
			}
			_ = conn.Close()
			return elapsed, nil
		}
		latency, err := dial(localIP)
		if err != nil && localIP != nil && ctx.Err() == nil && isAddressNotAvailable(err) {
			latency, err = dial(nil)
		}
		return latency, err
	}
}

// isAddressNotAvailable 判断是不是“本地地址不可用”（WSAEADDRNOTAVAIL，10049）。
// 只有这种情况才退回不绑定；服务器不通时退回会让握手绕道 VPN，掩盖真实结果。
func isAddressNotAvailable(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == 10049
}
