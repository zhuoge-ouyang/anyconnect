package tun

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefreshWhitelistFilesKeepsBackendAndConfiguration(t *testing.T) {
	for _, proxy := range []*ISPProxyOptions{nil, testISPProxy()} {
		s := New(Options{DataDir: t.TempDir(), SplitMode: "domestic_direct", ISPProxy: proxy})
		s.localInterfaceName, s.vpnInterfaceName = "fixture-local", "fixture-vpn"
		s.openConnectCmd, s.singBoxCmd = &exec.Cmd{}, &exec.Cmd{}
		originalVPN, originalTUN := s.openConnectCmd, s.singBoxCmd
		opts := s.singBoxConfigOptions(nil, []string{"198.51.100.1/32"}, true)
		data, err := BuildSingBoxConfig(opts)
		if err != nil {
			t.Fatal(err)
		}
		s.lastSingBoxConfigHash = sha256.Sum256(data)
		for n := 0; n < 5; n++ {
			domain := fmt.Sprintf("added-%d.example", n)
			s.SetForeignWhitelist([]string{domain}, []string{"203.0.113.0/24"})
			s.SetDirectWhitelist([]string{"direct.example"})
			if err := s.Refresh(context.Background(), []string{"192.0.2.0/24"}, opts.ProtectedCIDRs, true); err != nil {
				t.Fatal(err)
			}
			if s.openConnectCmd != originalVPN || s.singBoxCmd != originalTUN {
				t.Fatal("whitelist refresh replaced a backend process")
			}
			stored, err := os.ReadFile(filepath.Join(s.opts.DataDir, "rules", foreignDomainRuleSet+".json"))
			if err != nil || !strings.Contains(string(stored), domain) {
				t.Fatalf("updated rule file missing: %s %v", stored, err)
			}
			if proxy != nil && (strings.Contains(string(stored), proxy.Password) || strings.Contains(string(stored), proxy.Username)) {
				t.Fatal("rule file contains ISP credentials")
			}
		}
		if _, err := os.Stat(filepath.Join(s.opts.DataDir, "sing-box-tun.json")); !os.IsNotExist(err) {
			t.Fatal("hot refresh rewrote the sing-box configuration")
		}
		previous, _ := os.ReadFile(filepath.Join(s.opts.DataDir, "rules", directCIDRRuleSet+".json"))
		if err := s.Refresh(context.Background(), []string{"invalid-cidr"}, opts.ProtectedCIDRs, true); err == nil {
			t.Fatal("invalid CIDR was accepted")
		}
		after, _ := os.ReadFile(filepath.Join(s.opts.DataDir, "rules", directCIDRRuleSet+".json"))
		if string(previous) != string(after) || s.singBoxCmd != originalTUN {
			t.Fatal("invalid refresh changed active rules or backend")
		}
	}
}

func TestRuleFileConfigChangesOnlyForBackendSettings(t *testing.T) {
	opts := ConfigOptions{RuleSetDir: t.TempDir(), LocalInterface: "local", VPNInterface: "vpn", SplitEnabled: true, SplitMode: "domestic_direct"}
	before, err := BuildSingBoxConfig(opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.ForeignDomains, opts.ForeignCIDRs = []string{"new.example"}, []string{"203.0.113.0/24"}
	opts.DirectDomains, opts.DirectCIDRs = []string{"local.example"}, []string{"192.0.2.0/24"}
	after, err := BuildSingBoxConfig(opts)
	if err != nil || string(before) != string(after) {
		t.Fatal("whitelist contents changed fixed configuration")
	}
	for _, change := range []func(*ConfigOptions){
		func(o *ConfigOptions) { o.SplitMode = "foreign_direct" },
		func(o *ConfigOptions) { o.SplitEnabled = false },
		func(o *ConfigOptions) { o.LocalInterface = "changed-local" },
		func(o *ConfigOptions) { o.VPNInterface = "changed-vpn" },
		func(o *ConfigOptions) { o.ISPProxy = testISPProxy() },
		func(o *ConfigOptions) { o.ProtectedCIDRs = []string{"198.51.100.1/32"} },
	} {
		changed := opts
		change(&changed)
		data, err := BuildSingBoxConfig(changed)
		if err != nil || string(data) == string(before) {
			t.Fatal("backend setting failed to require a restart")
		}
	}
	var cfg map[string]any
	if err := json.Unmarshal(before, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["inbounds"].([]any)[0].(map[string]any)["sniff"] != nil || cfg["inbounds"].([]any)[0].(map[string]any)["sniff_override_destination"] != nil {
		t.Fatal("deprecated sniff fields remain")
	}
	if cfg["route"].(map[string]any)["rules"].([]any)[0].(map[string]any)["action"] != "sniff" {
		t.Fatal("sniff must happen before DNS and destination routing")
	}
}

func TestPackagedSingBoxAcceptsRuleFileConfigs(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("ANYCONNECT_PACKAGED_SINGBOX"))
	if binary == "" {
		t.Skip("set ANYCONNECT_PACKAGED_SINGBOX for packaged configuration checks")
	}
	for _, mode := range []string{"domestic_direct", "foreign_direct"} {
		for _, split := range []bool{false, true} {
			for _, proxy := range []*ISPProxyOptions{nil, testISPProxy()} {
				name := "domestic-direct"
				if mode == "foreign_direct" {
					name = "VPN-preferred"
				}
				if !split {
					name += "-full-tunnel"
				}
				if proxy != nil {
					name += "-isp"
				}
				t.Run(name, func(t *testing.T) {
					opts := ConfigOptions{RuleSetDir: filepath.Join(t.TempDir(), "rules"), LocalInterface: "ConfigCheckLocal", VPNInterface: "ConfigCheckVPN", SplitMode: mode, SplitEnabled: split, ISPProxy: proxy}
					files, err := buildRuleSetFiles(opts.RuleSetDir, opts)
					if err != nil {
						t.Fatal(err)
					}
					if err := writeRuleSetFiles(files); err != nil {
						t.Fatal(err)
					}
					data, err := BuildSingBoxConfig(opts)
					if err != nil {
						t.Fatal(err)
					}
					cmd := exec.Command(binary, "check", "-c", "stdin")
					cmd.Stdin = strings.NewReader(string(data))
					if output, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("mode=%s split=%v isp=%v: %v\n%s", mode, split, proxy != nil, err, output)
					}
				})
			}
		}
	}
}
