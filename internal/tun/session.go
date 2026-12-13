package tun

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/connectionerr"
	"github.com/user/anyconnect-split/internal/diagnostics"
	"github.com/user/anyconnect-split/internal/monitor"
)

const (
	defaultInterfaceName = "AnyConnectSplitTun"
	defaultTunAddress    = "172.19.0.1/30"
	singBoxPollInterval  = 200 * time.Millisecond
	singBoxStableWindow  = 1500 * time.Millisecond
)

var ErrOpenConnectAuthentication = errors.New("OpenConnect authentication failed")

type Options struct {
	OpenConnectPath     string
	SingBoxPath         string
	DataDir             string
	LocalGateway        string
	LocalInterfaceIndex int
	LocalInterfaceName  string
	VPNInterfaceName    string
	InterfaceName       string
	DirectDomains       []string
	ForeignDomains      []string
	ForeignCIDRs        []string
	SplitMode           string
	SingBoxLogLevel     string
	ISPProxy            *ISPProxyOptions
	// LocalDNSServer 固定“本地 DNS”服务器（走 UDP，适用于公司内网自建 DNS）。
	// 留空时默认使用内置加密公共 DNS（https://223.5.5.5/dns-query）。
	LocalDNSServer string
}

type StartOptions struct {
	Server         string
	Username       string
	Password       string
	DirectCIDRs    []string
	ProtectedCIDRs []string
	SplitEnabled   bool
	OnStage        func(string)
	OnProgress     func(stage, progress int, detail, activity string)
}

func (start StartOptions) report(stage, progress int, detail, activity string) {
	if start.OnProgress != nil {
		start.OnProgress(stage, progress, detail, activity)
	}
}

type Session struct {
	mu                    sync.Mutex
	opts                  Options
	openConnectCmd        *exec.Cmd
	singBoxCmd            *exec.Cmd
	openConnectDone       chan error
	singBoxDone           chan error
	configPath            string
	scriptPath            string
	statePath             string
	lastDirectCIDRs       []string
	lastProtectedCIDRs    []string
	lastSplit             bool
	lastSingBoxConfigHash [sha256.Size]byte
	lastLocalDNS          string
	localInterfaceName    string
	vpnInterfaceName      string
	health                *healthTracker
	healthCancel          context.CancelFunc
	openConnectAuthFailed atomic.Bool
}

func New(opts Options) *Session {
	if opts.InterfaceName == "" {
		opts.InterfaceName = defaultInterfaceName
	}
	opts.ISPProxy = cloneISPProxy(opts.ISPProxy)
	return &Session{opts: opts, health: newHealthTracker()}
}

// executableDir 返回“安装目录”。以管理员身份运行时，随包分发的工具在它的
// 下面；测试里可以替换。
var executableDir = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

// installDirToolCandidates 按顺序列出安装目录里打包工具的位置。
func installDirToolCandidates(base, exeName string) []string {
	return []string{
		filepath.Join(base, exeName),
		filepath.Join(base, "tools", exeName),
		filepath.Join(base, "bin", exeName),
		filepath.Join(base, "openconnect", exeName),
	}
}

// DetectExecutable 找到要以管理员身份启动的工具（openconnect / sing-box）。
// 配置路径和 PATH 查到的结果都必须位于安装目录或 Program Files（SEC1）；
// 不受信任的路径记日志后忽略。
//
// 查找顺序是“配置路径 → 安装目录 → PATH”。安装目录排在 PATH 前面是有意的：
// PATH 上常常有第三方副本（例如 chocolatey 的 shim），先查 PATH 会把它当成
// 候选，再因为不在受信任目录而被忽略，于是每次连接都白刷一行
// "Ignoring ... found on PATH" 的日志，真正该用的随包工具反而在后面才找到。
// 配置路径不存在时原样返回，让上层报出“缺少工具”并指明该路径。
func DetectExecutable(configured, exeName string) string {
	configured = strings.TrimSpace(configured)
	if configured != "" {
		if !fileExists(configured) {
			return configured
		}
		if trusted, err := config.TrustedExecutablePath(configured); err == nil {
			return trusted
		} else {
			log.Printf("Ignoring configured %s: %v", exeName, err)
		}
	}
	if base, err := executableDir(); err == nil {
		for _, candidate := range installDirToolCandidates(base, exeName) {
			if !fileExists(candidate) {
				continue
			}
			if trusted, err := config.TrustedExecutablePath(candidate); err == nil {
				return trusted
			}
		}
	}
	if path, err := exec.LookPath(exeName); err == nil {
		if trusted, err := config.TrustedExecutablePath(path); err == nil {
			return trusted
		}
		log.Printf("Ignoring %s found on PATH outside trusted directories: %s", exeName, path)
	}
	return ""
}

func (s *Session) ResolveTools() {
	s.opts.OpenConnectPath = DetectExecutable(s.opts.OpenConnectPath, "openconnect.exe")
	s.opts.SingBoxPath = DetectExecutable(s.opts.SingBoxPath, "sing-box.exe")
}

// SetForeignWhitelist updates the foreign domain/CIDR whitelist used in
// domestic_direct mode. Takes effect on the next Refresh/Start.
func (s *Session) SetForeignWhitelist(domains, cidrs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.ForeignDomains = append([]string(nil), domains...)
	s.opts.ForeignCIDRs = append([]string(nil), cidrs...)
}

func (s *Session) SetDirectWhitelist(domains []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.DirectDomains = append([]string(nil), domains...)
}

// SetSplitMode updates the mode used by the next Refresh or Start. Unsupported
// values are rejected without changing the active session options.
func (s *Session) SetSplitMode(mode string) bool {
	normalized, ok := config.NormalizeSplitMode(mode)
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.SplitMode = normalized
	return true
}

func (s *Session) ToolsAvailable() error {
	s.ResolveTools()
	missing := make([]string, 0, 2)
	if !fileExists(s.opts.OpenConnectPath) {
		missing = append(missing, "openconnect.exe")
	}
	if !fileExists(s.opts.SingBoxPath) {
		missing = append(missing, "sing-box.exe")
	}
	if len(missing) > 0 {
		return connectionerr.Wrap("tools_missing", "tools", fmt.Errorf("missing TUN tool(s): %s", strings.Join(missing, ", ")))
	}
	return nil
}

func (s *Session) Start(ctx context.Context, start StartOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := validateISPProxy(s.opts.ISPProxy); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	start.report(0, 20, "检查连接组件", "正在停止上次 TUN 会话")
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.stopLocked(); err != nil {
		return fmt.Errorf("stop previous TUN session: %w", err)
	}
	start.report(0, 20, "检查连接组件", "正在检查 OpenConnect 和 sing-box 文件")
	if err := s.ToolsAvailable(); err != nil {
		return err
	}
	if strings.TrimSpace(start.Server) == "" || strings.TrimSpace(start.Username) == "" {
		return fmt.Errorf("missing OpenConnect server or username")
	}
	if strings.TrimSpace(start.Password) == "" {
		return fmt.Errorf("missing OpenConnect password")
	}
	if s.opts.DataDir == "" {
		return fmt.Errorf("missing TUN data directory")
	}
	start.report(0, 25, "准备连接组件", "连接组件已检查，正在准备运行目录")
	if err := os.MkdirAll(s.opts.DataDir, 0755); err != nil {
		return err
	}
	s.scriptPath = filepath.Join(s.opts.DataDir, "openconnect-lite.js")
	s.statePath = filepath.Join(s.opts.DataDir, "openconnect-state.txt")
	s.configPath = filepath.Join(s.opts.DataDir, "sing-box-tun.json")
	start.report(0, 25, "清理旧连接", "正在检查并清理本程序遗留的连接进程")
	s.cleanupStaleBackendProcessesContext(ctx)
	if err := waitForInterfaceRemoval(s.opts.InterfaceName, 3*time.Second, func(name string) bool {
		iface, err := net.InterfaceByName(name)
		return err == nil && iface != nil
	}); err != nil {
		return err
	}
	if err := s.cleanupOwnedTransportRoute(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		_ = s.stopLocked()
		return err
	}

	start.report(0, 30, "检查本地接口", "正在解析本地默认网关对应的网络接口")
	localName, err := s.resolveLocalInterfaceNameContext(ctx)
	if err != nil {
		_ = s.stopLocked()
		return err
	}
	start.report(0, 32, "准备 VPN 配置", "本地接口已确认，正在写入 VPN 网络配置脚本")
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.writeOpenConnectScript(); err != nil {
		return err
	}
	for _, path := range []string{s.statePath, s.statePath + ".error", s.statePath + ".tmp"} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("clear previous OpenConnect readiness: %w", err)
		}
	}

	if err := ctx.Err(); err != nil {
		_ = s.stopLocked()
		return err
	}
	if start.OnStage != nil {
		start.OnStage("vpn")
	}
	start.report(1, 35, "启动 VPN 连接", "连接配置已准备，正在启动 OpenConnect")
	if err := ctx.Err(); err != nil {
		_ = s.stopLocked()
		return err
	}
	openStarted := time.Now()
	openConnectCmd, done, err := s.startOpenConnect(start)
	if err != nil {
		return err
	}
	s.openConnectCmd = openConnectCmd
	s.openConnectDone = done
	start.report(1, 45, "等待 VPN 连接", "OpenConnect 已启动，等待服务器认证及 VPN 接口配置完成")

	vpnName, err := s.waitForVPNInterface(ctx, localName, 45*time.Second)
	if err != nil {
		_ = s.stopLocked()
		return err
	}
	if err := ctx.Err(); err != nil {
		_ = s.stopLocked()
		return err
	}
	log.Printf("OpenConnect interface ready after %v", time.Since(openStarted).Round(time.Millisecond))
	s.localInterfaceName = localName
	s.vpnInterfaceName = vpnName
	if start.OnStage != nil {
		start.OnStage("split")
	}
	start.report(2, 65, "准备 TUN 分流", "VPN 接口已就绪，正在生成 TUN 分流配置")
	if err := s.startSingBoxLockedProgressContext(ctx, start.DirectCIDRs, start.ProtectedCIDRs, start.SplitEnabled, func(percent int, detail, activity string) {
		start.report(2, percent, detail, activity)
	}); err != nil {
		_ = s.stopLocked()
		return err
	}
	if err := ctx.Err(); err != nil {
		_ = s.stopLocked()
		return err
	}

	s.lastDirectCIDRs = append([]string(nil), start.DirectCIDRs...)
	s.lastProtectedCIDRs = append([]string(nil), start.ProtectedCIDRs...)
	s.lastSplit = start.SplitEnabled
	log.Printf("OpenConnect TUN backend started: tun=%s local_interface=%s vpn_interface=%s split=%v direct_cidrs=%d protected_cidrs=%d",
		s.opts.InterfaceName, s.localInterfaceName, s.vpnInterfaceName, start.SplitEnabled, len(start.DirectCIDRs), len(start.ProtectedCIDRs))
	// 隧道就绪后开始周期探测；Stop 会把它停掉。
	s.startHealthProbeLocked()
	return nil
}

func (s *Session) Refresh(ctx context.Context, directCIDRs []string, protectedCIDRs []string, splitEnabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.openConnectAliveLocked() {
		return fmt.Errorf("OpenConnect TUN session is not active")
	}
	opts := s.singBoxConfigOptions(directCIDRs, protectedCIDRs, splitEnabled)
	configBytes, err := BuildSingBoxConfig(opts)
	if err != nil {
		return err
	}
	defer clear(configBytes)
	ruleFiles, err := buildRuleSetFiles(opts.RuleSetDir, opts)
	if err != nil {
		return err
	}
	configHash := sha256.Sum256(configBytes)
	if s.singBoxAliveLocked() && configHash == s.lastSingBoxConfigHash {
		if err := writeRuleSetFiles(ruleFiles); err != nil {
			return err
		}
		s.lastDirectCIDRs = append([]string(nil), directCIDRs...)
		s.lastProtectedCIDRs = append([]string(nil), protectedCIDRs...)
		s.lastSplit = splitEnabled
		log.Printf("OpenConnect TUN rule files updated without restarting sing-box: direct_cidrs=%d foreign_domains=%d foreign_cidrs=%d", len(directCIDRs), len(s.opts.ForeignDomains), len(s.opts.ForeignCIDRs))
		return nil
	}
	if err := s.stopSingBoxLocked(); err != nil {
		return fmt.Errorf("stop sing-box before refresh: %w", err)
	}
	if err := s.startSingBoxLockedContext(ctx, directCIDRs, protectedCIDRs, splitEnabled); err != nil {
		return err
	}
	s.lastDirectCIDRs = append([]string(nil), directCIDRs...)
	s.lastProtectedCIDRs = append([]string(nil), protectedCIDRs...)
	s.lastSplit = splitEnabled
	log.Printf("OpenConnect TUN routes refreshed: split=%v direct_cidrs=%d protected_cidrs=%d",
		splitEnabled, len(directCIDRs), len(protectedCIDRs))
	return nil
}

func (s *Session) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopLocked()
}

func (s *Session) Presence() monitor.VPNPresence {
	s.mu.Lock()
	defer s.mu.Unlock()
	openConnectStarted := s.openConnectCmd != nil
	singBoxStarted := s.singBoxCmd != nil
	openConnectAlive := s.openConnectAliveLocked()
	singBoxAlive := s.singBoxAliveLocked()
	if openConnectAlive && singBoxAlive {
		return monitor.PresenceConnected
	}
	if openConnectStarted || singBoxStarted {
		// A TUN session is only usable when both halves are alive. Treat a
		// partial backend as disconnected so the monitor can clean up and
		// reconnect instead of preserving a broken route indefinitely.
		return monitor.PresenceDisconnected
	}
	return monitor.PresenceDisconnected
}

func (s *Session) Active() bool {
	return s.Presence() == monitor.PresenceConnected
}

func (s *Session) startOpenConnect(start StartOptions) (*exec.Cmd, chan error, error) {
	args := s.openConnectArgs(start)
	log.Printf("Starting OpenConnect: %s %s", s.opts.OpenConnectPath, RedactArgs(args))
	cmd := exec.Command(s.opts.OpenConnectPath, args...)
	cmd.Env = append(os.Environ(),
		"ANYCONNECT_SPLIT_LOCAL_GATEWAY="+s.opts.LocalGateway,
		"ANYCONNECT_SPLIT_LOCAL_INTERFACE="+strconv.Itoa(s.opts.LocalInterfaceIndex),
		"ANYCONNECT_SPLIT_STATE_FILE="+s.statePath,
	)
	cmd.SysProcAttr = backendProcessAttributes()

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	s.openConnectAuthFailed.Store(false)
	var pipes sync.WaitGroup
	pipes.Add(2)
	go func() {
		defer pipes.Done()
		s.logOpenConnectPipe(stdout)
	}()
	go func() {
		defer pipes.Done()
		s.logOpenConnectPipe(stderr)
	}()

	if _, err := stdin.Write([]byte(start.Password + "\n")); err != nil {
		_ = killProcessTree(cmd)
		return nil, nil, err
	}
	_ = stdin.Close()

	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		pipes.Wait()
		if err != nil {
			log.Printf("OpenConnect exited: %v", err)
		} else {
			log.Printf("OpenConnect exited")
		}
		done <- err
		close(done)
	}()
	return cmd, done, nil
}

func (s *Session) startSingBoxLocked(directCIDRs []string, protectedCIDRs []string, splitEnabled bool) error {
	return s.startSingBoxLockedContext(context.Background(), directCIDRs, protectedCIDRs, splitEnabled)
}

func (s *Session) startSingBoxLockedContext(ctx context.Context, directCIDRs []string, protectedCIDRs []string, splitEnabled bool) error {
	return s.startSingBoxLockedProgressContext(ctx, directCIDRs, protectedCIDRs, splitEnabled, nil)
}

func (s *Session) startSingBoxLockedProgressContext(ctx context.Context, directCIDRs []string, protectedCIDRs []string, splitEnabled bool, progress func(int, string, string)) error {
	report := func(percent int, detail, activity string) {
		if progress != nil {
			progress(percent, detail, activity)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report(65, "生成 TUN 配置", "正在生成网卡、DNS 和分流规则配置")
	if err := ctx.Err(); err != nil {
		return err
	}
	opts := s.singBoxConfigOptions(directCIDRs, protectedCIDRs, splitEnabled)
	configBytes, err := BuildSingBoxConfig(opts)
	if err != nil {
		return err
	}
	ruleFiles, err := buildRuleSetFiles(opts.RuleSetDir, opts)
	if err != nil {
		clear(configBytes)
		return err
	}
	// The ISP configuration contains credentials and travels only over stdin.
	configHash := sha256.Sum256(configBytes)
	// The normal, credential-free configuration keeps its existing file path.
	configPath := s.configPath
	if strings.TrimSpace(configPath) == "" {
		configPath = filepath.Join(s.opts.DataDir, "sing-box-tun.json")
		s.configPath = configPath
	}
	report(70, "准备 TUN 配置", "TUN 配置已生成，正在准备分流服务")
	if err := ctx.Err(); err != nil {
		clear(configBytes)
		return err
	}
	if err := writeRuleSetFiles(ruleFiles); err != nil {
		clear(configBytes)
		return err
	}
	cmd, err := s.prepareSingBoxCommand(configPath, configBytes)
	if err != nil {
		clear(configBytes)
		return err
	}
	if err := ctx.Err(); err != nil {
		clear(configBytes)
		return err
	}
	report(75, "启动分流服务", "TUN 配置已准备，正在启动 sing-box")
	if err := ctx.Err(); err != nil {
		clear(configBytes)
		return err
	}
	cmd.SysProcAttr = backendProcessAttributes()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		clear(configBytes)
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		clear(configBytes)
		return err
	}
	tunStarted := time.Now()
	if err := cmd.Start(); err != nil {
		clear(configBytes)
		return err
	}
	proxy := cloneISPProxy(s.opts.ISPProxy)
	keepNoise := verboseSingBoxLog(s.opts.SingBoxLogLevel)
	go logSingBoxPipe(stdout, proxy, keepNoise)
	go logSingBoxPipe(stderr, proxy, keepNoise)

	done := make(chan error, 1)
	go func() {
		defer clear(configBytes)
		err := cmd.Wait()
		if err != nil {
			log.Printf("sing-box exited: %v", err)
		} else {
			log.Printf("sing-box exited")
		}
		done <- err
		close(done)
	}()
	s.singBoxCmd = cmd
	s.singBoxDone = done
	s.configPath = configPath
	report(80, "检查 TUN 网卡", "sing-box 已启动，等待 TUN 网卡出现")
	if err := s.waitForSingBoxProgressContext(ctx, 12*time.Second, func() {
		log.Printf("TUN interface visible after %v", time.Since(tunStarted).Round(time.Millisecond))
		report(85, "检查 TUN 稳定性", "TUN 网卡已出现，正在确认网卡持续可见且 sing-box 未退出")
	}); err != nil {
		_ = s.stopSingBoxLocked()
		return err
	}
	log.Printf("TUN stability confirmed after %v", time.Since(tunStarted).Round(time.Millisecond))
	report(95, "TUN 网络已就绪", "TUN 网卡和 sing-box 已通过稳定性检查")
	s.lastSingBoxConfigHash = configHash
	return nil
}

// cleanupStaleBackendProcessesContext 结束上次运行遗留的、属于本安装的
// openconnect / sing-box 进程。以前用 PowerShell 查 Win32_Process，每次连接
// 都要 1.5–3 秒，之后还无条件再等 500ms；现在直接枚举进程并读取命令行，
// 只有真的结束了进程才等它释放网卡。
func (s *Session) cleanupStaleBackendProcessesContext(parent context.Context) {
	if parent.Err() != nil {
		return
	}
	stopped, err := terminateStaleBackendProcesses(s.staleBackendNeedles())
	if err != nil {
		log.Printf("Warning: stale TUN process cleanup failed: %v", err)
	}
	if stopped == 0 {
		return
	}
	log.Printf("Stopped %d stale TUN backend process(es) left by a previous session", stopped)
	select {
	case <-parent.Done():
	case <-time.After(500 * time.Millisecond):
	}
}

// staleBackendNeedles 是识别本安装后台进程的命令行标记。
func (s *Session) staleBackendNeedles() []string {
	candidates := []string{s.configPath, s.scriptPath, s.opts.InterfaceName, s.opts.DataDir}
	if s.opts.ISPProxy != nil {
		// stdin has no config filename in its command line. Match this
		// installation's explicit --directory marker, never generic stdin.
		candidates = []string{s.opts.DataDir, s.scriptPath}
	}
	needles := make([]string, 0, len(candidates))
	for _, needle := range candidates {
		if needle = strings.TrimSpace(needle); needle != "" {
			needles = append(needles, needle)
		}
	}
	return needles
}

// commandLineMatchesAny 与原 PowerShell 的 -like '*needle*' 一致：不区分大小写的子串匹配。
func commandLineMatchesAny(commandLine string, needles []string) bool {
	lower := strings.ToLower(commandLine)
	for _, needle := range needles {
		if needle != "" && strings.Contains(lower, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

func (s *Session) waitForVPNInterface(ctx context.Context, localName string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if data, err := os.ReadFile(s.statePath + ".error"); err == nil {
			return "", fmt.Errorf("OpenConnect network configuration failed: %s", strings.TrimSpace(string(data)))
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("read OpenConnect configuration result: %w", err)
		}
		if !s.openConnectAliveLocked() {
			if s.openConnectAuthFailed.Load() {
				return "", ErrOpenConnectAuthentication
			}
			return "", fmt.Errorf("OpenConnect exited before VPN interface became available")
		}
		if name, err := s.readStateInterfaceName(); err == nil {
			return name, nil
		} else {
			lastErr = err
		}
		// An adapter can exist before the script has assigned its address and
		// protected the VPN transport route. Only this session's ready file counts.
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(min(500*time.Millisecond, time.Until(deadline))):
		}
	}
	return "", connectionerr.Wrap("stage_timeout", "vpn", fmt.Errorf("OpenConnect VPN interface not available: %w", lastErr))
}

func (s *Session) waitForSingBox(timeout time.Duration) error {
	return s.waitForSingBoxContext(context.Background(), timeout)
}

func (s *Session) waitForSingBoxContext(ctx context.Context, timeout time.Duration) error {
	return s.waitForSingBoxProgressContext(ctx, timeout, nil)
}

func (s *Session) waitForSingBoxProgressContext(ctx context.Context, timeout time.Duration, detected func()) error {
	deadline := time.Now().Add(timeout)
	var readySince time.Time
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.singBoxAliveLocked() {
			return fmt.Errorf("sing-box exited before TUN became ready")
		}
		if iface, err := net.InterfaceByName(s.opts.InterfaceName); err == nil && iface != nil {
			now := time.Now()
			if readySince.IsZero() {
				readySince = now
				if detected != nil {
					detected()
				}
			}
			if now.Sub(readySince) >= singBoxStableWindow {
				return nil
			}
		} else {
			readySince = time.Time{}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(singBoxPollInterval, time.Until(deadline))):
		}
	}
	return connectionerr.Wrap("tun_adapter", "split", fmt.Errorf("sing-box TUN interface %s did not become ready within %s", s.opts.InterfaceName, timeout))
}

func (s *Session) stopLocked() error {
	var errs []string
	s.stopHealthProbeLocked()
	if s.health != nil {
		s.health.reset()
	}
	if err := s.stopSingBoxLocked(); err != nil {
		errs = append(errs, err.Error())
		if s.singBoxCmd != nil {
			return errors.New(strings.Join(errs, "; "))
		}
	}
	if s.openConnectCmd != nil {
		if err := stopBackendProcess(s.openConnectCmd, s.openConnectDone); err != nil {
			errs = append(errs, err.Error())
			return errors.New(strings.Join(errs, "; "))
		}
	}
	if err := s.cleanupOwnedTransportRoute(); err != nil {
		errs = append(errs, err.Error())
	}
	s.openConnectCmd = nil
	s.openConnectDone = nil
	s.openConnectAuthFailed.Store(false)
	s.lastDirectCIDRs = nil
	s.lastProtectedCIDRs = nil
	s.lastSplit = false
	s.lastSingBoxConfigHash = [sha256.Size]byte{}
	s.localInterfaceName = ""
	s.vpnInterfaceName = ""
	if s.statePath != "" {
		_ = os.Remove(s.statePath)
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (s *Session) stopSingBoxLocked() error {
	if s.singBoxCmd == nil {
		return nil
	}
	err := stopBackendProcess(s.singBoxCmd, s.singBoxDone)
	if err != nil {
		return err
	}
	s.singBoxCmd = nil
	s.singBoxDone = nil
	return waitForInterfaceRemoval(s.opts.InterfaceName, 3*time.Second, func(name string) bool {
		iface, err := net.InterfaceByName(name)
		return err == nil && iface != nil
	})
}

func (s *Session) openConnectAliveLocked() bool {
	return processAlive(s.openConnectCmd, s.openConnectDone)
}

func (s *Session) singBoxAliveLocked() bool {
	return processAlive(s.singBoxCmd, s.singBoxDone)
}

func processAlive(cmd *exec.Cmd, done <-chan error) bool {
	if cmd == nil {
		return false
	}
	if done == nil {
		return cmd.ProcessState == nil
	}
	select {
	case <-done:
		return false
	default:
		return true
	}
}

func killProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	kill := exec.Command("taskkill", "/T", "/F", "/PID", pid)
	kill.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	output, err := kill.CombinedOutput()
	if err != nil && !strings.Contains(strings.ToLower(string(output)), "not found") {
		return fmt.Errorf("taskkill %s failed: %s: %w", pid, strings.TrimSpace(string(output)), err)
	}
	return nil
}

func OpenConnectArgs(server, username, scriptPath string) []string {
	return []string{
		"--protocol=anyconnect",
		"--user=" + username,
		"--passwd-on-stdin",
		// --non-inter 让 OpenConnect 在服务器要求额外交互（例如选择分组、
		// 二次认证）时立刻失败，而不是无提示地等待标准输入直到超时。
		"--non-inter",
		"--script", scriptPath,
		server,
	}
}

func (s *Session) openConnectArgs(start StartOptions) []string {
	args := OpenConnectArgs(start.Server, start.Username, s.scriptPath)
	switch strings.ToLower(strings.TrimSpace(s.opts.SingBoxLogLevel)) {
	case "debug", "trace":
		args = append([]string{"--verbose"}, args...)
	}
	return args
}

func RedactArgs(args []string) string {
	return diagnostics.Redact(strings.Join(args, " "))
}

func (s *Session) resolveLocalInterfaceName() (string, error) {
	return s.resolveLocalInterfaceNameContext(context.Background())
}

func (s *Session) resolveLocalInterfaceNameContext(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(s.opts.LocalInterfaceName) != "" {
		return strings.TrimSpace(s.opts.LocalInterfaceName), nil
	}

	// Interface indexes are assigned by Windows and can change after a reboot,
	// adapter reset, or network reconnect. Always resolve the current default
	// route at connection time instead of trusting the persisted index.
	// 跳过本项目自己的 TUN 网卡：重连时它可能还在，把直连出口绑到它上面会形成环路。
	current, err := monitor.GetUplinkDefaultRouteContext(ctx)
	if err != nil {
		return "", fmt.Errorf("resolve current local default route: %w", err)
	}
	if current.InterfaceIndex <= 0 {
		return "", fmt.Errorf("resolve current local default route: interface index is invalid")
	}
	iface, err := net.InterfaceByIndex(current.InterfaceIndex)
	if err != nil || iface == nil || strings.TrimSpace(iface.Name) == "" {
		if err == nil {
			err = fmt.Errorf("interface is unavailable")
		}
		return "", fmt.Errorf("resolve current local interface index %d: %w", current.InterfaceIndex, err)
	}
	if s.opts.LocalInterfaceIndex != current.InterfaceIndex || s.opts.LocalGateway != current.Gateway {
		log.Printf("Refreshed local default route for TUN: gateway=%s interface_index=%d (previous gateway=%s interface_index=%d)",
			current.Gateway, current.InterfaceIndex, s.opts.LocalGateway, s.opts.LocalInterfaceIndex)
	}
	s.opts.LocalGateway = current.Gateway
	s.opts.LocalInterfaceIndex = current.InterfaceIndex
	return iface.Name, nil
}

func (s *Session) readStateInterfaceName() (string, error) {
	if s.statePath == "" {
		return "", fmt.Errorf("missing OpenConnect state path")
	}
	data, err := os.ReadFile(s.statePath)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(string(data))
	if name == "" {
		return "", fmt.Errorf("OpenConnect state file is empty")
	}
	return name, nil
}

func (s *Session) writeOpenConnectScript() error {
	if s.scriptPath == "" {
		return fmt.Errorf("missing OpenConnect script path")
	}
	script := `var ws = WScript.CreateObject("WScript.Shell");
var fs = WScript.CreateObject("Scripting.FileSystemObject");
var env = ws.Environment("Process");

function e(name) {
    return env(name) || "";
}

function q(value) {
    return "\"" + String(value).replace(/"/g, "\\\"") + "\"";
}

function run(cmd, step) {
    var code = ws.Run(cmd, 0, true);
    if (code !== 0) throw new Error(step + " failed (exit " + code + ")");
}

function writeState(value) {
    var path = e("ANYCONNECT_SPLIT_STATE_FILE");
    if (!path) throw new Error("missing readiness path");
    var f = fs.OpenTextFile(path + ".tmp", 2, true);
    f.WriteLine(value);
    f.Close();
    if (fs.FileExists(path)) fs.DeleteFile(path, true);
    fs.MoveFile(path + ".tmp", path);
}

function deleteState() {
    var path = e("ANYCONNECT_SPLIT_STATE_FILE");
    if (!path) return;
    if (fs.FileExists(path)) fs.DeleteFile(path, true);
}

// The receipt authorizes the Go owner to remove exactly this route later. Same
// JSON fields as the PowerShell path; all values are validated digits and dots.
function writeOwnedTransport(prefix, index, gateway) {
    var path = e("ANYCONNECT_SPLIT_STATE_FILE");
    if (!path) throw new Error("missing readiness path");
    var f = fs.OpenTextFile(path + ".transport", 2, true);
    f.Write('{"destination_prefix":"' + prefix + '","interface_index":' + index + ',"next_hop":"' + gateway + '"}');
    f.Close();
}

var reason = e("reason").toLowerCase();
try {
if (reason === "connect") {
    var tunIdx = e("TUNIDX");
    var tunDev = e("TUNDEV");
    var ip4 = e("INTERNAL_IP4_ADDRESS");
    var mask4 = e("INTERNAL_IP4_NETMASK") || "255.255.255.255";
    var mtu = e("INTERNAL_IP4_MTU");
    var vpnGateway = e("VPNGATEWAY");
    var localGateway = e("ANYCONNECT_SPLIT_LOCAL_GATEWAY");
    var localInterface = e("ANYCONNECT_SPLIT_LOCAL_INTERFACE");

    deleteState();
    var failurePath = e("ANYCONNECT_SPLIT_STATE_FILE") + ".error";
    if (fs.FileExists(failurePath)) fs.DeleteFile(failurePath, true);
    if (!tunDev || !/^\d+$/.test(tunIdx) || !/^[1-9]\d*$/.test(localInterface) ||
        !/^[\d.]+$/.test(ip4) || !/^[\d.]+$/.test(mask4) || !vpnGateway || !localGateway)
        throw new Error("incomplete VPN IPv4 configuration");
    // Protect the encrypted transport before installing the VPN default route.
    // Fast path: netsh creates the /32 in about 0.1 s, while PowerShell needs
    // 1-2 s just to load its NetTCPIP module and OpenConnect waits for this
    // script. netsh fails when an identical route already exists (it belongs to
    // someone else and is already correct) or on a real error; the precise
    // PowerShell path below resolves both and never claims a route it did not
    // create. Only a route this script created gets an ownership receipt.
    var transportPrefix = vpnGateway + "/32";
    var ipv4Literal = /^\d{1,3}(\.\d{1,3}){3}$/;
    if (ipv4Literal.test(vpnGateway) && ipv4Literal.test(localGateway) &&
        ws.Run("netsh interface ipv4 add route prefix=" + transportPrefix + " interface=" + localInterface +
            " nexthop=" + localGateway + " metric=1 store=active", 0, true) === 0) {
        writeOwnedTransport(transportPrefix, localInterface, localGateway);
    } else run('powershell.exe -NoProfile -NonInteractive -Command "' +
        '$ErrorActionPreference=\'Stop\'; $prefix=$env:VPNGATEWAY+\'/32\'; ' +
        '$index=[int]$env:ANYCONNECT_SPLIT_LOCAL_INTERFACE; $gateway=$env:ANYCONNECT_SPLIT_LOCAL_GATEWAY; ' +
        '$existing=Get-NetRoute -AddressFamily IPv4 -InterfaceIndex $index -PolicyStore ActiveStore -ErrorAction Stop | Where-Object { $_.DestinationPrefix -eq $prefix -and $_.NextHop -eq $gateway }; ' +
        'if (!$existing) { New-NetRoute -DestinationPrefix $prefix -InterfaceIndex $index -NextHop $gateway -RouteMetric 1 -PolicyStore ActiveStore -ErrorAction Stop | Out-Null; ' +
        '$owned=@{destination_prefix=$prefix; interface_index=$index; next_hop=$gateway} | ConvertTo-Json -Compress; ' +
        '[IO.File]::WriteAllText($env:ANYCONNECT_SPLIT_STATE_FILE+\'.transport\',$owned,[Text.UTF8Encoding]::new($false)) }"', 'protect VPN transport route');
    if (mtu) {
        if (!/^\d+$/.test(mtu)) throw new Error("invalid VPN MTU");
        run("netsh interface ipv4 set subinterface " + tunIdx + " mtu=" + mtu + " store=active", "configure VPN MTU");
    }
    run("netsh interface ip set interface " + tunIdx + " metric=1 store=active", "configure VPN metric");
    run("netsh interface ip set address " + tunIdx + " static " + ip4 + " " + mask4 + " " + ip4 + " gwmetric=1 store=active", "configure VPN IPv4");
    writeState(tunDev);
} else if (reason === "disconnect") {
    deleteState();
    // The Go owner removes only the exact route recorded when this script
    // created it, after OpenConnect and its network callback have exited.
}
} catch (error) {
    WScript.Echo("OpenConnect network script: " + error.message);
    try {
        deleteState();
        var errorFile = fs.OpenTextFile(e("ANYCONNECT_SPLIT_STATE_FILE") + ".error", 2, true);
        errorFile.WriteLine(error.message);
        errorFile.Close();
    } catch (reportError) {
        WScript.Echo("Cannot write network failure result: " + reportError.message);
    }
    WScript.Quit(1);
}
WScript.Quit(0);
`
	return os.WriteFile(s.scriptPath, []byte(script), 0644)
}

func logPipe(prefix string, pipe interface{ Read([]byte) (int, error) }) {
	logPipeWithObserver(prefix, pipe, nil)
}

func (s *Session) logOpenConnectPipe(pipe interface{ Read([]byte) (int, error) }) {
	logPipeWithObserver("openconnect", pipe, func(line string) {
		if isOpenConnectAuthFailureLine(line) {
			s.openConnectAuthFailed.Store(true)
		}
		if signal := classifyOpenConnectLine(line); signal != signalNone && s.health != nil {
			s.health.observeSignal(signal, time.Now())
		}
	})
}

func logPipeWithObserver(prefix string, pipe interface{ Read([]byte) (int, error) }, observe func(string)) {
	scanner := bufio.NewScanner(pipe)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			if observe != nil {
				observe(line)
			}
			log.Printf("%s: %s", prefix, diagnostics.Redact(line))
		}
	}
}

// isOpenConnectAuthFailureLine 判断服务器是否明确拒绝了这组凭据。真实的密码错误
// 输出依次是（2026-11-08 日志）：
//
//	Login failed.
//	User input required in non-interactive mode
//	Failed to complete authentication
//
// 只认前两行：第一行是服务器回的拒绝，第二行是服务器要求重新输入（密码错误、
// 密码过期要改、需要额外验证码），程序都没法自己补。第三行不能单独算：认证阶段
// 连不上服务器（DNS 失败、TLS 中断）时 OpenConnect 也打印它，误判成认证失败会让
// 自动恢复停掉，并作废内存里的密码、弹登录框。
func isOpenConnectAuthFailureLine(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	return strings.Contains(lower, "login failed") ||
		strings.Contains(lower, "user input required in non-interactive mode")
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

type ConfigOptions struct {
	RuleSetDir     string
	InterfaceName  string
	TunAddress     string
	LocalInterface string
	VPNInterface   string
	DirectCIDRs    []string
	ProtectedCIDRs []string
	DirectDomains  []string
	ForeignDomains []string
	ForeignCIDRs   []string
	SplitMode      string
	LogLevel       string
	SplitEnabled   bool
	ISPProxy       *ISPProxyOptions
	// LocalDNSServer 是自定义本地 UDP DNS 地址；留空时使用内置加密公共 DNS
	// （https://223.5.5.5/dns-query，见 defaultLocalDNSServer）。
	LocalDNSServer string
}

// isDomesticDirect reports whether the split mode defaults traffic to direct
// (only foreign whitelist goes through VPN).
func (o ConfigOptions) isDomesticDirect() bool {
	return strings.EqualFold(strings.TrimSpace(o.SplitMode), "domestic_direct")
}

func normalizeSingBoxLogLevel(level string) string {
	level = strings.ToLower(strings.TrimSpace(level))
	switch level {
	case "trace", "debug", "info", "warn", "error", "fatal", "panic":
		return level
	default:
		return "warn"
	}
}

func BuildSingBoxConfig(opts ConfigOptions) ([]byte, error) {
	if err := validateISPProxy(opts.ISPProxy); err != nil {
		return nil, err
	}
	if opts.InterfaceName == "" {
		opts.InterfaceName = defaultInterfaceName
	}
	if opts.TunAddress == "" {
		opts.TunAddress = defaultTunAddress
	}
	if strings.TrimSpace(opts.LocalInterface) == "" || strings.TrimSpace(opts.VPNInterface) == "" {
		return nil, fmt.Errorf("missing local or VPN interface")
	}
	whitelistMatch := func(tag, field string, values []string) map[string]any {
		if opts.RuleSetDir != "" {
			return map[string]any{"rule_set": tag}
		}
		return map[string]any{field: uniqueStrings(values)}
	}
	// rejectQUICRule 把一条白名单匹配改成“这个方向的 UDP/443 直接拒绝”。
	// 用在经 TCP-only 代理出去的方向上：让 QUIC 立刻失败、应用马上改用 TCP，
	// 而不是先发一轮注定失败的 UDP 再回落。
	rejectQUICRule := func(match map[string]any) map[string]any {
		match["network"] = "udp"
		match["port"] = 443
		match["action"] = "reject"
		return match
	}

	rules := []map[string]any{
		{"action": "sniff"},
		{
			"protocol": []string{"dns"},
			"action":   "hijack-dns",
		},
		{
			"ip_is_private": true,
			"outbound":      "direct-local",
		},
	}
	if len(opts.ProtectedCIDRs) > 0 {
		rules = append(rules, map[string]any{
			"ip_cidr":  uniqueStrings(opts.ProtectedCIDRs),
			"outbound": "direct-local",
		})
	}
	rules = append(rules,
		map[string]any{"process_name": claudeProcessNames(), "outbound": "vpn-direct"},
		map[string]any{"domain_suffix": claudeDomains(), "outbound": "vpn-direct"},
	)

	domesticDirect := opts.isDomesticDirect()
	finalOutbound := "vpn-direct"
	dnsFinal := "dns-vpn"

	if domesticDirect && opts.SplitEnabled {
		// 默认全部直连：仅国外白名单走 VPN。
		finalOutbound = "direct-local"
		dnsFinal = "dns-local"
		hasForeignCIDR := len(opts.ForeignCIDRs) > 0 || opts.RuleSetDir != ""
		hasForeignDomain := len(opts.ForeignDomains) > 0 || opts.RuleSetDir != ""
		// ISP 线路的 VPN 出口是 TCP-only 的 SOCKS5（见下面的 "network":"tcp"）。
		// 白名单网站用 QUIC 时代理根本发不出去，只会先失败一次再回落 TCP。
		// 先按同一份白名单拒掉这些方向的 UDP/443，浏览器直接走 TCP；国内和其他
		// 直连流量不匹配这两条规则，QUIC 照常可用。
		if opts.ISPProxy != nil {
			if hasForeignCIDR {
				rules = append(rules, rejectQUICRule(whitelistMatch(foreignCIDRRuleSet, "ip_cidr", opts.ForeignCIDRs)))
			}
			if hasForeignDomain {
				rules = append(rules, rejectQUICRule(whitelistMatch(foreignDomainRuleSet, "domain_suffix", opts.ForeignDomains)))
			}
		}
		if hasForeignCIDR {
			rule := whitelistMatch(foreignCIDRRuleSet, "ip_cidr", opts.ForeignCIDRs)
			rule["outbound"] = "vpn-direct"
			rules = append(rules, rule)
		}
		if hasForeignDomain {
			rule := whitelistMatch(foreignDomainRuleSet, "domain_suffix", opts.ForeignDomains)
			rule["outbound"] = "vpn-direct"
			rules = append(rules, rule)
		}
	} else if opts.SplitEnabled {
		// 默认全部走 VPN：仅国内白名单直连。
		if len(opts.DirectCIDRs) > 0 || opts.RuleSetDir != "" {
			rule := whitelistMatch(directCIDRRuleSet, "ip_cidr", opts.DirectCIDRs)
			rule["outbound"] = "direct-local"
			rules = append(rules, rule)
		}
		if len(opts.DirectDomains) > 0 || opts.RuleSetDir != "" {
			rule := whitelistMatch(directDomainRuleSet, "domain_suffix", opts.DirectDomains)
			rule["outbound"] = "direct-local"
			rules = append(rules, rule)
		}
	}
	// Keep the existing VPN-default QUIC policy, but do not apply it to
	// domestic-direct traffic: unmatched connections use the physical uplink
	// and must not be rejected just because they use UDP/443.
	if finalOutbound == "vpn-direct" {
		rules = append(rules, map[string]any{
			"network": "udp",
			"port":    443,
			"action":  "reject",
		})
	}
	// Build DNS configuration
	localDNS := strings.TrimSpace(opts.LocalDNSServer)
	localDNSServer := map[string]any{
		"type":   defaultLocalDNSType,
		"tag":    "dns-local",
		"server": defaultLocalDNSServer,
		"detour": "direct-local",
	}
	if localDNS != "" {
		localDNSServer = map[string]any{
			"type":   "udp",
			"tag":    "dns-local",
			"server": localDNS,
			"detour": "direct-local",
		}
	}
	dnsServers := []map[string]any{
		{
			"type": "tls", "tag": "dns-vpn", "server": "8.8.8.8", "detour": "vpn-direct",
		},
		localDNSServer,
	}
	// The TUN inbound only configures IPv4 with strict_route enabled, so Windows
	// WFP blocks outbound IPv6 sockets while TUN is active. Keep DNS IPv4-only
	// across both split modes so apps never receive unreachable AAAA records.
	dnsStrategy := "ipv4_only"
	dnsConfig := map[string]any{
		"servers":  dnsServers,
		"final":    dnsFinal,
		"strategy": dnsStrategy,
	}
	// Build DNS routing rules based on the active split mode.
	if domesticDirect && opts.SplitEnabled {
		if opts.RuleSetDir != "" {
			dnsConfig["rules"] = []map[string]any{{"rule_set": foreignDomainRuleSet, "server": "dns-vpn", "strategy": "ipv4_only"}}
		} else if len(opts.ForeignDomains) > 0 {
			suffixes := make([]string, 0, len(opts.ForeignDomains))
			for _, d := range uniqueStrings(opts.ForeignDomains) {
				d = strings.TrimPrefix(d, ".")
				if d != "" {
					suffixes = append(suffixes, d)
				}
			}
			if len(suffixes) > 0 {
				dnsConfig["rules"] = []map[string]any{
					{
						"domain_suffix": suffixes,
						"server":        "dns-vpn",
						"strategy":      "ipv4_only",
					},
				}
			}
		}
	} else if opts.SplitEnabled && opts.RuleSetDir != "" {
		dnsConfig["rules"] = []map[string]any{{"rule_set": directDomainRuleSet, "server": "dns-local"}}
	} else if opts.SplitEnabled && len(opts.DirectDomains) > 0 {
		// In foreign_direct split mode, route domestic domains to local DNS
		suffixes := make([]string, 0, len(opts.DirectDomains))
		for _, d := range uniqueStrings(opts.DirectDomains) {
			d = strings.TrimPrefix(d, ".")
			if d != "" {
				suffixes = append(suffixes, d)
			}
		}
		if len(suffixes) > 0 {
			dnsConfig["rules"] = []map[string]any{
				{
					"domain_suffix": suffixes,
					"server":        "dns-local",
				},
			}
		}
	}
	existingDNSRules, _ := dnsConfig["rules"].([]map[string]any)
	dnsConfig["rules"] = append([]map[string]any{
		{"process_name": claudeProcessNames(), "server": "dns-vpn", "strategy": "ipv4_only"},
		{"domain_suffix": claudeDomains(), "server": "dns-vpn", "strategy": "ipv4_only"},
	}, existingDNSRules...)
	outbounds := []map[string]any{
		{"type": "direct", "tag": "direct-local", "bind_interface": opts.LocalInterface},
		{"type": "direct", "tag": "vpn-direct", "bind_interface": opts.VPNInterface},
	}
	if opts.ISPProxy != nil {
		outbounds[1] = map[string]any{
			"type": "socks", "tag": "vpn-direct", "version": "5", "network": "tcp",
			"server": strings.TrimSpace(opts.ISPProxy.Server), "server_port": opts.ISPProxy.Port,
			"username": opts.ISPProxy.Username, "password": opts.ISPProxy.Password,
			"detour": "vpn-transport",
		}
		outbounds = append(outbounds, map[string]any{
			"type": "direct", "tag": "vpn-transport", "bind_interface": opts.VPNInterface,
		})
	}

	config := map[string]any{
		"log": map[string]any{
			"level": normalizeSingBoxLogLevel(opts.LogLevel),
		},
		"dns": dnsConfig,
		"inbounds": []map[string]any{
			{
				"type":           "tun",
				"tag":            "tun-in",
				"interface_name": opts.InterfaceName,
				"address":        []string{opts.TunAddress},
				"auto_route":     true,
				"strict_route":   true,
				"stack":          "mixed",
			},
		},
		"outbounds": outbounds,
		"route": map[string]any{
			"auto_detect_interface": true,
			// sing-box 1.12 起必须显式指定出站解析域名用的 DNS（1.14 移除旧的隐式
			// 行为）。沿用旧行为：跟当前模式的 DNS 默认服务器一致。
			"default_domain_resolver": dnsFinal,
			"rules":                   rules,
			"final":                   finalOutbound,
		},
	}
	if opts.RuleSetDir != "" {
		sets := []map[string]any{}
		for _, tag := range []string{directCIDRRuleSet, directDomainRuleSet, foreignCIDRRuleSet, foreignDomainRuleSet} {
			sets = append(sets, map[string]any{"type": "local", "tag": tag, "format": "source", "path": filepath.Join(opts.RuleSetDir, tag+".json")})
		}
		config["route"].(map[string]any)["rule_set"] = sets
	}
	return json.MarshalIndent(config, "", "  ")
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
