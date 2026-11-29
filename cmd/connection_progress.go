package main

import (
	"context"
	"fmt"

	"github.com/user/anyconnect-split/internal/tray"
	"github.com/user/anyconnect-split/internal/ui"
)

type connectionProgressKey struct{}

func connectionProgressContext(progress *ui.ConnectionProgress) context.Context {
	return context.WithValue(progress.Context(), connectionProgressKey{}, progress)
}

func updateConnectionProgress(ctx context.Context, stage, percent int, detail, activity string) {
	if progress, ok := ctx.Value(connectionProgressKey{}).(*ui.ConnectionProgress); ok {
		progress.Update(stage, percent, detail, activity)
	}
}

func completeConnectionProgress(ctx context.Context) {
	if progress, ok := ctx.Value(connectionProgressKey{}).(*ui.ConnectionProgress); ok {
		progress.Complete()
	}
}

func failConnectionProgress(ctx context.Context, state string, failure connectionFailure) {
	if progress, ok := ctx.Value(connectionProgressKey{}).(*ui.ConnectionProgress); ok {
		progress.Fail(state, failure.Phase, failure.Code, failure.Action, failure.Message)
	}
}

// connectionRouteProgress maps completed batches into a reserved milestone
// range, not elapsed time. 100% is reserved for successful final completion.
func connectionRouteProgress(done, total, start, end int) (int, string) {
	if total <= 0 {
		return start, "正在准备路由批次"
	}
	done = min(max(done, 0), total)
	if done == total {
		return end, fmt.Sprintf("路由批次已处理 %d/%d，正在检查应用结果", done, total)
	}
	return start + (end-start)*done/total, fmt.Sprintf("已处理路由 %d/%d，正在写入下一批路由", done, total)
}

func dashboardRouteCountForStatus(status tray.Status, liveCount func() int) int {
	// Progress callbacks can hold the route-manager lock. Re-entering it to
	// populate a busy snapshot would deadlock both connection and cancellation.
	if status.RouteCount != 0 || status.State == "connecting" || status.State == "recovering" || status.State == "disconnecting" {
		return status.RouteCount
	}
	return liveCount()
}
