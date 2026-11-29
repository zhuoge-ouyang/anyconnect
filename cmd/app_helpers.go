package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/dashboard"
	"github.com/user/anyconnect-split/internal/monitor"
	"github.com/user/anyconnect-split/internal/tray"
	"github.com/user/anyconnect-split/internal/tun"
	"github.com/user/anyconnect-split/internal/ui"
)

// 这个文件是 app 的辅助方法：日志、配置、进度、状态、路由操作上下文、
// 网络变化处理、托盘/管理台用到的动作。启动顺序见 startup.go。

func (a *app) reportLogError(err error) {
	a.logErrors.Print(err)
	a.logErrorDialog.Do(func() {
		go showErrorDialog("日志异常提示", "日志写入、切分或清理时检测到异常，请查看原因：\n"+err.Error())
	})
}

func (a *app) checkLogCapacity() {
	sizeBytes, exceeded, err := a.logWriter.CapacityWarning()
	if err != nil {
		a.reportLogError(err)
		return
	}
	if exceeded {
		log.Printf("Warning: log storage is %.1f MiB, exceeding the 500 MiB warning threshold; keeping all logs within the seven-day retention period", float64(sizeBytes)/(1024*1024))
		go showErrorDialog("日志容量提醒", fmt.Sprintf("运行日志已占用 %.1f MiB，超过 500 MiB 提醒阈值。\n程序仍保留最近 7 天的记录，不会因容量提醒提前删除。\n若正在使用 debug 或 trace 排障，请在完成后恢复常规日志级别。", float64(sizeBytes)/(1024*1024)))
	}
}

func (a *app) closeLog() {
	a.stopLogMaintenance()
	if err := a.logWriter.Close(); err != nil {
		a.reportLogError(err)
	}
}

func (a *app) exitApp() {
	a.closeLog()
	os.Exit(0)
}

func (a *app) viewLog() {
	path, err := a.logWriter.Path()
	if err != nil {
		return // Path has already reported the storage error.
	}
	if err := exec.Command("explorer.exe", filepath.Dir(path)).Start(); err != nil {
		log.Printf("Failed to open log directory: %v", err)
		showErrorDialog("无法打开日志文件夹", err.Error())
	}
}

func (a *app) saveConfig(change func(*config.Config)) error {
	return a.configState.Update(func(next *config.Config) error { change(next); return nil })
}

func (a *app) saveLoginConfig(candidate *config.Config) error {
	return a.saveConfig(func(next *config.Config) {
		next.PreferredSite = candidate.PreferredSite
		next.AutoConnect = candidate.AutoConnect
		next.SavedUsername = candidate.SavedUsername
	})
}

func (a *app) dashboardBackend() string { return a.backendValue.Load().(string) }

func (a *app) dashboardRouteCount() int {
	if counter := a.routeCounter.Load(); counter != nil {
		return (*counter)()
	}
	return 0
}

func (a *app) publishDashboard(status tray.Status) {
	a.lastPublishedStatus.Store(&status)
	if progress := a.manualProgress.Load(); progress != nil && (status.State == "connecting" || status.State == "recovering" || status.State == "disconnecting") {
		progress.UpdateDetail(strings.TrimPrefix(status.StatusText, "状态："))
	}
	whitelist, whitelistRevision := a.whitelistUI.snapshot()
	cfg := a.configSnapshot()
	var connectedAt time.Time
	if started := a.connectedSince.Load(); started != 0 {
		connectedAt = time.Unix(0, started)
	}
	snapshot := buildDashboardSnapshot(dashboardSnapshotInputs{
		Status:             status,
		Config:             cfg,
		RouteCount:         dashboardRouteCountForStatus(status, a.dashboardRouteCount),
		Backend:            a.dashboardBackend(),
		NetworkHealth:      a.networkHealth.Load().(string),
		ConnectionBusy:     a.manualConnectionBusy.Load() || whitelist.Status == "applying",
		CanDisconnect:      a.autoRecoveryRunning.Load() || a.manualProgress.Load() != nil || (!a.manualConnectionBusy.Load() && a.dashboardBackend() != ""),
		MaintenanceBusy:    a.maintenanceBusy.Load(),
		MaintenanceMessage: a.maintenanceMessage.Load().(string),
		WhitelistStatus:    whitelist.Status,
		WhitelistMessage:   whitelist.Message,
		WhitelistRevision:  whitelistRevision,
		SiteDetails:        siteDetails(cfg.VPNSites, a.latencyStore.snapshot()),
		ConnectedAt:        connectedAt,
		OpenRules:          a.openRulesRequest.Load(),
	})
	a.snapshotWriteMu.Lock()
	defer a.snapshotWriteMu.Unlock()
	write := a.dashboardStore.WriteSnapshot
	if controller := a.dashboardPublisher.Load(); controller != nil {
		write = controller.UpdateSnapshot
	}
	if err := write(snapshot); err != nil {
		log.Printf("Failed to write dashboard snapshot: %v", err)
	}
}

func (a *app) showDashboard() {
	if err := ui.ShowDashboard(a.dashboardStore, filepath.Join(baseDir(), "app.ico")); err != nil {
		log.Printf("Failed to show dashboard: %v", err)
	}
}

func (a *app) openRulesWindow() {
	a.openRulesRequest.Store(newRulesWindowRequest(time.Now()))
	if status := a.lastPublishedStatus.Load(); status != nil {
		a.publishDashboard(*status)
	}
	a.showDashboard()
}

func (a *app) reportConnectionFailure(ctx context.Context, err error) {
	failure := describeConnectionFailure(err)
	a.trayUI.SetStatusError(failure.Message)
	a.trayUI.SetConnectionState("error", failure.Phase, failure.Code, failure.Action)
	failConnectionProgress(ctx, "error", failure)
}

// reloginNotice 是后台重连被服务器拒绝登录时的提示，先于登录框弹出。
const reloginNotice = "VPN 服务器拒绝了当前的账号或密码（可能已在服务商处修改），已停止自动重连。\n\n" +
	"点“确定”后会打开登录框，请输入新的账号和密码；勾选“记住”会同时更新已保存的账号和密码。"

// promptRelogin 在后台重连（自动恢复、换网重连、切换线路）被服务器拒绝登录后调用：
// 先说明原因，再走正常的“重新连接”。connect 已经把会话标成 LoginRequired，
// 所以重连一定弹登录框（预填原账号）。手动重连失败不走这里：进度窗口已经显示
// 了失败原因，点“重试”就是同一条路。
//
// 调用方通常还持有连接锁，所以必须异步，等锁释放后再发起重连；同一时间
// 只弹一组提示。
func (a *app) promptRelogin() {
	if !a.reloginPrompting.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.reloginPrompting.Store(false)
		showErrorDialog("VPN 登录失败", reloginNotice)
		retry := a.reconnectAction.Load()
		if retry == nil {
			return
		}
		a.modeSwitchMu.Lock()
		a.modeSwitchMu.Unlock()
		(*retry)()
	}()
}

func (a *app) reportRouteFailure(ctx context.Context, message string, count int) {
	failure := connectionFailure{Code: "route_partial", Phase: "routes", Message: message, Action: "查看日志中的失败条目后重试；当前分流未全部生效。"}
	if count > 0 {
		failure.Message = fmt.Sprintf("%s：%d 条未生效", message, count)
	}
	a.routingReady.Store(false)
	a.routingFailure.Store(&failure)
	a.trayUI.SetStatusError(failure.Message)
	a.trayUI.SetConnectionState("degraded", failure.Phase, failure.Code, failure.Action)
	failConnectionProgress(ctx, "degraded", failure)
}

func (a *app) completeRouteApplication(ctx context.Context) {
	a.routingFailure.Store(nil)
	a.routingReady.Store(true)
	completeConnectionProgress(ctx)
}

func (a *app) beginConnectionProgress(site ui.Site) (*ui.ConnectionProgress, error) {
	a.recovery.resume()
	progress, err := ui.StartConnectionProgress(context.Background(), site.Name, filepath.Join(baseDir(), "logs"), a.configSnapshot().SplitTunnelEnabled)
	if err != nil {
		return nil, err
	}
	a.manualProgress.Store(progress)
	progress.SetRetryAction(func() {
		if retry := a.reconnectAction.Load(); retry != nil {
			a.modeSwitchMu.Lock()
			a.modeSwitchMu.Unlock()
			(*retry)()
		}
	})
	return progress, nil
}

func (a *app) finishConnectionProgress(progress *ui.ConnectionProgress, cleanup ...func() error) error {
	var err error
	if len(cleanup) > 0 {
		err = progress.FinishAfterCancellation(cleanup[0])
	} else {
		err = progress.Finish()
	}
	a.manualProgress.CompareAndSwap(progress, nil)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("Connection progress failed: %v", err)
	}
	return err
}

func (a *app) currentSites() []ui.Site { return uiSites(a.configSnapshot().VPNSites) }

func (a *app) stopInitialConnection() {
	if err := a.finishConnectionProgress(a.initialProgress); err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("Connection progress failed: %v", err)
		showErrorDialog("连接进度异常", err.Error())
	}
	a.exitApp()
}

func (a *app) cacheServerIPs(site ui.Site) []net.IP {
	if site.Server == "" {
		return nil
	}
	a.protectedServerMu.Lock()
	cached := append([]net.IP(nil), a.protectedServerIPs[site.Server]...)
	a.protectedServerMu.Unlock()
	if len(cached) > 0 {
		return cached
	}
	ips := resolveServerIPs(site.Server)
	if len(ips) == 0 {
		return nil
	}
	a.protectedServerMu.Lock()
	a.protectedServerIPs[site.Server] = appendUniqueIPs(a.protectedServerIPs[site.Server], ips)
	cached = append([]net.IP(nil), a.protectedServerIPs[site.Server]...)
	a.protectedServerMu.Unlock()
	return cached
}

func (a *app) allProtectedServerIPs(current ui.Site) []net.IP {
	ips := a.cacheServerIPs(current)
	a.protectedServerMu.Lock()
	for _, cached := range a.protectedServerIPs {
		ips = appendUniqueIPs(ips, cached)
	}
	a.protectedServerMu.Unlock()
	return ips
}

func (a *app) gatewayChecked(ipv6 bool, outcome string) {
	a.preparationMu.Lock()
	defer a.preparationMu.Unlock()
	if ipv6 {
		a.ipv6Checked = true
	} else {
		a.ipv4Checked = true
	}
	percent, pending := 10, "本地 IPv4 和 IPv6 默认网关检查结束"
	if !a.ipv4Checked {
		percent, pending = 5, "正在等待本地 IPv4 默认网关检查"
	} else if !a.ipv6Checked {
		percent, pending = 5, "正在等待本地 IPv6 默认网关检查"
	}
	a.initialProgress.Update(0, percent, "检查本机网关", outcome+"；"+pending)
}

func (a *app) refreshLocalRoute(ctx context.Context) error {
	local := a.configSnapshot()
	updateConnectionProgress(ctx, 0, 0, "检查 IPv4 网关", "正在查询本地 IPv4 默认网关和接口")
	r, err := waitForLocalDefaultRouteContext(ctx, 5*time.Second)
	if err != nil {
		return err
	}
	local.OriginalGateway = r.Gateway
	local.OriginalInterfaceIndex = r.InterfaceIndex
	updateConnectionProgress(ctx, 0, 10, "检查 IPv6 网关", "IPv4 默认网关已确认，正在查询本地 IPv6 默认网关")
	local.OriginalIPv6Gateway = ""
	local.OriginalIPv6Interface = 0
	if r6, err := monitor.GetDefaultIPv6RouteContext(ctx); err == nil {
		local.OriginalIPv6Gateway = r6.Gateway
		local.OriginalIPv6Interface = r6.InterfaceIndex
		updateConnectionProgress(ctx, 0, 15, "准备分流规则", "IPv6 默认网关已确认，正在准备分流规则")
	} else {
		log.Printf("IPv6 local default route unavailable during reconnect; continuing with IPv4 route: %v", err)
		updateConnectionProgress(ctx, 0, 15, "准备分流规则", "未检测到 IPv6 默认网关，本次跳过 IPv6 分流；正在准备规则")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.routeMgr != nil {
		a.routeMgr.SetLocalRoute(local.OriginalGateway, local.OriginalInterfaceIndex, local.OriginalIPv6Gateway, local.OriginalIPv6Interface)
	}
	log.Printf("Refreshed local default route before connection: gateway=%s interface_index=%d ipv6_gateway=%s ipv6_interface_index=%d",
		local.OriginalGateway, local.OriginalInterfaceIndex, local.OriginalIPv6Gateway, local.OriginalIPv6Interface)
	publishRoute := func(next *config.Config) {
		next.OriginalGateway = local.OriginalGateway
		next.OriginalInterfaceIndex = local.OriginalInterfaceIndex
		next.OriginalIPv6Gateway = local.OriginalIPv6Gateway
		next.OriginalIPv6Interface = local.OriginalIPv6Interface
	}
	// The detected gateway is live state even when saving preferences fails.
	a.configState.UpdateRuntime(func(next *config.Config) error { publishRoute(next); return nil })
	if err := a.saveConfig(publishRoute); err != nil {
		log.Printf("Warning: failed to persist refreshed local route: %v", err)
	}
	return nil
}

func (a *app) setActiveBackend(backend string) {
	a.backendValue.Store(backend)
	if backend == "" {
		a.connectedSince.Store(0)
		a.routingReady.Store(false)
		a.routingFailure.Store(nil)
	} else {
		a.connectedSince.CompareAndSwap(0, time.Now().UnixNano())
	}
}

func (a *app) usingTun() bool {
	return a.currentBackend() == config.TrafficBackendOpenTun
}

func (a *app) cancelActiveRouteOps() {
	a.routeOpsMu.Lock()
	a.cancelRouteOps()
	a.routeOpsMu.Unlock()
}

func (a *app) resetRouteOpsContext(parent context.Context) {
	a.routeOpsMu.Lock()
	a.cancelRouteOps()
	a.routeOpsCtx, a.cancelRouteOps = context.WithCancel(parent)
	a.routeOpsMu.Unlock()
}

func (a *app) resetRouteOps() { a.resetRouteOpsContext(context.Background()) }

func (a *app) currentRouteOpsContext() context.Context {
	a.routeOpsMu.Lock()
	defer a.routeOpsMu.Unlock()
	return a.routeOpsCtx
}

func (a *app) cleanupProgress(done, total int) {
	if a.trayUI != nil && total > 0 && done > 0 {
		state := a.trayUI.Snapshot().State
		a.trayUI.SetStatusBusy(fmt.Sprintf("正在清理路由 %d/%d...", done, total))
		if state != "disconnecting" && state != "recovering" {
			state = "connecting"
		}
		a.trayUI.SetConnectionState(state, "routes", "", "")
	}
}

func (a *app) disconnectSession(reason string) error {
	a.disconnectMu.Lock()
	defer a.disconnectMu.Unlock()
	return a.connectFlow.disconnect(context.Background(), reason)
}

func (a *app) handleLocalNetworkChange(reason string) {
	state := a.vpnMon.State()
	connected := state == monitor.StateActive || state == monitor.StateConnected
	if !connected {
		log.Printf("Local network changed (%s); VPN is not connected, ignoring", reason)
		return
	}
	if a.currentBackend() == "" || a.autoRecoveryRunning.Load() {
		log.Printf("Local network changed (%s); another connection operation owns the session, ignoring", reason)
		return
	}
	if !a.modeSwitchMu.TryLock() {
		log.Printf("Local network changed (%s); connection lock is busy, ignoring", reason)
		return
	}
	defer a.modeSwitchMu.Unlock()
	if !a.manualConnectionBusy.CompareAndSwap(false, true) {
		return
	}
	defer func() {
		a.manualConnectionBusy.Store(false)
		a.publishDashboard(a.trayUI.Snapshot())
	}()

	checkCtx, cancelCheck := context.WithTimeout(context.Background(), 8*time.Second)
	route, routeErr := monitor.GetUplinkDefaultRouteContext(checkCtx)
	cancelCheck()
	current := uplink{Gateway: a.configSnapshot().OriginalGateway, InterfaceIndex: a.configSnapshot().OriginalInterfaceIndex}
	action := decideNetworkChange(reason, connected, current, route, routeErr)
	if action == networkChangeIgnore {
		if routeErr != nil {
			log.Printf("Local network changed (%s); uplink default route unavailable: %v", reason, routeErr)
		} else {
			log.Printf("Local network changed (%s); uplink unchanged (%s if %d), ignoring", reason, route.Gateway, route.InterfaceIndex)
		}
		return
	}
	if action == networkChangeVerify {
		// 唤醒后上行链路没变：先通过隧道探测，通就保留会话（短暂睡眠醒来
		// 隧道往往还活着），不通再整链重连。Cisco 后端没有探测手段，照旧重连。
		if a.usingTun() && tunnelPassesTrafficAfterResume(a.tunSession) {
			log.Printf("Local network changed (%s): uplink unchanged (%s if %d) and the tunnel still passes traffic; keeping the session", reason, route.Gateway, route.InterfaceIndex)
			return
		}
		log.Printf("Local network changed (%s): uplink unchanged but the tunnel could not be confirmed, reconnecting", reason)
	} else if routeErr != nil {
		log.Printf("Local network changed (%s): resumed without a known uplink, reconnecting", reason)
	} else {
		log.Printf("Local network changed (%s): uplink %s if %d -> %s if %d, reconnecting",
			reason, current.Gateway, current.InterfaceIndex, route.Gateway, route.InterfaceIndex)
	}

	active := a.connectionState.Snapshot()
	site, username, password := active.Site, active.Username, active.Password
	if site.Server == "" || username == "" || password == "" {
		log.Println("Network change reconnect skipped: active credentials are unavailable")
		return
	}
	a.suppressVPNDetection.Store(true)
	defer a.suppressVPNDetection.Store(false)
	a.recovery.resume()
	a.trayUI.SetStatusBusy("本地网络已切换，正在重连...")
	if err := a.disconnectSession("local network change"); err != nil {
		log.Printf("Disconnect before network-change reconnect failed: %v", err)
	}
	reconnectCtx, cancelReconnect := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelReconnect()
	if err := a.connectFinalSiteContext(reconnectCtx, site, username, password, "local network change"); err != nil {
		log.Printf("Reconnect after local network change failed: %v", err)
		if errors.Is(err, tun.ErrOpenConnectAuthentication) {
			a.trayUI.SetStatusError("登录认证失败（密码可能已修改），请重新登录")
			a.promptRelogin()
			return
		}
		a.trayUI.SetStatusError("网络切换后重连失败，请点击登录 / 重新连接")
		return
	}
	log.Printf("Reconnected after local network change (%s)", reason)
}

func (a *app) changeWhitelist(action dashboard.Action, value string) bool {
	// Keep mutations and refreshes ordered against reconnect/mode switching.
	// The callback acknowledges submission; completion is published separately.
	operation := func() {
		a.modeSwitchMu.Lock()
		defer a.modeSwitchMu.Unlock()
		a.whitelistUI.set("applying", "正在保存并应用白名单…")
		a.publishDashboard(a.trayUI.Snapshot())
		var changed bool
		err := a.configState.Update(func(next *config.Config) error {
			var err error
			changed, err = persistWhitelistChange(next, action, value, func(*config.Config) error { return nil })
			return err
		})
		if err != nil {
			log.Printf("Whitelist update failed: %v", err)
			a.whitelistUI.set("error", err.Error())
			a.publishDashboard(a.trayUI.Snapshot())
			return
		}
		if !changed {
			a.whitelistUI.set("unchanged", "白名单未更改：目标已存在、不在列表中或输入无效。")
			a.publishDashboard(a.trayUI.Snapshot())
			return
		}
		cfg := a.configSnapshot()
		a.tunSession.SetForeignWhitelist(cfg.ForeignDomains, cfg.ForeignCIDRs)
		a.tunSession.SetDirectWhitelist(cfg.DomesticDomains)
		state := a.vpnMon.State()
		result := whitelistRefreshResult(state == monitor.StateActive || state == monitor.StateConnected,
			cfg.IsDomesticDirect() != isDomesticWhitelistAction(action), a.usingTun(), a.tunSession.Active(), func() error {
				a.resetRouteOps()
				if !a.usingTun() {
					a.applySplitRoutes(true)
					if err := a.currentRouteOpsContext().Err(); err != nil {
						return err
					}
					if message := a.trayUI.Snapshot().LastError; message != "" {
						return fmt.Errorf("%s", message)
					}
					return nil // Static DNS/subdomain coverage is reported as unverified.
				}
				a.routeApplyMu.Lock()
				defer a.routeApplyMu.Unlock()
				direct, protected, err := a.tunDirectCIDRsForSite(a.currentRouteOpsContext(), a.connectionState.Snapshot().Site, false)
				if err != nil {
					a.reportRouteFailure(a.currentRouteOpsContext(), "白名单已保存，规则准备失败", 0)
					return err
				}
				a.trayUI.SetStatusBusy("正在刷新分流白名单规则…")
				if err := a.tunSession.Refresh(a.currentRouteOpsContext(), direct, protected, a.configSnapshot().SplitTunnelEnabled); err != nil {
					a.reportRouteFailure(a.currentRouteOpsContext(), "白名单已保存，TUN 规则刷新失败", 0)
					return err
				}
				a.trayUI.SetStatusTunActive()
				a.vpnMon.SetState(monitor.StateActive)
				a.completeRouteApplication(a.currentRouteOpsContext())
				return nil
			})
		a.whitelistUI.set(result.Status, result.Message)
		a.publishDashboard(a.trayUI.Snapshot())
	}
	select {
	case a.whitelistQueue <- operation:
		return true
	default:
		a.whitelistUI.set("error", "白名单请求队列已满，本次未提交，请稍后重试。")
		a.publishDashboard(a.trayUI.Snapshot())
		return false
	}
}

func (a *app) requestDisconnect(source string) error {
	a.recovery.stop()
	if progress := a.manualProgress.Load(); progress != nil {
		progress.Cancel()
	}
	a.cancelActiveRouteOps()
	a.modeSwitchMu.Lock()
	defer a.modeSwitchMu.Unlock()
	return a.disconnectSession(source)
}

func (a *app) measureSites(reason string) {
	if !a.maintenanceBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer func() { a.maintenanceBusy.Store(false); a.publishDashboard(a.trayUI.Snapshot()) }()
		sites := a.configSnapshot().VPNSites
		a.maintenanceMessage.Store(fmt.Sprintf("正在测速 %d 个节点（只做 TCP 握手，不断开当前连接）…", len(sites)))
		a.publishDashboard(a.trayUI.Snapshot())
		ctx, cancel := context.WithTimeout(context.Background(), siteLatencyBudget)
		defer cancel()
		var localIP net.IP
		if uplink, err := monitor.GetUplinkDefaultRouteContext(ctx); err == nil {
			localIP = net.ParseIP(uplink.InterfaceIP)
		}
		results := measureSiteLatency(ctx, sites, tcpLatencyProbe(localIP, siteLatencyDialTimeout), siteLatencyAttempts)
		reachable := a.latencyStore.record(results, time.Now())
		if err := a.latencyStore.save(); err != nil {
			log.Printf("Unable to save site latency: %v", err)
		}
		log.Printf("Site latency measured (%s): %d/%d sites reachable", reason, reachable, len(results))
		a.maintenanceMessage.Store(fmt.Sprintf("节点测速完成：%d/%d 个节点可连通。延迟是本机到节点服务器的 TCP 握手时间，不等于访问网站的速度。", reachable, len(results)))
	}()
}
