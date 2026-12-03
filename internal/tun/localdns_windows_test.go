package tun

import (
	"encoding/json"
	"testing"
)

type localDNSResult struct {
	Type   string `json:"type"`
	Tag    string `json:"tag"`
	Server string `json:"server"`
	Detour string `json:"detour"`
}

// localDNSConfig 用最小的合法配置生成一次 sing-box 配置，返回 dns-local 服务器条目。
func localDNSConfig(t *testing.T, localDNS string) localDNSResult {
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
			Servers []localDNSResult `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, server := range cfg.DNS.Servers {
		if server.Tag == "dns-local" {
			return server
		}
	}
	t.Fatal("dns-local server is missing from the generated config")
	return localDNSResult{}
}

// 留空时默认使用内置加密公共 DNS（避免家用路由器 UDP 坏包触发 sing-box 共享通道报错）；
// 显式指定了本地 DNS 时按配置走 UDP（例如公司内网自建 DNS）。
func TestBuildSingBoxConfigLocalDNSServer(t *testing.T) {
	gotDefault := localDNSConfig(t, "   ")
	if gotDefault.Type != defaultLocalDNSType || gotDefault.Server != defaultLocalDNSServer || gotDefault.Detour != "direct-local" {
		t.Fatalf("default dns-local = %+v, want type=%q server=%q detour=direct-local",
			gotDefault, defaultLocalDNSType, defaultLocalDNSServer)
	}

	gotCustom := localDNSConfig(t, "10.0.0.53")
	if gotCustom.Type != "udp" || gotCustom.Server != "10.0.0.53" || gotCustom.Detour != "direct-local" {
		t.Fatalf("custom dns-local = %+v, want type=udp server=10.0.0.53 detour=direct-local", gotCustom)
	}
}

func TestResolveLocalDNSServer(t *testing.T) {
	cases := []struct {
		name       string
		configured string
		want       string
	}{
		{name: "empty uses built-in encrypted default", configured: "", want: ""},
		{name: "whitespace uses built-in encrypted default", configured: "   ", want: ""},
		{name: "configured wins and trims", configured: " 192.168.1.1 ", want: "192.168.1.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := New(Options{LocalInterfaceName: "以太网", LocalDNSServer: tc.configured})
			if got := session.resolveLocalDNSServer(); got != tc.want {
				t.Fatalf("resolveLocalDNSServer() = %q, want %q", got, tc.want)
			}
		})
	}
}
