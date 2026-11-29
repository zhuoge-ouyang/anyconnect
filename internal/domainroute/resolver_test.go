package domainroute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHostRoute(t *testing.T) {
	tests := []struct {
		ip   string
		want string
	}{
		{"203.0.113.8", "203.0.113.8/32"},
		{"2001:db8::8", "2001:db8::8/128"},
	}
	for _, tt := range tests {
		got, ok := hostRoute(net.ParseIP(tt.ip))
		if !ok || got != tt.want {
			t.Fatalf("hostRoute(%q) = %q, %v; want %q, true", tt.ip, got, ok, tt.want)
		}
	}
}

func TestResolveContextPreservesOrderAndDeduplicates(t *testing.T) {
	secondDone := make(chan struct{})
	lookup := func(ctx context.Context, domain string) ([]net.IPAddr, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > lookupTimeout {
			t.Error("lookup has no bounded deadline")
		}
		switch domain {
		case "first.example":
			<-secondDone
			return []net.IPAddr{{IP: net.ParseIP("192.0.2.1")}}, nil
		case "second.example":
			close(secondDone)
			return []net.IPAddr{{IP: net.ParseIP("2001:db8::1")}, {IP: net.ParseIP("192.0.2.1")}}, nil
		default:
			return nil, errors.New("fixture lookup failed")
		}
	}
	got := resolveContext(context.Background(), []string{" first.example ", "", "# comment", "second.example", "failed.example"}, lookup)
	want := []string{"192.0.2.1/32", "2001:db8::1/128"}
	if !slices.Equal(got, want) {
		t.Fatalf("routes = %v, want %v", got, want)
	}
}

// 断网时 150 个域名全部解析失败，以前每个域名一行、单次能刷上千行；现在按次汇总成
// 一行，带失败数、总数和前三条样例。
func TestResolveContextAggregatesLookupFailures(t *testing.T) {
	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(previous) })

	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return nil, errors.New("no such host")
	}
	got := resolveContext(context.Background(), []string{"a.example", "b.example", "c.example", "d.example"}, lookup)
	if len(got) != 0 {
		t.Fatalf("routes = %v, want none", got)
	}
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("log lines = %d, want 1 aggregated line: %q", len(lines), logged.String())
	}
	if !strings.Contains(lines[0], "4/4") || !strings.Contains(lines[0], "a.example") {
		t.Fatalf("aggregated line = %q, want the failed/total counts and a sample domain", lines[0])
	}
}

func TestResolveContextKeepsQuietWhenEveryLookupSucceeds(t *testing.T) {
	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(previous) })

	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("192.0.2.9")}}, nil
	}
	if got := resolveContext(context.Background(), []string{"ok.example"}, lookup); len(got) != 1 {
		t.Fatalf("routes = %v, want one host route", got)
	}
	if logged.Len() != 0 {
		t.Fatalf("unexpected log output: %q", logged.String())
	}
}
func TestResolveContextCapsConcurrentLookups(t *testing.T) {
	domains := make([]string, 40)
	for index := range domains {
		domains[index] = fmt.Sprintf("domain-%d.example", index)
	}
	started := make(chan struct{}, len(domains))
	release := make(chan struct{})
	var mu sync.Mutex
	active, maximum := 0, 0
	lookup := func(ctx context.Context, domain string) ([]net.IPAddr, error) {
		mu.Lock()
		active++
		maximum = max(maximum, active)
		mu.Unlock()
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		mu.Lock()
		active--
		mu.Unlock()
		return []net.IPAddr{{IP: net.ParseIP("192.0.2.1")}}, nil
	}
	done := make(chan []string, 1)
	go func() { done <- resolveContext(context.Background(), domains, lookup) }()
	for range lookupConcurrency {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("lookups did not run concurrently")
		}
	}
	close(release)
	select {
	case got := <-done:
		if !slices.Equal(got, []string{"192.0.2.1/32"}) || maximum != lookupConcurrency {
			t.Fatalf("routes=%v maximum concurrent lookups=%d", got, maximum)
		}
	case <-time.After(time.Second):
		t.Fatal("resolver did not finish")
	}
}

func TestResolveContextCancellationStopsWholeResolution(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 100)
	lookup := func(ctx context.Context, domain string) ([]net.IPAddr, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan []string, 1)
	go func() { done <- resolveContext(ctx, make([]string, 0), lookup) }()
	if got := <-done; len(got) != 0 {
		t.Fatalf("empty input = %v", got)
	}
	domains := make([]string, 100)
	for index := range domains {
		domains[index] = fmt.Sprintf("cancel-%d.example", index)
	}
	go func() { done <- resolveContext(ctx, domains, lookup) }()
	for range lookupConcurrency {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("lookups did not start")
		}
	}
	cancel()
	select {
	case got := <-done:
		if got != nil || len(started) != 0 {
			t.Fatalf("canceled resolver returned partial routes or started more jobs: %v remaining=%d", got, len(started))
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not stop lookups")
	}
}
