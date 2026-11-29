package main

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/monitor"
	"github.com/user/anyconnect-split/internal/route"
	"github.com/user/anyconnect-split/internal/tray"
	"github.com/user/anyconnect-split/internal/ui"
)

// 这组测试是“把路由应用从 main() 搬出来”的直接收益：以前这段逻辑只能靠真实
// 连接验证，现在可以用假后端断言“部分失败要变降级”“取消要及时返回”这类行为。

type fakeTray struct {
	busy         []string
	active       []int
	staticFall   []int
	tunActive    int
	connectionSt []string
}

func (f *fakeTray) SetStatusBusy(message string) { f.busy = append(f.busy, message) }
func (f *fakeTray) SetStatusActive(count int)    { f.active = append(f.active, count) }
func (f *fakeTray) SetStatusStaticFallback(count int) {
	f.staticFall = append(f.staticFall, count)
}
func (f *fakeTray) SetStatusTunActive() { f.tunActive++ }
func (f *fakeTray) SetConnectionState(state, phase, errorCode, action string) {
	f.connectionSt = append(f.connectionSt, state+"/"+phase)
}

type fakeRoutes struct {
	mu           sync.Mutex
	vpnTarget    [][2]any
	applied      int
	appliedVPN   int
	addCalls     int
	addCIDRs     []string
	addErrors    int
	vpnCIDRs     []string
	vpnErrors    int
	removeCalls  int
	removeErrors int
}

func (f *fakeRoutes) SetVPNRouteTarget(gateway string, interfaceIndex int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vpnTarget = append(f.vpnTarget, [2]any{gateway, interfaceIndex})
}
func (f *fakeRoutes) HasAppliedRoutes() bool    { return f.applied > 0 }
func (f *fakeRoutes) HasAppliedVPNRoutes() bool { return f.appliedVPN > 0 }
func (f *fakeRoutes) GetAppliedRouteCount() int { return f.applied }
func (f *fakeRoutes) GetAppliedVPNRouteCount() int {
	return f.appliedVPN
}
func (f *fakeRoutes) AddRoutesContext(_ context.Context, cidrs []string, _ route.ProgressFunc) (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addCalls++
	f.addCIDRs = append([]string(nil), cidrs...)
	f.applied += len(cidrs) - f.addErrors
	return len(cidrs) - f.addErrors, f.addErrors
}
func (f *fakeRoutes) AddVPNRoutesContext(_ context.Context, cidrs []string, _ route.ProgressFunc) (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vpnCIDRs = append([]string(nil), cidrs...)
	f.appliedVPN += len(cidrs) - f.vpnErrors
	return len(cidrs) - f.vpnErrors, f.vpnErrors
}
func (f *fakeRoutes) RemoveAllRoutesContext(context.Context, route.ProgressFunc) (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeCalls++
	return f.applied + f.appliedVPN, f.removeErrors
}

type fakeTun struct {
	refreshed   int
	refreshErr  error
	lastDirect  []string
	lastProtect []string
	active      bool
}

func (f *fakeTun) Active() bool { return f.active }
func (f *fakeTun) Refresh(_ context.Context, direct, protected []string, _ bool) error {
	f.refreshed++
	f.lastDirect, f.lastProtect = direct, protected
	return f.refreshErr
}

type fakeMonitor struct {
	states []monitor.VPNState
}

func (f *fakeMonitor) SetState(state monitor.VPNState) { f.states = append(f.states, state) }

// applierHarness 记录回调次数，避免每个用例重复搭骨架。
type applierHarness struct {
	tray      *fakeTray
	routes    *fakeRoutes
	tun       *fakeTun
	monitor   *fakeMonitor
	failures  []string
	failCount []int
	completed int
	progress  int
	cfg       *config.Config
	backend   string
	canceled  bool
}

func newHarness(t *testing.T) *applierHarness {
	t.Helper()
	return &applierHarness{
		tray:    &fakeTray{},
		routes:  &fakeRoutes{},
		tun:     &fakeTun{},
		monitor: &fakeMonitor{},
		cfg: &config.Config{
			SplitTunnelEnabled: true,
			OriginalGateway:    "192.168.1.1",
			SplitMode:          config.SplitModeDomesticDirect,
			TrafficBackend:     config.TrafficBackendOpenTun,
			RouteEntryLimit:    2000,
		},
		backend: config.TrafficBackendOpenTun,
	}
}

func (h *applierHarness) applier() *routeApplier {
	return newRouteApplier(routeApplierDeps{
		Mu:      &sync.Mutex{},
		Backend: func() string { return h.backend },
		Config:  func() *config.Config { return h.cfg },
		Connection: func() activeConnection {
			return activeConnection{Site: ui.Site{Name: "隔离测试线路", Server: "https://example.invalid"}}
		},
		RouteOpsCtx: func() context.Context {
			if h.canceled {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			}
			return context.Background()
		},
		Tray:     h.tray,
		Monitor:  h.monitor,
		Routes:   h.routes,
		Tun:      h.tun,
		Progress: func(context.Context, int, int, string, string) { h.progress++ },
		ReportFailure: func(_ context.Context, message string, count int) {
			h.failures = append(h.failures, message)
			h.failCount = append(h.failCount, count)
		},
		Complete: func(context.Context) { h.completed++ },
		TunRules: func(context.Context, ui.Site, bool) ([]string, []string, error) {
			return []string{"10.0.0.0/8"}, []string{"198.51.100.1/32"}, nil
		},
		StaticRules: func(bool) ([]string, error) { return []string{"10.0.0.0/8"}, nil },
		ProtectedCIDRs: func(ui.Site) []string {
			return []string{"198.51.100.1/32"}
		},
		ProtectedIPs: func(ui.Site) []net.IP { return []net.IP{net.ParseIP("198.51.100.1")} },
		VPNRoute: func() (monitor.DefaultRoute, error) {
			return monitor.DefaultRoute{Gateway: "10.26.0.1", InterfaceIndex: 9}, nil
		},
	})
}

// TUN 后端：只刷新规则文件，不碰路由表。
func TestRouteApplierTunRefreshesRulesAndNeverWritesRoutes(t *testing.T) {
	h := newHarness(t)
	h.backend = config.TrafficBackendOpenTun
	h.applier().apply(true)

	if h.tun.refreshed != 1 {
		t.Fatalf("TUN refresh calls = %d, want 1", h.tun.refreshed)
	}
	if h.routes.addCalls != 0 || h.routes.removeCalls != 0 {
		t.Fatalf("TUN backend must not touch the route table (add=%d remove=%d)", h.routes.addCalls, h.routes.removeCalls)
	}
	if h.tray.tunActive != 1 || h.completed != 1 {
		t.Fatalf("tunActive=%d completed=%d, want 1/1", h.tray.tunActive, h.completed)
	}
	if len(h.monitor.states) == 0 || h.monitor.states[len(h.monitor.states)-1] != monitor.StateActive {
		t.Fatalf("monitor states = %v, want to end at active", h.monitor.states)
	}
}

// 静态后端 + 国内直连：先写直连旁路，再把白名单指到 VPN，全部成功才置 active。
func TestRouteApplierDomesticDirectStaticSplitsBypassAndWhitelist(t *testing.T) {
	h := newHarness(t)
	h.backend = config.TrafficBackendCiscoStatic
	h.cfg.TrafficBackend = config.TrafficBackendCiscoStatic
	h.cfg.ForeignCIDRs = []string{"203.0.113.0/24"}
	h.applier().apply(false)

	if len(h.routes.vpnTarget) != 1 {
		t.Fatalf("VPN route target calls = %d, want 1", len(h.routes.vpnTarget))
	}
	if got := h.routes.addCIDRs; len(got) != 3 || got[0] != "0.0.0.0/1" || got[1] != "128.0.0.0/1" {
		t.Fatalf("bypass CIDRs = %v, want the two /1 routes plus the protected /32", got)
	}
	if len(h.routes.vpnCIDRs) == 0 || h.routes.vpnCIDRs[0] != "203.0.113.0/24" {
		t.Fatalf("whitelist CIDRs = %v, want the configured foreign CIDR", h.routes.vpnCIDRs)
	}
	if h.completed != 1 || len(h.failures) != 0 {
		t.Fatalf("completed=%d failures=%v, want a clean completion", h.completed, h.failures)
	}
}

// 只要有一条路由没写进去，就必须报降级，并且带上失败条数。
func TestRouteApplierDomesticDirectReportsPartialFailure(t *testing.T) {
	h := newHarness(t)
	h.backend = config.TrafficBackendCiscoStatic
	h.cfg.ForeignCIDRs = []string{"203.0.113.0/24"}
	h.routes.vpnErrors = 2
	h.applier().apply(false)

	if len(h.failures) != 1 || h.failures[0] != "分流路由部分写入失败" {
		t.Fatalf("failures = %v, want a partial-route failure", h.failures)
	}
	if h.failCount[0] != 2 {
		t.Fatalf("failure count = %d, want 2", h.failCount[0])
	}
	if h.completed != 0 {
		t.Fatal("partial failure must not be reported as a completed connection")
	}
}

// 排队的 Connected 事件可能在连接被取消之后才到：没有后端就直接返回。
func TestRouteApplierIgnoresEventAfterCancel(t *testing.T) {
	h := newHarness(t)
	h.backend = ""
	h.applier().apply(true)
	if h.tun.refreshed != 0 || h.routes.addCalls != 0 || h.completed != 0 {
		t.Fatalf("cancelled event still applied routes: tun=%d add=%d completed=%d", h.tun.refreshed, h.routes.addCalls, h.completed)
	}

	h2 := newHarness(t)
	h2.backend = config.TrafficBackendOpenTun
	h2.canceled = true
	h2.applier().apply(true)
	if h2.tun.refreshed != 0 || h2.completed != 0 {
		t.Fatalf("cancelled context still refreshed rules: tun=%d completed=%d", h2.tun.refreshed, h2.completed)
	}
}

// TUN 刷新失败要报“降级”，而不是继续往下走。
func TestRouteApplierTunRefreshFailureReported(t *testing.T) {
	h := newHarness(t)
	h.tun.refreshErr = errors.New("sing-box refresh failed")
	h.applier().apply(true)

	if len(h.failures) != 1 || h.failures[0] != "TUN 分流刷新失败" {
		t.Fatalf("failures = %v, want the TUN refresh failure", h.failures)
	}
	if h.completed != 0 {
		t.Fatal("failed refresh must not complete the connection")
	}
}

// 静态后端 + 国内直连 + TUN 已经生效时，要把“待保存的白名单已生效”通知出去。
func TestRouteApplierNotifiesWhitelistAppliedOnTun(t *testing.T) {
	h := newHarness(t)
	h.tun.active = true
	applied := 0
	a := h.applier()
	a.deps.WhitelistApplied = func() { applied++ }
	a.apply(false)

	if applied != 1 {
		t.Fatalf("whitelist applied callback = %d, want 1", applied)
	}
}

// 上次只写进去一部分（route_partial）时不能复用已有路由，必须重建。
func TestRouteApplierAppliedRoutesReusable(t *testing.T) {
	h := newHarness(t)
	a := h.applier()
	a.deps.TraySnapshot = func() tray.Status { return tray.Status{ErrorCode: "route_partial"} }
	if a.appliedRoutesReusable() {
		t.Fatal("route_partial must not be treated as a healthy state")
	}
	a.deps.TraySnapshot = func() tray.Status { return tray.Status{} }
	if !a.appliedRoutesReusable() {
		t.Fatal("a clean status must allow reusing the applied routes")
	}
	a.deps.TraySnapshot = nil
	if !a.appliedRoutesReusable() {
		t.Fatal("without a snapshot the applied routes must be trusted")
	}
}

// “配置要 TUN、实际退回 Cisco 静态”要显示成静态回退，并且要能区分。
func TestRouteApplierStaticFallbackDetection(t *testing.T) {
	h := newHarness(t)
	h.backend = config.TrafficBackendCiscoStatic
	h.cfg.TrafficBackend = config.TrafficBackendAuto
	if !h.applier().staticFallback() {
		t.Fatal("auto backend falling back to Cisco must be reported as a static fallback")
	}
	h.cfg.TrafficBackend = config.TrafficBackendCiscoStatic
	if h.applier().staticFallback() {
		t.Fatal("an explicitly configured Cisco backend is not a fallback")
	}
}
