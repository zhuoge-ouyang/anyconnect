package tun

import (
	"encoding/json"
	"strings"
	"testing"
)

// localDNSConfig 用最小的合法配置生成一次 sing-box 配置，返回 dns-local 的地址。
func localDNSConfig(t *testing.T, localDNS string) string {
	t.Helper()
	data, err := BuildSingBoxConfig(ConfigOptions{
		InterfaceName:  "ConfigCheckTun",
		LocalInterface: "ConfigCheckPhysical",
		VPNInterface:   "ConfigCheckVPN",
		SplitMode:      "domestic_direct",
		SplitEnabled:   true,
		LocalDNSServer: localDNS,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct {
			Servers []struct {
				Tag    string `json:"tag"`
				Server string `json:"server"`
			} `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, server := range cfg.DNS.Servers {
		if server.Tag == "dns-local" {
			return server.Server
		}
	}
	t.Fatal("dns-local server is missing from the generated config")
	return ""
}

// 配置里指定了本地 DNS 就必须用它；留空时用内置回退值，保持旧行为不变。
func TestBuildSingBoxConfigLocalDNSServer(t *testing.T) {
	if got := localDNSConfig(t, "223.5.5.5"); got != "223.5.5.5" {
		t.Fatalf("dns-local = %q, want the configured 223.5.5.5", got)
	}
	if got := localDNSConfig(t, "   "); got != defaultLocalDNSServer {
		t.Fatalf("dns-local = %q, want the built-in fallback %q", got, defaultLocalDNSServer)
	}
}

// 只有公网可用的 IPv4 才能写进 sing-box：环回、链路本地、组播和 VPN 内部地址
// 都会让国内域名解析失败，等于全部断网。
func TestUsableLocalDNSServer(t *testing.T) {
	for _, value := range []string{"192.168.1.1", "223.5.5.5", "8.8.8.8", "100.64.0.1"} {
		if !usableLocalDNSServer(value) {
			t.Fatalf("%q should be usable as a local DNS server", value)
		}
	}
	for _, value := range []string{
		"", "  ",
		"127.0.0.1", "0.0.0.0", "224.0.0.1", "169.254.1.1",
		"::1", "fe80::1", "2001:4860:4860::8888",
		"not-an-ip", "114.114.114.114:53",
	} {
		if usableLocalDNSServer(value) {
			t.Fatalf("%q must be rejected as a local DNS server", value)
		}
	}
}

// 选择顺序：配置强制值 → 本机 DHCP 下发的第一个可用地址 → 内置回退值。
func TestResolveLocalDNSServerOrder(t *testing.T) {
	previous := lookupSystemDNSServers
	t.Cleanup(func() { lookupSystemDNSServers = previous })

	cases := []struct {
		name       string
		configured string
		detected   []string
		want       string
	}{
		{name: "configured wins", configured: "223.5.5.5", detected: []string{"192.168.1.1"}, want: "223.5.5.5"},
		{name: "dhcp wins", detected: []string{"192.168.1.1", "192.168.1.2"}, want: "192.168.1.1"},
		{name: "unusable dhcp skipped", detected: []string{"127.0.0.1", "169.254.1.1", "192.168.1.2"}, want: "192.168.1.2"},
		{name: "no detection falls back", detected: nil, want: defaultLocalDNSServer},
		{name: "only unusable falls back", detected: []string{"0.0.0.0"}, want: defaultLocalDNSServer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookupSystemDNSServers = func(string) []string { return tc.detected }
			session := New(Options{LocalInterfaceName: "以太网", LocalDNSServer: tc.configured})
			if got := session.resolveLocalDNSServer(); got != tc.want {
				t.Fatalf("resolveLocalDNSServer() = %q, want %q", got, tc.want)
			}
		})
	}
}

// 网卡名为空时不能返回任何“猜出来的”地址，否则会把 VPN 网卡的 DNS 当成
// 本地 DNS 用。
func TestSystemDNSServersRequiresInterfaceName(t *testing.T) {
	for _, name := range []string{"", "   "} {
		if got := systemDNSServers(name); len(got) != 0 {
			t.Fatalf("systemDNSServers(%q) = %v, want no results", name, got)
		}
	}
	if got := systemDNSServers(strings.Repeat("x", 4)); len(got) != 0 {
		// 不存在的网卡名必须返回空，不能退化成“随便找一张网卡”。
		t.Fatalf("systemDNSServers(unknown) = %v, want no results", got)
	}
}
