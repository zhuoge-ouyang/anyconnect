package config

import "testing"

func TestWebsiteGroupMatchesOnlyOwnedSuffixes(t *testing.T) {
	for _, tc := range []struct{ input, name string }{
		{"https://www.pinterest.com/path", "Pinterest"},
		{"i.pinimg.com", "Pinterest"},
		{"PINIMG.COM", "Pinterest"},
		{"github.com", "GitHub"},
		{"notpinterest.com", ""},
		{"pinterest.com.evil.example", ""},
		{"pinimg.com.evil.example", ""},
		{"unknown.example", ""},
	} {
		group, ok := FindWebsiteGroup(tc.input)
		if ok != (tc.name != "") || group.Name != tc.name {
			t.Errorf("FindWebsiteGroup(%q) = %q, %v", tc.input, group.Name, ok)
		}
	}
}

func TestWebsiteCatalogIsValidAndIndependent(t *testing.T) {
	seen := map[string]bool{}
	for _, group := range WebsiteGroups() {
		for _, domain := range group.Domains {
			if domain.Domain != NormalizeDomain(domain.Domain) || domain.Purpose == "" || seen[domain.Domain] {
				t.Fatalf("invalid or ambiguous catalog domain: %+v", domain)
			}
			seen[domain.Domain] = true
		}
	}
	first, _ := FindWebsiteGroup("pinterest.com")
	first.Domains[0].Domain = "evil.example"
	second, ok := FindWebsiteGroup("www.pinterest.com")
	if !ok || second.Domains[0].Domain != "pinterest.com" {
		t.Fatal("caller mutated shared catalog")
	}
}
