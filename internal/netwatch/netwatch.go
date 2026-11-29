// Package netwatch 监听 Windows 的网络变化，用来在网络切换或休眠唤醒后
// 主动重连 VPN。
//
// 只检测“变化”，不做判断：收到通知后去抖，再把原因交给上层。判定新网关
// 是否真的变了、要不要重连，都由调用方决定。
package netwatch

import (
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// DefaultDebounce 是事件去抖时长。网络切换时 Windows 会连着发出多条
	// 路由变更，等安静下来再动作，避免连到一半又被新事件打断。
	DefaultDebounce = 3 * time.Second

	deviceNotifyCallback = 2
)

// 电源事件类型，见 powrprof.h / PBT_* 常量。
const (
	powerEventSuspend         = 4
	powerEventResumeSuspend   = 7
	powerEventResumeAutomatic = 18
)

// Options 配置 Watcher。
type Options struct {
	// Debounce 为零时使用 DefaultDebounce。
	Debounce time.Duration
	// OnChange 在去抖结束后调用，reason 是 "route" 或 "resume"。
	// 回调在 Watcher 自己的 goroutine 里执行，不要在里面做长时间阻塞的操作。
	OnChange func(reason string)
}

// Watcher 注册路由变化和休眠/唤醒通知。
type Watcher struct {
	opts     Options
	events   chan string
	stop     chan struct{}
	stopOnce sync.Once
	closed   atomic.Bool
	started  atomic.Bool
	// dropLogged 保证“去抖队列已满”每次溢出只记一行日志。
	dropLogged atomic.Bool

	routeHandle windows.Handle
	powerHandle uintptr
	// 回调指针和订阅参数必须一直存活，否则 Windows 会调用已释放的 Go 闭包。
	callbacks []uintptr
	params    deviceNotifySubscribeParameters
}

type deviceNotifySubscribeParameters struct {
	Callback uintptr
	Context  uintptr
}

var (
	modPowrProf   = windows.NewLazySystemDLL("powrprof.dll")
	procPowerReg  = modPowrProf.NewProc("PowerRegisterSuspendResumeNotification")
	procPowerUnre = modPowrProf.NewProc("PowerUnregisterSuspendResumeNotification")
)

// New 创建 Watcher。Start 之前不会注册任何系统通知。
func New(opts Options) *Watcher {
	if opts.Debounce <= 0 {
		opts.Debounce = DefaultDebounce
	}
	return &Watcher{
		opts:   opts,
		events: make(chan string, 8),
		stop:   make(chan struct{}),
	}
}

// Start 注册通知。路由通知失败会返回错误；电源通知失败只记日志，
// 因为路由通知本身已经能覆盖大部分网络切换。
func (w *Watcher) Start() error {
	if !w.started.CompareAndSwap(false, true) {
		return nil
	}
	go w.loop()
	routeErr := w.watchRoutes()
	if err := w.watchPower(); err != nil {
		log.Printf("[netwatch] suspend/resume notifications unavailable: %v", err)
	}
	return routeErr
}

// Stop 注销通知并停止去抖循环。可以重复调用。
func (w *Watcher) Stop() {
	w.stopOnce.Do(func() {
		w.closed.Store(true)
		close(w.stop)
		if w.routeHandle != 0 {
			if err := windows.CancelMibChangeNotify2(w.routeHandle); err != nil {
				log.Printf("[netwatch] cancel route notifications failed: %v", err)
			}
			w.routeHandle = 0
		}
		if w.powerHandle != 0 {
			procPowerUnre.Call(w.powerHandle)
			w.powerHandle = 0
		}
	})
}

// notify 把一次变化送进去抖队列。队列满时丢弃：反正随后还会有事件，
// 而去抖窗口结束后只需要一个“有变化”的信号。
//
// “队列已满”只记一次日志：一次连接要写上百条路由，每条都会触发一次通知，
// 逐条记录实测能刷出四千多行，把真正有用的日志全埋了。等队列恢复正常再重置，
// 下次溢出还会再记一次。
func (w *Watcher) notify(reason string) {
	if w.closed.Load() {
		return
	}
	select {
	case w.events <- reason:
		w.dropLogged.Store(false)
	default:
		if w.dropLogged.CompareAndSwap(false, true) {
			log.Printf("[netwatch] debounce queue is full; dropping further %s events until it drains", reason)
		}
	}
}

// loop 是去抖循环：每次收到事件就重置计时器，安静满 Debounce 之后回调一次。
func (w *Watcher) loop() {
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	pending := ""
	for {
		select {
		case <-w.stop:
			return
		case reason := <-w.events:
			// 唤醒比路由变化更重要：同一批事件里只要出现过 resume 就按唤醒处理。
			if pending != "resume" {
				pending = reason
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(w.opts.Debounce)
		case <-timer.C:
			if pending == "" {
				continue
			}
			reason := pending
			pending = ""
			if w.opts.OnChange != nil {
				w.opts.OnChange(reason)
			}
		}
	}
}

// watchRoutes 用 NotifyRouteChange2 监听 IPv4 路由表变化。任何路由变化都会
// 触发，包括本程序自己写入分流路由；是否真的需要重连由上层判断。
func (w *Watcher) watchRoutes() error {
	callback := syscall.NewCallback(func(_ uintptr, _ uintptr, _ uintptr) uintptr {
		w.notify("route")
		return 0
	})
	w.callbacks = append(w.callbacks, callback)
	var handle windows.Handle
	if err := windows.NotifyRouteChange2(windows.AF_INET, callback, nil, false, &handle); err != nil {
		return fmt.Errorf("register route change notifications: %w", err)
	}
	w.routeHandle = handle
	return nil
}

// watchPower 用 PowerRegisterSuspendResumeNotification 监听休眠唤醒。
// 回调方式不需要窗口或消息泵，所以不会影响托盘。
func (w *Watcher) watchPower() error {
	callback := syscall.NewCallback(func(_ uintptr, eventType uintptr, _ uintptr) uintptr {
		switch uint32(eventType) {
		case powerEventResumeAutomatic, powerEventResumeSuspend:
			w.notify("resume")
		}
		return 0
	})
	w.callbacks = append(w.callbacks, callback)
	w.params = deviceNotifySubscribeParameters{Callback: callback}
	var handle uintptr
	ret, _, callErr := procPowerReg.Call(
		uintptr(deviceNotifyCallback),
		uintptr(unsafe.Pointer(&w.params)),
		uintptr(unsafe.Pointer(&handle)),
	)
	if ret != 0 {
		return fmt.Errorf("PowerRegisterSuspendResumeNotification failed: error %d (%v)", ret, callErr)
	}
	w.powerHandle = handle
	return nil
}
