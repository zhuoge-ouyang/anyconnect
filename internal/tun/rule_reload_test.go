package tun

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This exercises the shipped rule watcher and live routing without a TUN,
// administrator privileges, external network requests, or system route changes.
func TestPackagedSingBoxReloadsLocalRuleSet(t *testing.T) {
	binary := strings.TrimSpace(os.Getenv("ANYCONNECT_PACKAGED_SINGBOX"))
	if binary == "" {
		t.Skip("set ANYCONNECT_PACKAGED_SINGBOX to run the isolated rule reload test")
	}
	dir := t.TempDir()
	rulePath := filepath.Join(dir, "rules.json")
	writeRules := func(domains []string) {
		t.Helper()
		rules := []map[string]any{}
		if len(domains) > 0 {
			rules = append(rules, map[string]any{"domain_suffix": domains})
		}
		data, err := json.Marshal(map[string]any{"version": 3, "rules": rules})
		if err != nil {
			t.Fatal(err)
		}
		staging := rulePath + ".tmp"
		if err := os.WriteFile(staging, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(staging, rulePath); err != nil {
			t.Fatal(err)
		}
	}
	writeRules(nil)
	echo, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	portReservation, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxyPort := portReservation.Addr().(*net.TCPAddr).Port
	portReservation.Close()
	config := map[string]any{
		"log":       map[string]any{"level": "error"},
		"inbounds":  []map[string]any{{"type": "mixed", "listen": "127.0.0.1", "listen_port": proxyPort}},
		"outbounds": []map[string]any{{"type": "direct", "tag": "local"}},
		"route": map[string]any{
			"rule_set": []map[string]any{{"type": "local", "tag": "live", "format": "source", "path": rulePath}},
			"rules": []map[string]any{
				{"rule_set": "live", "outbound": "local", "override_address": "127.0.0.1", "override_port": echo.Addr().(*net.TCPAddr).Port},
				{"action": "reject"},
			},
		},
	}
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "run", "-c", configPath)
	cmd.SysProcAttr = backendProcessAttributes()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	defer func() { _ = cmd.Process.Kill(); <-done }()
	connect := func(domain string) (net.Conn, error) {
		conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", proxyPort), 250*time.Millisecond)
		if err != nil {
			return nil, err
		}
		_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
		_, err = fmt.Fprintf(conn, "CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n\r\n", domain, domain)
		if err != nil {
			conn.Close()
			return nil, err
		}
		reader := bufio.NewReader(conn)
		line, err := reader.ReadString('\n')
		if err != nil || !strings.Contains(line, "200") {
			conn.Close()
			return nil, fmt.Errorf("CONNECT denied: %s: %w", strings.TrimSpace(line), err)
		}
		for {
			line, err = reader.ReadString('\n')
			if err != nil {
				conn.Close()
				return nil, err
			}
			if line == "\r\n" {
				break
			}
		}
		if _, err := conn.Write([]byte("ping")); err != nil {
			conn.Close()
			return nil, err
		}
		var reply [4]byte
		if _, err := io.ReadFull(reader, reply[:]); err != nil || string(reply[:]) != "ping" {
			conn.Close()
			return nil, fmt.Errorf("CONNECT stream is not routed: %q: %w", reply, err)
		}
		return conn, nil
	}
	// Wait only for the loopback listener, then verify the initial empty set.
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", proxyPort), 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("isolated sing-box listener did not start")
		}
		time.Sleep(30 * time.Millisecond)
	}
	if conn, err := connect("keep.test"); err == nil {
		conn.Close()
		t.Fatal("empty rule set unexpectedly allowed the connection")
	}
	waitConnect := func(domain string) net.Conn {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			conn, err := connect(domain)
			if err == nil {
				return conn
			}
			if time.Now().After(deadline) {
				t.Fatalf("modified rule was not applied for %s: %v", domain, err)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	domains := []string{"keep.test"}
	writeRules(domains)
	keep := waitConnect("keep.test")
	defer keep.Close()
	for n := 0; n < 5; n++ {
		domain := fmt.Sprintf("added-%d.test", n)
		domains = append(domains, domain)
		writeRules(domains)
		probe := waitConnect(domain)
		probe.Close()
		_ = keep.SetDeadline(time.Now().Add(time.Second))
		if _, err := keep.Write([]byte("ping")); err != nil {
			t.Fatalf("existing connection interrupted after update %d: %v", n, err)
		}
		var reply [4]byte
		if _, err := io.ReadFull(keep, reply[:]); err != nil || string(reply[:]) != "ping" {
			t.Fatalf("existing connection lost during update %d: %q %v", n, reply, err)
		}
	}
	writeRules(nil)
	deadline = time.Now().Add(3 * time.Second)
	for {
		conn, err := connect("keep.test")
		if err != nil {
			break
		}
		conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("removed rule remained active")
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Logf("shipped sing-box pid=%d reloaded 5 atomic additions and removal; existing stream stayed usable", cmd.Process.Pid)
	if err := signalBackendBreak(cmd); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sing-box did not shut down normally after CTRL_BREAK: %v", err)
		}
		t.Log("shipped sing-box exited normally after hidden-console CTRL_BREAK")
	case <-time.After(backendStopGrace):
		t.Fatal("shipped sing-box ignored hidden-console CTRL_BREAK")
	}
}
