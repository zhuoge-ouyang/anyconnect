package netwatch

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/monitor"
)

func startLoop(t *testing.T, w *Watcher) *Watcher {
	t.Helper()
	go w.loop()
	t.Cleanup(w.Stop)
	return w
}

func TestDebounceCoalescesBurstIntoOneCallback(t *testing.T) {
	got := make(chan string, 8)
	w := startLoop(t, New(Options{
		Debounce: 40 * time.Millisecond,
		OnChange: func(reason string) { got <- reason },
	}))

	for i := 0; i < 5; i++ {
		w.notify("route")
	}
	select {
	case reason := <-got:
		if reason != "route" {
			t.Fatalf("callback reason = %q, want route", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("debounced callback did not fire")
	}
	select {
	case reason := <-got:
		t.Fatalf("burst produced a second callback: %q", reason)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestResumeWinsOverRouteEventsInTheSameWindow(t *testing.T) {
	got := make(chan string, 8)
	w := startLoop(t, New(Options{
		Debounce: 40 * time.Millisecond,
		OnChange: func(reason string) { got <- reason },
	}))

	w.notify("route")
	w.notify("resume")
	w.notify("route")
	select {
	case reason := <-got:
		if reason != "resume" {
			t.Fatalf("callback reason = %q, want resume to dominate the batch", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("debounced callback did not fire")
	}
}

func TestSeparateBurstsProduceSeparateCallbacks(t *testing.T) {
	got := make(chan string, 8)
	w := startLoop(t, New(Options{
		Debounce: 30 * time.Millisecond,
		OnChange: func(reason string) { got <- reason },
	}))

	w.notify("route")
	if reason := <-got; reason != "route" {
		t.Fatalf("first callback = %q", reason)
	}
	w.notify("resume")
	select {
	case reason := <-got:
		if reason != "resume" {
			t.Fatalf("second callback = %q, want resume", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second burst did not fire")
	}
}

// 一次连接要写上百条路由，每条都会触发一次通知。队列满时逐条记日志实测能刷
// 四千多行，把真正有用的日志埋掉；现在每次溢出只记一行，队列恢复正常后再重置。
func TestNotifyLogsQueueOverflowOncePerBurst(t *testing.T) {
	w := New(Options{Debounce: time.Hour, OnChange: func(string) {}})
	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(previous) })

	// 一个事件都还没被 loop 消费，塞满队列后继续 notify 全部走 default 分支。
	for i := 0; i < cap(w.events)+5; i++ {
		w.notify("route")
	}
	if got := strings.Count(logged.String(), "debounce queue is full"); got != 1 {
		t.Fatalf("queue-overflow log lines = %d, want 1 (got %q)", got, logged.String())
	}
	// 队列排空之后再溢出，允许再记一次。
	drained := 0
	for {
		select {
		case <-w.events:
			drained++
			continue
		default:
		}
		break
	}
	if drained == 0 {
		t.Fatal("queue was never filled")
	}
	w.notify("route")
	w.dropLogged.Store(false)
	for i := 0; i < cap(w.events)+5; i++ {
		w.notify("route")
	}
	if got := strings.Count(logged.String(), "debounce queue is full"); got != 2 {
		t.Fatalf("queue-overflow log lines = %d, want 2 after a new burst (got %q)", got, logged.String())
	}
}

func TestNotifyAfterStopIsIgnored(t *testing.T) {
	got := make(chan string, 4)
	w := New(Options{Debounce: 20 * time.Millisecond, OnChange: func(reason string) { got <- reason }})
	go w.loop()
	w.Stop()

	w.notify("route")
	select {
	case reason := <-got:
		t.Fatalf("stopped watcher emitted %q", reason)
	case <-time.After(120 * time.Millisecond):
	}
	// Stop 必须可以重复调用。
	w.Stop()
}

func TestStartRegistersRouteNotifications(t *testing.T) {
	w := New(Options{Debounce: time.Second, OnChange: func(string) {}})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	if w.routeHandle == 0 {
		t.Fatal("route change notifications were not registered")
	}
	t.Logf("route handle=%v power handle=%v", w.routeHandle, w.powerHandle)
	if w.powerHandle == 0 {
		t.Log("suspend/resume registration is unavailable on this host; route notifications still work")
	}
	// 重复 Start 不应重复注册。
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	if !w.started.Load() {
		t.Fatal("watcher did not record that it started")
	}
}

// 临时路由用 TEST-NET-2 文档地址，不会和真实流量冲突；无论成败都会删掉。
const (
	liveRoutePrefix  = "198.51.100.0"
	liveRouteMask    = "255.255.255.0"
	liveRouteComment = "netwatch live check"
)

func runRouteCommand(args ...string) error {
	cmd := exec.Command("route", args...)
	return cmd.Run()
}

func addLiveRoute(t *testing.T) {
	t.Helper()
	route, err := monitor.GetUplinkDefaultRouteContext(t.Context())
	if err != nil {
		t.Skipf("no uplink default route to anchor the temporary route: %v", err)
	}
	_ = runRouteCommand("delete", liveRoutePrefix)
	if err := runRouteCommand("add", liveRoutePrefix, "mask", liveRouteMask, route.Gateway, "metric", "9999"); err != nil {
		t.Skipf("cannot add a temporary route (needs an elevated shell): %v", err)
	}
	t.Cleanup(func() { _ = runRouteCommand("delete", liveRoutePrefix) })
}

// TestLiveRouteChangeNotification 真正加/删一条路由，验证 Windows 通知链路和去抖。
// 只在显式设置 ANYCONNECT_LIVE_ROUTE_CHECK=1 时运行，并且会立即删除临时路由。
func TestLiveRouteChangeNotification(t *testing.T) {
	if os.Getenv("ANYCONNECT_LIVE_ROUTE_CHECK") != "1" {
		t.Skip("set ANYCONNECT_LIVE_ROUTE_CHECK=1 to verify route notifications against the real table")
	}
	events := make(chan string, 4)
	w := New(Options{Debounce: 300 * time.Millisecond, OnChange: func(reason string) { events <- reason }})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	addLiveRoute(t)
	select {
	case reason := <-events:
		if reason != "route" {
			t.Fatalf("notification reason = %q, want route", reason)
		}
		t.Log("route change notification received")
	case <-time.After(10 * time.Second):
		t.Fatal("no route change notification arrived")
	}
	// 删除临时路由同样会产生一次通知，确认链路持续可用。
	_ = runRouteCommand("delete", liveRoutePrefix)
	select {
	case <-events:
	case <-time.After(10 * time.Second):
		t.Fatal("no notification for the route removal")
	}
}
