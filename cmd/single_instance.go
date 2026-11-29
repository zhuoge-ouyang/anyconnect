package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const instanceMutexName = `Global\SplitTunnelMutex`

// activationRequestFileName 是“请把管理台显示出来”的请求文件。
//
// 为什么不用命名事件：程序以管理员身份运行，事件对象会被标上高完整性级别，
// 普通权限进程即使有 DACL 授权也拿不到 EVENT_MODIFY_STATE（默认是
// NO_WRITE_UP）。所以第二次启动（未提权）改为写一个当前用户可写目录里的
// 小文件，由已提权的实例轮询读取。
const activationRequestFileName = "anyconnect-split-activate.txt"

// activationPollInterval 是轮询周期，测试里会调小。
var activationPollInterval = time.Second

// activationRequestDir 让测试把请求文件指到临时目录。
var activationRequestDir string

// instanceMutex 必须持有到进程结束。关闭最后一个句柄会让互斥量对象消失，
// 之后再启动的实例就会拿到 ERROR_ALREADY_EXISTS 以外的结果，误判成“没有实例”。
var instanceMutex windows.Handle

func ensureSingleInstance() {
	name, _ := windows.UTF16PtrFromString(instanceMutexName)
	handle, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		// ERROR_ALREADY_EXISTS 也会走到这里：已经有一个实例在运行。
		os.Exit(0)
	}
	instanceMutex = handle
}

// instanceMutexExists 用只读权限（SYNCHRONIZE）打开单实例互斥量。
// 普通权限进程也能做这个检查，所以可以在提权之前判断有没有实例在运行。
func instanceMutexExists(name string) bool {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	handle, err := windows.OpenMutex(windows.SYNCHRONIZE, false, ptr)
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(handle)
	return true
}

func runningInstanceExists() bool {
	return instanceMutexExists(instanceMutexName)
}

func activationRequestPath() (string, error) {
	dir := activationRequestDir
	if dir == "" {
		cacheDir, err := os.UserCacheDir()
		if err == nil && cacheDir != "" {
			dir = cacheDir
		} else {
			dir = os.TempDir()
		}
	}
	return filepath.Join(dir, activationRequestFileName), nil
}

// readActivationRequest 返回请求文件的当前内容；文件不存在时返回空串。
func readActivationRequest() string {
	path, err := activationRequestPath()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// requestDashboardActivation 请求已在运行的实例显示管理台。
// 内容带时间戳和 PID，保证每次请求都不一样，轮询方据此判断“有新请求”。
func requestDashboardActivation() error {
	path, err := activationRequestPath()
	if err != nil {
		return err
	}
	payload := fmt.Sprintf("%s %d\n", time.Now().UTC().Format(time.RFC3339Nano), os.Getpid())
	return os.WriteFile(path, []byte(payload), 0644)
}

// pollActivationRequest 比较请求文件内容。返回新的基线内容和是否触发了激活。
func pollActivationRequest(path, last string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return last, false
	}
	current := strings.TrimSpace(string(data))
	if current == "" || current == last {
		return last, false
	}
	return current, true
}

// watchDashboardActivation 轮询请求文件，收到新请求时调用 activate。
// baseline 是进程启动时的文件内容，用来忽略上一次运行留下的旧请求。
func watchDashboardActivation(baseline string, activate func()) {
	path, err := activationRequestPath()
	if err != nil {
		log.Printf("Activation request path unavailable: %v", err)
		return
	}
	go func() {
		last := baseline
		ticker := time.NewTicker(activationPollInterval)
		defer ticker.Stop()
		for range ticker.C {
			var triggered bool
			last, triggered = pollActivationRequest(path, last)
			if triggered {
				log.Println("Another instance requested the dashboard; bringing it to the front")
				activate()
			}
		}
	}()
}
