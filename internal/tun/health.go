package tun

import (
	"context"
	"errors"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TunnelHealth 是 OpenConnect 会话的数据面健康状态。
//
// monitor 的 Presence 只看进程是否还活着；进程活着但隧道已经不通是最难
// 自动发现的情况（R2）。这里用两份证据拼出真实状态：
//  1. OpenConnect 自己的输出（DPD 判定对端死亡、SSL 读写失败、重连握手）；
//  2. 每 30 秒一次、绑定隧道地址的 TCP 探测。
type TunnelHealth int

const (
	TunnelHealthUnknown TunnelHealth = iota
	TunnelHealthHealthy
	TunnelHealthReconnecting
	TunnelHealthDegraded
)

func (h TunnelHealth) String() string {
	switch h {
	case TunnelHealthHealthy:
		return "Healthy"
	case TunnelHealthReconnecting:
		return "Reconnecting"
	case TunnelHealthDegraded:
		return "Degraded"
	default:
		return "Unknown"
	}
}

// OpenConnect 真实输出里的关键字，取自 bin/logs/split-tunnel-2026-10-31 … 11-06
// 的日志，不是按印象写的。例如：
//
//	openconnect: CSTP Dead Peer Detection detected dead peer!
//	openconnect: SSL connection failure: Error in the pull function.
//	openconnect: Rehandshake failed; attempting new-tunnel
//	openconnect: CSTP connected. DPD 10, Keepalive 32400
//	openconnect: Established DTLS connection (using GnuTLS). Ciphersuite ...
const (
	lineDeadPeer          = "cstp dead peer detection detected dead peer"
	lineSSLFailure        = "ssl connection failure"
	lineSSLReadError      = "read error on ssl session"
	lineRehandshakeFailed = "rehandshake failed"
	lineCSTPConnected     = "cstp connected."
	lineDTLSEstablished   = "established dtls connection"
	lineConnectResponse   = "http/1.1 200 connected"
)

type tunnelSignal int

const (
	signalNone tunnelSignal = iota
	signalHealthy
	signalReconnecting
)

func classifyOpenConnectLine(line string) tunnelSignal {
	lower := strings.ToLower(strings.TrimSpace(line))
	switch {
	case lower == "":
		return signalNone
	case strings.Contains(lower, lineDeadPeer),
		strings.Contains(lower, lineSSLFailure),
		strings.Contains(lower, lineSSLReadError),
		strings.Contains(lower, lineRehandshakeFailed):
		// DPD 判定对端死亡后 OpenConnect 会自己发起 new-tunnel，先记为
		// “重连中”，超过 reconnectGrace 还没恢复才升级为降级。
		return signalReconnecting
	case strings.Contains(lower, lineCSTPConnected),
		strings.Contains(lower, lineDTLSEstablished),
		strings.Contains(lower, lineConnectResponse):
		return signalHealthy
	default:
		return signalNone
	}
}

const (
	// reconnectGrace 是留给 OpenConnect 自己重连的时间。它默认的
	// --reconnect-timeout 是 300 秒，等它等于最长断网 5 分钟，这里提前接管。
	reconnectGrace = 45 * time.Second
	// probeInterval / probeTimeout / probeFailureLimit 对应“每 30 秒探测一次，
	// 连续 3 次失败视为降级”。
	probeInterval     = 30 * time.Second
	probeTimeout      = 5 * time.Second
	probeFailureLimit = 3
	// probeSoonDelay 是 OpenConnect 报告故障后补测前的等待，给它自己重连的时间。
	probeSoonDelay = 5 * time.Second
)

// tunnelProbeTargets 是探测目标：绑定隧道地址之后这些地址只能从隧道出去，
// 所以任何一个能连通都说明数据面是通的。
var tunnelProbeTargets = []string{"1.1.1.1:443", "8.8.8.8:443", "223.5.5.5:443"}

// healthTracker 汇总信号和探测结果。所有方法都可以并发调用。
type healthTracker struct {
	mu                sync.Mutex
	reconnectingSince time.Time
	lastHealthy       time.Time
	probeFailures     int
	lastProbe         time.Time
	reconnectCount    int
	// probeSoon 在 OpenConnect 报告故障时被唤醒，让探测协程尽快补测一次，
	// 而不是等满 30 秒的周期。容量为 1，多次唤醒合并成一次。
	probeSoon chan struct{}
}

func newHealthTracker() *healthTracker {
	return &healthTracker{lastHealthy: time.Now(), probeSoon: make(chan struct{}, 1)}
}

// requestProbe 请求尽快补测一次；不阻塞。
func (h *healthTracker) requestProbe() {
	select {
	case h.probeSoon <- struct{}{}:
	default:
	}
}

// reset 在新会话开始时清掉上一轮的失败记录，避免刚连上就被判成降级。
func (h *healthTracker) reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reconnectingSince = time.Time{}
	h.lastHealthy = time.Now()
	h.probeFailures = 0
	h.lastProbe = time.Time{}
	h.reconnectCount = 0
}

func (h *healthTracker) observeSignal(signal tunnelSignal, now time.Time) {
	if signal == signalNone {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch signal {
	case signalHealthy:
		if !h.reconnectingSince.IsZero() {
			log.Printf("TUN health: OpenConnect re-established the tunnel after %s", now.Sub(h.reconnectingSince).Round(time.Second))
		}
		h.reconnectingSince = time.Time{}
		h.lastHealthy = now
		h.probeFailures = 0
	case signalReconnecting:
		if h.reconnectingSince.IsZero() {
			h.reconnectingSince = now
			h.reconnectCount++
			log.Println("TUN health: OpenConnect reported a tunnel problem, waiting for it to recover")
			h.requestProbe()
		}
	}
}

func (h *healthTracker) recordProbe(ok bool, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lastProbe = now
	if ok {
		// 绑定隧道地址的 TCP 握手成功，说明数据面此刻是通的。OpenConnect 恢复后
		// 不一定打印我们认得的“已连接”那一行；只靠输出判断的话，45 秒后会被误判
		// 为降级并触发一次没必要的整链重连。
		if !h.reconnectingSince.IsZero() {
			log.Printf("TUN health: tunnel probe succeeded %s after OpenConnect reported a problem", now.Sub(h.reconnectingSince).Round(time.Second))
		}
		h.reconnectingSince = time.Time{}
		h.probeFailures = 0
		h.lastHealthy = now
		return
	}
	h.probeFailures++
	if h.probeFailures == probeFailureLimit {
		log.Printf("TUN health: %d consecutive TCP probes through the tunnel failed", h.probeFailures)
	}
}

// evaluate 返回当前健康状态。纯计算，方便测试。
func (h *healthTracker) evaluate(now time.Time) TunnelHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.evaluateLocked(now)
}

func (h *healthTracker) evaluateLocked(now time.Time) TunnelHealth {
	reconnecting := !h.reconnectingSince.IsZero()
	if reconnecting {
		if h.probeFailures >= probeFailureLimit {
			// 协议层已经在重连，探测也不通：不用再等满 reconnectGrace。
			return TunnelHealthDegraded
		}
		if now.Sub(h.reconnectingSince) >= reconnectGrace {
			return TunnelHealthDegraded
		}
		return TunnelHealthReconnecting
	}
	// 探测连续失败但 OpenConnect 没有任何异常输出：可能是这台 VPN 禁止访问
	// 探测目标，也可能是刚启动还没建好。只记录，不触发重连，避免误判。
	return TunnelHealthHealthy
}

// detail 返回一行可读的健康说明，用于日志和状态提示。
func (h *healthTracker) detail(now time.Time) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.evaluateLocked(now)
	var b strings.Builder
	b.WriteString(state.String())
	if !h.reconnectingSince.IsZero() {
		b.WriteString(", reconnecting for ")
		b.WriteString(now.Sub(h.reconnectingSince).Round(time.Second).String())
	}
	if h.probeFailures > 0 {
		b.WriteString(", probe failures ")
		b.WriteString(strconv.Itoa(h.probeFailures))
		b.WriteString("/3")
	}
	if h.reconnectCount > 0 {
		b.WriteString(", reconnects ")
		b.WriteString(strconv.Itoa(h.reconnectCount))
	}
	if !h.lastHealthy.IsZero() {
		b.WriteString(", last healthy ")
		b.WriteString(now.Sub(h.lastHealthy).Round(time.Second).String())
		b.WriteString(" ago")
	}
	return b.String()
}

// tunnelLocalAddr 返回隧道网卡的 IPv4 地址。把这个地址作为探测的源地址，
// Windows 的强主机模型会强制报文从隧道出去（实测有效）。
func (s *Session) tunnelLocalAddr() net.IP {
	s.mu.Lock()
	name := s.vpnInterfaceName
	if name == "" {
		name = s.opts.VPNInterfaceName
	}
	s.mu.Unlock()
	if name == "" {
		return nil
	}
	iface, err := net.InterfaceByName(name)
	if err != nil || iface == nil {
		return nil
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil
	}
	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok {
			if v4 := ipnet.IP.To4(); v4 != nil {
				return v4
			}
		}
	}
	return nil
}

var errTunnelAddressUnavailable = errors.New("tunnel address unavailable")

// probeTunnel 绑定隧道地址，对几个公共地址做 TCP 443 探测。任何一个成功即视为通。
func (s *Session) probeTunnel(ctx context.Context) error {
	local := s.tunnelLocalAddr()
	if local == nil {
		return errTunnelAddressUnavailable
	}
	var lastErr error = errTunnelAddressUnavailable
	for _, target := range tunnelProbeTargets {
		dialCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: local}}
		conn, err := dialer.DialContext(dialCtx, "tcp", target)
		cancel()
		if err == nil {
			_ = conn.Close()
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func (s *Session) startHealthProbeLocked() {
	s.stopHealthProbeLocked()
	if s.health == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.healthCancel = cancel
	health := s.health
	go func() {
		ticker := time.NewTicker(probeInterval)
		defer ticker.Stop()
		probe := func() {
			err := s.probeTunnel(ctx)
			if ctx.Err() == nil {
				health.recordProbe(err == nil, time.Now())
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				probe()
			case <-health.probeSoon:
				// OpenConnect 刚报告故障：给它几秒自己重连，然后补测一次。
				select {
				case <-ctx.Done():
					return
				case <-time.After(probeSoonDelay):
				}
				probe()
			}
		}
	}()
}

func (s *Session) stopHealthProbeLocked() {
	if s.healthCancel != nil {
		s.healthCancel()
		s.healthCancel = nil
	}
}

// ProbeTunnel 立即通过隧道做一次 TCP 443 探测，并把结果计入健康状态。
// 唤醒后用它判断隧道是否还通，通就不必整链重连。
func (s *Session) ProbeTunnel(ctx context.Context) error {
	err := s.probeTunnel(ctx)
	if s.health != nil && ctx.Err() == nil {
		s.health.recordProbe(err == nil, time.Now())
	}
	return err
}

// Health 返回当前隧道健康状态。
func (s *Session) Health() TunnelHealth {
	if s.health == nil {
		return TunnelHealthUnknown
	}
	return s.health.evaluate(time.Now())
}

// HealthDetail 返回带细节的健康说明，便于写进日志和状态栏。
func (s *Session) HealthDetail() string {
	if s.health == nil {
		return "Unknown"
	}
	return s.health.detail(time.Now())
}
