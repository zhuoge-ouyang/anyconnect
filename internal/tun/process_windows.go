package tun

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const backendStopGrace = 3 * time.Second

func backendProcessAttributes() *syscall.SysProcAttr {
	// CREATE_NO_WINDOW leaves no console for control events. Give each backend
	// its own hidden console, so signalling it cannot reach the desktop app or
	// another VPN. NEW_PROCESS_GROUP is ignored when NEW_CONSOLE is set.
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}

func signalBackendBreak(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	// Attach in a separate, windowless helper: AttachConsole/FreeConsole in the
	// desktop process would change its global console and its signal handlers.
	// The helper is this executable in SignalHelperArg mode (see
	// signal_helper_windows.go); it starts in milliseconds instead of compiling
	// C# through PowerShell on every stop.
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate signal helper: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	helper := exec.CommandContext(ctx, self, SignalHelperArg, strconv.Itoa(cmd.Process.Pid))
	helper.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if output, err := helper.CombinedOutput(); err != nil {
		// Only a PID reaches this helper; no backend output or credentials are
		// included in its bounded error response.
		return fmt.Errorf("send backend CTRL_BREAK: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func stopBackendProcess(cmd *exec.Cmd, done <-chan error) error {
	if cmd == nil || cmd.Process == nil || !processAlive(cmd, done) {
		return nil
	}
	if err := signalBackendBreak(cmd); err != nil {
		log.Printf("Backend pid=%d control signal unavailable; forcing existing process cleanup: %v", cmd.Process.Pid, err)
	} else if done != nil {
		select {
		case <-done:
			return nil
		case <-time.After(backendStopGrace):
			log.Printf("Backend pid=%d did not exit within %s after CTRL_BREAK; forcing existing process cleanup", cmd.Process.Pid, backendStopGrace)
		}
	}
	if !processAlive(cmd, done) {
		return nil
	}
	if err := killProcessTree(cmd); err != nil {
		if !processAlive(cmd, done) {
			return nil
		}
		return err
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(backendStopGrace):
			return fmt.Errorf("backend pid=%d has not finished after forced cleanup", cmd.Process.Pid)
		}
	}
	return nil
}

func waitForInterfaceRemoval(name string, timeout time.Duration, exists func(string) bool) error {
	deadline := time.Now().Add(timeout)
	for exists(name) {
		if time.Now().After(deadline) {
			return fmt.Errorf("TUN interface %s still exists after stopping sing-box (%s)", name, timeout)
		}
		time.Sleep(min(100*time.Millisecond, time.Until(deadline)))
	}
	return nil
}
