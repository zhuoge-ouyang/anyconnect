//go:build windows

package installation

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shortcutClassID = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	shortcutLinkID  = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	shortcutFileID  = windows.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// ShortcutMatches reports whether a shortcut starts targetPath without arguments.
// It only reads the saved link; it never resolves the link or starts its target.
func ShortcutMatches(shortcutPath, targetPath string) (bool, error) {
	if _, err := os.Stat(shortcutPath); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	path, err := windows.UTF16PtrFromString(shortcutPath)
	if err != nil {
		return false, err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole32 := windows.NewLazySystemDLL("ole32.dll")
	uninitialize := ole32.NewProc("CoUninitialize")
	hr, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 2) // COINIT_APARTMENTTHREADED
	if hr != 0 && hr != 1 {                                // S_OK and S_FALSE both require CoUninitialize.
		return false, fmt.Errorf("CoInitializeEx failed: 0x%08x", uint32(hr))
	}
	defer uninitialize.Call()

	var link unsafe.Pointer
	hr, _, _ = ole32.NewProc("CoCreateInstance").Call(
		uintptr(unsafe.Pointer(&shortcutClassID)), 0, 1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&shortcutLinkID)), uintptr(unsafe.Pointer(&link)),
	)
	if hr != 0 {
		return false, fmt.Errorf("CoCreateInstance(IShellLink) failed: 0x%08x", uint32(hr))
	}
	linkTable := (*[21]uintptr)(*(*unsafe.Pointer)(link))
	defer syscall.SyscallN(linkTable[2], uintptr(link)) // IUnknown::Release

	var file unsafe.Pointer
	hr, _, _ = syscall.SyscallN(linkTable[0], uintptr(link),
		uintptr(unsafe.Pointer(&shortcutFileID)), uintptr(unsafe.Pointer(&file)))
	if hr != 0 {
		return false, fmt.Errorf("QueryInterface(IPersistFile) failed: 0x%08x", uint32(hr))
	}
	fileTable := (*[7]uintptr)(*(*unsafe.Pointer)(file))
	defer syscall.SyscallN(fileTable[2], uintptr(file))                                                      // IUnknown::Release
	if hr, _, _ = syscall.SyscallN(fileTable[5], uintptr(file), uintptr(unsafe.Pointer(path)), 0); hr != 0 { // Load, STGM_READ
		return false, fmt.Errorf("IPersistFile::Load failed: 0x%08x", uint32(hr))
	}

	// Windows paths and command lines are limited to 32,767 UTF-16 code units.
	const maxShortcutString = 32768 // Includes the terminating NUL.
	var target, arguments [maxShortcutString]uint16
	if hr, _, _ = syscall.SyscallN(linkTable[3], uintptr(link), uintptr(unsafe.Pointer(&target[0])),
		uintptr(len(target)), 0, 4); int32(hr) < 0 { // GetPath, SLGP_RAWPATH
		return false, fmt.Errorf("IShellLink::GetPath failed: 0x%08x", uint32(hr))
	}
	if hr, _, _ = syscall.SyscallN(linkTable[10], uintptr(link), uintptr(unsafe.Pointer(&arguments[0])),
		uintptr(len(arguments))); int32(hr) < 0 { // GetArguments
		return false, fmt.Errorf("IShellLink::GetArguments failed: 0x%08x", uint32(hr))
	}
	actualTarget := windows.UTF16ToString(target[:])
	return actualTarget != "" && windows.UTF16ToString(arguments[:]) == "" &&
		strings.EqualFold(filepath.Clean(actualTarget), filepath.Clean(targetPath)), nil
}
