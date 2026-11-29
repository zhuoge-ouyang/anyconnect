package main

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/sys/windows"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/tun"
)

func TestRunTrayLoopKeepsCallbackOnOneOSThread(t *testing.T) {
	threadIDs := make([]uint32, 0, 32)
	runTrayLoop(func() {
		for range 32 {
			threadIDs = append(threadIDs, windows.GetCurrentThreadId())
			runtime.Gosched()
		}
	})

	if len(threadIDs) == 0 {
		t.Fatal("tray runner callback was not invoked")
	}
	for _, threadID := range threadIDs[1:] {
		if threadID != threadIDs[0] {
			t.Fatalf("tray runner moved from OS thread %d to %d", threadIDs[0], threadID)
		}
	}
}

func TestShortcutIconUsesCacheBustingFileName(t *testing.T) {
	got := filepath.Base(shortcutIconPath(`C:\App`))
	if got != shortcutIconFileName {
		t.Fatalf("shortcut icon basename = %q, want %q", got, shortcutIconFileName)
	}
	if got == "app.ico" {
		t.Fatal("shortcut icon should not reuse app.ico because Windows caches existing shortcut icons aggressively")
	}
}

func TestTruncateRunesKeepsUTF8ValidForLongChineseText(t *testing.T) {
	long := strings.Repeat("连接失败请检查账号密码", 200)
	got := truncateRunes(long, errorDialogRuneLimit)
	if !utf8.ValidString(got) {
		t.Fatalf("truncated text is not valid UTF-8: %q", got)
	}
	if runes := []rune(got); len(runes) != errorDialogRuneLimit+1 {
		t.Fatalf("truncated rune count = %d, want %d (limit + ellipsis)", len(runes), errorDialogRuneLimit+1)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated text should end with an ellipsis, got %q", got)
	}
}

func TestTruncateRunesLeavesShortAndBoundaryTextUntouched(t *testing.T) {
	short := "VPN 认证失败：请检查账号/密码是否正确。"
	if got := truncateRunes(short, errorDialogRuneLimit); got != short {
		t.Fatalf("short text changed: %q", got)
	}
	exact := strings.Repeat("中", errorDialogRuneLimit)
	if got := truncateRunes(exact, errorDialogRuneLimit); got != exact {
		t.Fatalf("text at exactly the limit should not be truncated")
	}
	if got := truncateRunes("abc", 0); got != "" {
		t.Fatalf("limit 0 = %q, want empty string", got)
	}
}

func TestTruncateRunesKeepsStaleTunMessageIntact(t *testing.T) {
	message := connectionFailureMessage(errors.New("sing-box exited before TUN became ready"))
	if got := truncateRunes(message, errorDialogRuneLimit); got != message {
		t.Fatalf("stale TUN message was truncated: %q", got)
	}
}

func TestConnectionFailureMessageExplainsStaleTunInsteadOfSuggestingNodeChange(t *testing.T) {
	message := connectionFailureMessage(errors.New("sing-box exited before TUN became ready"))
	if strings.Contains(message, "sing-box") {
		t.Fatalf("message exposes internal sing-box error: %q", message)
	}
	if strings.Contains(message, "换个节点") {
		t.Fatalf("stale TUN message should not tell user to change node: %q", message)
	}
	for _, want := range []string{"TUN", "残留", "重新连接"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message = %q, want it to contain %q", message, want)
		}
	}
}

func TestConnectionFailureMessageDoesNotGuessCauseOfUnknownFailure(t *testing.T) {
	message := connectionFailureMessage(errors.New("unclassified backend failure"))
	if strings.Contains(message, "换个节点") || !strings.Contains(message, "查看日志") {
		t.Fatalf("unknown connection failure should direct users to its actual log evidence, got %q", message)
	}
}

func TestConnectionFailureMessageExplainsOpenConnectAuthentication(t *testing.T) {
	message := connectionFailureMessage(tun.ErrOpenConnectAuthentication)
	if strings.Contains(message, "换个节点") {
		t.Fatalf("auth failure should not suggest changing nodes, got %q", message)
	}
	for _, want := range []string{"认证失败", "账号", "密码"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message = %q, want it to contain %q", message, want)
		}
	}
}

func TestShouldNotFallbackFromOpenConnectAuthenticationFailure(t *testing.T) {
	if shouldFallbackFromOpenConnect(tun.ErrOpenConnectAuthentication, config.TrafficBackendAuto) {
		t.Fatal("OpenConnect authentication failure should not fall back to Cisco static backend")
	}
	if shouldFallbackFromOpenConnect(errors.New("adapter not found"), config.TrafficBackendOpenTun) {
		t.Fatal("strict OpenConnect backend should not fall back")
	}
	if !shouldFallbackFromOpenConnect(errors.New("adapter not found"), config.TrafficBackendAuto) {
		t.Fatal("auto backend should fall back for non-authentication TUN failures")
	}
}
