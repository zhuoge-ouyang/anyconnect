package tun

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPackagedOpenConnectStopsDuringTLSHandshake(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("ANYCONNECT_PACKAGED_OPENCONNECT"))
	if binary == "" {
		t.Skip("set ANYCONNECT_PACKAGED_OPENCONNECT for the isolated CTRL_BREAK test")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--non-inter", "--cookie=isolated-test-cookie", "https://"+listener.Addr().String())
	cmd.SysProcAttr = backendProcessAttributes()
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	defer func() { _ = cmd.Process.Kill(); <-done }()
	select {
	case conn := <-accepted:
		defer conn.Close()
	case <-done:
		t.Fatalf("OpenConnect exited before isolated TLS connection: %s", output.String())
	case <-time.After(4 * time.Second):
		t.Fatal("OpenConnect did not connect to isolated loopback listener")
	}
	if err := signalBackendBreak(cmd); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Logf("packaged OpenConnect exited after CTRL_BREAK (no forced kill): %v\n%s", err, output.String())
	case <-time.After(backendStopGrace):
		if err := killProcessTree(cmd); err != nil {
			t.Fatal(err)
		}
		<-done
		t.Logf("packaged OpenConnect ignored CTRL_BREAK while TLS handshake was stalled; existing forced cleanup succeeded (server logout remains unverified)\n%s", output.String())
	}
}

func TestWaitForInterfaceRemovalWaitsAndTimesOut(t *testing.T) {
	calls := 0
	if err := waitForInterfaceRemoval("isolated", time.Second, func(string) bool { calls++; return calls < 2 }); err != nil || calls != 2 {
		t.Fatalf("wait for disappearing interface: calls=%d err=%v", calls, err)
	}
	if err := waitForInterfaceRemoval("isolated", 20*time.Millisecond, func(string) bool { return true }); err == nil {
		t.Fatal("persistent interface must block replacement")
	}
}
