package route

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAlreadyExistsBatchStillAppliesEveryRoute(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	cidrs := cancelledBatchCIDRs(3)
	installed := map[string]bool{}
	calls := 0
	m.scriptRunner = func(ctx context.Context, lines []string) error {
		calls++
		if len(lines) > 1 {
			installed[fixtureRouteKey(lines[0])] = true
			return errors.New("The object already exists. A later command failed.")
		}
		key := fixtureRouteKey(lines[0])
		if installed[key] {
			return errors.New("The object already exists.")
		}
		installed[key] = true
		return nil
	}
	added, failed := m.AddRoutesContext(context.Background(), cidrs, nil)
	if added != len(cidrs) || failed != 0 || len(installed) != len(cidrs) || calls != len(cidrs)+1 {
		t.Fatalf("mixed batch skipped routes: added=%d failed=%d installed=%d calls=%d", added, failed, len(installed), calls)
	}
}

func TestMissingBatchStillDeletesEveryRoute(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	cidrs := cancelledBatchCIDRs(3)
	installed := map[string]bool{}
	for _, cidr := range cidrs {
		line, _ := netshAddLine(cidr, "192.0.2.1", 12)
		installed[fixtureRouteKey(line)] = true
		m.trackRoute(cidr, routeFamily(cidr))
	}
	calls := 0
	m.scriptRunner = func(ctx context.Context, lines []string) error {
		calls++
		for _, line := range lines {
			if !strings.Contains(line, " delete route ") {
				t.Fatalf("unexpected command: %s", line)
			}
		}
		if len(lines) > 1 {
			delete(installed, fixtureRouteKey(lines[0]))
			return errors.New("Element not found. A later command failed.")
		}
		key := fixtureRouteKey(lines[0])
		if !installed[key] {
			return errors.New("Element not found.")
		}
		delete(installed, key)
		return nil
	}
	removed, failed := m.RemoveAllRoutesContext(context.Background(), nil)
	if removed != len(cidrs) || failed != 0 || len(installed) != 0 || calls != len(cidrs)+1 {
		t.Fatalf("mixed batch skipped deletion: removed=%d failed=%d remaining=%d calls=%d", removed, failed, len(installed), calls)
	}
}
