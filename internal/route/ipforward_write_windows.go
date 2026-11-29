package route

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 这一层用 IP Helper API 直接写路由表，替代 netsh 脚本：
//   - 不需要为每一批路由起一个 netsh 进程（一次连接要写几十到上千条）；
//   - 错误码是数字，不依赖系统语言的文本匹配；
//   - 批量写入的耗时从“秒级 × 批数”降到毫秒级。
//
// netsh 仍然保留：API 不可用或出错时整批退回脚本执行，行为和以前完全一致。
const (
	// ERROR_OBJECT_ALREADY_EXISTS / ERROR_NOT_FOUND：目标状态已经满足。
	errorObjectAlreadyExists = 5010
	errorNotFound            = 1168
)

var (
	modIphlpapiWrite          = windows.NewLazySystemDLL("iphlpapi.dll")
	procCreateIpForwardEntry2 = modIphlpapiWrite.NewProc("CreateIpForwardEntry2")
	procDeleteIpForwardEntry2 = modIphlpapiWrite.NewProc("DeleteIpForwardEntry2")
)

// createRouteEntry 新建一条路由。目标状态已经满足（路由已存在）时返回 nil。
func createRouteEntry(cidr, gateway string, interfaceIndex int) error {
	row, err := forwardRowFor(cidr, gateway, interfaceIndex)
	if err != nil {
		return err
	}
	row.Metric = routeMetric
	row.SitePrefixLength = sitePrefixLength(row)
	ret, _, _ := procCreateIpForwardEntry2.Call(uintptr(unsafe.Pointer(&row)))
	return routeEntryResult("CreateIpForwardEntry2", cidr, ret)
}

// deleteRouteEntry 删除一条路由。路由本来就不存在时返回 nil。
func deleteRouteEntry(cidr, gateway string, interfaceIndex int) error {
	row, err := forwardRowFor(cidr, gateway, interfaceIndex)
	if err != nil {
		return err
	}
	ret, _, _ := procDeleteIpForwardEntry2.Call(uintptr(unsafe.Pointer(&row)))
	return routeEntryResult("DeleteIpForwardEntry2", cidr, ret)
}

// sitePrefixLength 由实测确定：IPv4 必须填 0，填 32 会被 CreateIpForwardEntry2 拒绝
// （ERROR_INVALID_PARAMETER）。IPv6 的要求不同，而本机没有可验证的 IPv6 路由场景，
// 所以 IPv6 任务整体退回 netsh，不走这里。
func sitePrefixLength(row routeForwardRow) uint8 {
	if row.DestinationPrefix.Prefix.sockaddrFamily() == ipForwardFamilyIPv6 {
		return row.DestinationPrefix.PrefixLen
	}
	return 0
}

// errForwardAPIIPv6 表示这批任务里有 IPv6 路由。IPv6 的 MIB_IPFORWARD_ROW2 要求
// 和 IPv4 不同，未经实测不敢改，整批退回 netsh 保持原行为。
var errForwardAPIIPv6 = errors.New("IP Helper 写入暂不处理 IPv6 路由")

// sockaddrFamily 读回 SOCKADDR_INET 的地址族字段（前两个字节）。
func (s *routeSockaddrInet) sockaddrFamily() uint16 {
	return *(*uint16)(unsafe.Pointer(&s[0]))
}

func routeEntryResult(call, cidr string, ret uintptr) error {
	switch {
	case ret == 0:
		return nil
	case ret == uintptr(errorObjectAlreadyExists), ret == uintptr(errorNotFound):
		// 加路由时“已存在”、删路由时“不存在”，都是调用方想要的结果。
		return nil
	default:
		return fmt.Errorf("%s(%s): %w", call, cidr, syscall.Errno(ret))
	}
}

// createRouteEntries 逐条创建路由，返回第一个失败的错误。已经存在的条目不算失败。
// 全部成功返回 nil；部分失败时其余条目仍然会被创建（调用方据此回退 netsh 重试）。
func createRouteEntries(tasks []routeTask) error {
	if err := requireIPv4Tasks(tasks); err != nil {
		return err
	}
	var firstErr error
	for _, task := range tasks {
		if err := createRouteEntry(task.cidr, task.gateway, task.interfaceIndex); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// deleteRouteEntries 逐条删除路由，语义和 createRouteEntries 一致。
func deleteRouteEntries(tasks []routeTask) error {
	if err := requireIPv4Tasks(tasks); err != nil {
		return err
	}
	var firstErr error
	for _, task := range tasks {
		if err := deleteRouteEntry(task.cidr, task.gateway, task.interfaceIndex); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// requireIPv4Tasks 只放行 IPv4 任务；有 IPv6 就让调用方退回 netsh。
func requireIPv4Tasks(tasks []routeTask) error {
	for _, task := range tasks {
		if !isIPv4CIDR(task.cidr) {
			return fmt.Errorf("%w: %s", errForwardAPIIPv6, task.cidr)
		}
	}
	return nil
}

// routeEntryAPIUnavailable 判断错误是不是“API 本身不可用”（而不是单条路由写失败）。
// 这种情况直接整批退回 netsh，不值得逐条重试。
func routeEntryAPIUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errForwardAPIIPv6) {
		return true
	}
	if errors.Is(err, syscall.ERROR_PROC_NOT_FOUND) || errors.Is(err, syscall.ERROR_MOD_NOT_FOUND) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch uintptr(errno) {
		case 1, 5, 6, 87, 120, 127: // 拒绝访问 / 句柄无效 / 参数错误 / 调用不支持 / 找不到过程
			return true
		}
	}
	return false
}

// forwardRowForCreate 只给测试用：确认构造出来的行和目标一致。
func forwardRowForCreate(cidr, gateway string, interfaceIndex int) (routeForwardRow, error) {
	row, err := forwardRowFor(cidr, gateway, interfaceIndex)
	if err != nil {
		return row, err
	}
	row.Metric = routeMetric
	row.SitePrefixLength = sitePrefixLength(row)
	return row, nil
}
