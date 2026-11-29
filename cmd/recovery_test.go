package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/monitor"
)

func TestManualStopCancelsRecoveryWaitAndNextGenerationIsFresh(t *testing.T) {
	var recovery recoveryControl
	ctx, finish := recovery.begin()
	defer finish()
	done := make(chan error, 1)
	go func() { done <- waitRecoveryRetry(ctx, time.Minute) }()
	recovery.stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("manual stop did not interrupt retry wait")
	}
	pending, cancelPending := recovery.begin()
	defer cancelPending()
	if !errors.Is(pending.Err(), context.Canceled) {
		t.Fatal("a queued recovery escaped manual stop")
	}
	recovery.resume()
	next, cancel := recovery.begin()
	defer cancel()
	if next.Err() != nil {
		t.Fatal("new login inherited previous cancellation")
	}
	if err := waitRecoveryRetry(next, 0); err != nil {
		t.Fatal(err)
	}
}

func TestManualStopBeforeRecoveryRegistrationIsSticky(t *testing.T) {
	var recovery recoveryControl
	recovery.stop()
	ctx, cancel := recovery.begin()
	defer cancel()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("stop before begin must cancel the queued recovery generation")
	}
}

func TestRecoveryBackoffGrowsThenCaps(t *testing.T) {
	want := []time.Duration{
		0,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	for attempt, expected := range want {
		if got := recoveryBackoff(attempt); got != expected {
			t.Fatalf("recoveryBackoff(%d) = %v, want %v", attempt, got, expected)
		}
	}
	if got := recoveryBackoff(100); got != 30*time.Second {
		t.Fatalf("recoveryBackoff(100) = %v, want the 30s cap", got)
	}
}

func TestNetworkWaiterReturnsOnceRouteAndDNSRecover(t *testing.T) {
	attempts := 0
	waiter := networkWaiter{
		route: func(context.Context) (monitor.DefaultRoute, error) {
			attempts++
			if attempts < 3 {
				return monitor.DefaultRoute{}, errors.New("no default route")
			}
			return monitor.DefaultRoute{Gateway: "192.168.3.1", InterfaceIndex: 12}, nil
		},
		resolve:      func(context.Context, string) error { return nil },
		server:       "vpn.example.com",
		pollInterval: time.Millisecond,
	}
	if err := waiter.wait(context.Background(), 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if attempts < 3 {
		t.Fatalf("waiter returned after %d checks, want it to retry until the route appeared", attempts)
	}
}

func TestNetworkWaiterReportsNotReadyAfterTimeout(t *testing.T) {
	waiter := networkWaiter{
		route: func(context.Context) (monitor.DefaultRoute, error) {
			return monitor.DefaultRoute{}, errors.New("link down")
		},
		pollInterval: time.Millisecond,
	}
	err := waiter.wait(context.Background(), 20*time.Millisecond)
	if !errors.Is(err, errNetworkNotReady) {
		t.Fatalf("wait() error = %v, want errNetworkNotReady", err)
	}
}

func TestNetworkWaiterRequiresServerResolution(t *testing.T) {
	resolved := false
	waiter := networkWaiter{
		route: func(context.Context) (monitor.DefaultRoute, error) {
			return monitor.DefaultRoute{Gateway: "192.168.3.1", InterfaceIndex: 12}, nil
		},
		resolve: func(context.Context, string) error {
			resolved = true
			return errors.New("dns timeout")
		},
		server:       "vpn.example.com",
		pollInterval: time.Millisecond,
	}
	err := waiter.wait(context.Background(), 15*time.Millisecond)
	if !resolved {
		t.Fatal("waiter accepted a default route without resolving the VPN server")
	}
	if !errors.Is(err, errNetworkNotReady) {
		t.Fatalf("wait() error = %v, want errNetworkNotReady", err)
	}
}

func TestNetworkWaiterHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	waiter := networkWaiter{
		route: func(context.Context) (monitor.DefaultRoute, error) {
			return monitor.DefaultRoute{}, errors.New("link down")
		},
		pollInterval: time.Millisecond,
	}
	if err := waiter.wait(ctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait() error = %v, want context.Canceled", err)
	}
}

func TestDisconnectRecoverySerializesCleanupAndReconnect(t *testing.T) {
	var operationMu sync.Mutex
	var busy atomic.Bool
	var published []bool
	called := false
	runDisconnectRecovery(&operationMu, &busy, func() monitor.VPNState { return monitor.StateCleaning },
		func() { published = append(published, busy.Load()) }, func() {
			called = true
			if !busy.Load() {
				t.Error("recovery did not disable concurrent connection actions")
			}
			if operationMu.TryLock() {
				operationMu.Unlock()
				t.Error("manual connection could interrupt cleanup/recovery")
			}
		})
	if !called || busy.Load() || len(published) != 2 || !published[0] || published[1] {
		t.Fatalf("recovery did not restore the login entry: called=%v busy=%v updates=%v", called, busy.Load(), published)
	}
	if !operationMu.TryLock() {
		t.Fatal("login lock retained after recovery")
	}
	operationMu.Unlock()
}

func TestDisconnectRecoveryIgnoresEventSupersededByManualLogin(t *testing.T) {
	var operationMu sync.Mutex
	var busy atomic.Bool
	mon := monitor.NewWithStatusDetector(func() monitor.VPNPresence { return monitor.PresenceUnknown })
	mon.SetState(monitor.StateCleaning)
	operationMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runDisconnectRecovery(&operationMu, &busy, mon.State, func() { t.Error("stale recovery published busy state") }, func() { t.Error("stale cleanup would stop the newly connected VPN") })
	}()
	mon.SetState(monitor.StateConnected)
	operationMu.Unlock()
	<-done
}
