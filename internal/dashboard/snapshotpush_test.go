package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strings"
	"testing"
	"time"
)

// PushClients 是实机上“管理台走推送还是文件轮询”的唯一判据：管理台连上后
// 必须变成 1，断开后回到 0，日志里同时留一行连接记录。
func TestSnapshotPushReportsConnectedClients(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), Actions{})
	name := uniquePipeName(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := controller.startSnapshotPushNamed(ctx, name); err != nil {
		t.Fatal(err)
	}

	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(previous)

	if got := controller.PushClients(); got != 0 {
		t.Fatalf("PushClients() = %d before any subscriber, want 0", got)
	}
	subscriber, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for controller.PushClients() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("PushClients() = %d after a subscriber connected, want 1", controller.PushClients())
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = subscriber.Close()
	// 订阅者的管道断开只有在“下一次写帧”时才被发现，所以真实运行里要靠发布
	// 快照把死客户端清掉（主程序每个状态变化都发布，前后不到一秒）。
	if err := controller.UpdateSnapshot(Snapshot{State: "connected"}); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for controller.PushClients() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("PushClients() = %d after the subscriber closed, want 0", controller.PushClients())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(logged.String(), "snapshot push: client connected") {
		t.Fatalf("connection was not logged: %s", logged.String())
	}
}

func TestSnapshotPushDeliversFramesToSubscriber(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), Actions{})
	name := uniquePipeName(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := controller.startSnapshotPushNamed(ctx, name); err != nil {
		t.Fatal(err)
	}

	subscriber, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer subscriber.Close()

	if err := controller.UpdateSnapshot(Snapshot{State: "connected", StatusText: "状态：分流已启用"}); err != nil {
		t.Fatal(err)
	}

	type frameResult struct {
		data []byte
		err  error
	}
	frames := make(chan frameResult, 1)
	go func() {
		data, err := subscriber.NextLine()
		frames <- frameResult{data: data, err: err}
	}()
	select {
	case result := <-frames:
		if result.err != nil {
			t.Fatal(result.err)
		}
		var snapshot Snapshot
		if err := json.Unmarshal(result.data, &snapshot); err != nil {
			t.Fatalf("pushed frame is not a snapshot: %v (%s)", err, result.data)
		}
		if snapshot.State != "connected" || snapshot.StatusText != "状态：分流已启用" {
			t.Fatalf("pushed snapshot = %+v, want the state written to the store", snapshot)
		}
		if snapshot.UpdatedAt.IsZero() {
			t.Fatal("pushed snapshot must carry UpdatedAt")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no snapshot frame arrived over the pipe")
	}
}

func TestSnapshotPushKeepsOnlyTheLatestFrameForSlowSubscriber(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), Actions{})
	name := uniquePipeName(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := controller.startSnapshotPushNamed(ctx, name); err != nil {
		t.Fatal(err)
	}
	subscriber, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer subscriber.Close()

	// 订阅者先不读：连续推三帧，读到的应该是最后一帧。
	for _, state := range []string{"connecting", "connected", "degraded"} {
		if err := controller.UpdateSnapshot(Snapshot{State: state}); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := subscriber.NextLine()
		if err != nil {
			t.Fatal(err)
		}
		var snapshot Snapshot
		if err := json.Unmarshal(data, &snapshot); err != nil {
			t.Fatal(err)
		}
		if snapshot.State == "degraded" {
			return
		}
	}
	t.Fatal("subscriber never received the latest state")
}

// 管理台先读状态文件、再连推送管道；两者之间发布的状态不能丢，所以新订阅者
// 连上后应立即收到最近一帧，而不是等下一次状态变化。
func TestSnapshotPushSendsLatestFrameToNewSubscriber(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), Actions{})
	name := uniquePipeName(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := controller.startSnapshotPushNamed(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := controller.UpdateSnapshot(Snapshot{State: "connected", CurrentSite: "published-before-subscribe"}); err != nil {
		t.Fatal(err)
	}
	subscriber, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer subscriber.Close()
	frames := make(chan []byte, 1)
	go func() {
		data, err := subscriber.NextLine()
		if err == nil {
			frames <- data
		}
	}()
	select {
	case data := <-frames:
		var snapshot Snapshot
		if err := json.Unmarshal(data, &snapshot); err != nil {
			t.Fatal(err)
		}
		if snapshot.CurrentSite != "published-before-subscribe" {
			t.Fatalf("first frame = %+v, want the snapshot published before subscribing", snapshot)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("new subscriber did not receive the latest snapshot")
	}
}

func TestSnapshotPushStopsWithContext(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), Actions{})
	name := uniquePipeName(t)
	ctx, cancel := context.WithCancel(context.Background())
	if err := controller.startSnapshotPushNamed(ctx, name); err != nil {
		t.Fatal(err)
	}
	subscriber, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer subscriber.Close()
	cancel()

	done := make(chan error, 1)
	go func() {
		_, err := subscriber.NextLine()
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("subscriber must see the pipe close after cancellation")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("snapshot pipe did not close after the context was cancelled")
	}
}
