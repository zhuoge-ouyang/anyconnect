package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type connectionProgressState struct {
	State        string    `json:"state"`
	Phase        string    `json:"phase"`
	ErrorCode    string    `json:"error_code"`
	ErrorAction  string    `json:"error_action"`
	Stage        int       `json:"stage"`
	Title        string    `json:"title"`
	SiteName     string    `json:"site_name"`
	Detail       string    `json:"detail"`
	Progress     int       `json:"progress"`
	Activity     string    `json:"activity"`
	StartedAt    time.Time `json:"started_at"`
	Finished     bool      `json:"finished"`
	SplitEnabled bool      `json:"split_enabled"`
}

// ConnectionProgress contains operation status only, never credentials. Its
// cancellation context belongs to the connection, not to the window lifetime.
type ConnectionProgress struct {
	mu              sync.Mutex
	finishMu        sync.Mutex
	ctx             context.Context
	cancel          context.CancelFunc
	dir             string
	statePath       string
	cancelPath      string
	state           connectionProgressState
	cmd             *exec.Cmd
	exited          chan struct{}
	stop            chan struct{}
	closed          bool
	completed       bool
	failure         error
	failed          bool
	retryRequested  bool
	waitingDecision bool
	retryAction     func()
}

func StartConnectionProgress(parent context.Context, siteName, logDir string, splitEnabled bool) (*ConnectionProgress, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "split-tunnel-progress-")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	p := &ConnectionProgress{ctx: ctx, cancel: cancel, dir: dir, statePath: filepath.Join(dir, "state.json"), cancelPath: filepath.Join(dir, "cancel.json"), exited: make(chan struct{}), stop: make(chan struct{})}
	p.state = connectionProgressState{State: "connecting", Phase: "tools", Title: "正在准备连接", SiteName: siteName, Detail: "正在初始化连接…", Activity: "准备本机网络检查和连接信息", StartedAt: time.Now(), SplitEnabled: splitEnabled}
	if err := p.writeLocked(); err != nil {
		cancel()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	cmd, err := hostCommand("connection-progress", map[string]any{"state_path": p.statePath, "cancel_path": p.cancelPath, "log_dir": logDir})
	if err != nil {
		cancel()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	p.cmd = cmd
	ready := make(chan error, 1)
	go func() {
		var message struct {
			Ready bool `json:"ready"`
		}
		err := json.NewDecoder(stdout).Decode(&message)
		if err == nil && !message.Ready {
			err = errors.New("连接进度窗口未就绪")
		}
		ready <- err
	}()
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		if p.failed {
			var decision struct {
				Retry bool `json:"retry"`
			}
			if data, readErr := os.ReadFile(p.cancelPath); readErr == nil && json.Unmarshal(data, &decision) == nil {
				p.retryRequested = decision.Retry
			}
		} else if !p.closed {
			if err == nil {
				err = errors.New("连接进度窗口意外关闭")
			}
			p.failLocked(err)
		}
		p.mu.Unlock()
		close(p.exited)
	}()
	select {
	case err = <-ready:
	case <-parent.Done():
		err = parent.Err()
	case <-time.After(15 * time.Second):
		err = errors.New("连接进度窗口启动超时")
	}
	if err != nil {
		p.cancel()
		_ = p.Finish()
		return nil, fmt.Errorf("无法打开连接进度窗口: %w", err)
	}
	go p.watch()
	return p, nil
}

func (p *ConnectionProgress) Context() context.Context { return p.ctx }

func (p *ConnectionProgress) Cancel() { p.cancel() }

// Fail retains the actual failed milestone for review. A degraded connection
// stays alive; displaying this result never cancels the VPN context.
func (p *ConnectionProgress) Fail(state, phase, code, action, detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || (state != "error" && state != "degraded") {
		return
	}
	p.failed = true
	p.completed = false
	p.state.State, p.state.Phase = state, phase
	p.state.ErrorCode, p.state.ErrorAction = code, action
	p.state.Title = "连接失败"
	if state == "degraded" {
		p.state.Title = "连接部分就绪，分流异常"
	}
	p.state.Detail, p.state.Activity = detail, action
	if err := p.writeLocked(); err != nil {
		p.failLocked(fmt.Errorf("写入连接失败状态失败: %w", err))
	}
}

func (p *ConnectionProgress) SetRetryAction(action func()) {
	p.mu.Lock()
	p.retryAction = action
	p.mu.Unlock()
}

// WaitFailureDecision may run on the connection goroutine, never the UI thread.
// A retry callback is suppressed when the caller consumes this decision itself.
func (p *ConnectionProgress) WaitFailureDecision() bool {
	p.mu.Lock()
	p.waitingDecision = true
	if p.failure != nil {
		p.mu.Unlock()
		return false
	}
	p.mu.Unlock()
	<-p.exited
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.retryRequested
}

func (p *ConnectionProgress) UpdateDetail(detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Cancellation cleanup still reports real activity while the owned window
	// is open; it never advances the completed connection milestones.
	if p.closed || p.failed || p.state.Stage != 2 {
		return
	}
	if strings.TrimSpace(detail) == "" {
		p.failLocked(errors.New("连接进度活动无效"))
		return
	}
	p.state.Activity = detail
	if err := p.writeLocked(); err != nil {
		p.failLocked(fmt.Errorf("写入连接进度失败: %w", err))
	}
}

// writeLocked 原子替换状态文件。
//
// Windows 上 os.Rename 覆盖一个“正被别的进程短暂打开”的目标会返回
// ERROR_ACCESS_DENIED / ERROR_SHARING_VIOLATION：管理台在轮询 state.json，
// 杀毒扫描和索引服务也会短暂持有刚写完的临时文件。这不是“写不进去”，
// 重试几次就好。以前把这种瞬时占用当成致命错误，而 writeLocked 的调用方会
// 用 failLocked 直接取消整次连接，于是一次文件占用就能把连接打断。
func (p *ConnectionProgress) writeLocked() error {
	data, err := json.Marshal(p.state)
	if err != nil {
		return err
	}
	tmp := p.statePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 5; attempt++ {
		if renameErr = os.Rename(tmp, p.statePath); renameErr == nil {
			return nil
		}
		if !isTransientFileLock(renameErr) {
			return renameErr
		}
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
	return renameErr
}

// isTransientFileLock 判断错误是不是“目标文件被短暂占用”。只有这几种 Windows
// 错误码值得重试，其余的（目录不存在、权限真的不够）立即返回。
func isTransientFileLock(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch uintptr(errno) {
	case 5, // ERROR_ACCESS_DENIED
		32, // ERROR_SHARING_VIOLATION
		33: // ERROR_LOCK_VIOLATION
		return true
	}
	return false
}

func (p *ConnectionProgress) failLocked(err error) {
	if p.failure == nil {
		p.failure = err
	}
	p.cancel()
}

func (p *ConnectionProgress) readCancelLocked() {
	data, err := os.ReadFile(p.cancelPath)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		p.failLocked(fmt.Errorf("读取取消连接请求失败: %w", err))
		return
	}
	var request struct {
		Cancel bool `json:"cancel"`
		Retry  bool `json:"retry"`
	}
	if err := json.Unmarshal(data, &request); err != nil || (!request.Cancel && !(p.failed && request.Retry)) {
		p.failLocked(errors.New("取消连接请求格式无效"))
		return
	}
	if request.Cancel {
		p.cancel()
	}
}

func (p *ConnectionProgress) watch() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-p.exited:
			return
		case <-p.ctx.Done():
			return
		case <-ticker.C:
			p.mu.Lock()
			if !p.closed {
				p.readCancelLocked()
			}
			p.mu.Unlock()
		}
	}
}

func (p *ConnectionProgress) Update(stage, progress int, detail, activity string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.failed || p.ctx.Err() != nil {
		return
	}
	if stage < 0 || stage > 2 || progress < 0 || progress > 99 || strings.TrimSpace(activity) == "" {
		p.failLocked(errors.New("连接进度状态无效"))
		return
	}
	p.readCancelLocked()
	if p.ctx.Err() != nil {
		return
	}
	p.state.Stage, p.state.Detail, p.state.Activity = stage, detail, activity
	p.state.State = "connecting"
	p.state.Phase = []string{"tools", "tunnel", "routes"}[stage]
	// Retries or the existing backend fallback may repeat earlier operations.
	// Only completed milestones can advance the displayed progress.
	p.state.Progress = max(p.state.Progress, progress)
	p.state.Title = []string{"正在准备连接", "正在连接 VPN", "正在启用分流"}[stage]
	if stage == 2 && !p.state.SplitEnabled {
		p.state.Title = "正在完成连接"
	}
	if err := p.writeLocked(); err != nil {
		p.failLocked(fmt.Errorf("写入连接进度失败: %w", err))
	}
}

// Complete marks a successful connection outcome. Closing the window alone
// must not turn failed preparation or route application into 100% success.
func (p *ConnectionProgress) Complete() {
	p.Update(2, 99, "连接已就绪", "连接和分流检查完成，正在完成连接")
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed && !p.failed && p.ctx.Err() == nil && p.failure == nil {
		p.completed = true
		p.state.State, p.state.Phase = "connected", "connected"
	}
}

func (p *ConnectionProgress) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.readCancelLocked()
	}
	if p.failure != nil {
		return p.failure
	}
	return p.ctx.Err()
}

// Finish closes only the owned UI and its temporary status files. A successful
// connection must keep its context alive (Cisco retains a background CLI).
func (p *ConnectionProgress) Finish() error {
	return p.FinishAfterCancellation(nil)
}

// FinishAfterCancellation keeps the window open until cancellation cleanup has
// completed. The callback runs without holding the status mutex.
func (p *ConnectionProgress) FinishAfterCancellation(cleanup func() error) error {
	p.finishMu.Lock()
	defer p.finishMu.Unlock()
	p.mu.Lock()
	if p.closed {
		err := p.failure
		p.mu.Unlock()
		return err
	}
	p.readCancelLocked()
	var cleanupErr error
	cleaned := false
	cleanupLocked := func() {
		if cleanup == nil || cleaned {
			return
		}
		cleaned = true
		p.mu.Unlock()
		cleanupErr = cleanup()
		p.mu.Lock()
	}
	if p.ctx.Err() != nil || p.failure != nil {
		cleanupLocked()
	}
	if p.failed && p.failure == nil && cleanupErr == nil {
		p.closed = true
		close(p.stop)
		p.mu.Unlock()
		go func() {
			<-p.exited
			p.mu.Lock()
			retry, action := p.retryRequested && !p.waitingDecision, p.retryAction
			p.mu.Unlock()
			if err := os.RemoveAll(p.dir); err != nil {
				log.Printf("连接失败窗口临时文件清理失败: %v", err)
			}
			if retry && action != nil {
				action()
			}
		}()
		return nil
	}
	previousProgress := p.state.Progress
	if p.completed && p.ctx.Err() == nil && p.failure == nil && cleanupErr == nil {
		p.state.Progress = 100
	}
	p.state.Finished = true
	if err := p.writeLocked(); err != nil {
		p.failLocked(fmt.Errorf("关闭连接进度窗口失败: %w", err))
		p.state.Progress = previousProgress
		p.state.Finished = false
		cleanupLocked()
		p.state.Finished = true
	}
	p.closed = true
	close(p.stop)
	err := p.failure
	if err == nil {
		err = p.ctx.Err()
	}
	err = errors.Join(err, cleanupErr)
	p.mu.Unlock()
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
	if removeErr := os.RemoveAll(p.dir); removeErr != nil {
		return errors.Join(err, removeErr)
	}
	return err
}
