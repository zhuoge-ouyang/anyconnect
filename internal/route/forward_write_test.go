package route

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"testing"
)

func testTask(cidr, gateway string, ifIndex int) routeTask {
	line, _ := netshAddLine(cidr, gateway, ifIndex)
	return routeTask{cidr: cidr, line: line, family: routeFamily(cidr), gateway: gateway, interfaceIndex: ifIndex}
}

// 有 IP Helper 写入实现时不再起 netsh 进程。
func TestCreateRouteTasksPrefersForwardAPI(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	var got []routeTask
	m.forwardCreate = func(tasks []routeTask) error { got = append(got, tasks...); return nil }
	m.scriptRunner = func(context.Context, []string) error {
		t.Fatal("netsh runner must not be used when the API succeeds")
		return nil
	}
	tasks := []routeTask{testTask("198.51.100.0/24", "192.0.2.1", 12)}
	if err := m.createRouteTasks(context.Background(), tasks); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].cidr != "198.51.100.0/24" {
		t.Fatalf("API received %v, want the single task", got)
	}
}

// API 整体不可用（例如系统缺少该 API）时整批回退 netsh，行内容保持不变。
func TestCreateRouteTasksFallsBackToNetshWhenAPIMissing(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	m.forwardCreate = func([]routeTask) error {
		return fmt.Errorf("CreateIpForwardEntry2: %w", syscall.ERROR_MOD_NOT_FOUND)
	}
	var lines []string
	m.scriptRunner = func(_ context.Context, scriptLines []string) error {
		lines = append(lines, scriptLines...)
		return nil
	}
	task := testTask("198.51.100.0/24", "192.0.2.1", 12)
	if err := m.createRouteTasks(context.Background(), []routeTask{task}); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0] != task.line {
		t.Fatalf("netsh fallback lines = %v, want %q", lines, task.line)
	}
}

// 单条写失败（不是“API 不可用”）要冒到调用方，让它回读核对并逐条重试；
// 这种错误再走一次 netsh 只会把同一个错误重复一遍。
func TestCreateRouteTasksPropagatesSingleFailure(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	failure := errors.New("gateway unreachable")
	m.forwardCreate = func([]routeTask) error { return failure }
	m.scriptRunner = func(context.Context, []string) error {
		t.Fatal("netsh must not be used for a non-availability error")
		return nil
	}
	if err := m.createRouteTasks(context.Background(), []routeTask{testTask("198.51.100.0/24", "192.0.2.1", 12)}); !errors.Is(err, failure) {
		t.Fatalf("err = %v, want the API failure", err)
	}
}

// 只注入 scriptRunner 的既有测试环境不能真写系统路由。
func TestCreateRouteTasksUsesNetshStubWhenOnlyScriptRunnerInjected(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	calls := 0
	m.scriptRunner = func(context.Context, []string) error { calls++; return nil }
	if err := m.createRouteTasks(context.Background(), []routeTask{testTask("198.51.100.0/24", "192.0.2.1", 12)}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("scriptRunner calls = %d, want 1", calls)
	}
}

// 删除路径同样优先走 API，并同样在不可用时回退 netsh。
func TestDeleteRouteTasksPrefersForwardAPI(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	apiCalls, netshCalls := 0, 0
	m.forwardDelete = func([]routeTask) error { apiCalls++; return nil }
	m.scriptRunner = func(context.Context, []string) error { netshCalls++; return nil }
	if err := m.deleteRouteTasks(context.Background(), []routeTask{testTask("198.51.100.0/24", "192.0.2.1", 12)}); err != nil {
		t.Fatal(err)
	}
	if apiCalls != 1 || netshCalls != 0 {
		t.Fatalf("api=%d netsh=%d, want 1/0", apiCalls, netshCalls)
	}

	m.forwardDelete = func([]routeTask) error { return syscall.ERROR_MOD_NOT_FOUND }
	if err := m.deleteRouteTasks(context.Background(), []routeTask{testTask("198.51.100.0/24", "192.0.2.1", 12)}); err != nil {
		t.Fatal(err)
	}
	if netshCalls != 1 {
		t.Fatalf("netsh calls after fallback = %d, want 1", netshCalls)
	}
}

// IPv6 任务整批退回 netsh：IPv6 的 MIB_IPFORWARD_ROW2 要求和 IPv4 不同，
// 没有实测前不改它的写入方式。
func TestRouteTasksWithIPv6FallBackToNetsh(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "fe80::1", 12, t.TempDir())
	m.forwardCreate = func(tasks []routeTask) error { return createRouteEntries(tasks) }
	var lines []string
	m.scriptRunner = func(_ context.Context, scriptLines []string) error {
		lines = append(lines, scriptLines...)
		return nil
	}
	ipv6 := routeTask{cidr: "2001:db8::/32", line: "interface ipv6 add route prefix=2001:db8::/32 interface=12 nexthop=fe80::1 metric=5 store=active", family: 6, gateway: "fe80::1", interfaceIndex: 12}
	if err := m.createRouteTasks(context.Background(), []routeTask{ipv6}); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0] != ipv6.line {
		t.Fatalf("IPv6 batch must fall back to netsh, got %v", lines)
	}
	if !routeEntryAPIUnavailable(errForwardAPIIPv6) {
		t.Fatal("errForwardAPIIPv6 must be classified as API unavailable")
	}
}

// “加路由时已存在”“删路由时不存在”都算成功——调用方想要的只是那个目标状态。
func TestRouteEntryResultTreatsSatisfiedStateAsSuccess(t *testing.T) {
	cases := []struct {
		ret  uintptr
		want bool
	}{
		{0, true},
		{errorObjectAlreadyExists, true},
		{errorNotFound, true},
		{5, false},
		{87, false},
	}
	for _, tc := range cases {
		err := routeEntryResult("CreateIpForwardEntry2", "198.51.100.0/24", tc.ret)
		if (err == nil) != tc.want {
			t.Fatalf("routeEntryResult(%d) = %v, want success=%v", tc.ret, err, tc.want)
		}
	}
}

func TestRouteEntryAPIUnavailableClassification(t *testing.T) {
	for _, err := range []error{
		syscall.ERROR_MOD_NOT_FOUND,
		syscall.ERROR_PROC_NOT_FOUND,
		fmt.Errorf("wrap: %w", syscall.ERROR_ACCESS_DENIED),
	} {
		if !routeEntryAPIUnavailable(err) {
			t.Fatalf("%v must be treated as API unavailable", err)
		}
	}
	for _, err := range []error{
		nil,
		errors.New("gateway unreachable"),
		fmt.Errorf("wrap: %w", syscall.Errno(1234)),
	} {
		if routeEntryAPIUnavailable(err) {
			t.Fatalf("%v must not be treated as API unavailable", err)
		}
	}
}

// 实机验证：用 TEST-NET-2 前缀（198.51.100.0/24，真实网络里不会用到）在本机
// 真正创建、回读、删除一条路由，确认 IP Helper 写入和读表核对是一致的。
//
//	$env:ANYCONNECT_LIVE_ROUTE_WRITE=1
//	$env:ANYCONNECT_LIVE_ROUTE_GATEWAY=<默认网关>
//	$env:ANYCONNECT_LIVE_ROUTE_IFINDEX=<默认网关所在网卡索引>
//	go test ./internal/route -run TestLiveForwardEntryRoundTrip -count=1 -v
func TestLiveForwardEntryRoundTrip(t *testing.T) {
	if os.Getenv("ANYCONNECT_LIVE_ROUTE_WRITE") == "" {
		t.Skip("set ANYCONNECT_LIVE_ROUTE_WRITE=1 (plus _GATEWAY and _IFINDEX) to write a real test route")
	}
	gateway := os.Getenv("ANYCONNECT_LIVE_ROUTE_GATEWAY")
	ifIndex, err := strconv.Atoi(os.Getenv("ANYCONNECT_LIVE_ROUTE_IFINDEX"))
	if err != nil || ifIndex <= 0 || gateway == "" {
		t.Fatalf("ANYCONNECT_LIVE_ROUTE_GATEWAY / _IFINDEX 无效: gateway=%q ifindex=%q", gateway, os.Getenv("ANYCONNECT_LIVE_ROUTE_IFINDEX"))
	}
	const cidr = "198.51.100.0/24" // TEST-NET-2

	existed := func() bool {
		present, err := routeEntryExists(cidr, gateway, ifIndex)
		if err != nil {
			t.Fatalf("读取路由表失败: %v", err)
		}
		return present
	}
	cleanup := func() { _ = deleteRouteEntry(cidr, gateway, ifIndex) }
	cleanup()
	t.Cleanup(cleanup)
	if existed() {
		t.Fatal("测试前缀一开始就存在，先手工删掉再跑")
	}

	if err := createRouteEntry(cidr, gateway, ifIndex); err != nil {
		t.Fatalf("CreateIpForwardEntry2 失败: %v", err)
	}
	if !existed() {
		t.Fatal("路由写入成功，但读表核对看不到这条路由")
	}
	// 幂等：重复创建不能报错（ERROR_OBJECT_ALREADY_EXISTS 视为成功）。
	if err := createRouteEntry(cidr, gateway, ifIndex); err != nil {
		t.Fatalf("重复创建应当视为成功: %v", err)
	}
	// 批量接口和单条接口结果一致。
	if err := deleteRouteEntries([]routeTask{{cidr: cidr, gateway: gateway, interfaceIndex: ifIndex}}); err != nil {
		t.Fatalf("DeleteIpForwardEntry2 失败: %v", err)
	}
	if existed() {
		t.Fatal("删除成功，但路由还在表里")
	}
	if err := deleteRouteEntry(cidr, gateway, ifIndex); err != nil {
		t.Fatalf("重复删除应当视为成功: %v", err)
	}
}
