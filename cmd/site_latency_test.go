package main

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/config"
)

func TestSiteDetailsMergesLatestLatency(t *testing.T) {
	sites := []config.VPNSite{{Name: "A", Server: "vpn.example"}, {Name: "B", Server: "vpn2.example"}, {Name: "C", Server: "vpn3.example"}, {Name: "D", Server: "vpn4.example"}}
	measuredAt := time.Now().Add(-3 * time.Minute)
	got := siteDetails(sites, map[string]siteLatency{
		"A": {MS: 42, MeasuredAt: measuredAt},
		"B": {MS: 0, MeasuredAt: measuredAt}, // 0 表示没有有效测量，不应展示成 0ms
		"D": {MeasuredAt: measuredAt, Unreachable: true},
	})
	if len(got) != 4 {
		t.Fatalf("details len = %d, want 4", len(got))
	}
	if got[0].LatencyMS != 42 || got[0].LatencyMeasuredAt.IsZero() || got[0].LatencyUnreachable {
		t.Fatalf("site A = %+v, want 42ms with a timestamp", got[0])
	}
	if got[1].LatencyMS != 0 || !got[1].LatencyMeasuredAt.IsZero() {
		t.Fatalf("site B = %+v, want it dropped for a non-positive measurement", got[1])
	}
	if got[2].LatencyMS != 0 || got[2].LatencyUnreachable {
		t.Fatalf("site C = %+v, want no data for a site that was never measured", got[2])
	}
	if !got[3].LatencyUnreachable || got[3].LatencyMS != 0 || got[3].LatencyMeasuredAt.IsZero() {
		t.Fatalf("site D = %+v, want unreachable with a timestamp", got[3])
	}
}

func TestSiteLatencyStorePersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "site-latency.json")
	store := newSiteLatencyStore(path)
	at := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	reachable := store.record(map[string]siteProbeResult{
		"A": {Latency: 37 * time.Millisecond, OK: true},
		"B": {OK: false},
		"C": {Latency: 200 * time.Microsecond, OK: true}, // 不到 1ms 也算测到
	}, at)
	if reachable != 2 {
		t.Fatalf("reachable = %d, want 2", reachable)
	}
	if err := store.save(); err != nil {
		t.Fatal(err)
	}
	items := newSiteLatencyStore(path).snapshot()
	if got := items["A"]; got.MS != 37 || !got.MeasuredAt.Equal(at) || got.Unreachable {
		t.Fatalf("reloaded A = %+v", got)
	}
	if got := items["B"]; !got.Unreachable || got.MS != 0 {
		t.Fatalf("reloaded B = %+v, want unreachable", got)
	}
	if got := items["C"]; got.MS != 1 {
		t.Fatalf("reloaded C = %+v, want 1ms floor", got)
	}
}

func TestSiteLatencyStoreIgnoresUnusableMeasurements(t *testing.T) {
	store := newSiteLatencyStore(filepath.Join(t.TempDir(), "missing.json"))
	store.set("A", 0, time.Now())
	store.set("", 12, time.Now())
	store.set("B", -5, time.Now())
	if items := store.snapshot(); len(items) != 0 {
		t.Fatalf("snapshot = %v, want empty for unusable measurements", items)
	}
	now := time.Now()
	store.set("C", 88, now)
	items := store.snapshot()
	if got := items["C"]; got.MS != 88 || !got.MeasuredAt.Equal(now) {
		t.Fatalf("stored latency = %+v, want 88ms at %v", got, now)
	}
	// snapshot 必须是副本，调用方改动不能影响缓存。
	items["C"] = siteLatency{MS: 1}
	if got := store.snapshot()["C"].MS; got != 88 {
		t.Fatalf("snapshot leaked the internal map: %d", got)
	}
}

func TestSiteLatencyStoreNilSafety(t *testing.T) {
	var store *siteLatencyStore
	store.set("A", 10, time.Now())
	if got := store.snapshot(); got != nil {
		t.Fatalf("nil store snapshot = %v, want nil", got)
	}
	if store.record(map[string]siteProbeResult{"A": {OK: true}}, time.Now()) != 0 || store.save() != nil {
		t.Fatal("nil store must ignore records and saves")
	}
}

func TestSiteServerAddress(t *testing.T) {
	cases := map[string]string{
		"https://api0081.ciscovnp.com:10000": "api0081.ciscovnp.com:10000",
		"https://vpn.example/group":          "vpn.example:443",
		"vpn.example":                        "vpn.example:443",
		"":                                   "",
	}
	for in, want := range cases {
		if got := siteServerAddress(in); got != want {
			t.Errorf("siteServerAddress(%q) = %q, want %q", in, got, want)
		}
	}
}

// 同一入口只测一次；每个入口取最快的一次；失败的入口标为不可达。
func TestMeasureSiteLatencyDeduplicatesEntriesAndTakesFastest(t *testing.T) {
	sites := []config.VPNSite{
		{Name: "上海", Server: "https://shared.example:10000"},
		{Name: "杭州", Server: "https://shared.example:10000"},
		{Name: "日本", Server: "https://jp.example:10000"},
		{Name: "坏节点", Server: "https://down.example:10000"},
	}
	var mu sync.Mutex
	calls := map[string]int{}
	probe := func(_ context.Context, address string) (time.Duration, error) {
		mu.Lock()
		calls[address]++
		n := calls[address]
		mu.Unlock()
		switch address {
		case "shared.example:10000":
			return time.Duration(50-n*10) * time.Millisecond, nil // 40ms 然后 30ms
		case "jp.example:10000":
			return 80 * time.Millisecond, nil
		default:
			return 0, errors.New("connection refused")
		}
	}
	results := measureSiteLatency(context.Background(), sites, probe, 2)
	if calls["shared.example:10000"] != 2 || calls["jp.example:10000"] != 2 {
		t.Fatalf("probe calls = %v, want 2 per unique entry", calls)
	}
	if results["上海"].Latency != 30*time.Millisecond || results["杭州"].Latency != 30*time.Millisecond || !results["上海"].OK {
		t.Fatalf("shared entry results = %+v %+v, want the fastest attempt for both names", results["上海"], results["杭州"])
	}
	if !results["日本"].OK || results["日本"].Latency != 80*time.Millisecond {
		t.Fatalf("jp result = %+v", results["日本"])
	}
	if r, ok := results["坏节点"]; !ok || r.OK {
		t.Fatalf("failed entry = %+v (present=%v), want recorded as unreachable", r, ok)
	}
}

// 被整体超时打断的入口不能被判成“不可达”，否则一次慢网络会把所有节点标红。
func TestMeasureSiteLatencyDoesNotMarkCancelledEntriesUnreachable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var started atomic.Int32
	probe := func(ctx context.Context, _ string) (time.Duration, error) {
		started.Add(1)
		cancel()
		<-ctx.Done()
		return 0, ctx.Err()
	}
	results := measureSiteLatency(ctx, []config.VPNSite{{Name: "A", Server: "a.example"}}, probe, 2)
	if _, ok := results["A"]; ok || started.Load() == 0 {
		t.Fatalf("cancelled measurement recorded a result: %+v (started=%d)", results, started.Load())
	}
}

// 真实握手：本机起一个监听端口，确认计时和关闭连接都正常（不访问外网）。
//
// 探测目标用字面地址，不用 "localhost"：整仓测试并行跑时，解析 localhost
// 会去问 Windows DNS 客户端，偶尔超过超时，让这个测试变成随机失败。
//
// 不要求延迟严格大于 0：环回握手常常快到两次 time.Now() 落在同一个时钟 tick
// 上，量出来就是 0（本机实测约一半的样本如此）。真实节点不可能这么快，
// 所以这里只要求“握手成功且耗时在超时以内”。
func TestTCPLatencyProbeMeasuresLocalHandshake(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	const probeTimeout = 2 * time.Second
	probe := tcpLatencyProbe(net.ParseIP("127.0.0.1"), probeTimeout)
	for attempt := 0; attempt < 5; attempt++ {
		latency, err := probe(context.Background(), net.JoinHostPort("127.0.0.1", port))
		if err != nil || latency < 0 || latency > probeTimeout {
			t.Fatalf("probe = %v, %v; want a completed local handshake within %s", latency, err, probeTimeout)
		}
	}
	listener.Close()
	if _, err := probe(context.Background(), net.JoinHostPort("127.0.0.1", port)); err == nil {
		t.Fatal("probe against a closed port must fail")
	}
}
