package config

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// 旧版本内置的 18 个站点：02/06 与 01、05 与 03、26 与 24 是同一个服务器地址。
var legacyDefaultVPNSites = []VPNSite{
	{Name: "01.国内专线-上海节点", Server: "https://api008621.ciscovnp.com:10000"},
	{Name: "02.国内专线-杭州节点", Server: "https://api008621.ciscovnp.com:10000"},
	{Name: "03.国内专线-深圳节点", Server: "https://api008620.ciscovnp.com:10000"},
	{Name: "04.国内专线-北京节点", Server: "https://api008610.ciscovnp.com:10000"},
	{Name: "05.国内专线-贵州节点", Server: "https://api008620.ciscovnp.com:10000"},
	{Name: "06.国内专线-徐州节点", Server: "https://api008621.ciscovnp.com:10000"},
	{Name: "10.香港地区", Server: "https://api0852.ciscovnp.com:10000"},
	{Name: "11.台湾地区", Server: "https://api0886.ciscovnp.com:10000"},
	{Name: "19.印度尼西亚", Server: "https://api0062.ciscovnp.com:10000"},
	{Name: "20.泰国", Server: "https://api0066.ciscovnp.com:10000"},
	{Name: "21.韩国", Server: "https://api0082.ciscovnp.com:10000"},
	{Name: "22.日本", Server: "https://api0081.ciscovnp.com:10000"},
	{Name: "23.澳大利亚", Server: "https://api0061.ciscovnp.com:10000"},
	{Name: "24.美国", Server: "https://api0001.ciscovnp.com:10000"},
	{Name: "25.英国", Server: "https://api0044.ciscovnp.com:10000"},
	{Name: "26.加拿大", Server: "https://api0001.ciscovnp.com:10000"},
	{Name: "27.土耳其", Server: "https://api0090.ciscovnp.com:10000"},
	{Name: "28.南非", Server: "https://api0027.ciscovnp.com:10000"},
}

func configYAML(t *testing.T, extra string, sites []VPNSite) []byte {
	t.Helper()
	var b strings.Builder
	b.WriteString("split_tunnel_enabled: true\nsplit_mode: domestic_direct\n")
	b.WriteString(extra)
	b.WriteString("vpn_sites:\n")
	for _, site := range sites {
		fmt.Fprintf(&b, "  - name: %q\n    server: %q\n", site.Name, site.Server)
		if site.ISPProxy {
			b.WriteString("    isp_proxy: true\n")
		}
	}
	return []byte(b.String())
}

func TestDefaultVPNSitesHaveOneNamePerEndpoint(t *testing.T) {
	sites := defaultVPNSites()
	for i, a := range sites {
		for _, b := range sites[i+1:] {
			if SameVPNEndpoint(a, b) {
				t.Fatalf("内置站点 %q 和 %q 是同一个服务器入口 %s", a.Name, b.Name, a.Server)
			}
		}
	}
	if len(sites) != 14 {
		t.Fatalf("内置站点有 %d 个，want 14（18 个旧站点去掉 4 个重复入口）", len(sites))
	}
}

// 老用户的配置文件里存着完整的 18 个旧站点，升级后加载要合并成内置的 14 个，并回写文件。
func TestParseConfigRemovesLegacyDuplicateSites(t *testing.T) {
	cfg, needsSave, err := parseConfig("config.yaml", configYAML(t, "preferred_site: \"03.国内专线-深圳节点\"\n", legacyDefaultVPNSites))
	if err != nil {
		t.Fatal(err)
	}
	if !needsSave {
		t.Fatal("合并了重复站点却没有要求回写配置")
	}
	if !reflect.DeepEqual(cfg.VPNSites, defaultVPNSites()) {
		t.Fatalf("合并后的站点 = %+v\nwant %+v", cfg.VPNSites, defaultVPNSites())
	}
	if cfg.PreferredSite != "03.国内专线-深圳节点" {
		t.Fatalf("首选站点没有被删，却被改成了 %q", cfg.PreferredSite)
	}
}

// 首选站点是被合并掉的那条时，改成保留下来的同地址站点，实际连接的服务器不变；
// 不能退回默认站点（那会悄悄换线路）。
func TestParseConfigMovesPreferredSiteToKeptDuplicate(t *testing.T) {
	for _, tt := range []struct{ preferred, want string }{
		{"02.国内专线-杭州节点", "01.国内专线-上海节点"},
		{"06.国内专线-徐州节点", "01.国内专线-上海节点"},
		{"05.国内专线-贵州节点", "03.国内专线-深圳节点"},
		{"26.加拿大", "24.美国"},
		{"杭州", "01.国内专线-上海节点"}, // 旧配置里允许只写名字的一部分
		{"22.日本", "22.日本"},
	} {
		t.Run(tt.preferred, func(t *testing.T) {
			cfg, _, err := parseConfig("config.yaml", configYAML(t, fmt.Sprintf("preferred_site: %q\n", tt.preferred), legacyDefaultVPNSites))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.PreferredSite != tt.want {
				t.Fatalf("PreferredSite = %q, want %q", cfg.PreferredSite, tt.want)
			}
		})
	}
}

// 旧版 Codex 模式实际连的是 codex_preferred_site；它正好是被合并掉的站点时，
// 先迁到 preferred_site，再改成保留的同地址站点。
func TestParseConfigMovesLegacyCodexSiteToKeptDuplicate(t *testing.T) {
	extra := "preferred_site: \"03.国内专线-深圳节点\"\ncodex_mode_active: true\ncodex_preferred_site: \"26.加拿大\"\n"
	cfg, needsSave, err := parseConfig("config.yaml", configYAML(t, extra, legacyDefaultVPNSites))
	if err != nil {
		t.Fatal(err)
	}
	if !needsSave || cfg.PreferredSite != "24.美国" {
		t.Fatalf("needsSave=%v PreferredSite=%q, want true / 24.美国", needsSave, cfg.PreferredSite)
	}
}

func TestDedupeVPNSitesKeepsDistinctEntrances(t *testing.T) {
	sites := []VPNSite{
		{Name: "A", Server: "https://vpn.example:443"},
		{Name: "A 别名", Server: "  HTTPS://VPN.EXAMPLE:443 "},
		{Name: "认证组", Server: "https://vpn.example:443/group"},
		{Name: "ISP", Server: "https://vpn.example:443", ISPProxy: true},
		{Name: "空地址 1", Server: ""},
		{Name: "空地址 2", Server: " "},
		{Name: "B", Server: "https://other.example"},
	}
	cfg := &Config{PreferredSite: "A 别名", VPNSites: append([]VPNSite(nil), sites...)}
	if !cfg.dedupeVPNSites() {
		t.Fatal("dedupeVPNSites() = false, want true")
	}
	want := []VPNSite{sites[0], sites[2], sites[3], sites[4], sites[5], sites[6]}
	if !reflect.DeepEqual(cfg.VPNSites, want) || cfg.PreferredSite != "A" {
		t.Fatalf("VPNSites = %+v PreferredSite = %q\nwant %+v / A", cfg.VPNSites, cfg.PreferredSite, want)
	}
}

// 没有重复站点的配置加载后原样保留，也不因为站点触发回写。
func TestParseConfigLeavesDistinctSitesUntouched(t *testing.T) {
	sites := []VPNSite{
		{Name: "自定义 A", Server: "https://a.example"},
		{Name: "自定义 B", Server: "https://b.example"},
		{Name: "ISP", Server: "https://a.example", ISPProxy: true},
	}
	cfg, needsSave, err := parseConfig("config.yaml", configYAML(t, "preferred_site: \"自定义 B\"\n", sites))
	if err != nil {
		t.Fatal(err)
	}
	if needsSave || !reflect.DeepEqual(cfg.VPNSites, sites) || cfg.PreferredSite != "自定义 B" {
		t.Fatalf("needsSave=%v VPNSites=%+v PreferredSite=%q", needsSave, cfg.VPNSites, cfg.PreferredSite)
	}
}

// 发布模板里的站点必须和内置名单完全一致。直接读原始 YAML，不经过加载时的去重，
// 否则模板里残留重复站点也发现不了。
func TestDistTemplateVPNSitesMatchBuiltInDefaults(t *testing.T) {
	data, err := os.ReadFile(DistDomesticListPath)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		VPNSites []VPNSite `yaml:"vpn_sites"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("发布模板无法解析: %v", err)
	}
	if !reflect.DeepEqual(raw.VPNSites, defaultVPNSites()) {
		t.Fatalf("发布模板的 vpn_sites 与 defaultVPNSites() 不一致:\n%+v\nwant %+v", raw.VPNSites, defaultVPNSites())
	}
}
