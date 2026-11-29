package config

import (
	"fmt"
	"net"
	"strings"
)

const DefaultISPCredentialTarget = "AnyConnectSplitTunnel/ISPProxy"

// ISPProxyConfig stores only the endpoint and credential reference, never secrets.
type ISPProxyConfig struct {
	Enabled          bool   `yaml:"enabled"`
	Server           string `yaml:"server"`
	Port             int    `yaml:"port"`
	Protocol         string `yaml:"protocol"`
	CredentialTarget string `yaml:"credential_target"`
}

func defaultISPProxyConfig() ISPProxyConfig {
	return ISPProxyConfig{Protocol: "socks5", CredentialTarget: DefaultISPCredentialTarget}
}

func (c *ISPProxyConfig) normalize() {
	c.Server = strings.TrimSpace(c.Server)
	c.Protocol = strings.ToLower(strings.TrimSpace(c.Protocol))
	if c.Protocol == "" {
		c.Protocol = "socks5"
	}
	c.CredentialTarget = strings.TrimSpace(c.CredentialTarget)
	if c.CredentialTarget == "" {
		c.CredentialTarget = DefaultISPCredentialTarget
	}
}

func (c ISPProxyConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	if strings.ToLower(strings.TrimSpace(c.Protocol)) != "socks5" {
		return fmt.Errorf("ISP 代理仅支持 SOCKS5 协议")
	}
	server := strings.TrimSpace(c.Server)
	if server == "" || strings.ContainsAny(server, " \t\r\n/?#@") || (strings.Contains(server, ":") && net.ParseIP(server) == nil) {
		return fmt.Errorf("ISP 代理服务器必须是单独的 IP 或主机名")
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("ISP 代理端口必须在 1 到 65535 之间")
	}
	if strings.TrimSpace(c.CredentialTarget) == "" {
		return fmt.Errorf("ISP 代理缺少 Windows 凭据引用")
	}
	return nil
}
