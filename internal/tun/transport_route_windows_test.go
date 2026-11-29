package tun

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTransportOwnershipRejectsUnsafeRoutes(t *testing.T) {
	for _, route := range []transportRouteOwnership{
		{DestinationPrefix: "0.0.0.0/0", InterfaceIndex: 16, NextHop: "192.0.2.1"},
		{DestinationPrefix: "203.0.113.1/32", InterfaceIndex: 0, NextHop: "192.0.2.1"},
		{DestinationPrefix: "203.0.113.1/32", InterfaceIndex: 16, NextHop: "0.0.0.0"},
		{DestinationPrefix: "::/0", InterfaceIndex: 16, NextHop: "192.0.2.1"},
		{DestinationPrefix: "invalid", InterfaceIndex: 16, NextHop: "192.0.2.1"},
	} {
		if err := route.validate(); err == nil {
			t.Fatalf("unsafe ownership accepted: %+v", route)
		}
	}
	s := &Session{statePath: filepath.Join(t.TempDir(), "state.txt")}
	if err := s.cleanupOwnedTransportRoute(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.statePath+".transport", []byte(`{"destination_prefix":"0.0.0.0/0","interface_index":16,"next_hop":"192.0.2.1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupOwnedTransportRoute(); err == nil {
		t.Fatal("untrusted default route receipt triggered network cleanup")
	}
}

type fakeTransportRoute struct {
	exists    bool
	metric    int
	lookupErr error
	lookups   []string
	deleted   []string
}

func (f *fakeTransportRoute) install(t *testing.T) {
	t.Helper()
	oldLookup, oldDelete := lookupTransportRoute, deleteTransportRoute
	t.Cleanup(func() { lookupTransportRoute, deleteTransportRoute = oldLookup, oldDelete })
	lookupTransportRoute = func(cidr, gateway string, index int) (bool, int, error) {
		f.lookups = append(f.lookups, tupleKey(cidr, gateway, index))
		return f.exists, f.metric, f.lookupErr
	}
	deleteTransportRoute = func(cidr, gateway string, index int) error {
		f.deleted = append(f.deleted, tupleKey(cidr, gateway, index))
		return nil
	}
}

func tupleKey(cidr, gateway string, index int) string {
	return cidr + " via " + gateway + " if " + string(rune('0'+index%10))
}

func writeOwnedReceipt(t *testing.T) *Session {
	t.Helper()
	s := &Session{statePath: filepath.Join(t.TempDir(), "state.txt")}
	receipt := `{"destination_prefix":"203.0.113.1/32","interface_index":6,"next_hop":"192.0.2.1"}`
	if err := os.WriteFile(s.statePath+".transport", []byte(receipt), 0600); err != nil {
		t.Fatal(err)
	}
	return s
}

// 只删除回执里记录的那一条（前缀 + 接口 + 下一跳完全一致，且跃点是脚本用的 1）。
// 跃点不同说明这条路由已经不是脚本建的那条，必须保留；回执照常清掉。
func TestTransportCleanupRemovesOnlyOwnedTuple(t *testing.T) {
	cases := []struct {
		name       string
		route      fakeTransportRoute
		wantDelete bool
	}{
		{"owned route is removed", fakeTransportRoute{exists: true, metric: 1}, true},
		{"route with another metric is kept", fakeTransportRoute{exists: true, metric: 9}, false},
		{"already gone", fakeTransportRoute{exists: false}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := tc.route
			fake.install(t)
			s := writeOwnedReceipt(t)
			if err := s.cleanupOwnedTransportRoute(); err != nil {
				t.Fatal(err)
			}
			want := tupleKey("203.0.113.1/32", "192.0.2.1", 6)
			if len(fake.lookups) != 1 || fake.lookups[0] != want {
				t.Fatalf("lookups = %v, want exactly the owned tuple %q", fake.lookups, want)
			}
			if got := len(fake.deleted) == 1 && fake.deleted[0] == want; got != tc.wantDelete || len(fake.deleted) > 1 {
				t.Fatalf("deleted = %v, want delete=%v", fake.deleted, tc.wantDelete)
			}
			if _, err := os.Stat(s.statePath + ".transport"); !os.IsNotExist(err) {
				t.Fatal("receipt must be removed once the owned route is handled")
			}
		})
	}
}

// 查询失败时不能删除，也不能丢掉回执：下次清理还要靠它。
func TestTransportCleanupKeepsReceiptWhenLookupFails(t *testing.T) {
	fake := fakeTransportRoute{lookupErr: errors.New("iphlpapi unavailable")}
	fake.install(t)
	s := writeOwnedReceipt(t)
	if err := s.cleanupOwnedTransportRoute(); err == nil {
		t.Fatal("lookup failure must be reported")
	}
	if len(fake.deleted) != 0 {
		t.Fatalf("deleted %v after a failed lookup", fake.deleted)
	}
	if _, err := os.Stat(s.statePath + ".transport"); err != nil {
		t.Fatalf("receipt lost after a failed lookup: %v", err)
	}
}
