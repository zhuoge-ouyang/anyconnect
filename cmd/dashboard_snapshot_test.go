package main

import (
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/dashboard"
	"github.com/user/anyconnect-split/internal/tray"
)

func TestBuildDashboardSnapshotMapsStatusAndConfig(t *testing.T) {
	connectedAt := time.Now().Add(-3 * time.Minute)
	cfg := &config.Config{
		OriginalGateway:        "192.168.3.1",
		OriginalInterfaceIndex: 21,
		OriginalIPv6Gateway:    "fe80::1",
		OriginalIPv6Interface:  21,
		IPv6SplitEnabled:       true,
		ForeignDomains:         []string{"openai.com"},
		ForeignCIDRs:           []string{"203.0.113.0/24"},
		DomesticDomains:        []string{"baidu.com"},
		DomesticCIDRs:          []string{"198.18.0.0/15"},
		VPNSites:               []config.VPNSite{{Name: "香港 01"}, {Name: "日本 02"}},
	}
	status := tray.Status{
		State:        "connected",
		Phase:        "ready",
		ErrorCode:    "",
		ErrorAction:  "",
		StatusText:   "状态：分流已启用（120 条路由）",
		CurrentSite:  "香港 01",
		RouteCount:   120,
		SplitEnabled: true,
		SplitMode:    "domestic_direct",
		AutoStart:    true,
		LastError:    "",
	}
	requestedAt := time.Now().Add(-time.Second)
	snapshot := buildDashboardSnapshot(dashboardSnapshotInputs{
		Status:             status,
		Config:             cfg,
		RouteCount:         120,
		Backend:            "openconnect_tun",
		NetworkHealth:      "检查通过",
		ConnectionBusy:     false,
		CanDisconnect:      true,
		MaintenanceBusy:    false,
		MaintenanceMessage: "推拉结合",
		WhitelistStatus:    "saved",
		WhitelistMessage:   "已保存",
		WhitelistRevision:  7,
		SiteDetails:        []dashboard.SiteDetail{{Name: "香港 01", LatencyMS: 42}},
		ConnectedAt:        connectedAt,
		OpenRules:          newRulesWindowRequest(requestedAt),
	})

	if snapshot.State != "connected" || snapshot.Phase != "ready" || snapshot.StatusText != status.StatusText {
		t.Fatalf("state/phase/status text not mapped: %+v", snapshot)
	}
	if !snapshot.SplitTunnelEnabled || snapshot.SplitMode != "domestic_direct" || !snapshot.AutoStartEnabled {
		t.Fatalf("split/auto-start flags not mapped: %+v", snapshot)
	}
	if snapshot.Backend != "openconnect_tun" || snapshot.RouteCount != 120 || !snapshot.CanDisconnect || snapshot.ConnectionBusy {
		t.Fatalf("backend/route/busy fields not mapped: %+v", snapshot)
	}
	if snapshot.OriginalGateway != "192.168.3.1" || snapshot.OriginalInterface != 21 || snapshot.OriginalIPv6Gateway != "fe80::1" || !snapshot.IPv6SplitEnabled {
		t.Fatalf("gateway fields not mapped: %+v", snapshot)
	}
	if len(snapshot.ForeignDomains) != 1 || len(snapshot.DomesticCIDRs) != 1 {
		t.Fatalf("whitelist lists not mapped: %+v", snapshot)
	}
	if len(snapshot.Sites) != 2 || snapshot.Sites[0] != "香港 01" || snapshot.Sites[1] != "日本 02" {
		t.Fatalf("sites not mapped: %v", snapshot.Sites)
	}
	if len(snapshot.SiteDetails) != 1 || snapshot.SiteDetails[0].LatencyMS != 42 {
		t.Fatalf("site details not mapped: %+v", snapshot.SiteDetails)
	}
	if snapshot.WhitelistStatus != "saved" || snapshot.WhitelistRevision != 7 || snapshot.MaintenanceMessage != "推拉结合" {
		t.Fatalf("whitelist/maintenance fields not mapped: %+v", snapshot)
	}
	if !snapshot.ConnectedAt.Equal(connectedAt) {
		t.Fatalf("connectedAt = %v, want %v", snapshot.ConnectedAt, connectedAt)
	}
	if snapshot.OpenRulesRequest == "" || !snapshot.OpenRulesRequestAt.Equal(requestedAt) {
		t.Fatalf("open-rules request not carried over: %q %v", snapshot.OpenRulesRequest, snapshot.OpenRulesRequestAt)
	}
	if snapshot.UpdatedAt.IsZero() {
		t.Fatal("UpdatedAt must be set")
	}
}

func TestBuildDashboardSnapshotDefaultsBackendWhenDisconnected(t *testing.T) {
	snapshot := buildDashboardSnapshot(dashboardSnapshotInputs{
		Status: tray.Status{State: "idle"},
		Config: &config.Config{},
	})
	if snapshot.Backend != "未连接" {
		t.Fatalf("backend = %q, want 未连接 when no backend is active", snapshot.Backend)
	}
	if snapshot.OpenRulesRequest != "" || !snapshot.OpenRulesRequestAt.IsZero() {
		t.Fatalf("no open-rules request must leave the fields empty: %+v", snapshot)
	}
}

func TestRulesWindowRequestIDsDiffer(t *testing.T) {
	now := time.Now()
	if newRulesWindowRequest(now).ID == newRulesWindowRequest(now.Add(time.Nanosecond)).ID {
		t.Fatal("consecutive requests must have distinct IDs")
	}
}

func TestBuildDashboardSnapshotHandlesMissingConfig(t *testing.T) {
	snapshot := buildDashboardSnapshot(dashboardSnapshotInputs{Status: tray.Status{State: "idle"}})
	if len(snapshot.Sites) != 0 || snapshot.OriginalGateway != "" {
		t.Fatalf("nil config must produce an empty snapshot, got %+v", snapshot)
	}
	if len(snapshot.WebsiteGroups) == 0 {
		t.Fatal("website groups come from config defaults, not from Config; they must still be present")
	}
}
