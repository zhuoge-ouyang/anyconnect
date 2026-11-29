package tun

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// terminateStaleBackendProcesses 结束命令行含有任一 needle 的 openconnect.exe /
// sing-box.exe，返回结束的进程数。只看这两个进程名，再按命令行确认属于本安装，
// 与原先 PowerShell 版本（Win32_Process + -like '*needle*'）的匹配范围一致。
func terminateStaleBackendProcesses(needles []string) (int, error) {
	if len(needles) == 0 {
		return 0, nil
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, fmt.Errorf("list processes: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	self := uint32(os.Getpid())
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	stopped := 0
	var errs []error
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == self || !isBackendProcessName(windows.UTF16ToString(entry.ExeFile[:])) {
			continue
		}
		killed, killErr := terminateIfCommandLineMatches(entry.ProcessID, needles)
		if killErr != nil {
			errs = append(errs, killErr)
		}
		if killed {
			stopped++
		}
	}
	if err != nil && !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		errs = append(errs, fmt.Errorf("enumerate processes: %w", err))
	}
	return stopped, errors.Join(errs...)
}

func isBackendProcessName(name string) bool {
	switch strings.ToLower(name) {
	case "sing-box.exe", "openconnect.exe":
		return true
	}
	return false
}

func terminateIfCommandLineMatches(pid uint32, needles []string) (bool, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		// 已经退出或无权访问：没有确认过命令行，不能动它。
		return false, nil
	}
	defer windows.CloseHandle(handle)
	commandLine, err := processCommandLine(handle)
	if err != nil || !commandLineMatchesAny(commandLine, needles) {
		return false, nil
	}
	if err := windows.TerminateProcess(handle, 1); err != nil {
		return false, fmt.Errorf("terminate stale backend pid %d: %w", pid, err)
	}
	return true, nil
}

// processCommandLine 读取另一个进程的完整命令行（Windows 8.1 起支持，
// 只需要 PROCESS_QUERY_LIMITED_INFORMATION）。
func processCommandLine(handle windows.Handle) (string, error) {
	size := uint32(2048)
	for attempt := 0; attempt < 4; attempt++ {
		buffer := make([]byte, size)
		var needed uint32
		err := windows.NtQueryInformationProcess(handle, windows.ProcessCommandLineInformation, unsafe.Pointer(&buffer[0]), size, &needed)
		if err == nil {
			return (*windows.NTUnicodeString)(unsafe.Pointer(&buffer[0])).String(), nil
		}
		if needed <= size {
			return "", err
		}
		size = needed
	}
	return "", errors.New("process command line keeps growing")
}
