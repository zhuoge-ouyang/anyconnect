package tun

import (
	"log"
	"net/netip"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// defaultLocalDNSServer 是探测不到本机 DNS 时的回退值。改成本机 DHCP 下发的
// DNS 之前，这里一直是唯一的选择。
const defaultLocalDNSServer = "114.114.114.114"

// systemDNSServers 返回指定网卡上配置的 IPv4 DNS 服务器（DHCP 下发或手工设置）。
// 只认 IPv4：TUN 只接管 IPv4，给应用一个 IPv6 DNS 会让它拿到 IPv6 地址、
// 绕过 TUN 直连出去，白名单网站就失效了。
//
// 直接读 IP Helper API，不启动 PowerShell：这段代码每次建立/刷新 sing-box 配置
// 都会跑，起进程既慢又依赖系统语言。
func systemDNSServers(interfaceName string) []string {
	name := strings.TrimSpace(interfaceName)
	if name == "" {
		return nil
	}
	size := uint32(16 * 1024)
	var buffer []byte
	queried := false
	for attempt := 0; attempt < 4; attempt++ {
		buffer = make([]byte, size)
		err := windows.GetAdaptersAddresses(
			windows.AF_INET, 0, 0,
			(*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])), &size,
		)
		if err == nil {
			queried = true
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			log.Printf("Local DNS: query adapter addresses failed: %v", err)
			return nil
		}
		if size == 0 {
			return nil
		}
	}
	if !queried || len(buffer) == 0 {
		// 连续 overflow（网卡在两次查询之间增加）时不能拿一个偏小的缓冲去
		// 遍历链表：Next 指针会指到缓冲区外面。
		log.Printf("Local DNS: adapter list kept growing, falling back to the fixed server")
		return nil
	}
	servers := make([]string, 0, 4)
	for adapter := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])); adapter != nil; adapter = adapter.Next {
		if adapter.FriendlyName == nil || !strings.EqualFold(windows.UTF16PtrToString(adapter.FriendlyName), name) {
			continue
		}
		for dns := adapter.FirstDnsServerAddress; dns != nil; dns = dns.Next {
			if ip := dns.Address.IP(); ip != nil {
				if v4 := ip.To4(); v4 != nil {
					servers = append(servers, v4.String())
				}
			}
		}
		break
	}
	return servers
}

// usableLocalDNSServer 过滤掉不能当真 DNS 用的地址：环回、未指定、组播、链路
// 本地和 VPN 内部的地址都会被排除。这些值一旦写进 sing-box，国内域名就会解析
// 失败，等于全部断网。
func usableLocalDNSServer(value string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil || !addr.Is4() {
		return false
	}
	if addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return false
	}
	return true
}

// lookupSystemDNSServers 读取本机网卡上的 DNS 服务器。测试里可以替换。
var lookupSystemDNSServers = systemDNSServers

// resolveLocalDNSServer 选出“本地 DNS”：配置里强制指定的优先，否则用本机网卡
// 上 DHCP 下发的第一个可用地址，都没有才回退到 114.114.114.114。
func (s *Session) resolveLocalDNSServer() string {
	chosen := strings.TrimSpace(s.opts.LocalDNSServer)
	if chosen != "" {
		return chosen
	}
	chosen = defaultLocalDNSServer
	for _, candidate := range lookupSystemDNSServers(s.localInterfaceName) {
		if usableLocalDNSServer(candidate) {
			chosen = candidate
			break
		}
	}
	if chosen != s.lastLocalDNS {
		// 只在选中的值变化时记一行，避免每次刷新规则都刷日志。
		s.lastLocalDNS = chosen
		if chosen == defaultLocalDNSServer {
			log.Printf("Local DNS server: %s (fixed fallback; no DHCP DNS found on %q)", chosen, s.localInterfaceName)
		} else {
			log.Printf("Local DNS server: %s (from %q DHCP)", chosen, s.localInterfaceName)
		}
	}
	return chosen
}
