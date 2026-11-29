package monitor

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 这一组是 Windows IP Helper API 的最小封装，用来直接读路由表。
//
// 之前用 `route print` 文本 + 匹配中文字样（“在链路上”）判断默认路由，
// 既有本地化风险，每次还要启动一个进程（S6/R9）。GetIpForwardTable2
// 返回结构化数据，顺便能拿到跃点、接口索引和 loopback 标记。

const (
	addressFamilyIPv4 = 2
	addressFamilyIPv6 = 23

	// mibIpForwardTableHeaderSize 是 MIB_IPFORWARD_TABLE2 里 NumEntries 之后
	// 到第一行的偏移：MIB_IPFORWARD_ROW2 要求 8 字节对齐。
	mibIpForwardTableHeaderSize = 8
)

var (
	modIphlpapi            = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetIpForwardTable2 = modIphlpapi.NewProc("GetIpForwardTable2")
	procFreeMibTable       = modIphlpapi.NewProc("FreeMibTable")

	errNoDefaultRoute     = errors.New("default gateway not found")
	errNoIPv6DefaultRoute = errors.New("IPv6 default route not found")
	errVPNRouteIncomplete = errors.New("VPN default route incomplete")
)

// sockaddrInet 是 SOCKADDR_INET 联合体：IPv4 用前 16 字节，IPv6 用 28 字节。
type sockaddrInet [28]byte

func (s *sockaddrInet) family() uint16 {
	return *(*uint16)(unsafe.Pointer(&s[0]))
}

func (s *sockaddrInet) ipv4() net.IP {
	return net.IPv4(s[4], s[5], s[6], s[7]).To4()
}

func (s *sockaddrInet) ipv6() net.IP {
	ip := make(net.IP, net.IPv6len)
	copy(ip, s[8:8+net.IPv6len])
	return ip
}

type ipAddressPrefix struct {
	Prefix    sockaddrInet
	PrefixLen uint8
	_         [3]byte
}

// mibIpForwardRow2 对应 MIB_IPFORWARD_ROW2，字段顺序和填充必须与 netioapi.h
// 完全一致；test 里用 unsafe.Sizeof/Offsetof 守住这一点。
//
// 注意 Metric 是 ULONG，排在 Protocol 之前（与 x/sys/windows.MibIpForwardRow2
// 一致）。以前这里把 Protocol 放在前面、Metric 写成 uint8，总大小碰巧仍是 104，
// 结果“按跃点选默认路由”实际比较的是路由协议号的低字节，Loopback 也永远读到 0。
type mibIpForwardRow2 struct {
	InterfaceLUID        uint64
	InterfaceIndex       uint32
	DestinationPrefix    ipAddressPrefix
	NextHop              sockaddrInet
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

// ipForwardRow 是从 MIB_IPFORWARD_ROW2 抽出来的、选择默认路由需要的最小信息。
type ipForwardRow struct {
	Destination    net.IP
	NextHop        net.IP
	PrefixLength   int
	InterfaceIndex int
	Metric         int
	Loopback       bool
}

const mibIpForwardRow2Size = 104

func ipForwardRows(family uint16) ([]ipForwardRow, error) {
	if size := int(unsafe.Sizeof(mibIpForwardRow2{})); size != mibIpForwardRow2Size {
		return nil, fmt.Errorf("MIB_IPFORWARD_ROW2 layout changed: %d bytes, want %d", size, mibIpForwardRow2Size)
	}
	var table unsafe.Pointer
	ret, _, _ := procGetIpForwardTable2.Call(uintptr(family), uintptr(unsafe.Pointer(&table)))
	if ret != 0 {
		return nil, fmt.Errorf("GetIpForwardTable2: %w", syscall.Errno(ret))
	}
	if table == nil {
		return nil, nil
	}
	defer procFreeMibTable.Call(uintptr(table))

	count := *(*uint32)(table)
	if count == 0 {
		return nil, nil
	}
	// 表头和第一行之间隔 4 字节填充（MIB_IPFORWARD_ROW2 要求 8 字节对齐）。
	first := (*mibIpForwardRow2)(unsafe.Add(table, mibIpForwardTableHeaderSize))
	rows := make([]ipForwardRow, 0, count)
	for i := uintptr(0); i < uintptr(count); i++ {
		raw := (*mibIpForwardRow2)(unsafe.Add(unsafe.Pointer(first), i*uintptr(mibIpForwardRow2Size)))
		rows = append(rows, convertForwardRow(raw))
	}
	return rows, nil
}

func convertForwardRow(raw *mibIpForwardRow2) ipForwardRow {
	row := ipForwardRow{
		PrefixLength:   int(raw.DestinationPrefix.PrefixLen),
		InterfaceIndex: int(raw.InterfaceIndex),
		Metric:         int(raw.Metric),
		Loopback:       raw.Loopback != 0,
	}
	switch raw.DestinationPrefix.Prefix.family() {
	case addressFamilyIPv4:
		row.Destination = raw.DestinationPrefix.Prefix.ipv4()
		row.NextHop = raw.NextHop.ipv4()
	case addressFamilyIPv6:
		row.Destination = raw.DestinationPrefix.Prefix.ipv6()
		row.NextHop = raw.NextHop.ipv6()
	}
	return row
}

// selectDefaultRoute 从路由表里挑默认路由：前缀长度 0、有真实下一跳、
// 不是 loopback、不是 on-link，且不被 skip 排除。跃点最小的优先，跃点相同时
// 保持路由表顺序（内核本来就按优选顺序排列）。
func selectDefaultRoute(rows []ipForwardRow, skip func(index int) bool) (ipForwardRow, bool) {
	var best ipForwardRow
	found := false
	for _, row := range rows {
		if row.PrefixLength != 0 || row.Destination == nil || !row.Destination.IsUnspecified() {
			continue
		}
		if row.NextHop == nil || row.NextHop.IsUnspecified() {
			continue // on-link：没有网关，不是我们要的默认路由
		}
		if row.Loopback || row.InterfaceIndex <= 0 {
			continue
		}
		if skip != nil && skip(row.InterfaceIndex) {
			continue
		}
		if !found || row.Metric < best.Metric {
			best = row
			found = true
		}
	}
	return best, found
}

// isVirtualAdapterIndex 判断网卡是不是虚拟/隧道网卡。上行链路必须落在
// 真实物理网卡上：TUN、Wintun、Cisco、Hyper-V/WSL 的默认路由都不能代表
// “本地网络是哪条线”。
func isVirtualAdapterIndex(index int) bool {
	if index <= 0 {
		return false
	}
	iface, err := net.InterfaceByIndex(index)
	if err != nil || iface == nil {
		return false
	}
	name := strings.ToLower(iface.Name)
	for _, marker := range []string{
		"anyconnectsplittun",
		"wintun",
		"vethernet",
		"hyper-v",
		"wsl",
		"loopback",
		"vmware",
		"virtualbox",
		"tap-windows",
	} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	if isCiscoAdapter(iface.Name) {
		return true
	}
	// Cisco Secure Client 的网卡在中文系统上名字是“以太网 2”之类，只有描述里
	// 才带 Cisco。以前只按名字判断，于是它的默认路由被当成物理上行链路，
	// netwatch 一看到“uplink 192.168.1.1 -> 10.x.x.x”就整链重连，静态后端下
	// 会变成每 20 秒重连一次的循环。
	if adapters, err := listCiscoAdapters(); err == nil {
		if _, ok := adapters[index]; ok {
			return true
		}
	}
	return false
}

// defaultRouteFromTable 读表并挑出默认路由，sort 由调用方通过 skip 控制。
// 默认路由候选的跃点换算成 Windows 实际使用的“路由跃点 + 网卡跃点”：DHCP 下发
// 的默认路由跃点通常都是 0，有线和 Wi-Fi 同时在线时只有网卡跃点能区分谁优先。
func defaultRouteFromTable(family uint16, skip func(index int) bool) (ipForwardRow, error) {
	rows, err := ipForwardRows(family)
	if err != nil {
		return ipForwardRow{}, err
	}
	for i := range rows {
		if rows[i].PrefixLength == 0 && rows[i].InterfaceIndex > 0 {
			if metric, ok := lookupInterfaceMetric(family, rows[i].InterfaceIndex); ok {
				rows[i].Metric += metric
			}
		}
	}
	row, ok := selectDefaultRoute(rows, skip)
	if !ok {
		if family == addressFamilyIPv6 {
			return ipForwardRow{}, errNoIPv6DefaultRoute
		}
		return ipForwardRow{}, errNoDefaultRoute
	}
	return row, nil
}

// lookupInterfaceMetric 读取网卡在某个地址族上的接口跃点（自动跃点时也是系统
// 算好的实际值）。测试里可以替换。
var lookupInterfaceMetric = func(family uint16, index int) (int, bool) {
	row := windows.MibIpInterfaceRow{Family: family, InterfaceIndex: uint32(index)}
	if err := windows.GetIpInterfaceEntry(&row); err != nil {
		return 0, false
	}
	return int(row.Metric), true
}

// interfaceIPv4 返回网卡的第一个 IPv4 地址，仅用于 DefaultRoute.InterfaceIP
// 的可读信息；拿不到时返回空串。
func interfaceIPv4(index int) string {
	iface, err := net.InterfaceByIndex(index)
	if err != nil || iface == nil {
		return ""
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return ""
	}
	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok {
			if v4 := ipnet.IP.To4(); v4 != nil {
				return v4.String()
			}
		}
	}
	return ""
}
