package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// trustedExecutableRoots 返回允许以管理员身份启动外部工具的目录（SEC1/T1-14）：
// 程序自己的安装目录，以及 Program Files。普通用户在这些目录里没有写权限
// （安装在 Program Files 以外时由安装器收紧 ACL），所以配置文件里的工具路径
// 不能借此把任意 exe 以最高权限运行起来。测试里可以替换。
var trustedExecutableRoots = func() []string {
	roots := make([]string, 0, 3)
	if exe, err := os.Executable(); err == nil {
		roots = append(roots, filepath.Dir(exe))
	}
	// Program Files 以 Known Folder 为准，不依赖可能缺失或被改写的环境变量。
	return append(roots, ProgramFilesDirs()...)
}

// OverrideTrustedExecutableRoots 只供其它包的测试使用：替换受信任目录，
// 返回恢复函数。
func OverrideTrustedExecutableRoots(roots []string) (restore func()) {
	previous := trustedExecutableRoots
	copied := append([]string(nil), roots...)
	trustedExecutableRoots = func() []string { return copied }
	return func() { trustedExecutableRoots = previous }
}

// TrustedExecutablePath 把路径转成绝对路径并解析符号链接，确认它是普通文件且
// 位于受信任目录之内，返回规范化后的路径。路径不存在或在受信任目录之外都会报错。
func TrustedExecutablePath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("可执行文件路径为空")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("无法解析可执行文件路径 %s: %w", path, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("可执行文件不可用 %s: %w", path, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("可执行文件不可用 %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("可执行文件路径不是普通文件：%s", path)
	}
	for _, root := range trustedExecutableRoots() {
		if pathWithinRoot(resolved, root) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("拒绝启动安装目录和 Program Files 以外的可执行文件：%s", resolved)
}

func pathWithinRoot(path, root string) bool {
	root = strings.TrimSpace(root)
	if root == "" {
		return false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	if r, err := filepath.EvalSymlinks(rootAbs); err == nil {
		rootAbs = r
	}
	rel, err := filepath.Rel(rootAbs, path)
	if err != nil {
		return false
	}
	// filepath.Rel 在 Windows 上按不区分大小写比较卷名和路径段。
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}
