package vpn

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/monitor"
)

func TestVPNCLILifecycleHelper(t *testing.T) {
	if os.Getenv("ANYCONNECT_VPNCLI_LIFECYCLE_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func startLifecycleFixture(t *testing.T, ctx context.Context) *vpnCLIProcess {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := sessionCommand(ctx, path, "-test.run=^TestVPNCLILifecycleHelper$")
	cmd.Env = append(os.Environ(), "ANYCONNECT_VPNCLI_LIFECYCLE_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	process := watchVPNCLIProcess(cmd)
	t.Cleanup(process.stop)
	return process
}

func TestEstablishedVPNCLIOutlivesOperationCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	process := startLifecycleFixture(t, ctx)
	path := t.TempDir() + `\vpncli.exe`
	retainVPNCLIProcess(path, process)
	t.Cleanup(func() { stopRetainedVPNCLIProcess(path) })
	cancel()
	select {
	case <-process.done:
		t.Fatal("canceling completed operation killed the established CLI")
	case <-time.After(100 * time.Millisecond):
	}
	stopRetainedVPNCLIProcess(path)
	select {
	case <-process.done:
	case <-time.After(time.Second):
		t.Fatal("disconnect did not reap owned CLI")
	}
}

func TestVPNCLIFailedAttemptCanBeReaped(t *testing.T) {
	process := startLifecycleFixture(t, context.Background())
	process.stop()
	select {
	case <-process.done:
	default:
		t.Fatal("failed establishment left an unreaped CLI")
	}
}

func TestStatusPresenceFromOutput(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   monitor.VPNPresence
		ok     bool
	}{
		{
			name:   "connected",
			output: "  >> state: Connected\nVPN>",
			want:   monitor.PresenceConnected,
			ok:     true,
		},
		{
			name:   "reconnecting preserves routes",
			output: "  >> state: Reconnecting\n  >> notice: Reconnecting to ...",
			want:   monitor.PresenceConnected,
			ok:     true,
		},
		{
			name:   "disconnected",
			output: "  >> state: Disconnected\n  >> notice: Ready to connect.",
			want:   monitor.PresenceDisconnected,
			ok:     true,
		},
		{
			name:   "banner only is unknown",
			output: "Cisco AnyConnect Secure Mobility Client (version 4.10.04071).",
			want:   monitor.PresenceUnknown,
			ok:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := statusPresenceFromOutput(tt.output)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if got != tt.want {
				t.Fatalf("presence = %s, want %s", got, tt.want)
			}
		})
	}
}
