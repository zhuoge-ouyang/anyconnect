package vpn

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

type serviceTestExitError int

func (e serviceTestExitError) Error() string { return "isolated service command error" }
func (e serviceTestExitError) ExitCode() int { return int(e) }

func TestEnsureAgentServiceSelectsInstalledService(t *testing.T) {
	type step struct {
		args   []string
		output string
		err    error
	}
	queryError := errors.New("isolated query failure")
	startError := errors.New("isolated start failure")
	tests := []struct {
		name    string
		cliPath string
		steps   []step
		wantErr error
		wantMsg string
	}{
		{
			name:  "secure client running",
			steps: []step{{args: []string{"query", "csc_vpnagent"}, output: "STATE : 4 RUNNING"}},
		},
		{
			name:    "legacy client selects legacy service",
			cliPath: `C:\Program Files (x86)\Cisco\Cisco AnyConnect Secure Mobility Client\vpncli.exe`,
			steps:   []step{{args: []string{"query", "vpnagent"}, output: "STATE : 4 RUNNING"}},
		},
		{
			name: "absent modern service selects running legacy service",
			steps: []step{
				{args: []string{"query", "csc_vpnagent"}, err: serviceTestExitError(1060)},
				{args: []string{"query", "vpnagent"}, output: "STATE : 4 RUNNING"},
			},
		},
		{
			name:    "start only discovered modern service after removed legacy service",
			cliPath: `C:\Program Files (x86)\Cisco\Cisco AnyConnect Secure Mobility Client\vpncli.exe`,
			steps: []step{
				{args: []string{"query", "vpnagent"}, err: serviceTestExitError(1060)},
				{args: []string{"query", "csc_vpnagent"}, output: "STATE : 1 STOPPED"},
				{args: []string{"start", "csc_vpnagent"}},
				{args: []string{"query", "csc_vpnagent"}, output: "STATE : 4 RUNNING"},
			},
		},
		{
			name: "missing services never start",
			steps: []step{
				{args: []string{"query", "csc_vpnagent"}, err: serviceTestExitError(1060)},
				{args: []string{"query", "vpnagent"}, err: serviceTestExitError(1060)},
			},
			wantMsg: "未找到已安装",
		},
		{
			name:    "query failure is not an absent service",
			steps:   []step{{args: []string{"query", "csc_vpnagent"}, err: queryError}},
			wantErr: queryError,
		},
		{
			name: "start failure is returned",
			steps: []step{
				{args: []string{"query", "csc_vpnagent"}, output: "STATE : 1 STOPPED"},
				{args: []string{"start", "csc_vpnagent"}, err: startError},
			},
			wantErr: startError,
		},
		{
			name: "already starting service is only polled",
			steps: []step{
				{args: []string{"query", "csc_vpnagent"}, output: "STATE : 2 START_PENDING"},
				{args: []string{"query", "csc_vpnagent"}, output: "STATE : 4 RUNNING"},
			},
		},
		{
			name: "service started concurrently",
			steps: []step{
				{args: []string{"query", "csc_vpnagent"}, output: "STATE : 1 STOPPED"},
				{args: []string{"start", "csc_vpnagent"}, err: serviceTestExitError(1056)},
				{args: []string{"query", "csc_vpnagent"}, output: "STATE : 4 RUNNING"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			run := func(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
				if name != "sc" || calls >= len(tt.steps) {
					t.Fatalf("unexpected command: %s %v", name, args)
				}
				want := tt.steps[calls]
				calls++
				if !reflect.DeepEqual(args, want.args) {
					t.Fatalf("command = %v, want %v", args, want.args)
				}
				return []byte(want.output), want.err
			}
			wait := func(context.Context) error { t.Fatal("unexpected service poll wait"); return nil }
			err := ensureAgentServiceWithRunner(context.Background(), tt.cliPath, run, wait)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
			} else if tt.wantMsg != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantMsg) {
					t.Fatalf("error = %v, want %q", err, tt.wantMsg)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if calls != len(tt.steps) {
				t.Fatalf("executed %d commands, want %d", calls, len(tt.steps))
			}
		})
	}
}

func TestEnsureAgentServicePreservesCancellationAndTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	neverRun := func(context.Context, time.Duration, string, ...string) ([]byte, error) {
		t.Fatal("canceled operation must not query or start a service")
		return nil, nil
	}
	if err := ensureAgentServiceWithRunner(ctx, "", neverRun, waitForAgentService); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}

	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		run := func(context.Context, time.Duration, string, ...string) ([]byte, error) {
			return []byte("STATE : 2 START_PENDING"), nil
		}
		wait := func(context.Context) error { return cause }
		if err := ensureAgentServiceWithRunner(context.Background(), "", run, wait); !errors.Is(err, cause) {
			t.Fatalf("error = %v, want %v", err, cause)
		}
	}
}
