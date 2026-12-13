package config

import (
	"flag"
	"os"
	"strings"
	"testing"
)

var updateDistTemplate = flag.Bool("update", false, "用内置名单重写 configs/config.dist.yaml 的生成段")

// 发布模板里的两段名单必须和代码一致。改名单时忘了同步模板，这个测试会失败，
// 并提示用 -update 重新生成。
func TestDistTemplateListsMatchBuiltInDefaults(t *testing.T) {
	if *updateDistTemplate {
		if err := WriteDistTemplate(DistDomesticListPath); err != nil {
			t.Fatalf("更新发布模板失败: %v", err)
		}
	}
	data, err := os.ReadFile(DistDomesticListPath)
	if err != nil {
		t.Fatal(err)
	}
	if drift := DistTemplateDrift(string(data)); len(drift) > 0 {
		t.Fatalf("发布模板与内置名单不一致:\n%s\n运行 go test ./internal/config -run TestDistTemplateListsMatchBuiltInDefaults -update", strings.Join(drift, "\n"))
	}
}

// 生成段必须仍然能被 YAML 解析，且解析出来的名单就是代码里的那份（不是子集）。
func TestDistTemplateParsesToBuiltInLists(t *testing.T) {
	data, err := os.ReadFile(DistDomesticListPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := parseConfig("config.yaml", data)
	if err != nil {
		t.Fatalf("发布模板无法解析: %v", err)
	}
	if got, want := cfg.DomesticDomains, defaultDomesticDomains(); !equalStringSets(got, want) {
		t.Fatalf("发布模板的国内域名名单与代码不一致：got %d 条、want %d 条", len(got), len(want))
	}
	if got, want := cfg.ForeignDomains, defaultForeignDomains(); !equalStringSets(got, want) {
		t.Fatalf("发布模板的国外白名单与代码不一致：got %d 条、want %d 条", len(got), len(want))
	}
	if got, want := cfg.ForeignCIDRs, defaultForeignCIDRs(); !equalStringSets(got, want) {
		t.Fatalf("发布模板的国外 IP 白名单与代码不一致：got %v、want %v", got, want)
	}
}

// IP 段写错会在摊平时被悄悄丢掉，所以每一项都必须已经是规范的 CIDR 形式。
func TestBuiltInForeignCIDRsAreCanonical(t *testing.T) {
	for _, group := range builtInForeignCIDRGroups {
		for _, raw := range group.CIDRs {
			if got, ok := canonicalCIDR(raw); !ok || got != raw {
				t.Errorf("%s 组的 %q 规范化后是 %q（ok=%v）", group.Name, raw, got, ok)
			}
		}
	}
	if len(defaultForeignCIDRs()) == 0 {
		t.Fatal("内置国外 IP 白名单为空")
	}
}

// 新增或删除域名后，摊平结果要跟着变，避免分组和扁平名单各存一份。
func TestDefaultForeignDomainsFollowGroups(t *testing.T) {
	flat := defaultForeignDomains()
	seen := map[string]struct{}{}
	for _, group := range builtInForeignDomainGroups {
		for _, domain := range group.Domains {
			seen[NormalizeDomain(domain)] = struct{}{}
		}
	}
	if len(flat) != len(seen) {
		t.Fatalf("国外白名单摊平后有 %d 条，分组去重后 %d 条", len(flat), len(seen))
	}
	for _, domain := range flat {
		if _, ok := seen[domain]; !ok {
			t.Fatalf("摊平结果里的 %q 不在任何分组里", domain)
		}
	}
}

// 摊平时无效域名会被悄悄丢掉，所以分组里写的每一项都必须已经是合法的规范形式，
// 写错一个字母要在这里失败，而不是在用户那边“加了却不生效”。
func TestBuiltInForeignDomainsAreCanonical(t *testing.T) {
	for _, group := range builtInForeignDomainGroups {
		for _, domain := range group.Domains {
			if got := NormalizeDomain(domain); got != domain {
				t.Errorf("%s 组的 %q 规范化后是 %q", group.Name, domain, got)
			}
		}
	}
}

func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	index := make(map[string]int, len(a))
	for _, value := range a {
		index[value]++
	}
	for _, value := range b {
		index[value]--
		if index[value] < 0 {
			return false
		}
	}
	return true
}

func TestForeignDefaultsExcludeClaudeAndDomesticSites(t *testing.T) {
	for _, domain := range defaultForeignDomains() {
		for _, excluded := range []string{"claude.ai", "claude.com", "claude.app", "anthropic.com", "claudeusercontent.com", "claudemcpcontent.com", "canva.cn", "tapnow.media"} {
			if domain == excluded || strings.HasSuffix(domain, "."+excluded) {
				t.Errorf("unexpected foreign default %q", domain)
			}
		}
	}
	for _, domain := range []string{"claude.ai", "api.anthropic.com"} {
		if _, found := FindWebsiteGroup(domain); found {
			t.Errorf("unexpected website group for %s", domain)
		}
	}
}

func TestDistTemplateWindowsCheckout(t *testing.T) {
	data, err := os.ReadFile(DistDomesticListPath)
	if err != nil {
		t.Fatal(err)
	}
	crlf := strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n", "\r\n")
	if drift := DistTemplateDrift(crlf); len(drift) > 0 {
		t.Fatal(drift)
	}
	if got, err := ApplyDistTemplate(crlf); err != nil || got != crlf {
		t.Fatalf("CRLF round trip changed: %v", err)
	}
}
