package config

import (
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// roundTrip 模拟“保存后重启”：序列化再按真实加载路径解析。
func roundTrip(t *testing.T, cfg *Config) *Config {
	t.Helper()
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	loaded, _, err := parseConfig("config.yaml", data)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func TestRemovedDefaultDomesticDomainStaysRemovedAfterRestart(t *testing.T) {
	cfg := DefaultConfig()
	cfg.normalize()
	target := defaultDomesticDomains()[0]
	if !cfg.RemoveDomesticDomain(target) {
		t.Fatalf("RemoveDomesticDomain(%q) reported no change", target)
	}
	loaded := roundTrip(t, cfg)
	if slices.Contains(loaded.DomesticDomains, target) {
		t.Fatalf("default domestic domain %q came back after restart", target)
	}
	// 其他内置项不受影响。
	other := defaultDomesticDomains()[1]
	if !slices.Contains(loaded.DomesticDomains, other) {
		t.Fatalf("unrelated default %q disappeared", other)
	}

	// 重新添加后撤销删除记录，再次重启仍在。
	if !loaded.AddDomesticDomain(target) {
		t.Fatal("re-adding a removed default reported no change")
	}
	if len(loaded.RemovedDefaultDomesticDomains) != 0 {
		t.Fatalf("removal record not cleared: %v", loaded.RemovedDefaultDomesticDomains)
	}
	again := roundTrip(t, loaded)
	if !slices.Contains(again.DomesticDomains, target) {
		t.Fatalf("re-added default %q missing after restart", target)
	}
}

func TestRemovingCustomDomesticDomainDoesNotRecordDefault(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AddDomesticDomain("custom-only.example")
	cfg.RemoveDomesticDomain("custom-only.example")
	if len(cfg.RemovedDefaultDomesticDomains) != 0 {
		t.Fatalf("custom domain recorded as removed default: %v", cfg.RemovedDefaultDomesticDomains)
	}
}

func TestClearedForeignWhitelistStaysEmptyAfterRestart(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SplitMode = SplitModeDomesticDirect
	for _, d := range append([]string(nil), cfg.ForeignDomains...) {
		cfg.RemoveForeignDomain(d)
	}
	if len(cfg.ForeignDomains) != 0 {
		t.Fatal("setup: foreign list not cleared")
	}
	loaded := roundTrip(t, cfg)
	if len(loaded.ForeignDomains) != 0 {
		t.Fatalf("cleared foreign whitelist refilled with %d defaults after restart", len(loaded.ForeignDomains))
	}
}

func TestMissingForeignWhitelistKeyGetsDefaults(t *testing.T) {
	loaded, _, err := parseConfig("config.yaml", []byte("split_mode: domestic_direct\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.ForeignDomains) == 0 {
		t.Fatal("first-run config without foreign_domain_exceptions must get default foreign domains")
	}
}
