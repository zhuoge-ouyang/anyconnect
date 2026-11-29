package tun

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func testISPProxy() *ISPProxyOptions {
	return &ISPProxyOptions{Server: "192.0.2.10", Port: 443, Username: "isolated-user", Password: "isolated-password"}
}

func testISPConfigOptions(mode string, split bool) ConfigOptions {
	return ConfigOptions{
		LocalInterface: "ConfigCheckPhysical", VPNInterface: "ConfigCheckVPN",
		DirectCIDRs: []string{"192.0.2.0/24"}, ProtectedCIDRs: []string{"198.51.100.1/32"},
		DirectDomains: []string{"direct.example", "anthropic.com"},
		ForeignCIDRs:  []string{"203.0.113.0/24"}, ForeignDomains: []string{"vpn-only.example"},
		SplitMode: mode, SplitEnabled: split, ISPProxy: testISPProxy(),
	}
}

func TestBuildSingBoxISPChainPreservesRoutingModesAndDNS(t *testing.T) {
	for _, mode := range []string{"domestic_direct", "foreign_direct"} {
		for _, split := range []bool{true, false} {
			name := mode
			if !split {
				name += "-full"
			}
			t.Run(name, func(t *testing.T) {
				opts := testISPConfigOptions(mode, split)
				data, err := BuildSingBoxConfig(opts)
				if err != nil {
					t.Fatal(err)
				}
				var cfg map[string]any
				if err := json.Unmarshal(data, &cfg); err != nil {
					t.Fatal(err)
				}
				outbounds := cfg["outbounds"].([]any)
				if len(outbounds) != 3 {
					t.Fatal("ISP chain must have only local, ISP and VPN transport outbounds")
				}
				proxy := outbounds[1].(map[string]any)
				transport := outbounds[2].(map[string]any)
				if proxy["tag"] != "vpn-direct" || proxy["type"] != "socks" || proxy["detour"] != "vpn-transport" || proxy["network"] != "tcp" || proxy["version"] != "5" {
					t.Fatal("VPN traffic must use the fixed TCP SOCKS5 chain without a fallback selector")
				}
				if proxy["server"] != opts.ISPProxy.Server || proxy["server_port"] != float64(opts.ISPProxy.Port) || proxy["username"] != opts.ISPProxy.Username || proxy["password"] != opts.ISPProxy.Password {
					t.Fatal("ISP endpoint or authentication is missing")
				}
				if transport["tag"] != "vpn-transport" || transport["type"] != "direct" || transport["bind_interface"] != opts.VPNInterface {
					t.Fatal("ISP connection must bind to the VPN interface")
				}
				route := cfg["route"].(map[string]any)
				wantFinal, wantDNS := "vpn-direct", "dns-vpn"
				if mode == "domestic_direct" && split {
					wantFinal, wantDNS = "direct-local", "dns-local"
				}
				if route["final"] != wantFinal {
					t.Fatal("ISP changed the existing default routing mode")
				}
				rules := route["rules"].([]any)
				// DNS, private and VPN server protection remain ahead of app rules.
				for _, index := range []int{4, 5} {
					selected := rules[index].(map[string]any)
					if selected["outbound"] != "vpn-direct" {
						t.Fatal("Claude must select the chosen channel before general split rules")
					}
				}
				processes := rules[4].(map[string]any)["process_name"].([]any)
				if !slices.Contains(processes, any("claude.exe")) || !slices.Contains(processes, any("Claude.exe")) {
					t.Fatal("both native Claude process casings must match")
				}
				if wantFinal == "vpn-direct" {
					last := rules[len(rules)-1].(map[string]any)
					if last["network"] != "udp" || last["action"] != "reject" || last["port"] != float64(443) {
						t.Fatal("the common VPN-default UDP/443 policy must be preserved")
					}
				}
				dns := cfg["dns"].(map[string]any)
				if dns["final"] != wantDNS || dns["servers"].([]any)[0].(map[string]any)["detour"] != "vpn-direct" {
					t.Fatal("remote DNS must traverse the ISP chain while preserving the DNS split mode")
				}
				dnsRules := dns["rules"].([]any)
				if dnsRules[0].(map[string]any)["server"] != "dns-vpn" || dnsRules[1].(map[string]any)["server"] != "dns-vpn" {
					t.Fatal("Claude DNS must precede domestic DNS exceptions")
				}
				for _, raw := range rules {
					if raw.(map[string]any)["outbound"] == "vpn-transport" {
						t.Fatal("application traffic must never bypass ISP through the transport outbound")
					}
				}
				opts.ISPProxy = nil
				ordinaryData, err := BuildSingBoxConfig(opts)
				if err != nil {
					t.Fatal(err)
				}
				var ordinary map[string]any
				if err := json.Unmarshal(ordinaryData, &ordinary); err != nil {
					t.Fatal(err)
				}
				// ISP 链路是 TCP-only 的 SOCKS5，所以“白名单方向”的 UDP/443 会被
				// 提前拒绝，让应用直接走 TCP。这是 ISP 链路唯一允许的路由差异：
				// 把这两条剥掉之后必须和普通链路逐字段相同。
				wantScoped := 0
				if mode == "domestic_direct" && split {
					wantScoped = 2
				}
				ispRules := route["rules"].([]any)
				strippedISP, scoped := withoutScopedQUICRejects(ispRules)
				if scoped != wantScoped {
					t.Fatalf("ISP scoped UDP/443 rejects = %d, want %d", scoped, wantScoped)
				}
				// 白名单以外的流量不受影响：被拒的规则必须带白名单匹配条件。
				for _, raw := range rules {
					rule := raw.(map[string]any)
					if rule["action"] != "reject" || rule["network"] != "udp" || rule["port"] != float64(443) {
						continue
					}
					if _, has := rule["rule_set"]; !has {
						if _, has := rule["domain_suffix"]; !has {
							if _, has := rule["ip_cidr"]; !has {
								continue
							}
						}
					}
					if !slices.Contains([]string{"domestic_direct", "foreign_direct"}, mode) || wantScoped == 0 {
						t.Fatal("a scoped QUIC reject appeared outside domestic-direct ISP mode")
					}
				}
				ordinaryRoute := ordinary["route"].(map[string]any)
				ordinaryRules := ordinaryRoute["rules"].([]any)
				if _, scoped := withoutScopedQUICRejects(ordinaryRules); scoped != 0 {
					t.Fatal("the ordinary channel must not scope-reject QUIC")
				}
				if !reflect.DeepEqual(routeWithRules(route, strippedISP), routeWithRules(ordinaryRoute, ordinaryRules)) {
					t.Fatal("ordinary and ISP channels must use identical route and DNS rules")
				}
				if !reflect.DeepEqual(cfg["dns"], ordinary["dns"]) {
					t.Fatal("ordinary and ISP channels must use identical DNS rules")
				}
			})
		}
	}
}

// withoutScopedQUICRejects 去掉“只对白名单方向生效”的 UDP/443 拒绝规则，返回
// 剩余规则和被去掉的条数。整条“全部 UDP/443 拒绝”没有白名单匹配条件，不算在内。
func withoutScopedQUICRejects(rules []any) ([]any, int) {
	rest := make([]any, 0, len(rules))
	found := 0
	for _, raw := range rules {
		rule := raw.(map[string]any)
		if rule["action"] == "reject" && rule["network"] == "udp" && rule["port"] == float64(443) {
			scoped := false
			for _, key := range []string{"rule_set", "domain_suffix", "ip_cidr"} {
				if _, has := rule[key]; has {
					scoped = true
				}
			}
			if scoped {
				found++
				continue
			}
		}
		rest = append(rest, raw)
	}
	return rest, found
}

// routeWithRules 复用 route 的其余字段，只替换 rules，便于逐字段比较。
func routeWithRules(route map[string]any, rules []any) map[string]any {
	copied := make(map[string]any, len(route))
	for key, value := range route {
		copied[key] = value
	}
	copied["rules"] = rules
	return copied
}

func TestISPProxyRejectsInvalidCredentialsWithoutChangingSession(t *testing.T) {
	proxy := testISPProxy()
	s := New(Options{ISPProxy: proxy})
	proxy.Password = "changed-after-construction"
	if s.opts.ISPProxy.Password != "isolated-password" {
		t.Fatal("session retained caller-owned ISP options")
	}
	for _, invalid := range []*ISPProxyOptions{
		{Server: "192.0.2.10", Port: 443},
		{Server: "192.0.2.10", Port: 0, Username: "dummy", Password: "dummy"},
		{Server: "192.0.2.10", Port: 443, Username: strings.Repeat("x", 256), Password: "dummy"},
	} {
		if err := s.SetISPProxy(invalid); err == nil {
			t.Fatal("invalid ISP configuration was accepted")
		}
		if s.opts.ISPProxy.Password != "isolated-password" {
			t.Fatal("invalid ISP settings changed the active options")
		}
		opts := testISPConfigOptions("domestic_direct", true)
		opts.ISPProxy = invalid
		if data, err := BuildSingBoxConfig(opts); err == nil || data != nil {
			t.Fatal("invalid ISP configuration generated an alternative route")
		}
	}
	if err := s.SetISPProxy(nil); err != nil || s.opts.ISPProxy != nil {
		t.Fatal("explicitly disabling ISP did not restore ordinary session options")
	}
}

func TestISPLogsRedactCredentials(t *testing.T) {
	proxy := testISPProxy()
	line := "authentication failed for " + proxy.Username + " password=" + proxy.Password
	redacted := redactISPLog(line, proxy)
	if strings.Contains(redacted, proxy.Username) || strings.Contains(redacted, proxy.Password) {
		t.Fatal("ISP credentials leaked into logs")
	}
	if redactISPLog(line, nil) != line {
		t.Fatal("ordinary sing-box logs must retain their existing behavior")
	}
}

func TestISPLogsRedactShortUsernameOnlyAsField(t *testing.T) {
	proxy := testISPProxy()
	proxy.Username = "ab"
	line := "inbound/tun: table abc user=ab, failed for ab: 2 tabs"
	got := redactISPLog(line, proxy)
	want := "inbound/tun: table abc user=[redacted], failed for [redacted]: 2 tabs"
	if got != want {
		t.Fatalf("redactISPLog() = %q, want %q", got, want)
	}
	if !strings.Contains(redactISPLog("x "+proxy.Password+" y", proxy), "[redacted]") {
		t.Fatal("password must always be redacted")
	}
}

func TestSingBoxISPUsesStdinWithoutWritingCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sing-box-tun.json")
	opts := testISPConfigOptions("domestic_direct", true)
	data, err := BuildSingBoxConfig(opts)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Options{SingBoxPath: "sing-box.exe", DataDir: dir, ISPProxy: opts.ISPProxy})
	cmd, err := s.prepareSingBoxCommand(path, data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cmd.Args[1:], []string{"run", "--config", "stdin", "--directory", dir}) {
		t.Fatal("ISP must use stdin and this installation's cleanup marker")
	}
	for _, secret := range []string{opts.ISPProxy.Username, opts.ISPProxy.Password} {
		if strings.Contains(strings.Join(cmd.Args, " "), secret) {
			t.Fatal("ISP credentials leaked into command line")
		}
	}
	input, err := io.ReadAll(cmd.Stdin)
	if err != nil || !bytes.Equal(input, data) {
		t.Fatal("stdin lost ISP configuration")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("sensitive ISP configuration was written to disk")
	}
	s.scriptPath = filepath.Join(dir, "openconnect-lite.js")
	needles := s.staleBackendNeedles()
	if !slices.Contains(needles, dir) || slices.Contains(needles, "stdin") || slices.Contains(needles, defaultInterfaceName) {
		t.Fatalf("ISP cleanup must identify this installation without generic process markers: %v", needles)
	}
	if err := s.SetISPProxy(nil); err != nil {
		t.Fatal(err)
	}
	ordinary := []byte(`{"outbounds":[]}`)
	cmd, err = s.prepareSingBoxCommand(path, ordinary)
	if err != nil || cmd.Stdin != nil {
		t.Fatal("ordinary configuration changed its existing file transport")
	}
	written, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(written, ordinary) {
		t.Fatal("ordinary configuration file was not preserved")
	}
}

func TestPackagedSingBoxAcceptsISPConfigsFromStdin(t *testing.T) {
	executable := strings.TrimSpace(os.Getenv("ANYCONNECT_PACKAGED_SINGBOX"))
	if executable == "" {
		t.Skip("set ANYCONNECT_PACKAGED_SINGBOX to check the bundled runtime without starting a TUN")
	}
	for _, mode := range []string{"domestic_direct", "foreign_direct"} {
		for _, split := range []bool{true, false} {
			data, err := BuildSingBoxConfig(testISPConfigOptions(mode, split))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			cmd := exec.CommandContext(ctx, executable, "check", "--config", "stdin")
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
			cmd.Stdin = bytes.NewReader(data)
			output, err := cmd.CombinedOutput()
			cancel()
			if err != nil {
				t.Fatalf("ISP configuration rejected for %s split=%v: %v\n%s", mode, split, err, output)
			}
		}
	}
}
