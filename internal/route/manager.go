package route

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	routeMetric       = 5
	netshBatchSize    = 200
	netshBaseTimeout  = 30 * time.Second
	netshPerLineLimit = 250 * time.Millisecond
	netshMaxTimeout   = 2 * time.Minute
	routeCheckSamples = 24
	// routeVerifyAttempts / routeVerifyRetryDelay：写完一批路由后的回读核对，
	// 对“暂时还没生效”的条目再等一小会儿，避免误判成失败。
	routeVerifyAttempts   = 3
	routeVerifyRetryDelay = 40 * time.Millisecond
)

type ProgressFunc func(done, total int)

type routeTask struct {
	cidr   string
	line   string
	family int
	// gateway / interfaceIndex 是这条路由的完整目标，用来在写完后精确回读核对。
	// 只有前缀相同的其他路由不算数。
	gateway        string
	interfaceIndex int
}

func prefixToMask(prefix int) string {
	mask := net.CIDRMask(prefix, 32)
	return fmt.Sprintf("%d.%d.%d.%d", mask[0], mask[1], mask[2], mask[3])
}

func parseCIDR(cidr string) (network string, prefix int, err error) {
	ip, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return "", 0, fmt.Errorf("invalid CIDR: %s", cidr)
	}
	ones, _ := ipNet.Mask.Size()
	return ip.Mask(ipNet.Mask).String(), ones, nil
}

func isIPv4CIDR(cidr string) bool {
	ip, _, err := net.ParseCIDR(strings.TrimSpace(cidr))
	return err == nil && ip.To4() != nil
}

func isIPv6CIDR(cidr string) bool {
	ip, _, err := net.ParseCIDR(strings.TrimSpace(cidr))
	return err == nil && ip.To4() == nil
}

func canonicalCIDR(cidr string) (string, bool) {
	_, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return "", false
	}
	return ipNet.String(), true
}

func canonicalCIDRList(cidrs []string) []string {
	seen := make(map[string]struct{}, len(cidrs))
	result := make([]string, 0, len(cidrs))
	for _, cidr := range cidrs {
		key, ok := canonicalCIDR(cidr)
		if !ok {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

func sameCIDRSet(a, b []string) bool {
	left := canonicalCIDRList(a)
	right := canonicalCIDRList(b)
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func cidrSetCovers(routes, expected []string) bool {
	routeSet := make(map[string]struct{}, len(routes))
	for _, cidr := range canonicalCIDRList(routes) {
		routeSet[cidr] = struct{}{}
	}
	for _, cidr := range canonicalCIDRList(expected) {
		if _, exists := routeSet[cidr]; !exists {
			return false
		}
	}
	return true
}

type cidrBlock struct {
	start  uint32
	prefix int
}

func ipToUint32(ip net.IP) (uint32, bool) {
	v4 := ip.To4()
	if v4 == nil {
		return 0, false
	}
	return uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3]), true
}

func uint32ToIP(v uint32) net.IP {
	return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

func cidrToBlock(cidr string) (cidrBlock, bool) {
	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return cidrBlock{}, false
	}
	start, ok := ipToUint32(ip.Mask(ipNet.Mask))
	if !ok {
		return cidrBlock{}, false
	}
	ones, bits := ipNet.Mask.Size()
	if bits != 32 || ones < 0 || ones > 32 {
		return cidrBlock{}, false
	}
	return cidrBlock{start: start, prefix: ones}, true
}

func (b cidrBlock) String() string {
	return fmt.Sprintf("%s/%d", uint32ToIP(b.start).String(), b.prefix)
}

func (b cidrBlock) size() uint32 {
	if b.prefix == 32 {
		return 1
	}
	return 1 << uint(32-b.prefix)
}

func (b cidrBlock) canMerge(other cidrBlock) bool {
	if b.prefix != other.prefix || b.prefix == 0 {
		return false
	}
	size := b.size()
	if b.start+size != other.start {
		return false
	}
	parentSize := size * 2
	return b.start%parentSize == 0
}

// SummarizeCIDRs merges adjacent IPv4 CIDR ranges and deduplicates IPv6 ranges.
func SummarizeCIDRs(cidrs []string) []string {
	ipv4 := summarizeIPv4CIDRs(cidrs)
	ipv6 := dedupeIPv6CIDRs(cidrs)
	return append(ipv4, ipv6...)
}

func IPv4Only(cidrs []string) []string {
	result := make([]string, 0, len(cidrs))
	for _, cidr := range cidrs {
		if isIPv4CIDR(cidr) {
			result = append(result, cidr)
		}
	}
	return result
}

func ExcludeCIDRsContainingIPs(cidrs []string, ips []net.IP) (filtered []string, excluded []string) {
	protected := make([]net.IP, 0, len(ips))
	for _, ip := range ips {
		if ip == nil {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			protected = append(protected, v4)
			continue
		}
		if v6 := ip.To16(); v6 != nil {
			protected = append(protected, v6)
		}
	}
	if len(protected) == 0 {
		return append([]string(nil), cidrs...), nil
	}

	filtered = make([]string, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
		if err != nil {
			filtered = append(filtered, cidr)
			continue
		}
		if containsAnyIP(ipNet, protected) {
			excluded = append(excluded, cidr)
			continue
		}
		filtered = append(filtered, cidr)
	}
	return filtered, excluded
}

func containsAnyIP(ipNet *net.IPNet, ips []net.IP) bool {
	networkIsV4 := ipNet.IP.To4() != nil
	for _, ip := range ips {
		ipIsV4 := ip.To4() != nil
		if networkIsV4 != ipIsV4 {
			continue
		}
		if ipNet.Contains(ip) {
			return true
		}
	}
	return false
}

func summarizeIPv4CIDRs(cidrs []string) []string {
	blocks := make([]cidrBlock, 0, len(cidrs))
	seen := make(map[string]struct{}, len(cidrs))
	for _, cidr := range cidrs {
		block, ok := cidrToBlock(strings.TrimSpace(cidr))
		if !ok {
			continue
		}
		key := block.String()
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		blocks = append(blocks, block)
	}
	if len(blocks) == 0 {
		return nil
	}

	for {
		sort.Slice(blocks, func(i, j int) bool {
			if blocks[i].start == blocks[j].start {
				return blocks[i].prefix < blocks[j].prefix
			}
			return blocks[i].start < blocks[j].start
		})

		merged := make([]cidrBlock, 0, len(blocks))
		changed := false
		for i := 0; i < len(blocks); i++ {
			if i+1 < len(blocks) && blocks[i].canMerge(blocks[i+1]) {
				merged = append(merged, cidrBlock{start: blocks[i].start, prefix: blocks[i].prefix - 1})
				i++
				changed = true
				continue
			}
			merged = append(merged, blocks[i])
		}
		blocks = merged
		if !changed {
			break
		}
	}

	result := make([]string, 0, len(blocks))
	for _, block := range blocks {
		result = append(result, block.String())
	}
	return result
}

func dedupeIPv6CIDRs(cidrs []string) []string {
	seen := make(map[string]struct{})
	var result []string
	for _, cidr := range cidrs {
		cidr = strings.TrimSpace(cidr)
		if !isIPv6CIDR(cidr) {
			continue
		}
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			continue
		}
		key := ipNet.String()
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

func buildAddCommand(cidr, gateway string) string {
	network, prefix, _ := parseCIDR(cidr)
	mask := prefixToMask(prefix)
	return fmt.Sprintf("route add %s mask %s %s metric %d", network, mask, gateway, routeMetric)
}

func buildDeleteCommand(cidr string) string {
	network, prefix, _ := parseCIDR(cidr)
	mask := prefixToMask(prefix)
	return fmt.Sprintf("route delete %s mask %s", network, mask)
}

func buildAddCommandWithInterface(cidr, gateway string, interfaceIndex int) string {
	base := buildAddCommand(cidr, gateway)
	if interfaceIndex > 0 {
		return fmt.Sprintf("%s if %d", base, interfaceIndex)
	}
	return base
}

func netshAddLine(cidr, gateway string, interfaceIndex int) (string, bool) {
	if isIPv4CIDR(cidr) {
		if gateway == "" || interfaceIndex <= 0 {
			return "", false
		}
		parts := []string{"interface ipv4 add route", "prefix=" + cidr, fmt.Sprintf("interface=%d", interfaceIndex)}
		parts = append(parts, "nexthop="+gateway, fmt.Sprintf("metric=%d", routeMetric), "store=active")
		return strings.Join(parts, " "), true
	}
	if isIPv6CIDR(cidr) {
		if gateway == "" || interfaceIndex <= 0 {
			return "", false
		}
		return fmt.Sprintf("interface ipv6 add route prefix=%s interface=%d nexthop=%s metric=%d store=active",
			cidr, interfaceIndex, gateway, routeMetric), true
	}
	return "", false
}

func netshDeleteLine(cidr, gateway string, interfaceIndex int) (string, bool) {
	if isIPv4CIDR(cidr) {
		if interfaceIndex <= 0 {
			return "", false
		}
		parts := []string{"interface ipv4 delete route", "prefix=" + cidr, fmt.Sprintf("interface=%d", interfaceIndex)}
		if gateway != "" {
			parts = append(parts, "nexthop="+gateway)
		}
		parts = append(parts, "store=active")
		return strings.Join(parts, " "), true
	}
	if isIPv6CIDR(cidr) {
		if interfaceIndex <= 0 {
			return "", false
		}
		parts := []string{"interface ipv6 delete route", "prefix=" + cidr, fmt.Sprintf("interface=%d", interfaceIndex)}
		if gateway != "" {
			parts = append(parts, "nexthop="+gateway)
		}
		parts = append(parts, "store=active")
		return strings.Join(parts, " "), true
	}
	return "", false
}

type Manager struct {
	gateway              string
	interfaceIndex       int
	ipv6Gateway          string
	ipv6InterfaceIndex   int
	dataDir              string
	appliedRoutes        []string
	appliedRouteFamilies map[string]int
	// VPN route target (for domestic_direct mode: foreign whitelist via VPN).
	vpnGateway              string
	vpnInterfaceIndex       int
	appliedVPNRoutes        []string
	appliedVPNRouteFamilies map[string]int
	mu                      sync.Mutex
	scriptRunner            func(context.Context, []string) error
	// routeExists 让测试注入“路由是否存在”的实现；为 nil 时读真实路由表。
	routeExists func(cidr, gateway string, interfaceIndex int) (bool, error)
	// forwardCreate / forwardDelete 让测试注入 IP Helper 的写入实现；为 nil 时用真实 API。
	forwardCreate func([]routeTask) error
	forwardDelete func([]routeTask) error
}

func NewManager(gateway string, interfaceIndex int, ipv6Gateway string, ipv6InterfaceIndex int, dataDir string) *Manager {
	return &Manager{
		gateway:                 gateway,
		interfaceIndex:          interfaceIndex,
		ipv6Gateway:             ipv6Gateway,
		ipv6InterfaceIndex:      ipv6InterfaceIndex,
		dataDir:                 dataDir,
		appliedRouteFamilies:    make(map[string]int),
		appliedVPNRouteFamilies: make(map[string]int),
	}
}

// SetLocalRoute updates the physical default route used for direct/bypass
// routes. Windows may assign a different interface index after reboot or an
// adapter reconnect, so callers should refresh this before a new connection.
func (m *Manager) SetLocalRoute(gateway string, interfaceIndex int, ipv6Gateway string, ipv6InterfaceIndex int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gateway = gateway
	m.interfaceIndex = interfaceIndex
	m.ipv6Gateway = ipv6Gateway
	m.ipv6InterfaceIndex = ipv6InterfaceIndex
}

// SetVPNRouteTarget configures the gateway and interface used for VPN routes
// (foreign whitelist traffic in domestic_direct mode).
func (m *Manager) SetVPNRouteTarget(gateway string, interfaceIndex int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vpnGateway = gateway
	m.vpnInterfaceIndex = interfaceIndex
}

// HasVPNRouteTarget reports whether a VPN gateway/interface has been configured.
func (m *Manager) HasVPNRouteTarget() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.vpnGateway != "" && m.vpnInterfaceIndex > 0
}

func runHidden(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		text := strings.TrimSpace(string(output))
		if text != "" {
			return fmt.Errorf("%w: %s", err, text)
		}
		return err
	}
	return nil
}

func netshTimeout(lineCount int) time.Duration {
	timeout := netshBaseTimeout + time.Duration(lineCount)*netshPerLineLimit
	if timeout > netshMaxTimeout {
		return netshMaxTimeout
	}
	return timeout
}

func runNetshScript(ctx context.Context, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	tmp, err := os.CreateTemp("", "anyconnect-routes-*.netsh")
	if err != nil {
		return err
	}
	path := tmp.Name()
	defer os.Remove(path)
	for _, line := range lines {
		if _, err := tmp.WriteString(line + "\r\n"); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, netshTimeout(len(lines)))
	defer cancel()
	return runHidden(ctx, "netsh", "-f", path)
}

func (m *Manager) runRouteScript(ctx context.Context, lines []string) error {
	if m.scriptRunner != nil {
		return m.scriptRunner(ctx, lines)
	}
	return runNetshScript(ctx, lines)
}

// createRouteTasks 把一批“加路由”任务写进路由表。
//
// 优先用 IP Helper API：一次连接可能要写几百上千条，起 netsh 进程的代价太高，
// 而且 netsh 的错误文本随系统语言变化。API 整体不可用时整批退回 netsh，行为和
// 以前完全一致；只有单条写失败时把错误交给调用方，由它回读核对并逐条重试。
func (m *Manager) createRouteTasks(ctx context.Context, tasks []routeTask) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	create := m.forwardWriter(m.forwardCreate, createRouteEntries)
	if create == nil {
		return m.runRouteScript(ctx, routeTaskLines(tasks))
	}
	if err := create(tasks); err != nil {
		if !routeEntryAPIUnavailable(err) {
			return err
		}
		log.Printf("IP Helper route create unavailable (%v); falling back to netsh", err)
		return m.runRouteScript(ctx, routeTaskLines(tasks))
	}
	log.Printf("Route batch added via IP Helper API: %d route(s)", len(tasks))
	return nil
}

// deleteRouteTasks 是 createRouteTasks 的删除版本，回退策略相同。
func (m *Manager) deleteRouteTasks(ctx context.Context, tasks []routeTask) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	remove := m.forwardWriter(m.forwardDelete, deleteRouteEntries)
	if remove == nil {
		return m.runRouteScript(ctx, routeTaskLines(tasks))
	}
	if err := remove(tasks); err != nil {
		if !routeEntryAPIUnavailable(err) {
			return err
		}
		log.Printf("IP Helper route delete unavailable (%v); falling back to netsh", err)
		return m.runRouteScript(ctx, routeTaskLines(tasks))
	}
	log.Printf("Route batch deleted via IP Helper API: %d route(s)", len(tasks))
	return nil
}

// forwardWriter 选出本次要用的写入实现。返回 nil 表示直接走 netsh：
// 测试只注入了 scriptRunner 时代表“系统路由表不会变”的假环境，不能真写路由。
func (m *Manager) forwardWriter(injected, real func([]routeTask) error) func([]routeTask) error {
	if injected != nil {
		return injected
	}
	if m.scriptRunner != nil {
		return nil
	}
	return real
}

// routeEntryPresent 精确核对“接口 + 前缀 + 下一跳”这条路由是否真的在表里。
// known=false 表示查询本身失败，调用方不应据此判定路由缺失。
func (m *Manager) routeEntryPresent(cidr, gateway string, interfaceIndex int) (present bool, known bool) {
	check := m.routeExists
	if check == nil {
		check = routeEntryExists
	}
	ok, err := check(cidr, gateway, interfaceIndex)
	if err != nil {
		log.Printf("Verify route %s via %s if %d failed: %v", cidr, gateway, interfaceIndex, err)
		return false, false
	}
	return ok, true
}

// batchVerificationEnabled 判断写完一批路由之后是否回读路由表核对。
// netsh -f 有时整体退出码为 0、但部分行其实没写进去，所以生产路径必须核对；
// 测试注入的 scriptRunner 是假的、系统路由表不会变化，回读只会把每条都判成
// 失败，因此只有测试同时注入 routeExists 时才核对。
func (m *Manager) batchVerificationEnabled() bool {
	if m.routeExists != nil {
		return true
	}
	return m.scriptRunner == nil
}

// verifyRouteTasks 回读一批路由的真实状态，返回确认存在的条数和缺失的任务。
// 读表本身失败的条目按“存在”处理：不能因为一次查询异常把正常路由判成失败。
//
// 刚写完的路由不一定立刻出现在 GetIpForwardEntry2 的结果里（netsh 的退出码回来了，
// 但内核还没把条目挂上），所以缺失的条目会隔一小会儿再核一次。否则会被判成失败，
// 上层也就不记录它，断开时更不会去删——实测会留下 0.0.0.0/1 这种路由。
func (m *Manager) verifyRouteTasks(tasks []routeTask) (present int, missing []routeTask) {
	if !m.batchVerificationEnabled() {
		return len(tasks), nil
	}
	missing = append([]routeTask(nil), tasks...)
	for attempt := 0; attempt < routeVerifyAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(routeVerifyRetryDelay)
		}
		still := make([]routeTask, 0, len(missing))
		for _, task := range missing {
			ok, known := m.routeEntryPresent(task.cidr, task.gateway, task.interfaceIndex)
			if !known || ok {
				continue
			}
			still = append(still, task)
		}
		missing = still
		if len(missing) == 0 {
			break
		}
	}
	return len(tasks) - len(missing), missing
}

func routeFamily(cidr string) int {
	if isIPv4CIDR(cidr) {
		return 4
	}
	if isIPv6CIDR(cidr) {
		return 6
	}
	return 0
}

func (m *Manager) appliedRoutesPath() string {
	return filepath.Join(m.dataDir, "applied_routes.json")
}

func (m *Manager) AddRoutes(cidrs []string) (added int, errors int) {
	return m.AddRoutesContext(context.Background(), cidrs, nil)
}

func (m *Manager) AddRoutesContext(ctx context.Context, cidrs []string, progress ProgressFunc) (added int, errors int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.addRoutesLocked(ctx, cidrs, progress, routeTarget{
		gatewayFor:   m.gatewayFor,
		interfaceFor: m.interfaceIndexFor,
		track:        m.trackRoute,
		save:         m.saveAppliedRoutes,
	})
}

// AddVPNRoutes adds routes that point through the VPN gateway/interface (used
// in domestic_direct mode to route foreign whitelist traffic via VPN).
func (m *Manager) AddVPNRoutes(cidrs []string) (added int, errors int) {
	return m.AddVPNRoutesContext(context.Background(), cidrs, nil)
}

func (m *Manager) AddVPNRoutesContext(ctx context.Context, cidrs []string, progress ProgressFunc) (added int, errors int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vpnGateway == "" || m.vpnInterfaceIndex <= 0 {
		log.Printf("Skip VPN route add: VPN route target not configured")
		return 0, len(cidrs)
	}
	return m.addRoutesLocked(ctx, cidrs, progress, routeTarget{
		gatewayFor:   m.vpnGatewayFor,
		interfaceFor: m.vpnInterfaceIndexFor,
		track:        m.trackVPNRoute,
		save:         m.saveAppliedVPNRoutes,
	})
}

// routeTarget describes how to add/track a set of routes for a particular
// gateway target (bypass via original gateway, or VPN).
type routeTarget struct {
	gatewayFor   func(cidr string) string
	interfaceFor func(cidr string) int
	track        func(cidr string, family int)
	save         func()
}

// addRoutesLocked is the shared batch-add implementation. The caller must hold
// m.mu.
func (m *Manager) addRoutesLocked(ctx context.Context, cidrs []string, progress ProgressFunc, t routeTarget) (added int, errors int) {
	cidrs = SummarizeCIDRs(cidrs)
	if len(cidrs) == 0 {
		t.save()
		return 0, 0
	}

	total := len(cidrs)
	done := 0
	reportProgress(progress, done, total)

	tasks := make([]routeTask, 0, len(cidrs))
	for _, cidr := range cidrs {
		gateway := t.gatewayFor(cidr)
		family := routeFamily(cidr)
		if line, ok := netshAddLine(cidr, gateway, t.interfaceFor(cidr)); ok {
			tasks = append(tasks, routeTask{
				cidr:           cidr,
				line:           line,
				family:         family,
				gateway:        gateway,
				interfaceIndex: t.interfaceFor(cidr),
			})
		} else {
			errors++
			done++
			log.Printf("Skipped route %s: missing gateway or interface", cidr)
			reportProgress(progress, done, total)
		}
	}

	for start := 0; start < len(tasks); start += netshBatchSize {
		if err := ctx.Err(); err != nil {
			log.Printf("Route add canceled after %d/%d routes: %v", done, total, err)
			t.save()
			return added, errors
		}

		end := start + netshBatchSize
		if end > len(tasks) {
			end = len(tasks)
		}
		chunk := tasks[start:end]
		saveCleanupCandidates := func() {
			// netsh may have applied only part of this batch before cancellation.
			// Keep every attempted route so cleanup can delete its exact target.
			for _, task := range chunk {
				t.track(task.cidr, task.family)
			}
			t.save()
		}
		pending := chunk
		if err := m.createRouteTasks(ctx, chunk); err == nil {
			// netsh -f 的退出码为 0 不代表每一行都写进去了。回读路由表，
			// 把真正生效的算成功，缺失的留到下面的逐条重试里处理。
			present, missing := m.verifyRouteTasks(chunk)
			if present > 0 {
				for _, task := range chunk {
					if !containsTask(missing, task) {
						added++
						t.track(task.cidr, task.family)
					}
				}
				done += present
				t.save()
				reportProgress(progress, done, total)
			}
			if len(missing) == 0 {
				continue
			}
			log.Printf("Route batch reported success but %d/%d routes are missing, retrying them individually", len(missing), len(chunk))
			pending = missing
		} else if ctx.Err() != nil {
			log.Printf("Route add canceled after %d/%d routes: %v", done, total, ctx.Err())
			saveCleanupCandidates()
			return added, errors
		} else {
			log.Printf("Route batch add failed (%d-%d/%d), retrying individually: %v", start+1, end, len(tasks), err)
		}

		for _, task := range pending {
			if err := ctx.Err(); err != nil {
				log.Printf("Route add canceled after %d/%d routes: %v", done, total, err)
				saveCleanupCandidates()
				return added, errors
			}
			if err := m.createRouteTasks(ctx, []routeTask{task}); err != nil {
				if ctx.Err() != nil {
					log.Printf("Route add canceled after %d/%d routes: %v", done, total, ctx.Err())
					saveCleanupCandidates()
					return added, errors
				}
				if isRouteAlreadyExistsError(err) || routeSatisfied(m.taskPresent(task)) {
					added++
					t.track(task.cidr, task.family)
					done++
					reportProgress(progress, done, total)
					continue
				}
				errors++
				log.Printf("Failed to add route %s: %v", task.cidr, err)
				done++
				reportProgress(progress, done, total)
				continue
			}
			if present, known := m.taskPresent(task); known && !present {
				// 单条 netsh 也返回了 0，但路由表里仍然没有：宁可记一次失败，
				// 也不要让上层以为分流已经完整生效。
				errors++
				log.Printf("Route %s still missing after a successful add command", task.cidr)
				done++
				reportProgress(progress, done, total)
				continue
			}
			added++
			t.track(task.cidr, task.family)
			done++
			reportProgress(progress, done, total)
		}
		t.save()
	}
	t.save()
	return added, errors
}

// taskPresent 用任务自己的目标核对路由是否存在。known=false 表示没法查
// （测试替身或读表失败），调用方按“可以接受”处理。
func (m *Manager) taskPresent(task routeTask) (present bool, known bool) {
	if !m.batchVerificationEnabled() {
		return false, false
	}
	return m.routeEntryPresent(task.cidr, task.gateway, task.interfaceIndex)
}

func containsTask(tasks []routeTask, target routeTask) bool {
	for _, task := range tasks {
		if task.cidr == target.cidr {
			return true
		}
	}
	return false
}

// routeSatisfied 判断一次写入/删除的结果是否可以接受：查到状态就按状态，
// 完全没法查（测试替身或读表失败）时按成功处理，不制造假失败。
func routeSatisfied(present, known bool) bool {
	return !known || present
}

func (m *Manager) RemoveAllRoutes() (removed int, errors int) {
	return m.RemoveAllRoutesContext(context.Background(), nil)
}

func (m *Manager) RemoveAllRoutesContext(ctx context.Context, progress ProgressFunc) (removed int, errors int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	removed, errors = m.removeAllRoutesLocked(ctx, progress)
	vpnRemoved, vpnErrors := m.removeAllVPNRoutesLocked(ctx, progress)
	return removed + vpnRemoved, errors + vpnErrors
}

// removeAllRoutesLocked removes bypass routes (original gateway). The caller
// must hold m.mu.
func (m *Manager) removeAllRoutesLocked(ctx context.Context, progress ProgressFunc) (removed int, errors int) {
	routes := append([]string(nil), m.appliedRoutes...)
	total := len(routes)
	done := 0
	reportProgress(progress, done, total)

	tasks := make([]routeTask, 0, len(routes))
	remaining := make([]routeTask, 0)
	for _, cidr := range routes {
		if line, ok := netshDeleteLine(cidr, m.gatewayFor(cidr), m.interfaceIndexFor(cidr)); ok {
			tasks = append(tasks, routeTask{
				cidr:           cidr,
				line:           line,
				family:         routeFamily(cidr),
				gateway:        m.gatewayFor(cidr),
				interfaceIndex: m.interfaceIndexFor(cidr),
			})
		} else {
			errors++
			remaining = append(remaining, routeTask{cidr: cidr, family: routeFamily(cidr)})
			done++
			reportProgress(progress, done, total)
		}
	}

	removed, errors, remaining = m.removeRoutesBatchLocked(ctx, tasks, remaining, progress, &done, total)
	m.replaceAppliedRoutes(remaining)
	return removed, errors
}

// removeRoutesBatchLocked executes the batch deletion of route tasks. It does
// not touch applied-route tracking; the caller persists the returned remaining
// tasks. The caller must hold m.mu.
func (m *Manager) removeRoutesBatchLocked(
	ctx context.Context,
	tasks []routeTask,
	remaining []routeTask,
	progress ProgressFunc,
	done *int,
	total int,
) (removed int, errors int, finalRemaining []routeTask) {
	for start := 0; start < len(tasks); start += netshBatchSize {
		if err := ctx.Err(); err != nil {
			log.Printf("Route cleanup canceled after %d/%d routes: %v", *done, total, err)
			remaining = append(remaining, tasks[start:]...)
			return removed, errors, remaining
		}

		end := start + netshBatchSize
		if end > len(tasks) {
			end = len(tasks)
		}
		chunk := tasks[start:end]
		pending := chunk
		if err := m.deleteRouteTasks(ctx, chunk); err == nil {
			// 删除同样要回读核对：netsh -f 退出码为 0 不代表每一条都删掉了。
			gone, lingering := m.verifyDeletedTasks(chunk)
			if gone > 0 {
				removed += gone
				*done += gone
				reportProgress(progress, *done, total)
			}
			if len(lingering) == 0 {
				continue
			}
			log.Printf("Route batch delete reported success but %d/%d routes are still present, retrying them individually", len(lingering), len(chunk))
			pending = lingering
		} else if ctx.Err() != nil {
			log.Printf("Route cleanup canceled after %d/%d routes: %v", *done, total, ctx.Err())
			remaining = append(remaining, tasks[start:]...)
			return removed, errors, remaining
		} else {
			log.Printf("Route batch delete failed (%d-%d/%d), retrying individually: %v", start+1, end, len(tasks), err)
		}

		for _, task := range pending {
			if err := ctx.Err(); err != nil {
				log.Printf("Route cleanup canceled after %d/%d routes: %v", *done, total, err)
				remaining = append(remaining, task)
				remaining = append(remaining, chunkRoutesAfter(chunk, task.cidr)...)
				remaining = append(remaining, tasks[end:]...)
				return removed, errors, remaining
			}
			if err := m.deleteRouteTasks(ctx, []routeTask{task}); err != nil {
				if ctx.Err() != nil {
					log.Printf("Route cleanup canceled after %d/%d routes: %v", *done, total, ctx.Err())
					remaining = append(remaining, task)
					remaining = append(remaining, chunkRoutesAfter(chunk, task.cidr)...)
					remaining = append(remaining, tasks[end:]...)
					return removed, errors, remaining
				}
				if isRouteMissingError(err) || routeSatisfied(m.taskGone(task)) {
					removed++
					*done++
					reportProgress(progress, *done, total)
					continue
				}
				errors++
				remaining = append(remaining, task)
				log.Printf("Failed to delete route %s: %v", task.cidr, err)
				*done++
				reportProgress(progress, *done, total)
				continue
			}
			if present, known := m.taskPresent(task); known && present {
				// 命令返回 0 但路由还在：保留在待清理列表里，不能当作已删除。
				errors++
				remaining = append(remaining, task)
				log.Printf("Route %s is still present after a successful delete command", task.cidr)
				*done++
				reportProgress(progress, *done, total)
				continue
			}
			removed++
			*done++
			reportProgress(progress, *done, total)
		}
	}
	return removed, errors, remaining
}

// taskGone 用任务自己的目标核对路由是否已经不在表里；known=false 表示没法查。
func (m *Manager) taskGone(task routeTask) (gone bool, known bool) {
	present, known := m.taskPresent(task)
	return !present, known
}

// verifyDeletedTasks 回读一批路由的真实状态：确认已消失的条数，以及仍然存在的任务。
func (m *Manager) verifyDeletedTasks(tasks []routeTask) (gone int, lingering []routeTask) {
	if !m.batchVerificationEnabled() {
		return len(tasks), nil
	}
	lingering = append([]routeTask(nil), tasks...)
	for attempt := 0; attempt < routeVerifyAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(routeVerifyRetryDelay)
		}
		still := make([]routeTask, 0, len(lingering))
		for _, task := range lingering {
			present, known := m.taskPresent(task)
			if !known || !present {
				continue
			}
			still = append(still, task)
		}
		lingering = still
		if len(lingering) == 0 {
			break
		}
	}
	return len(tasks) - len(lingering), lingering
}

func reportProgress(progress ProgressFunc, done, total int) {
	if progress != nil {
		progress(done, total)
	}
}

func routeTaskLines(tasks []routeTask) []string {
	lines := make([]string, 0, len(tasks))
	for _, task := range tasks {
		lines = append(lines, task.line)
	}
	return lines
}

func isRouteMissingError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	markers := []string{
		"找不到元素",
		"element not found",
		"object was not found",
		"cannot find the object",
	}
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func isRouteAlreadyExistsError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	markers := []string{
		"对象已存在",
		"already exists",
		"object already exists",
		"the object already exists",
	}
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func sampleCIDRs(cidrs []string, limit int) []string {
	ordered := canonicalCIDRList(cidrs)
	if len(ordered) <= limit {
		return ordered
	}

	ipv4 := make([]string, 0, len(ordered))
	other := make([]string, 0)
	for _, cidr := range ordered {
		if isIPv4CIDR(cidr) {
			ipv4 = append(ipv4, cidr)
			continue
		}
		other = append(other, cidr)
	}
	if len(ipv4) > 0 {
		return evenlySampleCIDRs(ipv4, limit)
	}
	return evenlySampleCIDRs(other, limit)
}

func evenlySampleCIDRs(cidrs []string, limit int) []string {
	if limit <= 0 || len(cidrs) == 0 {
		return nil
	}
	if len(cidrs) <= limit {
		return append([]string(nil), cidrs...)
	}
	if limit == 1 {
		return []string{cidrs[0]}
	}
	samples := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for i := 0; i < limit; i++ {
		idx := i * (len(cidrs) - 1) / (limit - 1)
		cidr := cidrs[idx]
		if _, exists := seen[cidr]; exists {
			continue
		}
		seen[cidr] = struct{}{}
		samples = append(samples, cidr)
	}
	return samples
}

func chunkRoutesAfter(tasks []routeTask, cidr string) []routeTask {
	for i, task := range tasks {
		if task.cidr == cidr {
			return tasks[i+1:]
		}
	}
	return nil
}

func (m *Manager) replaceAppliedRoutes(tasks []routeTask) {
	m.appliedRoutes = nil
	m.appliedRouteFamilies = make(map[string]int, len(tasks))
	for _, task := range tasks {
		if _, exists := m.appliedRouteFamilies[task.cidr]; exists {
			continue
		}
		m.appliedRoutes = append(m.appliedRoutes, task.cidr)
		m.appliedRouteFamilies[task.cidr] = task.family
	}
	m.saveAppliedRoutes()
}

func (m *Manager) interfaceIndexFor(cidr string) int {
	if routeFamily(cidr) == 6 {
		return m.ipv6InterfaceIndex
	}
	return m.interfaceIndex
}

func (m *Manager) gatewayFor(cidr string) string {
	if routeFamily(cidr) == 6 {
		return m.ipv6Gateway
	}
	return m.gateway
}

func (m *Manager) routeApplicable(cidr string) bool {
	switch routeFamily(cidr) {
	case 4:
		return m.gateway != "" && m.interfaceIndex > 0
	case 6:
		return m.ipv6Gateway != "" && m.ipv6InterfaceIndex > 0
	default:
		return false
	}
}

func (m *Manager) applicableCIDRs(cidrs []string) []string {
	result := make([]string, 0, len(cidrs))
	for _, cidr := range cidrs {
		if m.routeApplicable(cidr) {
			result = append(result, cidr)
		}
	}
	return result
}

func (m *Manager) trackRoute(cidr string, family int) {
	if _, exists := m.appliedRouteFamilies[cidr]; exists {
		return
	}
	m.appliedRoutes = append(m.appliedRoutes, cidr)
	m.appliedRouteFamilies[cidr] = family
}

func (m *Manager) saveAppliedRoutes() {
	data, _ := json.Marshal(m.appliedRoutes)
	_ = os.MkdirAll(m.dataDir, 0755)
	_ = os.WriteFile(m.appliedRoutesPath(), data, 0644)
}

func (m *Manager) loadAppliedRoutes() ([]string, bool) {
	data, err := os.ReadFile(m.appliedRoutesPath())
	if err != nil {
		return nil, false
	}
	var routes []string
	if err := json.Unmarshal(data, &routes); err != nil {
		return nil, false
	}
	return routes, true
}

func (m *Manager) appliedVPNRoutesPath() string {
	return filepath.Join(m.dataDir, "applied_vpn_routes.json")
}

// vpnGatewayFor returns the VPN gateway. VPN routes are IPv4-only in the
// Cisco static domestic_direct path (IPv6 split defaults to off).
func (m *Manager) vpnGatewayFor(cidr string) string {
	return m.vpnGateway
}

func (m *Manager) vpnInterfaceIndexFor(cidr string) int {
	return m.vpnInterfaceIndex
}

func (m *Manager) trackVPNRoute(cidr string, family int) {
	if _, exists := m.appliedVPNRouteFamilies[cidr]; exists {
		return
	}
	m.appliedVPNRoutes = append(m.appliedVPNRoutes, cidr)
	m.appliedVPNRouteFamilies[cidr] = family
}

func (m *Manager) saveAppliedVPNRoutes() {
	data, _ := json.Marshal(m.appliedVPNRoutes)
	_ = os.MkdirAll(m.dataDir, 0755)
	_ = os.WriteFile(m.appliedVPNRoutesPath(), data, 0644)
}

func (m *Manager) loadAppliedVPNRoutes() ([]string, bool) {
	data, err := os.ReadFile(m.appliedVPNRoutesPath())
	if err != nil {
		return nil, false
	}
	var routes []string
	if err := json.Unmarshal(data, &routes); err != nil {
		return nil, false
	}
	return routes, true
}

// HasAppliedVPNRoutes reports whether VPN routes are currently applied.
func (m *Manager) HasAppliedVPNRoutes() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.appliedVPNRoutes) > 0
}

// GetAppliedVPNRouteCount returns the number of currently applied VPN routes.
func (m *Manager) GetAppliedVPNRouteCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.appliedVPNRoutes)
}

// RemoveAllVPNRoutesContext removes all VPN routes that were added via
// AddVPNRoutesContext. The caller must not hold m.mu.
func (m *Manager) RemoveAllVPNRoutesContext(ctx context.Context, progress ProgressFunc) (removed int, errors int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removeAllVPNRoutesLocked(ctx, progress)
}

// removeAllVPNRoutesLocked removes VPN routes. The caller must hold m.mu.
func (m *Manager) removeAllVPNRoutesLocked(ctx context.Context, progress ProgressFunc) (removed int, errors int) {
	routes := append([]string(nil), m.appliedVPNRoutes...)
	total := len(routes)
	done := 0
	reportProgress(progress, done, total)

	tasks := make([]routeTask, 0, len(routes))
	remaining := make([]routeTask, 0)
	for _, cidr := range routes {
		if line, ok := netshDeleteLine(cidr, m.vpnGateway, m.vpnInterfaceIndex); ok {
			tasks = append(tasks, routeTask{cidr: cidr, line: line, family: routeFamily(cidr)})
		} else {
			errors++
			remaining = append(remaining, routeTask{cidr: cidr, family: routeFamily(cidr)})
			done++
			reportProgress(progress, done, total)
		}
	}

	removed, errors, remaining = m.removeRoutesBatchLocked(ctx, tasks, remaining, progress, &done, total)
	m.replaceAppliedVPNRoutes(remaining)
	return removed, errors
}

func (m *Manager) replaceAppliedVPNRoutes(tasks []routeTask) {
	m.appliedVPNRoutes = nil
	m.appliedVPNRouteFamilies = make(map[string]int, len(tasks))
	for _, task := range tasks {
		if _, exists := m.appliedVPNRouteFamilies[task.cidr]; exists {
			continue
		}
		m.appliedVPNRoutes = append(m.appliedVPNRoutes, task.cidr)
		m.appliedVPNRouteFamilies[task.cidr] = task.family
	}
	m.saveAppliedVPNRoutes()
}

func (m *Manager) CleanupStaleRoutes() {
	stale, ok := m.loadAppliedRoutes()
	if ok && len(stale) > 0 {
		log.Printf("Cleaning up %d stale routes from previous session", len(stale))
		m.mu.Lock()
		m.appliedRoutes = stale
		m.appliedRouteFamilies = make(map[string]int, len(stale))
		for _, cidr := range stale {
			m.appliedRouteFamilies[cidr] = routeFamily(cidr)
		}
		m.mu.Unlock()
		m.RemoveAllRoutes()
	}
	staleVPN, ok := m.loadAppliedVPNRoutes()
	if ok && len(staleVPN) > 0 {
		log.Printf("Cleaning up %d stale VPN routes from previous session", len(staleVPN))
		m.mu.Lock()
		m.appliedVPNRoutes = staleVPN
		m.appliedVPNRouteFamilies = make(map[string]int, len(staleVPN))
		for _, cidr := range staleVPN {
			m.appliedVPNRouteFamilies[cidr] = routeFamily(cidr)
		}
		m.mu.Unlock()
		_, _ = m.RemoveAllVPNRoutesContext(context.Background(), nil)
	}
}

func (m *Manager) HasAppliedRoutes() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.appliedRoutes) > 0
}

func (m *Manager) ForgetAppliedRoutes() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appliedRoutes = nil
	m.appliedRouteFamilies = make(map[string]int)
	m.saveAppliedRoutes()
	m.appliedVPNRoutes = nil
	m.appliedVPNRouteFamilies = make(map[string]int)
	m.saveAppliedVPNRoutes()
}

func (m *Manager) HasStaleRoutes() bool {
	if stale, ok := m.loadAppliedRoutes(); ok && len(stale) > 0 {
		return true
	}
	if stale, ok := m.loadAppliedVPNRoutes(); ok && len(stale) > 0 {
		return true
	}
	return false
}

func (m *Manager) SavedRoutesMatch(expected []string) bool {
	routes, ok := m.loadAppliedRoutes()
	if !ok {
		return false
	}
	return sameCIDRSet(routes, m.applicableCIDRs(expected))
}

func (m *Manager) SavedRoutesCover(expected []string) bool {
	routes, ok := m.loadAppliedRoutes()
	if !ok {
		return false
	}
	return cidrSetCovers(routes, m.applicableCIDRs(expected))
}

func (m *Manager) AreRoutesApplied(expected []string) (bool, int) {
	routes, ok := m.loadAppliedRoutes()
	if !ok {
		return false, 0
	}
	if len(routes) == 0 {
		return false, 0
	}
	if len(expected) > 0 && !cidrSetCovers(routes, m.applicableCIDRs(expected)) {
		return false, len(routes)
	}

	for _, cidr := range sampleCIDRs(routes, routeCheckSamples) {
		family := routeFamily(cidr)
		if family == 0 {
			return false, len(routes)
		}
		if !m.isRoutePresent(cidr) {
			return false, len(routes)
		}
	}

	m.mu.Lock()
	m.appliedRoutes = routes
	m.appliedRouteFamilies = make(map[string]int, len(routes))
	for _, cidr := range routes {
		m.appliedRouteFamilies[cidr] = routeFamily(cidr)
	}
	m.mu.Unlock()
	return true, len(routes)
}

// isRoutePresent 判断某条直连路由是否在系统表里。用 IP Helper 精确查询
// （接口 + 前缀 + 下一跳），不再启动 `route print` 再去解析本地化文本。
func (m *Manager) isRoutePresent(cidr string) bool {
	present, known := m.routeEntryPresent(cidr, m.gatewayFor(cidr), m.interfaceIndexFor(cidr))
	return known && present
}

func (m *Manager) GetAppliedRouteCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.appliedRoutes)
}
