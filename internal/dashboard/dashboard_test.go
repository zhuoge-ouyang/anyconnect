package dashboard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSnapshotStoreWritesReadableSnapshot(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	updatedAt := time.Date(2026, 5, 16, 11, 30, 0, 0, time.UTC)

	want := Snapshot{
		StatusText:          "TUN split active",
		CurrentSite:         "03.domestic-shenzhen",
		SplitTunnelEnabled:  true,
		SplitMode:           "domestic_direct",
		AutoStartEnabled:    true,
		Backend:             "openconnect_tun",
		RouteCount:          128,
		OriginalGateway:     "192.168.1.1",
		OriginalInterface:   12,
		OriginalIPv6Gateway: "fe80::1",
		OriginalIPv6IfIndex: 18,
		IPv6SplitEnabled:    false,
		LastError:           "",
		UpdatedAt:           updatedAt,
	}

	if err := store.WriteSnapshot(want); err != nil {
		t.Fatalf("WriteSnapshot() error = %v", err)
	}

	data, err := os.ReadFile(store.SnapshotPath())
	if err != nil {
		t.Fatalf("snapshot file was not written: %v", err)
	}

	var got Snapshot
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("snapshot json is invalid: %v", err)
	}
	if got.StatusText != want.StatusText || got.CurrentSite != want.CurrentSite {
		t.Fatalf("snapshot mismatch: got status/site %q/%q", got.StatusText, got.CurrentSite)
	}
	if got.RouteCount != want.RouteCount || got.OriginalInterface != want.OriginalInterface {
		t.Fatalf("diagnostic fields were not preserved: got routes=%d interface=%d", got.RouteCount, got.OriginalInterface)
	}
	if got.SplitMode != want.SplitMode {
		t.Fatalf("split mode = %q, want %q", got.SplitMode, want.SplitMode)
	}
}

func TestCommandRoundTripConsumesOnlyValidCommands(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	valid := Command{Action: ActionSetSplitMode, Value: strPtr("domestic_direct")}
	if err := store.WriteCommand(valid); err != nil {
		t.Fatalf("WriteCommand(valid) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(store.CommandDir(), "bad.json"), []byte(`{"action":"unknown"}`), 0644); err != nil {
		t.Fatalf("write bad command: %v", err)
	}

	commands, err := store.ConsumeCommands()
	if err != nil {
		t.Fatalf("ConsumeCommands() error = %v", err)
	}
	if len(commands) != 1 {
		t.Fatalf("ConsumeCommands() got %d valid commands, want 1", len(commands))
	}
	if commands[0].Action != ActionSetSplitMode {
		t.Fatalf("command action = %q, want %q", commands[0].Action, ActionSetSplitMode)
	}
	if commands[0].Value == nil || *commands[0].Value != "domestic_direct" {
		t.Fatalf("command value was not preserved: %#v", commands[0].Value)
	}

	remaining, err := os.ReadDir(store.CommandDir())
	if err != nil {
		t.Fatalf("read command dir: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("commands were not consumed; remaining=%d", len(remaining))
	}
}

func TestCommandValidationRejectsMissingToggleValues(t *testing.T) {
	if err := (Command{Action: ActionToggleAutoStart}).Validate(); err == nil {
		t.Fatal("Validate() accepted toggle autostart command without enabled value")
	}
	if err := (Command{Action: ActionViewLog}).Validate(); err != nil {
		t.Fatalf("Validate() rejected simple command: %v", err)
	}
}

func TestCommandValidationRejectsSplitDisableCommand(t *testing.T) {
	if err := (Command{Action: Action("toggle_split"), Enabled: boolPtr(false)}).Validate(); err == nil {
		t.Fatal("Validate() accepted legacy toggle_split command")
	}
}

func TestCommandValidationAcceptsOnlySupportedSplitModes(t *testing.T) {
	for _, mode := range []string{"domestic_direct", "foreign_direct"} {
		if err := (Command{Action: ActionSetSplitMode, Value: strPtr(mode)}).Validate(); err != nil {
			t.Fatalf("Validate() rejected split mode %q: %v", mode, err)
		}
	}
	for _, value := range []*string{nil, strPtr(""), strPtr("unknown")} {
		if err := (Command{Action: ActionSetSplitMode, Value: value}).Validate(); err == nil {
			t.Fatalf("Validate() accepted unsupported split mode %#v", value)
		}
	}
}

// 添加命令的值必须和命令类型一致；删除命令只要求非空，旧的无效条目也能删。
func TestCommandValidationChecksRuleValues(t *testing.T) {
	valid := []Command{
		{Action: ActionAddForeignDomain, Value: strPtr("openai.com")},
		{Action: ActionAddDomesticDomain, Value: strPtr("https://www.baidu.com/s?wd=1")},
		{Action: ActionAddForeignCIDR, Value: strPtr("1.2.3.0/24")},
		{Action: ActionAddDomesticCIDR, Value: strPtr("223.5.5.5")},
		{Action: ActionRemoveForeignDomain, Value: strPtr("1.2.3.4")},
		{Action: ActionMeasureSites},
	}
	for _, command := range valid {
		if err := command.Validate(); err != nil {
			t.Errorf("Validate(%s %v) = %v, want nil", command.Action, *orEmpty(command.Value), err)
		}
	}
	invalid := []Command{
		{Action: ActionAddForeignDomain, Value: strPtr("1.2.3.4")},
		{Action: ActionAddForeignDomain, Value: strPtr("bad domain.com")},
		{Action: ActionAddForeignCIDR, Value: strPtr("openai.com")},
		{Action: ActionAddDomesticCIDR, Value: strPtr("1.2.3.4/33")},
		{Action: ActionAddDomesticDomain},
		{Action: Action("codex_mode")},
		{Action: Action("smart_select_accept")},
	}
	for _, command := range invalid {
		if err := command.Validate(); err == nil {
			t.Errorf("Validate(%s %v) accepted invalid command", command.Action, *orEmpty(command.Value))
		}
	}
}

func orEmpty(v *string) *string {
	if v == nil {
		empty := ""
		return &empty
	}
	return v
}

func boolPtr(v bool) *bool {
	return &v
}
