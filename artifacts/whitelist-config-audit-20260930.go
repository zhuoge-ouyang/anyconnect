// Run with go run: config.Save writes next to the temporary Go executable.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/tun"
)

func main() {
	exe, err := os.Executable()
	must(err)
	rel, err := filepath.Rel(os.TempDir(), exe)
	must(err)
	if filepath.IsAbs(rel) || len(rel) < 3 || rel[:3] == "..\\" {
		panic("run through go run; refuse to write outside the temporary directory")
	}
	cfg := config.DefaultConfig()
	if !cfg.AddForeignDomain("https://www.audit.example/path") {
		panic("domain was not added")
	}
	if !cfg.AddForeignCIDR("203.0.113.9") {
		panic("IP was not added")
	}
	must(cfg.Save())
	loaded, err := config.Load()
	must(err)
	data, err := tun.BuildSingBoxConfig(tun.ConfigOptions{
		LocalInterface: "AuditLocal", VPNInterface: "AuditVPN",
		SplitMode: loaded.SplitMode, SplitEnabled: loaded.SplitTunnelEnabled,
		ForeignDomains: loaded.ForeignDomains, ForeignCIDRs: loaded.ForeignCIDRs,
	})
	must(err)
	var generated struct {
		DNS struct {
			Rules []struct {
				Domains []string `json:"domain_suffix"`
				Server  string   `json:"server"`
			}
		} `json:"dns"`
		Route struct {
			Final string `json:"final"`
			Rules []struct {
				Domains  []string `json:"domain_suffix"`
				CIDRs    []string `json:"ip_cidr"`
				Outbound string   `json:"outbound"`
			}
		} `json:"route"`
	}
	must(json.Unmarshal(data, &generated))
	domain, ip, dns := false, false, false
	for _, rule := range generated.Route.Rules {
		for _, value := range rule.Domains {
			domain = domain || value == "www.audit.example" && rule.Outbound == "vpn-direct"
		}
		for _, value := range rule.CIDRs {
			ip = ip || value == "203.0.113.9/32" && rule.Outbound == "vpn-direct"
		}
	}
	for _, rule := range generated.DNS.Rules {
		for _, value := range rule.Domains {
			dns = dns || value == "www.audit.example" && rule.Server == "dns-vpn"
		}
	}
	if !domain || !ip || !dns || generated.Route.Final != "direct-local" {
		panic("saved whitelist did not reach generated routing and DNS rules")
	}
	fmt.Println("PASS: add URL/IP -> Save -> Load -> domestic_direct route and DNS rules; URL preserves www host")
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
