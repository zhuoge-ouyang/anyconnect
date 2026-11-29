package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/profilesync"
	"github.com/user/anyconnect-split/internal/ui"
)

// guardianVersion 由 tools/package.ps1 用 -X main.guardianVersion=$Version 注入，
// 与安装器、UI、卸载程序、文件版本资源同源（A4/T1-13）。开发构建显示 0.0.0.0，
// 一眼就能和发布版区分。
var guardianVersion = "0.0.0.0"

func uiSites(current []config.VPNSite) []ui.Site {
	sites := make([]ui.Site, len(current))
	for i, site := range current {
		sites[i] = ui.Site{Name: site.Name, Server: site.Server}
	}
	return sites
}

// Read both explicit, locally installed Cisco profile directories. An invalid
// source aborts the preview; it is never silently ignored or replaced online.
func installedProfilePreview(current []config.VPNSite, programData string) (profilesync.Preview, error) {
	if strings.TrimSpace(programData) == "" || !filepath.IsAbs(programData) {
		return profilesync.Preview{}, fmt.Errorf("无法确定本机 ProgramData 目录，未读取节点配置")
	}
	var profiles []profilesync.Profile
	for _, dir := range []string{
		filepath.Join(programData, "Cisco", "Cisco Secure Client", "VPN", "Profile"),
		filepath.Join(programData, "Cisco", "Cisco AnyConnect Secure Mobility Client", "Profile"),
	} {
		files, err := filepath.Glob(filepath.Join(dir, "*.xml"))
		if err != nil {
			return profilesync.Preview{}, err
		}
		for _, file := range files {
			profile, err := profilesync.Read(file)
			if err != nil {
				return profilesync.Preview{}, fmt.Errorf("无法读取 Cisco 配置 %s：%w", file, err)
			}
			profiles = append(profiles, profile)
		}
	}
	if len(profiles) == 0 {
		return profilesync.Preview{}, fmt.Errorf("未找到本机 Cisco 节点配置。请先由 VPN 服务商提供配置，客户端升级本身不会新增节点")
	}
	return profilesync.Plan(current, profiles)
}

func saveProfileSelection(cfg *config.Config, preview profilesync.Preview, names []string, save func() error) error {
	next, err := profilesync.Apply(cfg.VPNSites, preview, names)
	if err != nil {
		return err
	}
	previous := cfg.VPNSites
	cfg.VPNSites = next
	if err := save(); err != nil {
		cfg.VPNSites = previous
		return fmt.Errorf("节点未保存：%w", err)
	}
	return nil
}

// Tail only the current log file, never directories, configuration or secrets.
func diagnosticLogTail(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("日志不是普通文件")
	}
	const limit int64 = 64 * 1024
	if info.Size() > limit {
		if _, err = f.Seek(info.Size()-limit, io.SeekStart); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", err
	}
	text := string(data)
	if info.Size() > limit { // Drop a partial first line, which may have lost a redaction marker.
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		} else {
			text = "[超长日志行已省略]"
		}
	}
	return text, nil
}
