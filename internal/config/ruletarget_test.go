package config

import "testing"

func TestParseRuleTarget(t *testing.T) {
	tests := []struct {
		in    string
		kind  RuleKind
		value string
	}{
		{"openai.com", RuleDomain, "openai.com"},
		{"  OpenAI.COM. ", RuleDomain, "openai.com"},
		{"https://chat.openai.com/c/123?x=1", RuleDomain, "chat.openai.com"},
		{"http://user@example.com:8080/path", RuleDomain, "example.com"},
		{"37.com", RuleDomain, "37.com"},
		{"xn--fiqs8s.xn--fiqs8s", RuleDomain, "xn--fiqs8s.xn--fiqs8s"},
		{"1.2.3.4", RuleCIDR, "1.2.3.4/32"},
		{"1.2.3.9/24", RuleCIDR, "1.2.3.0/24"},
		{"https://1.2.3.4:8443/path", RuleCIDR, "1.2.3.4/32"},
		{"2001:db8::1", RuleCIDR, "2001:db8::1/128"},
		{"[2001:db8::1]:443", RuleCIDR, "2001:db8::1/128"},
		{"2001:db8::/32", RuleCIDR, "2001:db8::/32"},
	}
	for _, tt := range tests {
		kind, value, err := ParseRuleTarget(tt.in)
		if err != nil || kind != tt.kind || value != tt.value {
			t.Errorf("ParseRuleTarget(%q) = %v %q %v, want %v %q", tt.in, kind, value, err, tt.kind, tt.value)
		}
	}
}

func TestParseRuleTargetRejectsInvalidInput(t *testing.T) {
	for _, in := range []string{"", "   ", "localhost", "a b.com", "-bad.com", "bad-.com", "例子.com", "a..com", "1.2.3.4/33", "999.1.1.1", "exa_mple.com"} {
		if kind, value, err := ParseRuleTarget(in); err == nil {
			t.Errorf("ParseRuleTarget(%q) = %v %q, want error", in, kind, value)
		}
	}
}

// 旧版本的 NormalizeDomain 会把 IP 当成域名后缀收下，写进域名名单后永远匹配不到。
func TestAddForeignDomainRejectsIPLiteral(t *testing.T) {
	cfg := &Config{}
	if cfg.AddForeignDomain("1.2.3.4") || len(cfg.ForeignDomains) != 0 {
		t.Fatalf("AddForeignDomain accepted an IP literal: %v", cfg.ForeignDomains)
	}
	if !cfg.AddForeignCIDR("1.2.3.4") || cfg.ForeignCIDRs[0] != "1.2.3.4/32" {
		t.Fatalf("AddForeignCIDR(1.2.3.4) = %v", cfg.ForeignCIDRs)
	}
}

// 名单里已有的历史无效条目（例如被当成域名保存的 IP）仍然要能删掉。
func TestRemoveLegacyInvalidEntries(t *testing.T) {
	cfg := &Config{ForeignDomains: []string{"1.2.3.4", "openai.com"}, DomesticCIDRs: []string{"not-a-cidr"}}
	if !cfg.RemoveForeignDomain("1.2.3.4") {
		t.Fatal("RemoveForeignDomain could not remove a legacy IP entry")
	}
	if !cfg.RemoveDomesticCIDR("not-a-cidr") {
		t.Fatal("RemoveDomesticCIDR could not remove a legacy invalid entry")
	}
	if len(cfg.ForeignDomains) != 1 || cfg.ForeignDomains[0] != "openai.com" || len(cfg.DomesticCIDRs) != 0 {
		t.Fatalf("unexpected lists after removal: %v %v", cfg.ForeignDomains, cfg.DomesticCIDRs)
	}
}
