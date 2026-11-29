package dashboard

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestInteropHold 只在手工互通验证时启用：起一个固定名字的管道服务端并等一条
// 命令，方便用外部客户端（例如 csc 编译的 C# 客户端）连进来验证跨语言帧格式。
func TestInteropHold(t *testing.T) {
	if os.Getenv("ANYCONNECT_PIPE_INTEROP_HOLD") != "1" {
		t.Skip("set ANYCONNECT_PIPE_INTEROP_HOLD=1 to hold the interop pipe open")
	}
	received := make(chan string, 1)
	controller := NewController(NewStore(t.TempDir()), Actions{
		OnViewLog: func() { received <- "view_log" },
	})
	if err := controller.startPipeNamed(context.Background(), `\\.\pipe\AnyConnectSplitTunnel-interop`); err != nil {
		t.Fatal(err)
	}
	select {
	case action := <-received:
		t.Logf("interop command received: %s", action)
	case <-time.After(60 * time.Second):
		t.Fatal("no interop command arrived")
	}
}
