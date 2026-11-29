package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/user/anyconnect-split/internal/autostart"
	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/credential"
	"github.com/user/anyconnect-split/internal/installation"
	"github.com/user/anyconnect-split/internal/monitor"
	"github.com/user/anyconnect-split/internal/tray"
	"github.com/user/anyconnect-split/internal/tun"
	"github.com/user/anyconnect-split/internal/ui"
)

const credentialTarget = "AnyConnectSplitTunnel"
const desktopShortcutName = "分流守卫.lnk"
const legacyDesktopShortcutName = "Split Tunnel.lnk"
const shortcutIconFileName = "app-shortcut.ico"
const shortcutDescription = "分流守卫"

// errorDialogRuneLimit 是错误弹窗的最大字符数；不是字节数，中文按字符计。
const errorDialogRuneLimit = 500

var (
	modUser32       = windows.NewLazySystemDLL("user32.dll")
	procFindWindowW = modUser32.NewProc("FindWindowW")
)

// waitForDesktopReady 等待 Windows 桌面就绪（Shell_TrayWnd 窗口出现）
// 最多等待 maxWait 时间，返回是否就绪
func waitForDesktopReady(maxWait time.Duration) bool {
	deadline := time.Now().Add(maxWait)
	className, _ := windows.UTF16PtrFromString("Shell_TrayWnd")

	for time.Now().Before(deadline) {
		hwnd, _, _ := procFindWindowW.Call(
			uintptr(unsafe.Pointer(className)),
			0,
		)
		if hwnd != 0 {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// runTrayLoop pins the Win32 window and its message pump to one OS thread.
// The tray window receives callbacks through that thread's message queue, so
// running it in an unpinned goroutine can leave the queue without a pump after
// the Go scheduler migrates the goroutine.
func runTrayLoop(run func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	run()
}

func ensureDesktopShortcut(ctx context.Context) {
	desktop, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, windows.KF_FLAG_DEFAULT)
	if err != nil {
		log.Printf("Desktop folder lookup failed: %v", err)
		return
	}
	publicDesktop, err := windows.KnownFolderPath(windows.FOLDERID_PublicDesktop, windows.KF_FLAG_DEFAULT)
	if err != nil {
		log.Printf("Public desktop folder lookup failed: %v", err)
		return
	}
	ensureDesktopShortcutAt(ctx, desktop, publicDesktop)
}

func ensureDesktopShortcutAt(ctx context.Context, desktop, publicDesktop string) {
	exePath, err := os.Executable()
	if err != nil {
		log.Printf("Desktop shortcut executable lookup failed: %v", err)
		return
	}
	exePath, err = filepath.EvalSymlinks(exePath)
	if err != nil {
		log.Printf("Desktop shortcut executable resolution failed: %v", err)
		return
	}
	for _, name := range []string{desktopShortcutName, legacyDesktopShortcutName} {
		matches, err := installation.ShortcutMatches(filepath.Join(publicDesktop, name), exePath)
		if err != nil {
			log.Printf("Public desktop shortcut inspection failed: %v", err)
			return
		}
		if matches {
			return // 安装器已创建此程序的公共入口，不再补建个人入口。
		}
	}
	shortcut := filepath.Join(desktop, desktopShortcutName)
	legacyShortcut := filepath.Join(desktop, legacyDesktopShortcutName)
	if _, err := os.Stat(shortcut); os.IsNotExist(err) {
		if _, legacyErr := os.Stat(legacyShortcut); legacyErr == nil {
			if renameErr := os.Rename(legacyShortcut, shortcut); renameErr != nil {
				log.Printf("Legacy desktop shortcut rename failed: %v", renameErr)
				shortcut = legacyShortcut
			}
		}
	}
	if _, err := os.Stat(shortcut); err == nil {
		return // 快捷方式已存在，跳过更新（避免开机自启时触发不必要的 COM 调用）
	}

	createOrUpdateShortcut(ctx, shortcut)
}

func shortcutIconPath(workDir string) string {
	return filepath.Join(workDir, shortcutIconFileName)
}

// COM GUIDs for IShellLink shortcut creation
var (
	clsidShellLink  = windows.GUID{Data1: 0x00021401, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIShellLinkW  = windows.GUID{Data1: 0x000214F9, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIPersistFile = windows.GUID{Data1: 0x0000010B, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

// createShortcutCOM creates or updates a .lnk shortcut using Windows COM API
// (IShellLink + IPersistFile), completely avoiding PowerShell execution.
func createShortcutCOM(shortcutPath, targetPath, workDir, iconPath, description string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	ole32 := windows.NewLazySystemDLL("ole32.dll")
	procCoInit := ole32.NewProc("CoInitializeEx")
	procCoCreate := ole32.NewProc("CoCreateInstance")
	procCoUninit := ole32.NewProc("CoUninitialize")

	hr, _, _ := procCoInit.Call(0, 2) // COINIT_APARTMENTTHREADED
	if hr != 0 && hr != 1 {           // S_OK or S_FALSE (already initialized)
		return fmt.Errorf("CoInitializeEx failed: 0x%x", hr)
	}
	defer procCoUninit.Call()

	var pShellLink unsafe.Pointer
	hr, _, _ = procCoCreate.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iidIShellLinkW)),
		uintptr(unsafe.Pointer(&pShellLink)),
	)
	if hr != 0 {
		return fmt.Errorf("CoCreateInstance(IShellLink) failed: 0x%x", hr)
	}

	// Get vtable from COM object (use unsafe.Pointer to avoid go vet false positives)
	shellLink := uintptr(pShellLink)
	vtbl := (*[64]uintptr)(*(*unsafe.Pointer)(pShellLink))
	defer syscall.SyscallN(vtbl[2], shellLink) // IUnknown::Release

	// IShellLinkW::SetPath (vtable index 20)
	pTarget, _ := windows.UTF16PtrFromString(targetPath)
	if hr, _, _ = syscall.SyscallN(vtbl[20], shellLink, uintptr(unsafe.Pointer(pTarget))); hr != 0 {
		return fmt.Errorf("IShellLink::SetPath failed: 0x%x", hr)
	}

	// IShellLinkW::SetWorkingDirectory (vtable index 9)
	pWorkDir, _ := windows.UTF16PtrFromString(workDir)
	if hr, _, _ = syscall.SyscallN(vtbl[9], shellLink, uintptr(unsafe.Pointer(pWorkDir))); hr != 0 {
		return fmt.Errorf("IShellLink::SetWorkingDirectory failed: 0x%x", hr)
	}

	// IShellLinkW::SetDescription (vtable index 7)
	pDesc, _ := windows.UTF16PtrFromString(description)
	if hr, _, _ = syscall.SyscallN(vtbl[7], shellLink, uintptr(unsafe.Pointer(pDesc))); hr != 0 {
		return fmt.Errorf("IShellLink::SetDescription failed: 0x%x", hr)
	}

	// IShellLinkW::SetIconLocation (vtable index 17)
	pIcon, _ := windows.UTF16PtrFromString(iconPath)
	if hr, _, _ = syscall.SyscallN(vtbl[17], shellLink, uintptr(unsafe.Pointer(pIcon)), 0); hr != 0 {
		return fmt.Errorf("IShellLink::SetIconLocation failed: 0x%x", hr)
	}

	// QueryInterface for IPersistFile (vtable index 0)
	var pPersistFile unsafe.Pointer
	if hr, _, _ = syscall.SyscallN(vtbl[0], shellLink, uintptr(unsafe.Pointer(&iidIPersistFile)), uintptr(unsafe.Pointer(&pPersistFile))); hr != 0 {
		return fmt.Errorf("QueryInterface(IPersistFile) failed: 0x%x", hr)
	}
	persistFile := uintptr(pPersistFile)
	pfVtbl := (*[64]uintptr)(*(*unsafe.Pointer)(pPersistFile))
	defer syscall.SyscallN(pfVtbl[2], persistFile) // IPersistFile::Release

	// IPersistFile::Save (vtable index 6)
	pShortcut, _ := windows.UTF16PtrFromString(shortcutPath)
	if hr, _, _ = syscall.SyscallN(pfVtbl[6], persistFile, uintptr(unsafe.Pointer(pShortcut)), 1); hr != 0 {
		return fmt.Errorf("IPersistFile::Save failed: 0x%x", hr)
	}

	return nil
}

func createOrUpdateShortcut(_ context.Context, shortcut string) {
	exePath, _ := os.Executable()
	exePath, _ = filepath.EvalSymlinks(exePath)
	workDir := filepath.Dir(exePath)
	iconPath := shortcutIconPath(workDir)

	if err := createShortcutCOM(shortcut, exePath, workDir, iconPath, shortcutDescription); err != nil {
		log.Printf("Desktop shortcut creation failed: %v", err)
	}
}

func ensureAppIcon() {
	iconPath := filepath.Join(baseDir(), "app.ico")
	if err := os.WriteFile(iconPath, tray.AppIcon, 0644); err != nil {
		log.Printf("Failed to write app icon: %v", err)
	}
	shortcutIcon := shortcutIconPath(baseDir())
	if err := os.WriteFile(shortcutIcon, tray.AppIcon, 0644); err != nil {
		log.Printf("Failed to write shortcut icon: %v", err)
	}
}

func isAdmin() bool {
	var sid *windows.SID
	err := windows.AllocateAndInitializeSid(
		&windows.SECURITY_NT_AUTHORITY,
		2,
		windows.SECURITY_BUILTIN_DOMAIN_RID,
		windows.DOMAIN_ALIAS_RID_ADMINS,
		0, 0, 0, 0, 0, 0,
		&sid,
	)
	if err != nil {
		return false
	}
	defer windows.FreeSid(sid)
	token := windows.Token(0)
	member, err := token.IsMember(sid)
	if err != nil {
		return false
	}
	return member
}

func baseDir() string {
	exe, _ := os.Executable()
	return filepath.Dir(exe)
}

// hideConsole 使用 FreeConsole 完全释放控制台，而不是隐藏窗口
// FreeConsole 不会影响后续 GUI 窗口（如 systray）的创建和消息循环
func hideConsole() {
	freeConsole := syscall.NewLazyDLL("kernel32.dll").NewProc("FreeConsole")
	freeConsole.Call()
}

// truncateRunes 按字符而不是字节截断文本。中文按字节截断会切出半个汉字，
// 送到 MessageBoxW 前会变成乱码或直接丢字。
func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

// showErrorDialog 弹出错误对话框，确保用户能看到失败原因
// 具体使用 Windows MessageBox API 避免 PowerShell 特殊字符转义问题
func showErrorDialog(title, message string) {
	// 按字符截断过长的消息，留出足够长度显示完整排障提示。
	message = truncateRunes(message, errorDialogRuneLimit)
	user32 := syscall.NewLazyDLL("user32.dll")
	messageBox := user32.NewProc("MessageBoxW")
	titlePtr, _ := syscall.UTF16PtrFromString(title)
	msgPtr, _ := syscall.UTF16PtrFromString(message)
	// MB_OK | MB_ICONERROR | MB_TOPMOST = 0x00000000 | 0x00000010 | 0x00040000
	messageBox.Call(0, uintptr(unsafe.Pointer(msgPtr)), uintptr(unsafe.Pointer(titlePtr)), 0x00040010)
}

// confirmQuitDialog 在退出前确认。托盘菜单里的“退出”曾经点一下就断线退出，
// 和“更新 IP 数据库”挨得也近，误点代价太大。
func confirmQuitDialog() bool {
	const idYes = 6 // IDYES
	user32 := syscall.NewLazyDLL("user32.dll")
	messageBox := user32.NewProc("MessageBoxW")
	titlePtr, _ := syscall.UTF16PtrFromString("退出分流守卫")
	msgPtr, _ := syscall.UTF16PtrFromString("退出将断开 VPN 并恢复系统路由。\n\n确定要退出吗？")
	// MB_YESNO | MB_ICONWARNING | MB_DEFBUTTON2 | MB_TOPMOST
	result, _, _ := messageBox.Call(0,
		uintptr(unsafe.Pointer(msgPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		0x00000004|0x00000030|0x00000200|0x00040000)
	return result == idYes
}

func shouldFallbackFromOpenConnect(err error, backend string) bool {
	if errors.Is(err, tun.ErrOpenConnectAuthentication) {
		return false
	}
	return backend != config.TrafficBackendOpenTun
}

func preferredSite(sites []ui.Site, preferred string) (ui.Site, bool) {
	if len(sites) == 0 {
		return ui.Site{}, false
	}
	for _, site := range sites {
		if site.Name == preferred {
			return site, true
		}
	}
	for _, site := range sites {
		if preferred != "" && strings.Contains(site.Name, preferred) {
			return site, true
		}
	}
	for _, hint := range []string{"香港", "台湾", "日本", "韩国", "美国", "英国", "加拿大", "澳大利亚"} {
		for _, site := range sites {
			if strings.Contains(site.Name, hint) {
				return site, true
			}
		}
	}
	for _, site := range sites {
		if !strings.Contains(site.Name, "国内") {
			return site, true
		}
	}
	return sites[0], true
}

func waitForLocalDefaultRouteContext(ctx context.Context, timeout time.Duration) (monitor.DefaultRoute, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return monitor.DefaultRoute{}, err
		}
		// 用跳过 TUN 的版本：上一次会话残留的 TUN 网卡可能仍然持有默认路由，
		// 把它当成“本地网关”会把分流规则绑到错误的网卡上。
		route, err := monitor.GetUplinkDefaultRouteContext(ctx)
		if err == nil {
			return route, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return monitor.DefaultRoute{}, ctx.Err()
		case <-time.After(min(time.Second, time.Until(deadline))):
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("default gateway not found")
	}
	return monitor.DefaultRoute{}, lastErr
}

// readCredential 与 showLoginDialog 在这里留出替换点，方便测试不上真实凭据管理器、
// 也不弹真实窗口。生产环境就是 Windows 凭据管理器和原生登录框。
var (
	readCredential   = credential.Read
	writeCredential  = credential.Write
	deleteCredential = credential.Delete
	showLoginDialog  = ui.ShowLoginDialog
)

func connectionInput(cfg *config.Config, sites []ui.Site, allowAuto bool, save func(*config.Config) error) (ui.Site, string, string, bool) {
	if allowAuto && cfg.AutoConnect && cfg.SavedUsername != "" {
		site, ok := preferredSite(sites, cfg.PreferredSite)
		if ok {
			storedUsername, password, err := readCredential(credentialTarget)
			if err == nil && password != "" {
				username := cfg.SavedUsername
				if username == "" {
					username = storedUsername
				}
				log.Printf("Auto-connecting to configured site: %s", site.Name)
				return site, username, password, true
			}
			log.Printf("Auto-connect credentials unavailable: %v", err)
		}
	}
	return promptLogin(cfg, sites, cfg.PreferredSite, cfg.SavedUsername, save)
}

// promptLogin 弹登录框，并按“记住”勾选结果更新凭据管理器和配置。“记住”默认跟随
// auto_connect：原来保存过密码的人改完密码直接点登录，新的账号/密码就会覆盖
// 已保存的那一组。preferredSite / username 只是预填值。
func promptLogin(cfg *config.Config, sites []ui.Site, preferredSite, username string, save func(*config.Config) error) (ui.Site, string, string, bool) {
	result := showLoginDialog(sites, preferredSite, username, cfg.AutoConnect)
	if !result.OK {
		return ui.Site{}, "", "", false
	}

	cfg.PreferredSite = result.SiteName
	if result.Remember {
		cfg.AutoConnect = true
		cfg.SavedUsername = result.Username
		if err := writeCredential(credentialTarget, result.Username, result.Password); err != nil {
			cfg.AutoConnect = false
			log.Printf("Failed to save VPN credential: %v", err)
		}
	} else {
		cfg.AutoConnect = false
		cfg.SavedUsername = ""
		_ = deleteCredential(credentialTarget)
	}
	if err := save(cfg); err != nil {
		log.Printf("Failed to save selected preferred site: %v", err)
	}

	return ui.Site{Name: result.SiteName, Server: result.Server}, result.Username, result.Password, true
}

// reconnectInput 为“重连”挑选凭据，按可信度从高到低：
//  0. 服务器拒绝过当前凭据（LoginRequired）时直接弹登录框，预填原账号；
//  1. 当前会话内存里的凭据（用户刚连过的账号，站点也用它）；
//  2. 已保存的凭据（auto_connect 打开且密码在凭据管理器里）；
//  3. 都没有才弹登录框。
//
// 第 0 步不能省：服务商那边改了密码以后，内存和凭据管理器里存的都是旧密码。
// 以前没有这一步，“重试 / 登录 / 重新连接”会一直拿旧密码去试，登录框永远不出来，
// 只能退出程序重开才能输入新密码。
func reconnectInput(cfg *config.Config, sites []ui.Site, active func() activeConnection, save func(*config.Config) error) (ui.Site, string, string, bool) {
	state := active()
	if state.LoginRequired {
		// 凭据管理器里保存的几乎总是刚被拒绝的同一组（不记住时会被删掉），
		// 所以第 2 步也要跳过。
		siteName, username := state.Site.Name, state.Username
		if siteName == "" {
			siteName = cfg.PreferredSite
		}
		if username == "" {
			username = cfg.SavedUsername
		}
		log.Println("The VPN server rejected the previous credential; asking for a new one")
		return promptLogin(cfg, sites, siteName, username, save)
	}
	if site, username, password := state.Site, state.Username, state.Password; site.Server != "" && username != "" && password != "" {
		if known, ok := preferredSite(sites, site.Name); ok {
			log.Printf("Reconnecting with the current session credential: %s", known.Name)
			return known, username, password, true
		}
		log.Printf("Reconnecting with the current session credential: %s", site.Name)
		return site, username, password, true
	}
	if cfg.AutoConnect && cfg.SavedUsername != "" {
		if site, ok := preferredSite(sites, cfg.PreferredSite); ok {
			storedUsername, password, err := readCredential(credentialTarget)
			if err == nil && password != "" {
				username := cfg.SavedUsername
				if username == "" {
					username = storedUsername
				}
				log.Printf("Reconnecting with the saved credential: %s", site.Name)
				return site, username, password, true
			}
			log.Printf("Reconnect credentials unavailable: %v", err)
		}
	}
	return connectionInput(cfg, sites, false, save)
}

func storedCredential(cfg *config.Config) (string, string, error) {
	storedUsername, password, err := readCredential(credentialTarget)
	if err != nil {
		return "", "", err
	}
	username := cfg.SavedUsername
	if username == "" {
		username = storedUsername
	}
	if username == "" || password == "" {
		return "", "", fmt.Errorf("saved VPN credential is incomplete")
	}
	return username, password, nil
}

func serverHostname(server string) string {
	u, err := url.Parse(server)
	if err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	host := strings.TrimSpace(server)
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/:"); i >= 0 {
		host = host[:i]
	}
	return host
}

func resolveServerIPs(server string) []net.IP {
	host := serverHostname(server)
	if host == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		log.Printf("Could not resolve VPN server %s for route protection: %v", host, err)
		return nil
	}
	ips := make([]net.IP, 0, len(addrs))
	seen := make(map[string]struct{}, len(addrs))
	for _, addr := range addrs {
		if addr.IP == nil {
			continue
		}
		key := addr.IP.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		ips = append(ips, addr.IP)
	}
	return ips
}

func ipStrings(ips []net.IP) []string {
	result := make([]string, 0, len(ips))
	for _, ip := range ips {
		if ip != nil {
			result = append(result, ip.String())
		}
	}
	return result
}

func appendUniqueIPs(dst []net.IP, src []net.IP) []net.IP {
	seen := make(map[string]struct{}, len(dst)+len(src))
	result := make([]net.IP, 0, len(dst)+len(src))
	for _, ip := range append(dst, src...) {
		if ip == nil {
			continue
		}
		key := ip.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, ip)
	}
	return result
}

func main() {
	a := &app{}
	a.run()
}

func setAutoStart(enabled bool) error {
	if enabled {
		return autostart.Enable()
	}
	return autostart.Disable()
}
