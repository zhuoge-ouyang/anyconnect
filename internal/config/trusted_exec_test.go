package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withTrustedRoots 让测试把受信任目录指到临时目录。
func withTrustedRoots(t *testing.T, roots ...string) {
	t.Helper()
	previous := trustedExecutableRoots
	trustedExecutableRoots = func() []string { return roots }
	t.Cleanup(func() { trustedExecutableRoots = previous })
}

func writeFakeExe(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("isolated test executable"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTrustedExecutablePath(t *testing.T) {
	base := t.TempDir()
	install := filepath.Join(base, "Install")
	programFiles := filepath.Join(base, "Program Files")
	user := filepath.Join(base, "Users", "me")
	withTrustedRoots(t, install, programFiles)

	inInstall := writeFakeExe(t, filepath.Join(install, "tools", "sing-box.exe"))
	inProgramFiles := writeFakeExe(t, filepath.Join(programFiles, "OpenConnect", "openconnect.exe"))
	inUser := writeFakeExe(t, filepath.Join(user, "evil.exe"))

	if got, err := TrustedExecutablePath(inInstall); err != nil || !strings.EqualFold(got, inInstall) {
		t.Fatalf("install dir: %q, %v", got, err)
	}
	// 大小写不同也必须识别为同一目录。
	if _, err := TrustedExecutablePath(strings.ToUpper(inProgramFiles)); err != nil {
		t.Fatalf("Program Files (upper case): %v", err)
	}
	if _, err := TrustedExecutablePath(inUser); err == nil {
		t.Fatal("user directory executable accepted")
	}
	traversal := filepath.Join(install, "..", "Users", "me", "evil.exe")
	if _, err := TrustedExecutablePath(traversal); err == nil {
		t.Fatal(".. traversal out of install dir accepted")
	}
	// 根目录前缀相同但不是子目录（Install2）也不能放行。
	sibling := writeFakeExe(t, filepath.Join(base, "Install2", "x.exe"))
	if _, err := TrustedExecutablePath(sibling); err == nil {
		t.Fatal("sibling directory sharing a name prefix accepted")
	}
	if _, err := TrustedExecutablePath(install); err == nil {
		t.Fatal("directory accepted as executable")
	}

	link := filepath.Join(install, "link.exe")
	if err := os.Symlink(inUser, link); err != nil {
		t.Logf("symlink not supported here (%v); skipping symlink case", err)
	} else if _, err := TrustedExecutablePath(link); err == nil {
		t.Fatal("symlink inside install dir pointing outside accepted")
	}
}

func TestResolveVPNCLIPathRejectsUntrustedConfiguredFile(t *testing.T) {
	trusted := t.TempDir()
	withTrustedRoots(t, trusted)
	untrusted := writeFakeExe(t, filepath.Join(t.TempDir(), "vpncli.exe"))
	installed := writeFakeExe(t, filepath.Join(trusted, "vpncli.exe"))

	got, err := resolveVPNCLIPath(untrusted, []string{installed})
	if err != nil || got != installed {
		t.Fatalf("resolveVPNCLIPath() = %q, %v; want fallback to trusted %q", got, err, installed)
	}
	got, err = resolveVPNCLIPath(untrusted, nil)
	if got != "" || err == nil || !strings.Contains(err.Error(), "不受信任") {
		t.Fatalf("resolveVPNCLIPath() = %q, %v; want untrusted error", got, err)
	}
}
