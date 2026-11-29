package vpn

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"
)

type agentCommandRunner func(context.Context, time.Duration, string, ...string) ([]byte, error)

func ensureAgentServiceForPathContext(ctx context.Context, cliPath string) error {
	return ensureAgentServiceWithRunner(ctx, cliPath, runHiddenWithContextTimeout, waitForAgentService)
}

func agentServiceNames(cliPath string) []string {
	if strings.EqualFold(filepath.Base(filepath.Dir(cliPath)), "Cisco AnyConnect Secure Mobility Client") {
		return []string{"vpnagent", "csc_vpnagent"}
	}
	return []string{"csc_vpnagent", "vpnagent"}
}

func ensureAgentServiceWithRunner(ctx context.Context, cliPath string, run agentCommandRunner, wait func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	serviceName := ""
	state := ""
	for _, name := range agentServiceNames(cliPath) {
		output, err := run(ctx, 3*time.Second, "sc", "query", name)
		if err != nil {
			if serviceCommandExitCode(err, 1060) {
				continue // Only an absent service permits selecting the other installed version.
			}
			return fmt.Errorf("query Cisco VPN service %s: %w", name, err)
		}
		serviceName = name
		state = strings.ToUpper(string(output))
		break
	}
	if serviceName == "" {
		return fmt.Errorf("未找到已安装的 Cisco VPN 后台服务（csc_vpnagent / vpnagent）")
	}
	if strings.Contains(state, "RUNNING") {
		return nil
	}

	startupCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if !strings.Contains(state, "START_PENDING") {
		log.Printf("Cisco VPN service %s not running, attempting to start...", serviceName)
		if _, err := run(startupCtx, 5*time.Second, "sc", "start", serviceName); err != nil && !serviceCommandExitCode(err, 1056) {
			return fmt.Errorf("start Cisco VPN service %s: %w", serviceName, err)
		}
	}
	for {
		if err := startupCtx.Err(); err != nil {
			return fmt.Errorf("wait for Cisco VPN service %s: %w", serviceName, err)
		}
		output, err := run(startupCtx, 3*time.Second, "sc", "query", serviceName)
		if err != nil {
			return fmt.Errorf("query Cisco VPN service %s after start: %w", serviceName, err)
		}
		if strings.Contains(strings.ToUpper(string(output)), "RUNNING") {
			log.Printf("Cisco VPN service %s started successfully", serviceName)
			return nil
		}
		if err := wait(startupCtx); err != nil {
			return fmt.Errorf("wait for Cisco VPN service %s: %w", serviceName, err)
		}
	}
}

func serviceCommandExitCode(err error, code int) bool {
	var exitError interface{ ExitCode() int }
	return errors.As(err, &exitError) && exitError.ExitCode() == code
}

func waitForAgentService(ctx context.Context) error {
	select {
	case <-time.After(time.Second):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
