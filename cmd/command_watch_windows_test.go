package main

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/user/anyconnect-split/internal/dashboard"
	"golang.org/x/sys/windows"
)

func TestCommandDirectoryStartupBurstAndShutdown(t *testing.T) {
	store := dashboard.NewStore(t.TempDir())
	write := func() {
		t.Helper()
		if err := store.WriteCommand(dashboard.Command{Action: dashboard.ActionViewLog}); err != nil {
			t.Fatal(err)
		}
	}
	write()
	var received atomic.Int32
	controller := dashboard.NewController(store, dashboard.Actions{OnViewLog: func() { received.Add(1) }})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- watchCommandDirectory(ctx, store.CommandDir(), controller.ProcessPendingCommands)
	}()
	waitFor := func(n int32) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for received.Load() < n && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if received.Load() != n {
			t.Fatalf("received %d commands, want %d", received.Load(), n)
		}
	}
	waitFor(1)
	for range 20 {
		write()
	}
	waitFor(21)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("file notification listener did not stop")
	}
}

func TestSameTimestampAndLockedCommandRetry(t *testing.T) {
	store := dashboard.NewStore(t.TempDir())
	stamp := time.Now()
	for range 2 {
		if err := store.WriteCommand(dashboard.Command{Action: dashboard.ActionQuit, CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(store.CommandDir())
	if err != nil || len(files) != 2 {
		t.Fatalf("same timestamp: %d files, %v", len(files), err)
	}
	path := filepath.Join(store.CommandDir(), files[0].Name())
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	commands, err := store.ConsumeCommands()
	windows.CloseHandle(handle)
	if err == nil || len(commands) != 0 {
		t.Fatalf("commands reordered during sharing conflict: %d, %v", len(commands), err)
	}
	commands, err = store.ConsumeCommands()
	if err != nil || len(commands) != 2 {
		t.Fatalf("commands missing after unlock: %d, %v", len(commands), err)
	}
}

func TestWatcherRecoversAfterDirectoryReplacement(t *testing.T) {
	store := dashboard.NewStore(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready, quit, done := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(done)
		watchCommandFiles(ctx, store.CommandDir(), func() error {
			commands, err := store.ConsumeCommands()
			select {
			case ready <- struct{}{}:
			default:
			}
			for _, c := range commands {
				if c.Action == dashboard.ActionQuit {
					quit <- struct{}{}
				}
			}
			return err
		})
	}()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("watcher never started")
	}
	if err := os.Rename(store.CommandDir(), store.CommandDir()+".old"); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteCommand(dashboard.Command{Action: dashboard.ActionQuit}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-quit:
	case <-time.After(15 * time.Second):
		t.Fatal("missed replacement directory")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher still active")
	}
}
