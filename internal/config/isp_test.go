package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestISPProxyConfigDefaultsDisabledWithoutSecrets(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ISPProxy.Enabled || cfg.ISPProxy.Server != "" || cfg.ISPProxy.Port != 0 {
		t.Fatal("default ISP proxy must be disabled without a personal endpoint")
	}
	if cfg.ISPProxy.Protocol != "socks5" || cfg.ISPProxy.CredentialTarget != DefaultISPCredentialTarget {
		t.Fatal("default ISP protocol or credential target missing")
	}
	data, err := yaml.Marshal(cfg.ISPProxy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "password") || strings.Contains(string(data), "username") {
		t.Fatal("ISP configuration must only retain a credential reference")
	}
	for _, site := range cfg.VPNSites {
		if site.ISPProxy {
			t.Fatal("ordinary default sites must preserve their original VPN exit")
		}
	}
}

func TestISPChannelFlagRoundTripsWithoutChangingTransportServer(t *testing.T) {
	site := VPNSite{Name: "Isolated ISP channel", Server: "https://vpn.example:10000", ISPProxy: true}
	data, err := yaml.Marshal(site)
	if err != nil {
		t.Fatal(err)
	}
	var decoded VPNSite
	if err := yaml.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded != site {
		t.Fatal("ISP channel must retain its AnyConnect transport and explicit flag")
	}
	site.ISPProxy = false
	data, err = yaml.Marshal(site)
	if err != nil || strings.Contains(string(data), "isp_proxy") {
		t.Fatal("ordinary sites must retain the legacy serialized format")
	}
}

func TestISPProxyConfigValidation(t *testing.T) {
	valid := ISPProxyConfig{Enabled: true, Server: "192.0.2.10", Port: 443, Protocol: "socks5", CredentialTarget: DefaultISPCredentialTarget}
	for _, tc := range []struct {
		name string
		edit func(*ISPProxyConfig)
	}{
		{"missing server", func(c *ISPProxyConfig) { c.Server = "" }},
		{"URL as server", func(c *ISPProxyConfig) { c.Server = "socks5://192.0.2.10" }},
		{"embedded port", func(c *ISPProxyConfig) { c.Server = "proxy.example:443" }},
		{"missing port", func(c *ISPProxyConfig) { c.Port = 0 }},
		{"oversized port", func(c *ISPProxyConfig) { c.Port = 65536 }},
		{"unsupported protocol", func(c *ISPProxyConfig) { c.Protocol = "http" }},
		{"missing target", func(c *ISPProxyConfig) { c.CredentialTarget = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := valid
			tc.edit(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("enabled invalid ISP configuration was accepted")
			}
			cfg.Enabled = false
			if err := cfg.Validate(); err != nil {
				t.Fatal("disabled ISP configuration must preserve the normal connection")
			}
		})
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestISPProxyConfigNormalizePreservesExplicitProtocol(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ISPProxy = ISPProxyConfig{Enabled: true, Server: " proxy.example ", Port: 1080, Protocol: " HTTP "}
	cfg.normalize()
	if cfg.ISPProxy.Server != "proxy.example" || cfg.ISPProxy.Protocol != "http" || cfg.ISPProxy.CredentialTarget != DefaultISPCredentialTarget {
		t.Fatal("ISP config normalization lost its endpoint, protocol, or target")
	}
	if err := cfg.ISPProxy.Validate(); err == nil {
		t.Fatal("unsupported protocol must fail rather than switch to SOCKS5")
	}
}
