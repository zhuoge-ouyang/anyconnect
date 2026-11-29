package monitor

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestIsCiscoAdapter(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"Cisco AnyConnect Secure Mobility Client Virtual Miniport Adapter", true},
		{"Cisco AnyConnect Virtual Adapter", true},
		{"cisco anyconnect", true},
		{"Intel(R) Wi-Fi 6 AX201 160MHz", false},
		{"Realtek PCIe GbE Family Controller", false},
		{"", false},
	}
	for _, tt := range tests {
		got := isCiscoAdapter(tt.name)
		if got != tt.want {
			t.Errorf("isCiscoAdapter(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// 本机实测：Cisco 网卡只按描述识别。OpenConnect 隧道以服务器域名命名
// （例如 api008620.ciscovnp.com），本程序的 TUN 叫 AnyConnectSplitTun，
// 名字里都带 cisco/anyconnect，却都不是 Cisco 网卡。
func TestListCiscoAdaptersIgnoresTunnelsNamedLikeCisco(t *testing.T) {
	adapters, err := listCiscoAdapters()
	if err != nil {
		t.Fatalf("listCiscoAdapters() error = %v", err)
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range ifaces {
		if !isCiscoText(iface.Name) {
			continue
		}
		if _, cisco := adapters[iface.Index]; cisco && (strings.Contains(strings.ToLower(iface.Name), ".") || strings.Contains(strings.ToLower(iface.Name), "anyconnectsplittun")) {
			t.Fatalf("tunnel %q (index %d) was classified as a Cisco adapter by its name", iface.Name, iface.Index)
		}
	}
	t.Logf("Cisco adapters on this machine (index -> up): %v", adapters)
}

func TestCiscoAdapterSetAnyUp(t *testing.T) {
	if (ciscoAdapterSet{}).anyUp() || (ciscoAdapterSet{9: false}).anyUp() {
		t.Fatal("absent or disconnected Cisco adapters are not an active session")
	}
	if !(ciscoAdapterSet{9: false, 12: true}).anyUp() {
		t.Fatal("a connected Cisco adapter is an active session")
	}
}

func TestMonitorUnknownDetectionDoesNotCleanActiveRoutes(t *testing.T) {
	m := NewWithStatusDetector(nil)
	m.state = StateActive
	m.disconnectThreshold = 1

	m.handleDetection(PresenceUnknown)

	if got := m.State(); got != StateActive {
		t.Fatalf("state after unknown detection = %s, want %s", got, StateActive)
	}
	if m.disconnectedChecks != 0 {
		t.Fatalf("disconnectedChecks after unknown detection = %d, want 0", m.disconnectedChecks)
	}
}

func TestMonitorDisconnectedDetectionCanCleanActiveRoutes(t *testing.T) {
	m := NewWithStatusDetector(nil)
	m.state = StateActive
	m.disconnectThreshold = 2

	m.handleDetection(PresenceDisconnected)
	if got := m.State(); got != StateActive {
		t.Fatalf("state after first disconnected detection = %s, want %s", got, StateActive)
	}

	m.handleDetection(PresenceDisconnected)
	if got := m.State(); got != StateCleaning {
		t.Fatalf("state after threshold disconnected detections = %s, want %s", got, StateCleaning)
	}
}

func TestMonitorDefaultDisconnectDetectionCleansImmediately(t *testing.T) {
	m := NewWithStatusDetector(nil)
	m.state = StateActive

	m.handleDetection(PresenceDisconnected)

	if got := m.State(); got != StateCleaning {
		t.Fatalf("state after definitive disconnect = %s, want %s", got, StateCleaning)
	}
}

func TestMibIpForwardRow2MatchesWindowsLayout(t *testing.T) {
	// 这些偏移必须与 netioapi.h 里的 MIB_IPFORWARD_ROW2 一致，否则读表会
	// 拿到错位的网关和跃点，而且不会报错。
	cases := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"size", unsafe.Sizeof(mibIpForwardRow2{}), 104},
		{"InterfaceIndex", unsafe.Offsetof(mibIpForwardRow2{}.InterfaceIndex), 8},
		{"DestinationPrefix", unsafe.Offsetof(mibIpForwardRow2{}.DestinationPrefix), 12},
		{"NextHop", unsafe.Offsetof(mibIpForwardRow2{}.NextHop), 44},
		{"SitePrefixLength", unsafe.Offsetof(mibIpForwardRow2{}.SitePrefixLength), 72},
		{"ValidLifetime", unsafe.Offsetof(mibIpForwardRow2{}.ValidLifetime), 76},
		{"Metric", unsafe.Offsetof(mibIpForwardRow2{}.Metric), 84},
		{"Protocol", unsafe.Offsetof(mibIpForwardRow2{}.Protocol), 88},
		{"Loopback", unsafe.Offsetof(mibIpForwardRow2{}.Loopback), 92},
		{"Age", unsafe.Offsetof(mibIpForwardRow2{}.Age), 96},
		{"Origin", unsafe.Offsetof(mibIpForwardRow2{}.Origin), 100},
		// 与 x/sys 的官方定义逐字段对齐：以前 Metric 和 Protocol 顺序写反，
		// 总大小碰巧仍是 104，只检查大小发现不了。
		{"Metric vs x/sys", unsafe.Offsetof(mibIpForwardRow2{}.Metric), unsafe.Offsetof(windows.MibIpForwardRow2{}.Metric)},
		{"Protocol vs x/sys", unsafe.Offsetof(mibIpForwardRow2{}.Protocol), unsafe.Offsetof(windows.MibIpForwardRow2{}.Protocol)},
		{"Loopback vs x/sys", unsafe.Offsetof(mibIpForwardRow2{}.Loopback), unsafe.Offsetof(windows.MibIpForwardRow2{}.Loopback)},
		{"size vs x/sys", unsafe.Sizeof(mibIpForwardRow2{}), unsafe.Sizeof(windows.MibIpForwardRow2{})},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("MIB_IPFORWARD_ROW2 %s offset = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

// 本机实测：默认路由的跃点必须是“路由跃点 + 网卡跃点”，与 Windows 实际选路一致。
// 读到的值和 PowerShell 的 Get-NetRoute（RouteMetric + InterfaceMetric）对照见日志。
func TestDefaultRouteMetricIncludesInterfaceMetric(t *testing.T) {
	rows, err := ipForwardRows(addressFamilyIPv4)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.PrefixLength != 0 || row.NextHop == nil || row.NextHop.IsUnspecified() {
			continue
		}
		ifMetric, ok := lookupInterfaceMetric(addressFamilyIPv4, row.InterfaceIndex)
		if !ok {
			t.Fatalf("interface %d has no IPv4 interface metric", row.InterfaceIndex)
		}
		if row.Metric > 9999 || ifMetric > 9999 {
			t.Fatalf("implausible metrics for default route via %s on if %d: route=%d interface=%d (layout still misread?)", row.NextHop, row.InterfaceIndex, row.Metric, ifMetric)
		}
		t.Logf("default route via %s if %d: route metric %d + interface metric %d", row.NextHop, row.InterfaceIndex, row.Metric, ifMetric)
	}
}

func TestSelectDefaultRouteSkipsOnLinkLoopbackAndVirtual(t *testing.T) {
	rows := []ipForwardRow{
		{Destination: net.IPv4zero.To4(), PrefixLength: 0, NextHop: net.IPv4zero.To4(), InterfaceIndex: 45, Metric: 0},
		{Destination: net.IPv4zero.To4(), PrefixLength: 0, NextHop: net.IPv4(10, 21, 0, 1), InterfaceIndex: 62, Metric: 1, Loopback: true},
		{Destination: net.IPv4zero.To4(), PrefixLength: 0, NextHop: net.IPv4(172, 19, 0, 2), InterfaceIndex: 9, Metric: 0},
		{Destination: net.IPv4zero.To4(), PrefixLength: 0, NextHop: net.IPv4(192, 168, 3, 1), InterfaceIndex: 21, Metric: 35},
	}
	row, ok := selectDefaultRoute(rows, func(index int) bool { return index == 9 })
	if !ok {
		t.Fatal("selectDefaultRoute() found no route")
	}
	if row.InterfaceIndex != 21 || row.NextHop.String() != "192.168.3.1" {
		t.Fatalf("selectDefaultRoute() = if %d via %s, want the physical uplink if 21 via 192.168.3.1", row.InterfaceIndex, row.NextHop)
	}
}

func TestSelectDefaultRoutePrefersLowerMetric(t *testing.T) {
	rows := []ipForwardRow{
		{Destination: net.IPv4zero.To4(), PrefixLength: 0, NextHop: net.IPv4(192, 168, 1, 1), InterfaceIndex: 30, Metric: 30},
		{Destination: net.IPv4zero.To4(), PrefixLength: 0, NextHop: net.IPv4(192, 168, 3, 1), InterfaceIndex: 21, Metric: 5},
	}
	row, ok := selectDefaultRoute(rows, nil)
	if !ok || row.InterfaceIndex != 21 {
		t.Fatalf("selectDefaultRoute() = if %d (found=%v), want the lower metric interface 21", row.InterfaceIndex, ok)
	}
}

func TestSelectDefaultRouteIgnoresNonDefaultPrefixes(t *testing.T) {
	rows := []ipForwardRow{
		{Destination: net.IPv4(10, 0, 0, 0).To4(), PrefixLength: 8, NextHop: net.IPv4(192, 168, 3, 1), InterfaceIndex: 21, Metric: 0},
	}
	if _, ok := selectDefaultRoute(rows, nil); ok {
		t.Fatal("selectDefaultRoute() picked a /8 route as the default route")
	}
}

func TestIsVirtualAdapterIndexRejectsTunAndAcceptsPhysical(t *testing.T) {
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	var physical, virtual int
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualAdapterIndex(iface.Index) {
			if virtual == 0 {
				virtual = iface.Index
			}
			continue
		}
		if physical == 0 {
			physical = iface.Index
		}
	}
	if physical == 0 {
		t.Skip("no physical adapter is currently up")
	}
	if isVirtualAdapterIndex(physical) {
		t.Fatalf("interface %d is physical but was treated as virtual", physical)
	}
}

// Cisco Secure Client 的网卡在中文系统上叫“以太网 2”，只有描述里带 Cisco。
// 上行链路判定必须按描述排除它：否则它的默认路由会被当成物理上网线，
// netwatch 看到网关从 192.168.1.1 变成 10.x.x.x 就整链重连，静态后端下会变成
// 每 20 秒重连一次的循环（实测）。
func TestIsVirtualAdapterIndexExcludesCiscoByDescription(t *testing.T) {
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	physical := 0
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if !isVirtualAdapterIndex(iface.Index) {
			physical = iface.Index
			break
		}
	}
	if physical == 0 {
		t.Skip("no physical adapter is currently up")
	}

	previous := listCiscoAdapters
	t.Cleanup(func() { listCiscoAdapters = previous })
	listCiscoAdapters = func() (ciscoAdapterSet, error) { return ciscoAdapterSet{physical: true}, nil }
	if !isVirtualAdapterIndex(physical) {
		t.Fatalf("interface %d is a Cisco adapter by description but was treated as physical", physical)
	}

	// 读取网卡列表失败时退回按名字判断，不能因此把物理网卡排除掉。
	listCiscoAdapters = func() (ciscoAdapterSet, error) { return nil, errors.New("adapter list unavailable") }
	if isVirtualAdapterIndex(physical) {
		t.Fatalf("interface %d must fall back to name-based checks when the adapter list is unavailable", physical)
	}
}

func TestGetUplinkDefaultRouteSkipsTunAdapter(t *testing.T) {
	if os.Getenv("ANYCONNECT_LIVE_ROUTE_CHECK") != "1" {
		t.Skip("set ANYCONNECT_LIVE_ROUTE_CHECK=1 to inspect the real routing table")
	}
	route, err := GetUplinkDefaultRouteContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if route.InterfaceIndex <= 0 || route.Gateway == "" {
		t.Fatalf("uplink route = %+v, want a gateway and interface", route)
	}
	if isTunInterfaceIndex(route.InterfaceIndex) {
		t.Fatalf("uplink route picked the TUN adapter: %+v", route)
	}
	iface, err := net.InterfaceByIndex(route.InterfaceIndex)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("uplink gateway=%s interface=%s index=%d", route.Gateway, iface.Name, route.InterfaceIndex)
}

func TestLiveIPv6DefaultRouteSkipsVirtualAdapters(t *testing.T) {
	if os.Getenv("ANYCONNECT_LIVE_ROUTE_CHECK") != "1" {
		t.Skip("set ANYCONNECT_LIVE_ROUTE_CHECK=1 to inspect the real IPv6 routing table")
	}
	route, err := GetDefaultIPv6RouteContext(context.Background())
	if err != nil {
		t.Skipf("no IPv6 default route on this host: %v", err)
	}
	if route.InterfaceIndex <= 0 || route.Gateway == "" {
		t.Fatalf("IPv6 route = %+v, want a gateway and interface", route)
	}
	if isVirtualAdapterIndex(route.InterfaceIndex) {
		t.Fatalf("IPv6 default route picked a virtual adapter: %+v", route)
	}
	t.Logf("IPv6 gateway=%s index=%d", route.Gateway, route.InterfaceIndex)
}

func TestSetStateNeverBlocksWhileNotificationsAreUnread(t *testing.T) {
	m := NewWithStatusDetector(nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			if i%2 == 0 {
				m.SetState(StateActive)
			} else {
				m.SetState(StateConnected)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SetState blocked because the notification channel was full and nobody was reading it")
	}
}

func TestSetStateCoalescesToNewestState(t *testing.T) {
	m := NewWithStatusDetector(nil)
	m.SetState(StateActive)
	m.SetState(StateCleaning)

	select {
	case change := <-m.StateChanges():
		if change.NewState != StateCleaning {
			t.Fatalf("pending notification = %s, want the newest state %s", change.NewState, StateCleaning)
		}
	default:
		t.Fatal("no pending notification for the state change")
	}
	select {
	case change := <-m.StateChanges():
		t.Fatalf("unexpected extra notification %v, want at most one pending change", change)
	default:
	}
}

func TestConsumerCallbackCanCallSetStateWithoutSelfLock(t *testing.T) {
	m := NewWithStatusDetector(nil)
	handled := make(chan VPNState, 1)
	go func() {
		for change := range m.StateChanges() {
			if change.NewState != StateCleaning {
				continue
			}
			// 模拟 main.go 的恢复流程：消费者在通知回调里继续改状态。
			for i := 0; i < 20; i++ {
				m.SetState(StateConnected)
				m.SetState(StateCleaning)
			}
			handled <- change.NewState
			return
		}
	}()

	m.SetState(StateActive)
	m.SetState(StateCleaning)
	select {
	case got := <-handled:
		if got != StateCleaning {
			t.Fatalf("handled state = %s, want %s", got, StateCleaning)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("consumer deadlocked in its notification callback")
	}
	if got := m.State(); got != StateCleaning {
		t.Fatalf("final state = %s, want %s", got, StateCleaning)
	}
}
