package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/config"
)

func TestConfigLoadRecoveryBacksUpBeforeContinuing(t *testing.T) {
	var backedUp string
	msg, exit := configLoadRecovery(fmt.Errorf("%w: bad yaml", config.ErrConfigCorrupt), `C:\app\configs\config.yaml`, time.Now(),
		func(path string, _ time.Time) (string, error) {
			backedUp = path
			return path + ".corrupt-1", nil
		})
	if exit {
		t.Fatal("corrupt config with successful backup must continue with defaults")
	}
	if backedUp != `C:\app\configs\config.yaml` {
		t.Fatalf("backup called with %q", backedUp)
	}
	if !strings.Contains(msg, ".corrupt-1") || !strings.Contains(msg, "格式损坏") {
		t.Fatalf("message does not name the backup: %s", msg)
	}
}

func TestConfigLoadRecoveryExitsWhenBackupFails(t *testing.T) {
	msg, exit := configLoadRecovery(errors.New("access denied"), "config.yaml", time.Now(),
		func(string, time.Time) (string, error) { return "", errors.New("disk full") })
	if !exit {
		t.Fatal("must exit instead of overwriting an unbacked config")
	}
	if !strings.Contains(msg, "disk full") || !strings.Contains(msg, "access denied") {
		t.Fatalf("message lacks causes: %s", msg)
	}
}
