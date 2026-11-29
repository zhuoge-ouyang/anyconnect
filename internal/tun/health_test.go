package tun

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestClassifyOpenConnectLineUsesRealLogKeywords(t *testing.T) {
	// 下面每一行都取自 bin/logs 里的真实 OpenConnect 输出。
	tests := []struct {
		line string
		want tunnelSignal
	}{
		{"CSTP Dead Peer Detection detected dead peer!", signalReconnecting},
		{"SSL connection failure: Error in the pull function.", signalReconnecting},
		{"Read error on SSL session: Error in the pull function.", signalReconnecting},
		{"Rehandshake failed; attempting new-tunnel", signalReconnecting},
		{"CSTP connected. DPD 10, Keepalive 32400", signalHealthy},
		{"Established DTLS connection (using GnuTLS). Ciphersuite (DTLS1.2)-(PSK)-(AES-128-GCM).", signalHealthy},
		{"Got CONNECT response: HTTP/1.1 200 CONNECTED", signalHealthy},
		// 这些是正常过程或与健康无关的输出，不能误判成故障。
		{"CSTP rekey due", signalNone},
		{"DTLS handshake failed: Resource temporarily unavailable, try again.", signalNone},
		{"Configured as 10.21.249.68, with SSL connected and DTLS connected", signalNone},
		{"POST https://api008620.ciscovnp.com:10000/auth", signalNone},
		{"", signalNone},
	}
	for _, tc := range tests {
		if got := classifyOpenConnectLine(tc.line); got != tc.want {
			t.Errorf("classifyOpenConnectLine(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestHealthTrackerStaysHealthyAfterConnect(t *testing.T) {
	h := newHealthTracker()
	now := time.Now()
	h.observeSignal(signalHealthy, now)
	if got := h.evaluate(now.Add(time.Minute)); got != TunnelHealthHealthy {
		t.Fatalf("health = %v, want healthy without any failure signal", got)
	}
}

func TestHealthTrackerAllowsGraceBeforeDegrading(t *testing.T) {
	h := newHealthTracker()
	start := time.Now()
	h.observeSignal(signalReconnecting, start)
	if got := h.evaluate(start.Add(30 * time.Second)); got != TunnelHealthReconnecting {
		t.Fatalf("health after 30s = %v, want reconnecting while OpenConnect retries", got)
	}
	if got := h.evaluate(start.Add(reconnectGrace + time.Second)); got != TunnelHealthDegraded {
		t.Fatalf("health after grace = %v, want degraded", got)
	}
}

func TestHealthTrackerRecoversWhenOpenConnectReconnects(t *testing.T) {
	h := newHealthTracker()
	start := time.Now()
	h.observeSignal(signalReconnecting, start)
	h.observeSignal(signalHealthy, start.Add(2*time.Second))
	if got := h.evaluate(start.Add(reconnectGrace + time.Second)); got != TunnelHealthHealthy {
		t.Fatalf("health = %v, want healthy after CSTP reconnected", got)
	}
	detail := h.detail(start.Add(time.Minute))
	if !strings.Contains(detail, "Healthy") {
		t.Fatalf("detail = %q, want it to report the recovered state", detail)
	}
}

func TestHealthTrackerDegradesOnProbeFailuresWhileReconnecting(t *testing.T) {
	h := newHealthTracker()
	start := time.Now()
	h.observeSignal(signalReconnecting, start)
	for i := 0; i < probeFailureLimit; i++ {
		h.recordProbe(false, start.Add(time.Duration(i)*probeInterval))
	}
	// 不用等满 reconnectGrace：协议层和探测同时表明隧道不通。
	if got := h.evaluate(start.Add(time.Duration(probeFailureLimit) * probeInterval)); got != TunnelHealthDegraded {
		t.Fatalf("health = %v, want degraded after %d probe failures during a reconnect", got, probeFailureLimit)
	}
}

func TestHealthTrackerProbeFailuresAloneDoNotDegrade(t *testing.T) {
	h := newHealthTracker()
	start := time.Now()
	h.observeSignal(signalHealthy, start)
	for i := 0; i < probeFailureLimit+2; i++ {
		h.recordProbe(false, start.Add(time.Duration(i)*probeInterval))
	}
	// 探测目标可能被 VPN 策略挡住；OpenConnect 没报异常时不能据此断线重连。
	if got := h.evaluate(start.Add(5 * time.Minute)); got != TunnelHealthHealthy {
		t.Fatalf("health = %v, want healthy when only the synthetic probe fails", got)
	}
}

// 探测成功说明数据面是通的：即使 OpenConnect 恢复后没打印“已连接”那一行，
// 过了宽限期也不能判成降级；失败计数同时清零。
func TestHealthTrackerProbeSuccessClearsReconnecting(t *testing.T) {
	h := newHealthTracker()
	start := time.Now()
	h.observeSignal(signalReconnecting, start)
	h.recordProbe(false, start)
	h.recordProbe(false, start.Add(time.Second))
	h.recordProbe(true, start.Add(2*time.Second))
	if got := h.evaluate(start.Add(reconnectGrace + time.Minute)); got != TunnelHealthHealthy {
		t.Fatalf("health = %v, want healthy once a probe through the tunnel succeeded", got)
	}
	h.recordProbe(false, start.Add(3*time.Second))
	if h.probeFailures != 1 {
		t.Fatalf("probe failures = %d, want the counter reset by the success", h.probeFailures)
	}
	// 之后 OpenConnect 再报故障，仍然要重新进入“重连中”。
	h.observeSignal(signalReconnecting, start.Add(4*time.Second))
	if got := h.evaluate(start.Add(5 * time.Second)); got != TunnelHealthReconnecting {
		t.Fatalf("health = %v, want reconnecting after a new failure report", got)
	}
}

// OpenConnect 报故障时要请求尽快补测；多次故障合并成一次请求，不阻塞。
func TestHealthTrackerRequestsEarlyProbeOnFailure(t *testing.T) {
	h := newHealthTracker()
	h.observeSignal(signalReconnecting, time.Now())
	h.observeSignal(signalReconnecting, time.Now())
	h.requestProbe()
	select {
	case <-h.probeSoon:
	default:
		t.Fatal("a failure report must request an early probe")
	}
	select {
	case <-h.probeSoon:
		t.Fatal("repeated requests must coalesce into one")
	default:
	}
}

func TestHealthDetailExplainsDegradation(t *testing.T) {
	h := newHealthTracker()
	start := time.Now()
	h.observeSignal(signalReconnecting, start)
	detail := h.detail(start.Add(reconnectGrace + time.Second))
	for _, want := range []string{"Degraded", "reconnecting for", "reconnects 1"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail = %q, want it to contain %q", detail, want)
		}
	}
}

func TestSessionHealthDefaultsToHealthyAndReportsDetail(t *testing.T) {
	s := New(Options{})
	if got := s.Health(); got != TunnelHealthHealthy {
		t.Fatalf("fresh session health = %v, want healthy", got)
	}
	if detail := s.HealthDetail(); detail == "" {
		t.Fatal("HealthDetail() returned an empty string")
	}
	s.health.observeSignal(signalReconnecting, time.Now())
	if got := s.Health(); got != TunnelHealthReconnecting {
		t.Fatalf("session health = %v, want reconnecting", got)
	}
}

func TestTunnelLocalAddrWithoutInterface(t *testing.T) {
	s := New(Options{VPNInterfaceName: "fixture-vpn-does-not-exist"})
	if ip := s.tunnelLocalAddr(); ip != nil {
		t.Fatalf("tunnelLocalAddr() = %v, want nil for a missing adapter", ip)
	}
	if err := s.probeTunnel(t.Context()); err == nil {
		t.Fatal("probeTunnel() = nil, want an error without a tunnel address")
	}
}

// TestLiveTunnelProbeThroughActiveSession 在本机已有 VPN 隧道时验证探测链路：
// 绑定隧道地址之后，TCP 443 只能从隧道出去，能连通说明数据面真的通。
// 需要显式指定隧道网卡名并设置 ANYCONNECT_LIVE_TUNNEL_PROBE=1。
func TestLiveTunnelProbeThroughActiveSession(t *testing.T) {
	if os.Getenv("ANYCONNECT_LIVE_TUNNEL_PROBE") != "1" {
		t.Skip("set ANYCONNECT_LIVE_TUNNEL_PROBE=1 and ANYCONNECT_LIVE_VPN_INTERFACE to probe a live tunnel")
	}
	name := os.Getenv("ANYCONNECT_LIVE_VPN_INTERFACE")
	if name == "" {
		t.Fatal("ANYCONNECT_LIVE_VPN_INTERFACE must name the OpenConnect adapter")
	}
	s := New(Options{VPNInterfaceName: name})
	local := s.tunnelLocalAddr()
	if local == nil {
		t.Fatalf("adapter %q has no IPv4 address", name)
	}
	start := time.Now()
	if err := s.probeTunnel(context.Background()); err != nil {
		t.Fatalf("probe through %s (%s) failed: %v", name, local, err)
	}
	t.Logf("probe through %s (%s) succeeded in %v", name, local, time.Since(start).Round(time.Millisecond))
}
