package vpn

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/connectionerr"
	"github.com/user/anyconnect-split/internal/monitor"
)

type vpnCLIProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
}

var connectedCLIProcesses = struct {
	sync.Mutex
	byPath map[string]*vpnCLIProcess
}{byPath: make(map[string]*vpnCLIProcess)}

func sessionCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	// The operation context governs establishment only. An established CLI
	// session belongs to Disconnect, so canceling a completed operation is safe.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	return cmd
}

func watchVPNCLIProcess(cmd *exec.Cmd) *vpnCLIProcess {
	process := &vpnCLIProcess{cmd: cmd, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(process.done)
	}()
	return process
}

func (p *vpnCLIProcess) stop() {
	_ = p.cmd.Process.Kill()
	<-p.done
}

func retainVPNCLIProcess(cliPath string, process *vpnCLIProcess) {
	key := strings.ToLower(filepath.Clean(cliPath))
	connectedCLIProcesses.Lock()
	previous := connectedCLIProcesses.byPath[key]
	connectedCLIProcesses.byPath[key] = process
	connectedCLIProcesses.Unlock()
	if previous != nil && previous != process {
		previous.stop()
	}
}

func stopRetainedVPNCLIProcess(cliPath string) {
	key := strings.ToLower(filepath.Clean(cliPath))
	connectedCLIProcesses.Lock()
	process := connectedCLIProcesses.byPath[key]
	delete(connectedCLIProcesses.byPath, key)
	connectedCLIProcesses.Unlock()
	if process != nil {
		process.stop()
	}
}

func runHiddenWithTimeout(timeout time.Duration, name string, args ...string) ([]byte, error) {
	return runHiddenWithContextTimeout(context.Background(), timeout, name, args...)
}

func runHiddenWithContextTimeout(parent context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return output, fmt.Errorf("%s interrupted: %w", name, ctx.Err())
	}
	return output, err
}

func isVPNAdapterUp() bool {
	return monitor.HasActiveCiscoAdapter()
}

func hasVPNNetworkEvidence() bool {
	return monitor.CiscoSessionEvidence()
}

// PrepareForNewConnectionContext clears a previous Cisco UI/CLI session before
// this app records the local gateway and starts its own VPN connection.
func PrepareForNewConnectionContext(ctx context.Context, cliPath string) {
	if cliPath == "" || ctx.Err() != nil {
		return
	}
	resolved, err := config.ResolveVPNCLIPath(cliPath)
	if err != nil {
		log.Printf("Pre-connect Cisco client unavailable: %v", err)
		return
	}
	if err := ensureAgentServiceForPathContext(ctx, resolved); err != nil {
		log.Printf("Warning: could not ensure Cisco VPN service: %v", err)
	}
	if err := DisconnectContext(ctx, resolved); err != nil {
		log.Printf("Pre-connect disconnect ignored: %v", err)
	}
	if err := killConflictingProcessesContext(ctx, resolved); err != nil {
		log.Printf("Pre-connect process cleanup failed: %v", err)
	}
}

// statusCheckWithTimeout 在独立 goroutine 中运行状态检查，确保不会阻塞调用方
func statusCheckWithTimeout(cliPath string, timeout time.Duration) (bool, error) {
	return statusCheckWithContext(context.Background(), cliPath, timeout)
}

func statusCheckWithContext(parent context.Context, cliPath string, timeout time.Duration) (bool, error) {
	connected, output, err := statusWithOutputContext(parent, cliPath, timeout)
	if connected {
		return true, nil
	}
	if hasVPNNetworkEvidence() {
		log.Printf("vpncli status unavailable, but VPN adapter is up: %s", strings.TrimSpace(output))
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, nil
}

func Connect(cliPath, server, username, password string) error {
	return ConnectContext(context.Background(), cliPath, server, username, password)
}

// ConnectContext establishes a Cisco connection while honoring the caller's
// deadline. The legacy Connect entry point intentionally keeps its old API.
func ConnectContext(ctx context.Context, cliPath, server, username, password string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	resolved, err := config.ResolveVPNCLIPath(cliPath)
	if err != nil {
		return connectionerr.Wrap("tools_missing", "preparing_tools", err)
	}
	cliPath = resolved
	if err := ensureAgentServiceForPathContext(ctx, cliPath); err != nil {
		return connectionerr.Wrap("cisco_service", "preparing_tools", fmt.Errorf("Cisco VPN 后台服务未运行：%w", err))
	}
	// 仅清理同一安装目录的 UI/CLI，避免另一个 Cisco 会话占用客户端。
	if err := killConflictingProcessesContext(ctx, cliPath); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	cmd := sessionCommand(ctx, cliPath, "-s")

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("failed to start vpncli: %w", err)
	}
	process := watchVPNCLIProcess(cmd)
	established := false
	defer func() {
		if !established {
			process.stop()
		}
	}()

	// 发送连接命令
	commands := fmt.Sprintf("connect %s\n%s\n%s\ny\n", server, username, password)
	if _, err := stdin.Write([]byte(commands)); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("failed to send VPN connection input: %w", err)
	}
	if err := stdin.Close(); err != nil {
		return fmt.Errorf("failed to close VPN connection input: %w", err)
	}

	// 不等待 cmd.Wait()，改为轮询 VPN 状态
	// vpncli -s 连接成功后不会退出，会保持会话
	// 我们通过独立调用 vpncli status 来检查是否连接成功

	// 先等几秒让连接建立
	select {
	case <-time.After(5 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}

	// 使用硬性截止时间，确保无论状态检查是否阻塞都能超时退出
	deadline := time.Now().Add(90 * time.Second)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if time.Now().After(deadline) {
			log.Println("VPN connection timed out after 90s")
			return connectionerr.Wrap("stage_timeout", "establishing_tunnel", fmt.Errorf("VPN 连接超时（90秒），请检查网络或换个节点重试"))
		}

		select {
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
		// 使用带超时的状态检查，防止 vpncli status 挂起阻塞整个循环
		connected, err := statusCheckWithContext(ctx, cliPath, 8*time.Second)
		if err != nil {
			log.Printf("Status check error (will retry): %v", err)
			continue
		}
		if connected {
			// 连接成功，让 vpncli -s 在后台继续运行
			// 不要 Kill 它，否则 VPN 会断开
			if err := ctx.Err(); err != nil {
				return err
			}
			retainVPNCLIProcess(cliPath, process)
			established = true
			return nil
		}
	}
}

func Disconnect(cliPath string) error {
	return DisconnectContext(context.Background(), cliPath)
}

func DisconnectContext(parent context.Context, cliPath string) error {
	if cliPath == "" {
		return nil
	}
	if err := parent.Err(); err != nil {
		return err
	}
	resolved, err := config.ResolveVPNCLIPath(cliPath)
	if err != nil {
		return err
	}
	cliPath = resolved
	if err := ensureAgentServiceForPathContext(parent, cliPath); err != nil {
		log.Printf("Warning: disconnect without running Cisco VPN service: %v", err)
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, cliPath, "disconnect")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	output, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		if cleanupErr := killConflictingProcessesContext(parent, cliPath); cleanupErr != nil {
			log.Printf("Disconnect process cleanup failed: %v", cleanupErr)
		}
		return fmt.Errorf("disconnect timed out: %w", ctx.Err())
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("disconnect failed: %s - %w", string(output), err)
	}
	stopRetainedVPNCLIProcess(cliPath)
	return nil
}

func Status(cliPath string) (bool, error) {
	connected, _, err := statusWithOutput(cliPath, 10*time.Second)
	if connected {
		return true, nil
	}
	if hasVPNNetworkEvidence() {
		return true, nil
	}
	return false, err
}

func IsConnected(cliPath string, timeout time.Duration) bool {
	return ConnectionPresence(cliPath, timeout) == monitor.PresenceConnected
}

func ConnectionPresence(cliPath string, timeout time.Duration) monitor.VPNPresence {
	connected, output, err := statusWithOutput(cliPath, timeout)
	if connected {
		return monitor.PresenceConnected
	}
	if presence, ok := statusPresenceFromOutput(output); ok {
		if presence == monitor.PresenceDisconnected && hasVPNNetworkEvidence() {
			log.Printf("vpncli reports disconnected, but VPN network evidence is still present; preserving routes")
			return monitor.PresenceUnknown
		}
		return presence
	}
	if hasVPNNetworkEvidence() {
		if err != nil {
			log.Printf("vpncli status unavailable during monitor check, but VPN adapter is up: %v", err)
		}
		return monitor.PresenceConnected
	}
	if err != nil {
		log.Printf("VPN monitor status check failed: %v; output=%s", err, strings.TrimSpace(output))
		return monitor.PresenceUnknown
	}
	return monitor.PresenceDisconnected
}

func statusPresenceFromOutput(output string) (monitor.VPNPresence, bool) {
	for _, line := range strings.Split(output, "\n") {
		lower := strings.ToLower(line)
		idx := strings.Index(lower, "state:")
		if idx < 0 {
			continue
		}
		stateText := strings.TrimSpace(lower[idx+len("state:"):])
		fields := strings.Fields(stateText)
		if len(fields) == 0 {
			return monitor.PresenceUnknown, true
		}
		state := strings.Trim(fields[0], ".")
		switch state {
		case "connected":
			return monitor.PresenceConnected, true
		case "reconnecting", "connecting":
			return monitor.PresenceConnected, true
		case "disconnecting":
			return monitor.PresenceUnknown, true
		case "disconnected":
			return monitor.PresenceDisconnected, true
		default:
			return monitor.PresenceUnknown, true
		}
	}
	return monitor.PresenceUnknown, false
}

// statusWithOutput 返回连接状态和原始输出（用于诊断）
func statusWithOutput(cliPath string, timeout time.Duration) (bool, string, error) {
	return statusWithOutputContext(context.Background(), cliPath, timeout)
}

func statusWithOutputContext(parent context.Context, cliPath string, timeout time.Duration) (bool, string, error) {
	if err := parent.Err(); err != nil {
		return false, "", err
	}
	resolved, err := config.ResolveVPNCLIPath(cliPath)
	if err != nil {
		return false, "", err
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, resolved, "status")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	output, err := cmd.CombinedOutput()
	outStr := string(output)
	if ctx.Err() == context.DeadlineExceeded {
		return false, outStr, fmt.Errorf("status check timed out: %w", ctx.Err())
	}
	if ctx.Err() != nil {
		return false, outStr, ctx.Err()
	}
	if err != nil {
		return false, outStr, fmt.Errorf("status check failed: %w", err)
	}
	return strings.Contains(strings.ToLower(outStr), "state: connected"), outStr, nil
}
