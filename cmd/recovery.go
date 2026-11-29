package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/user/anyconnect-split/internal/monitor"
)

// recoveryControl lets a manual disconnect cancel an in-flight retry before
// waiting for the shared connection lock. A cancelled generation is never reused.
type recoveryControl struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	stopped bool
}

func (r *recoveryControl) begin() (context.Context, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		r.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	if r.stopped {
		cancel()
	}
	r.cancel = cancel
	return ctx, cancel
}

func (r *recoveryControl) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	if r.cancel != nil {
		r.cancel()
	}
}

// Only a new explicit connection action reopens recovery after a manual stop.
func (r *recoveryControl) resume() { r.mu.Lock(); r.stopped = false; r.mu.Unlock() }

func (r *recoveryControl) isStopped() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.stopped }

func waitRecoveryRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

const (
	// recoveryBudget 是一次自动重连的总时长上限。
	recoveryBudget = 5 * time.Minute
	// networkWaitTimeout 是每轮重试前等待网络就绪的上限。
	networkWaitTimeout = 2 * time.Minute
	// networkPollInterval 是等待网络就绪时的轮询间隔。
	networkPollInterval = 2 * time.Second
)

// errNetworkNotReady 表示在超时时间内没等到可用的网络。
var errNetworkNotReady = errors.New("network is not ready")

// recoveryBackoff 返回第 attempt 次重试前的等待时间：2、4、8、16、30、30… 秒。
// 之前的实现是 0/2/4 秒共约 6 秒，网络切换或者服务器短暂不可达时根本不够。
func recoveryBackoff(attempt int) time.Duration {
	if attempt < 1 {
		return 0
	}
	if attempt >= 5 {
		return 30 * time.Second
	}
	return time.Duration(1<<uint(attempt)) * time.Second
}

// networkWaiter 判断本地网络是否已经可用：默认路由存在，且服务器域名能解析。
// 字段可注入，测试里不需要真实网络。
type networkWaiter struct {
	route        func(context.Context) (monitor.DefaultRoute, error)
	resolve      func(context.Context, string) error
	server       string
	pollInterval time.Duration
}

func (w networkWaiter) wait(ctx context.Context, timeout time.Duration) error {
	poll := w.pollInterval
	if poll <= 0 {
		poll = networkPollInterval
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		lastErr := w.check(ctx)
		if lastErr == nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (w networkWaiter) check(ctx context.Context) error {
	if w.route == nil {
		return fmt.Errorf("%w: no default route probe configured", errNetworkNotReady)
	}
	route, err := w.route(ctx)
	if err != nil {
		return fmt.Errorf("%w: %v", errNetworkNotReady, err)
	}
	if route.InterfaceIndex <= 0 {
		return fmt.Errorf("%w: default route has no interface", errNetworkNotReady)
	}
	if w.resolve != nil && w.server != "" {
		if err := w.resolve(ctx, w.server); err != nil {
			return fmt.Errorf("%w: resolve %s: %v", errNetworkNotReady, w.server, err)
		}
	}
	return nil
}

// resolveServerHostnameContext 解析 VPN 服务器域名，用来判断网络是否真的通了。
func resolveServerHostnameContext(ctx context.Context, host string) error {
	if host == "" {
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := net.DefaultResolver.LookupHost(lookupCtx, host)
	return err
}

// Cleanup and recovery belong to the same connection operation. Recheck the
// monitor after acquiring the lock: a manual operation may have superseded the
// queued disconnect event while we were waiting.
func runDisconnectRecovery(operationMu *sync.Mutex, busy *atomic.Bool, state func() monitor.VPNState, publish func(), recoverSession func()) {
	operationMu.Lock()
	defer operationMu.Unlock()
	if state() != monitor.StateCleaning || !busy.CompareAndSwap(false, true) {
		return
	}
	defer func() { busy.Store(false); publish() }()
	publish()
	recoverSession()
}
