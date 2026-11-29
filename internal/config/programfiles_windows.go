package config

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// ProgramFilesDirs 返回本机的 Program Files 目录（含 x86）。
//
// 以 Windows Known Folder API 为准，不看环境变量：环境变量随启动方继承，可能
// 缺失（例如被精简过环境的父进程拉起时，受信任的 vpncli 会被误拒），也可能被
// 改写（这些目录是安全判断的依据）。只有 Known Folder 一个都取不到时才退回
// 环境变量，保证不会因为 API 异常把合法安装全部拒绝。
func ProgramFilesDirs() []string {
	var dirs []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		for _, existing := range dirs {
			if strings.EqualFold(existing, dir) {
				return
			}
		}
		dirs = append(dirs, dir)
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86} {
		if dir, err := windows.KnownFolderPath(id, windows.KF_FLAG_DEFAULT); err == nil {
			add(dir)
		}
	}
	if len(dirs) > 0 {
		return dirs
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		add(os.Getenv(env))
	}
	return dirs
}
