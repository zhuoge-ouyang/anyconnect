package installation

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// directoryAccessSIDs 读回目录 DACL 里的 SID 列表，用来断言收紧后的权限集合。
func directoryAccessSIDs(t *testing.T, path string) (map[string]bool, windows.SECURITY_DESCRIPTOR_CONTROL) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read security info: %v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("read DACL: %v", err)
	}
	if dacl == nil {
		t.Fatal("directory has no DACL, every process could write it")
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatalf("read control: %v", err)
	}
	sids := make(map[string]bool)
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatalf("read ACE %d: %v", i, err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		sids[sid.String()] = true
	}
	return sids, control
}

func TestRestrictDirectoryRemovesInheritedAndBroadAccess(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "dashboard-commands")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	if err := RestrictDirectory(dir); err != nil {
		t.Fatal(err)
	}
	sids, control := directoryAccessSIDs(t, dir)

	userSID, err := CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	for name, sid := range map[string]*windows.SID{"current user": userSID, "SYSTEM": systemSID, "Administrators": adminSID} {
		if !sids[sid.String()] {
			t.Fatalf("restricted directory is missing the %s ACE: %v", name, sids)
		}
	}
	for forbidden, sid := range map[string]string{
		"Everyone":  "S-1-1-0",
		"Users":     "S-1-5-32-545",
		"Anonymous": "S-1-5-7",
	} {
		if sids[sid] {
			t.Fatalf("restricted directory still grants %s (%s)", forbidden, sid)
		}
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("directory DACL must be protected so parent inheritance cannot widen it again")
	}
}

func TestRestrictDirectoryWorksOnExistingChildEntries(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "dashboard-commands")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	if err := RestrictDirectory(dir); err != nil {
		t.Fatal(err)
	}
	// 已经存在的子目录在受保护 DACL 下仍应可写；新建文件也继承新 DACL。
	if err := os.WriteFile(filepath.Join(child, "1-test.json"), []byte("{}"), 0644); err != nil {
		t.Fatalf("restricted directory must remain writable for the current user: %v", err)
	}
	fileSIDs, _ := directoryAccessSIDs(t, filepath.Join(child, "1-test.json"))
	if fileSIDs["S-1-1-0"] {
		t.Fatal("file created after restriction must not grant Everyone")
	}
}

func TestInstallDirNeedsRestriction(t *testing.T) {
	roots := []string{`C:\Program Files`, `C:\Program Files (x86)`}
	cases := map[string]bool{
		`C:\Program Files\AnyConnect Split Tunnel`:       false,
		`c:\program files (x86)\AnyConnect Split Tunnel`: false,
		`D:\Apps\AnyConnect Split Tunnel`:                true,
		`C:\Program Files2\AnyConnect`:                   true,
		`C:\Program Files\..\Users\me\app`:               true,
		`C:\Program Files`:                               true,
	}
	for dir, want := range cases {
		if got := InstallDirNeedsRestriction(dir, roots); got != want {
			t.Errorf("InstallDirNeedsRestriction(%q) = %v, want %v", dir, got, want)
		}
	}
}

func TestRestrictInstallDirectoryGrantsUsersReadExecuteOnly(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("changing the directory owner to Administrators requires an elevated test process")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "anyconnect-split.exe")
	if err := os.WriteFile(exe, []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := RestrictInstallDirectory(dir); err != nil {
		t.Fatal(err)
	}
	sids, control := directoryAccessSIDs(t, dir)
	for _, want := range []string{"S-1-5-18", "S-1-5-32-544", usersSIDString} {
		if !sids[want] {
			t.Fatalf("install directory missing ACE for %s: %v", want, sids)
		}
	}
	if sids["S-1-1-0"] || sids["S-1-5-11"] {
		t.Fatalf("install directory still grants Everyone/Authenticated Users: %v", sids)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("install directory DACL must be protected")
	}
	// 已有文件继承新的权限：Users 只能读和执行。
	sd, err := windows.GetNamedSecurityInfo(exe, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("read file DACL: %v", err)
	}
	const writeBits = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.WRITE_DAC | windows.WRITE_OWNER | windows.DELETE
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if sid.String() == usersSIDString && ace.Mask&writeBits != 0 {
			t.Fatalf("Users ACE on payload file has write access: mask=%#x", ace.Mask)
		}
	}
}

func TestRestrictDirectoryRejectsMissingPath(t *testing.T) {
	if err := RestrictDirectory(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("RestrictDirectory accepted a missing path")
	}
}
