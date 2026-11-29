package dashboard

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func uniquePipeName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf(`\\.\pipe\AnyConnectSplitTunnel-test-%d`, time.Now().UnixNano())
}

func startTestPipe(t *testing.T, controller *Controller) string {
	t.Helper()
	name := uniquePipeName(t)
	ctx, cancel := context.WithCancel(context.Background())
	if err := controller.startPipeNamed(ctx, name); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	return name
}

func TestPipeServerDispatchesCommand(t *testing.T) {
	disconnected := make(chan struct{}, 1)
	controller := NewController(NewStore(t.TempDir()), Actions{
		OnDisconnect: func() { disconnected <- struct{}{} },
	})
	name := startTestPipe(t, controller)

	client, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Send(Command{Action: ActionDisconnect}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-disconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("command sent over the pipe never reached the action")
	}
}

func TestPipeServerRejectsInvalidCommand(t *testing.T) {
	called := false
	controller := NewController(NewStore(t.TempDir()), Actions{
		OnDisconnect: func() { called = true },
	})
	name := startTestPipe(t, controller)
	client, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// 未知 action 必须在管道入口就被拒绝，不能落到 dispatch。
	if err := client.Send(Command{Action: Action("not_a_real_action")}); err == nil {
		t.Fatal("invalid command was accepted over the pipe")
	}
	if called {
		t.Fatal("invalid command reached the disconnect action")
	}
}

func TestPipeServerAcceptsSequentialConnections(t *testing.T) {
	seen := make(chan struct{}, 4)
	controller := NewController(NewStore(t.TempDir()), Actions{
		OnViewLog: func() { seen <- struct{}{} },
	})
	name := startTestPipe(t, controller)
	for i := 0; i < 3; i++ {
		client, err := DialPipe(name, 3*time.Second)
		if err != nil {
			t.Fatalf("connection %d: %v", i, err)
		}
		if err := client.Send(Command{Action: ActionViewLog}); err != nil {
			t.Fatalf("connection %d: %v", i, err)
		}
		client.Close()
	}
	for i := 0; i < 3; i++ {
		select {
		case <-seen:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d of 3 commands arrived", i)
		}
	}
}

func TestPipeServerRepliesBeforeDispatching(t *testing.T) {
	// quit 这类命令会让进程在 dispatch 里直接退出；服务端必须先回复再执行，
	// 否则客户端只能读到 EOF，会误判为管道不可用并重复投递。
	release := make(chan struct{})
	blocked := make(chan struct{})
	controller := NewController(NewStore(t.TempDir()), Actions{
		OnQuit: func() { close(blocked); <-release },
	})
	name := startTestPipe(t, controller)
	client, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	sent := make(chan error, 1)
	go func() { sent <- client.Send(Command{Action: ActionQuit}) }()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the reply must arrive before the action completes")
	}
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("the action never ran")
	}
	close(release)
}

func TestPipeServerStopsWithContext(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), Actions{})
	name := uniquePipeName(t)
	ctx, cancel := context.WithCancel(context.Background())
	if err := controller.startPipeNamed(ctx, name); err != nil {
		t.Fatal(err)
	}
	first, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	first.Close()

	cancel()
	// 取消之后不再接受新连接：现有实例被断开，且不再创建新实例。
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		client, err := DialPipe(name, 100*time.Millisecond)
		if err != nil {
			return
		}
		client.Close()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("pipe server kept accepting connections after the context was cancelled")
}
