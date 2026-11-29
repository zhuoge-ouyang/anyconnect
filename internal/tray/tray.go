package tray

import (
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/getlantern/systray"
	"github.com/user/anyconnect-split/internal/config"
)

type Actions struct {
	OnDisconnect   func() error
	OnReconnect    func()
	OnSetSplitMode func(mode string)
	// OnAddRule 打开管理台的分流规则窗口。域名和 IP/CIDR 在同一个输入框里
	// 自动识别，不再在托盘里用两个 PowerShell 输入框分别收集。
	OnAddRule       func()
	OnViewLog       func()
	OnToggleAuto    func(enabled bool) error
	OnOpenDashboard func()
	OnContactAuthor func()
	// OnConfirmQuit 在真正退出之前询问用户；返回 false 表示取消退出。
	// 为 nil 时不询问（测试和无人值守场景）。
	OnConfirmQuit func() bool
	OnQuit        func()
}

type Status struct {
	State        string
	Phase        string
	ErrorCode    string
	ErrorAction  string
	StatusText   string
	CurrentSite  string
	RouteCount   int
	SplitEnabled bool
	SplitMode    string
	AutoStart    bool
	LastError    string
}

type Tray struct {
	actionsMu         sync.RWMutex
	actions           Actions
	statusMu          sync.RWMutex
	status            Status
	statusListener    func(Status)
	menuStatus        *systray.MenuItem
	menuSite          *systray.MenuItem
	menuDisconnect    *systray.MenuItem
	menuReconnect     *systray.MenuItem
	menuSplitMode     *systray.MenuItem
	menuDomesticMode  *systray.MenuItem
	menuForeignMode   *systray.MenuItem
	menuDashboard     *systray.MenuItem
	menuAddRule       *systray.MenuItem
	menuLog           *systray.MenuItem
	menuAutoStart     *systray.MenuItem
	menuContactAuthor *systray.MenuItem
	menuQuit          *systray.MenuItem
	iconAnimator      *trayIconAnimator
	fieldsMu          sync.RWMutex
	splitEnabled      bool
	splitMode         string
	autoStart         bool
	currentSite       string
	initialTooltip    string
	ready             chan struct{}
	quitOnce          sync.Once
}

func New(actions Actions, autoStart bool) *Tray {
	return &Tray{
		actions:      actions,
		splitEnabled: true,
		splitMode:    config.SplitModeDomesticDirect,
		autoStart:    autoStart,
		status: Status{
			State:        "idle",
			StatusText:   "状态：VPN 未连接",
			SplitEnabled: true,
			SplitMode:    config.SplitModeDomesticDirect,
			AutoStart:    autoStart,
		},
		iconAnimator: newTrayIconAnimator(nil),
		ready:        make(chan struct{}),
	}
}

// SetInitialTooltip sets the tooltip shown when the tray first appears (before VPN connects).
func (t *Tray) SetInitialTooltip(tooltip string) {
	t.initialTooltip = tooltip
}

// SetActions updates the action handlers (thread-safe).
func (t *Tray) SetActions(actions Actions) {
	t.actionsMu.Lock()
	t.actions = actions
	t.actionsMu.Unlock()
}

func (t *Tray) getActions() Actions {
	t.actionsMu.RLock()
	defer t.actionsMu.RUnlock()
	return t.actions
}

func (t *Tray) SetStatusListener(listener func(Status)) {
	t.statusMu.Lock()
	t.statusListener = listener
	status := t.status
	t.statusMu.Unlock()
	if listener != nil {
		listener(status)
	}
}

func (t *Tray) Snapshot() Status {
	t.statusMu.RLock()
	defer t.statusMu.RUnlock()
	return t.status
}

func (t *Tray) settingsStatus() Status {
	t.fieldsMu.RLock()
	defer t.fieldsMu.RUnlock()
	return Status{CurrentSite: t.currentSite, SplitEnabled: t.splitEnabled, SplitMode: t.splitMode, AutoStart: t.autoStart}
}

func (t *Tray) SetStatusFields(text string, routeCount int, lastError string) {
	fields := t.settingsStatus()
	t.statusMu.Lock()
	t.status.StatusText = text
	t.status.CurrentSite = fields.CurrentSite
	t.status.RouteCount = routeCount
	t.status.SplitEnabled = fields.SplitEnabled
	t.status.SplitMode = fields.SplitMode
	t.status.AutoStart = fields.AutoStart
	t.status.LastError = lastError
	listener := t.statusListener
	status := t.status
	t.statusMu.Unlock()
	if listener != nil {
		listener(status)
	}
}

// SetConnectionState publishes machine-readable connection state. Display text
// is independent and must never be parsed to decide available actions.
func (t *Tray) SetConnectionState(state, phase, errorCode, errorAction string) {
	t.statusMu.Lock()
	t.status.State, t.status.Phase = state, phase
	t.status.ErrorCode, t.status.ErrorAction = errorCode, errorAction
	listener, status := t.statusListener, t.status
	t.statusMu.Unlock()
	if listener != nil {
		listener(status)
	}
}

func (t *Tray) Run() {
	systray.Run(t.onReady, t.onExit)
}

func (t *Tray) onReady() {
	log.Println("[tray] onReady: entered")
	defer func() {
		if r := recover(); r != nil {
			log.Printf("PANIC in tray onReady: %v", r)
		}
		// 确保 ready channel 一定会被关闭，防止 WaitReady 死锁
		select {
		case <-t.ready:
		default:
			close(t.ready)
		}
		log.Println("[tray] onReady: defer complete, ready channel closed")
	}()

	log.Println("Tray onReady called, initializing...")

	log.Println("[tray] onReady: calling setTrayIconMode(idle)...")
	t.setTrayIconMode(trayIconModeIdle)
	log.Println("[tray] onReady: setTrayIconMode(idle) returned")
	systray.SetTitle("AnyConnect Split")
	if t.initialTooltip != "" {
		systray.SetTooltip(t.initialTooltip)
	} else {
		systray.SetTooltip("AnyConnect 分流 - VPN 未连接")
	}

	initStatus := "状态：VPN 未连接"
	if t.initialTooltip != "" {
		initStatus = "状态：初始化中..."
	}
	t.menuStatus = systray.AddMenuItem(initStatus, "")
	t.menuStatus.Disable()
	t.menuSite = systray.AddMenuItem(t.currentSiteTitle(), "")
	t.menuSite.Disable()
	t.menuDashboard = systray.AddMenuItem("打开管理台", "查看连接、国内直连和国外 VPN 规则")
	systray.AddSeparator()

	t.menuDisconnect = systray.AddMenuItem("断开 VPN", "断开当前 VPN 连接")
	t.menuReconnect = systray.AddMenuItem("重新连接", "使用新凭据重新连接")
	systray.AddSeparator()

	domesticChecked, foreignChecked := splitModeChecks(t.settingsStatus().SplitMode)
	t.menuSplitMode = systray.AddMenuItem("分流模式", "选择默认流量路径")
	t.menuDomesticMode = t.menuSplitMode.AddSubMenuItemCheckbox(
		"国内直连",
		"默认使用本地网络，仅国外白名单走 VPN",
		domesticChecked,
	)
	t.menuForeignMode = t.menuSplitMode.AddSubMenuItemCheckbox(
		"VPN 优先",
		"默认使用 VPN，仅国内白名单直连",
		foreignChecked,
	)
	t.menuAddRule = systray.AddMenuItem("添加分流规则…", "打开分流规则窗口；网址、域名和 IP/CIDR 在同一个输入框里自动识别")
	t.menuLog = systray.AddMenuItem("查看日志", "打开日志所在文件夹")
	systray.AddSeparator()

	t.menuAutoStart = systray.AddMenuItemCheckbox("开机自启", "登录时自动启动", t.settingsStatus().AutoStart)
	systray.AddSeparator()
	t.menuContactAuthor = systray.AddMenuItem("联系作者", "联系作者获取帮助")
	t.menuQuit = systray.AddMenuItem("退出", "退出应用程序")

	log.Println("Tray initialized successfully")
	t.refreshSiteDisplay()

	if a := t.getActions(); a.OnOpenDashboard != nil {
		systray.SetIconClickHandler(func(left bool) {
			button := iconButtonFromClick(left)
			switch ResolveIconClickAction(button, true) {
			case IconClickOpenDashboard:
				a := t.getActions()
				if a.OnOpenDashboard != nil {
					go a.OnOpenDashboard()
				}
			}
		})
	}

	go t.handleClicks()
	go t.handleContactAuthorClicks()
	go t.handleQuitClicks()
}

func (t *Tray) onExit() {
	t.stopTrayIconAnimation()
}

// WaitReady blocks until the tray is fully initialized, with a 30-second timeout.
// If the timeout expires, a warning is logged but execution continues.
func (t *Tray) WaitReady() {
	select {
	case <-t.ready:
		log.Println("[tray] WaitReady: ready signal received")
	case <-time.After(30 * time.Second):
		log.Println("WARNING: [tray] WaitReady: timed out after 30s, onReady may not have been called. Continuing anyway...")
	}
}

// ReadyChan returns the ready channel so callers can implement their own timeout logic.
func (t *Tray) ReadyChan() <-chan struct{} {
	return t.ready
}

func (t *Tray) handleClicks() {
	for {
		select {
		case <-t.menuDashboard.ClickedCh:
			if a := t.getActions(); a.OnOpenDashboard != nil {
				go a.OnOpenDashboard()
			}
		case <-t.menuDisconnect.ClickedCh:
			a := t.getActions()
			if a.OnDisconnect != nil {
				// 断开要走路由清理，可能耗时几百毫秒到数秒。同步调用会
				// 卡住整个托盘菜单的消息循环，期间点“重新连接”没有任何反应。
				go func() {
					if err := a.OnDisconnect(); err != nil {
						log.Printf("Tray disconnect failed: %v", err)
					}
				}()
			}
		case <-t.menuReconnect.ClickedCh:
			a := t.getActions()
			if a.OnReconnect != nil {
				go a.OnReconnect()
			}
		case <-t.menuDomesticMode.ClickedCh:
			t.requestSplitMode(config.SplitModeDomesticDirect)
		case <-t.menuForeignMode.ClickedCh:
			t.requestSplitMode(config.SplitModeForeignDirect)
		case <-t.menuAddRule.ClickedCh:
			// 打开管理台可能要等原生进程启动（最长数秒），不能卡住托盘消息循环。
			if a := t.getActions(); a.OnAddRule != nil {
				go a.OnAddRule()
			}
		case <-t.menuLog.ClickedCh:
			a := t.getActions()
			if a.OnViewLog != nil {
				a.OnViewLog()
			}
		case <-t.menuAutoStart.ClickedCh:
			previous := t.settingsStatus().AutoStart
			t.SetAutoStartEnabled(!previous)
			a := t.getActions()
			if a.OnToggleAuto != nil {
				if err := a.OnToggleAuto(!previous); err != nil {
					log.Printf("Failed to toggle autostart: %v", err)
					t.SetAutoStartEnabled(previous)
				}
			}
		}
	}
}

func (t *Tray) handleContactAuthorClicks() {
	for range t.menuContactAuthor.ClickedCh {
		a := t.getActions()
		if a.OnContactAuthor != nil {
			a.OnContactAuthor()
			continue
		}
		ShowContactAuthor()
	}
}

func (t *Tray) handleQuitClicks() {
	<-t.menuQuit.ClickedCh
	t.requestQuit()
}

func (t *Tray) requestQuit() {
	a := t.getActions()
	if a.OnConfirmQuit != nil && !a.OnConfirmQuit() {
		log.Println("Tray quit cancelled by user")
		t.menuQuit.Enable()
		return
	}
	t.quitOnce.Do(func() {
		log.Println("Tray quit clicked")
		t.menuQuit.Disable()
		t.SetStatusBusy("正在退出...")
		if a.OnQuit != nil {
			a.OnQuit()
			return
		}
		systray.Quit()
	})
}

func (t *Tray) requestSplitMode(mode string) {
	normalized, ok := config.NormalizeSplitMode(mode)
	if !ok || normalized == t.settingsStatus().SplitMode {
		return
	}
	a := t.getActions()
	if a.OnSetSplitMode != nil {
		a.OnSetSplitMode(normalized)
	}
}

func (t *Tray) siteLabel() string {
	site := strings.TrimSpace(t.settingsStatus().CurrentSite)
	if site == "" {
		return "未连接"
	}
	return site
}

func (t *Tray) currentSiteTitle() string {
	return "当前站点：" + t.siteLabel()
}

func (t *Tray) tooltip(state string) string {
	if strings.TrimSpace(t.settingsStatus().CurrentSite) == "" {
		return "AnyConnect 分流 - " + state
	}
	return fmt.Sprintf("AnyConnect 分流 - %s - 当前站点：%s", state, t.siteLabel())
}

func (t *Tray) refreshSiteDisplay() {
	site := t.siteLabel()
	fields := t.settingsStatus()
	t.statusMu.Lock()
	t.status.CurrentSite = strings.TrimSpace(fields.CurrentSite)
	t.status.SplitEnabled = fields.SplitEnabled
	t.status.SplitMode = fields.SplitMode
	t.status.AutoStart = fields.AutoStart
	listener := t.statusListener
	status := t.status
	t.statusMu.Unlock()
	if listener != nil {
		listener(status)
	}
	if t.menuSite != nil {
		t.menuSite.SetTitle("当前站点：" + site)
		t.menuSite.SetTooltip("当前 VPN 站点：" + site)
	}
	if t.menuStatus != nil {
		t.menuStatus.SetTooltip("当前 VPN 站点：" + site)
	}
	if t.menuDisconnect != nil {
		t.menuDisconnect.SetTooltip("断开当前 VPN 连接（当前站点：" + site + "）")
	}
	if t.menuReconnect != nil {
		t.menuReconnect.SetTooltip("使用新凭据重新连接（当前站点：" + site + "）")
	}
	t.refreshSplitModeChecks()
}

func (t *Tray) SetCurrentSite(site string) {
	t.fieldsMu.Lock()
	t.currentSite = strings.TrimSpace(site)
	t.fieldsMu.Unlock()
	t.refreshSiteDisplay()
}

func (t *Tray) ClearCurrentSite() {
	t.SetCurrentSite("")
}

func (t *Tray) SetSplitMode(mode string) {
	normalized, ok := config.NormalizeSplitMode(mode)
	if !ok {
		return
	}
	t.fieldsMu.Lock()
	t.splitMode = normalized
	t.fieldsMu.Unlock()
	t.refreshSiteDisplay()
}

func splitModeChecks(mode string) (domestic bool, foreign bool) {
	normalized, ok := config.NormalizeSplitMode(mode)
	if !ok {
		return false, false
	}
	return normalized == config.SplitModeDomesticDirect, normalized == config.SplitModeForeignDirect
}

func (t *Tray) refreshSplitModeChecks() {
	domestic, foreign := splitModeChecks(t.settingsStatus().SplitMode)
	if t.menuDomesticMode != nil {
		if domestic {
			t.menuDomesticMode.Check()
		} else {
			t.menuDomesticMode.Uncheck()
		}
	}
	if t.menuForeignMode != nil {
		if foreign {
			t.menuForeignMode.Check()
		} else {
			t.menuForeignMode.Uncheck()
		}
	}
}

func (t *Tray) SetAutoStartEnabled(enabled bool) {
	t.fieldsMu.Lock()
	t.autoStart = enabled
	t.fieldsMu.Unlock()
	if t.menuAutoStart != nil {
		if enabled {
			t.menuAutoStart.Check()
		} else {
			t.menuAutoStart.Uncheck()
		}
	}
	t.refreshSiteDisplay()
}

func (t *Tray) SetStatusIdle() {
	t.SetConnectionState("idle", "", "", "")
	title := "状态：VPN 未连接"
	t.SetStatusFields(title, 0, "")
	if t.menuStatus != nil {
		t.setTrayIconMode(trayIconModeIdle)
		systray.SetTooltip(t.tooltip("VPN 未连接"))
		t.menuStatus.SetTitle(title)
	}
	t.refreshSiteDisplay()
}

func (t *Tray) SetStatusActive(routeCount int) {
	t.SetConnectionState("connected", "connected", "", "")
	title := fmt.Sprintf("状态：分流已启用（%d 条路由）", routeCount)
	t.SetStatusFields(title, routeCount, "")
	if t.menuStatus != nil {
		t.setTrayIconMode(trayIconModeActive)
		systray.SetTooltip(t.tooltip("VPN 已连接"))
		t.menuStatus.SetTitle(title)
	}
	t.refreshSiteDisplay()
}

func (t *Tray) SetStatusTunActive() {
	t.SetConnectionState("connected", "connected", "", "")
	title := "状态：TUN 分流已启用"
	t.SetStatusFields(title, 0, "")
	if t.menuStatus != nil {
		t.setTrayIconMode(trayIconModeActive)
		systray.SetTooltip(t.tooltip("TUN 分流已启用"))
		t.menuStatus.SetTitle(title)
	}
	t.refreshSiteDisplay()
}

func (t *Tray) SetStatusStaticFallback(routeCount int) {
	t.SetConnectionState("degraded", "routes", "static_routes_active", "查看日志并检查分流状态")
	title := fmt.Sprintf("状态：已回退静态路由（%d 条路由）", routeCount)
	t.SetStatusFields(title, routeCount, "")
	if t.menuStatus != nil {
		t.setTrayIconMode(trayIconModeActive)
		systray.SetTooltip(t.tooltip("已回退静态路由"))
		t.menuStatus.SetTitle(title)
	}
	t.refreshSiteDisplay()
}

func (t *Tray) SetStatusBusy(msg string) {
	t.SetConnectionState("connecting", "tools", "", "")
	title := fmt.Sprintf("状态：%s", msg)
	t.SetStatusFields(title, 0, "")
	if t.menuStatus != nil {
		t.setTrayIconMode(trayIconModeBusy)
		systray.SetTooltip(t.tooltip("处理中..."))
		t.menuStatus.SetTitle(title)
	}
	t.refreshSiteDisplay()
}

func (t *Tray) SetStatusError(msg string) {
	t.SetConnectionState("error", "", "connection_failed", "查看日志后重试连接")
	title := fmt.Sprintf("错误：%s", msg)
	t.SetStatusFields(title, 0, msg)
	if t.menuStatus != nil {
		t.setTrayIconMode(trayIconModeError)
		systray.SetTooltip(t.tooltip("出错"))
		t.menuStatus.SetTitle(title)
	}
	t.refreshSiteDisplay()
}

func ShowContactAuthor() {
	script := `Add-Type -AssemblyName System.Windows.Forms; [System.Windows.Forms.MessageBox]::Show("作者：卓哥` + "`n" + `微信号：ai_creater99` + "`n`n" + `有任何优化或定制需求，欢迎找卓哥~", "联系作者", [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Information)`
	exec.Command("powershell", "-NoProfile", "-Command", script).Start()
}
