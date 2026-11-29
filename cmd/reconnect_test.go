package main

import (
	"errors"
	"testing"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/ui"
)

// 登录框和凭据管理器都换成可注入的假实现：测试既不能弹真实窗口，也不能读写
// 用户真实的 Windows 凭据。
//
// 这里必须把 Write / Delete 一起打桩：connectionInput 在“记住”分支里会真的写
// 凭据管理器，漏掉一处就会把使用者保存的 VPN 密码换成测试用的假密码。
func stubLoginDeps(t *testing.T, storedUser, storedPass string, readErr error) *loginStub {
	t.Helper()
	stub := &loginStub{storedUser: storedUser, storedPass: storedPass, readErr: readErr}
	previousRead, previousDialog := readCredential, showLoginDialog
	previousWrite, previousDelete := writeCredential, deleteCredential
	readCredential = func(string) (string, string, error) {
		stub.reads++
		if stub.readErr != nil {
			return "", "", stub.readErr
		}
		return stub.storedUser, stub.storedPass, nil
	}
	writeCredential = func(target, username, password string) error {
		stub.writes = append(stub.writes, username+"|"+password)
		return nil
	}
	deleteCredential = func(string) error {
		stub.deletes++
		return nil
	}
	showLoginDialog = func(sites []ui.Site, preferred, savedUsername string, remember bool) ui.LoginResult {
		stub.dialogCalls++
		stub.dialogSite, stub.dialogUser, stub.dialogRemember = preferred, savedUsername, remember
		if stub.dialogResult != nil {
			return *stub.dialogResult
		}
		return ui.LoginResult{}
	}
	t.Cleanup(func() {
		readCredential, showLoginDialog = previousRead, previousDialog
		writeCredential, deleteCredential = previousWrite, previousDelete
	})
	return stub
}

type loginStub struct {
	storedUser   string
	storedPass   string
	readErr      error
	reads        int
	dialogCalls  int
	dialogResult *ui.LoginResult
	writes       []string
	deletes      int
	// 最近一次登录框收到的预填值
	dialogSite     string
	dialogUser     string
	dialogRemember bool
}

func noSession() activeConnection { return activeConnection{} }

func testSites() []ui.Site {
	return []ui.Site{
		{Name: "03.国内专线-深圳节点", Server: "https://api008620.ciscovnp.com:10000"},
		{Name: "10.香港地区", Server: "https://api0852.ciscovnp.com:10000"},
	}
}

// 重连优先用当前会话内存里的凭据：不弹登录框，也不读凭据管理器。
func TestReconnectInputReusesSessionCredential(t *testing.T) {
	stub := stubLoginDeps(t, "", "", errors.New("should not be read"))

	site, username, password, ok := reconnectInput(&config.Config{}, testSites(), func() activeConnection {
		return activeConnection{Site: ui.Site{Name: "10.香港地区", Server: "https://api0852.ciscovnp.com:10000"}, Username: "session-user", Password: "session-pass"}
	}, func(*config.Config) error { return nil })
	if !ok || username != "session-user" || password != "session-pass" {
		t.Fatalf("reconnectInput() = %q %q %v, want the session credential", username, password, ok)
	}
	// 站点条目要被换成当前站点列表里的版本（服务器地址可能已经变了）。
	if site.Name != "10.香港地区" || site.Server != "https://api0852.ciscovnp.com:10000" {
		t.Fatalf("site = %+v, want the current site list entry", site)
	}
	if stub.dialogCalls != 0 {
		t.Fatalf("login dialog opened %d times, want 0", stub.dialogCalls)
	}
}

// 没有内存凭据时（例如刚启动还没有会话）用已保存的凭据，同样不弹框。
func TestReconnectInputFallsBackToSavedCredential(t *testing.T) {
	stub := stubLoginDeps(t, "stored-user", "stored-pass", nil)
	cfg := &config.Config{AutoConnect: true, SavedUsername: "stored-user", PreferredSite: "03.国内专线-深圳节点"}

	site, username, password, ok := reconnectInput(cfg, testSites(), noSession, func(*config.Config) error { return nil })
	if !ok || username != "stored-user" || password != "stored-pass" || site.Name != "03.国内专线-深圳节点" {
		t.Fatalf("reconnectInput() = %+v %q %q %v, want the saved credential", site, username, password, ok)
	}
	if stub.dialogCalls != 0 {
		t.Fatalf("login dialog opened %d times, want 0", stub.dialogCalls)
	}
}

// 自动连接关着、也没有会话凭据时，仍然要弹登录框——这条不能退化成静默重连。
func TestReconnectInputAsksWhenNothingIsSaved(t *testing.T) {
	stub := stubLoginDeps(t, "", "", nil)
	stub.dialogResult = &ui.LoginResult{
		SiteName: "03.国内专线-深圳节点", Server: "https://api008620.ciscovnp.com:10000",
		Username: "typed-user", Password: "typed-pass", Remember: false, OK: true,
	}
	cfg := &config.Config{AutoConnect: false}

	if _, username, password, ok := reconnectInput(cfg, testSites(), noSession, func(*config.Config) error { return nil }); !ok || username != "typed-user" || password != "typed-pass" {
		t.Fatalf("reconnectInput() = %q %q %v, want the typed credential", username, password, ok)
	}
	if stub.dialogCalls != 1 {
		t.Fatalf("login dialog opened %d times, want 1", stub.dialogCalls)
	}
}

// 凭据管理器读失败时不能静默重连，必须回到登录框。
func TestReconnectInputAsksWhenCredentialReadFails(t *testing.T) {
	stub := stubLoginDeps(t, "", "", errors.New("credential missing"))
	stub.dialogResult = &ui.LoginResult{OK: false}
	cfg := &config.Config{AutoConnect: true, SavedUsername: "stored-user", PreferredSite: "03.国内专线-深圳节点"}

	if _, _, _, ok := reconnectInput(cfg, testSites(), noSession, func(*config.Config) error { return nil }); ok {
		t.Fatal("reconnectInput() succeeded without a credential, want the dialog path")
	}
	if stub.dialogCalls != 1 {
		t.Fatalf("login dialog opened %d times, want 1", stub.dialogCalls)
	}
}

// 登录框里选了“记住”时要把凭据写进凭据管理器，选了不记住要清掉——这条路径
// 之前只有手动操作能覆盖，这里补一个不弹窗的回归。写/删都走桩，绝不碰真实凭据。
func TestConnectionInputPersistsRememberChoice(t *testing.T) {
	stub := stubLoginDeps(t, "", "", nil)
	stub.dialogResult = &ui.LoginResult{
		SiteName: "10.香港地区", Server: "https://api0852.ciscovnp.com:10000",
		Username: "remembered", Password: "secret", Remember: true, OK: true,
	}
	cfg := &config.Config{}
	saved := 0
	if _, username, password, ok := connectionInput(cfg, testSites(), false, func(*config.Config) error { saved++; return nil }); !ok || username != "remembered" || password != "secret" {
		t.Fatalf("connectionInput() = %q %q %v", username, password, ok)
	}
	if !cfg.AutoConnect || cfg.SavedUsername != "remembered" || cfg.PreferredSite != "10.香港地区" {
		t.Fatalf("config = %+v, want the remembered login persisted", cfg)
	}
	if saved != 1 {
		t.Fatalf("save called %d times, want 1", saved)
	}
	if len(stub.writes) != 1 || stub.writes[0] != "remembered|secret" {
		t.Fatalf("credential writes = %v, want exactly the remembered login", stub.writes)
	}
	if stub.deletes != 0 {
		t.Fatalf("credential deletes = %d, want 0 for a remembered login", stub.deletes)
	}
}

// 取消“记住”时必须把已保存的凭据删掉，不能留在凭据管理器里。
func TestConnectionInputClearsCredentialWhenNotRemembered(t *testing.T) {
	stub := stubLoginDeps(t, "", "", nil)
	stub.dialogResult = &ui.LoginResult{
		SiteName: "10.香港地区", Server: "https://api0852.ciscovnp.com:10000",
		Username: "typed", Password: "secret", Remember: false, OK: true,
	}
	cfg := &config.Config{AutoConnect: true, SavedUsername: "old-user"}
	if _, _, _, ok := connectionInput(cfg, testSites(), false, func(*config.Config) error { return nil }); !ok {
		t.Fatal("connectionInput() failed")
	}
	if cfg.AutoConnect || cfg.SavedUsername != "" {
		t.Fatalf("config = %+v, want the remembered login cleared", cfg)
	}
	if len(stub.writes) != 0 || stub.deletes != 1 {
		t.Fatalf("writes=%v deletes=%d, want a single delete", stub.writes, stub.deletes)
	}
}

// 服务商那边改了密码：服务器拒绝登录后，重连必须弹登录框（预填原账号和线路），
// 不能再用内存或凭据管理器里的旧密码；输入的新密码要覆盖已保存的那组。
func TestReconnectInputAsksAfterCredentialRejected(t *testing.T) {
	stub := stubLoginDeps(t, "old-user", "old-pass", nil)
	stub.dialogResult = &ui.LoginResult{
		SiteName: "10.香港地区", Server: "https://api0852.ciscovnp.com:10000",
		Username: "old-user", Password: "new-pass", Remember: true, OK: true,
	}
	cfg := &config.Config{AutoConnect: true, SavedUsername: "old-user", PreferredSite: "03.国内专线-深圳节点"}
	conn := &connectionRuntime{}
	conn.Set(ui.Site{Name: "10.香港地区", Server: "https://api0852.ciscovnp.com:10000"}, "old-user", "old-pass")
	conn.RejectCredential()
	saved := 0

	site, username, password, ok := reconnectInput(cfg, testSites(), conn.Snapshot, func(*config.Config) error { saved++; return nil })
	if !ok || username != "old-user" || password != "new-pass" || site.Name != "10.香港地区" {
		t.Fatalf("reconnectInput() = %+v %q %q %v, want the newly typed credential", site, username, password, ok)
	}
	if stub.dialogCalls != 1 {
		t.Fatalf("login dialog opened %d times, want 1", stub.dialogCalls)
	}
	if stub.reads != 0 {
		t.Fatalf("saved credential read %d times; the rejected password must not be reused", stub.reads)
	}
	// 预填被拒绝的那条线路和账号；原来勾过“记住”，这次也默认勾上。
	if stub.dialogSite != "10.香港地区" || stub.dialogUser != "old-user" || !stub.dialogRemember {
		t.Fatalf("dialog prefill = site %q user %q remember %v", stub.dialogSite, stub.dialogUser, stub.dialogRemember)
	}
	if len(stub.writes) != 1 || stub.writes[0] != "old-user|new-pass" {
		t.Fatalf("credential writes = %v, want the new password saved", stub.writes)
	}
	if saved != 1 || cfg.SavedUsername != "old-user" || !cfg.AutoConnect {
		t.Fatalf("saved=%d config=%+v, want the login persisted", saved, cfg)
	}
}

// 改的是账号：新账号和密码一起覆盖已保存的那组。
func TestReconnectInputRejectedCredentialSavesNewUsername(t *testing.T) {
	stub := stubLoginDeps(t, "old-user", "old-pass", nil)
	stub.dialogResult = &ui.LoginResult{
		SiteName: "03.国内专线-深圳节点", Server: "https://api008620.ciscovnp.com:10000",
		Username: "new-user", Password: "new-pass", Remember: true, OK: true,
	}
	cfg := &config.Config{AutoConnect: true, SavedUsername: "old-user", PreferredSite: "03.国内专线-深圳节点"}
	conn := &connectionRuntime{}
	conn.RejectCredential() // 启动时自动连接就被拒绝：会话里还没有站点和账号

	if _, username, _, ok := reconnectInput(cfg, testSites(), conn.Snapshot, func(*config.Config) error { return nil }); !ok || username != "new-user" {
		t.Fatalf("reconnectInput() = %q %v, want the new username", username, ok)
	}
	// 会话里没有可预填的值时退回配置里保存的线路和账号。
	if stub.dialogSite != "03.国内专线-深圳节点" || stub.dialogUser != "old-user" {
		t.Fatalf("dialog prefill = site %q user %q, want the saved values", stub.dialogSite, stub.dialogUser)
	}
	if len(stub.writes) != 1 || stub.writes[0] != "new-user|new-pass" || cfg.SavedUsername != "new-user" {
		t.Fatalf("writes=%v savedUsername=%q, want the new account saved", stub.writes, cfg.SavedUsername)
	}
}

// 登录框里点了取消：不连接、不改已保存的凭据，下一次重连仍然要弹框。
func TestReconnectInputRejectedCredentialCancelKeepsLoginRequired(t *testing.T) {
	stub := stubLoginDeps(t, "old-user", "old-pass", nil)
	stub.dialogResult = &ui.LoginResult{OK: false}
	cfg := &config.Config{AutoConnect: true, SavedUsername: "old-user"}
	conn := &connectionRuntime{}
	conn.Set(testSites()[0], "old-user", "old-pass")
	conn.RejectCredential()

	if _, _, _, ok := reconnectInput(cfg, testSites(), conn.Snapshot, func(*config.Config) error { return nil }); ok {
		t.Fatal("reconnectInput() succeeded after the dialog was cancelled")
	}
	if len(stub.writes) != 0 || stub.deletes != 0 {
		t.Fatalf("writes=%v deletes=%d, a cancelled dialog must not touch saved credentials", stub.writes, stub.deletes)
	}
	if !conn.Snapshot().LoginRequired {
		t.Fatal("LoginRequired was cleared by a cancelled dialog")
	}
}

// RejectCredential 丢掉密码、保留预填值；下一次成功连接（Set）解除标记。
func TestConnectionRuntimeRejectCredential(t *testing.T) {
	conn := &connectionRuntime{}
	site := testSites()[1]
	conn.Set(site, "user", "pass")
	conn.RejectCredential()
	state := conn.Snapshot()
	if !state.LoginRequired || state.Password != "" {
		t.Fatalf("state after reject = %+v, want the password dropped and login required", state)
	}
	if state.Site != site || state.Username != "user" {
		t.Fatalf("state after reject = %+v, want site and username kept for the dialog", state)
	}
	conn.Set(site, "user", "new-pass")
	if state := conn.Snapshot(); state.LoginRequired || state.Password != "new-pass" {
		t.Fatalf("state after a successful login = %+v, want the flag cleared", state)
	}
}
