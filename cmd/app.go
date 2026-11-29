package main

import (
	"context"
	"log"
	"net"
	"sync"
	"sync/atomic"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/dashboard"
	"github.com/user/anyconnect-split/internal/logging"
	"github.com/user/anyconnect-split/internal/monitor"
	"github.com/user/anyconnect-split/internal/netwatch"
	"github.com/user/anyconnect-split/internal/route"
	"github.com/user/anyconnect-split/internal/tray"
	"github.com/user/anyconnect-split/internal/tun"
	"github.com/user/anyconnect-split/internal/ui"
)

// app 是主程序的全部长生命周期状态。以前这些是 main() 里的 100 个局部变量和闭包，
// 谁也说不清哪一段依赖哪一段；现在它们都是字段，启动序列拆成按注释编号的步骤方法，
// main() 只剩下“建 app、跑起来”。
//
// 字段保持小写：这个结构体只服务本进程，不对外暴露。
type app struct {
	// —— 进程准备与日志（启动步骤 0–4）——
	activationBaseline string
	logErrors          *log.Logger
	logErrorDialog     sync.Once
	logWriter          *logging.DailyWriter
	logMaintenanceCtx  context.Context
	stopLogMaintenance context.CancelFunc

	// —— 配置（步骤 5–7）——
	cfg            *config.Config
	dataDir        string
	latencyStore   *siteLatencyStore
	configState    *config.Runtime
	configSnapshot func() *config.Config

	// —— 管理台与状态（步骤 8）——
	dashboardStore       *dashboard.Store
	whitelistUI          *whitelistRuntime
	manualConnectionBusy atomic.Bool
	autoRecoveryRunning  atomic.Bool
	recovery             recoveryControl
	maintenanceBusy      atomic.Bool
	maintenanceMessage   atomic.Value
	networkHealth        atomic.Value
	modeSwitchMu         sync.Mutex
	manualProgress       atomic.Pointer[ui.ConnectionProgress]
	openRulesRequest     atomic.Pointer[rulesWindowRequest]
	snapshotWriteMu      sync.Mutex
	backendValue         atomic.Value
	connectedSince       atomic.Int64
	routingReady         atomic.Bool
	routingFailure       atomic.Pointer[connectionFailure]
	routeCounter         atomic.Pointer[func() int]
	lastPublishedStatus  atomic.Pointer[tray.Status]
	dashboardPublisher   atomic.Pointer[dashboard.Controller]
	autoStartMu          sync.Mutex
	reconnectAction      atomic.Pointer[func()]
	reloginPrompting     atomic.Bool // promptRelogin 的提示框/登录框正在显示
	dashboardController  *dashboard.Controller

	// —— 托盘（步骤 8）——
	trayUI    *tray.Tray
	actions   tray.Actions
	reconnect func()

	// —— 连接失败反馈与进度（步骤 8）——

	// —— 首次连接（步骤 9）——
	initialCtx      context.Context
	initialProgress *ui.ConnectionProgress
	selectedSite    ui.Site
	loginUsername   string
	loginPassword   string
	cliPath         string

	// —— 网卡与网关（步骤 10）——
	protectedServerIPs map[string][]net.IP
	protectedServerMu  sync.Mutex
	preparationMu      sync.Mutex
	ipv4Checked        bool
	ipv6Checked        bool
	gatewayWg          sync.WaitGroup

	// —— 会话、路由与状态机（步骤 11）——
	tunSession           *tun.Session
	routeMgr             *route.Manager
	currentBackend       func() string
	connectionState      *connectionRuntime
	liveRouteCount       func() int
	suppressVPNDetection atomic.Bool
	vpnMon               *monitor.Monitor
	routeApplyMu         sync.Mutex
	disconnectMu         sync.Mutex
	splitModeChangeMu    sync.Mutex
	routeOpsMu           sync.Mutex
	routeOpsCtx          context.Context
	cancelRouteOps       context.CancelFunc

	// —— 连接编排与路由应用（步骤 11）——
	connectFlow                   *connectFlow
	tunDirectCIDRsForSite         func(ctx context.Context, site ui.Site, showProgress bool) ([]string, []string, error)
	protectedServerCIDRs          func(site ui.Site) []string
	targetBaseSplitCIDRs          func() ([]string, error)
	targetSplitCIDRs              func(showProgress bool) ([]string, error)
	connectWithBestBackendContext func(ctx context.Context, site ui.Site, username, password string) (string, error)
	traySink                      routeStatusSink
	traySnapshot                  func() tray.Status
	routeApplier                  *routeApplier
	applySplitRoutes              func(forceRefresh bool)
	connectFinalSiteContext       func(ctx context.Context, site ui.Site, username, password, reason string) error
	connectFinalSite              func(site ui.Site, username, password, reason string) error
	recoverUnexpectedDisconnect   func()

	// —— 网络变化与动作（步骤 12）——
	networkWatcher *netwatch.Watcher
	whitelistQueue chan func()
}
