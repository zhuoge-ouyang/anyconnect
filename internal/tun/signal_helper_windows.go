package tun

import (
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"time"

	"golang.org/x/sys/windows"
)

// SignalHelperArg 让主程序以“信号辅助进程”的身份运行：附加到指定后台进程的
// 独立隐藏控制台，发送 CTRL_BREAK，然后退出。
//
// 以前这一步由 PowerShell + Add-Type 现场编译一段 C# 完成，每次 1.5–3 秒，
// 一次断开要停两个进程；现在复用主程序自身，启动只要几十毫秒。附加控制台
// 必须在单独的进程里做：桌面程序自己 AttachConsole/FreeConsole 会改掉它的
// 全局控制台和信号处理。
const SignalHelperArg = "--send-ctrl-break"

var (
	kernel32Console   = windows.NewLazySystemDLL("kernel32.dll")
	procFreeConsole   = kernel32Console.NewProc("FreeConsole")
	procAttachConsole = kernel32Console.NewProc("AttachConsole")
)

// RunSignalHelperIfRequested 处理 SignalHelperArg 模式。必须在 main() 的最开头
// 调用（单实例检查和提权之前）；handled 为 false 时调用方照常启动。
func RunSignalHelperIfRequested(args []string) (handled bool, exitCode int) {
	if len(args) != 2 || args[0] != SignalHelperArg {
		return false, 0
	}
	pid, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil || pid == 0 {
		fmt.Fprintf(os.Stderr, "invalid pid %q\n", args[1])
		return true, 2
	}
	if err := sendConsoleBreak(uint32(pid)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, 1
	}
	return true, 0
}

func sendConsoleBreak(pid uint32) error {
	// CTRL_BREAK 会广播给附加在这个控制台上的所有进程，包括辅助进程自己。
	// 订阅 os.Interrupt 后 Go 运行时会把事件当作已处理，辅助进程不会被结束。
	sink := make(chan os.Signal, 4)
	signal.Notify(sink, os.Interrupt)
	defer signal.Stop(sink)

	_, _, _ = procFreeConsole.Call()
	if ok, _, err := procAttachConsole.Call(uintptr(pid)); ok == 0 {
		return fmt.Errorf("attach console of pid %d: %w", pid, err)
	}
	defer procFreeConsole.Call()
	// 第二个参数是“进程组”。0 表示发给共享这个控制台的全部进程，其中包括
	// 刚附加进来的辅助进程自己：控制台控制事件由系统另起线程投递，辅助进程
	// 拿到事件后可能还来不及处理就先退出，父进程读到 0xC000013A 而不是 0。
	// 后台进程是用 CREATE_NEW_CONSOLE 启动的，它自己就是那个控制台的进程组
	// 组长（组 ID 等于 pid），所以只发给它一个就够了。
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, pid); err != nil {
		return fmt.Errorf("send CTRL_BREAK to pid %d: %w", pid, err)
	}
	// 事件由系统在目标进程里另起线程投递；留一点时间再断开控制台。
	time.Sleep(100 * time.Millisecond)
	return nil
}
