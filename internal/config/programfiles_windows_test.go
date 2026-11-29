package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Program Files 必须来自 Known Folder，不受环境变量影响：清空环境变量后仍能
// 找到，指向别处的伪造值也不会被当成受信任目录。
func TestProgramFilesDirsIgnoreEnvironment(t *testing.T) {
	before := ProgramFilesDirs()
	if len(before) == 0 {
		t.Fatal("no Program Files directory found")
	}
	fake := t.TempDir()
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		t.Setenv(env, fake)
	}
	after := ProgramFilesDirs()
	for _, dir := range after {
		if strings.EqualFold(dir, fake) {
			t.Fatalf("spoofed environment variable became a trusted root: %v", after)
		}
	}
	if len(after) != len(before) {
		t.Fatalf("Program Files dirs changed with the environment: before=%v after=%v", before, after)
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		t.Setenv(env, "")
	}
	if got := ProgramFilesDirs(); len(got) != len(before) {
		t.Fatalf("Program Files dirs lost when environment variables are missing: %v", got)
	}
}

// 环境变量缺失时，Program Files (x86) 下的程序仍然受信任（以前会被误拒）。
func TestTrustedExecutablePathWithoutProgramFilesEnvironment(t *testing.T) {
	var target string
	for _, dir := range ProgramFilesDirs() {
		matches, _ := filepath.Glob(filepath.Join(dir, "*", "*.exe"))
		if len(matches) > 0 {
			target = matches[0]
			break
		}
	}
	if target == "" {
		t.Skip("no executable found under Program Files to check")
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		t.Setenv(env, "")
	}
	if _, err := TrustedExecutablePath(target); err != nil {
		t.Fatalf("TrustedExecutablePath(%s) without environment variables: %v", target, err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
}
