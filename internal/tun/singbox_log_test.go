package tun

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const noiseLine = "\x1b[31mERROR\x1b[0m[0227] [4081961621 3.92s] connection: connection upload closed: raw-read tcp4 10.0.0.2:56609->1.2.3.4:10375: An existing connection was forcibly closed by the remote host."
const downloadNoiseLine = "ERROR[0448] [571686614 7m23s] connection: connection download closed: raw-read tcp 10.0.0.2:53271->1.2.3.4:5228: An existing connection was forcibly closed by the remote host."
const realError = "ERROR[0027] [3100972288 10.0s] dns: exchange failed for example.com. IN A: context deadline exceeded"

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func collectLog() (*[]string, func(string, ...any)) {
	var lines []string
	return &lines, func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
}

func TestSingBoxLogSummarizesConnectionNoiseAndKeepsRealErrors(t *testing.T) {
	lines, logf := collectLog()
	clock := &fakeClock{t: time.Date(2026, 11, 7, 22, 0, 0, 0, time.Local)}
	input := strings.Join([]string{noiseLine, downloadNoiseLine, realError, noiseLine}, "\n")
	copySingBoxLog(strings.NewReader(input), nil, false, logf, clock.now)

	if len(*lines) != 2 {
		t.Fatalf("log lines = %q, want the real error plus one summary", *lines)
	}
	if !strings.Contains((*lines)[0], "dns: exchange failed") {
		t.Fatalf("real error was not kept: %q", (*lines)[0])
	}
	if !strings.Contains((*lines)[1], "suppressed 3 connection-closed errors since 22:00:00") {
		t.Fatalf("summary = %q", (*lines)[1])
	}
}

func TestSingBoxLogFlushesSummaryEveryInterval(t *testing.T) {
	lines, logf := collectLog()
	clock := &fakeClock{t: time.Date(2026, 11, 7, 22, 0, 0, 0, time.Local)}
	n := &noiseSummary{interval: singBoxNoiseSummaryInterval, now: clock.now, logf: logf}
	n.add()
	clock.t = clock.t.Add(5 * time.Minute)
	n.add()
	if len(*lines) != 0 {
		t.Fatalf("summary flushed too early: %q", *lines)
	}
	clock.t = clock.t.Add(5 * time.Minute)
	n.add()
	if len(*lines) != 1 || !strings.Contains((*lines)[0], "suppressed 3 ") {
		t.Fatalf("summary after interval = %q", *lines)
	}
	n.flush()
	if len(*lines) != 1 {
		t.Fatalf("empty flush must not log: %q", *lines)
	}
}

func TestSingBoxLogKeepsNoiseAtDebugLevel(t *testing.T) {
	if !verboseSingBoxLog("debug") || !verboseSingBoxLog(" TRACE ") || verboseSingBoxLog("warn") || verboseSingBoxLog("") {
		t.Fatal("verboseSingBoxLog levels are wrong")
	}
	lines, logf := collectLog()
	copySingBoxLog(strings.NewReader(noiseLine+"\n"+downloadNoiseLine), nil, true, logf, time.Now)
	if len(*lines) != 2 {
		t.Fatalf("debug level must keep every noise line, got %q", *lines)
	}
}

func TestSingBoxLogStillRedactsISPCredentials(t *testing.T) {
	lines, logf := collectLog()
	proxy := &ISPProxyOptions{Server: "203.0.113.5", Port: 443, Username: "isp-user-name", Password: "isp-secret-pass"}
	copySingBoxLog(strings.NewReader("WARN socks auth isp-user-name:isp-secret-pass failed\n"+noiseLine), proxy, false, logf, time.Now)
	joined := strings.Join(*lines, "\n")
	if strings.Contains(joined, "isp-secret-pass") || strings.Contains(joined, "isp-user-name") {
		t.Fatalf("ISP credentials leaked into log: %q", joined)
	}
	if len(*lines) != 2 {
		t.Fatalf("want redacted line plus summary, got %q", *lines)
	}
}

// 断网时物理网卡消失，sing-box 会对每个连接和每次 DNS 各打一条 ERROR。
// 每类只保留第一条，其余汇总——实测 120 秒能刷 5000 行。
const noInterfaceLine = "ERROR[0092] [448515828 4ms] connection: open connection to 203.0.113.9:443 using outbound/direct[direct-local]: dial tcp 203.0.113.9:443: route ip+net : no such network interface"
const invalidArgLine = "ERROR[0091] [1983684024 1ms] connection: open connection to 203.0.113.9:2117 using outbound/direct[direct-local]: dial tcp 203.0.113.9:2117: An invalid argument was supplied."

func TestSingBoxLogSuppressesInterfaceLossFlood(t *testing.T) {
	lines, logf := collectLog()
	clock := &fakeClock{t: time.Date(2026, 11, 8, 12, 9, 31, 0, time.Local)}
	input := strings.Join([]string{
		noInterfaceLine, noInterfaceLine, noInterfaceLine,
		invalidArgLine, invalidArgLine,
		realError,
		noInterfaceLine,
	}, "\n")
	copySingBoxLog(strings.NewReader(input), nil, false, logf, clock.now)

	joined := strings.Join(*lines, "\n")
	// 第一条“网卡不存在”和第一条“无效参数”各留一条，真实错误照常保留。
	if strings.Count(joined, "no such network interface") != 1 {
		t.Fatalf("want exactly one kept no-interface line, got %q", *lines)
	}
	if strings.Count(joined, "An invalid argument was supplied") != 1 {
		t.Fatalf("want exactly one kept invalid-argument line, got %q", *lines)
	}
	if !strings.Contains(joined, "dns: exchange failed") {
		t.Fatalf("real error was dropped: %q", *lines)
	}
	// 退出时补一条汇总，两种噪音各自计数（第一条已经单独写过，不计入）。
	if !strings.Contains(joined, "suppressed invalid-argument=1 no-such-interface=3") {
		t.Fatalf("interface-loss summary = %q", joined)
	}
}

// 汇总按间隔刷出，而不是只在进程退出时写。
func TestSingBoxLogFlushesInterfaceLossEveryInterval(t *testing.T) {
	lines, logf := collectLog()
	clock := &fakeClock{t: time.Date(2026, 11, 8, 12, 0, 0, 0, time.Local)}
	n := &interfaceNoise{interval: singBoxNoiseSummaryInterval, now: clock.now, logf: logf, suppressed: map[string]int{}, firstKept: map[string]bool{}}
	if n.add("no-such-interface") {
		t.Fatal("the first line of a label must be kept")
	}
	for i := 0; i < 3; i++ {
		if !n.add("no-such-interface") {
			t.Fatal("repeated noise must be suppressed")
		}
	}
	if len(*lines) != 0 {
		t.Fatalf("summary flushed too early: %q", *lines)
	}
	clock.t = clock.t.Add(10 * time.Minute)
	n.add("no-such-interface")
	if len(*lines) != 1 || !strings.Contains((*lines)[0], "suppressed no-such-interface=4") {
		t.Fatalf("summary after interval = %q", *lines)
	}
}

// 1.0.23 实测剩余的 sing-box ERROR 里 80% 是“对端不响应”的拨号超时。按出口分开，
// 每类第一条保留、其余汇总；网卡不可用的行仍归网卡那一类，DNS 失败照常逐条记录。
func TestSingBoxLogSummarizesDialFailuresPerOutbound(t *testing.T) {
	const directTimeout = "ERROR[0171] [1402317323 5.30s] connection: open connection to 203.0.113.9:80 using outbound/direct[direct-local]: dial tcp 203.0.113.9:80: i/o timeout"
	const vpnTimeout = "ERROR[0175] [854932912 5.0s] connection: open connection to 198.51.100.7:5228 using outbound/direct[vpn-direct]: dial tcp 198.51.100.7:5228: i/o timeout"
	const unreachable = "ERROR[0090] [1 2ms] connection: open connection to 203.0.113.9:443 using outbound/direct[direct-local]: connectex: A socket operation was attempted to an unreachable network."
	const canceled = "ERROR[0091] [2 3ms] connection: open connection to 203.0.113.9:443 using outbound/direct[direct-local]: dial tcp 203.0.113.9:443: operation was canceled"
	const dnsFailure = "ERROR[0092] [3 4ms] router: process DNS packet: dial tcp 8.8.8.8:853: connectex: A socket operation was attempted to an unreachable network."
	lines, logf := collectLog()
	clock := &fakeClock{t: time.Date(2026, 11, 8, 20, 52, 33, 0, time.Local)}
	input := strings.Join([]string{
		directTimeout, directTimeout, directTimeout,
		vpnTimeout, vpnTimeout,
		unreachable, unreachable, canceled,
		noInterfaceLine, noInterfaceLine,
		dnsFailure, realError,
	}, "\n")
	copySingBoxLog(strings.NewReader(input), nil, false, logf, clock.now)
	joined := strings.Join(*lines, "\n")
	for _, want := range []string{
		"suppressed dial-timeout/direct=2 dial-timeout/vpn=1 unreachable/direct=1 since 20:52:33 (destination did not answer",
		"suppressed no-such-interface=1 since 20:52:33 (uplink interface unavailable",
		"router: process DNS packet", // DNS 失败不属于拨号噪音，照常保留
		"dns: exchange failed",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("log missing %q:\n%s", want, joined)
		}
	}
	// 每类第一条保留：直连超时、VPN 超时、不可达、取消各 1 条，网卡不可用 1 条。
	if got := strings.Count(joined, "i/o timeout"); got != 2 {
		t.Fatalf("kept %d timeout lines, want one per outbound:\n%s", got, joined)
	}
	if got := len(*lines); got != 9 {
		t.Fatalf("got %d log lines, want 5 first-of-kind + 2 real errors + 2 summaries:\n%s", got, joined)
	}
}

// debug/trace 排障时要逐条保留，不能被汇总吃掉。
func TestSingBoxLogKeepsInterfaceLossAtDebugLevel(t *testing.T) {
	lines, logf := collectLog()
	copySingBoxLog(strings.NewReader(noInterfaceLine+"\n"+noInterfaceLine+"\n"+invalidArgLine), nil, true, logf, time.Now)
	if len(*lines) != 3 {
		t.Fatalf("debug level must keep every interface-loss line, got %q", *lines)
	}
}
