package monitor

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ciscoAdapterSet 记录本机 Cisco 虚拟网卡：接口索引 → 是否已连接（OperStatus Up）。
type ciscoAdapterSet map[int]bool

func (s ciscoAdapterSet) anyUp() bool {
	for _, up := range s {
		if up {
			return true
		}
	}
	return false
}

// listCiscoAdapters 用 GetAdaptersAddresses 按“网卡描述”识别 Cisco 虚拟网卡。
//
// 只看描述、不看名字：中文系统上 Cisco 网卡的名字通常是“以太网 2”，只有描述里
// 才有 “Cisco AnyConnect Virtual Miniport Adapter”；反过来，OpenConnect 隧道网卡
// 以服务器域名命名（例如 api008620.ciscovnp.com），名字里带 cisco 却不是 Cisco
// 网卡。以前按名字判断，既认不出真正的 Cisco 网卡（只能靠每次约 1 秒的
// PowerShell 兜底），又会把 OpenConnect 隧道误认成 Cisco。测试里可以替换。
var listCiscoAdapters = func() (ciscoAdapterSet, error) {
	size := uint32(16 * 1024)
	for attempt := 0; attempt < 4; attempt++ {
		buffer := make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, 0, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])), &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) && size > 0 {
			continue
		}
		if errors.Is(err, windows.ERROR_NO_DATA) {
			return ciscoAdapterSet{}, nil
		}
		if err != nil {
			return nil, err
		}
		set := ciscoAdapterSet{}
		for adapter := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])); adapter != nil; adapter = adapter.Next {
			if adapter.Description == nil || !isCiscoText(windows.UTF16PtrToString(adapter.Description)) {
				continue
			}
			index := int(adapter.IfIndex)
			if index <= 0 {
				index = int(adapter.Ipv6IfIndex)
			}
			if index > 0 {
				set[index] = adapter.OperStatus == windows.IfOperStatusUp
			}
		}
		return set, nil
	}
	// 连续 overflow（网卡在两次查询之间增加）时不能拿偏小的缓冲去遍历链表。
	return nil, errors.New("adapter list kept growing")
}
