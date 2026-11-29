package route

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

type cancelledRouteFixture struct {
	installed map[string]bool
	deletes   []string
}

func fixtureRouteKey(line string) string {
	var prefix, iface, gateway string
	for _, field := range strings.Fields(line) {
		switch {
		case strings.HasPrefix(field, "prefix="):
			prefix = field
		case strings.HasPrefix(field, "interface="):
			iface = field
		case strings.HasPrefix(field, "nexthop="):
			gateway = field
		}
	}
	return prefix + "|" + iface + "|" + gateway
}

func (f *cancelledRouteFixture) install(lines []string) {
	for _, line := range lines {
		f.installed[fixtureRouteKey(line)] = true
	}
}

func (f *cancelledRouteFixture) remove(lines []string) error {
	missing := false
	for _, line := range lines {
		f.deletes = append(f.deletes, line)
		key := fixtureRouteKey(line)
		if !f.installed[key] {
			missing = true
		}
		delete(f.installed, key)
	}
	if missing {
		return errors.New("Element not found.")
	}
	return nil
}

func cancelledBatchCIDRs(count int) []string {
	cidrs := make([]string, count)
	for i := range cidrs {
		// Gaps prevent summarization from merging these routes into one batch.
		cidrs[i] = fmt.Sprintf("198.18.%d.%d/32", i/128, (i%128)*2)
	}
	return SummarizeCIDRs(cidrs)
}

func assertCancelledCandidateCleanup(t *testing.T, m *Manager, fixture *cancelledRouteFixture, saved func() ([]string, bool), want []string, gateway string, iface int) {
	t.Helper()
	actual, ok := saved()
	if !ok || !slices.Equal(actual, want) {
		t.Fatalf("saved cleanup candidates = %v, readable=%v; want %v", actual, ok, want)
	}
	foreignKey := "prefix=" + want[0] + "|interface=999|nexthop=203.0.113.99"
	fixture.installed[foreignKey] = true
	m.scriptRunner = func(ctx context.Context, lines []string) error {
		if ctx.Err() != nil {
			t.Fatalf("cleanup reused the cancelled connection context: %v", ctx.Err())
		}
		for _, line := range lines {
			if !strings.Contains(line, " delete route ") ||
				!strings.Contains(line, fmt.Sprintf(" interface=%d ", iface)) ||
				!strings.Contains(line, " nexthop="+gateway+" ") {
				t.Fatalf("cleanup did not retain the owned target: %q", line)
			}
		}
		return fixture.remove(lines)
	}
	removed, failed := m.RemoveAllRoutesContext(context.Background(), nil)
	if removed != len(want) || failed != 0 || len(fixture.deletes) < len(want) {
		t.Fatalf("cleanup removed=%d failed=%d commands=%d; want %d candidates", removed, failed, len(fixture.deletes), len(want))
	}
	if remaining, ok := saved(); !ok || len(remaining) != 0 {
		t.Fatalf("cleanup candidates remained after deletion: %v, readable=%v", remaining, ok)
	}
	if len(fixture.installed) != 1 || !fixture.installed[foreignKey] {
		t.Fatalf("cleanup left owned routes or removed another target: %v", fixture.installed)
	}
}

func TestCancelledBatchPersistsAttemptedCandidatesWithoutCountingSuccess(t *testing.T) {
	for _, vpnTarget := range []bool{false, true} {
		for _, firstAlreadyExists := range []bool{false, true} {
			t.Run(fmt.Sprintf("vpn=%v/already_exists=%v", vpnTarget, firstAlreadyExists), func(t *testing.T) {
				m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
				add, saved := m.AddRoutesContext, m.loadAppliedRoutes
				gateway, iface := "192.0.2.1", 12
				if vpnTarget {
					gateway, iface = "203.0.113.1", 26
					m.SetVPNRouteTarget(gateway, iface)
					add, saved = m.AddVPNRoutesContext, m.loadAppliedVPNRoutes
				}
				cidrs := cancelledBatchCIDRs(2*netshBatchSize + 10)
				fixture := &cancelledRouteFixture{installed: make(map[string]bool)}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				calls := 0
				batchCalls := 0
				m.scriptRunner = func(ctx context.Context, lines []string) error {
					calls++
					if len(lines) == 1 {
						return errors.New("The object already exists.")
					}
					batchCalls++
					switch batchCalls {
					case 1:
						fixture.install(lines)
						if firstAlreadyExists {
							return errors.New("The object already exists.")
						}
						return nil
					case 2:
						fixture.install(lines[:7])
						cancel()
						return ctx.Err()
					default:
						t.Fatal("started a later batch after cancellation")
						return context.Canceled
					}
				}
				added, failed := add(ctx, cidrs, nil)
				wantCalls := 2
				if firstAlreadyExists {
					wantCalls += netshBatchSize
				}
				if calls != wantCalls || added != netshBatchSize || failed != 0 {
					t.Fatalf("calls=%d added=%d failed=%d; cancelled batch must not count as successful", calls, added, failed)
				}
				assertCancelledCandidateCleanup(t, m, fixture, saved, cidrs[:2*netshBatchSize], gateway, iface)
			})
		}
	}
}

func TestCancelledIndividualRetryPreservesPartiallyAppliedBatch(t *testing.T) {
	for _, betweenRetries := range []bool{false, true} {
		t.Run(fmt.Sprintf("between_retries=%v", betweenRetries), func(t *testing.T) {
			m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
			cidrs := cancelledBatchCIDRs(netshBatchSize + 10)
			fixture := &cancelledRouteFixture{installed: make(map[string]bool)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			m.scriptRunner = func(ctx context.Context, lines []string) error {
				calls++
				switch calls {
				case 1:
					fixture.install(lines[len(lines)-20:])
					return errors.New("fixture batch failure requiring individual retry")
				case 2:
					fixture.install(lines)
					return nil
				case 3:
					fixture.install(lines)
					cancel()
					return ctx.Err()
				default:
					t.Fatal("continued individual retries after cancellation")
					return context.Canceled
				}
			}
			progress := func(done, _ int) {
				if betweenRetries && done == 1 {
					cancel()
				}
			}
			added, failed := m.AddRoutesContext(ctx, cidrs, progress)
			wantCalls := 3
			if betweenRetries {
				wantCalls = 2
			}
			if calls != wantCalls || added != 1 || failed != 0 {
				t.Fatalf("calls=%d added=%d failed=%d; want calls=%d and one confirmed success", calls, added, failed, wantCalls)
			}
			assertCancelledCandidateCleanup(t, m, fixture, m.loadAppliedRoutes, cidrs[:netshBatchSize], "192.0.2.1", 12)
		})
	}
}

func TestCancellationBeforeNextBatchDoesNotRegisterUnattemptedRoutes(t *testing.T) {
	m := NewManager("192.0.2.1", 12, "", 0, t.TempDir())
	cidrs := cancelledBatchCIDRs(netshBatchSize + 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	m.scriptRunner = func(context.Context, []string) error {
		calls++
		return nil
	}
	added, failed := m.AddRoutesContext(ctx, cidrs, func(done, _ int) {
		if done == netshBatchSize {
			cancel()
		}
	})
	saved, ok := m.loadAppliedRoutes()
	if calls != 1 || added != netshBatchSize || failed != 0 || !ok || !slices.Equal(saved, cidrs[:netshBatchSize]) {
		t.Fatalf("later unattempted batch registered: calls=%d added=%d failed=%d saved=%v readable=%v", calls, added, failed, saved, ok)
	}
}
