package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/monitor"
	"github.com/user/anyconnect-split/internal/route"
	"github.com/user/anyconnect-split/internal/tun"
	"github.com/user/anyconnect-split/internal/ui"
)

// 连接/断开编排从 main() 搬出来之后可以这样测：假 TUN、假托盘、假路由表，
// 断言“TUN 失败要不要退回 Cisco”“断开清理失败要报错”“没凭据就别自动重试”。

type fakeConnectTun struct {
	ispSet        *tun.ISPProxyOptions
	ispErr        error
	startCalls    int
	startErr      error
	startOptions  tun.StartOptions
	stopCalls     int
	stopErr       error
	onProgressHit int
}

func (f *fakeConnectTun) SetISPProxy(proxy *tun.ISPProxyOptions) error {
	f.ispSet = proxy
	return f.ispErr
}
func (f *fakeConnectTun) Start(_ context.Context, start tun.StartOptions) error {
	f.startCalls++
	f.startOptions = start
	if f.startErr != nil {
		return f.startErr
	}
	if start.OnProgress != nil {
		f.onProgressHit++
		start.OnProgress(1, 40, "连接隧道", "正在建立隧道")
	}
	return nil
}
func (f *fakeConnectTun) Stop() error {
	f.stopCalls++
	return f.stopErr
}

type fakeConnectTray struct {
	busy    []string
	states  []string
	errors  []string
	idle    int
	current []string
	cleared int
}

func (f *fakeConnectTray) SetStatusBusy(message string) { f.busy = append(f.busy, message) }
func (f *fakeConnectTray) SetStatusIdle()               { f.idle++ }
func (f *fakeConnectTray) SetStatusError(message string) {
	f.errors = append(f.errors, message)
}
func (f *fakeConnectTray) SetConnectionState(state, phase, errorCode, action string) {
	f.states = append(f.states, state+"/"+phase)
}
func (f *fakeConnectTray) SetCurrentSite(site string) { f.current = append(f.current, site) }
func (f *fakeConnectTray) ClearCurrentSite()          { f.cleared++ }

type fakeConnectMonitor struct {
	mu     sync.Mutex
	states []monitor.VPNState
}

func (f *fakeConnectMonitor) SetState(state monitor.VPNState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states = append(f.states, state)
}
func (f *fakeConnectMonitor) State() monitor.VPNState {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.states) == 0 {
		return monitor.StateIdle
	}
	return f.states[len(f.states)-1]
}

type fakeRouteCleaner struct {
	removeCalls  int
	removeErrors int
}

func (f *fakeRouteCleaner) RemoveAllRoutesContext(context.Context, route.ProgressFunc) (int, int) {
	f.removeCalls++
	return 3, f.removeErrors
}

type connectHarness struct {
	tun      *fakeConnectTun
	tray     *fakeConnectTray
	mon      *fakeConnectMonitor
	routes   *fakeRouteCleaner
	cfg      *config.Config
	backend  string
	state    *connectionRuntime
	recov    *recoveryControl
	autoRec  atomic.Bool
	suppres  atomic.Bool
	busy     atomic.Bool
	modeMu   sync.Mutex
	progress int
	failures []error
}

func newConnectHarness(t *testing.T) *connectHarness {
	t.Helper()
	return &connectHarness{
		tun:    &fakeConnectTun{},
		tray:   &fakeConnectTray{},
		mon:    &fakeConnectMonitor{},
		routes: &fakeRouteCleaner{},
		cfg: &config.Config{
			TrafficBackend:     config.TrafficBackendOpenTun,
			SplitTunnelEnabled: true,
			SplitMode:          config.SplitModeDomesticDirect,
			RouteEntryLimit:    2000,
		},
		state: &connectionRuntime{},
		recov: &recoveryControl{},
	}
}

func (h *connectHarness) flow() *connectFlow {
	var once sync.Once
	f := newConnectFlow(connectFlowDeps{
		Config:            func() *config.Config { return h.cfg },
		Tray:              h.tray,
		Monitor:           h.mon,
		Tun:               h.tun,
		Routes:            h.routes,
		Backend:           func() string { return h.backend },
		SetBackend:        func(backend string) { h.backend = backend },
		RefreshLocalRoute: func(context.Context) error { return nil },
		ISPProxy:          func(ui.Site) (*tun.ISPProxyOptions, error) { return nil, nil },
		Progress: func(context.Context, int, int, string, string) {
			once.Do(func() {})
			h.progress++
		},
		ReportFailure:        func(_ context.Context, err error) { h.failures = append(h.failures, err) },
		CleanupProgress:      func(int, int) {},
		VPNCLIPath:           "",
		RouteOpsCtx:          func() context.Context { return context.Background() },
		CancelRouteOps:       func() {},
		ResetRouteOps:        func() {},
		ResetRouteOpsCtx:     func(context.Context) {},
		CacheServerIPs:       func(ui.Site) []net.IP { return nil },
		ProtectedIPs:         func(ui.Site) []net.IP { return nil },
		ConnectionState:      h.state,
		Recovery:             h.recov,
		AutoRecoveryRunning:  &h.autoRec,
		SuppressVPNDetection: &h.suppres,
		ManualConnectionBusy: &h.busy,
		ModeSwitchMu:         &h.modeMu,
		Publish:              func() {},
	})
	f.deps.TunRules = f.tunDirectCIDRsForSite
	f.deps.ProtectedCIDRs = f.protectedServerCIDRs
	return f
}

// 正常路径：TUN 启动成功就选 TUN，并把后端记下来。
func TestConnectFlowStartsTunAndRecordsBackend(t *testing.T) {
	h := newConnectHarness(t)
	backend, err := h.flow().connect(context.Background(), ui.Site{Name: "隔离线路", Server: "https://example.invalid"}, "u", "p")
	if err != nil {
		t.Fatal(err)
	}
	if backend != config.TrafficBackendOpenTun || h.backend != config.TrafficBackendOpenTun {
		t.Fatalf("backend = %q / active %q, want openconnect_tun", backend, h.backend)
	}
	if h.tun.startCalls != 1 || h.tun.onProgressHit != 1 {
		t.Fatalf("start calls = %d, progress = %d", h.tun.startCalls, h.tun.onProgressHit)
	}
	if h.tun.startOptions.SplitEnabled != true {
		t.Fatal("split enabled was not passed to the TUN session")
	}
}

// 配置写死 cisco_static 时不能退回 TUN；TUN 失败要直接报错。
func TestConnectFlowExplicitCiscoSkipsTun(t *testing.T) {
	h := newConnectHarness(t)
	h.cfg.TrafficBackend = config.TrafficBackendCiscoStatic
	// 没有 vpncli 路径时，Cisco 分支应该立刻报“找不到 vpncli”，而不是去跑 TUN。
	if _, err := h.flow().connect(context.Background(), ui.Site{Server: "https://example.invalid"}, "u", "p"); err == nil {
		t.Fatal("connect() succeeded without vpncli, want an error")
	}
	if h.tun.startCalls != 0 {
		t.Fatalf("TUN started %d times with cisco_static configured, want 0", h.tun.startCalls)
	}
}

// auto 模式下 TUN 失败、又没有 vpncli：应该报错并说明找不到 vpncli。
func TestConnectFlowAutoFallsBackToCiscoWithoutVPNCLI(t *testing.T) {
	h := newConnectHarness(t)
	h.cfg.TrafficBackend = config.TrafficBackendAuto
	h.tun.startErr = errors.New("tun start failed")
	_, err := h.flow().connect(context.Background(), ui.Site{Server: "https://example.invalid"}, "u", "p")
	if err == nil || !contains(err.Error(), "vpncli.exe not found") {
		t.Fatalf("err = %v, want the missing-vpncli error", err)
	}
	if h.tun.stopCalls == 0 {
		t.Fatal("a failed TUN start must be stopped before falling back")
	}
}

// 服务器拒绝登录：要作废内存里的旧密码并标记“需要重新登录”，而且不能退回 Cisco
// 再拿同一个密码试一次。
func TestConnectFlowAuthenticationFailureRejectsSessionCredential(t *testing.T) {
	h := newConnectHarness(t)
	h.cfg.TrafficBackend = config.TrafficBackendAuto
	site := ui.Site{Name: "隔离线路", Server: "https://example.invalid"}
	h.state.Set(site, "user", "old-pass")
	h.tun.startErr = fmt.Errorf("wrapped: %w", tun.ErrOpenConnectAuthentication)

	_, err := h.flow().connect(context.Background(), site, "user", "old-pass")
	if !errors.Is(err, tun.ErrOpenConnectAuthentication) {
		t.Fatalf("err = %v, want the authentication failure (no Cisco fallback)", err)
	}
	state := h.state.Snapshot()
	if !state.LoginRequired || state.Password != "" {
		t.Fatalf("session state = %+v, want the rejected password dropped", state)
	}
	if state.Username != "user" || state.Site != site {
		t.Fatalf("session state = %+v, want site and username kept for the login dialog", state)
	}
}

// 认证以外的失败（超时、网络）不能作废密码，否则一次网络抖动就要用户重输密码。
func TestConnectFlowNonAuthenticationFailureKeepsSessionCredential(t *testing.T) {
	h := newConnectHarness(t)
	site := ui.Site{Name: "隔离线路", Server: "https://example.invalid"}
	h.state.Set(site, "user", "pass")
	h.tun.startErr = errors.New("OpenConnect exited before VPN interface became available")

	if _, err := h.flow().connect(context.Background(), site, "user", "pass"); err == nil {
		t.Fatal("connect() succeeded, want the start error")
	}
	if state := h.state.Snapshot(); state.LoginRequired || state.Password != "pass" {
		t.Fatalf("session state = %+v, want the credential kept", state)
	}
}

// connectFinalSite 要把会话凭据记下来，并把状态推到已连接。
func TestConnectFinalSiteRecordsSessionState(t *testing.T) {
	h := newConnectHarness(t)
	site := ui.Site{Name: "隔离线路", Server: "https://example.invalid"}
	if err := h.flow().connectFinalSite(context.Background(), site, "user", "pass", "test"); err != nil {
		t.Fatal(err)
	}
	active := h.state.Snapshot()
	if active.Site.Server != site.Server || active.Username != "user" || active.Password != "pass" {
		t.Fatalf("session state = %+v, want the connected site and credential", active)
	}
	if got := h.mon.State(); got != monitor.StateConnected {
		t.Fatalf("monitor state = %v, want connected", got)
	}
	if len(h.tray.current) != 1 || h.tray.current[0] != site.Name {
		t.Fatalf("tray current site = %v", h.tray.current)
	}
}

// 断开：停 TUN、清路由、把后端和状态复位。
func TestDisconnectStopsTunAndCleansRoutes(t *testing.T) {
	h := newConnectHarness(t)
	h.backend = config.TrafficBackendOpenTun
	if err := h.flow().disconnect(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	if h.tun.stopCalls != 1 || h.routes.removeCalls != 1 {
		t.Fatalf("stop = %d, removeRoutes = %d", h.tun.stopCalls, h.routes.removeCalls)
	}
	if h.backend != "" {
		t.Fatalf("backend = %q, want cleared", h.backend)
	}
	if got := h.mon.State(); got != monitor.StateIdle {
		t.Fatalf("monitor state = %v, want idle", got)
	}
	if h.tray.idle != 1 || h.tray.cleared != 1 {
		t.Fatalf("tray idle = %d cleared = %d", h.tray.idle, h.tray.cleared)
	}
}

// 路由没清干净必须报错，并且把状态显示成“清理未完成”，不能假装断开成功。
func TestDisconnectReportsRouteCleanupFailure(t *testing.T) {
	h := newConnectHarness(t)
	h.routes.removeErrors = 2
	err := h.flow().disconnect(context.Background(), "test")
	if err == nil || !contains(err.Error(), "2 条分流路由未清理") {
		t.Fatalf("err = %v, want the route cleanup failure", err)
	}
	if len(h.tray.errors) == 0 || !contains(h.tray.errors[0], "断开清理未完成") {
		t.Fatalf("tray errors = %v", h.tray.errors)
	}
	// 注意：原实现里“路由没清干净”也会先把托盘置成 idle 再置成 error（历史行为），
	// 这里只断言错误路径，不改变那段语义。
	if len(h.tray.states) == 0 || !contains(h.tray.states[len(h.tray.states)-1], "error/disconnect") {
		t.Fatalf("tray states = %v, want to end in the disconnect error state", h.tray.states)
	}
}

// 自动恢复在没有会话凭据时应该直接放弃，并提示去重新登录。
func TestRecoverSkipsWithoutCredentials(t *testing.T) {
	h := newConnectHarness(t)
	// runDisconnectRecovery 只在“正在清理”状态才真正跑恢复流程。
	h.mon.SetState(monitor.StateCleaning)
	done := make(chan struct{})
	h.flow().recover()
	// recover 会起 goroutine；这里等到出错提示出现或超时。
	go func() {
		for i := 0; i < 200; i++ {
			if len(h.tray.errors) > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		close(done)
	}()
	<-done
	if len(h.tray.errors) == 0 || !contains(h.tray.errors[len(h.tray.errors)-1], "缺少登录信息") {
		t.Fatalf("tray errors = %v, want a missing-credential hint", h.tray.errors)
	}
	if h.tun.startCalls != 0 {
		t.Fatal("recovery attempted a connection without credentials")
	}
}

func contains(haystack, needle string) bool {
	return strings.Contains(haystack, needle)
}
