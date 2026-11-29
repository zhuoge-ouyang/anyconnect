package dashboard

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

// DefaultSnapshotPipeName 是快照推送管道。管理台连上之后由主程序主动推帧，
// 不再每秒读一次 dashboard-state.json；文件快照保留为回退路径。
const DefaultSnapshotPipeName = `\\.\pipe\AnyConnectSplitTunnel-snapshot`

// StartSnapshotPush 启动快照推送管道。ctx 结束时断开所有订阅者。
func (c *Controller) StartSnapshotPush(ctx context.Context) error {
	return c.startSnapshotPushNamed(ctx, DefaultSnapshotPipeName)
}

func (c *Controller) startSnapshotPushNamed(ctx context.Context, name string) error {
	server, err := listenNamedPipe(name, c.snapshots.register)
	if err != nil {
		return err
	}
	server.serve(ctx)
	go func() {
		<-ctx.Done()
		c.snapshots.close()
	}()
	return nil
}

type snapshotHub struct {
	mu      sync.Mutex
	clients map[*snapshotClient]struct{}
	closed  bool
	// last 是最近一帧。新订阅者连上时先收到它：管理台先读文件、后连管道，
	// 两者之间发布的状态不能丢。
	last []byte
}

type snapshotClient struct {
	file *os.File
	out  chan []byte
}

func newSnapshotHub() *snapshotHub {
	return &snapshotHub{clients: make(map[*snapshotClient]struct{})}
}

// register 在管道客户端连入时建立订阅。每帧都是完整状态，所以每个客户端只需要
// 一个槽位的队列：慢客户端直接丢旧帧，永远拿最新的。
func (h *snapshotHub) register(handle windows.Handle) {
	file := os.NewFile(uintptr(handle), "dashboard-snapshot-pipe")
	if file == nil {
		_ = windows.CloseHandle(handle)
		return
	}
	client := &snapshotClient{file: file, out: make(chan []byte, 1)}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = windows.DisconnectNamedPipe(handle)
		_ = file.Close()
		return
	}
	h.clients[client] = struct{}{}
	active := len(h.clients)
	if h.last != nil {
		client.out <- h.last
	}
	h.mu.Unlock()
	// 这一行是“管理台到底走推送还是走文件轮询”的实机判据：连上时出现，
	// 断开时再出现一次，排查时不用猜。
	log.Printf("Dashboard snapshot push: client connected (%d active)", active)
	go client.run(h, handle)
}

func (c *snapshotClient) run(h *snapshotHub, handle windows.Handle) {
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		active := len(h.clients)
		h.mu.Unlock()
		log.Printf("Dashboard snapshot push: client disconnected (%d active)", active)
		_ = windows.DisconnectNamedPipe(handle)
		_ = c.file.Close()
	}()
	for frame := range c.out {
		if _, err := c.file.Write(append(frame, '\n')); err != nil {
			return
		}
	}
}

// publish 把一帧快照发给所有订阅者。发送在锁内完成且不阻塞，避免和 close
// 争用同一个 channel。
func (h *snapshotHub) publish(frame []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.last = frame
	for client := range h.clients {
		select {
		case client.out <- frame:
			continue
		default:
		}
		select {
		case <-client.out:
		default:
		}
		select {
		case client.out <- frame:
		default:
		}
	}
}

// PushClients 返回当前已连接（正在收推送）的管理台数量。0 表示管理台还在
// 走文件轮询。日志里已经记录连接/断开，这个方法供诊断和测试使用。
func (c *Controller) PushClients() int {
	if c == nil || c.snapshots == nil {
		return 0
	}
	c.snapshots.mu.Lock()
	defer c.snapshots.mu.Unlock()
	return len(c.snapshots.clients)
}

func (h *snapshotHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for client := range h.clients {
		close(client.out)
	}
	h.clients = nil
}

// publishSnapshot 是 UpdateSnapshot 的推送部分：写文件成功后把同一份快照
// 推给已连接的管理台。
func (c *Controller) publishSnapshot(snapshot Snapshot) {
	if c.snapshots == nil {
		return
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		log.Printf("Failed to encode snapshot for push: %v", err)
		return
	}
	c.snapshots.publish(data)
}
