package tun

import (
	"os"
	"testing"
	"time"
)

// sleeperEnv 让测试二进制以“假后台进程”身份运行：什么也不做，睡一会儿就退出。
// 残留进程清理的测试把测试二进制复制成 sing-box.exe，用它模拟遗留进程。
const sleeperEnv = "ANYCONNECT_TUN_TEST_SLEEPER"

// TestMain 让测试二进制也能充当 CTRL_BREAK 辅助进程：signalBackendBreak 会用
// os.Executable() 以 SignalHelperArg 模式重新启动自身，测试里这个“自身”就是
// 测试二进制。生产环境由 cmd/main.go 在 main() 最开头做同样的处理。
func TestMain(m *testing.M) {
	if handled, code := RunSignalHelperIfRequested(os.Args[1:]); handled {
		os.Exit(code)
	}
	if os.Getenv(sleeperEnv) == "1" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}
