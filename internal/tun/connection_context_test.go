package tun

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStartAlreadyCancelledKeepsExistingSessionAndSkipsStages(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "existing-state.txt")
	if err := os.WriteFile(statePath, []byte("existing-session"), 0600); err != nil {
		t.Fatal(err)
	}
	openConnect, singBox := &exec.Cmd{}, &exec.Cmd{}
	s := &Session{
		opts:           Options{DataDir: filepath.Join(dir, "new-session")},
		openConnectCmd: openConnect,
		singBoxCmd:     singBox,
		statePath:      statePath,
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := s.Start(ctx, StartOptions{OnStage: func(string) { called = true }, OnProgress: func(int, int, string, string) { called = true }})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Start() = %v, want context.Canceled", err)
	}
	if called || s.openConnectCmd != openConnect || s.singBoxCmd != singBox {
		t.Fatal("cancelled start published progress or stopped the existing session")
	}
	if data, err := os.ReadFile(statePath); err != nil || string(data) != "existing-session" {
		t.Fatalf("cancelled start changed existing readiness: data=%q err=%v", data, err)
	}
	if _, err := os.Stat(s.opts.DataDir); !os.IsNotExist(err) {
		t.Fatalf("cancelled start prepared a new data directory: %v", err)
	}
}

func TestStartProgressCallbackCancellationKeepsExistingSession(t *testing.T) {
	openConnect, singBox := &exec.Cmd{}, &exec.Cmd{}
	s := New(Options{DataDir: t.TempDir()})
	s.openConnectCmd, s.singBoxCmd = openConnect, singBox
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := 0
	err := s.Start(ctx, StartOptions{OnProgress: func(int, int, string, string) {
		events++
		cancel()
	}})
	if !errors.Is(err, context.Canceled) || events != 1 || s.openConnectCmd != openConnect || s.singBoxCmd != singBox {
		t.Fatalf("Cancellation at first status update changed existing session: events=%d err=%v", events, err)
	}
}

func TestSingBoxProgressStopsAtActualFailedOperation(t *testing.T) {
	for _, scenario := range []string{"config-write", "process-start"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			s := New(Options{DataDir: dir, LocalInterfaceName: "fixture-local", VPNInterfaceName: "fixture-vpn", SingBoxPath: filepath.Join(dir, "missing-sing-box.exe")})
			s.localInterfaceName, s.vpnInterfaceName = "fixture-local", "fixture-vpn"
			s.configPath = filepath.Join(dir, "sing-box-tun.json")
			if scenario == "config-write" {
				if err := os.Mkdir(s.configPath, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var events []int
			err := s.startSingBoxLockedProgressContext(context.Background(), []string{"192.0.2.0/24"}, nil, true, func(percent int, detail, activity string) {
				events = append(events, percent)
				if detail == "" || activity == "" {
					t.Error("Missing current operation status")
				}
			})
			want := []int{65, 70, 75}
			if scenario == "config-write" {
				want = []int{65, 70}
			}
			if err == nil || !reflect.DeepEqual(events, want) || s.singBoxCmd != nil {
				t.Fatalf("Failed %s published uncompleted milestones: events=%v err=%v", scenario, events, err)
			}
		})
	}
}

func TestTUNProgressDoesNotExposeConnectionCredentials(t *testing.T) {
	dir := t.TempDir()
	s := New(Options{DataDir: dir, OpenConnectPath: filepath.Join(dir, "missing.exe"), SingBoxPath: filepath.Join(dir, "missing-box.exe")})
	var events []int
	err := s.Start(context.Background(), StartOptions{Server: "private-server-value", Username: "private-user-value", Password: "private-password-value", OnProgress: func(stage, percent int, detail, activity string) {
		events = append(events, percent)
		if stage != 0 || strings.Contains(detail+activity, "private-") {
			t.Errorf("Unexpected tool-check status: %d %s %s", stage, detail, activity)
		}
	}})
	if err == nil || !reflect.DeepEqual(events, []int{20, 20}) {
		t.Fatalf("Missing tools progressed beyond check: %v, %v", events, err)
	}
}

func TestTUNStabilityProgressReportsDetectionOnceAndWaits(t *testing.T) {
	s := &Session{opts: Options{InterfaceName: firstInterfaceName(t)}, singBoxCmd: &exec.Cmd{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(450*time.Millisecond, cancel)
	defer timer.Stop()
	detections := 0
	err := s.waitForSingBoxProgressContext(ctx, 3*time.Second, func() { detections++ })
	if !errors.Is(err, context.Canceled) || detections != 1 {
		t.Fatalf("Stable wait generated repeated detection milestones: detections=%d err=%v", detections, err)
	}
}

func TestSingBoxProgressCallbackCancellationSkipsNextOperation(t *testing.T) {
	for _, cancelledAt := range []int{65, 70, 75} {
		dir := t.TempDir()
		s := New(Options{DataDir: dir, SingBoxPath: filepath.Join(dir, "missing.exe")})
		s.localInterfaceName, s.vpnInterfaceName = "fixture-local", "fixture-vpn"
		ctx, cancel := context.WithCancel(context.Background())
		var events []int
		err := s.startSingBoxLockedProgressContext(ctx, nil, nil, false, func(percent int, _, _ string) {
			events = append(events, percent)
			if percent == cancelledAt {
				cancel()
			}
		})
		cancel()
		if !errors.Is(err, context.Canceled) || events[len(events)-1] != cancelledAt || s.singBoxCmd != nil {
			t.Fatalf("Callback cancellation at %d did not stop next operation: events=%v err=%v", cancelledAt, events, err)
		}
		if cancelledAt <= 70 {
			if _, err := os.Stat(filepath.Join(dir, "sing-box-tun.json")); !os.IsNotExist(err) {
				t.Fatalf("Cancelled before configuration write still wrote config: %v", err)
			}
		}
	}
}

func TestStartSingBoxAlreadyCancelledDoesNotWriteOrLaunch(t *testing.T) {
	dir := t.TempDir()
	s := &Session{opts: Options{DataDir: dir}, configPath: filepath.Join(dir, "sing-box-tun.json")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.startSingBoxLockedContext(ctx, nil, nil, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("startSingBoxLockedContext() = %v, want context.Canceled", err)
	}
	if s.singBoxCmd != nil {
		t.Fatal("cancelled split stage launched sing-box")
	}
	if _, err := os.Stat(s.configPath); !os.IsNotExist(err) {
		t.Fatalf("cancelled split stage wrote config: %v", err)
	}
}

func TestWaitForSingBoxContextCancelsDuringStableWindow(t *testing.T) {
	s := &Session{opts: Options{InterfaceName: firstInterfaceName(t)}, singBoxCmd: &exec.Cmd{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(30*time.Millisecond, cancel)
	defer timer.Stop()
	started := time.Now()
	if err := s.waitForSingBoxContext(ctx, 3*time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForSingBoxContext() = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("cancellation waited for the readiness window: %s", elapsed)
	}
}

func TestWaitForSingBoxContextRequiresStableWindow(t *testing.T) {
	s := &Session{opts: Options{InterfaceName: firstInterfaceName(t)}, singBoxCmd: &exec.Cmd{}}
	started := time.Now()
	if err := s.waitForSingBoxContext(context.Background(), 3*time.Second); err != nil {
		t.Fatalf("stable interface rejected: %v", err)
	}
	if elapsed := time.Since(started); elapsed < singBoxStableWindow {
		t.Fatalf("TUN readiness skipped the stability window: %s", elapsed)
	}
}

func TestResolveLocalInterfaceAlreadyCancelledSkipsConfiguredName(t *testing.T) {
	s := &Session{opts: Options{LocalInterfaceName: "fixture-interface"}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.resolveLocalInterfaceNameContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("resolveLocalInterfaceNameContext() = %v, want context.Canceled", err)
	}
}
