// quitapp 模拟正在运行的旧版主程序：和真实主程序一样通过 dashboard.Store
// 轮询命令目录，收到 quit 后写一个标记文件再退出。覆盖安装测试用它确认
// 安装器发出的退出命令能被主程序原样解析。
package main

import (
	"os"
	"path/filepath"
	"time"

	"github.com/user/anyconnect-split/internal/dashboard"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	dir := filepath.Dir(exe)
	store := dashboard.NewStore(filepath.Join(dir, "data"))
	ignore := len(os.Args) > 1 && os.Args[1] == "ignore"
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if !ignore {
			commands, _ := store.ConsumeCommands()
			for _, c := range commands {
				if c.Action == dashboard.ActionQuit && !c.CreatedAt.IsZero() {
					_ = os.WriteFile(filepath.Join(dir, "graceful.txt"), []byte("quit"), 0644)
					os.Exit(0)
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	os.Exit(3)
}
