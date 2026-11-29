package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/user/anyconnect-split/internal/autostart"
	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/credential"
	"github.com/user/anyconnect-split/internal/dashboard"
	"github.com/user/anyconnect-split/internal/diagnostics"
	"github.com/user/anyconnect-split/internal/installation"
	"github.com/user/anyconnect-split/internal/logging"
	"github.com/user/anyconnect-split/internal/monitor"
	"github.com/user/anyconnect-split/internal/netwatch"
	"github.com/user/anyconnect-split/internal/route"
	"github.com/user/anyconnect-split/internal/tray"
	"github.com/user/anyconnect-split/internal/tun"
	"github.com/user/anyconnect-split/internal/ui"
	"github.com/user/anyconnect-split/internal/vpn"
)

// 这个文件放启动序列：main() 只建 app 然后调用 run()，run() 按启动步骤顺序
// 调用下面的方法。每一步只做一件事，顺序改了要重新确认依赖。

func (a *app) run() {
	// 信号辅助进程模式：只给后台进程发 CTRL_BREAK 然后退出。必须在单实例检查、
	// 提权和日志初始化之前处理，否则会被当成“再次启动”去唤起管理台。
	if handled, code := tun.RunSignalHelperIfRequested(os.Args[1:]); handled {
		os.Exit(code)
	}

	if !a.startupProcess() {
		return
	}
	defer a.closeLog()
	a.startupConfig()
	a.startupRuntime()
	a.startupCleanup()
	a.startupGateways()
	a.startupMonitor()
	a.startupRouting()
	a.startupServe()
}

func (a *app) startupProcess() bool {
	// 0. 记录启动时的激活请求基线，用来区分“上一次运行留下的旧请求”。
	a.activationBaseline = readActivationRequest()

	// 1. 已有实例在运行：请求它把管理台带到前台，然后退出。
	// 这一步必须在提权之前，否则用户每次双击桌面图标都要先过一遍 UAC。
	if runningInstanceExists() {
		if err := requestDashboardActivation(); err != nil {
			log.Printf("Failed to request dashboard from the running instance: %v", err)
		}
		os.Exit(0)
	}

	// 2. 管理员权限检查
	if !isAdmin() {
		exe, _ := os.Executable()
		workDir := filepath.Dir(exe)
		verb := "runas"
		verbPtr, _ := windows.UTF16PtrFromString(verb)
		exePtr, _ := windows.UTF16PtrFromString(exe)
		cwdPtr, _ := windows.UTF16PtrFromString(workDir)
		windows.ShellExecute(0, verbPtr, exePtr, nil, cwdPtr, windows.SW_NORMAL)
		os.Exit(0)
	}

	// 3. 单实例检查
	ensureSingleInstance()

	// 隐藏控制台窗口（替代 -H windowsgui，避免 systray 兼容性问题）
	hideConsole()

	// 4. 日志初始化
	a.logErrors = log.New(os.Stderr, "Log storage error: ", log.LstdFlags)
	var err error
	a.logWriter, err = logging.NewDailyWriter(baseDir(), a.reportLogError)
	if err != nil {
		a.logErrors.Print(err)
		showErrorDialog("无法创建日志", "请检查安装目录的写入权限和磁盘空间。\n"+err.Error())
		return false
	}
	log.SetOutput(a.logWriter)
	a.logMaintenanceCtx, a.stopLogMaintenance = context.WithCancel(context.Background())
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-a.logMaintenanceCtx.Done():
				return
			case <-ticker.C:
				// Maintain reports other errors through reportLogError.
				if err := a.logWriter.Maintain(); errors.Is(err, os.ErrClosed) {
					return
				}
				a.checkLogCapacity()
			}
		}
	}()
	log.Println("AnyConnect Split Tunnel starting...")
	a.checkLogCapacity()
	ensureAppIcon()
	return true
}

func (a *app) startupConfig() {
	// 5. 加载配置
	cfg, err := config.Load()
	a.cfg = cfg
	if err != nil {
		// 之后的对账逻辑会 Save；先备份原文件，备份不了就退出，绝不覆盖。
		message, mustExit := configLoadRecovery(err, config.Path(), time.Now(), config.BackupCorruptConfig)
		log.Printf("Warning: failed to load config: %v", err)
		if mustExit {
			showErrorDialog("配置文件不可用", message)
			a.closeLog()
			os.Exit(1)
		}
		log.Printf("Original config backed up; continuing with defaults")
		go showErrorDialog("配置文件已损坏", message)
		a.cfg = config.DefaultConfig()
	}
	// 开机自启任务的校正（autostart.Reconcile）放到托盘就绪之后的后台执行，见下文。

	// 6. 检测 vpncli.exe 路径
	cliPath, cliErr := config.ResolveVPNCLIPath(a.cfg.VPNCLIPath)
	a.cliPath = cliPath
	if cliErr != nil {
		log.Printf("Cisco client discovery: %v", cliErr)
		if a.cfg.TrafficBackend == config.TrafficBackendCiscoStatic {
			showErrorDialog("Cisco 客户端不可用", cliErr.Error())
			os.Exit(1)
		}
	} else if a.cfg.VPNCLIPath != a.cliPath {
		a.cfg.VPNCLIPath = a.cliPath
		if err := a.cfg.Save(); err != nil {
			log.Printf("Unable to save resolved Cisco client path: %v", err)
		}
	}

}

func (a *app) startupRuntime() {
	// 7. 等待 Windows 桌面就绪后再启动托盘
	log.Println("Waiting for Windows desktop ready (Shell_TrayWnd)...")
	if !waitForDesktopReady(60 * time.Second) {
		log.Println("WARNING: Desktop not ready after 60s, starting tray anyway...")
	} else {
		log.Println("Desktop ready, starting tray...")
	}

	a.dataDir = filepath.Join(baseDir(), "data")
	// data 目录里既有运行状态也有管理台命令通道的落地文件（A2）。装在 Program
	// Files 之外时父目录权限很松，先把目录收紧到 SYSTEM/Administrators/当前用户。
	if err := os.MkdirAll(a.dataDir, 0755); err != nil {
		log.Printf("Failed to create data directory: %v", err)
	} else if err := installation.RestrictDirectory(a.dataDir); err != nil {
		log.Printf("Failed to restrict data directory permissions: %v", err)
	}
	// 节点延迟来自“节点测速”（TCP 握手，不断开当前连接），落盘后重启仍可显示。
	a.latencyStore = newSiteLatencyStore(filepath.Join(a.dataDir, "site-latency.json"))
	a.configState = config.NewRuntime(a.cfg)
	a.configSnapshot = a.configState.Snapshot
	a.dashboardStore = dashboard.NewStore(a.dataDir)
	a.whitelistUI = &whitelistRuntime{}
	a.maintenanceMessage.Store("")
	a.networkHealth.Store("尚未检查；连接进程存在不代表业务可用")
	a.backendValue.Store("")
	// dashboardPublisher 在管理台控制器建好之后才有值。之后的快照必须经过
	// controller.UpdateSnapshot：它写文件并推给已连接的管理台。以前这里只写
	// 文件，推送管道一帧都收不到，而管理台连上推送后就不再读文件，界面会停住。
	// 托盘“添加分流规则…”：先在快照里放一个新的请求编号，再打开（或前置）管理台；
	// 管理台看到新编号后自己打开规则窗口。域名和 IP/CIDR 在那里同一个输入框识别。
	a.trayUI = tray.New(tray.Actions{
		OnOpenDashboard: a.showDashboard,
		OnAddRule:       a.openRulesWindow,
		OnContactAuthor: tray.ShowContactAuthor,
		OnConfirmQuit:   confirmQuitDialog,
		OnQuit: func() {
			log.Println("Quitting (early)...")
			a.exitApp()
		},
		OnViewLog: a.viewLog,
	}, a.configSnapshot().AutoStart)
	a.trayUI.SetSplitMode(a.configSnapshot().SplitMode)
	a.trayUI.SetStatusListener(a.publishDashboard)
	a.trayUI.SetInitialTooltip("AnyConnect Split Tunnel - 初始化中...")
	go func() {
		runTrayLoop(a.trayUI.Run)
		a.exitApp()
	}()
	a.trayUI.WaitReady()
	log.Println("Tray initialized successfully")
	// 开机自启任务的目标路径校正放到后台：它要跑 schtasks 和一次 PowerShell，
	// 以前在托盘出现、开始连接之前同步执行，每次启动多等 2–3 秒。它和连接无关；
	// 用户这时手动切换开机自启会等它做完（同一把锁），不会互相覆盖。
	go func() {
		a.autoStartMu.Lock()
		defer a.autoStartMu.Unlock()
		actual, err := autostart.Reconcile()
		if err != nil {
			log.Printf("Warning: failed to refresh autostart task target: %v", err)
		}
		if a.configSnapshot().AutoStart != actual {
			if err := a.saveConfig(func(next *config.Config) { next.AutoStart = actual }); err != nil {
				log.Printf("Unable to save reconciled autostart state: %v", err)
			}
		}
		a.trayUI.SetAutoStartEnabled(actual)
	}()
	// 已有实例需要管理台时（用户又双击了一次桌面图标），把它的窗口拿到前台。
	watchDashboardActivation(a.activationBaseline, a.showDashboard)

	// Show the first login before connection preparation can wait on Cisco or the network.
	a.trayUI.SetStatusBusy("等待用户登录...")
	site, user, pass, ok := connectionInput(a.configSnapshot(), a.currentSites(), true, a.saveLoginConfig)
	if !ok {
		log.Println("User cancelled login dialog")
		a.exitApp()
	}
	a.selectedSite, a.loginUsername, a.loginPassword = site, user, pass
	a.manualConnectionBusy.Store(true)
	a.modeSwitchMu.Lock()
	progress, err := a.beginConnectionProgress(a.selectedSite)
	if err != nil {
		showErrorDialog("无法显示连接进度", err.Error())
		a.exitApp()
	}
	a.initialProgress = progress
	a.initialCtx = connectionProgressContext(a.initialProgress)
	a.trayUI.SetStatusBusy("正在初始化...")

}

func (a *app) startupCleanup() {
	// 8. 清理残留 Cisco 会话。只在确实需要时做：固定用 Cisco 后端，或者 Cisco
	// 网卡已连接 / 路由表里有它的默认路由。以前只要装了 Cisco 客户端就无条件执行
	// （vpncli disconnect 最长 20 秒，结束 Cisco 界面后再固定等 2 秒），用 TUN
	// 后端的人每次启动都白等。auto 模式回退到 Cisco 时，连接前还会再清理一次。
	if a.cliPath != "" {
		if a.configSnapshot().TrafficBackend == config.TrafficBackendCiscoStatic || monitor.CiscoSessionEvidence() {
			a.initialProgress.Update(0, 0, "清理旧连接", "正在清理上次 Cisco 会话，准备检查本机网络")
			vpn.PrepareForNewConnectionContext(a.initialCtx, a.cliPath)
		} else {
			log.Println("Cisco client has no active session; skipping pre-connect Cisco cleanup")
		}
	}
	if a.initialProgress.Err() != nil {
		a.stopInitialConnection()
	}

}

func (a *app) startupGateways() {
	// 9. 并发初始化: IPv4/IPv6 网关检测 + 桌面快捷方式 + 站点 IP 预解析
	a.protectedServerIPs = make(map[string][]net.IP)

	// 9a. IPv4 + IPv6 网关并发检测
	a.initialProgress.Update(0, 0, "检查本机网关", "正在并行检查本地 IPv4 和 IPv6 默认网关")
	a.gatewayWg.Add(2)
	go func() {
		defer a.gatewayWg.Done()
		if r, err := waitForLocalDefaultRouteContext(a.initialCtx, 15*time.Second); err != nil {
			log.Printf("Warning: could not detect local default route before VPN connect: %v", err)
			a.gatewayChecked(false, "本地 IPv4 网关检查未找到可用网关")
		} else {
			a.configState.UpdateRuntime(func(next *config.Config) error {
				next.OriginalGateway = r.Gateway
				next.OriginalInterfaceIndex = r.InterfaceIndex
				return nil
			})
			log.Printf("Detected local default route: gateway=%s interface_ip=%s interface_index=%d",
				r.Gateway, r.InterfaceIP, r.InterfaceIndex)
			a.gatewayChecked(false, "本地 IPv4 默认网关已确认")
		}
	}()
	go func() {
		defer a.gatewayWg.Done()
		if r, err := monitor.GetDefaultIPv6RouteContext(a.initialCtx); err != nil {
			log.Printf("IPv6 local default route unavailable, IPv6 split routes will be skipped: %v", err)
			a.configState.UpdateRuntime(func(next *config.Config) error {
				next.OriginalIPv6Gateway = ""
				next.OriginalIPv6Interface = 0
				return nil
			})
			a.gatewayChecked(true, "未检测到 IPv6 默认网关，本次跳过 IPv6 分流")
		} else {
			a.configState.UpdateRuntime(func(next *config.Config) error {
				next.OriginalIPv6Gateway = r.Gateway
				next.OriginalIPv6Interface = r.InterfaceIndex
				return nil
			})
			log.Printf("Detected local IPv6 default route: gateway=%s interface_index=%d",
				r.Gateway, r.InterfaceIndex)
			a.gatewayChecked(true, "本地 IPv6 默认网关已确认")
		}
	}()

	// 9c. 桌面快捷方式（后台, 5 秒超时，失败仅 log）
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ensureDesktopShortcut(ctx)
	}()

	// 9d. 并发预解析所有站点 VPN 服务器 IP
	go func() {
		var resolveWg sync.WaitGroup
		for _, site := range a.currentSites() {
			if site.Server == "" {
				continue
			}
			resolveWg.Add(1)
			go func(s ui.Site) {
				defer resolveWg.Done()
				a.cacheServerIPs(s)
			}(site)
		}
		resolveWg.Wait()
		log.Printf("Pre-resolved %d site server IPs", len(a.currentSites()))
	}()

	// 等待网关检测完成（TUN session 和路由管理依赖网关信息）
	a.gatewayWg.Wait()
	if a.initialProgress.Err() != nil {
		a.stopInitialConnection()
	}
	if err := a.saveConfig(func(*config.Config) {}); err != nil {
		log.Printf("Unable to save detected gateways: %v", err)
	}

	// 创建 TUN session（需要网关信息就绪）
	a.tunSession = tun.New(tun.Options{
		OpenConnectPath:     a.configSnapshot().OpenConnectPath,
		SingBoxPath:         a.configSnapshot().SingBoxPath,
		DataDir:             a.dataDir,
		LocalGateway:        a.configSnapshot().OriginalGateway,
		LocalInterfaceIndex: a.configSnapshot().OriginalInterfaceIndex,
		DirectDomains:       append([]string(nil), a.configSnapshot().DomesticDomains...),
		ForeignDomains:      a.configSnapshot().ForeignDomains,
		ForeignCIDRs:        a.configSnapshot().ForeignCIDRs,
		SplitMode:           a.configSnapshot().SplitMode,
		SingBoxLogLevel:     a.configSnapshot().LogLevel,
		LocalDNSServer:      a.configSnapshot().LocalDNSServer,
	})
	// Route state is refreshed before every connection. Windows can assign a
	// different interface index after a reboot or adapter reconnect.
	a.currentBackend = a.dashboardBackend
	a.connectionState = &connectionRuntime{}
	// Initialize route manager
	a.routeMgr = route.NewManager(
		a.configSnapshot().OriginalGateway,
		a.configSnapshot().OriginalInterfaceIndex,
		a.configSnapshot().OriginalIPv6Gateway,
		a.configSnapshot().OriginalIPv6Interface,
		a.dataDir,
	)
	a.liveRouteCount = a.routeMgr.GetAppliedRouteCount
	a.routeCounter.Store(&a.liveRouteCount)
	// 注意：CleanupStaleRoutes 移至 tray 启动后异步执行，避免阻塞主 goroutine

}

func (a *app) startupMonitor() {
	// 10. 初始化 VPN 监控
	a.vpnMon = monitor.NewWithStatusDetector(func() monitor.VPNPresence {
		if a.suppressVPNDetection.Load() {
			return monitor.PresenceUnknown
		}
		if a.usingTun() {
			return a.tunSession.Presence()
		}
		if a.cliPath == "" {
			return monitor.PresenceUnknown
		}
		return vpn.ConnectionPresence(a.cliPath, 5*time.Second)
	})
	a.routeOpsCtx, a.cancelRouteOps = context.WithCancel(a.initialCtx)

	// 连接/断开/自动恢复的编排搬到 connect_flow.go（拆分第 2 步），这里只装配依赖。
	// 全部分支都走 connectFlow，main() 不再直接调 tun/vpn 的连接函数。
	a.connectFlow = newConnectFlow(connectFlowDeps{
		Config:            a.configSnapshot,
		Tray:              a.trayUI,
		Monitor:           a.vpnMon,
		Tun:               a.tunSession,
		Routes:            a.routeMgr,
		Backend:           a.currentBackend,
		SetBackend:        a.setActiveBackend,
		RefreshLocalRoute: a.refreshLocalRoute,
		ISPProxy: func(site ui.Site) (*tun.ISPProxyOptions, error) {
			return ispProxyOptionsForSite(a.configSnapshot(), site, credential.Read)
		},
		Progress:             updateConnectionProgress,
		ReportFailure:        a.reportConnectionFailure,
		CleanupProgress:      a.cleanupProgress,
		VPNCLIPath:           a.cliPath,
		RouteOpsCtx:          a.currentRouteOpsContext,
		CancelRouteOps:       a.cancelActiveRouteOps,
		ResetRouteOps:        a.resetRouteOps,
		ResetRouteOpsCtx:     a.resetRouteOpsContext,
		CacheServerIPs:       a.cacheServerIPs,
		ProtectedIPs:         a.allProtectedServerIPs,
		ConnectionState:      a.connectionState,
		Recovery:             &a.recovery,
		AutoRecoveryRunning:  &a.autoRecoveryRunning,
		SuppressVPNDetection: &a.suppressVPNDetection,
		ManualConnectionBusy: &a.manualConnectionBusy,
		ModeSwitchMu:         &a.modeSwitchMu,
		Publish:              func() { a.publishDashboard(a.trayUI.Snapshot()) },
		CredentialRejected:   a.promptRelogin,
	})
	a.connectFlow.deps.TunRules = a.connectFlow.tunDirectCIDRsForSite
	a.connectFlow.deps.ProtectedCIDRs = a.connectFlow.protectedServerCIDRs
	// 下面这几个别名同时被 routeApplierDeps 和托盘/管理台动作使用。
	a.tunDirectCIDRsForSite = a.connectFlow.tunDirectCIDRsForSite
	a.protectedServerCIDRs = a.connectFlow.protectedServerCIDRs
	a.targetBaseSplitCIDRs = a.connectFlow.targetBaseSplitCIDRs
	a.targetSplitCIDRs = a.connectFlow.targetSplitCIDRs
	a.connectWithBestBackendContext = a.connectFlow.connect
	for {
		log.Printf("User selected site: %s (%s)", a.selectedSite.Name, a.selectedSite.Server)
		a.cacheServerIPs(a.selectedSite)

		// 9. 连接 VPN
		log.Println("Connecting to VPN...")
		backend, err := a.connectWithBestBackendContext(a.initialCtx, a.selectedSite, a.loginUsername, a.loginPassword)
		if err != nil {
			progressErr := a.initialProgress.Err()
			if progressErr != nil {
				a.initialProgress.Cancel()
				_ = a.finishConnectionProgress(a.initialProgress)
				if !errors.Is(progressErr, context.Canceled) {
					showErrorDialog("连接进度异常", progressErr.Error())
				}
				a.exitApp()
			}
			log.Printf("VPN connection failed: %v", err)
			a.reportConnectionFailure(a.initialCtx, err)
			retry := a.initialProgress.WaitFailureDecision()
			_ = a.finishConnectionProgress(a.initialProgress)
			if !retry {
				a.exitApp()
			}
			site, user, pass, ok := connectionInput(a.configSnapshot(), a.currentSites(), false, a.saveLoginConfig)
			a.selectedSite, a.loginUsername, a.loginPassword = site, user, pass
			if !ok {
				log.Println("User cancelled login dialog")
				a.exitApp()
			}
			progress, err := a.beginConnectionProgress(a.selectedSite)
			if err != nil {
				showErrorDialog("无法显示连接进度", err.Error())
				a.exitApp()
			}
			a.initialProgress = progress
			a.initialCtx = connectionProgressContext(a.initialProgress)
			continue
		}
		log.Printf("VPN connected with backend: %s", backend)
		a.connectionState.Set(a.selectedSite, a.loginUsername, a.loginPassword)
		break
	}
	log.Println("VPN connected successfully")

}

func (a *app) startupRouting() {
	// 路由应用（TUN 刷新规则文件 / 静态后端写路由表）搬到 route_apply.go：
	// 这里只做依赖装配，main() 不再承载这段最容易出错的逻辑。
	if a.trayUI != nil {
		a.traySink = a.trayUI
		a.traySnapshot = a.trayUI.Snapshot
	}
	a.routeApplier = newRouteApplier(routeApplierDeps{
		Mu:               &a.routeApplyMu,
		Backend:          a.currentBackend,
		Config:           a.configSnapshot,
		Connection:       a.connectionState.Snapshot,
		RouteOpsCtx:      a.currentRouteOpsContext,
		Tray:             a.traySink,
		TraySnapshot:     a.traySnapshot,
		Monitor:          a.vpnMon,
		Routes:           a.routeMgr,
		Tun:              a.tunSession,
		WhitelistApplied: a.whitelistUI.appliedIfPending,
		Progress:         updateConnectionProgress,
		ReportFailure:    a.reportRouteFailure,
		Complete:         a.completeRouteApplication,
		CleanupProgress:  a.cleanupProgress,
		TunRules:         a.tunDirectCIDRsForSite,
		StaticRules:      a.targetSplitCIDRs,
		ProtectedCIDRs:   a.protectedServerCIDRs,
		ProtectedIPs:     a.allProtectedServerIPs,
		VPNRoute:         monitor.GetVPNDefaultRoute,
	})
	a.applySplitRoutes = a.routeApplier.apply

	// 断开/切换线路/自动恢复是对 connectFlow 的薄封装；断开互斥锁留在这一层，
	// 保证托盘、管理台、恢复流程之间仍然串行。
	a.connectFinalSiteContext = a.connectFlow.connectFinalSite
	a.connectFinalSite = a.connectFlow.connectFinalSiteBackground
	a.recoverUnexpectedDisconnect = a.connectFlow.recover
	// 监听本地网络变化。Wi-Fi 和有线互切、休眠唤醒之后，OpenConnect 还绑在
	// 旧网卡/旧网关上，而进程还活着，monitor 只看到进程存在，最长可能断网
	// 约 5 分钟（OpenConnect 自己的 reconnect-timeout）。这里主动重连一次。

}

func (a *app) startupServe() {
	a.networkWatcher = netwatch.New(netwatch.Options{
		Debounce: netwatch.DefaultDebounce,
		OnChange: func(reason string) {
			defer func() {
				if recovered := recover(); recovered != nil {
					log.Printf("Network change handler panicked: %v", recovered)
				}
			}()
			a.handleLocalNetworkChange(reason)
		},
	})
	if err := a.networkWatcher.Start(); err != nil {
		log.Printf("Local network watcher unavailable: %v", err)
	}

	// 隧道健康巡检：进程还活着但数据面已经不通时，monitor 的 Presence 看不出来（R2）。
	// 这里只负责把状态推到 Degraded，清理和重连复用上面的状态机。
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if !a.usingTun() || a.vpnMon.State() != monitor.StateActive {
				continue
			}
			if a.tunSession.Health() != tun.TunnelHealthDegraded {
				continue
			}
			log.Printf("Tunnel health check decided to recover: %s", a.tunSession.HealthDetail())
			a.vpnMon.SetState(monitor.StateDegraded)
		}
	}()

	// Define tray actions
	a.whitelistQueue = make(chan func(), 32)
	go func() {
		for operation := range a.whitelistQueue {
			operation()
		}
	}()

	// requestDisconnect 是用户主动断开的唯一入口；source 只用于日志，
	// 区分托盘和管理台（以前管理台发起的断开也记成 “tray menu”）。
	// measureSites 对全部节点做一次 TCP 握手测速，不断开当前连接；结果写进
	// 管理台的线路说明并落盘。和节点同步、诊断共用“维护中”标志，互不重叠。

	a.wireTray()
	a.wireDashboard()
	a.watchState()
}

// wireTray 把托盘菜单的动作接上（这时所有依赖都已就绪）。
func (a *app) wireTray() {
	a.actions = tray.Actions{
		OnDisconnect: func() error { return a.requestDisconnect("tray menu") },
		OnReconnect: func() {
			if !a.modeSwitchMu.TryLock() {
				return
			}
			defer a.modeSwitchMu.Unlock()
			if !a.manualConnectionBusy.CompareAndSwap(false, true) {
				return
			}
			defer func() { a.manualConnectionBusy.Store(false); a.publishDashboard(a.trayUI.Snapshot()) }()
			a.publishDashboard(a.trayUI.Snapshot())
			log.Println("Reconnecting VPN...")
			site, user, pass, ok := reconnectInput(a.configSnapshot(), a.currentSites(), a.connectionState.Snapshot, a.saveLoginConfig)
			if !ok {
				log.Println("User cancelled reconnect dialog")
				return
			}
			a.selectedSite, a.loginUsername, a.loginPassword = site, user, pass
			progress, err := a.beginConnectionProgress(a.selectedSite)
			if err != nil {
				showErrorDialog("无法显示连接进度", err.Error())
				return
			}
			ctx := connectionProgressContext(progress)
			if progress.Err() != nil {
				_ = a.finishConnectionProgress(progress)
				return
			}
			progress.Update(0, 0, "断开旧连接", "正在断开旧连接，准备重新登录")
			if err := a.disconnectSession("reconnect"); err != nil {
				log.Printf("Reconnect disconnect failed: %v", err)
				a.reportConnectionFailure(ctx, err)
				_ = a.finishConnectionProgress(progress)
				return
			}
			if progress.Err() != nil {
				_ = a.finishConnectionProgress(progress)
				return
			}
			a.resetRouteOpsContext(ctx)
			log.Printf("Reconnecting to %s (%s)", a.selectedSite.Name, a.selectedSite.Server)
			a.cacheServerIPs(a.selectedSite)
			backend, err := a.connectWithBestBackendContext(ctx, a.selectedSite, a.loginUsername, a.loginPassword)
			if err != nil {
				a.cancelActiveRouteOps()
				progressErr := progress.Err()
				if progressErr != nil {
					progress.Cancel()
					_ = a.finishConnectionProgress(progress)
					a.trayUI.SetStatusIdle()
					if !errors.Is(progressErr, context.Canceled) {
						showErrorDialog("连接进度异常", progressErr.Error())
					}
					return
				}
				log.Printf("Reconnect failed: %v", err)
				a.reportConnectionFailure(ctx, err)
				_ = a.finishConnectionProgress(progress)
				return
			}
			log.Printf("Reconnected with backend: %s", backend)
			a.connectionState.Set(a.selectedSite, a.loginUsername, a.loginPassword)
			a.trayUI.SetCurrentSite(a.selectedSite.Name)
			a.vpnMon.SetState(monitor.StateConnected)
			a.applySplitRoutes(false)
			if closeErr := a.finishConnectionProgress(progress, func() error {
				if a.currentBackend() != "" {
					return a.disconnectSession("cancelled login")
				}
				return nil
			}); closeErr != nil {
				if !errors.Is(closeErr, context.Canceled) {
					showErrorDialog("连接进度异常", closeErr.Error())
				}
			}
		},
		OnSetSplitMode: func(mode string) {
			if a.manualConnectionBusy.Load() {
				return
			}
			go func() {
				a.modeSwitchMu.Lock()
				defer a.modeSwitchMu.Unlock()
				if a.manualConnectionBusy.Load() {
					a.publishDashboard(a.trayUI.Snapshot())
					return
				}
				a.splitModeChangeMu.Lock()
				defer a.splitModeChangeMu.Unlock()

				var changed bool
				err := a.configState.Update(func(next *config.Config) error {
					var err error
					changed, err = persistSplitMode(next, mode, func() error { return nil })
					return err
				})
				if err != nil {
					log.Printf("Failed to save split mode %q: %v", mode, err)
					a.trayUI.SetStatusError("分流模式保存失败")
					return
				}
				if !changed {
					return
				}

				a.tunSession.SetSplitMode(a.configSnapshot().SplitMode)
				a.trayUI.SetSplitMode(a.configSnapshot().SplitMode)
				log.Printf("Split mode changed to %s", a.configSnapshot().SplitMode)

				state := a.vpnMon.State()
				if state != monitor.StateActive && state != monitor.StateConnected {
					return
				}
				if a.usingTun() && !a.tunSession.Active() {
					a.trayUI.SetStatusError("分流模式已保存，TUN 未就绪，请重新连接")
					return
				}

				a.trayUI.SetStatusBusy("正在切换分流模式...")
				a.resetRouteOps()
				a.applySplitRoutes(true)
			}()
		},
		OnViewLog: a.viewLog,
		OnAddRule: a.openRulesWindow,
		OnToggleAuto: func(enabled bool) error {
			a.autoStartMu.Lock()
			defer a.autoStartMu.Unlock()
			if err := setAutoStart(enabled); err != nil {
				log.Printf("Failed to update autostart: %v", err)
				a.trayUI.SetStatusError("开机自启设置失败")
				return err
			}
			if err := a.saveConfig(func(next *config.Config) { next.AutoStart = enabled }); err != nil {
				return err
			}
			a.trayUI.SetAutoStartEnabled(enabled)
			return nil
		},
		OnOpenDashboard: a.showDashboard,
		OnContactAuthor: tray.ShowContactAuthor,
		OnConfirmQuit:   confirmQuitDialog,
		OnQuit: func() {
			log.Println("Quitting application...")
			a.recovery.stop()
			if progress := a.manualProgress.Load(); progress != nil {
				progress.Cancel()
			}
			a.cancelActiveRouteOps()
			a.trayUI.SetStatusBusy("正在退出...")
			done := make(chan struct{})
			go func() {
				a.modeSwitchMu.Lock()
				defer a.modeSwitchMu.Unlock()
				a.vpnMon.Stop()
				a.disconnectSession("quit")
				if err := a.saveConfig(func(*config.Config) {}); err != nil {
					log.Printf("Unable to save config before exit: %v", err)
				}
				close(done)
			}()
			select {
			case <-done:
				log.Println("Quit cleanup completed")
			case <-time.After(35 * time.Second):
				log.Println("Quit cleanup timed out, forcing process exit")
			}
			a.exitApp()
		},
	}

	// Update tray with full actions (now that all dependencies are ready)
	a.reconnect = a.actions.OnReconnect
	a.reconnectAction.Store(&a.reconnect)
	a.trayUI.SetActions(a.actions)
	a.trayUI.SetCurrentSite(a.connectionState.Snapshot().Site.Name)
}

// wireDashboard 建管理台控制器并启动命名管道与快照推送。
func (a *app) wireDashboard() {
	a.dashboardController = dashboard.NewController(a.dashboardStore, dashboard.Actions{
		OnDisconnect: func() {
			go func() {
				if err := a.requestDisconnect("dashboard"); err != nil {
					log.Printf("Dashboard disconnect failed: %v", err)
					a.trayUI.SetStatusError("断开 VPN 失败")
				}
			}()
		},
		OnReconnect: func() {
			go a.actions.OnReconnect()
		},
		OnSelectSite: func(name string) {
			state := a.trayUI.Snapshot().State
			if state == "connecting" || state == "recovering" || state == "disconnecting" {
				return
			}
			if !a.modeSwitchMu.TryLock() {
				return
			}
			if !a.manualConnectionBusy.CompareAndSwap(false, true) {
				a.modeSwitchMu.Unlock()
				return
			}
			a.recovery.resume()
			a.publishDashboard(a.trayUI.Snapshot())
			go func() {
				defer a.modeSwitchMu.Unlock()
				defer func() { a.manualConnectionBusy.Store(false); a.publishDashboard(a.trayUI.Snapshot()) }()
				state := a.vpnMon.State()
				connected := state == monitor.StateActive || state == monitor.StateConnected
				active := a.connectionState.Snapshot()
				err := switchSelectedSite(a.currentSites(), name, active.Site.Name, active.Username, active.Password, connected,
					func() error { return a.disconnectSession("selected site") },
					func(site ui.Site, username, password string) error {
						return a.connectFinalSite(site, username, password, "selected site")
					})
				if err != nil {
					log.Printf("Site selection failed: %v", err)
					if errors.Is(err, tun.ErrOpenConnectAuthentication) {
						a.promptRelogin()
						return
					}
					showErrorDialog("切换站点未完成", err.Error())
					return
				}
				if err := a.saveConfig(func(next *config.Config) { next.PreferredSite = name }); err != nil {
					log.Printf("Save selected site failed: %v", err)
					showErrorDialog("线路已切换", "无法保存常用线路，下次启动可能仍使用原设置。")
				}
			}()
		},
		OnMeasureSites: func() { a.measureSites("dashboard") },
		OnSetSplitMode: func(mode string) {
			a.actions.OnSetSplitMode(mode)
		},
		OnAddForeignDomain:     func(value string) { a.changeWhitelist(dashboard.ActionAddForeignDomain, value) },
		OnAddForeignSite:       func(value string) { a.changeWhitelist(dashboard.ActionAddForeignSite, value) },
		OnAddForeignCIDR:       func(value string) { a.changeWhitelist(dashboard.ActionAddForeignCIDR, value) },
		OnRemoveForeignDomain:  func(value string) { a.changeWhitelist(dashboard.ActionRemoveForeignDomain, value) },
		OnRemoveForeignCIDR:    func(value string) { a.changeWhitelist(dashboard.ActionRemoveForeignCIDR, value) },
		OnAddDomesticDomain:    func(value string) { a.changeWhitelist(dashboard.ActionAddDomesticDomain, value) },
		OnAddDomesticCIDR:      func(value string) { a.changeWhitelist(dashboard.ActionAddDomesticCIDR, value) },
		OnRemoveDomesticDomain: func(value string) { a.changeWhitelist(dashboard.ActionRemoveDomesticDomain, value) },
		OnRemoveDomesticCIDR:   func(value string) { a.changeWhitelist(dashboard.ActionRemoveDomesticCIDR, value) },
		OnViewLog: func() {
			a.actions.OnViewLog()
		},
		OnSyncProfiles: func() {
			if !a.maintenanceBusy.CompareAndSwap(false, true) {
				return
			}
			go func() {
				defer func() { a.maintenanceBusy.Store(false); a.publishDashboard(a.trayUI.Snapshot()) }()
				a.maintenanceMessage.Store("正在读取本机 Cisco 节点配置...")
				a.publishDashboard(a.trayUI.Snapshot())
				current := append([]config.VPNSite(nil), a.configSnapshot().VPNSites...)
				preview, err := installedProfilePreview(current, os.Getenv("ProgramData"))
				if err != nil {
					a.maintenanceMessage.Store(err.Error())
					return
				}
				names, err := ui.PreviewProfileSync(preview)
				if err != nil {
					a.maintenanceMessage.Store("节点预览失败：" + err.Error())
					return
				}
				if len(names) == 0 {
					a.maintenanceMessage.Store("节点列表未更改。")
					return
				}
				if !a.modeSwitchMu.TryLock() {
					a.maintenanceMessage.Store("连接操作进行中，本次未保存，请稍后重新预览。")
					return
				}
				defer a.modeSwitchMu.Unlock()
				if a.manualConnectionBusy.Load() {
					a.maintenanceMessage.Store("连接操作进行中，本次未保存。")
					return
				}
				err = a.configState.Update(func(next *config.Config) error {
					return saveProfileSelection(next, preview, names, func() error { return nil })
				})
				if err != nil {
					a.maintenanceMessage.Store(err.Error())
					return
				}
				a.maintenanceMessage.Store(fmt.Sprintf("已保存 %d 个节点变更，下次连接生效；ISP 和独立节点已保留。", len(names)))
			}()
		},
		OnDiagnostics: func() {
			if !a.maintenanceBusy.CompareAndSwap(false, true) {
				return
			}
			go func() {
				defer func() { a.maintenanceBusy.Store(false); a.publishDashboard(a.trayUI.Snapshot()) }()
				a.maintenanceMessage.Store("正在只读检查网卡、路由、DNS 和 TCP 443（约 10 秒）...")
				a.publishDashboard(a.trayUI.Snapshot())
				snapshot, err := a.dashboardController.ReadSnapshot()
				if err != nil {
					a.maintenanceMessage.Store("无法读取诊断状态：" + err.Error())
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				presence := monitor.PresenceUnknown
				if snapshot.Backend == config.TrafficBackendOpenTun {
					presence = a.tunSession.Presence()
				}
				if snapshot.Backend == config.TrafficBackendCiscoStatic && a.cliPath != "" {
					presence = vpn.ConnectionPresence(a.cliPath, 2*time.Second)
				}
				health := networkDiagnostics(ctx, snapshot.Backend, presence, snapshot.RouteCount)
				a.networkHealth.Store(time.Now().Format("15:04:05") + " 已完成只读诊断，详见报告；结果仅代表采样时刻")
				logs := ""
				if path, pathErr := a.logWriter.Path(); pathErr == nil {
					logs, err = diagnosticLogTail(path)
				} else {
					err = pathErr
				}
				if err != nil {
					logs = "日志读取失败：" + err.Error()
				}
				report := diagnostics.Build(diagnostics.Report{GeneratedAt: time.Now(), Version: guardianVersion, Status: snapshot.StatusText, Site: snapshot.CurrentSite, Backend: snapshot.Backend, CLIPath: a.cliPath, Routes: snapshot.RouteCount, LastError: snapshot.LastError, Health: health}, logs)
				a.maintenanceMessage.Store("诊断完成，请在预览中检查并选择是否保存。")
				a.publishDashboard(a.trayUI.Snapshot())
				if err := ui.ShowDiagnostics(report); err != nil {
					a.maintenanceMessage.Store("诊断预览失败：" + err.Error())
				}
			}()
		},
		OnToggleAutoStart: func(enabled bool) {
			go func() {
				if err := a.actions.OnToggleAuto(enabled); err != nil {
					log.Printf("Dashboard autostart toggle failed: %v", err)
				}
			}()
		},
		OnContactAuthor: a.actions.OnContactAuthor,
		OnQuit:          a.actions.OnQuit,
	})
	// 管理台命令优先走命名管道：不落盘、不用轮询，管道 ACL 只放行
	// SYSTEM/Administrators/当前用户。文件通道保留为回退。
	if err := a.dashboardController.StartPipe(context.Background()); err != nil {
		log.Printf("Dashboard command pipe unavailable, falling back to command files: %v", err)
	}
	// 快照主动推送：管理台连上后由这里推帧，不再每秒读状态文件。
	if err := a.dashboardController.StartSnapshotPush(context.Background()); err != nil {
		log.Printf("Dashboard snapshot push unavailable, falling back to state file polling: %v", err)
	}
	a.dashboardPublisher.Store(a.dashboardController)
	a.publishDashboard(a.trayUI.Snapshot())
}

// watchState 跑状态机循环、首连完成后的路由应用，并常驻到进程结束。
func (a *app) watchState() {
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for range ticker.C {
			if err := a.dashboardController.ProcessPendingCommands(); err != nil {
				log.Printf("Dashboard command processing failed: %v", err)
			}
		}
	}()
	// 启动后测一次全部节点的延迟，让线路下拉框一开始就有数据。等首次连接和
	// 路由写入稳定下来再测，避免和连接过程争抢网络。
	go func() {
		time.Sleep(siteLatencyStartupDelay)
		a.measureSites("startup")
	}()

	// Handle VPN state changes in background
	go func() {
		for change := range a.vpnMon.StateChanges() {
			switch change.NewState {
			case monitor.StateConnected:
				log.Println("VPN connected detected")
				a.applySplitRoutes(false)

			case monitor.StateDegraded:
				// 进程还活着但隧道已经不通（DPD/探测判定）。先让界面说明情况，
				// 再走和意外断线一样的清理 + 重连流程。
				log.Printf("VPN tunnel degraded: %s", a.tunSession.HealthDetail())
				if a.trayUI != nil {
					a.trayUI.SetStatusError("连接质量异常，正在恢复...")
					a.trayUI.SetConnectionState("degraded", "recovery", "tunnel_unhealthy", "正在清理旧连接并自动恢复；可随时取消。")
				}
				a.vpnMon.SetState(monitor.StateCleaning)

			case monitor.StateCleaning:
				a.recoverUnexpectedDisconnect()
			}
		}
	}()

	// Apply split tunnel routes after tray is ready (with progress display)
	go func() {
		defer func() {
			defer func() {
				a.manualConnectionBusy.Store(false)
				a.modeSwitchMu.Unlock()
				a.publishDashboard(a.trayUI.Snapshot())
			}()
			if err := a.finishConnectionProgress(a.initialProgress, func() error {
				if a.currentBackend() != "" {
					return a.disconnectSession("cancelled initial login")
				}
				return nil
			}); err != nil {
				if !errors.Is(err, context.Canceled) {
					showErrorDialog("连接进度异常", err.Error())
				}
			}
		}()
		a.trayUI.WaitReady()

		if a.usingTun() {
			if a.routeMgr.HasStaleRoutes() {
				go func() {
					log.Println("TUN backend active; cleaning stale static routes in background")
					if a.trayUI != nil {
						a.trayUI.SetStatusBusy("TUN 已启用，正在后台清理旧路由...")
					}
					a.routeMgr.CleanupStaleRoutes()
					a.routeMgr.ForgetAppliedRoutes()
					if a.trayUI != nil && a.routingFailure.Load() == nil && a.usingTun() {
						a.trayUI.SetStatusTunActive()
					}
				}()
			}
			a.vpnMon.Start()
			a.applySplitRoutes(false)
			return
		}

		if a.routeMgr.HasStaleRoutes() {
			targetCIDRs, err := a.targetBaseSplitCIDRs()
			if err != nil {
				log.Printf("Could not validate stale route record against current whitelist: %v", err)
			} else if a.routeMgr.SavedRoutesCover(targetCIDRs) {
				if applied, count := a.routeMgr.AreRoutesApplied(targetCIDRs); applied {
					log.Printf("Base split routes already applied (%d saved routes), reusing existing routes", count)
					if a.currentBackend() == config.TrafficBackendCiscoStatic && a.configSnapshot().TrafficBackend != config.TrafficBackendCiscoStatic {
						a.trayUI.SetStatusStaticFallback(count)
					} else {
						a.trayUI.SetStatusActive(count)
					}
					a.vpnMon.Start()
					a.completeRouteApplication(a.initialCtx)
					return
				}
				log.Println("Saved route record covers target routes but active route table is incomplete")
			} else {
				log.Println("Saved route record does not cover current target routes, refreshing split routes")
			}

			a.trayUI.SetStatusBusy("正在清理旧分流路由...")
			a.routeMgr.CleanupStaleRoutes()
			a.routeMgr.ForgetAppliedRoutes()
		}
		a.vpnMon.Start()

		if a.configSnapshot().OriginalGateway == "" {
			log.Println("Warning: no original gateway configured, skipping route application")
			a.reportRouteFailure(a.initialCtx, "未检测到本地网关，分流未启用", 0)
			return
		}

		a.applySplitRoutes(false)
	}()

	// Block main goroutine forever (tray is already running in its own goroutine)
	select {}
}
