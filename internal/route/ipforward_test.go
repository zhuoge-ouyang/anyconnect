package route

import (
	"context"
	"errors"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/user/anyconnect-split/internal/monitor"
)

func TestRouteForwardRowMatchesWindowsLayout(t *testing.T) {
	cases := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"size", unsafe.Sizeof(routeForwardRow{}), 104},
		{"InterfaceIndex", unsafe.Offsetof(routeForwardRow{}.InterfaceIndex), 8},
		{"DestinationPrefix", unsafe.Offsetof(routeForwardRow{}.DestinationPrefix), 12},
		{"NextHop", unsafe.Offsetof(routeForwardRow{}.NextHop), 44},
		{"Metric", unsafe.Offsetof(routeForwardRow{}.Metric), 84},
		{"Protocol", unsafe.Offsetof(routeForwardRow{}.Protocol), 88},
		// 与 x/sys 的官方定义逐字段对齐（以前 Metric/Protocol 写反，大小碰巧一样）。
		{"Metric vs x/sys", unsafe.Offsetof(routeForwardRow{}.Metric), unsafe.Offsetof(windows.MibIpForwardRow2{}.Metric)},
		{"Protocol vs x/sys", unsafe.Offsetof(routeForwardRow{}.Protocol), unsafe.Offsetof(windows.MibIpForwardRow2{}.Protocol)},
		{"Loopback vs x/sys", unsafe.Offsetof(routeForwardRow{}.Loopback), unsafe.Offsetof(windows.MibIpForwardRow2{}.Loopback)},
		{"Age vs x/sys", unsafe.Offsetof(routeForwardRow{}.Age), unsafe.Offsetof(windows.MibIpForwardRow2{}.Age)},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("MIB_IPFORWARD_ROW2 %s = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestForwardRowForFillsRouteKey(t *testing.T) {
	row, err := forwardRowFor("61.80.0.0/13", "192.168.3.1", 21)
	if err != nil {
		t.Fatal(err)
	}
	if row.InterfaceIndex != 21 || row.DestinationPrefix.PrefixLen != 13 {
		t.Fatalf("row = if %d prefix %d, want if 21 prefix 13", row.InterfaceIndex, row.DestinationPrefix.PrefixLen)
	}
	if family := *(*uint16)(unsafe.Pointer(&row.DestinationPrefix.Prefix[0])); family != 2 {
		t.Fatalf("destination family = %d, want AF_INET", family)
	}
	if got := row.NextHop[4:8]; got[0] != 192 || got[1] != 168 || got[2] != 3 || got[3] != 1 {
		t.Fatalf("next hop bytes = %v, want 192.168.3.1", got)
	}
	if row.Protocol != ipForwardProtocolNetMgmt || row.ValidLifetime != ipForwardInfiniteLifetime {
		t.Fatalf("row protocol/lifetime = %d/%d, want NETMGMT/infinite", row.Protocol, row.ValidLifetime)
	}

	if _, err := forwardRowFor("61.80.0.0/13", "not-an-ip", 21); err == nil {
		t.Fatal("forwardRowFor accepted an invalid next hop")
	}
	if _, err := forwardRowFor("61.80.0.0/13", "192.168.3.1", 0); err == nil {
		t.Fatal("forwardRowFor accepted a route without an interface index")
	}
}

func TestAddRoutesDetectsPartialBatchSuccess(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	present := map[string]bool{}
	batchCalls := 0
	singleCalls := 0
	m.scriptRunner = func(ctx context.Context, lines []string) error {
		if len(lines) > 1 {
			batchCalls++
			// 模拟 netsh -f：整批退出码为 0，其实一条都没写进去。
			return nil
		}
		singleCalls++
		return errors.New("Element not found.")
	}
	m.routeExists = func(cidr, gateway string, interfaceIndex int) (bool, error) {
		return present[cidr], nil
	}

	cidrs := []string{"198.18.0.0/32", "198.18.0.2/32", "198.18.0.4/32"}
	added, failed := m.AddRoutesContext(context.Background(), cidrs, nil)
	if added != 0 || failed != len(cidrs) {
		t.Fatalf("added=%d failed=%d, want 0/%d when the batch silently wrote nothing", added, failed, len(cidrs))
	}
	if batchCalls != 1 || singleCalls != len(cidrs) {
		t.Fatalf("batch calls=%d single calls=%d, want 1 and %d", batchCalls, singleCalls, len(cidrs))
	}
	if saved, ok := m.loadAppliedRoutes(); ok && len(saved) != 0 {
		t.Fatalf("failed routes were recorded as applied: %v", saved)
	}
}

func TestAddRoutesCountsOnlyRoutesThatExistAfterBatch(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	cidrs := []string{"198.18.0.0/32", "198.18.0.2/32"}
	present := map[string]bool{cidrs[0]: true}
	m.scriptRunner = func(ctx context.Context, lines []string) error { return nil }
	m.routeExists = func(cidr, gateway string, interfaceIndex int) (bool, error) {
		return present[cidr], nil
	}

	added, failed := m.AddRoutesContext(context.Background(), cidrs, nil)
	if added != 1 || failed != 1 {
		t.Fatalf("added=%d failed=%d, want 1/1 for one present and one missing route", added, failed)
	}
	if saved, ok := m.loadAppliedRoutes(); !ok || len(saved) != 1 || saved[0] != cidrs[0] {
		t.Fatalf("saved routes = %v, want only %s", saved, cidrs[0])
	}
}

func TestAddRoutesRejectsSuccessWithoutRoute(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	m.scriptRunner = func(ctx context.Context, lines []string) error { return nil }
	m.routeExists = func(cidr, gateway string, interfaceIndex int) (bool, error) { return false, nil }

	added, failed := m.AddRoutesContext(context.Background(), []string{"198.18.0.0/32"}, nil)
	if added != 0 || failed != 1 {
		t.Fatalf("added=%d failed=%d, want 0/1 when the command reported success but the route is absent", added, failed)
	}
}

func TestRemoveAllRoutesKeepsLingeringRoutes(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	cidrs := []string{"198.18.0.0/32", "198.18.0.2/32"}
	m.appliedRoutes = append([]string(nil), cidrs...)
	m.appliedRouteFamilies = map[string]int{cidrs[0]: 4, cidrs[1]: 4}

	gone := map[string]bool{cidrs[0]: true}
	m.scriptRunner = func(ctx context.Context, lines []string) error { return nil }
	m.routeExists = func(cidr, gateway string, interfaceIndex int) (bool, error) {
		return !gone[cidr], nil
	}

	removed, failed := m.RemoveAllRoutesContext(context.Background(), nil)
	if removed != 1 || failed != 1 {
		t.Fatalf("removed=%d failed=%d, want 1/1 when one route is still present", removed, failed)
	}
	if saved, ok := m.loadAppliedRoutes(); !ok || len(saved) != 1 || saved[0] != cidrs[1] {
		t.Fatalf("remaining routes = %v, want %s kept for cleanup", saved, cidrs[1])
	}
}

// TestLiveRouteEntryExists 在真实路由表上验证 GetIpForwardEntry2 的调用参数：
// 用本机当前的 IPv4 默认路由做一次查询，应当能查到。
func TestLiveRouteEntryExists(t *testing.T) {
	if os.Getenv("ANYCONNECT_LIVE_ROUTE_CHECK") != "1" {
		t.Skip("set ANYCONNECT_LIVE_ROUTE_CHECK=1 to query the real route table")
	}
	route, err := monitor.GetUplinkDefaultRouteContext(context.Background())
	if err != nil {
		t.Skipf("no default route on this host: %v", err)
	}
	exists, err := routeEntryExists("0.0.0.0/0", route.Gateway, route.InterfaceIndex)
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatalf("default route %s via if %d was not found by GetIpForwardEntry2", route.Gateway, route.InterfaceIndex)
	}
	t.Logf("found default route %s via if %d", route.Gateway, route.InterfaceIndex)
}
