package dashboard

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// captureCommandLog swaps commandLogf for the duration of the test.
func captureCommandLog(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	previous := commandLogf
	commandLogf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	t.Cleanup(func() { commandLogf = previous })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

func containsLine(lines []string, want string) bool {
	for _, line := range lines {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}

func TestPipeCommandIsLoggedWithPipeChannel(t *testing.T) {
	logged := captureCommandLog(t)
	done := make(chan struct{}, 1)
	controller := NewController(NewStore(t.TempDir()), Actions{OnViewLog: func() { done <- struct{}{} }})
	name := startTestPipe(t, controller)
	client, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Send(Command{Action: ActionViewLog}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pipe command never reached the action")
	}
	if lines := logged(); !containsLine(lines, "via pipe: view_log") || containsLine(lines, "via file") {
		t.Fatalf("pipe command log = %q, want exactly the pipe channel", lines)
	}
}

func TestFileCommandIsLoggedWithFileChannel(t *testing.T) {
	logged := captureCommandLog(t)
	called := false
	store := NewStore(t.TempDir())
	controller := NewController(store, Actions{OnViewLog: func() { called = true }})
	if err := store.WriteCommand(Command{Action: ActionViewLog}); err != nil {
		t.Fatal(err)
	}
	if err := controller.ProcessPendingCommands(); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("file command never reached the action")
	}
	if lines := logged(); !containsLine(lines, "via file: view_log") || containsLine(lines, "via pipe") {
		t.Fatalf("file command log = %q, want exactly the file channel", lines)
	}
}

// Rule values can reveal which sites the user visits; only the action is logged.
func TestCommandLogOmitsValues(t *testing.T) {
	logged := captureCommandLog(t)
	store := NewStore(t.TempDir())
	controller := NewController(store, Actions{OnAddForeignDomain: func(string) {}})
	secret := "private-site.example"
	if err := store.WriteCommand(Command{Action: ActionAddForeignDomain, Value: &secret}); err != nil {
		t.Fatal(err)
	}
	if err := controller.ProcessPendingCommands(); err != nil {
		t.Fatal(err)
	}
	lines := logged()
	if !containsLine(lines, "via file: add_foreign_domain") {
		t.Fatalf("command log = %q, want the action name", lines)
	}
	if containsLine(lines, secret) {
		t.Fatalf("command log %q must not contain the rule value", lines)
	}
}
