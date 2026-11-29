package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/profilesync"
)

func TestNodeSyncRetainsISPAndRollsBackOnSaveError(t *testing.T) {
	before := []config.VPNSite{{Name: "VPN", Server: "old.invalid"}, {Name: "独立ISP", Server: "proxy.invalid", ISPProxy: true}}
	cfg := &config.Config{VPNSites: append([]config.VPNSite(nil), before...)}
	preview, err := profilesync.Plan(before, []profilesync.Profile{{Source: "fixture.xml", Entries: []profilesync.Entry{{Name: "VPN", Server: "new.invalid"}, {Name: "新增", Server: "extra.invalid"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := saveProfileSelection(cfg, preview, []string{"VPN"}, func() error { return errors.New("disk blocked") }); err == nil {
		t.Fatal("save error lost")
	}
	if !reflect.DeepEqual(cfg.VPNSites, before) {
		t.Fatal("failed save changed runtime sites")
	}
	if err := saveProfileSelection(cfg, preview, []string{"VPN"}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(cfg.VPNSites) != 2 || cfg.VPNSites[1] != before[1] || cfg.VPNSites[0].Server != "new.invalid" {
		t.Fatal("unchecked/protected sites changed")
	}
}

func TestDiagnosticTailDropsPartialSensitiveLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.txt")
	if err := os.WriteFile(path, []byte("password="+strings.Repeat("s", 70000)+"\nlast complete line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	text, err := diagnosticLogTail(path)
	if err != nil {
		t.Fatal(err)
	}
	if text != "last complete line\n" {
		t.Fatalf("partial line leaked into preview: length=%d", len(text))
	}
}

func TestInstalledProfilePreviewReadsOnlyExplicitLocalDirectories(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Cisco", "Cisco Secure Client", "VPN", "Profile")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture.xml"), []byte(`<AnyConnectProfile><ServerList><HostEntry><HostName>Fixture</HostName><HostAddress>vpn.example.invalid</HostAddress></HostEntry></ServerList></AnyConnectProfile>`), 0600); err != nil {
		t.Fatal(err)
	}
	preview, err := installedProfilePreview(nil, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Added) != 1 || len(preview.Sources) != 1 || !strings.HasPrefix(preview.Sources[0], root) {
		t.Fatal("wrong source")
	}
	if _, err := installedProfilePreview(nil, ""); err == nil {
		t.Fatal("missing local root must not read relative source")
	}
}
