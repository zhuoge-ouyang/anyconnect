package main

import (
	"fmt"
	"strings"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/tun"
	"github.com/user/anyconnect-split/internal/ui"
)

type ispCredentialReader func(target string) (username, password string, err error)

// The ISP flag belongs to a selectable site. Configuring credentials alone must
// never change the egress used by any of the ordinary VPN sites.
func ispProxyOptionsForSite(cfg *config.Config, site ui.Site, read ispCredentialReader) (*tun.ISPProxyOptions, error) {
	var selected *config.VPNSite
	for i := range cfg.VPNSites {
		if cfg.VPNSites[i].Name == site.Name {
			selected = &cfg.VPNSites[i]
			break
		}
	}
	if selected == nil || !selected.ISPProxy {
		return nil, nil
	}
	if selected.Server != site.Server {
		return nil, fmt.Errorf("ISP 通道配置已变化，请重新选择站点")
	}
	if !cfg.ISPProxy.Enabled {
		return nil, fmt.Errorf("所选 ISP 通道尚未启用，请检查 ISP 配置")
	}
	if err := cfg.ISPProxy.Validate(); err != nil {
		return nil, err
	}
	if cfg.TrafficBackend == config.TrafficBackendCiscoStatic {
		return nil, fmt.Errorf("ISP 通道需要 OpenConnect TUN 后端，不能使用 Cisco 静态路由后端")
	}
	username, password, err := read(cfg.ISPProxy.CredentialTarget)
	if err != nil || strings.TrimSpace(username) == "" || password == "" {
		// Do not include provider errors or credential contents in UI/log output.
		return nil, fmt.Errorf("无法读取 ISP 独立凭据，请重新配置 ISP 用户名和密码")
	}
	return &tun.ISPProxyOptions{
		Server: cfg.ISPProxy.Server, Port: cfg.ISPProxy.Port,
		Username: username, Password: password,
	}, nil
}
