package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"sync"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/domainroute"
	"github.com/user/anyconnect-split/internal/monitor"
	"github.com/user/anyconnect-split/internal/route"
	"github.com/user/anyconnect-split/internal/tray"
	"github.com/user/anyconnect-split/internal/ui"
)

// 这个文件放“把分流规则落成真实路由”的逻辑：TUN 后端刷新 sing-box 的规则文件，
// Cisco 静态后端往路由表里写。它原来是 main() 里两个互相调用的闭包（约 230 行），
// 依赖了 main() 里十几个变量。搬出来是为了：
//   - 让 main() 只剩启动顺序和依赖装配；
//   - 让这段最容易出 bug 的逻辑可以用假依赖单独测试（路由部分失败要变“降级”、
//     取消要及时返回、TUN/静态两条路径的分派）。
//
// 依赖全部通过 routeApplierDeps 显式传入，没有隐式共享状态。

// routeStatusSink 是路由应用期间用到的托盘状态接口（*tray.Tray 满足它）。
type routeStatusSink interface {
	SetStatusBusy(message string)
	SetConnectionState(state, phase, errorCode, action string)
	SetStatusActive(routeCount int)
	SetStatusStaticFallback(routeCount int)
	SetStatusTunActive()
}

// vpnStateSink 是状态机接口（*monitor.Monitor 满足它）。
type vpnStateSink interface {
	SetState(state monitor.VPNState)
}

// staticRouteStore 是静态后端的路由表接口（*route.Manager 满足它）。
type staticRouteStore interface {
	SetVPNRouteTarget(gateway string, interfaceIndex int)
	HasAppliedRoutes() bool
	HasAppliedVPNRoutes() bool
	GetAppliedRouteCount() int
	GetAppliedVPNRouteCount() int
	AddRoutesContext(ctx context.Context, cidrs []string, progress route.ProgressFunc) (added int, errors int)
	AddVPNRoutesContext(ctx context.Context, cidrs []string, progress route.ProgressFunc) (added int, errors int)
	RemoveAllRoutesContext(ctx context.Context, progress route.ProgressFunc) (removed int, errors int)
}

// tunRuleRefresher 是 TUN 会话接口（*tun.Session 满足它）。
type tunRuleRefresher interface {
	Active() bool
	Refresh(ctx context.Context, directCIDRs []string, protectedCIDRs []string, splitEnabled bool) error
}

// routeApplierDeps 是路由应用用到的全部外部依赖。
type routeApplierDeps struct {
	// Mu 让“应用路由”串行执行（原来 main() 里的 routeApplyMu）。
	Mu sync.Locker
	// Backend / Config / Connection 是当前运行状态。
	Backend    func() string
	Config     func() *config.Config
	Connection func() activeConnection
	// RouteOpsCtx 返回当前连接操作的上下文（取消时路由应用要能及时退出）。
	RouteOpsCtx func() context.Context
	// Tray / TraySnapshot / Monitor 是界面与状态机。
	Tray         routeStatusSink
	TraySnapshot func() tray.Status
	Monitor      vpnStateSink
	// Routes / Tun 是两条后端的落盘目标。
	Routes staticRouteStore
	Tun    tunRuleRefresher
	// WhitelistApplied 在 TUN 模式下通知管理台“待保存的白名单已生效”。
	WhitelistApplied func()
	// Progress / ReportFailure / Complete 汇报连接进度与结果。
	Progress      func(ctx context.Context, stage, percent int, detail, activity string)
	ReportFailure func(ctx context.Context, message string, count int)
	Complete      func(ctx context.Context)
	// CleanupProgress 是清理旧路由时的进度回调。
	CleanupProgress route.ProgressFunc
	// TunRules 返回 TUN 后端需要的直连/保护 CIDR。
	TunRules func(ctx context.Context, site ui.Site, showProgress bool) (direct []string, protected []string, err error)
	// StaticRules 返回静态后端需要的分流 CIDR（含国内域名例外）。
	StaticRules func(showProgress bool) ([]string, error)
	// ProtectedCIDRs / ProtectedIPs 返回 VPN 服务器自身的地址，用于排除与保护。
	ProtectedCIDRs func(site ui.Site) []string
	ProtectedIPs   func(site ui.Site) []net.IP
	// VPNRoute 读到 Cisco 静态后端刚建立的 VPN 默认路由。
	VPNRoute func() (monitor.DefaultRoute, error)
}

type routeApplier struct {
	deps routeApplierDeps
}

func newRouteApplier(deps routeApplierDeps) *routeApplier {
	return &routeApplier{deps: deps}
}

func (a *routeApplier) usingTun() bool {
	return a.deps.Backend() == config.TrafficBackendOpenTun
}

// currentSite 是当前会话记录的站点（路由应用都以它为准）。
func (a *routeApplier) currentSite() ui.Site {
	return a.deps.Connection().Site
}

// routeProgressBetween 把路由写入进度折算成连接进度条上的百分比。
func (a *routeApplier) routeProgressBetween(ctx context.Context, start, end int, detail string) route.ProgressFunc {
	return func(done, total int) {
		if a.deps.Tray != nil && total > 0 && done > 0 {
			a.deps.Tray.SetStatusBusy(fmt.Sprintf("正在写入路由 %d/%d...", done, total))
			a.deps.Tray.SetConnectionState("connecting", "routes", "", "")
		}
		percent, activity := connectionRouteProgress(done, total, start, end)
		a.deps.Progress(ctx, 2, percent, detail, activity)
	}
}

// apply 把当前分流模式落到后端：TUN 刷新规则文件，静态后端写路由表。
// forceRefresh 为真时即使已有路由也重建一遍（切换模式、换网卡时用）。
func (a *routeApplier) apply(forceRefresh bool) {
	a.deps.Mu.Lock()
	defer a.deps.Mu.Unlock()
	// A queued Connected event may outlive a cancelled connection.
	if a.deps.Backend() == "" {
		return
	}

	ctx := a.deps.RouteOpsCtx()
	if err := ctx.Err(); err != nil {
		log.Printf("Skipping route application, route task is canceled: %v", err)
		return
	}
	if a.usingTun() {
		if forceRefresh {
			directCIDRs, protectedCIDRs, err := a.deps.TunRules(ctx, a.currentSite(), true)
			if err != nil {
				log.Printf("Error loading TUN split rules: %v", err)
				a.deps.ReportFailure(ctx, "加载 TUN 规则失败", 0)
				return
			}
			if a.deps.Tray != nil {
				a.deps.Tray.SetStatusBusy("正在刷新 TUN 分流规则...")
			}
			if err := a.deps.Tun.Refresh(ctx, directCIDRs, protectedCIDRs, a.deps.Config().SplitTunnelEnabled); err != nil {
				log.Printf("TUN refresh failed: %v", err)
				a.deps.ReportFailure(ctx, "TUN 分流刷新失败", 0)
				return
			}
		}
		if a.deps.Config().IsDomesticDirect() && a.deps.Tun.Active() && a.deps.WhitelistApplied != nil {
			a.deps.WhitelistApplied()
		}
		if a.deps.Tray != nil {
			a.deps.Tray.SetStatusTunActive()
		}
		a.deps.Monitor.SetState(monitor.StateActive)
		a.deps.Complete(ctx)
		return
	}
	if a.deps.Routes.HasAppliedRoutes() && !forceRefresh && a.appliedRoutesReusable() {
		if a.deps.Tray == nil {
			a.deps.Monitor.SetState(monitor.StateActive)
			a.deps.Complete(ctx)
			return
		}
		a.deps.Tray.SetStatusActive(a.deps.Routes.GetAppliedRouteCount())
		a.deps.Monitor.SetState(monitor.StateActive)
		a.deps.Complete(ctx)
		return
	}
	if a.deps.Config().OriginalGateway == "" {
		log.Println("Error: no original gateway configured")
		a.deps.ReportFailure(ctx, "未检测到本地网关", 0)
		return
	}

	if a.deps.Config().IsDomesticDirect() {
		a.applyDomesticDirect(ctx, forceRefresh)
		return
	}

	if a.deps.Tray != nil {
		a.deps.Tray.SetStatusBusy("正在加载路由...")
	}
	a.deps.Progress(ctx, 2, 65, "准备国内白名单", "正在加载 IP 规则并解析国内域名例外")
	cidrs, err := a.deps.StaticRules(true)
	if err != nil {
		log.Printf("Error loading domestic whitelist: %v", err)
		a.deps.ReportFailure(ctx, "加载国内白名单失败", 0)
		return
	}
	if len(cidrs) == 0 {
		log.Println("Warning: domestic whitelist resolved to no static routes")
		a.deps.ReportFailure(ctx, "国内白名单为空或解析失败", 0)
		return
	}

	if forceRefresh && a.deps.Routes.HasAppliedRoutes() {
		if a.deps.Tray != nil {
			a.deps.Tray.SetStatusBusy("正在刷新旧路由...")
		}
		removed, removeErrors := a.deps.Routes.RemoveAllRoutesContext(ctx, a.deps.CleanupProgress)
		if err := ctx.Err(); err != nil {
			log.Printf("Split tunnel route refresh canceled during cleanup: %v", err)
			return
		}
		log.Printf("Routes cleaned before refresh: %d removed, %d errors", removed, removeErrors)
		if removeErrors > 0 {
			a.deps.ReportFailure(ctx, "旧分流路由清理失败", removeErrors)
			return
		}
	}

	if a.deps.Tray != nil {
		a.deps.Tray.SetStatusBusy(fmt.Sprintf("正在加载 %d 条路由...", len(cidrs)))
		a.deps.Tray.SetStatusBusy(fmt.Sprintf("正在批量写入 %d 条路由...", len(cidrs)))
	}
	a.deps.Progress(ctx, 2, 70, "写入分流路由", "国内白名单路由计划已确认，正在批量写入路由")
	added, errors := a.deps.Routes.AddRoutesContext(ctx, cidrs, a.routeProgressBetween(ctx, 70, 95, "写入分流路由"))
	if err := ctx.Err(); err != nil {
		log.Printf("Split tunnel route application canceled: %v", err)
		return
	}
	log.Printf("Split tunnel routes applied: %d added, %d errors", added, errors)
	if errors > 0 {
		a.deps.ReportFailure(ctx, "分流路由部分写入失败", errors)
		a.deps.Monitor.SetState(monitor.StateActive)
		return
	}
	if a.staticFallback() {
		if a.deps.Tray != nil {
			a.deps.Tray.SetStatusStaticFallback(a.deps.Routes.GetAppliedRouteCount())
		}
	} else if a.deps.Tray != nil {
		a.deps.Tray.SetStatusActive(a.deps.Routes.GetAppliedRouteCount())
	}
	a.deps.Monitor.SetState(monitor.StateActive)
	a.deps.Complete(ctx)
}

// appliedRoutesReusable 判断已写入的路由能不能直接复用（不重建）。上一次只写进去
// 一部分（状态是 route_partial）时不能复用，否则界面会一直显示已生效。
// 以前叫 routePartial，名字和返回值的含义正好相反，容易被“修正”成错的。
func (a *routeApplier) appliedRoutesReusable() bool {
	if a.deps.TraySnapshot == nil {
		return true
	}
	return a.deps.TraySnapshot().ErrorCode != "route_partial"
}

// staticFallback 判断是不是“配置要 TUN、实际退回了 Cisco 静态后端”。
func (a *routeApplier) staticFallback() bool {
	return a.deps.Backend() == config.TrafficBackendCiscoStatic &&
		a.deps.Config().TrafficBackend != config.TrafficBackendCiscoStatic
}

// applyDomesticDirect 是国内直连模式在 Cisco 静态后端上的实现：默认全部直连
// （0.0.0.0/1 + 128.0.0.0/1 走本地网关），仅国外白名单域名/IP 走 VPN。
func (a *routeApplier) applyDomesticDirect(ctx context.Context, forceRefresh bool) {
	a.deps.Progress(ctx, 2, 65, "检查 VPN 网关", "正在检测 Cisco VPN 默认网关和网络接口")
	vpnRoute, err := a.deps.VPNRoute()
	if err != nil {
		log.Printf("Domestic direct static skipped, VPN route unavailable: %v", err)
		a.deps.ReportFailure(ctx, "无法检测 VPN 网关，请稍后重试", 0)
		return
	}
	a.deps.Routes.SetVPNRouteTarget(vpnRoute.Gateway, vpnRoute.InterfaceIndex)

	if a.deps.Routes.HasAppliedRoutes() && a.deps.Routes.HasAppliedVPNRoutes() && !forceRefresh && a.appliedRoutesReusable() {
		if a.deps.Tray != nil {
			a.deps.Tray.SetStatusActive(a.deps.Routes.GetAppliedRouteCount() + a.deps.Routes.GetAppliedVPNRouteCount())
		}
		a.deps.Monitor.SetState(monitor.StateActive)
		a.deps.Complete(ctx)
		return
	}

	if forceRefresh && (a.deps.Routes.HasAppliedRoutes() || a.deps.Routes.HasAppliedVPNRoutes()) {
		if a.deps.Tray != nil {
			a.deps.Tray.SetStatusBusy("正在刷新旧路由...")
		}
		removed, removeErrors := a.deps.Routes.RemoveAllRoutesContext(ctx, a.deps.CleanupProgress)
		if err := ctx.Err(); err != nil {
			log.Printf("Domestic direct route refresh canceled during cleanup: %v", err)
			return
		}
		log.Printf("Routes cleaned before refresh: %d removed, %d errors", removed, removeErrors)
		if removeErrors > 0 {
			a.deps.ReportFailure(ctx, "旧分流路由清理失败", removeErrors)
			return
		}
	}

	// 1. 默认全部直连：覆盖整个 IPv4 空间的两条 /1 路由走本地网关。
	bypassCIDRs := []string{"0.0.0.0/1", "128.0.0.0/1"}
	if a.deps.Config().IPv6SplitEnabled {
		bypassCIDRs = append(bypassCIDRs, "::/1", "8000::/1")
	}
	// 显式保护 VPN 服务器 IP（/32 直连，优先级高于 /1 与 VPN 白名单）。
	protected := a.deps.ProtectedCIDRs(a.currentSite())
	bypassCIDRs = append(bypassCIDRs, protected...)

	if a.deps.Tray != nil {
		a.deps.Tray.SetStatusBusy("正在写入默认直连路由...")
	}
	a.deps.Progress(ctx, 2, 70, "写入直连路由", "VPN 网关和默认直连规则已确认，正在写入直连路由")
	added, errors := a.deps.Routes.AddRoutesContext(ctx, bypassCIDRs, a.routeProgressBetween(ctx, 70, 80, "写入直连路由"))
	if err := ctx.Err(); err != nil {
		log.Printf("Domestic direct bypass application canceled: %v", err)
		return
	}
	log.Printf("Domestic direct bypass routes applied: %d added, %d errors", added, errors)

	// 2. 国外白名单走 VPN。
	foreignCIDRs := append([]string(nil), a.deps.Config().ForeignCIDRs...)
	a.deps.Progress(ctx, 2, 80, "准备国外白名单", "默认直连路由已处理，正在准备国外白名单规则")
	if len(a.deps.Config().ForeignDomains) > 0 {
		if a.deps.Tray != nil {
			a.deps.Tray.SetStatusBusy("正在解析国外域名白名单...")
		}
		resolved := domainroute.ResolveContext(ctx, a.deps.Config().ForeignDomains)
		if err := ctx.Err(); err != nil {
			return
		}
		if len(resolved) > 0 {
			log.Printf("Resolved %d foreign domain routes", len(resolved))
			foreignCIDRs = append(foreignCIDRs, resolved...)
		}
	}
	if !a.deps.Config().IPv6SplitEnabled {
		foreignCIDRs = route.IPv4Only(foreignCIDRs)
	}
	var planErr error
	foreignCIDRs, planErr = summarizeAndValidateRoutePlan("foreign whitelist", foreignCIDRs, a.deps.Config().RouteEntryLimit)
	if planErr != nil {
		log.Printf("Domestic direct VPN route plan rejected: %v", planErr)
		a.deps.ReportFailure(ctx, "国外白名单路由过多，请减少白名单", 0)
		return
	}
	// 排除与 VPN 服务器 IP 重叠的国外条目，避免把隧道服务器本身绕进 VPN。
	if len(foreignCIDRs) > 0 {
		protectedIPs := a.deps.ProtectedIPs(a.currentSite())
		if len(protectedIPs) > 0 {
			filtered, excluded := route.ExcludeCIDRsContainingIPs(foreignCIDRs, protectedIPs)
			if len(excluded) > 0 {
				log.Printf("Excluded %d foreign route(s) overlapping VPN server IP(s)", len(excluded))
				foreignCIDRs = filtered
			}
		}
	}

	vpnErrors := 0
	if len(foreignCIDRs) > 0 {
		if a.deps.Tray != nil {
			a.deps.Tray.SetStatusBusy(fmt.Sprintf("正在写入 %d 条国外白名单路由...", len(foreignCIDRs)))
		}
		var vpnAdded int
		vpnAdded, vpnErrors = a.deps.Routes.AddVPNRoutesContext(ctx, foreignCIDRs, a.routeProgressBetween(ctx, 80, 95, "写入国外白名单"))
		if err := ctx.Err(); err != nil {
			log.Printf("Domestic direct VPN route application canceled: %v", err)
			return
		}
		log.Printf("Domestic direct VPN routes applied: %d added, %d errors", vpnAdded, vpnErrors)
	}

	total := a.deps.Routes.GetAppliedRouteCount() + a.deps.Routes.GetAppliedVPNRouteCount()
	if errors+vpnErrors > 0 {
		a.deps.ReportFailure(ctx, "分流路由部分写入失败", errors+vpnErrors)
		a.deps.Monitor.SetState(monitor.StateActive)
		return
	}
	if a.staticFallback() {
		if a.deps.Tray != nil {
			a.deps.Tray.SetStatusStaticFallback(total)
		}
	} else if a.deps.Tray != nil {
		a.deps.Tray.SetStatusActive(total)
	}
	a.deps.Monitor.SetState(monitor.StateActive)
	a.deps.Complete(ctx)
}
