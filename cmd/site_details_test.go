package main

import (
	"reflect"
	"testing"

	"github.com/user/anyconnect-split/internal/config"
)

func TestSiteDetailsAnnotatesSameEntryWithoutMergingDifferentConnectionParameters(t *testing.T) {
	sites := []config.VPNSite{{Name: "A", Server: "vpn.example"}, {Name: "B", Server: "VPN.EXAMPLE"}, {Name: "group", Server: "vpn.example/group"}, {Name: "ISP", Server: "vpn.example", ISPProxy: true}}
	before := append([]config.VPNSite(nil), sites...)
	got := siteDetails(sites, nil)
	if len(got) != len(sites) || !reflect.DeepEqual(got[0].SameEntryNames, []string{"B"}) || len(got[2].SameEntryNames) != 0 || len(got[3].SameEntryNames) != 0 || !reflect.DeepEqual(sites, before) {
		t.Fatalf("unexpected same-entry annotations: %+v", got)
	}
}
