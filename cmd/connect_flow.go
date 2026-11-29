package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/domainroute"
	"github.com/user/anyconnect-split/internal/monitor"
	"github.com/user/anyconnect-split/internal/route"
	"github.com/user/anyconnect-split/internal/tun"
	"github.com/user/anyconnect-split/internal/ui"
	"github.com/user/anyconnect-split/internal/vpn"
)

// 这个文件放“连接/断开/自动恢复”的编排：选后端、建隧道、断线恢复、清理路由。
// 它原来是 main() 里的四五个互相调用的闭包（约 300 行）。和 route_apply.go 一样，
// 依赖通过结构体显式传入，好让这段只在真实网络下才会暴露问题的逻辑能写单测。

// connectTun 是 TUN 会话接口（*tun.Session 满足它）。
type connectTun interface {
	SetISPProxy(proxy *tun.ISPProxyOptions) error
	Start(ctx context.Context, start tun.StartOptions) error
	Stop() error
}

// connectTray 是连接期间用到的托盘接口（*tray.Tray 满足它）。
type connectTray interface {
	SetStatusBusy(message string)
	SetStatusIdle()
	SetStatusError(message string)
	SetConnectionState(state, phase, errorCode, action string)
	SetCurrentSite(site string)
	ClearCurrentSite()
}

// connectMonitor 是状态机接口（*monitor.Monitor 满足它）。
type connectMonitor interface {
	SetState(state monitor.VPNState)
	State() monitor.VPNState
}

// connectRouteCleaner 是清理路由用的接口（*route.Manager 满足它）。
type connectRouteCleaner interface {
	RemoveAllRoutesContext(ctx context.Context, progress route.ProgressFunc) (removed int, errors int)
}

type connectFlowDeps struct {
	// 运行状态
	Config     func() *config.Config
	Tray       connectTray
	Monitor    connectMonitor
	Tun        connectTun
	Routes     connectRouteCleaner
	Backend    func() string
	SetBackend func(backend string)
	// 连接期依赖
	RefreshLocalRoute func(ctx context.Context) error
	ISPProxy          func(site ui.Site) (*tun.ISPProxyOptions, error)
	TunRules          func(ctx context.Context, site ui.Site, showProgress bool) (direct []string, protected []string, err error)
	Progress          func(ctx context.Context, stage, percent int, detail, activity string)
	ReportFailure     func(ctx context.Context, err error)
	CleanupProgress   route.ProgressFunc
	VPNCLIPath        string
	// 路由操作上下文
	RouteOpsCtx      func() context.Context
	CancelRouteOps   func()
	ResetRouteOps    func()
	ResetRouteOpsCtx func(parent context.Context)
	// 路由规则
	CacheServerIPs func(site ui.Site) []net.IP
	ProtectedIPs   func(site ui.Site) []net.IP
	ProtectedCIDRs func(site ui.Site) []string
	// 会话与恢复
	ConnectionState      *connectionRuntime
	Recovery             *recoveryControl
	AutoRecoveryRunning  *atomic.Bool
	SuppressVPNDetection *atomic.Bool
	ManualConnectionBusy *atomic.Bool
	ModeSwitchMu         *sync.Mutex
	Publish              func()
	// CredentialRejected 在后台路径（自动恢复）因服务器拒绝登录而停下时调用，
	// 让上层提示并弹登录框。可以为空；调用时连接锁可能仍被持有，实现必须异步。
	CredentialRejected func()
}

type connectFlow struct {
	deps connectFlowDeps
}

func newConnectFlow(deps connectFlowDeps) *connectFlow {
	return &connectFlow{deps: deps}
}

func (f *connectFlow) usingTun() bool {
	return f.deps.Backend() == config.TrafficBackendOpenTun
}

// protectedServerCIDRs 把当前节点的服务器地址转成 /32、/128，用来在分流规则里
// 显式保护隧道自身。
func (f *connectFlow) protectedServerCIDRs(site ui.Site) []string {
	ips := f.deps.CacheServerIPs(site)
	cidrs := make([]string, 0, len(ips))
	for _, ip := range ips {
		if ip == nil {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			cidrs = append(cidrs, v4.String()+"/32")
			continue
		}
		if f.deps.Config().IPv6SplitEnabled {
			if v6 := ip.To16(); v6 != nil {
				cidrs = append(cidrs, v6.String()+"/128")
			}
		}
	}
	return route.SummarizeCIDRs(cidrs)
}

// loadSplitCIDRsForSite 计算静态后端需要写进路由表的分流 CIDR。
func (f *connectFlow) loadSplitCIDRsForSite(ctx context.Context, site ui.Site, showProgress bool, includeDomainExceptions bool) ([]string, error) {
	cfg := f.deps.Config()
	if cfg.IsDomesticDirect() {
		return nil, nil
	}

	cidrs := append([]string(nil), cfg.DomesticCIDRs...)

	if !cfg.IPv6SplitEnabled {
		before := len(cidrs)
		cidrs = route.IPv4Only(cidrs)
		if before != len(cidrs) {
			log.Printf("IPv6 split routes disabled, skipped %d IPv6 route(s)", before-len(cidrs))
		}
	}

	protectedIPs := f.deps.ProtectedIPs(site)
	if len(protectedIPs) > 0 {
		filtered, excluded := route.ExcludeCIDRsContainingIPs(cidrs, protectedIPs)
		if len(excluded) > 0 {
			log.Printf("Excluded %d route(s) containing VPN server IP(s) from local split bypass: current_site=%s ips=%v cidrs=%v",
				len(excluded), site.Name, ipStrings(protectedIPs), excluded)
			cidrs = filtered
		}
	}

	if includeDomainExceptions && len(cfg.DomesticDomains) > 0 {
		if showProgress && f.deps.Tray != nil {
			f.deps.Tray.SetStatusBusy("正在解析国内域名例外...")
		}
		domainCIDRs := domainroute.ResolveContext(ctx, cfg.DomesticDomains)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(domainCIDRs) > 0 {
			log.Printf("Resolved %d domestic domain exception routes", len(domainCIDRs))
			cidrs = append(cidrs, domainCIDRs...)
		}
	}
	return summarizeAndValidateRoutePlan("domestic whitelist", cidrs, cfg.RouteEntryLimit)
}

// tunDirectCIDRsForSite 返回 TUN 后端需要的直连/保护 CIDR。
func (f *connectFlow) tunDirectCIDRsForSite(ctx context.Context, site ui.Site, showProgress bool) ([]string, []string, error) {
	protected := f.protectedServerCIDRs(site)
	// TUN 后端在 sing-box 里已经有国内域名的 domain_suffix 直连规则，
	// 这里再把几百个国内域名逐个解析成 CIDR 是重复劳动：每次连接都要串行
	// 等待 DNS，单个域名最长 5 秒且不可取消。静态路由后端仍然需要 CIDR。
	cidrs, err := f.loadSplitCIDRsForSite(ctx, site, showProgress, false)
	if err != nil {
		return nil, protected, err
	}
	return cidrs, protected, nil
}

// targetBaseSplitCIDRs / targetSplitCIDRs 是静态后端“按当前模式重建路由”的两个入口。
func (f *connectFlow) targetBaseSplitCIDRs() ([]string, error) {
	return f.loadSplitCIDRsForSite(context.Background(), f.deps.ConnectionState.Snapshot().Site, false, false)
}

func (f *connectFlow) targetSplitCIDRs(showProgress bool) ([]string, error) {
	return f.loadSplitCIDRsForSite(f.deps.RouteOpsCtx(), f.deps.ConnectionState.Snapshot().Site, showProgress, true)
}

// connect 按配置选择后端并建立连接：优先 OpenConnect + sing-box TUN，
// 不可用时（且配置允许）退回 Cisco 静态路由。
func (f *connectFlow) connect(ctx context.Context, site ui.Site, username, password string) (string, error) {
	ispOptions, err := f.deps.ISPProxy(site)
	if err != nil {
		return "", err
	}
	if err := f.deps.Tun.SetISPProxy(ispOptions); err != nil {
		return "", err
	}
	if err := f.deps.RefreshLocalRoute(ctx); err != nil {
		return "", fmt.Errorf("刷新本地默认路由失败: %w", err)
	}
	cfg := f.deps.Config()
	if cfg.TrafficBackend != config.TrafficBackendCiscoStatic {
		f.deps.Progress(ctx, 0, 15, "准备分流规则", "正在读取 IP 规则、检查 VPN 服务器保护规则和域名例外")
		directCIDRs, protectedCIDRs, err := f.tunDirectCIDRsForSite(ctx, site, false)
		if err != nil {
			log.Printf("OpenConnect TUN skipped, could not load split rules: %v", err)
			if ispOptions != nil {
				return "", fmt.Errorf("ISP 通道无法准备分流规则: %w", err)
			}
		} else if err := f.deps.Tun.Start(ctx, tun.StartOptions{
			Server:         site.Server,
			Username:       username,
			Password:       password,
			DirectCIDRs:    directCIDRs,
			ProtectedCIDRs: protectedCIDRs,
			SplitEnabled:   cfg.SplitTunnelEnabled,
			OnProgress: func(stage, percent int, detail, activity string) {
				f.deps.Progress(ctx, stage, percent, detail, activity)
				state := "connecting"
				if f.deps.AutoRecoveryRunning != nil && f.deps.AutoRecoveryRunning.Load() {
					state = "recovering"
				}
				if f.deps.Tray != nil {
					f.deps.Tray.SetConnectionState(state, []string{"tools", "tunnel", "routes"}[min(max(stage, 0), 2)], "", "")
				}
			},
		}); err == nil {
			f.deps.SetBackend(config.TrafficBackendOpenTun)
			return config.TrafficBackendOpenTun, nil
		} else {
			_ = f.deps.Tun.Stop()
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if errors.Is(err, tun.ErrOpenConnectAuthentication) && f.deps.ConnectionState != nil {
				// 所有连接入口（启动、重连、自动恢复、换网、切线路）都经过这里，
				// 在这一处作废旧密码，下次重连就会弹登录框而不是继续用旧密码。
				log.Println("VPN server rejected the credential; the next reconnect will ask for a new password")
				f.deps.ConnectionState.RejectCredential()
			}
			if ispOptions != nil || !shouldFallbackFromOpenConnect(err, cfg.TrafficBackend) {
				log.Printf("OpenConnect TUN failed without fallback: %v", err)
				return "", err
			}
			log.Printf("OpenConnect TUN unavailable, falling back to Cisco static backend: %v", err)
		}
	}

	if f.deps.VPNCLIPath == "" {
		return "", fmt.Errorf("vpncli.exe not found and OpenConnect TUN is unavailable")
	}
	f.deps.Progress(ctx, 0, 20, "准备 Cisco 连接", "正在检查并清理上次 Cisco 会话")
	vpn.PrepareForNewConnectionContext(ctx, f.deps.VPNCLIPath)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f.deps.Progress(ctx, 1, 35, "连接 Cisco VPN", "旧会话检查结束，正在启动 Cisco 连接并等待服务器回应")
	if err := vpn.ConnectContext(ctx, f.deps.VPNCLIPath, site.Server, username, password); err != nil {
		if ctx.Err() != nil {
			if cleanupErr := vpn.DisconnectContext(context.Background(), f.deps.VPNCLIPath); cleanupErr != nil {
				log.Printf("Cancelled Cisco connection cleanup failed: %v", cleanupErr)
			}
		}
		return "", err
	}
	f.deps.SetBackend(config.TrafficBackendCiscoStatic)
	f.deps.Progress(ctx, 2, 65, "准备分流网络", "VPN 已连接，正在准备分流规则和路由计划")
	return config.TrafficBackendCiscoStatic, nil
}

// disconnect 断开当前会话并清理它写进去的路由。
func (f *connectFlow) disconnect(ctx context.Context, reason string) error {
	log.Printf("Disconnect requested: %s", reason)
	f.deps.CancelRouteOps()
	if f.deps.Tray != nil {
		f.deps.Tray.SetStatusBusy("正在断开 VPN...")
		f.deps.Tray.SetConnectionState("disconnecting", "disconnect", "", "")
	}
	var stopErr error
	if f.usingTun() {
		if stopErr = f.deps.Tun.Stop(); stopErr != nil {
			log.Printf("OpenConnect TUN disconnect failed: %v", stopErr)
		}
	}
	removed, removeErrors := f.deps.Routes.RemoveAllRoutesContext(ctx, f.deps.CleanupProgress)
	log.Printf("Routes cleaned before disconnect: %d removed, %d errors", removed, removeErrors)
	var err error
	if f.deps.VPNCLIPath != "" && f.deps.Backend() == config.TrafficBackendCiscoStatic {
		err = vpn.DisconnectContext(ctx, f.deps.VPNCLIPath)
		if err != nil {
			log.Printf("VPN disconnect failed: %v", err)
		}
	}
	if stopErr == nil && err == nil {
		f.deps.SetBackend("")
		f.deps.Monitor.SetState(monitor.StateIdle)
		if f.deps.Tray != nil {
			f.deps.Tray.ClearCurrentSite()
			f.deps.Tray.SetStatusIdle()
		}
	}
	f.deps.ResetRouteOps()
	if removeErrors > 0 {
		stopErr = errors.Join(stopErr, fmt.Errorf("%d 条分流路由未清理", removeErrors))
	}
	err = errors.Join(err, stopErr)
	if err != nil && f.deps.Tray != nil {
		f.deps.Tray.SetStatusError("断开清理未完成，请查看日志后重试")
		f.deps.Tray.SetConnectionState("error", "disconnect", "cleanup_failed", "重试断开或退出程序，确认旧连接清理完成后再重连。")
	}
	return err
}

func (f *connectFlow) disconnectBackground(reason string) error {
	return f.disconnect(context.Background(), reason)
}

// connectFinalSite 是恢复/切换线路实际走的连接入口：建连接、更新会话凭据、把状态
// 推到“已连接”，之后由路由应用把分流规则落下去。
func (f *connectFlow) connectFinalSite(ctx context.Context, site ui.Site, username, password, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	log.Printf("Connecting final site for %s: %s (%s)", reason, site.Name, site.Server)
	if f.deps.Tray != nil {
		f.deps.Tray.SetStatusBusy("正在连接 " + site.Name + "...")
	}
	f.deps.CacheServerIPs(site)
	f.deps.ResetRouteOpsCtx(ctx)
	backend, err := f.connect(ctx, site, username, password)
	if err != nil {
		f.deps.CancelRouteOps()
		if f.deps.Tray != nil {
			f.deps.ReportFailure(ctx, err)
		}
		return err
	}
	log.Printf("Connected final site with backend: %s", backend)
	if f.deps.Tray != nil {
		f.deps.Tray.SetCurrentSite(site.Name)
		f.deps.Tray.SetStatusBusy("正在恢复分流...")
	}
	f.deps.ConnectionState.Set(site, username, password)
	if err := ctx.Err(); err != nil {
		return err
	}
	// The connection operation is cancellable; a completed session owns a
	// fresh route context rather than the recovery attempt's lifetime.
	f.deps.ResetRouteOps()
	if f.deps.SuppressVPNDetection != nil {
		f.deps.SuppressVPNDetection.Store(false)
	}
	f.deps.Monitor.SetState(monitor.StateConnected)
	return nil
}

func (f *connectFlow) connectFinalSiteBackground(site ui.Site, username, password, reason string) error {
	if f.deps.Recovery != nil && f.deps.Recovery.isStopped() {
		return context.Canceled
	}
	return f.connectFinalSite(context.Background(), site, username, password, reason)
}

// recover 处理“后端意外断开”：清理旧会话，按 2/4/8/16/30 秒退避重连，
// 总预算 5 分钟；网络没就绪时先等网络。认证失败立即停止，不反复试错密码。
func (f *connectFlow) recover() {
	if f.deps.AutoRecoveryRunning == nil || !f.deps.AutoRecoveryRunning.CompareAndSwap(false, true) {
		return
	}
	recoveryCtx, cancelRecovery := f.deps.Recovery.begin()
	go func() {
		recovered := false
		// Cisco's successful vpncli -s process must outlive the operation.
		// Keep its context until the next explicit stop or recovery generation.
		defer func() {
			if !recovered {
				cancelRecovery()
			}
		}()
		defer func() {
			f.deps.AutoRecoveryRunning.Store(false)
			if f.deps.Publish != nil {
				f.deps.Publish()
			}
		}()
		runDisconnectRecovery(f.deps.ModeSwitchMu, f.deps.ManualConnectionBusy, f.deps.Monitor.State,
			func() {
				if f.deps.Publish != nil {
					f.deps.Publish()
				}
			}, func() {
				if recoveryCtx.Err() != nil {
					return
				}
				if f.deps.SuppressVPNDetection != nil {
					f.deps.SuppressVPNDetection.Store(true)
					defer f.deps.SuppressVPNDetection.Store(false)
				}
				log.Println("VPN disconnected detected, cleaning routes before recovery...")
				f.deps.CancelRouteOps()
				if f.deps.Tray != nil {
					f.deps.Tray.SetStatusBusy("正在清理断开的连接...")
					f.deps.Tray.SetConnectionState("recovering", "recovery", "", "可点击取消并断开")
				}
				if f.usingTun() {
					if err := f.deps.Tun.Stop(); err != nil {
						log.Printf("TUN cleanup failed: %v", err)
					}
				}
				removed, removeErrors := f.deps.Routes.RemoveAllRoutesContext(context.Background(), f.deps.CleanupProgress)
				log.Printf("Routes cleaned before recovery: %d removed, %d errors", removed, removeErrors)
				f.deps.SetBackend("")
				if f.deps.Tray != nil {
					f.deps.Tray.ClearCurrentSite()
					f.deps.Tray.SetStatusIdle()
				}
				f.deps.ResetRouteOps()
				f.deps.Monitor.SetState(monitor.StateIdle)
				active := f.deps.ConnectionState.Snapshot()
				site, username, password := active.Site, active.Username, active.Password
				if site.Server == "" || username == "" || password == "" {
					log.Println("Automatic VPN recovery skipped: active credentials are unavailable")
					if f.deps.Tray != nil {
						f.deps.Tray.SetStatusError("缺少登录信息，请点击登录 / 重新连接")
					}
					return
				}
				log.Printf("Automatic VPN recovery started after backend failure: site=%s", site.Name)
				waiter := networkWaiter{
					route:   monitor.GetUplinkDefaultRouteContext,
					resolve: resolveServerHostnameContext,
					server:  serverHostname(site.Server),
				}
				deadline := time.Now().Add(recoveryBudget)
				for attempt := 1; ; attempt++ {
					delay := recoveryBackoff(attempt)
					remaining := time.Until(deadline)
					if remaining <= 0 {
						break
					}
					if delay > remaining {
						delay = remaining
					}
					seconds := int((delay + time.Second - 1) / time.Second)
					if f.deps.Tray != nil {
						f.deps.Tray.SetStatusBusy(fmt.Sprintf("第 %d 次重连，%d 秒后开始（可点击取消并断开）", attempt, seconds))
						f.deps.Tray.SetConnectionState("recovering", "recovery", "", "可点击取消并断开")
					}
					if err := waitRecoveryRetry(recoveryCtx, delay); err != nil {
						return
					}
					waitTimeout := networkWaitTimeout
					if left := time.Until(deadline); left < waitTimeout {
						waitTimeout = left
					}
					if waitTimeout > 0 {
						if err := waiter.wait(recoveryCtx, waitTimeout); err != nil {
							if recoveryCtx.Err() != nil {
								return
							}
							log.Printf("Network not ready before recovery attempt %d: %v", attempt, err)
							if f.deps.Tray != nil {
								f.deps.Tray.SetStatusBusy("网络尚未就绪，继续等待重试...")
								f.deps.Tray.SetConnectionState("recovering", "recovery", "", "等待本地网络就绪；可取消")
							}
							continue
						}
					}
					if f.deps.Tray != nil {
						f.deps.Tray.SetStatusBusy(fmt.Sprintf("正在自动重连（第 %d 次），可点击取消并断开...", attempt))
						f.deps.Tray.SetConnectionState("recovering", "recovery", "", "可点击取消并断开")
					}
					if err := f.connectFinalSite(recoveryCtx, site, username, password, fmt.Sprintf("automatic recovery attempt %d", attempt)); err == nil {
						recovered = true
						log.Printf("Automatic VPN recovery succeeded on attempt %d", attempt)
						return
					} else {
						if recoveryCtx.Err() != nil {
							return
						}
						log.Printf("Automatic VPN recovery attempt %d failed: %v", attempt, err)
						if errors.Is(err, tun.ErrOpenConnectAuthentication) {
							if f.deps.Tray != nil {
								f.deps.Tray.SetStatusError("登录认证失败（密码可能已修改），请重新登录；已停止自动重试")
							}
							if f.deps.CredentialRejected != nil {
								f.deps.CredentialRejected()
							}
							return
						}
					}
				}
				if f.deps.Tray != nil {
					f.deps.Tray.SetStatusError("自动重连失败，请点击登录 / 重新连接")
				}
			})
	}()
}
