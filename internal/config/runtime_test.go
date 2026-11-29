package config

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
)

func TestRuntimeSnapshotsOwnAllConfigurationSlices(t *testing.T) {
	input := &Config{
		DomesticDomains: []string{"domestic.example"},
		DomesticCIDRs:   []string{"192.0.2.0/24"},
		ForeignDomains:  []string{"foreign.example"},
		ForeignCIDRs:    []string{"198.51.100.0/24"},
		VPNSites:        []VPNSite{{Name: "site", Server: "https://vpn.example"}},
		ISPProxy:        ISPProxyConfig{Server: "proxy.example"},
	}
	want := cloneConfig(input)
	runtime := NewRuntime(input)
	input.DomesticDomains[0] = "input-changed.example"
	snapshot := runtime.Snapshot()
	snapshot.DomesticDomains[0] = "changed.example"
	snapshot.DomesticCIDRs[0] = "203.0.113.0/24"
	snapshot.ForeignDomains[0] = "changed.example"
	snapshot.ForeignCIDRs[0] = "203.0.113.0/24"
	snapshot.VPNSites[0].Server = "https://changed.example"
	snapshot.ISPProxy.Server = "changed.example"
	if got := runtime.Snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot aliases live configuration: got %+v, want %+v", got, want)
	}
}

func TestRuntimeSaveFailureDoesNotPublishCandidate(t *testing.T) {
	wantErr := errors.New("disk unavailable")
	initial := &Config{PreferredSite: "old", DomesticDomains: []string{"old.example"}}
	var retained *Config
	runtime := newRuntime(initial, func(candidate *Config) error {
		retained = candidate
		return wantErr
	})
	err := runtime.Update(func(candidate *Config) error {
		candidate.PreferredSite = "new"
		candidate.DomesticDomains[0] = "new.example"
		return nil
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("Update() = %v, want %v", err, wantErr)
	}
	retained.DomesticDomains[0] = "retained.example"
	if got := runtime.Snapshot(); !reflect.DeepEqual(got, initial) {
		t.Fatalf("failed save changed live configuration: %+v", got)
	}
}

func TestRuntimeMutationFailureDoesNotSaveOrPublish(t *testing.T) {
	wantErr := errors.New("invalid selection")
	saved := false
	runtime := newRuntime(&Config{PreferredSite: "old"}, func(*Config) error {
		saved = true
		return nil
	})
	err := runtime.Update(func(candidate *Config) error {
		candidate.PreferredSite = "new"
		return wantErr
	})
	if !errors.Is(err, wantErr) || saved || runtime.Snapshot().PreferredSite != "old" {
		t.Fatalf("failed mutation was saved or published: err=%v saved=%v", err, saved)
	}
}

func TestRuntimeSuccessfulUpdateDoesNotRetainCallbackAliases(t *testing.T) {
	var retained *Config
	var saved string
	runtime := newRuntime(&Config{DomesticDomains: []string{"old.example"}}, func(candidate *Config) error {
		saved = candidate.DomesticDomains[0]
		return nil
	})
	if err := runtime.Update(func(candidate *Config) error {
		retained = candidate
		candidate.DomesticDomains[0] = "new.example"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	retained.DomesticDomains[0] = "retained.example"
	if got := runtime.Snapshot().DomesticDomains[0]; got != "new.example" || saved != "new.example" {
		t.Fatalf("published configuration aliases candidate: live=%q saved=%q", got, saved)
	}
}

func TestRuntimeTransientUpdateDoesNotSave(t *testing.T) {
	runtime := newRuntime(&Config{}, func(*Config) error {
		t.Fatal("transient update must not save")
		return nil
	})
	if err := runtime.UpdateRuntime(func(candidate *Config) error {
		candidate.OriginalGateway = "192.0.2.1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := runtime.Snapshot().OriginalGateway; got != "192.0.2.1" {
		t.Fatalf("transient gateway = %q", got)
	}
}

func TestRuntimeConcurrentUpdatesAndSnapshotsAreConsistent(t *testing.T) {
	const writers, iterations = 8, 100
	saves := 0
	check := func(cfg *Config) error {
		if cfg.RouteEntryLimit != cfg.OriginalInterfaceIndex || cfg.OriginalGateway != fmt.Sprint(cfg.RouteEntryLimit) {
			return fmt.Errorf("inconsistent configuration: limit=%d interface=%d gateway=%q", cfg.RouteEntryLimit, cfg.OriginalInterfaceIndex, cfg.OriginalGateway)
		}
		return nil
	}
	runtime := newRuntime(&Config{OriginalGateway: "0"}, func(candidate *Config) error {
		saves++
		return check(candidate)
	})
	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					if err := check(runtime.Snapshot()); err != nil {
						t.Error(err)
						return
					}
				}
			}
		})
	}
	var updates sync.WaitGroup
	for range writers {
		updates.Go(func() {
			for range iterations {
				if err := runtime.Update(func(candidate *Config) error {
					candidate.RouteEntryLimit++
					candidate.OriginalInterfaceIndex = candidate.RouteEntryLimit
					candidate.OriginalGateway = fmt.Sprint(candidate.RouteEntryLimit)
					return nil
				}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	updates.Wait()
	close(stop)
	readers.Wait()
	if got := runtime.Snapshot().RouteEntryLimit; got != writers*iterations || saves != writers*iterations {
		t.Fatalf("lost update: limit=%d saves=%d, want %d", got, saves, writers*iterations)
	}
}
