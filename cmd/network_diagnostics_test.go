package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/monitor"
)

// Every dependency is replaced: these tests never inspect adapters, execute a
// route command, resolve a public name, or connect to a real network endpoint.
func isolatedNetworkDiagnosticsDeps() networkDiagnosticsDeps {
	return networkDiagnosticsDeps{
		interfaces: func() ([]net.Interface, error) {
			return []net.Interface{{Index: 1, Name: "loopback", Flags: net.FlagUp | net.FlagLoopback}, {Index: 2, Name: "local", Flags: net.FlagUp}, {Index: 42, Name: "AnyConnectSplitTun", Flags: net.FlagUp}}, nil
		},
		interfaceAddrs: func(net.Interface) ([]net.Addr, error) {
			return []net.Addr{&net.IPNet{IP: net.ParseIP("172.19.0.1"), Mask: net.CIDRMask(30, 32)}}, nil
		},
		defaultRoute: func(context.Context) (monitor.DefaultRoute, error) {
			return monitor.DefaultRoute{InterfaceIndex: 2, Gateway: "192.0.2.254", InterfaceIP: "192.0.2.10"}, nil
		},
		lookupHost: func(context.Context, string) ([]string, error) { return []string{"198.51.100.1"}, nil },
		dialContext: func(context.Context, string, string) (net.Conn, error) {
			connection, peer := net.Pipe()
			_ = peer.Close()
			return connection, nil
		},
		timeout: 3 * time.Second,
	}
}

func TestNetworkDiagnosticsReportsIndependentLayersWithoutPrivateAddresses(t *testing.T) {
	deps := isolatedNetworkDiagnosticsDeps()
	var mu sync.Mutex
	var lookedUp, dialed []string
	deps.lookupHost = func(_ context.Context, host string) ([]string, error) {
		mu.Lock()
		lookedUp = append(lookedUp, host)
		mu.Unlock()
		return []string{"198.51.100.1"}, nil
	}
	deps.dialContext = func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" {
			t.Errorf("unexpected network: %q", network)
		}
		mu.Lock()
		dialed = append(dialed, address)
		mu.Unlock()
		connection, peer := net.Pipe()
		_ = peer.Close()
		return connection, nil
	}
	report := networkDiagnosticsWithDeps(context.Background(), config.TrafficBackendOpenTun, monitor.PresenceConnected, 123, deps)
	for _, want := range []string{"后端：openconnect_tun", "进程观测：Connected", "已登记分流路由数：123", "非回环 Up 网卡数：2", "TUN AnyConnectSplitTun：成功", "本机 IPv4 默认路由：成功；接口索引：2", "www.baidu.com：DNS 成功；TCP443 成功", "api.openai.com：DNS 成功；TCP443 成功", "不等于 VPN 分流、TLS、登录或业务可用"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	for _, private := range []string{"192.0.2.254", "192.0.2.10", "172.19.0.1", "198.51.100.1"} {
		if strings.Contains(report, private) {
			t.Errorf("report disclosed address %q", private)
		}
	}
	if len(lookedUp) != 2 || len(dialed) != 2 {
		t.Fatalf("lookup = %v; dial = %v", lookedUp, dialed)
	}
	for _, address := range dialed {
		if address != "www.baidu.com:443" && address != "api.openai.com:443" {
			t.Errorf("probe contacted an unexpected target: %q", address)
		}
	}
}

func TestNetworkDiagnosticsKeepsOtherLayersWhenDNSOrRouteFails(t *testing.T) {
	deps := isolatedNetworkDiagnosticsDeps()
	deps.defaultRoute = func(context.Context) (monitor.DefaultRoute, error) {
		return monitor.DefaultRoute{}, errors.New("private gateway 192.0.2.254 failed")
	}
	deps.lookupHost = func(_ context.Context, host string) ([]string, error) {
		if host == "www.baidu.com" {
			return nil, &net.DNSError{IsNotFound: true, Name: host, Server: "192.0.2.53", Err: "private DNS details"}
		}
		return []string{"198.51.100.1"}, nil
	}
	deps.dialContext = func(_ context.Context, _, address string) (net.Conn, error) {
		if address != "api.openai.com:443" {
			t.Errorf("attempted TCP after failed DNS: %s", address)
		}
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}
	report := networkDiagnosticsWithDeps(context.Background(), config.TrafficBackendCiscoStatic, monitor.PresenceUnknown, 0, deps)
	for _, want := range []string{"本机网卡：成功", "本机 IPv4 默认路由：失败 [error]", "www.baidu.com：DNS 失败 [dns_not_found]；TCP443 未执行 [dns_failed]", "api.openai.com：DNS 成功；TCP443 失败 [connection_refused]"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	for _, forbidden := range []string{"TUN AnyConnectSplitTun", "192.0.2.254", "192.0.2.53", "private"} {
		if strings.Contains(report, forbidden) {
			t.Errorf("report unexpectedly contains %q:\n%s", forbidden, report)
		}
	}
}

func TestNetworkDiagnosticsTUNRequiresUpAndNonLoopbackAddress(t *testing.T) {
	for _, tc := range []struct {
		name       string
		interfaces []net.Interface
		addrs      []net.Addr
		addrErr    error
		want       string
	}{
		{name: "missing", want: "[tun_missing]"},
		{name: "down", interfaces: []net.Interface{{Name: "AnyConnectSplitTun"}}, addrs: []net.Addr{&net.IPAddr{IP: net.ParseIP("172.19.0.1")}}, want: "[tun_down]"},
		{name: "loopback address", interfaces: []net.Interface{{Name: "AnyConnectSplitTun", Flags: net.FlagUp}}, addrs: []net.Addr{&net.IPAddr{IP: net.ParseIP("127.0.0.1")}}, want: "[tun_no_address]"},
		{name: "unspecified address", interfaces: []net.Interface{{Name: "AnyConnectSplitTun", Flags: net.FlagUp}}, addrs: []net.Addr{&net.IPAddr{IP: net.ParseIP("0.0.0.0")}}, want: "[tun_no_address]"},
		{name: "loopback interface", interfaces: []net.Interface{{Name: "AnyConnectSplitTun", Flags: net.FlagUp | net.FlagLoopback}}, addrs: []net.Addr{&net.IPAddr{IP: net.ParseIP("172.19.0.1")}}, want: "[tun_no_address]"},
		{name: "address query failed", interfaces: []net.Interface{{Name: "AnyConnectSplitTun", Flags: net.FlagUp}}, addrErr: errors.New("private local address"), want: "[address_query_error]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps := isolatedNetworkDiagnosticsDeps()
			deps.interfaces = func() ([]net.Interface, error) { return tc.interfaces, nil }
			deps.interfaceAddrs = func(net.Interface) ([]net.Addr, error) { return tc.addrs, tc.addrErr }
			report := networkDiagnosticsWithDeps(context.Background(), config.TrafficBackendOpenTun, monitor.PresenceConnected, 0, deps)
			if !strings.Contains(report, tc.want) || !strings.Contains(report, "api.openai.com：DNS 成功；TCP443 成功") {
				t.Fatalf("TUN failure was misreported or hid independent target success:\n%s", report)
			}
		})
	}
}

func TestNetworkDiagnosticsCancelledContextCallsNoDependencies(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := func() { t.Error("cancelled diagnostic called a dependency") }
	deps := networkDiagnosticsDeps{
		interfaces:     func() ([]net.Interface, error) { called(); return nil, nil },
		interfaceAddrs: func(net.Interface) ([]net.Addr, error) { called(); return nil, nil },
		defaultRoute:   func(context.Context) (monitor.DefaultRoute, error) { called(); return monitor.DefaultRoute{}, nil },
		lookupHost:     func(context.Context, string) ([]string, error) { called(); return nil, nil },
		dialContext:    func(context.Context, string, string) (net.Conn, error) { called(); return nil, nil },
		timeout:        time.Second,
	}
	report := networkDiagnosticsWithDeps(ctx, config.TrafficBackendOpenTun, monitor.PresenceDisconnected, 0, deps)
	if strings.Count(report, "cancelled") != 7 {
		t.Fatalf("cancellation was not preserved for all layers:\n%s", report)
	}
}

func TestNetworkDiagnosticsCancelsBlockedTCPAndKeepsCompletedDNS(t *testing.T) {
	deps := isolatedNetworkDiagnosticsDeps()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 2)
	deps.dialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan string, 1)
	go func() {
		done <- networkDiagnosticsWithDeps(ctx, config.TrafficBackendCiscoStatic, monitor.PresenceConnected, 0, deps)
	}()
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("isolated probes did not start")
		}
	}
	cancel()
	select {
	case report := <-done:
		if strings.Count(report, "DNS 成功；TCP443 失败 [cancelled]") != 2 {
			t.Fatalf("completed DNS results lost after cancellation:\n%s", report)
		}
	case <-time.After(time.Second):
		t.Fatal("diagnostics ignored cancellation")
	}
}

func TestNetworkDiagnosticsTargetsOwnTimeoutsAndRouteFailureDoesNotBlockThem(t *testing.T) {
	deps := isolatedNetworkDiagnosticsDeps()
	deps.timeout = 30 * time.Millisecond
	deps.defaultRoute = func(ctx context.Context) (monitor.DefaultRoute, error) {
		<-ctx.Done()
		return monitor.DefaultRoute{}, ctx.Err()
	}
	var successCalls atomic.Int32
	deps.lookupHost = func(ctx context.Context, host string) ([]string, error) {
		if host == "www.baidu.com" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		successCalls.Add(1)
		return []string{"198.51.100.1"}, nil
	}
	started := time.Now()
	report := networkDiagnosticsWithDeps(context.Background(), config.TrafficBackendCiscoStatic, monitor.PresenceUnknown, 0, deps)
	if time.Since(started) > time.Second {
		t.Fatal("diagnostic exceeded bounded isolated timeouts")
	}
	for _, want := range []string{"默认路由：失败 [timeout]", "www.baidu.com：DNS 失败 [timeout]", "api.openai.com：DNS 成功；TCP443 成功"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	if successCalls.Load() != 1 {
		t.Fatal("route or other host failure prevented independent target probe")
	}
}

func TestNetworkDiagnosticsLocalFailuresDoNotHideTargetResults(t *testing.T) {
	deps := isolatedNetworkDiagnosticsDeps()
	deps.interfaces = func() ([]net.Interface, error) { return nil, errors.New("private adapter detail") }
	deps.defaultRoute = func(context.Context) (monitor.DefaultRoute, error) { return monitor.DefaultRoute{}, nil }
	deps.lookupHost = func(context.Context, string) ([]string, error) { return nil, nil }
	deps.dialContext = func(context.Context, string, string) (net.Conn, error) {
		t.Error("dialed without DNS addresses")
		return nil, nil
	}
	report := networkDiagnosticsWithDeps(context.Background(), config.TrafficBackendOpenTun, monitor.PresenceUnknown, 0, deps)
	for _, want := range []string{"本机网卡：失败 [error]", "TUN AnyConnectSplitTun：未检查 [interface_query_failed]", "默认路由：失败 [invalid_interface_index]", "www.baidu.com：DNS 失败 [dns_no_addresses]", "api.openai.com：DNS 失败 [dns_no_addresses]"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
}

func TestNetworkDiagnosticFailureClasses(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.Canceled, "cancelled"},
		{context.DeadlineExceeded, "timeout"},
		{&net.DNSError{IsTimeout: true}, "timeout"},
		{&net.DNSError{IsNotFound: true}, "dns_not_found"},
		{&net.DNSError{IsTemporary: true}, "dns_error"},
		{syscall.ECONNREFUSED, "connection_refused"},
		{syscall.ENETUNREACH, "network_unreachable"},
		{syscall.EHOSTUNREACH, "network_unreachable"},
		{errors.New("private details"), "error"},
	} {
		if got := networkDiagnosticFailure(context.Background(), tc.err); got != tc.want {
			t.Errorf("failure class = %q, want %q", got, tc.want)
		}
	}
}
