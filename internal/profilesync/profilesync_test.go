package profilesync

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/user/anyconnect-split/internal/config"
)

func TestParseCiscoProfilePreservesEndpointMeaning(t *testing.T) {
	data := []byte("\xef\xbb\xbf" + `<?xml version="1.0" encoding="UTF-8"?>
<AnyConnectProfile xmlns="http://schemas.xmlsoap.org/encoding/">
  <ServerList>
    <HostEntry><HostName> 节点一 </HostName><HostAddress> vpn.example:8443 </HostAddress></HostEntry>
    <HostEntry><HostName>节点二</HostName><HostAddress>vpn.example:8443</HostAddress><UserGroup> </UserGroup></HostEntry>
    <HostEntry><HostName>URL 节点</HostName><HostAddress>https://vpn.example:9443/group</HostAddress></HostEntry>
    <HostEntry><HostName>IPv6 节点</HostName><HostAddress>[2001:db8::1]:443</HostAddress></HostEntry>
  </ServerList>
</AnyConnectProfile><!-- trailing comment -->`)
	got, err := Parse("selected.xml", data)
	if err != nil {
		t.Fatal(err)
	}
	want := Profile{Source: "selected.xml", Entries: []Entry{
		{Name: "节点一", Server: "vpn.example:8443"},
		{Name: "节点二", Server: "vpn.example:8443"},
		{Name: "URL 节点", Server: "https://vpn.example:9443/group"},
		{Name: "IPv6 节点", Server: "[2001:db8::1]:443"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse() = %+v, want %+v", got, want)
	}
}

func TestParseRejectsInvalidOrUnsupportedProfileWithoutPartialResult(t *testing.T) {
	valid := `<HostEntry><HostName>正常节点</HostName><HostAddress>vpn.example</HostAddress></HostEntry>`
	for _, tc := range []struct{ name, xml string }{
		{"empty", ""},
		{"wrong root", `<Other><ServerList/></Other>`},
		{"missing server list", `<AnyConnectProfile/>`},
		{"duplicate server list", `<AnyConnectProfile><ServerList/><ServerList/></AnyConnectProfile>`},
		{"malformed XML", `<AnyConnectProfile><ServerList>` + valid},
		{"trailing root", `<AnyConnectProfile><ServerList/></AnyConnectProfile><Other/>`},
		{"trailing text", `<AnyConnectProfile><ServerList/></AnyConnectProfile>unexpected`},
		{"DTD", `<!DOCTYPE AnyConnectProfile SYSTEM "https://invalid.example/profile.dtd"><AnyConnectProfile><ServerList/></AnyConnectProfile>`},
		{"empty name", `<AnyConnectProfile><ServerList><HostEntry><HostName> </HostName><HostAddress>vpn.example</HostAddress></HostEntry></ServerList></AnyConnectProfile>`},
		{"empty address", `<AnyConnectProfile><ServerList><HostEntry><HostName>节点</HostName><HostAddress/></HostEntry></ServerList></AnyConnectProfile>`},
		{"duplicate name field", `<AnyConnectProfile><ServerList><HostEntry><HostName>一</HostName><HostName>二</HostName><HostAddress>vpn.example</HostAddress></HostEntry></ServerList></AnyConnectProfile>`},
		{"duplicate address field", `<AnyConnectProfile><ServerList><HostEntry><HostName>节点</HostName><HostAddress>one.example</HostAddress><HostAddress>two.example</HostAddress></HostEntry></ServerList></AnyConnectProfile>`},
		{"invalid address", `<AnyConnectProfile><ServerList><HostEntry><HostName>节点</HostName><HostAddress>https://</HostAddress></HostEntry></ServerList></AnyConnectProfile>`},
		{"address newline", `<AnyConnectProfile><ServerList><HostEntry><HostName>节点</HostName><HostAddress>vpn.example&#10;injected</HostAddress></HostEntry></ServerList></AnyConnectProfile>`},
		{"address credentials", `<AnyConnectProfile><ServerList><HostEntry><HostName>节点</HostName><HostAddress>https://user:private@vpn.example</HostAddress></HostEntry></ServerList></AnyConnectProfile>`},
		{"unsupported UserGroup", `<AnyConnectProfile><ServerList>` + valid + `<HostEntry><HostName>认证组节点</HostName><HostAddress>vpn.example</HostAddress><UserGroup>staff</UserGroup></HostEntry></ServerList></AnyConnectProfile>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse("selected.xml", []byte(tc.xml))
			if err == nil || !reflect.DeepEqual(got, Profile{}) {
				t.Fatalf("Parse() = %+v, %v, want no partial profile and an explicit error", got, err)
			}
			if tc.name == "unsupported UserGroup" && !strings.Contains(err.Error(), "UserGroup") {
				t.Fatalf("unsupported group error lacks explanation: %v", err)
			}
			if strings.Contains(err.Error(), "private") {
				t.Fatalf("invalid credential URL was included in error: %v", err)
			}
		})
	}
	if _, err := Parse("selected.xml", []byte(strings.Repeat(" ", MaxProfileBytes+1))); err == nil {
		t.Fatal("oversized XML was accepted")
	}
	if _, err := Parse("", []byte(`<AnyConnectProfile><ServerList/></AnyConnectProfile>`)); err == nil {
		t.Fatal("missing source was accepted")
	}
}

func TestReadUsesOnlyExplicitLocalSourceAndSizeLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "selected.xml")
	if err := os.WriteFile(path, []byte(`<AnyConnectProfile><ServerList/></AnyConnectProfile>`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil || got.Source != path || len(got.Entries) != 0 {
		t.Fatalf("Read() = %+v, %v", got, err)
	}
	largePath := filepath.Join(dir, "large.xml")
	if err := os.WriteFile(largePath, []byte(strings.Repeat(" ", MaxProfileBytes+1)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"", `\\server\profiles\vpn.xml`, "//server/profiles/vpn.xml", filepath.Join(dir, "missing.xml"), dir, largePath} {
		if got, err := Read(source); err == nil || !reflect.DeepEqual(got, Profile{}) {
			t.Fatalf("Read(%q) = %+v, %v; expected explicit failure without another source", source, got, err)
		}
	}
}

func TestPlanAndApplyOnlyConfirmedChangesPreservingIndependentNodes(t *testing.T) {
	current := []config.VPNSite{
		{Name: "unchanged", Server: "same.example"},
		{Name: "update", Server: "old.example"},
		{Name: "independent", Server: "personal.example"},
		{Name: "ISP", Server: "local-proxy", ISPProxy: true},
	}
	before := append([]config.VPNSite(nil), current...)
	profiles := []Profile{{Source: "chosen.xml", Entries: []Entry{
		{Name: "unchanged", Server: "same.example"},
		{Name: "update", Server: "new.example:8443"},
		{Name: "new", Server: "https://new.example/group"},
		{Name: "not selected", Server: "other.example"},
		{Name: "ISP", Server: "must-not-replace.example"},
	}}}
	preview, err := Plan(current, profiles)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(preview.Sources, []string{"chosen.xml"}) || len(preview.Added) != 2 || len(preview.Updated) != 1 || len(preview.Protected) != 1 || !reflect.DeepEqual(preview.Unlisted, []config.VPNSite{current[2]}) {
		t.Fatalf("incorrect preview: %+v", preview)
	}
	if change := preview.Updated[0]; change.Name != "update" || change.Before != "old.example" || change.After != "new.example:8443" || !reflect.DeepEqual(change.Sources, []string{"chosen.xml"}) {
		t.Fatalf("incorrect update: %+v", change)
	}
	got, err := Apply(current, preview, []string{"new", "update"})
	if err != nil {
		t.Fatal(err)
	}
	want := append([]config.VPNSite(nil), before...)
	want[1].Server = "new.example:8443"
	want = append(want, config.VPNSite{Name: "new", Server: "https://new.example/group"})
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(current, before) {
		t.Fatalf("Apply() = %+v, want %+v; original = %+v", got, want, current)
	}
	got[0].Server = "mutated copy"
	if !reflect.DeepEqual(current, before) {
		t.Fatal("Apply result shares mutable current slice")
	}
	unchanged, err := Apply(current, preview, nil)
	if err != nil || !reflect.DeepEqual(unchanged, current) {
		t.Fatalf("empty confirmation changed nodes: %+v, %v", unchanged, err)
	}
	for _, names := range [][]string{{"ISP"}, {"independent"}, {"unknown"}, {"new", "new"}} {
		if got, err := Apply(current, preview, names); err == nil || got != nil {
			t.Fatalf("Apply(%v) = %+v, %v, expected rejection", names, got, err)
		}
	}
}

// 同一个地址换个名字就是同一条线路：只导入最先出现的名字，后面的同地址名字不再提供。
func TestPlanDeduplicatesNamesAndSkipsSharedEndpoints(t *testing.T) {
	preview, err := Plan(nil, []Profile{
		{Source: "one.xml", Entries: []Entry{{Name: "first", Server: "same.example:443"}, {Name: "first", Server: "same.example:443"}, {Name: "second", Server: "SAME.example:443"}, {Name: "other", Server: "other.example"}}},
		{Source: "two.xml", Entries: []Entry{{Name: "first", Server: "same.example:443"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Added) != 2 || preview.Added[0].Name != "first" || !reflect.DeepEqual(preview.Added[0].Sources, []string{"one.xml", "two.xml"}) || preview.Added[1].Name != "other" {
		t.Fatalf("shared endpoints or source deduplication incorrect: %+v", preview)
	}
}

// 本机已有同地址的普通站点时，Cisco profile 里的别名不再作为新增项，否则会把加载时
// 合并掉的重复站点又加回来。ISP 站点走代理连接，不算同一入口。
func TestPlanSkipsNewNamesForExistingEndpoints(t *testing.T) {
	current := []config.VPNSite{
		{Name: "01.上海", Server: "https://shared.example:10000"},
		{Name: "ISP", Server: "https://isp-only.example", ISPProxy: true},
	}
	preview, err := Plan(current, []Profile{{Source: "chosen.xml", Entries: []Entry{
		{Name: "02.杭州", Server: "https://shared.example:10000"},
		{Name: "ISP 同地址", Server: "https://isp-only.example"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Added) != 1 || preview.Added[0].Name != "ISP 同地址" || len(preview.Updated) != 0 {
		t.Fatalf("Plan() = %+v, want only the address not used by an ordinary node", preview)
	}
}

func TestPlanRejectsEverySameNameAddressConflict(t *testing.T) {
	for _, profiles := range [][]Profile{
		{{Source: "one.xml", Entries: []Entry{{Name: "conflict", Server: "one.example"}, {Name: "conflict", Server: "two.example"}}}},
		{{Source: "one.xml", Entries: []Entry{{Name: "conflict", Server: "one.example"}, {Name: "another", Server: "three.example"}}}, {Source: "two.xml", Entries: []Entry{{Name: "conflict", Server: "two.example"}, {Name: "another", Server: "four.example"}}}},
	} {
		preview, err := Plan(nil, profiles)
		var conflictErr *ConflictError
		if !errors.As(err, &conflictErr) || len(conflictErr.Conflicts) != len(profiles) || !reflect.DeepEqual(preview, Preview{}) {
			t.Fatalf("Plan() = %+v, %v, want complete conflict list without partial preview", preview, err)
		}
		if !strings.Contains(err.Error(), "one.xml") || !strings.Contains(err.Error(), "one.example") || !strings.Contains(err.Error(), "two.example") {
			t.Fatalf("conflict error does not identify source and options: %v", err)
		}
	}
}

func TestPlanRejectsMissingSourcesAndInvalidEntries(t *testing.T) {
	for _, profiles := range [][]Profile{nil, {{Entries: []Entry{{Name: "name", Server: "vpn.example"}}}}, {{Source: "one.xml", Entries: []Entry{{Name: "", Server: "vpn.example"}}}}} {
		if preview, err := Plan(nil, profiles); err == nil || !reflect.DeepEqual(preview, Preview{}) {
			t.Fatalf("Plan() = %+v, %v, want explicit validation failure", preview, err)
		}
	}
	if _, err := Plan([]config.VPNSite{{Name: "duplicate"}, {Name: "duplicate"}}, []Profile{{Source: "one.xml"}}); err == nil {
		t.Fatal("ambiguous current names were accepted")
	}
}

func TestApplyRejectsStaleSelectedNodesWithoutPartialChanges(t *testing.T) {
	current := []config.VPNSite{{Name: "update", Server: "before.example"}, {Name: "ISP", Server: "proxy", ISPProxy: true}}
	preview, err := Plan(current, []Profile{{Source: "chosen.xml", Entries: []Entry{{Name: "new", Server: "new.example"}, {Name: "update", Server: "after.example"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, changed := range [][]config.VPNSite{
		{{Name: "update", Server: "independent-edit.example"}},
		{{Name: "update", Server: "before.example", ISPProxy: true}},
		{{Name: "update", Server: "before.example"}, {Name: "new", Server: "independent.example"}},
		{{Name: "update", Server: "before.example"}, {Name: "update", Server: "duplicate.example"}},
		{},
	} {
		before := make([]config.VPNSite, len(changed))
		copy(before, changed)
		got, err := Apply(changed, preview, []string{"new", "update"})
		if err == nil || got != nil || !reflect.DeepEqual(changed, before) {
			t.Fatalf("stale Apply() = %+v, %v; current = %+v", got, err, changed)
		}
	}
}

func TestEmptySelectedSourceDoesNotRemoveExistingNodes(t *testing.T) {
	current := []config.VPNSite{{Name: "personal", Server: "vpn.example"}, {Name: "ISP", Server: "proxy", ISPProxy: true}}
	preview, err := Plan(current, []Profile{{Source: "explicit-empty.xml", Entries: []Entry{}}})
	if err != nil || len(preview.Unlisted) != 1 || len(preview.Added)+len(preview.Updated) != 0 {
		t.Fatalf("empty-source Plan() = %+v, %v", preview, err)
	}
	got, err := Apply(current, preview, nil)
	if err != nil || !reflect.DeepEqual(got, current) {
		t.Fatalf("empty-source Apply() = %+v, %v", got, err)
	}
}
