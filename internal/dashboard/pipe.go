package dashboard

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DefaultPipeName 是管理台命令通道的命名管道名。管理台先试管道，连不上再退回
// 文件命令目录——老版本管理台、以及管道不可用的环境仍然能用。
const DefaultPipeName = `\\.\pipe\AnyConnectSplitTunnel-dashboard`

const (
	pipeAccessDuplex       = 0x00000003 // PIPE_ACCESS_DUPLEX
	pipeTypeByte           = 0x00000000
	pipeReadModeByte       = 0x00000000
	pipeWait               = 0x00000000
	pipeUnlimitedInstances = 255
	pipeBufferSize         = 64 * 1024
	// maxPendingPipeInstances 是同时等待连接的实例上限；每个已连接客户端
	// 也占一个槽位，超出的客户端会连接失败并退回文件通道。
	maxPendingPipeInstances = 4
	// maxPipeCommandBytes 是单条命令（一行 JSON）的上限。正常命令只有几百字节，
	// 超出上限的连接直接回复错误并断开，避免无换行的输入无限占用内存。
	maxPipeCommandBytes = 64 * 1024
	// pipeSDDL 只允许 SYSTEM 和 Administrators。主程序以管理员身份运行，管理台由它
	// 启动、继承提权令牌，所以仍能连接；同一账户下未提权的普通进程令牌里的
	// Administrators 是 deny-only，连不上，无法向提权进程投递命令或读取快照。
	pipeSDDL = "D:P(A;;GA;;;SY)(A;;GA;;;BA)"
)

// StartPipe 在后台启动命令管道服务。ctx 结束时关闭监听和现有连接。
func (c *Controller) StartPipe(ctx context.Context) error {
	return c.startPipeNamed(ctx, DefaultPipeName)
}

func (c *Controller) startPipeNamed(ctx context.Context, name string) error {
	server, err := listenNamedPipe(name, c.serveCommandPipe)
	if err != nil {
		return err
	}
	server.serve(ctx)
	return nil
}

// listenNamedPipe 创建一个可复用的命名管道服务端：实例循环、实例上限、关闭
// 处理都在这里，具体每条连接怎么服务由 onConnect 决定。
func listenNamedPipe(name string, onConnect func(handle windows.Handle)) (*namedPipe, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	attrs, err := pipeSecurityAttributes()
	if err != nil {
		return nil, err
	}
	return &namedPipe{ptr: ptr, attrs: attrs, onConnect: onConnect}, nil
}

type namedPipe struct {
	ptr       *uint16
	attrs     *windows.SecurityAttributes
	onConnect func(handle windows.Handle)

	mu      sync.Mutex
	handles []windows.Handle
	closed  bool
}

// serve 在后台跑实例循环，ctx 结束时关闭监听和现有连接。
func (s *namedPipe) serve(ctx context.Context) {
	go s.acceptLoop(ctx)
	go func() {
		<-ctx.Done()
		s.close()
	}()
}

func (s *namedPipe) track(handle windows.Handle) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.handles = append(s.handles, handle)
	return true
}

func (s *namedPipe) untrack(handle windows.Handle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, h := range s.handles {
		if h == handle {
			s.handles = append(s.handles[:i], s.handles[i+1:]...)
			return
		}
	}
}

func (s *namedPipe) close() {
	s.mu.Lock()
	handles := append([]windows.Handle(nil), s.handles...)
	s.handles = nil
	s.closed = true
	s.mu.Unlock()
	for _, h := range handles {
		// 断开阻塞中的 ConnectNamedPipe / Read。
		_ = windows.DisconnectNamedPipe(h)
	}
}

func (s *namedPipe) acceptLoop(ctx context.Context) {
	// 每个实例先创建、再在独立 goroutine 里等连接，这样任何时刻都有待连接
	// 的实例在监听；最多同时保留 maxPendingPipeInstances 个未连接实例，
	// 避免空转创建出大量管道句柄。
	pending := make(chan struct{}, maxPendingPipeInstances)
	for ctx.Err() == nil {
		pending <- struct{}{}
		handle, err := windows.CreateNamedPipe(
			s.ptr,
			pipeAccessDuplex,
			pipeTypeByte|pipeReadModeByte|pipeWait,
			pipeUnlimitedInstances,
			pipeBufferSize,
			pipeBufferSize,
			0,
			s.attrs,
		)
		if err != nil {
			<-pending
			log.Printf("Dashboard command pipe unavailable: %v", err)
			return
		}
		if !s.track(handle) {
			<-pending
			_ = windows.CloseHandle(handle)
			return
		}
		go func(handle windows.Handle) {
			defer func() { <-pending }()
			if err := windows.ConnectNamedPipe(handle, nil); err != nil && err != windows.ERROR_PIPE_CONNECTED {
				s.untrack(handle)
				_ = windows.CloseHandle(handle)
				return
			}
			// onConnect 负责关闭自己接手的句柄。
			s.onConnect(handle)
			s.untrack(handle)
		}(handle)
	}
}

func (c *Controller) serveCommandPipe(handle windows.Handle) {
	file := os.NewFile(uintptr(handle), "dashboard-command-pipe")
	if file == nil {
		_ = windows.CloseHandle(handle)
		return
	}
	// 每次连接使用独立实例。正常关闭保留客户端尚未读取的拒绝回复；
	// 仅服务停止时由 namedPipe.close 强制断开阻塞中的连接。
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, tooLong, err := readPipeLine(reader, maxPipeCommandBytes)
		if tooLong {
			writePipeReply(file, false, fmt.Sprintf("command exceeds %d bytes", maxPipeCommandBytes))
			return
		}
		if len(bytes.TrimSpace(line)) > 0 {
			c.handleCommand(file, line)
		}
		if err != nil {
			return
		}
	}
}

// readPipeLine 读到换行（或读错）为止。累计超过 limit 时丢弃这一行的内容、
// 继续读到行尾，并通过 tooLong 报告；调用方据此拒绝并断开。
func readPipeLine(reader *bufio.Reader, limit int) (line []byte, tooLong bool, err error) {
	for {
		chunk, readErr := reader.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(chunk) > limit {
				tooLong, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}
		return line, tooLong, readErr
	}
}

func (c *Controller) handleCommand(file *os.File, line []byte) {
	var command Command
	if err := json.Unmarshal(bytes.TrimSpace(line), &command); err != nil {
		writePipeReply(file, false, "invalid command: "+err.Error())
		return
	}
	if err := command.Validate(); err != nil {
		writePipeReply(file, false, err.Error())
		return
	}
	// 先回复再执行：quit 这类命令会让进程在 dispatch 里直接退出，
	// 后回复会让客户端读到 EOF，误判成管道不可用并重复投递一次。
	writePipeReply(file, true, "")
	c.dispatchFrom("pipe", command)
}

func writePipeReply(file *os.File, ok bool, message string) {
	reply := struct {
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}{OK: ok, Error: message}
	data, err := json.Marshal(reply)
	if err != nil {
		return
	}
	_, _ = file.Write(append(data, '\n'))
}

// pipeSecurityAttributes 让管道只允许 SYSTEM 和（提权后的）Administrators 连接，
// 见 pipeSDDL。
func pipeSecurityAttributes() (*windows.SecurityAttributes, error) {
	sd, err := windows.SecurityDescriptorFromString(pipeSDDL)
	if err != nil {
		return nil, fmt.Errorf("build pipe security descriptor: %w", err)
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

// PipeClient 是给测试和诊断用的最小客户端：一行一个命令，等一行回复。
type PipeClient struct {
	file   *os.File
	reader *bufio.Reader
}

// DialPipe 在 timeout 内重试连接管道（服务端可能正好在换实例）。
func DialPipe(name string, timeout time.Duration) (*PipeClient, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		handle, err := windows.CreateFile(
			ptr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err == nil {
			file := os.NewFile(uintptr(handle), "dashboard-command-client")
			if file == nil {
				_ = windows.CloseHandle(handle)
				return nil, fmt.Errorf("wrap pipe handle failed")
			}
			return &PipeClient{file: file, reader: bufio.NewReader(file)}, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, lastErr
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (c *PipeClient) Send(command Command) error {
	data, err := json.Marshal(command)
	if err != nil {
		return err
	}
	if _, err := c.file.Write(append(data, '\n')); err != nil {
		return err
	}
	line, err := c.reader.ReadBytes('\n')
	if err != nil {
		return err
	}
	var reply struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(line), &reply); err != nil {
		return err
	}
	if !reply.OK {
		return fmt.Errorf("%s", reply.Error)
	}
	return nil
}

// NextLine 读取一行原始数据，供快照订阅等“只收不发”的客户端使用。
func (c *PipeClient) NextLine() ([]byte, error) {
	line, err := c.reader.ReadBytes('\n')
	return bytes.TrimSpace(line), err
}

func (c *PipeClient) Close() error {
	if c == nil || c.file == nil {
		return nil
	}
	return c.file.Close()
}
