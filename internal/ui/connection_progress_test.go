package ui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func startTestConnectionProgress(t *testing.T) *ConnectionProgress {
	t.Helper()
	host := os.Getenv("ANYCONNECT_PACKAGED_HOST")
	if host == "" {
		host, _, _ = buildTestHost(t)
	}
	previous := nativeHostPath
	nativeHostPath = func() string { return host }
	t.Cleanup(func() { nativeHostPath = previous })
	started := time.Now()
	p, err := StartConnectionProgress(context.Background(), "隔离测试站点", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Actual native progress window ready in %s", time.Since(started))
	t.Cleanup(func() { _ = p.Finish() })
	return p
}

func TestConnectionProgressCompletionPreservesConnectionContext(t *testing.T) {
	p := startTestConnectionProgress(t)
	p.Update(1, 45, "等待 VPN 连接", "正在等待服务器回应…")
	p.Update(2, 95, "检查分流状态", "正在启用分流…")
	p.Complete()
	data, err := os.ReadFile(p.statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state connectionProgressState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Stage != 2 || state.Progress != 99 || state.Activity == "" || state.SiteName != "隔离测试站点" || state.StartedAt.IsZero() || state.Finished {
		t.Fatalf("Unexpected live state: %+v", state)
	}
	if err := p.FinishAfterCancellation(func() error {
		t.Fatal("Successful completion ran cancellation cleanup")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if p.Context().Err() != nil {
		t.Fatal("Completing the UI cancelled the established connection")
	}
	if p.state.Progress != 100 {
		t.Fatalf("Successful completion progress = %d", p.state.Progress)
	}
	if _, err := os.Stat(p.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Temporary progress files remain: %v", err)
	}
}

func newFileConnectionProgress(t *testing.T) *ConnectionProgress {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	p := &ConnectionProgress{ctx: ctx, cancel: cancel, dir: dir, statePath: filepath.Join(dir, "state.json"), cancelPath: filepath.Join(dir, "cancel.json"), exited: make(chan struct{}), stop: make(chan struct{})}
	p.state = connectionProgressState{Activity: "正在初始化连接", StartedAt: time.Now(), SplitEnabled: true}
	close(p.exited) // No host process is needed to test the status protocol.
	if err := p.writeLocked(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Finish(); cancel() })
	return p
}

func TestConnectionProgressMilestonesHoldUntilRealUpdate(t *testing.T) {
	p := newFileConnectionProgress(t)
	p.Update(0, 10, "检查 IPv6 网关", "IPv4 网关已确认，正在检查 IPv6 网关")
	p.Update(1, 45, "等待 VPN 连接", "等待服务器认证和 VPN 接口配置")
	before, err := os.ReadFile(p.statePath)
	if err != nil {
		t.Fatal(err)
	}
	// More than two UI poll intervals must not create synthetic progress.
	time.Sleep(250 * time.Millisecond)
	after, err := os.ReadFile(p.statePath)
	if err != nil || string(before) != string(after) {
		t.Fatalf("Waiting changed status without an operation event: %s, %v", after, err)
	}
	p.Update(2, 65, "生成 TUN 配置", "VPN 接口已就绪，正在生成 TUN 配置")
	p.UpdateDetail("正在写入路由 25/100...")
	if p.state.Progress != 65 || p.state.Detail != "生成 TUN 配置" || p.state.Activity != "正在写入路由 25/100..." {
		t.Fatalf("Batch activity replaced milestone or short title: %+v", p.state)
	}
	p.Update(1, 35, "准备 Cisco 连接", "现有后端重试，正在等待 Cisco 连接")
	if p.state.Progress != 65 || p.state.Stage != 1 {
		t.Fatalf("Retry moved completed milestones backwards: %+v", p.state)
	}
}

func TestConnectionProgressFailureRetainsMilestoneAndDoesNotCancelVPN(t *testing.T) {
	p := startTestConnectionProgress(t)
	p.Update(2, 85, "检查路由应用", "确认真实路由应用结果")
	retried := make(chan struct{}, 1)
	p.SetRetryAction(func() { retried <- struct{}{} })
	p.Fail("degraded", "routes", "route_apply_failed", "查看日志后重试连接", "部分路由未生效")
	p.UpdateDetail("迟到的清理活动")
	p.Update(1, 90, "迟到的连接更新", "不得覆盖失败")
	p.Complete()
	if p.Context().Err() != nil || p.state.Progress != 85 || p.state.State != "degraded" || p.state.ErrorCode != "route_apply_failed" {
		t.Fatalf("failure lost actual outcome or cancelled VPN: %+v", p.state)
	}
	if p.state.Detail != "部分路由未生效" || p.completed {
		t.Fatal("late updates replaced the failed outcome")
	}
	if err := p.Finish(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.exited:
		t.Fatal("failure window did not remain open for review")
	default:
	}
	if err := os.WriteFile(p.cancelPath, []byte(`{"retry":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Allow the native poll to render the terminal result before its close action.
	time.Sleep(350 * time.Millisecond)
	hwnd := progressTestWindow(p.cmd.Process.Pid)
	if hwnd == 0 {
		t.Fatal("failure window missing")
	}
	dashboardUser32.NewProc("PostMessageW").Call(hwnd, 0x10, 0, 0)
	select {
	case <-retried:
	case <-time.After(3 * time.Second):
		t.Fatal("explicit retry decision not dispatched")
	}
	if p.Context().Err() != nil {
		t.Fatal("reviewing failure cancelled the retained VPN")
	}
}

func TestConnectionProgressFailureDecisionIsConsumedWithoutCallback(t *testing.T) {
	p := startTestConnectionProgress(t)
	p.Update(1, 45, "等待隧道", "正在等待服务器响应")
	called := make(chan struct{}, 1)
	p.SetRetryAction(func() { called <- struct{}{} })
	p.Fail("error", "tunnel", "tunnel_failed", "查看日志后重试", "连接未建立")
	decision := make(chan bool, 1)
	go func() { decision <- p.WaitFailureDecision() }()
	if err := os.WriteFile(p.cancelPath, []byte(`{"retry":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)
	hwnd := progressTestWindow(p.cmd.Process.Pid)
	if hwnd == 0 {
		t.Fatal("failure decision window missing")
	}
	dashboardUser32.NewProc("PostMessageW").Call(hwnd, 0x10, 0, 0)
	select {
	case retry := <-decision:
		if !retry {
			t.Fatal("retry decision lost")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("failure decision blocked")
	}
	if err := p.Finish(); err != nil {
		t.Fatal(err)
	}
	if p.Context().Err() != nil {
		t.Fatal("review close was treated as a cancelled connection")
	}
	select {
	case <-called:
		t.Fatal("synchronous decision also dispatched a callback")
	default:
	}
}

func TestConnectionProgressRequiresSuccessfulOutcomeFor100(t *testing.T) {
	for _, scenario := range []string{"unfinished", "cancelled", "cleanup-failed", "finish-write-failed", "successful"} {
		t.Run(scenario, func(t *testing.T) {
			p := newFileConnectionProgress(t)
			p.Update(2, 95, "检查应用结果", "路由批次已处理，正在检查应用结果")
			if scenario != "unfinished" {
				p.Complete()
			}
			cleanupErr := errors.New("isolated cleanup failure")
			var cleanup func() error
			if scenario == "cancelled" || scenario == "cleanup-failed" {
				if err := os.WriteFile(p.cancelPath, []byte(`{"cancel":true}`), 0600); err != nil {
					t.Fatal(err)
				}
				cleanup = func() error {
					if p.state.Progress == 100 || p.state.Finished {
						t.Error("Completion published before cancellation cleanup")
					}
					if scenario == "cleanup-failed" {
						return cleanupErr
					}
					return nil
				}
			}
			if scenario == "finish-write-failed" {
				if err := os.Mkdir(p.statePath+".tmp", 0700); err != nil {
					t.Fatal(err)
				}
				cleanup = func() error {
					if p.state.Progress == 100 || p.state.Finished {
						t.Error("Failed completion retained 100% during cleanup")
					}
					return cleanupErr
				}
			}
			err := p.FinishAfterCancellation(cleanup)
			if scenario == "successful" {
				if err != nil || p.state.Progress != 100 || p.Context().Err() != nil {
					t.Fatalf("Successful result lost: state=%+v err=%v", p.state, err)
				}
			} else if p.state.Progress >= 100 {
				t.Fatalf("%s reported 100%%: %+v", scenario, p.state)
			}
			if scenario == "cleanup-failed" || scenario == "finish-write-failed" {
				if !errors.Is(err, cleanupErr) {
					t.Fatalf("Cleanup failure lost: %v", err)
				}
			}
		})
	}
}

func TestConnectionProgressCancelledCleanupUpdatesActivityOnly(t *testing.T) {
	p := newFileConnectionProgress(t)
	p.Update(2, 85, "检查 TUN 稳定性", "正在确认 TUN 网卡持续可见")
	p.Cancel()
	p.UpdateDetail("正在清理路由 25/100...")
	data, err := os.ReadFile(p.statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state connectionProgressState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Progress != 85 || state.Activity != "正在清理路由 25/100..." || state.Detail != "检查 TUN 稳定性" || state.Finished {
		t.Fatalf("Cancellation cleanup changed completion or lost activity: %+v", state)
	}
	if err := p.Finish(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Cancellation lost: %v", err)
	}
	p.UpdateDetail("关闭后不能更新")
	if p.state.Progress != 85 || p.state.Activity != state.Activity {
		t.Fatalf("Closed progress accepted activity update: %+v", p.state)
	}
}

func TestConnectionProgressCancelledCleanupWriteFailureIsExplicit(t *testing.T) {
	p := newFileConnectionProgress(t)
	p.Update(2, 85, "检查 TUN 稳定性", "正在确认 TUN 网卡持续可见")
	p.Cancel()
	if err := os.Mkdir(p.statePath+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	p.UpdateDetail("正在断开 VPN...")
	if err := p.Err(); err == nil || errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "写入连接进度失败") || p.state.Progress != 85 {
		t.Fatalf("Cancelled cleanup write error was hidden: state=%+v err=%v", p.state, err)
	}
}

func TestConnectionProgressRejectsInvalidMilestoneState(t *testing.T) {
	for _, value := range []struct {
		stage, percent int
		activity       string
	}{{-1, 0, "check"}, {3, 10, "check"}, {1, -1, "check"}, {2, 100, "check"}, {1, 45, " "}} {
		p := newFileConnectionProgress(t)
		p.Update(value.stage, value.percent, "检查", value.activity)
		if p.Err() == nil || p.Context().Err() == nil || p.state.Progress != 0 {
			t.Fatalf("Invalid status accepted: %+v", value)
		}
	}
}

func TestConnectionProgressNativeCloseCancelsUntilCleanupFinishes(t *testing.T) {
	p := startTestConnectionProgress(t)
	// Send WM_CLOSE only to the newly created progress process's own window.
	deadline := time.Now().Add(5 * time.Second)
	var hwnd uintptr
	for time.Now().Before(deadline) {
		hwnd = progressTestWindow(p.cmd.Process.Pid)
		if hwnd != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if hwnd == 0 {
		t.Fatal("Progress window missing")
	}
	dashboardUser32.NewProc("PostMessageW").Call(hwnd, 0x10, 0, 0)
	select {
	case <-p.Context().Done():
	case <-time.After(3 * time.Second):
		t.Fatal("Window close did not cancel the connection")
	}
	select {
	case <-p.exited:
		t.Fatal("Progress window closed before connection cleanup finished")
	default:
	}
	if err := p.Finish(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Finish error = %v", err)
	}
}

func progressTestWindow(processID int) uintptr {
	var found uintptr
	callback := syscall.NewCallback(func(window, _ uintptr) uintptr {
		var pid uint32
		dashboardGetWindowThreadProcessID.Call(window, uintptr(unsafe.Pointer(&pid)))
		if int(pid) != processID {
			return 1
		}
		caption := make([]uint16, 256)
		dashboardGetWindowText.Call(window, uintptr(unsafe.Pointer(&caption[0])), uintptr(len(caption)))
		if syscall.UTF16ToString(caption) == "正在连接 · 分流守卫" {
			found = window
			return 0
		}
		return 1
	})
	dashboardEnumWindows.Call(callback, 0)
	return found
}

func TestConnectionProgressPendingCancelWinsOverCompletion(t *testing.T) {
	p := startTestConnectionProgress(t)
	if err := os.WriteFile(p.cancelPath, []byte(`{"cancel":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.Finish(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Pending cancellation was lost: %v", err)
	}
}

func TestConnectionProgressPendingCancelCleansBeforeWindowCloses(t *testing.T) {
	p := startTestConnectionProgress(t)
	if err := os.WriteFile(p.cancelPath, []byte(`{"cancel":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	entered := make(chan error, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	finished := make(chan error, 1)
	cleanupCalls := 0
	go func() {
		finished <- p.FinishAfterCancellation(func() error {
			cleanupCalls++
			// Err also takes p.mu, so this verifies the callback can safely use
			// progress status while the owned window is waiting for cleanup.
			entered <- p.Err()
			<-release
			return nil
		})
	}()
	select {
	case err := <-entered:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Cleanup started before cancellation was recorded: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Cancellation cleanup did not start")
	}
	assertProgressStillOpen(t, p)
	// Allow the real host's state poll to run while cleanup is pending.
	time.Sleep(200 * time.Millisecond)
	assertProgressStillOpen(t, p)
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Finish error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Progress window did not close after cleanup")
	}
	if cleanupCalls != 1 {
		t.Fatalf("Cleanup ran %d times", cleanupCalls)
	}
	if _, err := os.Stat(p.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Temporary progress files remain: %v", err)
	}
}

func TestConnectionProgressFinishWriteFailureCleansBeforeWindowCloses(t *testing.T) {
	p := startTestConnectionProgress(t)
	// Block the atomic state write without changing the file the real host reads.
	if err := os.Mkdir(p.statePath+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	cleanupErr := errors.New("isolated cleanup failure")
	cleanupCalls := 0
	err := p.FinishAfterCancellation(func() error {
		cleanupCalls++
		assertProgressStillOpen(t, p)
		if p.Context().Err() == nil || p.Err() == nil {
			t.Error("State write failure did not cancel the operation")
		}
		return cleanupErr
	})
	if !errors.Is(err, cleanupErr) || cleanupCalls != 1 {
		t.Fatalf("Finish error = %v, cleanup calls = %d", err, cleanupCalls)
	}
	if _, err := os.Stat(p.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Temporary progress files remain: %v", err)
	}
}

func assertProgressStillOpen(t *testing.T, p *ConnectionProgress) {
	t.Helper()
	data, err := os.ReadFile(p.statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state connectionProgressState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Finished {
		t.Fatal("Finished state was published before cleanup completed")
	}
	select {
	case <-p.exited:
		t.Fatal("Progress host exited before cleanup completed")
	default:
	}
	if progressTestWindow(p.cmd.Process.Pid) == 0 {
		t.Fatal("Progress window closed before cleanup completed")
	}
}

func TestConnectionProgressMissingHostDoesNotStartConnection(t *testing.T) {
	previous := nativeHostPath
	nativeHostPath = func() string { return filepath.Join(t.TempDir(), "missing.exe") }
	defer func() { nativeHostPath = previous }()
	if p, err := StartConnectionProgress(context.Background(), "隔离站点", t.TempDir(), true); err == nil || p != nil {
		t.Fatal("Missing progress host accepted")
	}
}

func TestConnectionProgressInvalidCancelFailsExplicitly(t *testing.T) {
	p := startTestConnectionProgress(t)
	if err := os.WriteFile(p.cancelPath, []byte(`{"cancel":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.Err(); err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("Invalid cancellation silently accepted: %v", err)
	}
	if p.Context().Err() == nil {
		t.Fatal("Invalid cancellation did not stop the operation")
	}
}
