package dashboard

import (
	"bufio"
	"bytes"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The pipe must not grant the interactive user's own SID: a non-elevated
// process of the same account would otherwise reach the elevated agent.
func TestPipeSecurityDescriptorAllowsOnlySystemAndAdministrators(t *testing.T) {
	attrs, err := pipeSecurityAttributes()
	if err != nil {
		t.Fatal(err)
	}
	sddl := attrs.SecurityDescriptor.String()
	if !strings.HasPrefix(sddl, "D:P") {
		t.Fatalf("pipe DACL must be protected, got %q", sddl)
	}
	dacl, _, err := attrs.SecurityDescriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if dacl == nil || dacl.AceCount != 2 {
		t.Fatalf("pipe DACL must contain exactly SYSTEM and Administrators, got %q", sddl)
	}
	for _, want := range []string{"(A;;GA;;;SY)", "(A;;GA;;;BA)"} {
		if !strings.Contains(sddl, want) {
			t.Fatalf("pipe DACL %q is missing %s", sddl, want)
		}
	}
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	current, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sddl, current.User.Sid.String()) {
		t.Fatalf("pipe DACL %q must not grant the current user SID directly", sddl)
	}
}

func TestReadPipeLineReturnsCommandsAndRejectsOversizedLine(t *testing.T) {
	small := `{"action":"view_log"}` + "\n"
	huge := strings.Repeat("x", maxPipeCommandBytes+10) + "\n"
	reader := bufio.NewReaderSize(bytes.NewReader([]byte(small+huge+small)), 4096)

	line, tooLong, err := readPipeLine(reader, maxPipeCommandBytes)
	if err != nil || tooLong || string(line) != small {
		t.Fatalf("first line = %q tooLong=%v err=%v", line, tooLong, err)
	}
	line, tooLong, err = readPipeLine(reader, maxPipeCommandBytes)
	if err != nil || !tooLong || line != nil {
		t.Fatalf("oversized line: len=%d tooLong=%v err=%v", len(line), tooLong, err)
	}
	// The oversized line is consumed to its end, so the stream stays aligned.
	line, tooLong, err = readPipeLine(reader, maxPipeCommandBytes)
	if err != nil || tooLong || string(line) != small {
		t.Fatalf("line after oversized = %q tooLong=%v err=%v", line, tooLong, err)
	}
}

func TestPipeServerRejectsOversizedCommandAndDisconnects(t *testing.T) {
	var called atomic.Bool
	controller := NewController(NewStore(t.TempDir()), Actions{OnViewLog: func() { called.Store(true) }})
	name := uniquePipeName(t)
	closed := make(chan struct{})
	server, err := listenNamedPipe(name, func(handle windows.Handle) {
		controller.serveCommandPipe(handle)
		close(closed)
	})
	if err != nil {
		t.Fatal(err)
	}
	server.serve(t.Context())
	client, err := DialPipe(name, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	payload := `{"action":"view_log","value":"` + strings.Repeat("x", maxPipeCommandBytes) + `"}` + "\n"
	if _, err := client.file.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	// 服务端已关闭连接后，客户端仍应能读到完整拒绝帧。
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not close oversized command connection")
	}
	reply, err := client.NextLine()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(reply, []byte(`"ok":false`)) {
		t.Fatalf("oversized command reply = %s, want rejection", reply)
	}
	time.Sleep(100 * time.Millisecond)
	if called.Load() {
		t.Fatal("oversized command must not be dispatched")
	}
}
