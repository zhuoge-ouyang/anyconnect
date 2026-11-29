package main

import (
	"sync"

	"github.com/user/anyconnect-split/internal/ui"
)

type activeConnection struct {
	Site     ui.Site
	Username string
	Password string
	// LoginRequired 表示服务器拒绝过这组凭据（密码在服务商那边改了/过期）。
	// 此时 Password 已清空，Site/Username 只留作登录框的预填值；下一次重连
	// 必须弹登录框，不能再拿内存或凭据管理器里的旧密码去试。
	LoginRequired bool
}

// Credentials remain in memory and are read as one connection generation.
type connectionRuntime struct {
	mu    sync.RWMutex
	value activeConnection
}

func (r *connectionRuntime) Snapshot() activeConnection {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.value
}

// Set 记录一次成功连接的凭据，同时解除 RejectCredential 留下的“需要重新登录”。
func (r *connectionRuntime) Set(site ui.Site, username, password string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.value = activeConnection{Site: site, Username: username, Password: password}
}

// RejectCredential 在服务器明确拒绝登录后调用：丢掉内存里的旧密码，标记下次
// 必须重新输入。清空密码也让自动恢复、换网重连、切换线路这些后台路径自然停手
// （它们没有密码就不连），不会拿错误密码反复撞服务器。
func (r *connectionRuntime) RejectCredential() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.value.Password = ""
	r.value.LoginRequired = true
}
