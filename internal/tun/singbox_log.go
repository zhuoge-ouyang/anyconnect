package tun

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/user/anyconnect-split/internal/diagnostics"
)

// singBoxNoiseSummaryInterval 是“连接被关闭”类错误汇总写一次日志的间隔。
const singBoxNoiseSummaryInterval = 10 * time.Minute

// isSingBoxConnectionNoise 识别 sing-box 为每条被对端重置或关闭的代理连接打的
// ERROR 行（"connection upload closed" / "connection download closed"）。
// 正常上网时这类行约占一天日志的 86%，单条没有排障价值，所以只计数汇总。
func isSingBoxConnectionNoise(line string) bool {
	return strings.Contains(line, "connection: connection upload closed") ||
		strings.Contains(line, "connection: connection download closed")
}

// verboseSingBoxLog 为 true 时逐条保留噪音行，排障时把 log_level 设成 debug/trace 即可。
func verboseSingBoxLog(level string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug", "trace":
		return true
	default:
		return false
	}
}

// noiseSummary 只在单个读取 goroutine 里使用，不需要加锁。
type noiseSummary struct {
	interval time.Duration
	now      func() time.Time
	logf     func(string, ...any)
	count    int
	since    time.Time
}

func (n *noiseSummary) add() {
	t := n.now()
	if n.count == 0 {
		n.since = t
	}
	n.count++
	if t.Sub(n.since) >= n.interval {
		n.flush()
	}
}

func (n *noiseSummary) flush() {
	if n.count == 0 {
		return
	}
	n.logf("sing-box: suppressed %d connection-closed errors since %s (normal peer resets; set log_level to debug to log each one)",
		n.count, n.since.Format("15:04:05"))
	n.count = 0
}

// interfaceLossNoiseLabel 识别“物理网卡消失”导致的 sing-box 报错。断网或切换网卡时，
// bind_interface 指向的网卡不存在，sing-box 会对每个连接和每次 DNS 各打一条；
// 实测断网 120 秒能刷 5000 行，把真正有用的日志全埋了。
//
// 这两类错误每类只保留第一条（方便定位），其余计数汇总，和
// “connection ... closed” 用同一套节奏。
func interfaceLossNoiseLabel(line string) string {
	switch {
	case strings.Contains(line, "route ip+net : no such network interface"):
		return "no-such-interface"
	case strings.Contains(line, "An invalid argument was supplied"):
		return "invalid-argument"
	default:
		return ""
	}
}

// dialFailureNoiseLabel 识别“目标本身连不上”的拨号失败：对端不响应（i/o timeout）、
// 网络不可达、应用自己取消。正常上网时每分钟都有几条（1.0.23 实测占剩余 sing-box
// ERROR 的 80%），单条没有排障价值。按出口分开计数：VPN 方向的超时如果突然变多，
// 汇总行里一眼就能看出来；隧道是否真的不通由健康探测负责判断。
func dialFailureNoiseLabel(line string) string {
	if !strings.Contains(line, "connection: open connection to ") {
		return ""
	}
	outbound := "other"
	switch {
	case strings.Contains(line, "[direct-local]"):
		outbound = "direct"
	case strings.Contains(line, "[vpn-direct]"):
		outbound = "vpn"
	}
	switch {
	case strings.Contains(line, "i/o timeout"):
		return "dial-timeout/" + outbound
	case strings.Contains(line, "unreachable network"):
		return "unreachable/" + outbound
	case strings.Contains(line, "operation was canceled"):
		return "canceled/" + outbound
	default:
		return ""
	}
}

// interfaceNoise 汇总按标签分类的噪音：每类第一条照常写，其余按间隔汇总。
// reason 写在汇总行里说明这是哪一类噪音，留空时沿用“网卡不可用”。
type interfaceNoise struct {
	interval   time.Duration
	now        func() time.Time
	logf       func(string, ...any)
	reason     string
	suppressed map[string]int
	firstKept  map[string]bool
	since      time.Time
}

// add 返回 true 表示这条已经被汇总、调用方不要再写日志。
func (n *interfaceNoise) add(label string) bool {
	t := n.now()
	if n.since.IsZero() {
		n.since = t
	}
	if !n.firstKept[label] {
		n.firstKept[label] = true
		return false
	}
	n.suppressed[label]++
	if t.Sub(n.since) >= n.interval {
		n.flush()
	}
	return true
}

func (n *interfaceNoise) flush() {
	if len(n.suppressed) == 0 {
		return
	}
	labels := make([]string, 0, len(n.suppressed))
	for label := range n.suppressed {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	parts := make([]string, 0, len(labels))
	for _, label := range labels {
		parts = append(parts, fmt.Sprintf("%s=%d", label, n.suppressed[label]))
	}
	reason := n.reason
	if reason == "" {
		reason = "uplink interface unavailable"
	}
	n.logf("sing-box: suppressed %s since %s (%s; set log_level to debug to log each one)",
		strings.Join(parts, " "), n.since.Format("15:04:05"), reason)
	n.suppressed = map[string]int{}
	n.since = time.Time{}
}

// copySingBoxLog 把 sing-box 的输出写进日志：保留原有脱敏规则，噪音行按间隔汇总。
func copySingBoxLog(pipe io.Reader, proxy *ISPProxyOptions, keepNoise bool, logf func(string, ...any), now func() time.Time) {
	noise := &noiseSummary{interval: singBoxNoiseSummaryInterval, now: now, logf: logf}
	interfaces := &interfaceNoise{
		interval:   singBoxNoiseSummaryInterval,
		now:        now,
		logf:       logf,
		suppressed: map[string]int{},
		firstKept:  map[string]bool{},
	}
	dials := &interfaceNoise{
		interval:   singBoxNoiseSummaryInterval,
		now:        now,
		logf:       logf,
		reason:     "destination did not answer or dial was canceled",
		suppressed: map[string]int{},
		firstKept:  map[string]bool{},
	}
	defer func() {
		noise.flush()
		interfaces.flush()
		dials.flush()
	}()
	scanner := bufio.NewScanner(pipe)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if !keepNoise {
			if isSingBoxConnectionNoise(line) {
				noise.add()
				continue
			}
			if label := interfaceLossNoiseLabel(line); label != "" {
				if interfaces.add(label) {
					continue
				}
			} else if label := dialFailureNoiseLabel(line); label != "" && dials.add(label) {
				continue
			}
		}
		if proxy != nil {
			logf("sing-box: %s", redactISPLog(line, proxy))
		} else {
			logf("sing-box: %s", diagnostics.Redact(line))
		}
	}
	if err := scanner.Err(); err != nil && proxy != nil {
		logf("sing-box log read failed: %s", redactISPLog(err.Error(), proxy))
	}
}
