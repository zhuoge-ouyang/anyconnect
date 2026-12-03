package tun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/monitor"
)

func TestOpenConnectArgsDoNotContainPassword(t *testing.T) {
	args := OpenConnectArgs(
		"https://vpn.example.com:10000",
		"alice",
		`D:\app data\openconnect-lite.js`,
	)
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "secret") {
		t.Fatal("OpenConnectArgs() should not include password")
	}
	if !strings.Contains(joined, "--passwd-on-stdin") {
		t.Fatalf("OpenConnectArgs() = %q, want --passwd-on-stdin", joined)
	}
	if !strings.Contains(joined, "--non-inter") {
		t.Fatalf("OpenConnectArgs() = %q, want --non-inter so extra server prompts fail fast instead of blocking on stdin", joined)
	}
	if strings.Contains(joined, "--script-tun") {
		t.Fatalf("OpenConnectArgs() = %q, should use native OpenConnect adapter mode", joined)
	}
	if !strings.Contains(joined, `D:\app data\openconnect-lite.js`) {
		t.Fatalf("OpenConnectArgs() script = %q, want generated lightweight script", joined)
	}
}

func TestSessionOpenConnectArgsEnableVerboseOnlyForDebug(t *testing.T) {
	start := StartOptions{
		Server:   "https://vpn.example.com:10000",
		Username: "alice",
		Password: "test-password-not-in-arguments",
	}
	scriptPath := `D:\app data\openconnect-lite.js`
	baseArgs := OpenConnectArgs(start.Server, start.Username, scriptPath)
	for _, tc := range []struct {
		level       string
		wantVerbose bool
	}{
		{level: ""},
		{level: "info"},
		{level: "warn"},
		{level: "error"},
		{level: "fatal"},
		{level: "panic"},
		{level: "unsupported"},
		{level: "debug", wantVerbose: true},
		{level: "trace", wantVerbose: true},
		{level: " DEBUG ", wantVerbose: true},
	} {
		t.Run(tc.level, func(t *testing.T) {
			s := New(Options{SingBoxLogLevel: tc.level})
			s.scriptPath = scriptPath
			args := s.openConnectArgs(start)
			wantArgs := append([]string(nil), baseArgs...)
			if tc.wantVerbose {
				wantArgs = append([]string{"--verbose"}, wantArgs...)
			}
			if !slices.Equal(args, wantArgs) {
				t.Fatalf("OpenConnect args = %v, want %v", args, wantArgs)
			}
			for _, arg := range args {
				if arg == "--dump-http-traffic" || strings.Contains(arg, start.Password) {
					t.Fatalf("OpenConnect args contain sensitive output option or password: %q", arg)
				}
			}
		})
	}
}

func TestBuildSingBoxConfigSplitRules(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		InterfaceName:  "AnyConnectSplitTun",
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		DirectCIDRs:    []string{"1.0.1.0/24", "1.0.1.0/24", "114.16.0.0/12"},
		DirectDomains:  []string{"baidu.com", "baidu.com"},
		SplitEnabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	routeCfg := cfg["route"].(map[string]any)
	if routeCfg["final"] != "vpn-direct" {
		t.Fatalf("route.final = %v, want vpn-direct", routeCfg["final"])
	}
	rules := routeCfg["rules"].([]any)
	if len(rules) != 8 {
		t.Fatalf("len(rules) = %d, want DNS, private, shared Claude, cidr, domain and UDP/443 rules", len(rules))
	}
	// Sniff first, then hijack recognized DNS before other routing.
	dnsRule := rules[1].(map[string]any)
	if dnsRule["action"] != "hijack-dns" {
		t.Fatalf("rules[1].action = %v, want hijack-dns", dnsRule["action"])
	}
	cidrRule := rules[5].(map[string]any)
	cidrs := cidrRule["ip_cidr"].([]any)
	if len(cidrs) != 2 {
		t.Fatalf("len(ip_cidr) = %d, want deduped 2", len(cidrs))
	}
	domainRule := rules[6].(map[string]any)
	domains := domainRule["domain_suffix"].([]any)
	if len(domains) != 1 {
		t.Fatalf("len(domain_suffix) = %d, want deduped 1", len(domains))
	}
	udp443Rule := rules[7].(map[string]any)
	if udp443Rule["network"] != "udp" || udp443Rule["port"] != float64(443) || udp443Rule["action"] != "reject" {
		t.Fatalf("rules[7] = %v, want UDP/443 reject rule", udp443Rule)
	}
}

func TestBuildSingBoxConfigDefaultsToWarnLogLevel(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		SplitEnabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	logCfg := cfg["log"].(map[string]any)
	if logCfg["level"] != "warn" {
		t.Fatalf("log.level = %v, want warn", logCfg["level"])
	}
}

func TestBuildSingBoxConfigHonorsSupportedLogLevel(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		LogLevel:       "error",
		SplitEnabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	logCfg := cfg["log"].(map[string]any)
	if logCfg["level"] != "error" {
		t.Fatalf("log.level = %v, want error", logCfg["level"])
	}
}

func TestBuildSingBoxConfigDNSSplit(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		DirectDomains:  []string{".cn", ".com.cn", "baidu.com"},
		SplitEnabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	dnsCfg, ok := cfg["dns"].(map[string]any)
	if !ok {
		t.Fatal("dns section missing")
	}
	if dnsCfg["final"] != "dns-vpn" {
		t.Fatalf("dns.final = %v, want dns-vpn", dnsCfg["final"])
	}
	// 默认解析器是 dns-vpn 时全局策略也降成 ipv4_only：没有命中规则的查询
	// 只会走 final 服务器，那条路径不看服务器自己的 strategy。
	if dnsCfg["strategy"] != "ipv4_only" {
		t.Fatalf("dns.strategy = %v, want ipv4_only when dns-vpn is the default resolver", dnsCfg["strategy"])
	}
	servers := dnsCfg["servers"].([]any)
	if len(servers) != 2 {
		t.Fatalf("len(dns.servers) = %d, want 2", len(servers))
	}
	vpnSrv := servers[0].(map[string]any)
	if vpnSrv["tag"] != "dns-vpn" || vpnSrv["type"] != "tls" || vpnSrv["server"] != "8.8.8.8" || vpnSrv["detour"] != "vpn-direct" {
		t.Fatalf("dns-vpn server = %v, unexpected", vpnSrv)
	}
	if vpnSrv["address"] != nil || vpnSrv["strategy"] != nil {
		t.Fatal("new DNS server format must not use legacy address or strategy fields")
	}
	localSrv := servers[1].(map[string]any)
	if localSrv["tag"] != "dns-local" || localSrv["type"] != "https" || localSrv["server"] != "223.5.5.5" || localSrv["detour"] != "direct-local" {
		t.Fatalf("dns-local server = %v, unexpected", localSrv)
	}
	// Check DNS rules strip leading dots
	dnsRules := dnsCfg["rules"].([]any)
	if len(dnsRules) != 3 {
		t.Fatalf("len(dns.rules) = %d, want shared Claude rules and domestic DNS split rule", len(dnsRules))
	}
	rule0 := dnsRules[2].(map[string]any)
	suffixes := rule0["domain_suffix"].([]any)
	for _, s := range suffixes {
		if strings.HasPrefix(s.(string), ".") {
			t.Fatalf("dns rule domain_suffix %q should not have leading dot", s)
		}
	}
	if rule0["server"] != "dns-local" {
		t.Fatalf("dns rule server = %v, want dns-local", rule0["server"])
	}
}

func TestBuildSingBoxConfigDNSFullTunnel(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		DirectDomains:  []string{"cn", "com.cn"},
		SplitEnabled:   false,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	dnsCfg := cfg["dns"].(map[string]any)
	if dnsCfg["final"] != "dns-vpn" {
		t.Fatalf("dns.final = %v, want dns-vpn", dnsCfg["final"])
	}
	// Full tunnel mode retains only common Claude rules, all using remote DNS.
	if rules := dnsCfg["rules"].([]any); len(rules) != 2 {
		t.Fatal("full tunnel mode must omit domestic DNS exceptions")
	}
}

func TestBuildSingBoxConfigFullTunnelOmitsCNRules(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		DirectCIDRs:    []string{"1.0.1.0/24"},
		SplitEnabled:   false,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	routeCfg := cfg["route"].(map[string]any)
	rules := routeCfg["rules"].([]any)
	if len(rules) != 6 {
		t.Fatalf("len(rules) = %d, want DNS, private, common Claude and UDP/443 rules in full tunnel mode", len(rules))
	}
	// Sniff first, then hijack recognized DNS before other routing.
	dnsRule := rules[1].(map[string]any)
	if dnsRule["action"] != "hijack-dns" {
		t.Fatalf("rules[1].action = %v, want hijack-dns", dnsRule["action"])
	}
	// Verify DNS section exists even in full tunnel mode
	if _, ok := cfg["dns"]; !ok {
		t.Fatal("dns section missing in full tunnel config")
	}
	udp443Rule := rules[5].(map[string]any)
	if udp443Rule["network"] != "udp" || udp443Rule["port"] != float64(443) || udp443Rule["action"] != "reject" {
		t.Fatalf("rules[5] = %v, want UDP/443 reject rule", udp443Rule)
	}
}

func TestBuildSingBoxConfigDomesticDirectFullTunnelUsesVPN(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		ForeignDomains: []string{"chatgpt.com"},
		SplitMode:      "domestic_direct",
		SplitEnabled:   false,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	routeCfg := cfg["route"].(map[string]any)
	if routeCfg["final"] != "vpn-direct" {
		t.Fatalf("route.final = %v, want vpn-direct when split tunneling is disabled", routeCfg["final"])
	}
	dnsCfg := cfg["dns"].(map[string]any)
	if dnsCfg["final"] != "dns-vpn" {
		t.Fatalf("dns.final = %v, want dns-vpn when split tunneling is disabled", dnsCfg["final"])
	}
	if dnsCfg["strategy"] != "ipv4_only" {
		t.Fatalf("dns.strategy = %v, want ipv4_only when the default resolver is VPN-side", dnsCfg["strategy"])
	}
	if rules := dnsCfg["rules"].([]any); len(rules) != 2 {
		t.Fatal("full tunnel mode must only retain common Claude DNS rules")
	}
}

func TestBuildSingBoxConfigVPNPreferredSuppressesIPv6DNS(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		DirectDomains:  []string{"baidu.com"},
		SplitMode:      "foreign_direct",
		SplitEnabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	dnsCfg := cfg["dns"].(map[string]any)
	if dnsCfg["final"] != "dns-vpn" {
		t.Fatalf("dns.final = %v, want dns-vpn for VPN-preferred mode", dnsCfg["final"])
	}
	// 没有命中规则的查询走 final 服务器，这条路径只看 dns.strategy。
	if dnsCfg["strategy"] != "ipv4_only" {
		t.Fatalf("dns.strategy = %v, want ipv4_only so unmatched lookups cannot return IPv6", dnsCfg["strategy"])
	}
	servers := dnsCfg["servers"].([]any)
	for _, raw := range dnsCfg["rules"].([]any) {
		rule := raw.(map[string]any)
		if rule["server"] == "dns-vpn" && rule["strategy"] != "ipv4_only" {
			t.Fatalf("VPN DNS action must keep ipv4_only: %v", rule)
		}
	}
	if got := servers[1].(map[string]any)["strategy"]; got != nil {
		t.Fatalf("dns-local strategy = %v, want it untouched so domestic IPv6 keeps working", got)
	}
}

func TestBuildSingBoxConfigDomesticDirectDefaultsToDirect(t *testing.T) {
	data, err := BuildSingBoxConfig(ConfigOptions{
		LocalInterface: "Wi-Fi",
		VPNInterface:   "OpenConnect",
		ForeignCIDRs:   []string{"1.2.3.0/24", "1.2.3.0/24"},
		ForeignDomains: []string{"openai.com", "openai.com"},
		SplitMode:      "domestic_direct",
		SplitEnabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	routeCfg := cfg["route"].(map[string]any)
	// domestic_direct: default traffic is direct, only foreign whitelist via VPN.
	if routeCfg["final"] != "direct-local" {
		t.Fatalf("route.final = %v, want direct-local", routeCfg["final"])
	}
	rules := routeCfg["rules"].([]any)
	if len(rules) != 7 {
		t.Fatalf("len(rules) = %d, want DNS, private, common Claude and foreign whitelist rules", len(rules))
	}
	// Foreign CIDR rule must route to vpn-direct.
	cidrRule := rules[5].(map[string]any)
	if cidrRule["outbound"] != "vpn-direct" {
		t.Fatalf("foreign cidr outbound = %v, want vpn-direct", cidrRule["outbound"])
	}
	cidrs := cidrRule["ip_cidr"].([]any)
	if len(cidrs) != 1 {
		t.Fatalf("len(ip_cidr) = %d, want deduped 1", len(cidrs))
	}
	// Foreign domain rule must route to vpn-direct.
	domainRule := rules[6].(map[string]any)
	if domainRule["outbound"] != "vpn-direct" {
		t.Fatalf("foreign domain outbound = %v, want vpn-direct", domainRule["outbound"])
	}
	// DNS final should be dns-local (default direct), foreign domains via dns-vpn.
	dnsCfg := cfg["dns"].(map[string]any)
	if dnsCfg["final"] != "dns-local" {
		t.Fatalf("dns.final = %v, want dns-local", dnsCfg["final"])
	}
	// IPv4-only TUN with strict_route blocks IPv6 outbound; keep DNS ipv4_only.
	if dnsCfg["strategy"] != "ipv4_only" {
		t.Fatalf("dns.strategy = %v, want ipv4_only for IPv4-only strict_route TUN", dnsCfg["strategy"])
	}
	dnsRules := dnsCfg["rules"].([]any)
	rule0 := dnsRules[2].(map[string]any)
	if rule0["server"] != "dns-vpn" {
		t.Fatalf("dns rule server = %v, want dns-vpn for foreign domains", rule0["server"])
	}
}

func TestBuildSingBoxConfigQUICRejectOnlyForVPNDefault(t *testing.T) {
	for _, tc := range []struct {
		name         string
		splitMode    string
		splitEnabled bool
		wantReject   bool
	}{
		{name: "domestic direct", splitMode: "domestic_direct", splitEnabled: true},
		{name: "domestic direct full tunnel", splitMode: "domestic_direct", wantReject: true},
		{name: "VPN preferred", splitMode: "foreign_direct", splitEnabled: true, wantReject: true},
		{name: "VPN preferred full tunnel", splitMode: "foreign_direct", wantReject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := BuildSingBoxConfig(ConfigOptions{
				LocalInterface: "Wi-Fi",
				VPNInterface:   "OpenConnect",
				ForeignDomains: []string{"vpn-only.example"},
				ForeignCIDRs:   []string{"203.0.113.0/24"},
				SplitMode:      tc.splitMode,
				SplitEnabled:   tc.splitEnabled,
			})
			if err != nil {
				t.Fatal(err)
			}
			var cfg map[string]any
			if err := json.Unmarshal(data, &cfg); err != nil {
				t.Fatal(err)
			}
			routeCfg := cfg["route"].(map[string]any)
			rules := routeCfg["rules"].([]any)
			gotReject := false
			for _, raw := range rules {
				rule := raw.(map[string]any)
				if rule["action"] == "reject" && rule["network"] == "udp" && rule["port"] == float64(443) {
					gotReject = true
				}
			}
			if gotReject != tc.wantReject {
				t.Fatalf("UDP/443 reject = %v, want %v; default outbound = %v", gotReject, tc.wantReject, routeCfg["final"])
			}
		})
	}
}

func TestPackagedSingBoxAcceptsGeneratedConfigs(t *testing.T) {
	executable := strings.TrimSpace(os.Getenv("ANYCONNECT_PACKAGED_SINGBOX"))
	if executable == "" {
		t.Skip("set ANYCONNECT_PACKAGED_SINGBOX to explicitly validate a packaged sing-box executable")
	}
	if !filepath.IsAbs(executable) || !fileExists(executable) {
		t.Fatal("ANYCONNECT_PACKAGED_SINGBOX must name an existing absolute executable path")
	}
	checkDir := t.TempDir()
	run := func(t *testing.T, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = checkDir
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("packaged sing-box %v: %v\n%s", args, err, output)
		}
		return output
	}
	t.Logf("%s", run(t, "version"))
	for _, variant := range []struct {
		suffix         string
		isp, ruleFiles bool
	}{
		{},
		{suffix: "-isp-dns", isp: true},
		{suffix: "-file-rule-set", ruleFiles: true},
		{suffix: "-isp-dns-file-rule-set", isp: true, ruleFiles: true},
	} {
		for _, tc := range []struct {
			name         string
			splitMode    string
			splitEnabled bool
		}{
			{name: "domestic-direct", splitMode: "domestic_direct", splitEnabled: true},
			{name: "VPN-preferred", splitMode: "foreign_direct", splitEnabled: true},
			{name: "domestic-direct-full-tunnel", splitMode: "domestic_direct"},
			{name: "VPN-preferred-full-tunnel", splitMode: "foreign_direct"},
		} {
			t.Run(tc.name+variant.suffix, func(t *testing.T) {
				opts := ConfigOptions{
					InterfaceName:  "ConfigCheckTun",
					LocalInterface: "ConfigCheckPhysical",
					VPNInterface:   "ConfigCheckVPN",
					DirectCIDRs:    []string{"192.0.2.0/24"},
					ProtectedCIDRs: []string{"198.51.100.1/32"},
					DirectDomains:  []string{"direct.example"},
					ForeignDomains: []string{"vpn-only.example"},
					ForeignCIDRs:   []string{"203.0.113.0/24"},
					SplitMode:      tc.splitMode,
					SplitEnabled:   tc.splitEnabled,
				}
				if variant.isp {
					opts.ISPProxy = testISPProxy()
				}
				if variant.ruleFiles {
					opts.RuleSetDir = filepath.Join(t.TempDir(), "rules")
					files, err := buildRuleSetFiles(opts.RuleSetDir, opts)
					if err != nil {
						t.Fatal(err)
					}
					if err := writeRuleSetFiles(files); err != nil {
						t.Fatal(err)
					}
				}
				data, err := BuildSingBoxConfig(opts)
				if err != nil {
					t.Fatal(err)
				}
				if variant.isp {
					cmd := exec.Command(executable, "check", "-c", "stdin")
					cmd.Stdin = strings.NewReader(string(data))
					if output, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("packaged ISP configuration check failed: %v\n%s", err, output)
					}
					return
				}
				configPath := filepath.Join(checkDir, tc.name+variant.suffix+".json")
				if err := os.WriteFile(configPath, data, 0600); err != nil {
					t.Fatal(err)
				}
				// check validates syntax and constructs components without starting
				// the TUN, installing routes, or connecting to any VPN/DNS server.
				t.Logf("%s", run(t, "check", "-c", configPath))
			})
		}
	}
}

func TestSessionSetSplitModeValidatesAndUpdatesOptions(t *testing.T) {
	s := New(Options{SplitMode: "domestic_direct"})

	if !s.SetSplitMode(" FOREIGN_DIRECT ") {
		t.Fatal("SetSplitMode rejected a supported mode")
	}
	if s.opts.SplitMode != "foreign_direct" {
		t.Fatalf("session split mode = %q, want foreign_direct", s.opts.SplitMode)
	}
	if s.SetSplitMode("invalid") {
		t.Fatal("SetSplitMode accepted an unsupported mode")
	}
	if s.opts.SplitMode != "foreign_direct" {
		t.Fatalf("invalid update changed session split mode to %q", s.opts.SplitMode)
	}
}

func TestDetectExecutableUsesConfiguredPath(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(config.OverrideTrustedExecutableRoots([]string{dir}))
	path := filepath.Join(dir, "openconnect.exe")
	if err := os.WriteFile(path, []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := DetectExecutable(path, "missing.exe"); !strings.EqualFold(got, path) {
		t.Fatalf("DetectExecutable() = %q, want configured path", got)
	}
}

func TestDetectExecutableRejectsUntrustedConfiguredPath(t *testing.T) {
	trusted := t.TempDir()
	t.Cleanup(config.OverrideTrustedExecutableRoots([]string{trusted}))
	path := filepath.Join(t.TempDir(), "anyconnect-test-untrusted.exe")
	if err := os.WriteFile(path, []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := DetectExecutable(path, "anyconnect-test-untrusted.exe"); got != "" {
		t.Fatalf("DetectExecutable() = %q, want untrusted configured path rejected", got)
	}
}

// overrideExecutableDir 让测试决定“安装目录”在哪里，返回恢复函数。
func overrideExecutableDir(dir string) func() {
	previous := executableDir
	executableDir = func() (string, error) { return dir, nil }
	return func() { executableDir = previous }
}

// 安装目录里的随包工具必须优先于 PATH。以前 PATH 排在前面，chocolatey 的
// shim 会先被找到、再被安全策略拒绝，于是每次连接都白刷一行
// "Ignoring ... found on PATH"，真正使用的随包工具却在后面才找到。
func TestDetectExecutablePrefersInstallDirectoryOverPath(t *testing.T) {
	install := t.TempDir()
	pathDir := t.TempDir()
	const exeName = "anyconnect-test-order.exe"
	installed := filepath.Join(install, "tools", exeName)
	if err := os.MkdirAll(filepath.Dir(installed), 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{installed, filepath.Join(pathDir, exeName)} {
		if err := os.WriteFile(path, []byte("fake"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(config.OverrideTrustedExecutableRoots([]string{install}))
	t.Cleanup(overrideExecutableDir(install))
	t.Setenv("PATH", pathDir)

	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(previous) })

	if got := DetectExecutable("", exeName); !strings.EqualFold(got, installed) {
		t.Fatalf("DetectExecutable() = %q, want the bundled %q", got, installed)
	}
	if strings.Contains(logged.String(), "found on PATH") {
		t.Fatalf("bundled tool should be found without a PATH rejection log, got: %s", logged.String())
	}
}

// 安装目录里没有工具时才回退 PATH：受信任的副本照用，不受信任的仍然只记日志。
func TestDetectExecutableFallsBackToPathVariable(t *testing.T) {
	install := t.TempDir()
	pathDir := t.TempDir()
	const exeName = "anyconnect-test-fallback.exe"
	trustedPath := filepath.Join(pathDir, exeName)
	if err := os.WriteFile(trustedPath, []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}
	restoreRoots := config.OverrideTrustedExecutableRoots([]string{install, pathDir})
	t.Cleanup(restoreRoots)
	t.Cleanup(overrideExecutableDir(install))
	t.Setenv("PATH", pathDir)
	if got := DetectExecutable("", exeName); !strings.EqualFold(got, trustedPath) {
		t.Fatalf("DetectExecutable() = %q, want the trusted PATH copy %q", got, trustedPath)
	}

	// 换成只有安装目录受信任：同一个 PATH 副本现在必须被拒绝。
	restoreRoots()
	untrustedDir := t.TempDir()
	untrustedPath := filepath.Join(untrustedDir, exeName)
	if err := os.WriteFile(untrustedPath, []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.OverrideTrustedExecutableRoots([]string{install}))
	t.Setenv("PATH", untrustedDir)
	if got := DetectExecutable("", exeName); got != "" {
		t.Fatalf("DetectExecutable() = %q, want an untrusted PATH copy rejected", got)
	}
}

func TestPresenceReportsDisconnectedWhenChildProcessesExited(t *testing.T) {
	openConnectDone := make(chan error)
	close(openConnectDone)
	singBoxDone := make(chan error)
	close(singBoxDone)
	session := &Session{
		openConnectCmd:  &exec.Cmd{},
		openConnectDone: openConnectDone,
		singBoxCmd:      &exec.Cmd{},
		singBoxDone:     singBoxDone,
	}

	if got := session.Presence(); got != monitor.PresenceDisconnected {
		t.Fatalf("Presence() = %s, want %s", got, monitor.PresenceDisconnected)
	}
}

func TestResolveLocalInterfaceRefreshesStalePersistedIndex(t *testing.T) {
	route, err := monitor.GetDefaultRoute()
	if err != nil {
		t.Skipf("default route unavailable in test environment: %v", err)
	}
	iface, err := net.InterfaceByIndex(route.InterfaceIndex)
	if err != nil || iface == nil {
		t.Skipf("default route interface unavailable in test environment: %v", err)
	}

	session := &Session{opts: Options{
		LocalGateway:        "192.0.2.1",
		LocalInterfaceIndex: 2147483647,
	}}

	got, err := session.resolveLocalInterfaceName()
	if err != nil {
		t.Fatalf("resolveLocalInterfaceName() returned error: %v", err)
	}
	if got != iface.Name {
		t.Fatalf("resolveLocalInterfaceName() = %q, want current default interface %q", got, iface.Name)
	}
	if session.opts.LocalGateway != route.Gateway {
		t.Fatalf("session local gateway = %q, want refreshed gateway %q", session.opts.LocalGateway, route.Gateway)
	}
	if session.opts.LocalInterfaceIndex != route.InterfaceIndex {
		t.Fatalf("session interface index = %d, want refreshed index %d", session.opts.LocalInterfaceIndex, route.InterfaceIndex)
	}
}

func TestPresenceReportsDisconnectedWhenOneBackendDies(t *testing.T) {
	singBoxDone := make(chan error)
	close(singBoxDone)
	session := &Session{
		openConnectCmd: &exec.Cmd{},
		singBoxCmd:     &exec.Cmd{},
		singBoxDone:    singBoxDone,
	}

	if got := session.Presence(); got != monitor.PresenceDisconnected {
		t.Fatalf("Presence() = %s, want %s for a partial TUN backend", got, monitor.PresenceDisconnected)
	}
}

// 认证失败只认服务器的明确拒绝。“Failed to complete authentication”在认证阶段
// 连不上服务器时也会出现，单独出现不能算密码错误。
func TestIsOpenConnectAuthFailureLine(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		// 2026-11-08 真实密码错误输出
		{"Login failed.", true},
		{"User input required in non-interactive mode", true},
		{"Failed to complete authentication", false},
		// 网络类失败：不是认证问题
		{"Failed to connect to host api008620.ciscovnp.com", false},
		{"Failed to open HTTPS connection to api008620.ciscovnp.com", false},
		{"SSL connection failure: The TLS connection was non-properly terminated.", false},
		// 正常登录过程
		{"Please enter your password.", false},
		{"Got CONNECT response: HTTP/1.1 200 CONNECTED", false},
	}
	for _, tc := range cases {
		if got := isOpenConnectAuthFailureLine(tc.line); got != tc.want {
			t.Errorf("isOpenConnectAuthFailureLine(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestWaitForVPNInterfaceReturnsAuthFailureWhenOpenConnectRejectsLogin(t *testing.T) {
	openConnectDone := make(chan error)
	close(openConnectDone)
	session := &Session{
		openConnectCmd:  &exec.Cmd{},
		openConnectDone: openConnectDone,
	}
	session.openConnectAuthFailed.Store(true)

	_, err := session.waitForVPNInterface(context.Background(), "Wi-Fi", time.Second)
	if !errors.Is(err, ErrOpenConnectAuthentication) {
		t.Fatalf("waitForVPNInterface() error = %v, want ErrOpenConnectAuthentication", err)
	}
}

func TestWaitForSingBoxDoesNotAcceptStaleInterfaceWhenProcessExits(t *testing.T) {
	ifaceName := firstInterfaceName(t)
	cmd := exec.Command("cmd", "/C", "exit /B 1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start short-lived command: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		close(done)
	}()

	session := &Session{
		opts:        Options{InterfaceName: ifaceName},
		singBoxCmd:  cmd,
		singBoxDone: done,
	}

	err := session.waitForSingBox(3 * time.Second)
	if err == nil {
		t.Fatal("waitForSingBox() accepted a stale interface while the process exited")
	}
	if !strings.Contains(err.Error(), "exited") {
		t.Fatalf("waitForSingBox() error = %v, want process exit error", err)
	}
}

func TestStaleBackendNeedlesTargetOnlySessionArtifacts(t *testing.T) {
	s := &Session{
		opts: Options{
			DataDir:       `D:\project\anyconnect\bin\data`,
			InterfaceName: "AnyConnectSplitTun",
		},
		scriptPath: `D:\project\anyconnect\bin\data\openconnect-lite.js`,
		configPath: `D:\project\anyconnect\bin\data\sing-box-tun.json`,
	}
	needles := s.staleBackendNeedles()
	for _, want := range []string{s.configPath, s.scriptPath, "AnyConnectSplitTun", s.opts.DataDir} {
		if !slices.Contains(needles, want) {
			t.Fatalf("needles %v missing %q", needles, want)
		}
	}
	// 与原 PowerShell 的 -like '*needle*' 一样不区分大小写。
	ours := `"D:\Project\AnyConnect\bin\tools\sing-box.exe" run -c D:\PROJECT\anyconnect\bin\data\sing-box-tun.json`
	if !commandLineMatchesAny(ours, needles) {
		t.Fatal("this installation's sing-box must match regardless of case")
	}
	other := `"C:\Program Files\other\sing-box.exe" run -c C:\other\config.json`
	if commandLineMatchesAny(other, needles) {
		t.Fatal("another program's sing-box must not match")
	}
	if commandLineMatchesAny(ours, []string{""}) || commandLineMatchesAny(ours, nil) {
		t.Fatal("empty needles must never match everything")
	}
}

// 真实进程：把测试二进制复制成 sing-box.exe 起两个“后台进程”，只有命令行带本安装
// 标记的那个应该被结束；另一个同名进程（别的程序的 sing-box）必须保留。
func TestTerminateStaleBackendProcessesMatchesCommandLine(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "sing-box.exe")
	if err := os.WriteFile(fake, data, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "data", "sing-box-tun.json")
	start := func(args ...string) (*exec.Cmd, chan error) {
		cmd := exec.Command(fake, args...)
		cmd.Env = append(os.Environ(), sleeperEnv+"=1")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return cmd, done
	}
	_, oursDone := start("run", "-c", marker)
	_, otherDone := start("run", "-c", filepath.Join(dir, "elsewhere", "config.json"))
	time.Sleep(300 * time.Millisecond) // 让两个进程都跑起来

	stopped, err := terminateStaleBackendProcesses([]string{strings.ToUpper(marker)})
	if err != nil {
		t.Fatal(err)
	}
	if stopped != 1 {
		t.Fatalf("stopped = %d, want exactly the matching process", stopped)
	}
	select {
	case <-oursDone:
	case <-time.After(3 * time.Second):
		t.Fatal("matching stale backend was not terminated")
	}
	select {
	case <-otherDone:
		t.Fatal("a sing-box.exe without this installation's marker was terminated")
	case <-time.After(300 * time.Millisecond):
	}
}

func firstInterfaceName(t *testing.T) string {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatalf("list interfaces: %v", err)
	}
	for _, iface := range ifaces {
		if strings.TrimSpace(iface.Name) != "" {
			return iface.Name
		}
	}
	t.Fatal("no network interface available for test")
	return ""
}
