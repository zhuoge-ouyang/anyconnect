package route

import (
	"fmt"
	"net"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 这里直接调用 IP Helper API 核对“某条路由是否真的在表里”，用来替代原来的
// `route print` 文本解析。文本解析有两个问题：
//   - 每次核对都要起一个进程（一次连接要核对几十次）；
//   - 结果依赖系统语言（“在链路上”之类），换语言就失效。
//
// 结构布局与 internal/monitor/ipforward.go 保持一致，两边都有偏移断言测试。

const (
	ipForwardFamilyIPv4 = 2
	ipForwardFamilyIPv6 = 23

	// MIB_IPPROTO_NETMGMT：这条路由由网络管理（路由表写入）添加。
	ipForwardProtocolNetMgmt = 3
	// 0xFFFFFFFF 表示永不过期，和 netsh store=active 写入的路由一致。
	ipForwardInfiniteLifetime = 0xFFFFFFFF
)

var (
	modIphlpapiRoute         = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetIpForwardEntry    = modIphlpapiRoute.NewProc("GetIpForwardEntry2")
	procDeleteIpForwardEntry = modIphlpapiRoute.NewProc("DeleteIpForwardEntry2")
)

type routeSockaddrInet [28]byte

type routeAddressPrefix struct {
	Prefix    routeSockaddrInet
	PrefixLen uint8
	_         [3]byte
}

// routeForwardRow 只用于 GetIpForwardEntry2 / DeleteIpForwardEntry2，字段顺序
// 必须与 MIB_IPFORWARD_ROW2 完全一致：Metric（ULONG）在 Protocol 之前，与
// x/sys/windows.MibIpForwardRow2 相同。
type routeForwardRow struct {
	InterfaceLUID        uint64
	InterfaceIndex       uint32
	DestinationPrefix    routeAddressPrefix
	NextHop              routeSockaddrInet
	SitePrefixLength     uint8
	_                    [3]byte
	ValidLifetime        uint32
	PreferredLifetime    uint32
	Metric               uint32
	Protocol             uint32
	Loopback             uint8
	AutoconfigureAddress uint8
	Publish              uint8
	Immortal             uint8
	Age                  uint32
	Origin               uint32
}

const routeForwardRowSize = 104

func (s *routeSockaddrInet) setIPv4(ip net.IP) error {
	v4 := ip.To4()
	if v4 == nil {
		return fmt.Errorf("not an IPv4 address: %v", ip)
	}
	*(*uint16)(unsafe.Pointer(&s[0])) = ipForwardFamilyIPv4
	copy(s[4:8], v4)
	return nil
}

func (s *routeSockaddrInet) setIPv6(ip net.IP) error {
	v6 := ip.To16()
	if v6 == nil || ip.To4() != nil {
		return fmt.Errorf("not an IPv6 address: %v", ip)
	}
	*(*uint16)(unsafe.Pointer(&s[0])) = ipForwardFamilyIPv6
	copy(s[8:24], v6)
	return nil
}

// forwardRowFor 构造用于精确查询的 MIB_IPFORWARD_ROW2：接口索引 + 目标前缀 +
// 下一跳就是这条路由的主键。
func forwardRowFor(cidr, gateway string, interfaceIndex int) (routeForwardRow, error) {
	var row routeForwardRow
	if interfaceIndex <= 0 {
		return row, fmt.Errorf("route %s has no interface index", cidr)
	}
	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return row, fmt.Errorf("parse route %s: %w", cidr, err)
	}
	ones, _ := ipNet.Mask.Size()
	row.InterfaceIndex = uint32(interfaceIndex)
	row.DestinationPrefix.PrefixLen = uint8(ones)
	if v4 := ip.To4(); v4 != nil {
		if err := row.DestinationPrefix.Prefix.setIPv4(v4); err != nil {
			return row, err
		}
	} else {
		if err := row.DestinationPrefix.Prefix.setIPv6(ip); err != nil {
			return row, err
		}
	}
	nextHop := net.ParseIP(gateway)
	if nextHop == nil {
		return row, fmt.Errorf("route %s has an invalid next hop %q", cidr, gateway)
	}
	if v4 := nextHop.To4(); v4 != nil {
		if err := row.NextHop.setIPv4(v4); err != nil {
			return row, err
		}
	} else {
		if err := row.NextHop.setIPv6(nextHop); err != nil {
			return row, err
		}
	}
	row.Protocol = ipForwardProtocolNetMgmt
	row.ValidLifetime = ipForwardInfiniteLifetime
	row.PreferredLifetime = ipForwardInfiniteLifetime
	return row, nil
}

// routeEntryExists 判断“接口 + 前缀 + 下一跳”这条路由是否真的在表里。
// 返回的错误只表示查询本身失败（例如参数非法），路由不存在时会返回 false, nil。
func routeEntryExists(cidr, gateway string, interfaceIndex int) (bool, error) {
	exists, _, err := LookupRouteEntry(cidr, gateway, interfaceIndex)
	return exists, err
}

// LookupRouteEntry 精确查询“接口 + 前缀 + 下一跳”这条路由，返回是否存在和它的
// 路由跃点（不含网卡跃点）。不存在时返回 false, 0, nil。
func LookupRouteEntry(cidr, gateway string, interfaceIndex int) (bool, int, error) {
	if size := int(unsafe.Sizeof(routeForwardRow{})); size != routeForwardRowSize {
		return false, 0, fmt.Errorf("MIB_IPFORWARD_ROW2 layout changed: %d bytes, want %d", size, routeForwardRowSize)
	}
	row, err := forwardRowFor(cidr, gateway, interfaceIndex)
	if err != nil {
		return false, 0, err
	}
	ret, _, _ := procGetIpForwardEntry.Call(uintptr(unsafe.Pointer(&row)))
	switch {
	case ret == 0:
		return true, int(row.Metric), nil
	case ret == uintptr(syscall.ERROR_NOT_FOUND):
		return false, 0, nil
	default:
		return false, 0, fmt.Errorf("GetIpForwardEntry2(%s): %w", cidr, syscall.Errno(ret))
	}
}

// DeleteRouteEntry 精确删除“接口 + 前缀 + 下一跳”这条路由；路由本来就不存在时
// 返回 nil。直接调用 DeleteIpForwardEntry2，不启动 PowerShell 或 netsh。
func DeleteRouteEntry(cidr, gateway string, interfaceIndex int) error {
	row, err := forwardRowFor(cidr, gateway, interfaceIndex)
	if err != nil {
		return err
	}
	ret, _, _ := procDeleteIpForwardEntry.Call(uintptr(unsafe.Pointer(&row)))
	if ret == 0 || ret == uintptr(syscall.ERROR_NOT_FOUND) {
		return nil
	}
	return fmt.Errorf("DeleteIpForwardEntry2(%s via %s if %d): %w", cidr, gateway, interfaceIndex, syscall.Errno(ret))
}
