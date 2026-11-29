package dashboard

import (
	"testing"
)

func TestMaintenanceCommandsDispatchWithoutConnectionActions(t *testing.T) {
	store := NewStore(t.TempDir())
	var synced, diagnosed bool
	controller := NewController(store, Actions{OnSyncProfiles: func() { synced = true }, OnDiagnostics: func() { diagnosed = true }, OnDisconnect: func() { t.Fatal("read-only maintenance disconnected VPN") }})
	for _, action := range []Action{ActionSyncProfiles, ActionDiagnostics} {
		if err := store.WriteCommand(Command{Action: action}); err != nil {
			t.Fatal(err)
		}
	}
	if err := controller.ProcessPendingCommands(); err != nil {
		t.Fatal(err)
	}
	if !synced || !diagnosed {
		t.Fatal("maintenance action was ignored")
	}
}

func TestControllerDispatchesPendingCommands(t *testing.T) {
	store := NewStore(t.TempDir())
	var disconnected, reconnected, viewedLog bool

	controller := NewController(store, Actions{
		OnDisconnect: func() { disconnected = true },
		OnReconnect:  func() { reconnected = true },
		OnViewLog:    func() { viewedLog = true },
	})

	if err := store.WriteCommand(Command{Action: ActionDisconnect}); err != nil {
		t.Fatalf("write disconnect command: %v", err)
	}
	if err := store.WriteCommand(Command{Action: ActionViewLog}); err != nil {
		t.Fatalf("write view log command: %v", err)
	}

	if err := controller.ProcessPendingCommands(); err != nil {
		t.Fatalf("ProcessPendingCommands() error = %v", err)
	}
	if !disconnected || reconnected || !viewedLog {
		t.Fatalf("unexpected simple actions: disconnected=%v reconnected=%v viewedLog=%v", disconnected, reconnected, viewedLog)
	}
}

func TestControllerUpdateSnapshotWritesLatestState(t *testing.T) {
	store := NewStore(t.TempDir())
	controller := NewController(store, Actions{})

	if err := controller.UpdateSnapshot(Snapshot{StatusText: "busy", CurrentSite: "site-a"}); err != nil {
		t.Fatalf("UpdateSnapshot() error = %v", err)
	}

	got, err := controller.ReadSnapshot()
	if err != nil {
		t.Fatalf("ReadSnapshot() error = %v", err)
	}
	if got.StatusText != "busy" || got.CurrentSite != "site-a" {
		t.Fatalf("snapshot not updated: %#v", got)
	}
	if got.UpdatedAt.IsZero() {
		t.Fatal("UpdateSnapshot() did not stamp UpdatedAt")
	}
}

func TestControllerDispatchesForeignWhitelistCommands(t *testing.T) {
	store := NewStore(t.TempDir())
	var gotDomain, gotCIDR string

	controller := NewController(store, Actions{
		OnAddForeignDomain: func(v string) { gotDomain = v },
		OnAddForeignCIDR:   func(v string) { gotCIDR = v },
	})

	if err := store.WriteCommand(Command{Action: ActionAddForeignDomain, Value: strPtr("openai.com")}); err != nil {
		t.Fatalf("write add_foreign_domain command: %v", err)
	}
	if err := store.WriteCommand(Command{Action: ActionAddForeignCIDR, Value: strPtr("1.2.3.0/24")}); err != nil {
		t.Fatalf("write add_foreign_cidr command: %v", err)
	}
	// Empty value must be rejected by Validate.
	if err := store.WriteCommand(Command{Action: ActionAddForeignDomain, Value: strPtr("")}); err == nil {
		t.Fatal("expected validation error for empty foreign domain value")
	}

	if err := controller.ProcessPendingCommands(); err != nil {
		t.Fatalf("ProcessPendingCommands() error = %v", err)
	}
	if gotDomain != "openai.com" {
		t.Fatalf("foreign domain dispatched = %q, want openai.com", gotDomain)
	}
	if gotCIDR != "1.2.3.0/24" {
		t.Fatalf("foreign cidr dispatched = %q, want 1.2.3.0/24", gotCIDR)
	}
}

func TestControllerDispatchesReviewedWebsiteGroup(t *testing.T) {
	store := NewStore(t.TempDir())
	got := ""
	controller := NewController(store, Actions{OnAddForeignSite: func(value string) { got = value }})
	if err := store.WriteCommand(Command{Action: ActionAddForeignSite, Value: strPtr("www.pinterest.com")}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteCommand(Command{Action: ActionAddForeignSite, Value: strPtr("pinterest.com.evil.example")}); err == nil {
		t.Fatal("accepted unknown website group")
	}
	if err := controller.ProcessPendingCommands(); err != nil {
		t.Fatal(err)
	}
	if got != "www.pinterest.com" {
		t.Fatalf("got %q", got)
	}
}

func TestControllerDispatchesSplitModeCommand(t *testing.T) {
	store := NewStore(t.TempDir())
	gotMode := ""
	controller := NewController(store, Actions{
		OnSetSplitMode: func(mode string) { gotMode = mode },
	})

	if err := store.WriteCommand(Command{Action: ActionSetSplitMode, Value: strPtr("foreign_direct")}); err != nil {
		t.Fatalf("write set_split_mode command: %v", err)
	}
	if err := controller.ProcessPendingCommands(); err != nil {
		t.Fatalf("ProcessPendingCommands() error = %v", err)
	}
	if gotMode != "foreign_direct" {
		t.Fatalf("split mode dispatched = %q, want foreign_direct", gotMode)
	}
}

func strPtr(s string) *string { return &s }

func TestDomesticWhitelistCommandsAndRemovedIPDatabaseAction(t *testing.T) {
	store := NewStore(t.TempDir())
	got := make(map[Action]string)
	c := NewController(store, Actions{
		OnAddDomesticDomain:    func(v string) { got[ActionAddDomesticDomain] = v },
		OnAddDomesticCIDR:      func(v string) { got[ActionAddDomesticCIDR] = v },
		OnRemoveDomesticDomain: func(v string) { got[ActionRemoveDomesticDomain] = v },
		OnRemoveDomesticCIDR:   func(v string) { got[ActionRemoveDomesticCIDR] = v },
	})
	values := map[Action]string{
		ActionAddDomesticDomain:    "example.cn",
		ActionAddDomesticCIDR:      "198.51.100.0/24",
		ActionRemoveDomesticDomain: "example.cn",
		ActionRemoveDomesticCIDR:   "198.51.100.0/24",
	}
	for _, action := range []Action{ActionAddDomesticDomain, ActionAddDomesticCIDR, ActionRemoveDomesticDomain, ActionRemoveDomesticCIDR} {
		if err := store.WriteCommand(Command{Action: action, Value: strPtr(values[action])}); err != nil {
			t.Fatal(err)
		}
		if err := (Command{Action: action, Value: strPtr(" ")}).Validate(); err == nil {
			t.Fatalf("empty %s accepted", action)
		}
	}
	if err := c.ProcessPendingCommands(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("domestic commands lost: %v", got)
	}
	if err := (Command{Action: Action("update_ipdb")}).Validate(); err == nil {
		t.Fatal("retired IP database command accepted")
	}
}

func TestControllerSelectSite(t *testing.T) {
	store := NewStore(t.TempDir())
	got := ""
	c := NewController(store, Actions{OnSelectSite: func(name string) { got = name }})
	for _, value := range []*string{nil, strPtr(" ")} {
		if err := store.WriteCommand(Command{Action: ActionSelectSite, Value: value}); err == nil {
			t.Fatal("empty site accepted")
		}
	}
	name := "深圳 | 节点;一"
	if err := store.WriteCommand(Command{Action: ActionSelectSite, Value: &name}); err != nil {
		t.Fatal(err)
	}
	if err := c.ProcessPendingCommands(); err != nil {
		t.Fatal(err)
	}
	if got != name {
		t.Fatal(got)
	}
	if err := c.UpdateSnapshot(Snapshot{Sites: []string{name}, ConnectionBusy: true}); err != nil {
		t.Fatal(err)
	}
	s, err := c.ReadSnapshot()
	if err != nil || !s.ConnectionBusy || len(s.Sites) != 1 || s.Sites[0] != name {
		t.Fatalf("%+v %v", s, err)
	}
}
