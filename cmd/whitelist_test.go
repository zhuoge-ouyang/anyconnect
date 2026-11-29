package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/dashboard"
	"github.com/user/anyconnect-split/internal/tun"
	"gopkg.in/yaml.v3"
)

func TestWebsiteGroupPersistsTogetherAndReachesRestartConfig(t *testing.T) {
	cfg := &config.Config{SplitMode: config.SplitModeDomesticDirect, SplitTunnelEnabled: true, ForeignDomains: []string{"www.pinterest.com", "custom.example"}}
	var saved []byte
	calls := 0
	changed, err := persistWhitelistChange(cfg, dashboard.ActionAddForeignSite, "www.pinterest.com", func(next *config.Config) error {
		calls++
		var err error
		saved, err = yaml.Marshal(next)
		return err
	})
	if err != nil || !changed || calls != 1 {
		t.Fatalf("group update = %v, %v, saves=%d", changed, err, calls)
	}
	var loaded config.Config
	if err := yaml.Unmarshal(saved, &loaded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded.ForeignDomains, []string{"www.pinterest.com", "custom.example", "pinterest.com", "pinimg.com"}) {
		t.Fatal(loaded.ForeignDomains)
	}
	data, err := tun.BuildSingBoxConfig(tun.ConfigOptions{LocalInterface: "TestLocal", VPNInterface: "TestVPN", SplitMode: loaded.SplitMode, SplitEnabled: loaded.SplitTunnelEnabled, ForeignDomains: loaded.ForeignDomains})
	if err != nil {
		t.Fatal(err)
	}
	var generated struct {
		DNS struct {
			Rules []struct {
				Domains []string `json:"domain_suffix"`
				Server  string   `json:"server"`
			}
		} `json:"dns"`
		Route struct {
			Rules []struct {
				Domains  []string `json:"domain_suffix"`
				Outbound string   `json:"outbound"`
			}
		} `json:"route"`
	}
	if err := json.Unmarshal(data, &generated); err != nil {
		t.Fatal(err)
	}
	for _, domain := range []string{"pinterest.com", "pinimg.com"} {
		routed, resolved := false, false
		for _, r := range generated.Route.Rules {
			for _, d := range r.Domains {
				routed = routed || d == domain && r.Outbound == "vpn-direct"
			}
		}
		for _, r := range generated.DNS.Rules {
			for _, d := range r.Domains {
				resolved = resolved || d == domain && r.Server == "dns-vpn"
			}
		}
		if !routed || !resolved {
			t.Fatalf("%s missing after reload: route=%v dns=%v", domain, routed, resolved)
		}
	}
	changed, err = persistWhitelistChange(cfg, dashboard.ActionAddForeignSite, "pinterest.com", func(*config.Config) error { t.Fatal("duplicate group saved again"); return nil })
	if changed || err != nil {
		t.Fatalf("duplicate = %v, %v", changed, err)
	}
}

func TestWhitelistSaveFailureDoesNotChangeActiveRules(t *testing.T) {
	for _, action := range []dashboard.Action{dashboard.ActionAddForeignSite, dashboard.ActionRemoveForeignDomain, dashboard.ActionAddForeignCIDR, dashboard.ActionRemoveForeignCIDR} {
		t.Run(string(action), func(t *testing.T) {
			cfg := &config.Config{ForeignDomains: append(make([]string, 0, 8), "www.pinterest.com", "custom.example"), ForeignCIDRs: []string{"203.0.113.1/32", "203.0.113.2/32"}}
			wantD := append([]string(nil), cfg.ForeignDomains...)
			wantC := append([]string(nil), cfg.ForeignCIDRs...)
			value := "www.pinterest.com"
			if action == dashboard.ActionAddForeignCIDR {
				value = "203.0.113.3"
			}
			if action == dashboard.ActionRemoveForeignCIDR {
				value = "203.0.113.1"
			}
			changed, err := persistWhitelistChange(cfg, action, value, func(*config.Config) error { return errors.New("disk failure") })
			if changed || err == nil || !reflect.DeepEqual(cfg.ForeignDomains, wantD) || !reflect.DeepEqual(cfg.ForeignCIDRs, wantC) {
				t.Fatalf("failed save changed active rules: %+v / %v", cfg, err)
			}
		})
	}
}

func TestDomesticWhitelistPersistsAndRollsBackFailedSave(t *testing.T) {
	cfg := &config.Config{DomesticDomains: append(make([]string, 0, 8), "old.example"), DomesticCIDRs: []string{"198.51.100.1/32"}}
	for _, item := range []struct {
		action dashboard.Action
		value  string
	}{
		{dashboard.ActionAddDomesticDomain, "new.example"},
		{dashboard.ActionRemoveDomesticDomain, "old.example"},
		{dashboard.ActionAddDomesticCIDR, "198.51.100.2"},
		{dashboard.ActionRemoveDomesticCIDR, "198.51.100.1"},
	} {
		beforeD, beforeC := append([]string(nil), cfg.DomesticDomains...), append([]string(nil), cfg.DomesticCIDRs...)
		changed, err := persistWhitelistChange(cfg, item.action, item.value, func(*config.Config) error { return errors.New("disk full") })
		if changed || err == nil || !reflect.DeepEqual(beforeD, cfg.DomesticDomains) || !reflect.DeepEqual(beforeC, cfg.DomesticCIDRs) {
			t.Fatalf("failed save published domestic change: %s", item.action)
		}
		changed, err = persistWhitelistChange(cfg, item.action, item.value, func(*config.Config) error { return nil })
		if !changed || err != nil || !isDomesticWhitelistAction(item.action) {
			t.Fatalf("domestic change = %v, %v", changed, err)
		}
	}
	if !reflect.DeepEqual(cfg.DomesticDomains, []string{"new.example"}) || !reflect.DeepEqual(cfg.DomesticCIDRs, []string{"198.51.100.2/32"}) {
		t.Fatalf("domestic rules: %+v", cfg)
	}
}

func TestUnknownWebsiteIsRejectedWithoutBroadening(t *testing.T) {
	cfg := &config.Config{}
	changed, err := persistWhitelistChange(cfg, dashboard.ActionAddForeignSite, "pinterest.com.evil.example", func(*config.Config) error { t.Fatal("unknown group must not save"); return nil })
	if changed || err == nil || len(cfg.ForeignDomains) != 0 {
		t.Fatal("unknown website silently expanded")
	}
}

func TestPendingWhitelistAcknowledgedAfterConnectionOnly(t *testing.T) {
	r := &whitelistRuntime{}
	r.set("saved", "pending connection")
	r.appliedIfPending()
	result, revision := r.snapshot()
	if result.Status != "applied" || revision != 2 {
		t.Fatalf("got %+v, %d", result, revision)
	}
	r.appliedIfPending()
	_, same := r.snapshot()
	if same != revision {
		t.Fatal("repeated connection emitted duplicate result")
	}
	r.set("error", "save failed")
	r.appliedIfPending()
	result, _ = r.snapshot()
	if result.Status != "error" {
		t.Fatal("connection concealed failed save")
	}
}

func TestWhitelistFeedbackDistinguishesSaveFromApplication(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		connected, domestic, tun, active, fail bool
		status                                 string
		called                                 bool
	}{
		{"offline", false, true, true, false, false, "saved", false},
		{"vpn default", true, false, true, true, false, "saved", false},
		{"inactive TUN", true, true, true, false, false, "saved", false},
		{"TUN success", true, true, true, true, false, "applied", true},
		{"TUN failure", true, true, true, true, true, "error", true},
		{"static coverage unverified", true, true, false, false, false, "unverified", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			r := whitelistRefreshResult(tc.connected, tc.domestic, tc.tun, tc.active, func() error {
				called = true
				if tc.fail {
					return errors.New("test refresh failure")
				}
				return nil
			})
			if r.Status != tc.status || called != tc.called {
				t.Fatalf("got %+v, called=%v", r, called)
			}
			if tc.fail && !strings.Contains(r.Message, "已保存") {
				t.Fatal("lost persisted state")
			}
		})
	}
}
