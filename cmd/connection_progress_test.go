package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/tray"
)

func TestConnectionProgressSnapshotDoesNotReenterLockedRouteManager(t *testing.T) {
	for _, text := range []string{"状态：正在写入路由 1/200...", "状态：正在清理路由 1/200..."} {
		var managerLock sync.Mutex
		managerLock.Lock()
		done := make(chan int, 1)
		go func() {
			done <- dashboardRouteCountForStatus(tray.Status{StatusText: text, State: "connecting"}, func() int {
				managerLock.Lock()
				defer managerLock.Unlock()
				return 200
			})
		}()
		select {
		case count := <-done:
			managerLock.Unlock()
			if count != 0 {
				t.Fatalf("Busy snapshot count = %d", count)
			}
		case <-time.After(time.Second):
			managerLock.Unlock()
			t.Fatal("Progress snapshot re-entered the locked route manager")
		}
	}
	if count := dashboardRouteCountForStatus(tray.Status{StatusText: "状态：TUN 分流已启用"}, func() int { return 32 }); count != 32 {
		t.Fatalf("Idle snapshot lost the live route count: %d", count)
	}
}

func TestConnectionPreparationHonorsPreCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := waitForLocalDefaultRouteContext(ctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("Preparation ignored cancellation: %v", err)
	}
}

func TestConnectionRouteProgressMapsCompletedBatches(t *testing.T) {
	for _, value := range []struct {
		done, total, start, end, want int
	}{{0, 200, 70, 95, 70}, {50, 200, 70, 95, 76}, {100, 200, 70, 95, 82}, {200, 200, 70, 95, 95}, {250, 200, 70, 95, 95}, {-1, 200, 70, 95, 70}, {50, 100, 70, 80, 75}, {50, 100, 80, 95, 87}, {0, 0, 70, 95, 70}} {
		percent, activity := connectionRouteProgress(value.done, value.total, value.start, value.end)
		if percent != value.want || percent >= 100 || activity == "" {
			t.Fatalf("Batch %+v: progress=%d activity=%q", value, percent, activity)
		}
	}
	_, activity := connectionRouteProgress(200, 200, 70, 95)
	if strings.Contains(activity, "下一批") || !strings.Contains(activity, "200/200") {
		t.Fatalf("Final batch activity is inaccurate: %s", activity)
	}
}
