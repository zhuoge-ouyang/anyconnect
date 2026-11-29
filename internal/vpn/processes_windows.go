package vpn

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The snapshot identifies candidates by name only. Their executable paths are
// checked on the same handles used to terminate them, so unrelated names and
// reused process IDs cannot widen the cleanup scope.
func killConflictingProcessesContext(ctx context.Context, cliPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if cliPath == "" {
		return nil
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return fmt.Errorf("list Cisco UI/CLI processes: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	killed := false
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := windows.UTF16ToString(entry.ExeFile[:])
		if !isCiscoConflictProcessName(name) {
			continue
		}
		terminated, terminateErr := terminateCiscoConflictProcess(cliPath, name, entry.ProcessID)
		if terminateErr != nil {
			return terminateErr
		}
		killed = killed || terminated
	}
	if err != nil && !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return fmt.Errorf("enumerate Cisco UI/CLI processes: %w", err)
	}
	if killed {
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func terminateCiscoConflictProcess(cliPath, name string, pid uint32) (bool, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		// An exited or inaccessible process has no confirmed installation path.
		return false, nil
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, 32768)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return false, nil
	}
	processPath := windows.UTF16ToString(buffer[:size])
	if !isCiscoConflictProcess(cliPath, name, processPath) {
		return false, nil
	}
	if err := windows.TerminateProcess(handle, 1); err != nil {
		return false, fmt.Errorf("terminate conflicting Cisco process %s (%d): %w", name, pid, err)
	}
	log.Printf("Killed conflicting Cisco process: %s (%d)", name, pid)
	return true, nil
}

func isCiscoConflictProcessName(name string) bool {
	switch strings.ToLower(name) {
	case "vpnui.exe", "vpncli.exe", "csc_ui.exe":
		return true
	}
	return false
}

func isCiscoConflictProcess(cliPath, name, processPath string) bool {
	if !filepath.IsAbs(cliPath) || !filepath.IsAbs(processPath) || !isCiscoConflictProcessName(name) {
		return false
	}
	root := filepath.Dir(filepath.Clean(cliPath))
	want := filepath.Join(root, name)
	if strings.EqualFold(name, "csc_ui.exe") {
		// Secure Client places its UI in this specific child directory.
		if !strings.EqualFold(filepath.Base(root), "Cisco Secure Client") {
			return false
		}
		want = filepath.Join(root, "UI", "csc_ui.exe")
	}
	return strings.EqualFold(filepath.Clean(processPath), want)
}
