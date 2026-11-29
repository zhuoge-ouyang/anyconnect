package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/ui"
)

func ispTestConfig() *config.Config {
	cfg := config.DefaultConfig()
	cfg.VPNSites = []config.VPNSite{
		{Name: "ordinary", Server: "https://vpn.example:443"},
		{Name: "ISP channel", Server: "https://vpn.example:443", ISPProxy: true},
	}
	cfg.ISPProxy = config.ISPProxyConfig{Enabled: true, Protocol: "socks5", Server: "192.0.2.10", Port: 1080, CredentialTarget: "test-isp"}
	return cfg
}

func TestISPConfiguredDoesNotChangeOrdinarySite(t *testing.T) {
	cfg := ispTestConfig()
	options, err := ispProxyOptionsForSite(cfg, ui.Site{Name: "ordinary", Server: cfg.VPNSites[0].Server}, func(string) (string, string, error) {
		t.Fatal("ordinary site must not read ISP credentials")
		return "", "", nil
	})
	if err != nil || options != nil {
		t.Fatalf("ordinary site acquired ISP options: %v / %v", options != nil, err)
	}
}

func TestISPSelectedSiteReadsIndependentCredentials(t *testing.T) {
	cfg := ispTestConfig()
	options, err := ispProxyOptionsForSite(cfg, ui.Site{Name: "ISP channel", Server: cfg.VPNSites[1].Server}, func(target string) (string, string, error) {
		if target != "test-isp" {
			t.Fatalf("unexpected credential target: %q", target)
		}
		return "test-user", "test-password", nil
	})
	if err != nil || options == nil || options.Server != "192.0.2.10" || options.Username != "test-user" || options.Password != "test-password" {
		t.Fatalf("selected ISP site did not receive its configured proxy: %v", err)
	}
}

func TestISPSelectedSiteRejectsMissingCredentialsWithoutDisclosure(t *testing.T) {
	cfg := ispTestConfig()
	options, err := ispProxyOptionsForSite(cfg, ui.Site{Name: "ISP channel", Server: cfg.VPNSites[1].Server}, func(string) (string, string, error) {
		return "", "", errors.New("sensitive-provider-detail")
	})
	if options != nil || err == nil || strings.Contains(err.Error(), "sensitive-provider-detail") {
		t.Fatal("missing credentials must fail without disclosing provider details")
	}
}

func TestISPSelectedSiteRejectsUnsupportedOrStaleChannel(t *testing.T) {
	for _, scenario := range []string{"disabled", "static", "stale", "invalid"} {
		t.Run(scenario, func(t *testing.T) {
			cfg := ispTestConfig()
			site := ui.Site{Name: "ISP channel", Server: cfg.VPNSites[1].Server}
			switch scenario {
			case "disabled":
				cfg.ISPProxy.Enabled = false
			case "static":
				cfg.TrafficBackend = config.TrafficBackendCiscoStatic
			case "stale":
				site.Server = "https://other.example:443"
			case "invalid":
				cfg.ISPProxy.Port = 0
			}
			options, err := ispProxyOptionsForSite(cfg, site, func(string) (string, string, error) {
				t.Fatal("invalid ISP channel must not read credentials")
				return "", "", nil
			})
			if options != nil || err == nil {
				t.Fatal("invalid ISP channel was accepted")
			}
		})
	}
}
