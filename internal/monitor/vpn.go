package monitor

import (
	"context"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"time"
)

type VPNState int

const (
	StateIdle      VPNState = iota // VPN not connected
	StateConnected                 // VPN connected, routes pending
	StateActive                    // Routes applied
	StateCleaning                  // Cleaning routes
	StateDegraded                  // Process alive but the tunnel is not passing traffic
)

func (s VPNState) String() string {
	switch s {
	case StateIdle:
		return "Idle"
	case StateConnected:
		return "Connected"
	case StateActive:
		return "Active"
	case StateCleaning:
		return "Cleaning"
	case StateDegraded:
		return "Degraded"
	default:
		return "Unknown"
	}
}

type VPNPresence int

const (
	PresenceUnknown VPNPresence = iota
	PresenceConnected
	PresenceDisconnected
)

func (p VPNPresence) String() string {
	switch p {
	case PresenceConnected:
		return "Connected"
	case PresenceDisconnected:
		return "Disconnected"
	default:
		return "Unknown"
	}
}

type StateChange struct {
	OldState VPNState
	NewState VPNState
}

type Detector func() VPNPresence

type DefaultRoute struct {
	Gateway        string
	InterfaceIP    string
	InterfaceIndex int
}

func isCiscoAdapter(name string) bool {
	return isCiscoText(name)
}

func isCiscoText(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "cisco") || strings.Contains(lower, "anyconnect")
}

// HasActiveCiscoAdapter 判断是否存在已连接的 Cisco/AnyConnect 虚拟网卡。
// 按网卡描述识别，直接读系统 API，不再启动 PowerShell（见 listCiscoAdapters）。
func HasActiveCiscoAdapter() bool {
	adapters, err := listCiscoAdapters()
	if err != nil {
		log.Printf("List network adapters failed: %v", err)
		return false
	}
	return adapters.anyUp()
}

// HasCiscoDefaultRoute 判断路由表里有没有指向 Cisco 虚拟网卡的默认路由。
func HasCiscoDefaultRoute() bool {
	adapters, err := listCiscoAdapters()
	if err != nil {
		log.Printf("List network adapters failed: %v", err)
		return false
	}
	if len(adapters) == 0 {
		return false
	}
	rows, err := ipForwardRows(addressFamilyIPv4)
	if err != nil {
		log.Printf("Read IPv4 route table failed: %v", err)
		return false
	}
	for _, row := range rows {
		if row.PrefixLength != 0 || row.InterfaceIndex <= 0 {
			continue
		}
		if _, cisco := adapters[row.InterfaceIndex]; cisco {
			return true
		}
	}
	return false
}

// CiscoSessionEvidence 判断 Cisco 客户端是否可能有活动会话：Cisco 虚拟网卡已连接，
// 或者路由表里有指向它的默认路由。全部走系统 API，没有子进程，可以放在启动的
// 关键路径上用来决定要不要清理 Cisco 会话。
func CiscoSessionEvidence() bool {
	return HasActiveCiscoAdapter() || HasCiscoDefaultRoute()
}

// GetVPNDefaultRoute 找到 Cisco/AnyConnect 虚拟网卡的 IPv4 默认路由，
// 返回它的网关（NextHop）和接口索引。国内直连模式下用它把国外白名单
// 的流量推到 VPN。之前用 PowerShell 查询并解析输出，现在直接读路由表。
func GetVPNDefaultRoute() (DefaultRoute, error) {
	adapters, err := listCiscoAdapters()
	if err != nil {
		return DefaultRoute{}, fmt.Errorf("list Cisco adapters failed: %w", err)
	}
	rows, err := ipForwardRows(addressFamilyIPv4)
	if err != nil {
		return DefaultRoute{}, fmt.Errorf("query VPN default route failed: %w", err)
	}
	var best ipForwardRow
	found := false
	for _, row := range rows {
		if row.PrefixLength != 0 || row.InterfaceIndex <= 0 || row.Loopback {
			continue
		}
		if _, cisco := adapters[row.InterfaceIndex]; !cisco {
			continue
		}
		if !found || row.Metric < best.Metric {
			best = row
			found = true
		}
	}
	if !found {
		return DefaultRoute{}, fmt.Errorf("no Cisco/AnyConnect VPN default route found")
	}
	if best.NextHop == nil || best.NextHop.IsUnspecified() {
		return DefaultRoute{}, errVPNRouteIncomplete
	}
	return DefaultRoute{
		Gateway:        best.NextHop.String(),
		InterfaceIP:    interfaceIPv4(best.InterfaceIndex),
		InterfaceIndex: best.InterfaceIndex,
	}, nil
}

type Monitor struct {
	mu                  sync.Mutex
	state               VPNState
	notifyMu            sync.Mutex
	onChange            chan StateChange
	stop                chan struct{}
	stopOnce            sync.Once
	interval            time.Duration
	detect              Detector
	disconnectedChecks  int
	disconnectThreshold int
}

func New() *Monitor {
	return NewWithDetector(nil)
}

func NewWithDetector(detect func() bool) *Monitor {
	var detector Detector
	if detect == nil {
		detector = defaultDetectVPN
	} else {
		detector = func() VPNPresence {
			if detect() {
				return PresenceConnected
			}
			return PresenceDisconnected
		}
	}
	return NewWithStatusDetector(detector)
}

func NewWithStatusDetector(detect Detector) *Monitor {
	if detect == nil {
		detect = defaultDetectVPN
	}
	return &Monitor{
		state: StateIdle,
		// 通知只用来唤醒消费者，消费者收到后自己读 State()，所以只保留
		// 最新的一条即可。容量为 1 可以让 SetState 永远不阻塞。
		onChange:            make(chan StateChange, 1),
		stop:                make(chan struct{}),
		interval:            5 * time.Second,
		detect:              detect,
		disconnectThreshold: 1,
	}
}

func (m *Monitor) StateChanges() <-chan StateChange {
	return m.onChange
}

func (m *Monitor) State() VPNState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *Monitor) SetState(s VPNState) {
	m.mu.Lock()
	old := m.state
	m.state = s
	m.mu.Unlock()
	if old != s {
		m.publish(StateChange{OldState: old, NewState: s})
	}
}

// publish 把状态变化送进通知通道，并且永远不阻塞。
// 消费者自己也可能调用 SetState（例如收到断线通知后立刻改状态），
// 如果这里阻塞写入，通道满时就会自锁。
func (m *Monitor) publish(change StateChange) {
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()
	select {
	case m.onChange <- change:
		return
	default:
	}
	// 通道里已经有一条没被读走的通知：丢掉旧的，换成最新的状态。
	// 消费者关心的是“当前该做什么”，旧的中间状态没有价值。
	select {
	case <-m.onChange:
	default:
	}
	select {
	case m.onChange <- change:
	default:
	}
}

func (m *Monitor) Start() {
	go m.pollLoop()
}

func (m *Monitor) Stop() {
	m.stopOnce.Do(func() {
		close(m.stop)
	})
}

func (m *Monitor) pollLoop() {
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			m.handleDetection(m.detect())
		}
	}
}

func (m *Monitor) handleDetection(presence VPNPresence) {
	switch m.State() {
	case StateIdle:
		if presence == PresenceConnected {
			m.resetDisconnectedChecks()
			m.SetState(StateConnected)
		}
	case StateActive:
		switch presence {
		case PresenceConnected:
			m.resetDisconnectedChecks()
		case PresenceDisconnected:
			if m.markDisconnectedCheck() {
				m.SetState(StateCleaning)
			}
		case PresenceUnknown:
			m.resetDisconnectedChecks()
			log.Println("VPN monitor status is unknown; preserving active routes")
		}
	}
}

func (m *Monitor) resetDisconnectedChecks() {
	m.mu.Lock()
	m.disconnectedChecks = 0
	m.mu.Unlock()
}

func (m *Monitor) markDisconnectedCheck() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disconnectedChecks++
	log.Printf("VPN monitor did not see an active VPN (%d/%d)", m.disconnectedChecks, m.disconnectThreshold)
	return m.disconnectedChecks >= m.disconnectThreshold
}

func defaultDetectVPN() VPNPresence {
	if HasActiveCiscoAdapter() || HasCiscoDefaultRoute() {
		return PresenceConnected
	}
	return PresenceDisconnected
}

func GetDefaultIPv6Route() (DefaultRoute, error) {
	return GetDefaultIPv6RouteContext(context.Background())
}

// GetDefaultIPv6RouteContext 返回本地 IPv6 默认路由（跳过 Cisco 虚拟网卡和
// 本项目 TUN）。直接读 GetIpForwardTable2，不再启动 PowerShell。
func GetDefaultIPv6RouteContext(ctx context.Context) (DefaultRoute, error) {
	if err := ctx.Err(); err != nil {
		return DefaultRoute{}, err
	}
	row, err := defaultRouteFromTable(addressFamilyIPv6, isVirtualAdapterIndex)
	if err != nil {
		row, err = defaultRouteFromTable(addressFamilyIPv6, nil)
	}
	if ctx.Err() != nil {
		return DefaultRoute{}, ctx.Err()
	}
	if err != nil {
		return DefaultRoute{}, err
	}
	return DefaultRoute{
		Gateway:        row.NextHop.String(),
		InterfaceIP:    interfaceIPv4(row.InterfaceIndex),
		InterfaceIndex: row.InterfaceIndex,
	}, nil
}

func GetDefaultRoute() (DefaultRoute, error) {
	return GetDefaultRouteContext(context.Background())
}

// GetDefaultRouteContext 返回本地的默认路由，优先选物理网卡，跳过本项目 TUN、
// Cisco 虚拟网卡以及 Hyper-V/WSL 之类的虚拟网卡。数据来自 GetIpForwardTable2。
func GetDefaultRouteContext(ctx context.Context) (DefaultRoute, error) {
	return defaultRouteContext(ctx, true)
}

// GetUplinkDefaultRouteContext 返回物理上行链路的默认路由：判断本地网络有没有
// 换线时用它。它不做“退回虚拟网卡”的兜底，因为把 TUN 当成上行链路会导致误重连。
func GetUplinkDefaultRouteContext(ctx context.Context) (DefaultRoute, error) {
	return defaultRouteContext(ctx, false)
}

func defaultRouteContext(ctx context.Context, allowVirtualFallback bool) (DefaultRoute, error) {
	if err := ctx.Err(); err != nil {
		return DefaultRoute{}, err
	}
	row, err := defaultRouteFromTable(addressFamilyIPv4, isVirtualAdapterIndex)
	if err != nil && allowVirtualFallback {
		// 虚拟化环境里唯一的出口可能就是一块虚拟网卡；这时宁可退回到
		// “不跳过虚拟网卡”，也不能直接判定没有网关。
		row, err = defaultRouteFromTable(addressFamilyIPv4, nil)
	}
	if ctx.Err() != nil {
		return DefaultRoute{}, ctx.Err()
	}
	if err != nil {
		return DefaultRoute{}, err
	}
	return DefaultRoute{
		Gateway:        row.NextHop.String(),
		InterfaceIP:    interfaceIPv4(row.InterfaceIndex),
		InterfaceIndex: row.InterfaceIndex,
	}, nil
}

// isTunInterfaceIndex 判断网卡是不是本项目创建的 TUN / Wintun 虚拟网卡。
func isTunInterfaceIndex(index int) bool {
	if index <= 0 {
		return false
	}
	iface, err := net.InterfaceByIndex(index)
	if err != nil || iface == nil {
		return false
	}
	name := strings.ToLower(iface.Name)
	return strings.Contains(name, "anyconnectsplittun") || strings.Contains(name, "wintun")
}
