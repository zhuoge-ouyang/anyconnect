package tun

import (
	"log"
	"strings"
)

// defaultLocalDNSServer 和 defaultLocalDNSType 是留空时的默认本地 DNS。
// 此前自动读取物理网卡 DHCP 下发的路由器 UDP DNS（如家用路由器 192.168.3.1），
// 但部分家用路由器在转发阿里云、飞书等记录较多的域名时会返回截断/畸形 UDP 包，
// 触发 sing-box 共享 UDP DNS 通道连坐报错，导致同一瞬间并发查询的域名全部失败。
// 默认改用阿里公共 DNS 的 HTTPS（DoH，443 端口 TCP+TLS），穿透性好、支持 ECS
// 国内就近解析，且彻底免疫 UDP 截断与路由器坏包；如公司内网必须使用自建 DNS，
// 可通过配置项 local_dns_server 显式指定 IPv4 地址（走 UDP）。
const (
	defaultLocalDNSServer = "223.5.5.5"
	defaultLocalDNSType   = "https"
)

// resolveLocalDNSServer 返回显式配置的本地 UDP DNS；留空表示使用默认加密公共 DNS。
func (s *Session) resolveLocalDNSServer() string {
	chosen := strings.TrimSpace(s.opts.LocalDNSServer)
	logKey := chosen
	if logKey == "" {
		logKey = defaultLocalDNSType + "://" + defaultLocalDNSServer + "/dns-query"
	}
	if logKey != s.lastLocalDNS {
		// 只在选中的值变化时记一行，避免每次刷新规则都刷日志。
		s.lastLocalDNS = logKey
		if chosen == "" {
			log.Printf("Local DNS server: %s (default encrypted public DNS)", logKey)
		} else {
			log.Printf("Local DNS server: %s (configured UDP)", chosen)
		}
	}
	return chosen
}
