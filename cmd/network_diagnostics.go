package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/monitor"
)

type networkDiagnosticsDeps struct {
	interfaces     func() ([]net.Interface, error)
	interfaceAddrs func(net.Interface) ([]net.Addr, error)
	defaultRoute   func(context.Context) (monitor.DefaultRoute, error)
	lookupHost     func(context.Context, string) ([]string, error)
	dialContext    func(context.Context, string, string) (net.Conn, error)
	timeout        time.Duration
}

// networkDiagnostics observes the current network only. It never authenticates,
// changes a route, chooses a node, or sends application requests to either host.
func networkDiagnostics(ctx context.Context, backend string, processPresence monitor.VPNPresence, routeCount int) string {
	dialer := &net.Dialer{}
	return networkDiagnosticsWithDeps(ctx, backend, processPresence, routeCount, networkDiagnosticsDeps{
		interfaces: net.Interfaces,
		interfaceAddrs: func(iface net.Interface) ([]net.Addr, error) {
			return iface.Addrs()
		},
		defaultRoute: monitor.GetDefaultRouteContext,
		lookupHost:   net.DefaultResolver.LookupHost,
		dialContext:  dialer.DialContext,
		timeout:      3 * time.Second,
	})
}

func networkDiagnosticsWithDeps(ctx context.Context, backend string, processPresence monitor.VPNPresence, routeCount int, deps networkDiagnosticsDeps) string {
	backendName := backend
	if backendName != config.TrafficBackendOpenTun && backendName != config.TrafficBackendCiscoStatic {
		backendName = "unknown"
	}
	lines := []string{fmt.Sprintf("后端：%s；进程观测：%s；已登记分流路由数：%d", backendName, processPresence, routeCount)}
	var interfaces []net.Interface
	interfaceErr := ctx.Err()
	if interfaceErr == nil {
		interfaces, interfaceErr = deps.interfaces()
	}
	if interfaceErr != nil {
		lines = append(lines, "本机网卡：失败 ["+networkDiagnosticFailure(ctx, interfaceErr)+"]")
	} else {
		active := 0
		for _, iface := range interfaces {
			if iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagLoopback == 0 {
				active++
			}
		}
		if active == 0 {
			lines = append(lines, "本机网卡：失败 [no_active_adapters]；非回环 Up 网卡数：0")
		} else {
			lines = append(lines, fmt.Sprintf("本机网卡：成功；非回环 Up 网卡数：%d", active))
		}
	}
	if backend == config.TrafficBackendOpenTun {
		lines = append(lines, networkDiagnosticTUN(ctx, interfaces, interfaceErr, deps.interfaceAddrs))
	}

	routeCtx, cancelRoute := context.WithTimeout(ctx, deps.timeout)
	var route monitor.DefaultRoute
	routeErr := routeCtx.Err()
	if routeErr == nil {
		route, routeErr = deps.defaultRoute(routeCtx)
	}
	if routeErr != nil {
		lines = append(lines, "本机 IPv4 默认路由：失败 ["+networkDiagnosticFailure(routeCtx, routeErr)+"]")
	} else if route.InterfaceIndex <= 0 {
		lines = append(lines, "本机 IPv4 默认路由：失败 [invalid_interface_index]")
	} else {
		// Intentionally exclude Gateway and InterfaceIP from the report.
		lines = append(lines, fmt.Sprintf("本机 IPv4 默认路由：成功；接口索引：%d", route.InterfaceIndex))
	}
	cancelRoute()

	// Each target owns its DNS + TCP budget. Parallel probes preserve independent
	// results while a slow or failing host cannot consume the other host's time.
	targets := []string{"www.baidu.com", "api.openai.com"}
	results := make([]chan string, len(targets))
	for i, host := range targets {
		results[i] = make(chan string, 1)
		go func(host string, result chan<- string) {
			result <- networkDiagnosticTarget(ctx, host, deps)
		}(host, results[i])
	}
	for _, result := range results {
		lines = append(lines, <-result)
	}
	lines = append(lines, "范围说明：DNS/TCP443 成功仅证明解析和端口可达，不等于 VPN 分流、TLS、登录或业务可用；本次未认证、未切换线路、未修改路由。")
	return strings.Join(lines, "\n")
}

func networkDiagnosticTUN(ctx context.Context, interfaces []net.Interface, interfaceErr error, addrs func(net.Interface) ([]net.Addr, error)) string {
	if err := ctx.Err(); err != nil {
		return "TUN AnyConnectSplitTun：未检查 [" + networkDiagnosticFailure(ctx, err) + "]"
	}
	if interfaceErr != nil {
		return "TUN AnyConnectSplitTun：未检查 [interface_query_failed]"
	}
	for _, iface := range interfaces {
		if iface.Name != "AnyConnectSplitTun" {
			continue
		}
		addresses, err := addrs(iface)
		if err != nil {
			return "TUN AnyConnectSplitTun：失败 [address_query_" + networkDiagnosticFailure(ctx, err) + "]"
		}
		hasAddress := false
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err != nil {
				ip = net.ParseIP(address.String())
			}
			if ip != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
				hasAddress = true
				break
			}
		}
		if iface.Flags&net.FlagUp == 0 {
			return fmt.Sprintf("TUN AnyConnectSplitTun：失败 [tun_down]；接口索引：%d", iface.Index)
		}
		if iface.Flags&net.FlagLoopback != 0 || !hasAddress {
			return fmt.Sprintf("TUN AnyConnectSplitTun：失败 [tun_no_address]；接口索引：%d", iface.Index)
		}
		return fmt.Sprintf("TUN AnyConnectSplitTun：成功；接口索引：%d；Up；具有非回环地址", iface.Index)
	}
	return "TUN AnyConnectSplitTun：失败 [tun_missing]"
}

func networkDiagnosticTarget(parent context.Context, host string, deps networkDiagnosticsDeps) string {
	ctx, cancel := context.WithTimeout(parent, deps.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return fmt.Sprintf("%s：DNS 未执行 [%s]；TCP443 未执行 [%s]", host, networkDiagnosticFailure(ctx, err), networkDiagnosticFailure(ctx, err))
	}
	addresses, err := deps.lookupHost(ctx, host)
	if err != nil {
		return fmt.Sprintf("%s：DNS 失败 [%s]；TCP443 未执行 [dns_failed]", host, networkDiagnosticFailure(ctx, err))
	}
	if len(addresses) == 0 {
		return fmt.Sprintf("%s：DNS 失败 [dns_no_addresses]；TCP443 未执行 [dns_failed]", host)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Sprintf("%s：DNS 成功；TCP443 未执行 [%s]", host, networkDiagnosticFailure(ctx, err))
	}
	connection, err := deps.dialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
	if err != nil {
		return fmt.Sprintf("%s：DNS 成功；TCP443 失败 [%s]", host, networkDiagnosticFailure(ctx, err))
	}
	if connection == nil {
		return fmt.Sprintf("%s：DNS 成功；TCP443 失败 [missing_connection]", host)
	}
	if err := connection.Close(); err != nil {
		return fmt.Sprintf("%s：DNS 成功；TCP443 成功；关闭探测连接异常 [%s]", host, networkDiagnosticFailure(ctx, err))
	}
	return fmt.Sprintf("%s：DNS 成功；TCP443 成功", host)
}

// Do not include raw errors: operating-system and resolver messages can contain
// private interface addresses. Preserve a useful failure class instead.
func networkDiagnosticFailure(ctx context.Context, err error) string {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) && networkErr.Timeout() {
		return "timeout"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsNotFound {
			return "dns_not_found"
		}
		return "dns_error"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection_refused"
	}
	if errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) {
		return "network_unreachable"
	}
	return "error"
}
